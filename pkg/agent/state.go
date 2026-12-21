package agent

import (
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"github.com/sonnes/gopi/internal/transcript"
	"github.com/sonnes/gopi/pkg/agent/internal/sections"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/session"
)

// State is what an agent knows: the full history, the view that the model
// reads, the progress of the run, the queues, and the loaded tools. A run changes
// the messages and the progress only through [State.Apply], one event
// at a time. So a viewer that applies the same events to a snapshot
// gets the same messages and progress.
//
// The queues and the loaded tools change with no event, because a
// caller can queue an entry when no run is active. A snapshot does not
// hold them.
//
// A State is a value. [Agent.State] and every hook get a copy. A copy
// shares its arrays with the agent and costs no allocation. This is
// safe because the agent only appends to a slice past the length of
// the copy, or replaces it. A caller must not change a message that
// [State.Messages] returns. Every copy points to the queues of the
// agent, so [State.Steer] on a copy queues for the agent.
type State struct {
	// messages are the full history: the messages of the log, and the
	// ephemeral messages of the run. During a run the agent only appends
	// to it.
	messages []ai.Message
	// ids are the entry IDs of messages, in the same order. A message
	// with no entry has an empty ID.
	ids []string
	// ephemeral are the indexes of the ephemeral messages of the run.
	// agent_end removes them.
	ephemeral []int
	// edits are the edits of each compaction, in order. [State.View]
	// applies them.
	edits []session.Edit
	// compactedAt is the index in messages of the first message after
	// the last compaction. The usage of an earlier message reports the
	// size before the compaction.
	compactedAt int
	// seen is what the model read: the sections, the people, the
	// tagged items, and the generation. Apply replaces its slices and
	// maps and never changes them in place.
	seen seen
	// log is the log of the agent, without Append. A state that a
	// viewer decoded has none.
	log session.Writer

	// running is true from agent_start to agent_end. A second run
	// fails while it is true.
	running bool
	turn    int
	// streaming is the partial assistant message, or nil.
	streaming *ai.Message
	// streamingID is the entry ID of the partial message. It is empty
	// when streaming is nil.
	streamingID string
	// compacting is true from compaction_start to compaction.
	compacting bool
	// pending are the tool calls that started and did not end. Apply
	// replaces the slice and never changes it in place.
	pending []ai.ToolCall
	usage   ai.Usage
	// byModel is usage, split by the model ID of each call. Apply
	// replaces the map and never changes it in place.
	byModel map[string]ai.Usage
	err     error

	// queues are the queues of the agent. Every copy points to them. A
	// state that a viewer decoded has none.
	queues *queues
	// loaded are the deferred tools that the search loaded. The next
	// model call declares them. A run can end before that call, so the
	// list outlives the run.
	loaded []string
}

// NewState returns the state of an agent over l with no run: the
// messages of l with the ID of each entry, the edits of each
// compaction, the [Seen] of the entries of l, and l as [State.Log]. It
// has no queues, so [State.Steer] does nothing. [New], [Durable], and
// each CLI agent build their state with it, so a state that a run
// changes keeps the IDs that an edit names.
func NewState(l *session.Log) State {
	h := l.History()
	s := State{
		messages:    make([]ai.Message, 0, len(h.Entries)),
		ids:         make([]string, 0, len(h.Entries)),
		edits:       h.Edits,
		compactedAt: h.CompactedAt,
		log:         l.Writer(),
	}
	for _, e := range h.Entries {
		s.messages = append(s.messages, e.Message)
		s.ids = append(s.ids, e.ID)
	}
	for _, e := range l.Entries() {
		s.seen.entry(e)
	}
	return s
}

// Apply changes the state by one event. Each event type makes one
// change:
//
//   - agent_start starts a run: running, turn 0, no usage, no error.
//   - turn_start sets the turn.
//   - message_start and message_update set the partial message.
//   - message_end clears it, adds its usage, and appends the message.
//     An assistant message with no content is not appended, because a
//     provider rejects it. The message changes [State.Seen]: a system
//     message sets the sections, and a message that is not ephemeral
//     records its person and its tagged item.
//   - tool_execution_start adds a pending tool call. tool_execution_end
//     removes it.
//   - compaction_start sets compacting. compaction, agent_start, and
//     agent_end clear it.
//   - compaction adds the usage of the strategy and its edits. A
//     compaction with edits starts the next generation of
//     [State.Seen].
//   - agent_end ends the run, clears what is open, removes the
//     ephemeral messages, and sets the usage and the error. Then the
//     messages are the messages of the log.
func (s *State) Apply(e Event) {
	switch e := e.(type) {
	case EventAgentStart:
		s.running = true
		s.turn = 0
		s.usage = ai.Usage{}
		s.byModel = nil
		s.err = nil
		s.streaming = nil
		s.streamingID = ""
		s.compacting = false
		s.pending = nil
	case EventTurnStart:
		s.turn = e.Turn
	case EventMessageStart:
		s.stream(e.Message, e.EntryID)
	case EventMessageUpdate:
		s.stream(e.Message, e.EntryID)
	case EventMessageEnd:
		s.streaming = nil
		s.streamingID = ""
		s.usage = s.usage.Add(e.Message.Usage)
		s.byModel = addUsage(s.byModel, e.Message.Model, e.Message.Usage)
		empty := e.Message.Role == ai.RoleAssistant && len(e.Message.Content) == 0
		if empty {
			return
		}
		if e.Ephemeral {
			s.ephemeral = append(slices.Clip(s.ephemeral), len(s.messages))
		}
		s.messages = append(s.messages, e.Message)
		s.ids = append(s.ids, e.EntryID)
		s.seen.message(e.Message, e.Actor, e.Tag, e.Ephemeral, e.CreatedAt)
	case EventCompactionStart:
		s.compacting = true
	case EventCompaction:
		s.compacting = false
		s.usage = s.usage.Add(e.Compaction.Usage)
		s.byModel = addUsage(s.byModel, e.Compaction.Model, e.Compaction.Usage)
		if e.Error != "" || len(e.Compaction.Edits) == 0 {
			return
		}
		s.edits = append(slices.Clip(s.edits), e.Compaction.Edits...)
		s.compactedAt = len(s.messages)
		s.seen.generation++
	case EventToolExecutionStart:
		call := ai.ToolCall{
			ID:    e.ToolCallID,
			Name:  e.ToolName,
			Input: e.Args,
		}
		s.pending = append(slices.Clip(s.pending), call)
	case EventToolExecutionEnd:
		// A copy of the state can share the slice, so the delete works
		// on a clone.
		s.pending = slices.DeleteFunc(slices.Clone(s.pending), func(c ai.ToolCall) bool {
			return c.ID == e.ToolCallID
		})
	case EventAgentEnd:
		s.running = false
		s.streaming = nil
		s.streamingID = ""
		s.compacting = false
		s.pending = nil
		s.dropEphemeral()
		s.usage = e.Usage
		s.byModel = e.UsageByModel
		s.err = nil
		if e.Error != "" {
			s.err = errors.New(e.Error)
		}
	}
}

// dropEphemeral removes the ephemeral messages. It builds a new slice,
// because a copy of the state can share the old one.
func (s *State) dropEphemeral() {
	if len(s.ephemeral) == 0 {
		return
	}
	kept := make([]ai.Message, 0, len(s.messages)-len(s.ephemeral))
	ids := make([]string, 0, len(s.messages)-len(s.ephemeral))
	compactedAt := s.compactedAt
	droppedSystem := false
	for i, m := range s.messages {
		if slices.Contains(s.ephemeral, i) {
			if i < s.compactedAt {
				compactedAt--
			}
			if m.Role == ai.RoleSystem {
				droppedSystem = true
			}
			continue
		}
		kept = append(kept, m)
		ids = append(ids, s.ids[i])
	}
	s.messages = kept
	s.ids = ids
	s.compactedAt = compactedAt
	s.ephemeral = nil
	// An ephemeral system message changed the sections, so they fold
	// again from the messages that stay.
	if droppedSystem {
		s.seen.sections = sections.Current(s.messages)
	}
}

// stream sets the partial message to msg if msg is from the model. The
// ID of the partial message follows it.
func (s *State) stream(msg ai.Message, id string) {
	if msg.Role == ai.RoleAssistant {
		s.streaming = &msg
		s.streamingID = id
	}
}

// Clip returns s with its slices capped at their length, so an
// [State.Apply] on the result never writes into the arrays of s.
// [Agent.State] returns a clipped copy. A CLI agent that keeps its own
// State returns one too.
func (s State) Clip() State {
	s.messages = slices.Clip(s.messages)
	s.ids = slices.Clip(s.ids)
	s.edits = slices.Clip(s.edits)
	s.ephemeral = slices.Clip(s.ephemeral)
	s.pending = slices.Clip(s.pending)
	s.seen.sections = slices.Clip(s.seen.sections)
	return s
}

// Messages returns the full history: the messages of the log, and the
// ephemeral messages of the active run in their places. It does not show
// the edits of a compaction. [State.View] returns what the model reads.
// A caller must not change them.
func (s State) Messages() []ai.Message { return s.messages }

// View returns what the model reads: the messages with the edits of each
// compaction, in order. With no compaction, it returns [State.Messages].
// A system message in a range stays after the replacement, because the
// sections and the tool changes are in it.
func (s State) View() []ai.Message {
	if len(s.edits) == 0 {
		return s.messages
	}
	view := s.viewEntries()
	msgs := make([]ai.Message, 0, len(view))
	for _, e := range view {
		msgs = append(msgs, e.Message)
	}
	return msgs
}

// viewEntries returns the entries of [State.View], with their IDs.
func (s State) viewEntries() []session.Entry {
	entries := make([]session.Entry, 0, len(s.messages))
	for i, m := range s.messages {
		entries = append(entries, session.Entry{
			ID:        s.ids[i],
			Ephemeral: slices.Contains(s.ephemeral, i),
			Message:   m,
		})
	}
	return session.Fold(entries, s.edits)
}

// Steer queues entries that the agent reads before its next model
// call, as [Agent.Steer] does. A hook steers the run through its copy
// of the state. A state that a viewer decoded has no queues, so Steer
// does nothing.
func (s State) Steer(entries ...session.Entry) {
	if s.queues != nil {
		s.queues.add(&s.queues.steer, entries)
	}
}

// FollowUp queues entries that the agent reads when the run would
// stop, as [Agent.FollowUp] does. A state that a viewer decoded has no
// queues, so FollowUp does nothing.
func (s State) FollowUp(entries ...session.Entry) {
	if s.queues != nil {
		s.queues.add(&s.queues.followUp, entries)
	}
}

// Log returns the log of the agent. It has each entry that the agent
// stored before the hook started. The log is live, so during parallel
// tool calls it can also have a result that [State.Messages] of the
// copy does not have. A hook reads the entries, the
// messages, and the values from it, and it sets values through it. It
// cannot append an entry, because each entry of a run goes through the
// agent, which sends its events in order. A hook that adds entries
// returns them from AfterTurn or BeforeStop.
//
// A value write reaches the store when [session.Value.Set] returns,
// also if the run fails after it. The log is not part of the JSON, so
// a state that a viewer decoded returns nil.
func (s State) Log() session.Writer { return s.log }

// Tools returns the tools that the model can call after
// [State.Messages]: the tools of the base, then the changes of the
// later system messages.
func (s State) Tools() []ai.ToolInfo { return transcript.CurrentTools(nil, s.messages) }

// Sections returns the sections of the system prompt after
// [State.Messages], in order. A caller must not change them.
func (s State) Sections() []ai.Section { return s.seen.sections }

// Seen returns what the model of the session read: the sections, the
// people, the tagged items, and the generation of the compactions. The
// caller can change the maps.
func (s State) Seen() Seen { return s.seen.public() }

// Turn returns the turn of the run. The first turn is 1. It is 0
// before the first model call of a run.
func (s State) Turn() int { return s.turn }

// Running reports if a run is active.
func (s State) Running() bool { return s.running }

// Streaming returns the partial assistant message, or nil if the model
// sends no message now.
func (s State) Streaming() *ai.Message { return s.streaming }

// StreamingID returns the entry ID of [State.Streaming], or "" if the
// model sends no message now.
func (s State) StreamingID() string { return s.streamingID }

// Compacting reports if a compaction is active: its start event came,
// and its end event did not.
func (s State) Compacting() bool { return s.compacting }

// LastEntryID returns the entry ID of the last non-ephemeral message in
// s that has one, or "" if none does.
func (s State) LastEntryID() string {
	for i := len(s.ids) - 1; i >= 0; i-- {
		if s.ids[i] != "" && !slices.Contains(s.ephemeral, i) {
			return s.ids[i]
		}
	}
	return ""
}

// Pending returns the tool calls that started and did not end. A
// caller must not change them.
func (s State) Pending() []ai.ToolCall { return s.pending }

// Usage returns the usage of the run, summed.
func (s State) Usage() ai.Usage { return s.usage }

// UsageByModel returns [State.Usage], split by the model ID of each
// call. The caller can change the map.
func (s State) UsageByModel() map[string]ai.Usage { return maps.Clone(s.byModel) }

// addUsage returns a copy of m with u added to the usage of model. A
// zero u, or a call with no model ID, leaves m as it is.
func addUsage(m map[string]ai.Usage, model string, u ai.Usage) map[string]ai.Usage {
	if model == "" || u == (ai.Usage{}) {
		return m
	}
	out := maps.Clone(m)
	if out == nil {
		out = map[string]ai.Usage{}
	}
	out[model] = out[model].Add(u)
	return out
}

// Err returns the error of the last run, or nil if it did not fail.
func (s State) Err() error { return s.err }

// stateJSON is the wire form of a [State].
type stateJSON struct {
	Messages  []ai.Message   `json:"messages,omitempty"`
	IDs       []string       `json:"ids,omitempty"`
	Ephemeral []int          `json:"ephemeral,omitempty"`
	Edits     []session.Edit `json:"edits,omitempty"`
	// CompactedAt is the index of the first message after the last
	// compaction.
	CompactedAt int           `json:"compacted_at,omitempty"`
	Running     bool          `json:"running,omitempty"`
	Turn        int           `json:"turn,omitempty"`
	Streaming   *ai.Message   `json:"streaming,omitempty"`
	Pending     []ai.ToolCall `json:"pending,omitempty"`
	// StreamingID is the entry ID of Streaming.
	StreamingID string `json:"streaming_id,omitempty"`
	// Compacting is true while a compaction runs.
	Compacting bool     `json:"compacting,omitempty"`
	Usage      ai.Usage `json:"usage,omitzero"`
	// UsageByModel is Usage, split by the model ID of each call.
	UsageByModel map[string]ai.Usage `json:"usage_by_model,omitempty"`
	Error        string              `json:"error,omitempty"`
	// Generation, Users, and Items are the [Seen] of the state. The
	// sections of Seen fold from Messages.
	Generation int                  `json:"generation,omitempty"`
	Users      map[string]SeenActor `json:"users,omitempty"`
	Items      map[string]SeenItem  `json:"items,omitempty"`
}

// MarshalJSON encodes a snapshot of the state for a viewer.
func (s State) MarshalJSON() ([]byte, error) {
	w := stateJSON{
		Messages:     s.messages,
		IDs:          s.ids,
		Ephemeral:    s.ephemeral,
		Edits:        s.edits,
		CompactedAt:  s.compactedAt,
		Running:      s.running,
		Turn:         s.turn,
		Streaming:    s.streaming,
		Pending:      s.pending,
		StreamingID:  s.streamingID,
		Compacting:   s.compacting,
		Usage:        s.usage,
		UsageByModel: s.byModel,
		Generation:   s.seen.generation,
		Users:        s.seen.users,
		Items:        s.seen.items,
	}
	if s.err != nil {
		w.Error = s.err.Error()
	}
	return json.Marshal(w)
}

// UnmarshalJSON decodes a snapshot that [State.MarshalJSON] encoded.
func (s *State) UnmarshalJSON(data []byte) error {
	var w stateJSON
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	*s = State{
		messages:    w.Messages,
		ids:         w.IDs,
		ephemeral:   w.Ephemeral,
		edits:       w.Edits,
		compactedAt: w.CompactedAt,
		running:     w.Running,
		turn:        w.Turn,
		streaming:   w.Streaming,
		pending:     w.Pending,
		streamingID: w.StreamingID,
		compacting:  w.Compacting,
		usage:       w.Usage,
		byModel:     w.UsageByModel,
		seen: seen{
			generation: w.Generation,
			sections:   sections.Current(w.Messages),
			users:      w.Users,
			items:      w.Items,
		},
	}
	// A snapshot with no IDs has no edits to apply, and each message
	// still needs its place.
	if len(s.ids) != len(s.messages) {
		s.ids = make([]string, len(s.messages))
	}
	if w.Error != "" {
		s.err = errors.New(w.Error)
	}
	return nil
}
