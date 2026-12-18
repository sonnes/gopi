package host

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/session"
)

// Status is the status of a session.
type Status string

// The statuses of a session. The names follow Claude Managed Agents.
const (
	// StatusIdle: no run is active. The next message runs at once.
	StatusIdle Status = "idle"
	// StatusRunning: a run is active. A message steers it.
	StatusRunning Status = "running"
	// StatusRequiresAction: a tool call of the run waits for
	// [Host.Confirm].
	StatusRequiresAction Status = "requires_action"
)

// StopReason tells why the last run of a session ended.
type StopReason string

// The stop reasons of a run. A failed run is idle with [StopError], so
// a session has three statuses.
const (
	// StopEndTurn: the agent ended the run.
	StopEndTurn StopReason = "end_turn"
	// StopInterrupted: [Host.Interrupt] stopped the run.
	StopInterrupted StopReason = "interrupted"
	// StopError: the run failed. [Session.Error] has the error.
	StopError StopReason = "error"
	// StopRestarted: the host closed during the run, or the program
	// stopped. [Open] sets it, because no agent survives a restart.
	StopRestarted StopReason = "restarted"
	// StopLost: the agent cannot find its conversation of the CLI to
	// resume, as [agent.ErrNoConversation] says. [Session.Error] has the
	// error. The agent forgets the conversation, so the next run starts
	// a new one with an empty context. A caller can give that run the
	// context again.
	StopLost StopReason = "lost"
)

// Session is a session as the host knows it. The host keeps it in the
// value gopi.host/session and writes it at each change, so the status
// survives a restart.
type Session struct {
	ID     string `json:"id"`
	Status Status `json:"status"`
	// Parent is set for the session of a subagent: the session and the
	// tool call of its parent. The run of the parent writes the child,
	// and the host runs no agent for it, so a child is read-only. Its
	// status follows the subagent events of the parent.
	Parent *agent.ParentRef `json:"parent,omitempty"`
	// Title is the title of the session of a subagent: the title of its
	// start, or its name. The host keeps it only in memory, so it is ""
	// for a child that the host recovered from the store.
	Title string `json:"title,omitempty"`
	// Waiting are the tool calls that wait for [Host.Confirm], the
	// oldest first. Two or more calls can wait at the same time. It is
	// set only while Status is [StatusRequiresAction].
	Waiting []agent.ApprovalRequest `json:"waiting,omitempty"`
	// Background are the open background tasks of the agent, such as a
	// command or a wakeup of a Claude Code agent, from its last
	// [agent.EventBackground]. A session with an open task younger than
	// the [HoldLimit] keeps its agent. It is empty while no agent runs.
	Background []agent.Task `json:"background,omitempty"`
	// Compacting is true while the agent runs a compaction, from its
	// [agent.EventCompactionStart] to its [agent.EventCompaction]. A run
	// start or end clears it.
	Compacting bool `json:"compacting,omitempty"`
	// StopReason is why the last run ended. It is set only while Status
	// is [StatusIdle], and is empty before the first run.
	StopReason StopReason `json:"stop_reason,omitempty"`
	// Error is the error of a run that ended with [StopError] or
	// [StopLost].
	Error string `json:"error,omitempty"`
	// Usage is the usage of every model call of the last run, summed.
	Usage ai.Usage `json:"usage,omitzero"`
	// UsageByModel is Usage, split by the model ID of each call. It is
	// nil if the agent does not know the model of its calls.
	UsageByModel map[string]ai.Usage `json:"usage_by_model,omitempty"`
	// Cache is the state of the prompt cache after the last run. It is
	// zero before the first model call.
	Cache Cache `json:"cache,omitzero"`
	// LastRunCompact is true if the last run was a [Host.Compact].
	LastRunCompact bool `json:"last_run_compact,omitempty"`
	// Model is the model spec of the session.
	Model string `json:"model,omitempty"`
	// Effort is the thinking level of the config, or empty.
	Effort ai.ThinkingLevel `json:"effort,omitempty"`
	// Mode is the permission mode of the config, or empty.
	Mode permission.Mode `json:"mode,omitempty"`
	// Dir is the working directory of the config, or empty. It does not
	// change after [Host.Create], so a caller that shows the files of the
	// agent reads them here.
	Dir string `json:"dir,omitempty"`
	// CreatedAt is the time of [Host.Create]. The record of the session
	// in the store has the same time.
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Cache is the state of the prompt cache of a session. The end of each
// run that made a model call sets it from the last call of the run.
type Cache struct {
	// WarmUntil is the start of the last model call plus TTL. After it,
	// the next call writes the context to the cache again.
	WarmUntil time.Time `json:"warm_until,omitzero"`
	// TTL is how long the provider keeps the cache. Only the usage of a
	// call sets it, because a TTL from the config is a guess: a provider
	// can ignore the retention, or keep the cache for longer. A call that
	// wrote the long cache sets [agent.CacheTTLLong], and a call that
	// wrote only the short cache sets [agent.CacheTTLShort]. A call that
	// wrote no cache keeps the TTL of the session. A session with no TTL
	// has a zero WarmUntil.
	TTL time.Duration `json:"ttl,omitempty"`
	// ContextTokens is the size of the context of the last model call:
	// its input, its cache reads, and its cache writes. It is not the sum
	// of [Session.Usage]. After a compaction, it is the size of the view
	// that the compaction left.
	ContextTokens int `json:"context_tokens,omitempty"`
}

// clone returns a copy of i that shares no slice with i.
func (i Session) clone() Session {
	i.Waiting = slices.Clone(i.Waiting)
	i.Background = slices.Clone(i.Background)
	i.UsageByModel = maps.Clone(i.UsageByModel)
	if i.Parent != nil {
		p := *i.Parent
		i.Parent = &p
	}
	return i
}

// setConfig copies the fields of config that a [Session] shows.
func (i *Session) setConfig(config Config) {
	i.Model = config.Model
	i.Effort = config.Effort
	i.Mode = config.Mode
	i.Dir = config.Dir
}

// The values that the host keeps in each session. The namespace
// "gopi.host" is reserved for the host.
var (
	// sessionValue keeps the [Session].
	sessionValue = session.Value[Session]{
		Namespace: "gopi.host",
		Key:       "session",
	}
	// configValue keeps the [Config] of the session, with the fields of its
	// agent file. Each start of the agent reads it, so a session runs
	// the agent that it started with.
	configValue = session.Value[Config]{
		Namespace: "gopi.host",
		Key:       "config",
	}
)

// storedConfig returns the config of s from a read of configValue. The
// session of a subagent has no config, so it gets an error that wraps
// [ErrInvalid].
func (s *hosted) storedConfig(config Config, ok bool, err error) (Config, error) {
	if err != nil {
		return Config{}, fmt.Errorf("host: session %s: read the config: %w", s.id, err)
	}
	if !ok {
		return Config{}, fmt.Errorf("host: session %s: no config: %w", s.id, ErrInvalid)
	}
	return config, nil
}

// now returns the time in UTC. UTC drops the reading of the monotonic
// clock, so a time equals itself after a round trip through a value.
func now() time.Time {
	return time.Now().UTC()
}

// recover returns the session in snap. A session with no value
// gopi.host/session is idle. A session that ran or waited becomes idle
// with [StopRestarted], and recover writes that to the store.
func (h *Host) recover(ctx context.Context, snap session.Snapshot) (Session, error) {
	id := snap.Session.ID
	sess, ok, err := sessionValue.Read(snap)
	if err != nil {
		return Session{}, fmt.Errorf("host: session %s: read the session: %w", id, err)
	}
	config, _, err := configValue.Read(snap)
	if err != nil {
		return Session{}, fmt.Errorf("host: session %s: read the config: %w", id, err)
	}
	sess.ID = id
	sess.CreatedAt = snap.Session.CreatedAt
	parent, isChild, err := agent.Parent.Read(snap)
	if err != nil {
		return Session{}, fmt.Errorf("host: session %s: read the parent: %w", id, err)
	}
	// A child has no config: its model is the one that its start named,
	// which the stored session keeps.
	if isChild {
		sess.Parent = &parent
	} else {
		sess.setConfig(config)
	}
	// No background task survives its agent.
	stopped := (!ok || sess.Status == StatusIdle) && len(sess.Background) == 0
	sess.Status = StatusIdle
	sess.Background = nil
	if stopped {
		return sess, nil
	}

	sess.StopReason = StopRestarted
	sess.Waiting = nil
	sess.Error = ""
	sess.UpdatedAt = now()
	if err := setStored(ctx, h.store, id, sessionValue, sess); err != nil {
		return Session{}, err
	}
	return sess, nil
}

// setStored writes x as the value v of the session id in the store. It
// is for a session with no agent, because the log of an agent keeps the
// values that it sets.
func setStored[T any](ctx context.Context, store session.Storer, id string, v session.Value[T], x T) error {
	log, err := session.Open(ctx, store, id)
	if err != nil {
		return fmt.Errorf("host: session %s: %w", id, err)
	}
	if err := v.Set(ctx, log, x); err != nil {
		return fmt.Errorf("host: session %s: set %s: %w", id, v.Key, err)
	}
	return nil
}
