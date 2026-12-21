package cliagent

import (
	"context"
	"errors"
	"sync"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/internal/partial"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/session"
)

// State is the [agent.State] of a CLI agent. It lives as long as the
// agent, and each event of a run changes it. It is safe for concurrent
// use.
type State struct {
	mu    sync.Mutex
	state agent.State
}

// NewState returns the state of an agent over log, from
// [agent.NewState].
func NewState(log *session.Log) *State {
	return &State{state: agent.NewState(log)}
}

// Get returns a copy of the state, with the log of the agent. The copy
// has no queues, so [agent.State.Steer] does nothing.
func (s *State) Get() agent.State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.Clip()
}

func (s *State) apply(e agent.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.Apply(e)
}

// start applies agent_start, or fails if a run is active. The check
// and the change are one step under the lock, so two runs never start
// together.
func (s *State) start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Running() {
		return errors.New("a run is active")
	}
	s.state.Apply(agent.EventAgentStart{})
	return nil
}

// Emitter sends the events of one run and writes its messages to the
// log. The run owns it, and calls its methods from one goroutine.
type Emitter struct {
	log   *session.Log
	state *State
	push  func(agent.Event)

	produced []ai.Message

	// turnNum is the number of the last turn that started.
	turnNum int
	inTurn  bool
	// turn holds the assistant message and the tool results of the open
	// turn.
	turn []ai.Message
	// msg is the open assistant message, or nil.
	msg *ai.Message
	// msgID is the entry ID of the open assistant message. Its events
	// carry it before the log stores the message.
	msgID string
	// tools holds the open tool calls, by call ID, in start order.
	tools []toolCall
	// usage is the sum of the usage of each assistant message that the
	// run ended, stored or not.
	usage ai.Usage
	// actor is the actor of each assistant message and tool result that
	// the emitter stores. [Emitter.Input] stores its entries as they
	// are.
	actor session.Actor

	// Ref is the [session.Entry.Ref] of each assistant message, tool
	// result, and compaction that the emitter stores next, also the
	// interrupted results of [Emitter.Finish]. A driver sets it before [Emitter.End] and
	// [Emitter.ToolEnd], and clears it when the point that it names
	// ends, so a later entry does not get an old Ref. [Emitter.Input]
	// stores its entries as they are.
	Ref string
}

// toolCall is a tool call that has a start event and no end event.
type toolCall struct {
	id   string
	name string
}

// NewEmitter returns an Emitter that writes to log, changes state, and
// sends events to push. A run of an agent gets its emitter from
// [Core.Start].
func NewEmitter(log *session.Log, state *State, push func(agent.Event)) *Emitter {
	return &Emitter{
		log:   log,
		state: state,
		push:  push,
	}
}

// Start sends agent_start. It fails with no event if a run of the same
// state is active. After Start, the run must end with
// [Emitter.Finish].
func (e *Emitter) Start() error {
	if err := e.state.start(); err != nil {
		return err
	}
	e.push(agent.EventAgentStart{})
	return nil
}

// Input opens turn 1 and stores the input of the run in it. Each
// message gets message_start and message_end after the store. An
// ephemeral message gets its events, and the log does not keep it. A
// custom entry is stored with no event.
func (e *Emitter) Input(ctx context.Context, input []session.Entry) error {
	e.openTurn()
	for _, en := range input {
		if en.Kind != "" {
			if err := e.commit(ctx, en); err != nil {
				return err
			}
			continue
		}
		err := e.commit(ctx, en,
			agent.EventMessageStart{Message: en.Message},
			agent.EventMessageEnd{
				Message:   en.Message,
				Ephemeral: en.Ephemeral,
			},
		)
		if err != nil {
			return err
		}
	}
	return nil
}

// CompactionStart sends compaction_start.
func (e *Emitter) CompactionStart() {
	e.emit(agent.EventCompactionStart{})
}

// Compaction stores the compaction that the CLI did, with [Emitter.Ref],
// and sends its event. The trigger of [agent.WithCompactTrigger] in ctx
// replaces the trigger of the CLI.
func (e *Emitter) Compaction(ctx context.Context, data session.Compaction) error {
	if trigger := agent.CompactTrigger(ctx); trigger != "" {
		data.Trigger = trigger
	}
	entry, err := session.Custom(session.KindCompaction, data)
	if err != nil {
		return err
	}
	entry.Ref = e.Ref
	return e.commit(ctx, entry, agent.EventCompaction{Compaction: data})
}

// CompactionFailed sends the event of a compaction that the CLI did not
// finish. The log stores nothing.
func (e *Emitter) CompactionFailed(data session.Compaction, msg string) {
	e.emit(agent.EventCompaction{Compaction: data, Error: msg})
}

// Update applies one model event to the open assistant message and
// sends message_update. If no assistant message is open, Update opens
// one first. See [Emitter.Begin].
func (e *Emitter) Update(evt ai.Event) {
	e.Begin()
	partial.Accumulate(e.msg, &evt)
	e.emit(agent.EventMessageUpdate{
		Message:        *partial.Snapshot(e.msg),
		AssistantEvent: evt,
		EntryID:        e.msgID,
	})
}

// Partial returns a copy of the open assistant message, or nil if no
// message is open.
func (e *Emitter) Partial() *ai.Message {
	if e.msg == nil {
		return nil
	}
	return partial.Snapshot(e.msg)
}

// Begin opens an assistant message and sends message_start. If a
// message is open, Begin does nothing. If the open turn already has an
// assistant message, Begin ends that turn and starts the next one.
func (e *Emitter) Begin() {
	if e.msg != nil {
		return
	}
	turnHasAssistant := len(e.turn) > 0
	if turnHasAssistant {
		e.endTurn()
	}
	e.openTurn()
	e.msg = &ai.Message{Role: ai.RoleAssistant}
	e.msgID = session.NewEntryID()
	e.emit(agent.EventMessageStart{
		Message: *partial.Snapshot(e.msg),
		EntryID: e.msgID,
	})
}

// End stores the final assistant message and sends message_end. If no
// message is open, End opens one first. If the store fails, the
// message_end has no content, and End returns the error.
func (e *Emitter) End(ctx context.Context, final ai.Message) error {
	e.Begin()
	final.Role = ai.RoleAssistant
	e.msg = nil
	e.usage = e.usage.Add(final.Usage)

	entry := session.NewEntry(final, session.By(e.actor))
	entry.ID = e.msgID
	entry.Ref = e.Ref
	if err := e.commit(ctx, entry, agent.EventMessageEnd{Message: final}); err != nil {
		e.emit(emptyEnd(final.Usage))
		return err
	}
	e.produced = append(e.produced, final)
	e.turn = append(e.turn, final)
	return nil
}

// Drop closes the open assistant message with a message_end that has
// no content, and does not store it. It is for a message that the log
// does not keep, such as a message with no content. If no message is
// open, Drop does nothing.
func (e *Emitter) Drop() {
	if e.msg == nil {
		return
	}
	e.usage = e.usage.Add(e.msg.Usage)
	e.emit(emptyEnd(e.msg.Usage))
	e.msg = nil
}

// Usage returns the sum of the usage of each assistant message that
// the run ended, stored or not. It is the usage of a run that fails
// before the CLI reports its own sum.
func (e *Emitter) Usage() ai.Usage { return e.usage }

// Subagent sends one subagent event: an [agent.EventSubagentStart],
// an [agent.EventSubagent], or an [agent.EventSubagentEnd]. The state
// ignores it, and the log stores nothing, because the child has its own
// session.
func (e *Emitter) Subagent(ev agent.Event) {
	e.emit(ev)
}

// ToolStart sends tool_execution_start for a call. The call must be in
// the last assistant message, which [Emitter.End] stored.
func (e *Emitter) ToolStart(tc ai.ToolCall) {
	e.tools = append(e.tools, toolCall{
		id:   tc.ID,
		name: tc.Name,
	})
	e.emit(agent.EventToolExecutionStart{
		ToolCallID: tc.ID,
		ToolName:   tc.Name,
		Args:       tc.Input,
	})
}

// ToolEnd sends tool_execution_end for the call with id, then stores
// the tool result message. If the call has no start event, ToolEnd
// does nothing and reports false, because a result without a call
// would break the log.
func (e *Emitter) ToolEnd(ctx context.Context, id string, result ai.ToolResult) (bool, error) {
	name, ok := e.closeTool(id)
	if !ok {
		return false, nil
	}
	e.emit(agent.EventToolExecutionEnd{
		ToolCallID: id,
		ToolName:   name,
		Result:     result,
	})

	msg := ai.ToolResultMessage(id, result.Content...)
	msg.IsError = result.IsError
	return true, e.result(ctx, msg)
}

// Finish ends the run. Every run that starts calls it once, on every
// exit. It closes what is open: an open assistant message gets a
// message_end with no content, and the log does not keep it. Each open
// tool call gets the result of [session.Interrupted], which the log
// stores, so the log has no call without a result. The open turn gets
// its turn_end. Then Finish sends agent_end with usage and the error
// of err.
//
// It returns the messages that the run stored, without the input, and
// err joined with any error of the store.
func (e *Emitter) Finish(ctx context.Context, usage ai.Usage, err error) ([]ai.Message, error) {
	return e.finish(ctx, usage, nil, err)
}

// FinishByModel is [Emitter.Finish] for a driver that knows the model
// of its usage. The usage of agent_end is the sum of byModel.
func (e *Emitter) FinishByModel(ctx context.Context, byModel map[string]ai.Usage, err error) ([]ai.Message, error) {
	var usage ai.Usage
	for model, u := range byModel {
		if u == (ai.Usage{}) {
			delete(byModel, model)
			continue
		}
		usage = usage.Add(u)
	}
	if len(byModel) == 0 {
		byModel = nil
	}
	return e.finish(ctx, usage, byModel, err)
}

func (e *Emitter) finish(ctx context.Context, usage ai.Usage, byModel map[string]ai.Usage, err error) ([]ai.Message, error) {
	e.Drop()
	for len(e.tools) > 0 {
		tc := e.tools[0]
		e.tools = e.tools[1:]
		msg := session.Interrupted(tc.id)
		e.emit(agent.EventToolExecutionEnd{
			ToolCallID: tc.id,
			ToolName:   tc.name,
			Result: ai.ToolResult{
				Content: msg.Content,
				IsError: true,
			},
		})
		if serr := e.result(ctx, msg); serr != nil {
			err = errors.Join(err, serr)
		}
	}
	if e.inTurn {
		e.endTurn()
	}

	end := agent.EventAgentEnd{Usage: usage, UsageByModel: byModel}
	if err != nil {
		end.Error = err.Error()
	}
	e.emit(end)
	return e.produced, err
}

// result stores the tool result msg with its message events, and adds
// it to the open turn.
func (e *Emitter) result(ctx context.Context, msg ai.Message) error {
	entry := session.NewEntry(msg, session.By(e.actor))
	entry.Ref = e.Ref
	err := e.commit(ctx, entry,
		agent.EventMessageStart{Message: msg},
		agent.EventMessageEnd{Message: msg},
	)
	if err != nil {
		return err
	}
	e.produced = append(e.produced, msg)
	e.turn = append(e.turn, msg)
	return nil
}

// openTurn sends turn_start with the next turn number, if no turn is
// open.
func (e *Emitter) openTurn() {
	if e.inTurn {
		return
	}
	e.inTurn = true
	e.turnNum++
	e.emit(agent.EventTurnStart{Turn: e.turnNum})
}

// endTurn sends turn_end with the messages of the open turn.
func (e *Emitter) endTurn() {
	end := agent.EventTurnEnd{}
	if len(e.turn) > 0 {
		end.Message = &e.turn[0]
		end.ToolResults = e.turn[1:]
	}
	e.emit(end)
	e.inTurn = false
	e.turn = nil
}

// closeTool removes the open tool call with id and returns its name.
func (e *Emitter) closeTool(id string) (string, bool) {
	for i, tc := range e.tools {
		if tc.id == id {
			e.tools = append(e.tools[:i], e.tools[i+1:]...)
			return tc.name, true
		}
	}
	return "", false
}

// commit appends en to the log, then sends events. Each message event
// gets the ID of the entry. If the append fails, no event goes out. The
// append ignores the cancel of ctx, so a run that stops keeps the
// messages that it finished.
func (e *Emitter) commit(ctx context.Context, en session.Entry, events ...agent.Event) error {
	stored, err := e.log.Append(context.WithoutCancel(ctx), en)
	if err != nil {
		return err
	}
	for _, ev := range events {
		e.emit(withEntry(ev, stored[0]))
	}
	return nil
}

// emit changes the state by ev, then sends it.
func (e *Emitter) emit(ev agent.Event) {
	e.state.apply(ev)
	e.push(ev)
}

// emptyEnd returns the message_end of an assistant message that the
// log does not keep. A message with no content does not reach the
// state, but its usage counts.
func emptyEnd(usage ai.Usage) agent.EventMessageEnd {
	return agent.EventMessageEnd{
		Message: ai.Message{
			Role:  ai.RoleAssistant,
			Usage: usage,
		},
	}
}

// textSeparator joins adjacent text blocks of the input.
const textSeparator = "\n\n"

// Input returns the text and file blocks of the input entries, in
// order, for a CLI that takes one user message per turn. Adjacent text
// blocks join with a blank line. A custom entry and the other block
// types are skipped.
func Input(entries []session.Entry) []ai.Content {
	var out []ai.Content
	for _, en := range entries {
		if en.Kind != "" {
			continue
		}
		for _, c := range en.Message.Content {
			switch c := c.(type) {
			case ai.Text:
				out = appendText(out, c)
			case ai.File:
				out = append(out, c)
			}
		}
	}
	return out
}

// appendText appends t to out, or joins it to the last block if that
// block is text.
func appendText(out []ai.Content, t ai.Text) []ai.Content {
	if len(out) == 0 {
		return append(out, t)
	}
	last, ok := out[len(out)-1].(ai.Text)
	if !ok {
		return append(out, t)
	}
	out[len(out)-1] = ai.Text{Text: last.Text + textSeparator + t.Text}
	return out
}

// Unread returns the text that stands in for a file of a media type
// that a CLI does not read, so that the model knows that the file was
// there.
func Unread(f ai.File) ai.Text {
	return ai.Text{Text: "[A file of type " + f.MediaType + " is not sent, because the CLI does not read it.]"}
}

// withEntry returns ev with the ID of en if ev is a message event. A
// message_end also gets the actor, the tag, and the time of en. Any
// other event comes back as it is.
func withEntry(ev agent.Event, en session.Entry) agent.Event {
	switch m := ev.(type) {
	case agent.EventMessageStart:
		m.EntryID = en.ID
		return m
	case agent.EventMessageUpdate:
		m.EntryID = en.ID
		return m
	case agent.EventMessageEnd:
		m.EntryID = en.ID
		m.Actor = en.Actor
		m.Tag = en.Tag
		m.CreatedAt = en.CreatedAt
		return m
	}
	return ev
}
