package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/internal/cliagent"
	"github.com/sonnes/gopi/pkg/agent/internal/cliproc"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/tool"
)

// inboxSize is the number of messages that the reader holds for the
// run before it waits.
const inboxSize = 64

// start starts cmd. Tests replace it to replay a trace.
var start = cliproc.Start

// exitErr returns the error for a process whose stdout ended.
func (c *conn) exitErr() error {
	return fmt.Errorf("codex: %w", c.p.Exited())
}

// conn is a JSON-RPC connection to one app server. One reader
// goroutine reads the lines of stdout. It answers the requests of the
// server and sends every other message to inbox, in order. The run
// reads inbox.
type conn struct {
	p *cliproc.Proc

	// mu guards writes to stdin and nextID.
	mu     sync.Mutex
	nextID int64

	// inbox carries responses and notifications. The reader closes it
	// when stdout ends.
	inbox chan message
	// exited is closed when stdout ends.
	exited chan struct{}
	// done is closed by close and kill, so that the reader stops.
	done     chan struct{}
	doneOnce sync.Once

	// approve answers the approval requests, or is nil.
	approve agent.ApproveFunc
	// checks check each approval request before approve, or is nil for
	// a config that [guarded] does not report.
	checks *checks
	// dir is the working directory of the thread. A relative path of an
	// approval request is in it.
	dir string
	// ctx ends when the reader stops. The approve function gets it.
	ctx    context.Context
	cancel context.CancelFunc

	// itemsMu guards items.
	itemsMu sync.Mutex
	// items holds the tool call of each tool item that started and did
	// not complete, by item ID. An approval request names its item, so
	// the approve function gets the same call as the log.
	items map[string]ai.ToolCall
	// asked holds the ID of each MCP tool item of items that an
	// approval request named. A later request of the same server does
	// not name it again.
	asked map[string]bool

	// set is the gopi set that the process got, and skillKey is the
	// key of its skill list.
	set      def.Set
	skillKey cliagent.SkillKey
	// skills are the skills that a user of the process can call, from
	// skills/list. It is nil until a run needs it.
	skills []agent.Skill
}

// dial starts the reader of p. approve answers the approval requests,
// and dir is the working directory of the thread.
func dial(p cliproc.Pipes, approve agent.ApproveFunc, dir string) *conn {
	ctx, cancel := context.WithCancel(context.Background())
	c := &conn{
		p:       cliproc.Open(p),
		approve: approve,
		dir:     dir,
		ctx:     ctx,
		cancel:  cancel,
		inbox:   make(chan message, inboxSize),
		exited:  make(chan struct{}),
		done:    make(chan struct{}),
		items:   make(map[string]ai.ToolCall),
		asked:   make(map[string]bool),
	}
	go c.read()
	return c
}

// read reads the lines of stdout until stdout ends.
func (c *conn) read() {
	defer close(c.exited)
	defer close(c.inbox)
	for data := range c.p.Lines() {
		var m message
		if err := json.Unmarshal(data, &m); err != nil {
			continue
		}
		isRequest := m.Method != "" && len(m.ID) > 0
		if isRequest {
			c.answer(m)
			continue
		}
		c.track(m)
		select {
		case c.inbox <- m:
		case <-c.done:
			return
		}
	}
}

// track keeps the tool call of a tool item from item/started until
// item/completed. If item/started comes before the approval request of
// the item, the call is there when approve needs it.
func (c *conn) track(m message) {
	started := m.Method == methodItemStarted
	completed := m.Method == methodItemCompleted
	if !started && !completed {
		return
	}
	var p params
	if err := json.Unmarshal(m.Params, &p); err != nil {
		return
	}
	var it item
	if err := json.Unmarshal(p.Item, &it); err != nil {
		return
	}
	c.itemsMu.Lock()
	defer c.itemsMu.Unlock()
	if completed {
		delete(c.items, it.ID)
		delete(c.asked, it.ID)
		return
	}
	call, ok := toolCall(it)
	if ok {
		c.items[it.ID] = call
	}
}

// The methods of the approval requests of the server.
const (
	methodCommandApproval    = "item/commandExecution/requestApproval"
	methodFileChangeApproval = "item/fileChange/requestApproval"
	// methodElicitation asks the client to fill a form for an MCP
	// server. Codex also sends it to ask for approval of an MCP tool
	// call. See [elicitationParams].
	methodElicitation = "mcpServer/elicitation/request"
)

// approvalKindMCPToolCall is the codex_approval_kind of an elicitation
// that asks for approval of an MCP tool call.
const approvalKindMCPToolCall = "mcp_tool_call"

// answer responds to a request from the server. The checks and the
// approve function answer an approval request in their own goroutine,
// so that the reader goes on. Without both, or without the call of the
// request, the agent declines. It grants no extra permissions. An
// elicitation that is not the approval of an MCP tool call, and every
// other request, gets a method-not-found error.
func (c *conn) answer(m message) {
	res := response{ID: m.ID}
	decides := c.approve != nil || c.checks != nil
	switch m.Method {
	case methodCommandApproval, methodFileChangeApproval:
		call, known := c.approvalCall(m)
		if decides && known {
			go c.decide(m.ID, call, approvalReason(m), decisionResult)
			return
		}
		res.Result = decisionResult(false)
	case methodElicitation:
		call, isApproval, known := c.mcpApprovalCall(m)
		if !isApproval {
			res.Error = methodNotFound(m.Method)
			break
		}
		if decides && known {
			go c.decide(m.ID, call, "", elicitationResult)
			return
		}
		res.Result = elicitationResult(false)
	case "item/permissions/requestApproval":
		res.Result = map[string]any{
			"permissions": map[string]any{},
			"scope":       "turn",
		}
	default:
		res.Error = methodNotFound(m.Method)
	}
	// A failed write means that the process is gone. The reader sees
	// the end of stdout next.
	_ = c.write(res)
}

// approvalCall returns the tool call that the approval request m asks
// about: the call of its item, or for a command, a call from the
// parameters of m if the item is not known. A file change request has
// no changes, so approvalCall reports false for a file change with an
// unknown item.
func (c *conn) approvalCall(m message) (ai.ToolCall, bool) {
	var p approvalParams
	_ = json.Unmarshal(m.Params, &p)

	c.itemsMu.Lock()
	call, ok := c.items[p.ItemID]
	c.itemsMu.Unlock()
	if ok {
		return call, true
	}
	if m.Method == methodFileChangeApproval {
		return ai.ToolCall{}, false
	}
	return toolCall(item{
		Type:    itemCommandExecution,
		ID:      p.ItemID,
		Command: p.Command,
	})
}

// methodNotFound returns the error of a request that gopi does not
// handle.
func methodNotFound(method string) *rpcError {
	return &rpcError{
		Code:    errMethodNotFound,
		Message: "codex: gopi does not handle " + method,
	}
}

// mcpApprovalCall returns the MCP tool call that the elicitation m asks
// about. isApproval is false if m is not the approval of an MCP tool
// call. The request names only the server, so the call is the tool
// item of the server that started and that no request named yet. If
// more than one such item is open, the arguments and the quoted tool
// name in the message of m pick it. known is false if no item matches,
// or if the items that match are not the same call.
func (c *conn) mcpApprovalCall(m message) (call ai.ToolCall, isApproval, known bool) {
	var p elicitationParams
	_ = json.Unmarshal(m.Params, &p)
	if p.Meta.Kind != approvalKindMCPToolCall {
		return ai.ToolCall{}, false, false
	}
	prefix := tool.MCPName(p.ServerName, "")

	c.itemsMu.Lock()
	defer c.itemsMu.Unlock()
	var open []ai.ToolCall
	for id, call := range c.items {
		if !c.asked[id] && strings.HasPrefix(call.Name, prefix) {
			open = append(open, call)
		}
	}
	if len(open) > 1 && len(p.Meta.ToolParams) > 0 {
		open = slices.DeleteFunc(open, func(call ai.ToolCall) bool {
			return !jsonEqual(call.Input, p.Meta.ToolParams)
		})
	}
	if len(open) > 1 {
		open = slices.DeleteFunc(open, func(call ai.ToolCall) bool {
			quoted := strconv.Quote(strings.TrimPrefix(call.Name, prefix))
			return !strings.Contains(p.Message, quoted)
		})
	}
	if len(open) == 0 {
		return ai.ToolCall{}, true, false
	}
	first := open[0]
	for _, call := range open[1:] {
		same := call.Name == first.Name && jsonEqual(call.Input, first.Input)
		if !same {
			return ai.ToolCall{}, true, false
		}
	}
	c.asked[first.ID] = true
	return first, true, true
}

// jsonEqual reports whether a and b hold the same JSON value.
func jsonEqual(a, b json.RawMessage) bool {
	var va, vb any
	if json.Unmarshal(a, &va) != nil || json.Unmarshal(b, &vb) != nil {
		return false
	}
	return reflect.DeepEqual(va, vb)
}

// approvalReason returns the reason of the approval request m, or "".
func approvalReason(m message) string {
	var p approvalParams
	_ = json.Unmarshal(m.Params, &p)
	return p.Reason
}

// decide sends the decision on call, as the response to the request
// id, with reason in the request. result gives the result of the
// response for the decision. The checks decide first, then the approve
// function. If the function fails, or the decision changes the input,
// the agent declines.
func (c *conn) decide(id json.RawMessage, call ai.ToolCall, reason string, result func(allowed bool) any) {
	_ = c.write(response{
		ID:     id,
		Result: result(c.allows(call, reason)),
	})
}

// allows reports whether call can run. The checks of a guarded config
// come first, as [checks.run] says. A call that the checks do not
// decide goes to the approve function. Without the function, the call
// does not run.
func (c *conn) allows(call ai.ToolCall, reason string) bool {
	// Codex sends no type of check. gopi finds the safety check with
	// its list of protected paths.
	safety := permission.EditsProtected(call, c.dir)
	if c.checks != nil {
		allowed, decided := c.checks.run(c.ctx, c.approve, call)
		if decided {
			return allowed
		}
	}
	if c.approve == nil {
		return false
	}
	req := agent.ApprovalRequest{
		Call:   call,
		Reason: reason,
		Safety: safety,
	}
	d, err := c.approve(c.ctx, req)
	// An Always decision accepts only this call. The caller keeps the
	// rule of Always, as the host does.
	return err == nil && d.Allow && d.Input == nil
}

// checks are the checks of a guarded config at each approval request.
type checks struct {
	// hooks are the hooks of the config. Only the BeforeTool hooks run.
	hooks []agent.Hook
	// state gives the state of the agent to the hooks.
	state func() agent.State
	// answer is the policy of gopi that decides a call that the hooks
	// pass. See [answerPolicy].
	answer permission.Policy
}

// run checks call, and reports whether it can run. decided is false if
// the approve function must decide. A Deny rule that matches the call
// declines it. Then the BeforeTool hooks check the call, as
// [agent.RunBeforeTool] runs them, with approve for an Ask. A hook that
// denies the call, or that changes it, declines the call, because Codex
// cannot change the input of a call. Then the mode of answer runs a
// call that it allows, and asks approve about the rest.
//
// The policy "untrusted" runs an accepted command with no sandbox. So
// the mode of answer accepts a command only in [permission.Bypass], and
// a read-only command, as the policy of gopi decides it.
func (k *checks) run(ctx context.Context, approve agent.ApproveFunc, call ai.ToolCall) (allowed, decided bool) {
	d := k.answer.Decide(call)
	if d.Match == permission.DenyMatch {
		return false, true
	}
	if len(k.hooks) > 0 {
		next, err := agent.RunBeforeTool(ctx, k.hooks, k.state, approve, call)
		if err != nil {
			return false, true
		}
		if !bytes.Equal(next.Input, call.Input) {
			return false, true
		}
	}
	if d.Match == permission.AllowMatch {
		return true, true
	}
	return false, false
}

// The decisions of an approval response, and the actions of an
// elicitation response.
const (
	decisionDecline = "decline"
	decisionAccept  = "accept"
)

// decision returns the decision of an approval response, or the action
// of an elicitation response.
func decision(allowed bool) string {
	if allowed {
		return decisionAccept
	}
	return decisionDecline
}

// decisionResult returns the result of an approval response.
func decisionResult(allowed bool) any {
	return map[string]string{"decision": decision(allowed)}
}

// elicitationResult returns the result of an elicitation response to
// the approval of an MCP tool call. An accept with no content and no
// persist key in _meta approves only this call.
func elicitationResult(allowed bool) any {
	return map[string]string{"action": decision(allowed)}
}

// write sends one line to the process.
func (c *conn) write(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	c.mu.Lock()
	err = c.p.Write(data)
	c.mu.Unlock()
	if err != nil {
		return fmt.Errorf("codex: %w", err)
	}
	return nil
}

// request sends a request and returns its ID. It does not wait for the
// response.
func (c *conn) request(method string, params any) (int64, error) {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.mu.Unlock()
	err := c.write(request{
		ID:     id,
		Method: method,
		Params: params,
	})
	return id, err
}

// call sends a request and waits for its response. It drops the
// notifications that arrive first.
func (c *conn) call(ctx context.Context, method string, params, result any) error {
	id, err := c.request(method, params)
	if err != nil {
		return err
	}
	for {
		// A select picks at random when both cases are ready, so a
		// canceled ctx wins over a message that is already there.
		if err := ctx.Err(); err != nil {
			return err
		}
		var m message
		select {
		case msg, ok := <-c.inbox:
			if !ok {
				return c.exitErr()
			}
			m = msg
		case <-ctx.Done():
			return ctx.Err()
		}
		if !m.isResponse(id) {
			continue
		}
		if m.Error != nil {
			return fmt.Errorf("codex: %s: %w", method, m.Error)
		}
		return json.Unmarshal(m.Result, result)
	}
}

// initialize initializes the connection.
func (c *conn) initialize(ctx context.Context) error {
	init := initializeParams{
		ClientInfo: clientInfo{
			Name:    clientName,
			Title:   clientName,
			Version: clientVersion,
		},
	}
	var initResult json.RawMessage
	if err := c.call(ctx, "initialize", init, &initResult); err != nil {
		return err
	}
	return c.write(notification{Method: "initialized"})
}

// inject appends a developer message with text to the history of the
// thread, through thread/inject_items. The message goes in its place, so
// the cached start of the thread stays.
func (c *conn) inject(ctx context.Context, thread, text string) error {
	params := injectParams{
		ThreadID: thread,
		Items: []injectItem{{
			Type: "message",
			Role: "developer",
			Content: []injectContent{{
				Type: "input_text",
				Text: text,
			}},
		}},
	}
	var res struct{}
	return c.call(ctx, "thread/inject_items", params, &res)
}

// methodSkillRoots adds the folders of skills of a connection. An older
// CLI does not have it.
const methodSkillRoots = "skills/extraRoots/set"

// unknownMethod reports whether err says that the CLI has no method.
// Codex 0.163 gives errInvalidRequest and the text "unknown variant" for
// such a method.
func unknownMethod(err error, method string) bool {
	var rpc *rpcError
	if !errors.As(err, &rpc) {
		return false
	}
	text := "unknown variant `" + method + "`"
	invalid := rpc.Code == errInvalidRequest && strings.Contains(rpc.Message, text)
	return rpc.Code == errMethodNotFound || invalid
}

// setSkillRoot adds the folder skillRoot of the gopi skills to the
// connection. An empty skillRoot adds nothing.
func (c *conn) setSkillRoot(ctx context.Context, skillRoot string) error {
	if skillRoot == "" {
		return nil
	}
	roots := skillRootsParams{ExtraRoots: []string{skillRoot}}
	var result json.RawMessage
	err := c.call(ctx, methodSkillRoots, roots, &result)
	if unknownMethod(err, methodSkillRoots) {
		return fmt.Errorf("%w: the config field Defs: %w", errors.ErrUnsupported, err)
	}
	if err != nil {
		return fmt.Errorf("codex: set the skill roots: %w", err)
	}
	return nil
}

// handshake initializes the connection, then opens the thread with
// method: thread/start, thread/resume, or thread/fork.
func (c *conn) handshake(ctx context.Context, method string, params threadParams, skillRoot string) (threadResult, error) {
	var res threadResult
	if err := c.initialize(ctx); err != nil {
		return res, err
	}
	if err := c.setSkillRoot(ctx, skillRoot); err != nil {
		return res, err
	}
	err := c.call(ctx, method, params, &res)
	return res, err
}

// alive reports whether stdout is still open.
func (c *conn) alive() bool {
	select {
	case <-c.exited:
		return false
	default:
		return true
	}
}

// close stops the reader and stops the process. See
// [cliproc.Proc.Stop], which reads stdout, so that the server does not
// block on a full pipe.
func (c *conn) close() error {
	c.stop()
	return c.p.Stop()
}

// kill stops the process at once.
func (c *conn) kill() {
	c.stop()
	c.p.Kill()
}

// stop ends the reader and the ctx of the approve function.
func (c *conn) stop() {
	c.doneOnce.Do(func() {
		close(c.done)
		c.cancel()
	})
}

// isResponse reports whether m is the response to the request id.
func (m message) isResponse(id int64) bool {
	if m.Method != "" || len(m.ID) == 0 {
		return false
	}
	return strings.TrimSpace(string(m.ID)) == strconv.FormatInt(id, 10)
}
