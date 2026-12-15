package acp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"

	"github.com/sonnes/gopi/pkg/agent/internal/cliagent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/tool"
)

// unfinishedText is the result of a call that has no final status at
// the end of the turn.
const unfinishedText = "the turn ended before the tool completed"

// imageNote is the text block of a prompt that has no text. The
// Antigravity CLI replays no user chunk for an image, so a prompt with
// no text block would not count as a turn in the replay of a fork.
const imageNote = "[An image with no text.]"

// textSeparator joins the parts of the system text.
const textSeparator = "\n\n"

// turn is one session/prompt of a run. It maps each session/update to
// the events and the messages of the emitter. The emitter holds the
// open assistant message.
type turn struct {
	conn      *conn
	emitter   *cliagent.Emitter
	sessionID string
	model     string
	toolCall  toolCallFunc
	// toolResult gives the result of a finished call, or is nil.
	toolResult toolResultFunc
	// turnCheck checks the turn after the result of the prompt, or is
	// nil.
	turnCheck turnCheckFunc
	// commands gets each list of the commands of the agent, or is nil.
	commands func([]command)
	// used is the last count of the tokens in the context of the
	// session, from a usage_update, or 0 if the turn got none.
	used int

	// blocks is the number of content blocks of the open message.
	blocks int
	// kind is the update kind of the last block, or "" if the open
	// message has no block that streams.
	kind string
	// dead reports that the process does not serve the next run, such as
	// after a cancel that the agent did not end.
	dead bool
	// rejected reports that the agent did not take the prompt: the
	// request did not reach it, or it answered -32602.
	rejected bool
	// pending are the calls of the open message that have no start
	// event yet, in order. The message stays open across consecutive
	// tool_call updates, so one message holds the calls that overlap.
	pending []ai.ToolCall
	// index maps the ID of each pending call to its block in the open
	// message.
	index map[string]int
	// fields maps the ID of each pending call to its merged wire fields.
	fields map[string]toolCallFields
	// seen holds the ID of each call of the turn, so a tool_call that
	// comes again does not start the call again.
	seen map[string]bool
	// acpNames holds the ACP name and kind of each call of the turn, by
	// its ID, for the toolResult function. An update with the final
	// status can leave them out.
	acpNames map[string]toolCallFields
	// open are the IDs of the calls that started and have no result,
	// in the order of their start.
	open []string
	// queue holds the updates that wait for the open calls to end: a
	// chunk, a tool_call, and the result of a call that did not start.
	queue []update
}

// run sends the prompt, and maps the updates until the result of the
// prompt. It returns the usage of the turn. If ctx ends, run sends
// session/cancel, and waits [cliagent.InterruptTimeout] for the result.
// A question of the agent ends when the turn ends.
func (t *turn) run(ctx context.Context, prompt []contentBlock) (ai.Usage, error) {
	// A question of the agent ends with the turn, also when the agent
	// ends the turn while the approve function waits.
	turnCtx, endTurn := context.WithCancel(ctx)
	t.conn.setRun(turnCtx)
	defer func() {
		t.conn.setRun(nil)
		endTurn()
		// A call with no final status never ends, so the connection
		// forgets the calls of the turn.
		t.conn.forgetCalls()
	}()
	params := promptParams{
		SessionID: t.sessionID,
		Prompt:    prompt,
	}
	id, err := t.conn.request(methodPrompt, params)
	if err != nil {
		t.dead = true
		t.rejected = true
		return ai.Usage{}, err
	}
	stop := cliagent.Watch(ctx)
	for {
		select {
		case m, ok := <-t.conn.inbox:
			if !ok {
				t.dead = true
				if ctx.Err() == nil {
					return ai.Usage{}, t.conn.exitErr()
				}
				// The agent exited after the cancel, so the run ends
				// as a cancel, with the text so far.
				t.queue = nil
				if err := t.flush(ctx); err != nil {
					return ai.Usage{}, err
				}
				return ai.Usage{}, t.end(ctx, ai.StopReasonAborted, ctx.Err())
			}
			if m.isResponse(id) {
				return t.finish(ctx, m)
			}
			if err := t.apply(ctx, m); err != nil {
				// The turn goes on in the agent, and the log lost a
				// message, so the process does not serve the next run.
				t.dead = true
				return ai.Usage{}, err
			}
		case <-stop.Done:
			stop.Fire()
			cancel := cancelParams{SessionID: t.sessionID}
			if err := t.conn.notify(methodCancel, cancel); err != nil {
				t.dead = true
				return ai.Usage{}, ctx.Err()
			}
		case <-stop.Deadline:
			t.dead = true
			t.queue = nil
			if err := t.flush(ctx); err != nil {
				return ai.Usage{}, err
			}
			return ai.Usage{}, t.end(ctx, ai.StopReasonAborted, ctx.Err())
		}
	}
}

// finish ends the turn with the result m of session/prompt. Each call
// with no result gets the error result [unfinishedText], and then the
// queue replays. A cancelled turn drops the queue, and the emitter ends
// the open calls.
func (t *turn) finish(ctx context.Context, m message) (ai.Usage, error) {
	var res promptResult
	if err := t.conn.result(methodPrompt, m, &res); err != nil {
		t.rejected = m.Error != nil && m.Error.Code == errInvalidParams
		return ai.Usage{}, err
	}
	if ctx.Err() != nil {
		t.queue = nil
	}
	for {
		if err := t.flush(ctx); err != nil {
			return ai.Usage{}, err
		}
		if ctx.Err() != nil || len(t.open) == 0 {
			break
		}
		if err := t.endUnfinished(ctx); err != nil {
			return ai.Usage{}, err
		}
	}
	reason := stopReason(res.StopReason)
	var runErr error
	if ctx.Err() != nil {
		reason = ai.StopReasonAborted
		runErr = ctx.Err()
	}
	reply := t.reply()
	if err := t.end(ctx, reason, nil); err != nil {
		return ai.Usage{}, err
	}
	if runErr == nil && t.turnCheck != nil {
		runErr = t.turnCheck(res.StopReason, reply)
	}
	return usage(res.Usage), runErr
}

// reply returns the content of the open message, or nil if no message
// is open.
func (t *turn) reply() []ai.Content {
	t.endBlock()
	p := t.emitter.Partial()
	if p == nil {
		return nil
	}
	return slices.Clone(p.Content)
}

// apply maps one notification of the agent. It ignores each other
// session and each kind of update that sends no event, such as plan
// and session_info_update. A usage_update keeps the count of the tokens
// in the context and sends no event, because the state of a CLI agent
// has no context size. An available_commands_update gives the list to
// the commands function.
func (t *turn) apply(ctx context.Context, m message) error {
	if m.Method == methodPermission || m.Method == methodElicit {
		return t.ask(ctx, m)
	}
	if m.Method != methodUpdate {
		return nil
	}
	var p updateParams
	if err := json.Unmarshal(m.Params, &p); err != nil {
		return nil
	}
	if p.SessionID != t.sessionID {
		return nil
	}
	return t.handle(ctx, p.Update)
}

// ask starts the calls of the open message, and then answers the
// permission request or the form m in its own goroutine, so that the
// turn goes on.
// A host, such as the terminal of gopi, can wait for the start of a
// call before it asks about the call. A call that waits in the queue
// starts when the open calls end.
func (t *turn) ask(ctx context.Context, m message) error {
	if err := t.flush(ctx); err != nil {
		return err
	}
	if m.Method == methodElicit {
		go t.conn.elicit(m.run, m)
		return nil
	}
	go t.conn.decide(m.run, m)
	return nil
}

// handle maps one update of the session. While a call is open, a chunk,
// a tool_call, and the result of a call that did not start wait in the
// queue. When the last open call ends, the queue replays. So the log
// has the result of each call before the next message, as the turn
// order of the loop needs.
func (t *turn) handle(ctx context.Context, u update) error {
	switch u.SessionUpdate {
	case updateMessage, updateThought:
		if err := t.flush(ctx); err != nil {
			return err
		}
		if len(t.open) > 0 {
			t.queue = append(t.queue, u)
			return nil
		}
		if u.SessionUpdate == updateThought {
			return t.chunk(u, ai.EventThinkStart, ai.EventThinkDelta)
		}
		return t.chunk(u, ai.EventTextStart, ai.EventTextDelta)
	case updateToolCall:
		if u.ToolCallID == "" {
			return nil
		}
		if t.seen[u.ToolCallID] {
			// A tool_call that comes again is an update of the call.
			u.SessionUpdate = updateTool
			return t.handle(ctx, u)
		}
		if len(t.open) > 0 {
			t.queue = append(t.queue, u)
			return nil
		}
		return t.startTool(ctx, u)
	case updateTool:
		if t.seen[u.ToolCallID] {
			t.acpNames[u.ToolCallID] = merge(t.acpNames[u.ToolCallID], u.toolCallFields)
		}
		if t.isPending(u.ToolCallID) {
			t.amend(u)
		}
		if !final(u.Status) {
			return nil
		}
		known := t.isPending(u.ToolCallID) || slices.Contains(t.open, u.ToolCallID)
		if known {
			return t.endTool(ctx, u)
		}
		if len(t.open) > 0 {
			t.queue = append(t.queue, u)
		}
		return nil
	case updateUsage:
		t.used = u.Used
	case updateCommands:
		if t.commands != nil {
			t.commands(u.AvailableCommands)
		}
	}
	return nil
}

// chunk appends the text of a chunk to the open message. A chunk of
// another kind than the last block starts a new block.
func (t *turn) chunk(u update, startType, deltaType ai.EventType) error {
	var block contentBlock
	if err := json.Unmarshal(u.Content, &block); err != nil || block.Text == "" {
		return nil
	}
	if t.kind != u.SessionUpdate {
		t.endBlock()
		t.kind = u.SessionUpdate
		t.blocks++
		t.emitter.Update(ai.Event{
			Type:         startType,
			ContentIndex: t.blocks - 1,
		})
	}
	t.emitter.Update(ai.Event{
		Type:         deltaType,
		ContentIndex: t.blocks - 1,
		Delta:        block.Text,
	})
	return nil
}

// startTool adds the call of u to the open message, and keeps it as
// pending. The message stays open, so a next tool_call joins it. An
// update with a final status also ends the call.
func (t *turn) startTool(ctx context.Context, u update) error {
	if t.seen == nil {
		t.seen = make(map[string]bool)
		t.index = make(map[string]int)
		t.fields = make(map[string]toolCallFields)
		t.acpNames = make(map[string]toolCallFields)
	}
	t.seen[u.ToolCallID] = true
	t.acpNames[u.ToolCallID] = u.toolCallFields
	t.index[u.ToolCallID] = t.blocks
	t.fields[u.ToolCallID] = u.toolCallFields
	t.endBlock()
	tc := toolCall(u.toolCallFields, t.toolCall)
	t.emitter.Update(ai.Event{
		Type:         ai.EventToolEnd,
		ContentIndex: t.blocks,
		ToolCall:     &tc,
	})
	t.blocks++
	t.kind = ""
	t.pending = append(t.pending, tc)
	return t.endTool(ctx, u)
}

// flush stores the open message with its pending calls, and sends the
// start of each call. With no pending call, flush does nothing.
func (t *turn) flush(ctx context.Context) error {
	if len(t.pending) == 0 {
		return nil
	}
	calls := t.pending
	t.pending = nil
	clear(t.index)
	clear(t.fields)
	if err := t.end(ctx, ai.StopReasonToolUse, nil); err != nil {
		return err
	}
	for _, tc := range calls {
		t.emitter.ToolStart(tc)
		t.open = append(t.open, tc.ID)
	}
	return nil
}

// amend merges the fields of u into the pending call of u, if u updates
// the raw input, the name, the kind, or the title. The call has not
// started, so its block in the open message changes.
func (t *turn) amend(u update) {
	if !hasCallFields(u.toolCallFields) {
		return
	}
	fields := merge(t.fields[u.ToolCallID], u.toolCallFields)
	t.fields[u.ToolCallID] = fields
	i := slices.IndexFunc(t.pending, func(tc ai.ToolCall) bool {
		return tc.ID == u.ToolCallID
	})
	tc := toolCall(fields, t.toolCall)
	t.pending[i] = tc
	t.emitter.Update(ai.Event{
		Type:         ai.EventToolEnd,
		ContentIndex: t.index[tc.ID],
		ToolCall:     &tc,
	})
}

// isPending reports whether the call id is in the open message.
func (t *turn) isPending(id string) bool {
	return slices.ContainsFunc(t.pending, func(tc ai.ToolCall) bool {
		return tc.ID == id
	})
}

// endTool stores the result of the call of u, if u has a final status.
// The first result ends the message of the pending calls.
func (t *turn) endTool(ctx context.Context, u update) error {
	if !final(u.Status) {
		return nil
	}
	if err := t.flush(ctx); err != nil {
		return err
	}
	return t.result(ctx, u.ToolCallID, t.finalResult(u))
}

// finalResult returns the result of the call of u, which has a final
// status: the answer of the form of the call, or the result of the
// toolResult function, or else the default result.
func (t *turn) finalResult(u update) ai.ToolResult {
	if r, ok := t.conn.takeAnswer(u.ToolCallID); ok {
		return r
	}
	if t.toolResult != nil {
		names := t.acpNames[u.ToolCallID]
		if r, ok := t.toolResult(names.Name, names.Kind, u.RawOutput); ok {
			return r
		}
	}
	return ai.ToolResult{
		Content: toolResult(u),
		IsError: u.Status == statusFailed,
	}
}

// endUnfinished gives the first open call the error result
// [unfinishedText].
func (t *turn) endUnfinished(ctx context.Context) error {
	result := ai.ToolResult{
		Content: []ai.Content{ai.Text{Text: unfinishedText}},
		IsError: true,
	}
	return t.result(ctx, t.open[0], result)
}

// result stores the result of the open call id. After the last open
// call, the queue replays.
func (t *turn) result(ctx context.Context, id string, result ai.ToolResult) error {
	t.open = slices.DeleteFunc(t.open, func(open string) bool {
		return open == id
	})
	if _, err := t.emitter.ToolEnd(ctx, id, result); err != nil {
		return err
	}
	if len(t.open) > 0 {
		return nil
	}
	queue := t.queue
	t.queue = nil
	for _, u := range queue {
		if err := t.handle(ctx, u); err != nil {
			return err
		}
	}
	return nil
}

// end stores the open assistant message with reason, then returns err.
// A message with no content is dropped.
func (t *turn) end(ctx context.Context, reason ai.StopReason, err error) error {
	t.endBlock()
	t.blocks = 0
	t.kind = ""
	p := t.emitter.Partial()
	if p == nil {
		return err
	}
	if len(p.Content) == 0 {
		t.emitter.Drop()
		return err
	}
	endErr := t.emitter.End(ctx, ai.Message{
		Role:       ai.RoleAssistant,
		Content:    p.Content,
		Model:      t.model,
		StopReason: reason,
	})
	if endErr != nil {
		return endErr
	}
	return err
}

// endBlock sends the end of the text or the thinking block that
// streams, with its whole content. A block with no stream does nothing.
func (t *turn) endBlock() {
	var endType ai.EventType
	switch t.kind {
	case updateMessage:
		endType = ai.EventTextEnd
	case updateThought:
		endType = ai.EventThinkEnd
	default:
		return
	}
	t.kind = ""
	p := t.emitter.Partial()
	i := t.blocks - 1
	if p == nil || i < 0 || i >= len(p.Content) {
		return
	}
	var content string
	switch c := p.Content[i].(type) {
	case ai.Text:
		content = c.Text
	case ai.ThinkingBlock:
		content = c.Thinking
	}
	t.emitter.Update(ai.Event{
		Type:         endType,
		ContentIndex: i,
		Content:      content,
	})
}

// final reports whether status ends a tool call.
func final(status string) bool {
	return status == statusCompleted || status == statusFailed
}

// hasCallFields reports whether f carries a non-empty raw input, title,
// name, or kind.
func hasCallFields(f toolCallFields) bool {
	return !emptyJSON(f.RawInput) ||
		f.Title != "" ||
		f.Name != "" ||
		f.Kind != ""
}

// toolCall returns the gopi call of the ACP call f. mapCall maps the
// name and the input of f; if mapCall is nil or returns "", the name
// comes from [defaultToolName]. An empty or null input becomes {}.
func toolCall(f toolCallFields, mapCall toolCallFunc) ai.ToolCall {
	input := normalizeInput(f.RawInput)
	var name string
	if mapCall != nil {
		name, input = mapCall(f.Name, f.Kind, input)
		input = normalizeInput(input)
	}
	if name == "" {
		name = defaultToolName(f.Name, f.Kind)
	}
	return ai.ToolCall{
		ID:    f.ToolCallID,
		Name:  name,
		Input: input,
	}
}

// normalizeInput returns input, or {} when input is empty or null.
func normalizeInput(input json.RawMessage) json.RawMessage {
	trimmed := strings.TrimSpace(string(input))
	if trimmed == "" || trimmed == "null" {
		return json.RawMessage(`{}`)
	}
	return input
}

// defaultToolCall maps a call with [defaultToolName] and keeps input.
func defaultToolCall(name, kind string, input json.RawMessage) (string, json.RawMessage) {
	return defaultToolName(name, kind), input
}

// kindNames maps an ACP tool kind to a gopi tool name.
var kindNames = map[string]string{
	"read":    tool.ReadFile,
	"edit":    tool.EditFile,
	"search":  tool.Grep,
	"execute": tool.Bash,
	"fetch":   tool.WebFetch,
}

// defaultToolName returns the gopi name of a tool of kind, or name for
// a kind with no gopi tool. A call with no name gets its kind.
func defaultToolName(name, kind string) string {
	if n, ok := kindNames[kind]; ok {
		return n
	}
	if name == "" {
		return kind
	}
	return name
}

// toolResult returns the result of the call of u: the raw output, or
// the text of its content. A content item with no text, such as an
// image, adds nothing. A raw output that is a JSON string gives its
// text. Another raw output gives its JSON. An empty raw output, such as
// the {} of an edit of the Antigravity CLI, counts as no raw output.
func toolResult(u update) []ai.Content {
	raw := u.RawOutput
	if !emptyJSON(raw) {
		var text string
		if err := json.Unmarshal(raw, &text); err == nil {
			return []ai.Content{ai.Text{Text: text}}
		}
		return []ai.Content{ai.Text{Text: string(raw)}}
	}
	var items []toolContent
	_ = json.Unmarshal(u.Content, &items)
	var parts []string
	for _, it := range items {
		switch it.Type {
		case "content":
			if it.Content.Text != "" {
				parts = append(parts, it.Content.Text)
			}
		case "diff":
			parts = append(parts, "Changed "+it.Path)
		}
	}
	if len(parts) == 0 {
		return nil
	}
	return []ai.Content{ai.Text{Text: strings.Join(parts, textSeparator)}}
}

// emptyJSON reports whether raw holds no value: nothing, null, "", {},
// or [].
func emptyJSON(raw json.RawMessage) bool {
	switch strings.Join(strings.Fields(string(raw)), "") {
	case "", "null", `""`, "{}", "[]":
		return true
	}
	return false
}

// stopReason maps the stop reason of a turn to the gopi stop reason.
func stopReason(s string) ai.StopReason {
	switch s {
	case stopMaxTokens, stopMaxTurnRequests:
		return ai.StopReasonLength
	case stopRefusal:
		return ai.StopReasonRefusal
	case stopCancelled:
		return ai.StopReasonAborted
	}
	return ai.StopReasonStop
}

// usage returns the usage of a turn. The fields of ACP do not overlap,
// as in [ai.Usage]: inputTokens leaves out the cached tokens, and
// outputTokens counts the thought tokens. So totalTokens is
// inputTokens + outputTokens + cachedReadTokens + cachedWriteTokens. A
// probe of agy acp 1.5.24 on 2026-12-04 gave 15228 + 179 + 10984 + 0 =
// 26391, with 138 thought tokens in the 179.
func usage(u *promptUsage) ai.Usage {
	if u == nil {
		return ai.Usage{}
	}
	return ai.Usage{
		Input:      u.InputTokens,
		Output:     u.OutputTokens,
		CacheRead:  u.CachedReadTokens,
		CacheWrite: u.CachedWriteTokens,
	}
}

// promptBlocks returns the blocks of a prompt: the system text, then
// the input. An image goes as an image block if images is true. A file
// of another type, and an image if images is false, becomes a text
// note. A prompt with no text block starts with [imageNote].
func promptBlocks(system string, input []ai.Content, images bool) []contentBlock {
	var out []contentBlock
	if system != "" {
		out = append(out, contentBlock{
			Type: "text",
			Text: system,
		})
	}
	for _, c := range input {
		switch c := c.(type) {
		case ai.Text:
			out = append(out, contentBlock{
				Type: "text",
				Text: c.Text,
			})
		case ai.File:
			out = append(out, fileBlock(c, images))
		}
	}
	if len(out) > 0 && textBlocks(out) == 0 {
		note := contentBlock{
			Type: "text",
			Text: imageNote,
		}
		out = append([]contentBlock{note}, out...)
	}
	return out
}

// fileBlock returns the image block of f, or a text note if f is not an
// image or if images is false.
func fileBlock(f ai.File, images bool) contentBlock {
	if !images || !strings.HasPrefix(f.MediaType, "image/") {
		return contentBlock{
			Type: "text",
			Text: cliagent.Unread(f).Text,
		}
	}
	return contentBlock{
		Type:     "image",
		Data:     base64.StdEncoding.EncodeToString(f.Data),
		MimeType: f.MediaType,
	}
}

// joinText joins the parts of the system text, or returns "".
func joinText(parts []string) string {
	return strings.Join(parts, textSeparator)
}
