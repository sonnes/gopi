package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/internal/clihook"
	"github.com/sonnes/gopi/pkg/agent/internal/cliproc"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/tool"
)

// inboxSize is the number of messages that the reader holds for the
// run before it waits.
const inboxSize = 64

// conn is a JSON-RPC connection to one ACP agent. One reader goroutine
// reads the lines of stdout. It answers the requests of the agent and
// sends every other message to inbox, in order. The run reads inbox.
type conn struct {
	// name starts each error.
	name string
	p    *cliproc.Proc

	// mu guards writes to stdin and nextID.
	mu     sync.Mutex
	nextID int64

	// inbox carries responses and notifications. The reader closes it
	// when stdout ends.
	inbox chan message
	// exited is closed when stdout ends.
	exited chan struct{}
	// done is closed by stop, so that the reader stops.
	done     chan struct{}
	doneOnce sync.Once

	// approve answers the permission requests, or is nil.
	approve agent.ApproveFunc
	// hooks are the BeforeTool hooks that check each call of a
	// permission request before approve.
	hooks []agent.Hook
	// deny are the Deny rules of the config. A rule with content
	// rejects each call of a permission request that it matches.
	deny []string
	// mode is the mode of gopi that answers a permission request
	// after the checks. See [conn.ask].
	mode permission.Mode
	// state gives the state of the agent to the hooks.
	state func() agent.State
	// dir is the working directory of the session. The safety check of
	// an approval reads it.
	dir string
	// toolCall maps a tool call of the agent to a gopi name and input.
	toolCall toolCallFunc
	// inputKeys maps an input key of the agent to a key of gopi, for
	// the call of a permission question.
	inputKeys map[string]string
	// ctx ends when the reader stops.
	ctx    context.Context
	cancel context.CancelFunc

	// runMu guards runCtx.
	runMu sync.Mutex
	// runCtx is the context of the active run, or nil. The approve
	// function gets a context that ends with it and with ctx, so a
	// cancel of the run ends a question.
	runCtx context.Context

	// callsMu guards calls.
	callsMu sync.Mutex
	// calls holds the fields of each tool_call that did not end, by its
	// ID, with the fields of its later updates. A permission request
	// names its tool call, so the approve function gets the input that
	// the agent sent last.
	calls map[string]toolCallFields
	// answers holds the tool result of each question call whose form
	// has an answer, by the ID of the call, until the turn ends the
	// call. callsMu guards it. The agent ends a question call with no
	// output.
	answers map[string]ai.ToolResult
	// commands is the last list of commands of the agent, or nil if it
	// sent none. callsMu guards it. The agent can list its commands
	// during a call of the setup, which drops each notification.
	commands []command
}

// dial starts the reader of p.
func dial(name string, p cliproc.Pipes, cfg config) *conn {
	ctx, cancel := context.WithCancel(context.Background())
	if cfg.state == nil {
		cfg.state = func() agent.State { return agent.State{} }
	}
	c := &conn{
		name:      name,
		p:         cliproc.Open(p),
		inbox:     make(chan message, inboxSize),
		exited:    make(chan struct{}),
		done:      make(chan struct{}),
		approve:   cfg.Approve,
		hooks:     cfg.Hooks,
		deny:      cfg.Deny,
		mode:      cfg.answer,
		state:     cfg.state,
		dir:       cfg.Dir,
		toolCall:  cfg.toolCall,
		inputKeys: cfg.inputKeys,
		ctx:       ctx,
		cancel:    cancel,
		calls:     make(map[string]toolCallFields),
		answers:   make(map[string]ai.ToolResult),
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
		if m.isRequest() && !c.forTurn(&m) {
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

// track keeps the call of each tool_call update until its update with
// a final status, so a permission request finds its call. A tool_call
// with a final status is not kept.
func (c *conn) track(m message) {
	if m.Method != methodUpdate {
		return
	}
	var p updateParams
	if err := json.Unmarshal(m.Params, &p); err != nil {
		return
	}
	u := p.Update
	c.callsMu.Lock()
	defer c.callsMu.Unlock()
	if u.SessionUpdate == updateCommands {
		c.commands = u.AvailableCommands
		return
	}
	toolUpdate := u.SessionUpdate == updateToolCall || u.SessionUpdate == updateTool
	if !toolUpdate {
		return
	}
	if final(u.Status) {
		delete(c.calls, u.ToolCallID)
		return
	}
	if u.SessionUpdate == updateToolCall {
		c.calls[u.ToolCallID] = u.toolCallFields
		return
	}
	if old, ok := c.calls[u.ToolCallID]; ok {
		c.calls[u.ToolCallID] = merge(old, u.toolCallFields)
	}
}

// listedCommands returns the last list of commands of the agent, or nil
// if it sent none.
func (c *conn) listedCommands() []command {
	c.callsMu.Lock()
	defer c.callsMu.Unlock()
	return c.commands
}

// forgetCalls drops each call that track keeps. A replay of
// session/load sends the calls of the session again, and a call that
// the replay leaves open never gets its final update.
func (c *conn) forgetCalls() {
	c.callsMu.Lock()
	defer c.callsMu.Unlock()
	clear(c.calls)
	clear(c.answers)
}

// merge returns the fields of a call with each field of next that is
// not empty: the raw input, the title, the name, and the kind.
func merge(old, next toolCallFields) toolCallFields {
	if !emptyJSON(next.RawInput) {
		old.RawInput = next.RawInput
	}
	if next.Title != "" {
		old.Title = next.Title
	}
	if next.Name != "" {
		old.Name = next.Name
	}
	if next.Kind != "" {
		old.Kind = next.Kind
	}
	return old
}

// forTurn reports whether the turn answers the request m: a permission
// request or a form while a turn is active. It sets the context of the
// turn on m. The turn starts the calls of its open message before the
// question, so a host sees the start of a call before the question
// about it.
func (c *conn) forTurn(m *message) bool {
	if m.Method != methodPermission && m.Method != methodElicit {
		return false
	}
	c.runMu.Lock()
	m.run = c.runCtx
	c.runMu.Unlock()
	return m.run != nil
}

// answerQueued answers each request that waits in the inbox, as
// [conn.answer] does, and drops the other messages. A turn calls it
// when it ends, so that a request that came after the end of the turn
// gets its answer before the next prompt, and the agent does not wait.
// It does not block.
func (c *conn) answerQueued() {
	for {
		select {
		case m, ok := <-c.inbox:
			if !ok {
				return
			}
			if m.isRequest() {
				c.answer(m)
			}
		default:
			return
		}
	}
}

// answer responds to a request of the agent that no turn answers. A
// permission request with no turn gets the outcome cancelled, and a
// form gets the action cancel. Every other request gets a
// method-not-found error.
func (c *conn) answer(m message) {
	switch m.Method {
	case methodPermission:
		// With no turn, decide does not ask, so it does not block.
		c.decide(nil, m)
		return
	case methodElicit:
		c.elicit(nil, m)
		return
	}
	// A failed write means that the process is gone. The reader sees the
	// end of stdout next.
	_ = c.write(response{
		JSONRPC: jsonrpcVersion,
		ID:      m.ID,
		Error: &rpcError{
			Code:    errMethodNotFound,
			Message: "gopi does not handle " + m.Method,
		},
	})
}

// decide answers the permission request m with the decision of the
// approve function. run is the context of the turn that got m, or nil
// if no turn was active. Without a function, the request is rejected. A
// decision that changes the input is rejected, because ACP cannot
// change the input of a call. If no turn was active, or if the turn
// ended before or during the question, the answer is the outcome
// cancelled, whatever the decision, as ACP asks after session/cancel.
func (c *conn) decide(run context.Context, m message) {
	var p permissionParams
	_ = json.Unmarshal(m.Params, &p)

	ctx, cancel := c.approveCtx(run)
	defer cancel()
	outcome := permissionOutcome{Outcome: outcomeSelected}
	allow := false
	if ctx.Err() == nil {
		allow, _ = c.ask(ctx, p)
	}
	switch {
	case ctx.Err() != nil:
		outcome = permissionOutcome{Outcome: outcomeCancelled}
	case allow:
		outcome.OptionID = pick(p.Options, optionAllowOnce, optionAllowAlways)
	default:
		outcome.OptionID = pick(p.Options, optionRejectOnce, optionRejectAlways)
	}
	if outcome.Outcome == outcomeSelected && outcome.OptionID == "" {
		outcome = permissionOutcome{Outcome: outcomeCancelled}
	}
	_ = c.write(response{
		JSONRPC: jsonrpcVersion,
		ID:      m.ID,
		Result:  permissionResult{Outcome: outcome},
	})
}

// ask reports whether the call of p can run. An Always decision allows
// only this call, because the host keeps the rule of Always. So gopi
// stays the one owner of the rules. An agent that offers only
// allow_always keeps a rule of its own after an allow.
//
// The checks come first. A Deny rule with content that matches the call
// rejects it. Then the BeforeTool hooks check the call, as
// [agent.RunBeforeTool] runs them. A hook that denies the call, or that
// changes it, rejects the call, because ACP cannot change the input of
// a call. Then the mode of gopi decides, as [conn.runs] says. A call
// that the mode does not run goes to the approve function.
func (c *conn) ask(ctx context.Context, p permissionParams) (bool, error) {
	call, title := c.permissionCall(p.ToolCall)
	match, _, err := permission.Rules{Deny: c.deny}.Check(call, c.dir)
	if err != nil || match == permission.DenyMatch {
		return false, err
	}
	if len(c.hooks) > 0 {
		next, err := agent.RunBeforeTool(ctx, c.hooks, c.state, c.approve, call)
		if err != nil {
			return false, err
		}
		changed := next.Name != call.Name || !clihook.SameInput(next.Input, call.Input)
		if changed {
			return false, nil
		}
	}
	safety := permission.EditsProtected(call, c.dir)
	if c.runs(call, safety) {
		return true, nil
	}
	if c.approve == nil {
		return false, nil
	}
	req := agent.ApprovalRequest{
		Call:   call,
		Reason: title,
		Safety: safety,
	}
	d, err := c.approve(ctx, req)
	if err != nil {
		return false, err
	}
	return d.Allow && d.Input == nil, nil
}

// runs reports whether the mode of gopi runs call with no question to
// the approve function. [permission.Bypass] runs each call.
// [permission.AcceptEdits] runs a read and an edit, except an edit of a
// protected path, which safety reports. [permission.Default] runs no
// call, because the agent in this mode asks only about the calls that
// the mode Default of gopi asks about, or about fewer.
func (c *conn) runs(call ai.ToolCall, safety bool) bool {
	switch c.mode {
	case permission.Bypass:
		return true
	case permission.AcceptEdits:
		kind := kindOf(call.Name)
		readOrEdit := kind == tool.KindRead || kind == tool.KindEdit
		return readOrEdit && !safety
	}
	return false
}

// kindOf returns the kind of the well-known tool with the gopi name, or
// [tool.KindOther].
func kindOf(name string) tool.Kind {
	k, ok := tool.Lookup(name)
	if !ok || k.Name != name {
		return tool.KindOther
	}
	return k.Kind
}

// setRun sets the context of the active run, or nil after the run.
func (c *conn) setRun(ctx context.Context) {
	c.runMu.Lock()
	c.runCtx = ctx
	c.runMu.Unlock()
}

// approveCtx returns the context of a question to the approve
// function. It ends when the connection stops, or when the turn of run
// ends. With no run, it has already ended.
func (c *conn) approveCtx(run context.Context) (context.Context, context.CancelFunc) {
	if run == nil {
		ctx, cancel := context.WithCancel(c.ctx)
		cancel()
		return ctx, cancel
	}
	ctx, cancel := context.WithCancel(run)
	stop := context.AfterFunc(c.ctx, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

// permissionCall returns the call that a permission request asks
// about: the fields of its tool_call and of its updates, with each field
// of the request that is not empty. A request for a tool_call that is
// not known gives the call of its own fields. It also returns the
// title of the merged fields, which is the reason of the question.
func (c *conn) permissionCall(tc permissionToolCall) (ai.ToolCall, string) {
	c.callsMu.Lock()
	fields, ok := c.calls[tc.ToolCallID]
	c.callsMu.Unlock()
	if ok {
		fields = merge(fields, tc.toolCallFields)
	} else {
		fields = tc.toolCallFields
	}
	call := toolCall(fields, c.toolCall)
	call.Input = withKeys(call.Input, c.inputKeys)
	return call, fields.Title
}

// withKeys returns the object input with the key of gopi of each key of
// the agent in keys, if input has the key of the agent and not the key
// of gopi. Input that is not an object, or that gets no key, stays as
// it is.
func withKeys(input json.RawMessage, keys map[string]string) json.RawMessage {
	if len(keys) == 0 {
		return input
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(input, &fields); err != nil {
		return input
	}
	added := false
	for from, to := range keys {
		v, ok := fields[from]
		_, has := fields[to]
		if ok && !has {
			fields[to] = v
			added = true
		}
	}
	if !added {
		return input
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return input
	}
	return out
}

// pick returns the ID of the first option of the first kind in kinds
// that options has, or "" if it has none.
func pick(options []permissionOption, kinds ...string) string {
	for _, kind := range kinds {
		for _, o := range options {
			if o.Kind == kind {
				return o.OptionID
			}
		}
	}
	return ""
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
		return fmt.Errorf("%s: %w", c.name, err)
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
		JSONRPC: jsonrpcVersion,
		ID:      id,
		Method:  method,
		Params:  params,
	})
	return id, err
}

// notify sends a notification.
func (c *conn) notify(method string, params any) error {
	return c.write(request{
		JSONRPC: jsonrpcVersion,
		Method:  method,
		Params:  params,
	})
}

// call sends a request and waits for its response. It drops the
// notifications that arrive first.
func (c *conn) call(ctx context.Context, method string, params, result any) error {
	return c.callEach(ctx, method, params, result, nil)
}

// callEach is [conn.call], and it gives each notification that arrives
// before the response to note, if note is not nil.
func (c *conn) callEach(ctx context.Context, method string, params, result any, note func(message)) error {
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
		if m.isResponse(id) {
			return c.result(method, m, result)
		}
		if m.isRequest() {
			c.answer(m)
			continue
		}
		if note != nil && m.Method != "" {
			note(m)
		}
	}
}

// result decodes the response m to method into result. The error of
// [errAuthRequired] wraps [agent.ErrNotLoggedIn].
func (c *conn) result(method string, m message, result any) error {
	if m.Error != nil {
		if m.Error.Code == errAuthRequired {
			return fmt.Errorf("%s: %s: %w: %w", c.name, method, agent.ErrNotLoggedIn, m.Error)
		}
		return fmt.Errorf("%s: %s: %w", c.name, method, m.Error)
	}
	if result == nil || len(m.Result) == 0 {
		return nil
	}
	return json.Unmarshal(m.Result, result)
}

// initialize initializes the connection, and fails if the agent speaks
// another version of ACP. With a method, it then calls authenticate. It
// returns the capabilities of the agent.
func (c *conn) initialize(ctx context.Context, authMethod string) (agentCapabilities, error) {
	params := initializeParams{
		ProtocolVersion: protocolVersion,
		ClientInfo: clientInfo{
			Name:    clientName,
			Version: clientVersion,
		},
	}
	var res initializeResult
	if err := c.call(ctx, methodInitialize, params, &res); err != nil {
		return agentCapabilities{}, err
	}
	if res.ProtocolVersion != protocolVersion {
		return agentCapabilities{}, fmt.Errorf(
			"%s: the agent speaks ACP protocol version %d, and gopi speaks %d: %w",
			c.name,
			res.ProtocolVersion,
			protocolVersion,
			errors.ErrUnsupported,
		)
	}
	if authMethod == "" {
		return res.AgentCapabilities, nil
	}
	auth := authenticateParams{MethodID: authMethod}
	if err := c.call(ctx, methodAuthenticate, auth, nil); err != nil {
		return agentCapabilities{}, err
	}
	return res.AgentCapabilities, nil
}

// exitErr returns the error for a process whose stdout ended.
func (c *conn) exitErr() error {
	return fmt.Errorf("%s: %w", c.name, c.p.Exited())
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
// [cliproc.Proc.Stop].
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
