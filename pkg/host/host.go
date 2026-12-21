package host

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"iter"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/catalog"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/internal/resolve"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/plugin"
	"github.com/sonnes/gopi/pkg/session"
	"github.com/sonnes/gopi/pkg/tool"
)

// The errors of a host. A caller tests for them with [errors.Is].
var (
	// ErrExists reports a session ID that the store has.
	ErrExists = errors.New("host: the session exists")
	// ErrNotFound reports a session ID that the store does not have, or
	// a tool call that does not wait.
	ErrNotFound = errors.New("host: not found")
	// ErrClosed reports a call to a host that closed.
	ErrClosed = errors.New("host: closed")
	// ErrInvalid reports an input that the host cannot take.
	ErrInvalid = errors.New("host: invalid input")
	// ErrBusy reports that the session has an active run.
	ErrBusy = errors.New("host: the session has an active run")
	// ErrChild reports a message, an update, or an interrupt for the
	// session of a subagent. The run of its parent writes it.
	ErrChild = errors.New("host: the session is a subagent")
)

// Storer keeps the sessions of a host. The host lists the store when it
// opens, so it knows each session, also a session with no agent. The fs
// store of gopi and [session.MemoryStore] satisfy it.
type Storer interface {
	session.Storer
	// List returns each session of the store.
	List(ctx context.Context) ([]session.Snapshot, error)
	// Delete removes the session id with its log and its values. A
	// delete of an unknown session does nothing. The host deletes only
	// a session that [Host.Fork] could not finish.
	Delete(ctx context.Context, id string) error
}

// Host runs sessions of gopi agents. Create one with [Open]. A Host is
// safe for concurrent use.
type Host struct {
	cat   *catalog.Catalog
	store Storer
	// compaction is the strategy of [Compaction], or nil.
	compaction agent.Compactor
	tools      []tool.Tool
	// defs is the source of [Defs]. It is an empty set by default.
	defs def.Source
	// sections returns the sections of a session, by ID.
	sections SectionsFunc
	// rules reads the rules of [Rules], or is nil.
	rules RulesReader
	// toolList reports a call of [Tools], also with no tools.
	toolList bool
	// newID makes the ID of a session that the caller gives no ID.
	newID func() string
	// idleTimeout is the time of [IdleTimeout], or 0.
	idleTimeout time.Duration
	// holdLimit is the time of [HoldLimit].
	holdLimit time.Duration
	// hub has each session, and sends each change.
	hub *hub[State, Event]

	mu sync.Mutex
	// sessions has each session of the store, by ID.
	sessions map[string]*hosted
	// running has the children that run, by the ID of their parent, so
	// the end of a run finds its children with no scan of the sessions.
	running map[string]map[string]*hosted
	closed  bool

	// calls has each [Host.Call] that runs. Close cancels callsCtx, so
	// each call stops, and then waits for calls.
	calls     sync.WaitGroup
	callsCtx  context.Context
	stopCalls context.CancelCauseFunc
	// plugins are the plugins of [Plugins], in order.
	plugins []plugin.Plugin
}

// Option configures a [Host].
type Option func(*Host)

// Store sets the store of the sessions. Without it, the sessions live
// in memory and end with the process.
func Store(s Storer) Option {
	return func(h *Host) { h.store = s }
}

// Compaction sets the strategy that compacts the history of each session
// of the harness. Without it, the harness uses its default strategy. A
// driver of a CLI ignores it.
func Compaction(c agent.Compactor) Option {
	return func(h *Host) { h.compaction = c }
}

// Tools adds tools to the list of the host. The list is the full set of
// tools of each session, and each driver gets it: the harness runs the
// tools, and a driver of a CLI maps each well-known name to a tool of
// its CLI. [Config.ToolNames] and the Deny rules pick a subset. [Open]
// needs Tools, so a host never has no tool by mistake. Tools with no
// tools gives each session no tool. A tool is code, so the config
// value of a session cannot keep it. A session that names a tool of an
// earlier list fails at its next start.
func Tools(ts ...tool.Tool) Option {
	return func(h *Host) {
		h.tools = append(h.tools, ts...)
		h.toolList = true
	}
}

// Defs sets the source of the agents and the skills of each session.
// The host passes src to each driver, and never loads it. The driver
// loads it at each start of an agent, so an edit of a definition
// reaches the next start. Each driver puts the folders of
// [Config.DefsDirs] in the repository of the Dir of a session after
// src, as [def.ForDir] gives them. A source is code, so the config value
// of a session cannot keep it. Without Defs, a session has only the
// definitions of its repository.
func Defs(src def.Source) Option {
	return func(h *Host) { h.defs = src }
}

// SectionsFunc returns the sections of the prompt of the session id, in
// order. See [Sections].
type SectionsFunc func(ctx context.Context, id string) ([]ai.Section, error)

// Sections sets the function that returns the sections of the prompt
// of each session. The host calls fn before each run, and never keeps
// the result in the config, so a change of the state behind fn reaches
// the next run. The driver sends only the sections that changed. If fn
// returns an error, the run fails. Without Sections, a session gets
// only the prompt of its agent file.
func Sections(fn SectionsFunc) Option {
	return func(h *Host) { h.sections = fn }
}

// Plugins adds plugins to each session. At each start of an agent, the
// host binds each plugin to the session, in order, with the state of
// the log of the session, and merges the parts into the config of the
// driver:
//
//   - Sections go after the sections of [Sections], Dirs after AddDirs,
//     Deny after Deny, and Tools after the tools of [Tools]. ToolNames
//     does not remove a tool of a plugin.
//   - The host checks the Allow rules and the Deny rules of the parts
//     at each tool call, with the rules of the config.
//   - The driver gets the hooks at the points of the loop, after the
//     hook of the rules. The host calls each hook at a host point
//     itself, for each driver, and the driver never gets it. So a host
//     point does not change how a driver of a CLI runs.
//
// An error of a bind fails the start, and names the plugin.
func Plugins(ps ...plugin.Plugin) Option {
	return func(h *Host) { h.plugins = append(h.plugins, ps...) }
}

// IDs sets the function that makes the ID of a session that the caller
// gives no ID. The store names a file with the ID, so fn must give an
// ID with no path. Without IDs, the host makes a UUIDv4.
func IDs(fn func() string) Option {
	return func(h *Host) { h.newID = fn }
}

// IdleTimeout stops the agent of a session that stays idle for d, as
// [Host.Release] does, so the agent of a CLI frees its process. The next
// message starts the agent again, and the driver resumes the log. A
// session that runs a child in the background, or that has an open
// background task within its [HoldLimit], keeps its agent. Without
// IdleTimeout, an agent runs until [Host.Close].
func IdleTimeout(d time.Duration) Option {
	return func(h *Host) { h.idleTimeout = d }
}

// DefaultHoldLimit is the [HoldLimit] of a host that sets none. It is
// longer than a slow build with a notarization, and shorter than the
// life of a dev server that an agent forgot.
const DefaultHoldLimit = 4 * time.Hour

// HoldLimit is how long an open background task of an idle session, such
// as a command or a wakeup of a Claude Code agent, keeps its agent from
// [Host.Release] and the [IdleTimeout]. After d from the start of the
// task, the session releases as if the task had ended, and the close of
// the agent stops the task. The default is [DefaultHoldLimit].
func HoldLimit(d time.Duration) Option {
	return func(h *Host) { h.holdLimit = d }
}

// Open returns a host that resolves the model spec of each session with
// cat. The catalog must have a driver for each config, or a default
// driver, before the agent of the config starts.
//
// Open fails with [ErrInvalid] without [Tools].
//
// Open reads each session of the store. No agent survives a restart, so
// a session that ran or waited becomes idle, with [StopRestarted].
func Open(ctx context.Context, cat *catalog.Catalog, opts ...Option) (*Host, error) {
	h := &Host{
		cat:       cat,
		defs:      def.Set{},
		newID:     uuid.NewString,
		holdLimit: DefaultHoldLimit,
		sessions:  make(map[string]*hosted),
		hub: newHub(
			State{Sessions: make(map[string]Session)},
			(*State).Apply,
			State.Clone,
		),
	}
	for _, opt := range opts {
		opt(h)
	}
	h.callsCtx, h.stopCalls = context.WithCancelCause(context.Background())
	if !h.toolList {
		return nil, fmt.Errorf("host: no tool list; give one with host.Tools: %w", ErrInvalid)
	}
	if h.store == nil {
		h.store = session.NewMemoryStore()
	}

	snaps, err := h.store.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("host: list the sessions: %w", err)
	}
	for _, snap := range snaps {
		sess, err := h.recover(ctx, snap)
		if err != nil {
			return nil, err
		}
		h.sessions[sess.ID] = newHosted(h, sess)
		h.hub.publish(Event{Session: sess})
	}
	return h, nil
}

// Config defines the agent of a session. A zero field keeps the default
// of the driver. [Host.Create] keeps the config in the session, and each
// start of the agent reads it there.
type Config struct {
	// ID is the ID of the session. If it is empty, Create makes a new
	// ID with the function of [IDs].
	ID string `json:"id,omitempty"`
	// Agent names an agent file in [Defs] or in the folders of DefsDirs
	// in the repository of Dir. The driver applies the file at each
	// start of the agent, as [agent.Config.Agent] says, so an edit of
	// the file reaches the next start. The host does not read the file:
	// a name that the definitions do not have fails the start of the
	// agent. Create starts the agent, so Create returns that error.
	Agent string `json:"agent,omitempty"`
	// Model is the model spec, such as "claude-code/claude-opus-5-5".
	// It picks the driver, so it is required, also with an Agent. The
	// driver does not read the model of the agent file.
	Model string `json:"model"`
	// Effort is the thinking level of each model call. If it is empty,
	// the driver keeps the default of the model.
	Effort ai.ThinkingLevel `json:"effort,omitempty"`
	// Mode is the permission mode of the agent. If it is empty, the
	// driver keeps its own mode. A driver that cannot honor the mode
	// fails the start of the agent.
	Mode permission.Mode `json:"mode,omitempty"`
	// Dir is the working directory of the agent.
	Dir string `json:"dir,omitempty"`
	// AddDirs are folders outside Dir that the agent can read and write,
	// as it does Dir. The mode still decides which calls ask first.
	AddDirs []string `json:"add_dirs,omitempty"`
	// DefsDirs names the folders of agents and skills in each folder of
	// the repository of Dir, as [agent.Config.DefsDirs] says. If it is
	// nil, the driver reads .claude.
	DefsDirs []string `json:"defs_dirs,omitempty"`
	// Skills names the skills to preload. A name that the definitions
	// do not have fails the start of the agent, as for Agent.
	Skills []string `json:"skills,omitempty"`
	// AllowSkills limits the session to the named skills of the
	// definitions, as [agent.Config.AllowSkills] says. The agent and
	// [Host.Skills] see no other skill of the definitions, and a preload
	// of a removed skill does not happen. A name of no skill does
	// nothing. If AllowSkills is nil, the session keeps each skill. An
	// empty list that is not nil keeps no skill. The driver of a CLI
	// keeps the skills of the folders that the CLI reads on its own.
	AllowSkills []string `json:"allow_skills"`
	// ToolNames names the tools of the host that the agent can call, as
	// the tools key of an agent file does. A name can be a gopi name or a
	// Claude Code name, such as "Glob". If ToolNames is nil, the agent
	// keeps each tool of [Tools]. The error of a name of no tool of the
	// host also wraps [tool.ErrUnknownTool].
	ToolNames []string `json:"tools,omitempty"`
	// Allow, Ask, and Deny are the permission rules of the agent, in
	// the format "Tool" or "Tool(content)". A rule can use a gopi name
	// or a Claude Code name, and a rule on "Read" also covers grep and
	// find. The host checks each rule at each tool call, with the rules
	// of [Rules] and the grants, and a Deny rule wins, then an Ask rule.
	// The driver gets only the Deny rules, to remove a tool. A call that
	// the mode and the rules do not allow waits for [Host.Confirm].
	Allow []string `json:"allow,omitempty"`
	Ask   []string `json:"ask,omitempty"`
	Deny  []string `json:"deny,omitempty"`
	// MCP are the MCP servers of the agent. The host keeps them in the
	// session file with the rest of the config, so a header such as a
	// bearer token is on disk.
	MCP []agent.MCPServer `json:"mcp,omitempty"`
	// AutoCompact is the size of the context, in tokens, that starts a
	// compaction. 0 keeps the default of the driver.
	AutoCompact int `json:"auto_compact,omitempty"`
	// CacheRetention is how long the provider keeps the prompt cache of
	// each model call, such as [ai.CacheLong] for the 1-hour cache. If it
	// is empty, the provider keeps its default. Only the harness reads
	// it, because a CLI sets its own cache.
	CacheRetention ai.Retention `json:"cache_retention,omitempty"`
}

// Create makes the session of config, keeps config in it, and starts its
// agent. The session is idle, and [Host.Send] gives it its first
// message.
//
// Create returns [ErrInvalid] for a config with no model, an effort
// that is not a thinking level, an unknown mode, a rule that does not
// parse, or a name of no tool of the host. Such a config makes no
// session. Create does not read [Defs], so a bad agent file or skill
// name fails the start of the agent, and Create returns the error of
// the driver. If the store has a session with the ID, Create returns
// [ErrExists].
// If the host closed, Create returns [ErrClosed]. If the driver fails,
// Create returns its error. The session then stays idle, with
// [StopError], and the next message starts the agent again.
func (h *Host) Create(ctx context.Context, config Config) (Session, error) {
	config, err := h.prepare(config)
	if err != nil {
		return Session{}, err
	}
	s, err := h.add(ctx, config, nil)
	if err != nil {
		return Session{}, err
	}
	err = s.startAgent(ctx)
	return s.snapshot(), err
}

// prepare gives config an ID if it has none, and checks it, as
// [Host.Create] says.
func (h *Host) prepare(config Config) (Config, error) {
	if config.ID == "" {
		config.ID = h.newID()
	}
	if _, _, err := h.agentConfig(config); err != nil {
		return config, fmt.Errorf("host: session %s: %w", config.ID, err)
	}
	return config, nil
}

// Definitions returns the definitions that a session of config loads:
// [Defs], then the folders of DefsDirs in the repository of Dir. A
// driver resolves the agent file of config against the same source.
func (h *Host) Definitions(config Config) def.Source {
	return resolve.Source(agent.Config{
		Defs:     h.defs,
		Dir:      config.Dir,
		DefsDirs: config.DefsDirs,
	})
}

// Skills returns the skills that a session of config can call, sorted
// by name. It builds the [agent.Config] of config as [Host.Create] does,
// and asks the driver of config, which must implement
// [agent.SkillLister]. The driver of a CLI can start its CLI for the
// list. Skills creates no session. A config that Create refuses gives
// an error that wraps [ErrInvalid].
func (h *Host) Skills(ctx context.Context, config Config) ([]agent.Skill, error) {
	d, c, err := h.agentConfig(config)
	if err != nil {
		return nil, fmt.Errorf("host: skills: %w", err)
	}
	lister, ok := d.(agent.SkillLister)
	if !ok {
		return nil, fmt.Errorf("host: skills: the driver %T does not list skills", d)
	}
	skills, err := lister.Skills(ctx, c)
	if err != nil {
		return nil, fmt.Errorf("host: skills: %w", err)
	}
	slices.SortStableFunc(skills, func(a, b agent.Skill) int { return cmp.Compare(a.Name, b.Name) })
	return skills, nil
}

// agentConfig returns the driver of config, and the [agent.Config] of a
// start of its agent with the fields that config gives. The caller adds
// the fields of the session, such as SessionID and Store. A config that
// [Host.check] refuses is an error.
func (h *Host) agentConfig(config Config) (agent.Driver, agent.Config, error) {
	d, model, err := h.check(config)
	if err != nil {
		return nil, agent.Config{}, err
	}
	return d, agent.Config{
		Spec:           config.Model,
		Model:          model,
		Agent:          config.Agent,
		Effort:         config.Effort,
		Mode:           config.Mode,
		Dir:            config.Dir,
		AddDirs:        config.AddDirs,
		Defs:           h.defs,
		DefsDirs:       config.DefsDirs,
		Skills:         config.Skills,
		AllowSkills:    config.AllowSkills,
		ToolNames:      config.ToolNames,
		Deny:           config.Deny,
		MCP:            config.MCP,
		Tools:          h.tools,
		Compaction:     h.compaction,
		AutoCompact:    config.AutoCompact,
		CacheRetention: config.CacheRetention,
	}, nil
}

// check returns an error that wraps [ErrInvalid] for each field of
// config that a start of its agent cannot take, so a bad config fails
// [Host.Create] and [Host.Update], and not the next run. check returns
// the driver and the model of the model of config.
func (h *Host) check(config Config) (agent.Driver, ai.Model, error) {
	err := errors.Join(
		checkModel(config),
		checkEffort(config),
		checkMode(config),
		config.rules().Validate(),
		h.checkTools(config),
	)
	if err != nil {
		return nil, ai.Model{}, fmt.Errorf("%w: %w", err, ErrInvalid)
	}
	return h.cat.Driver(config.Model)
}

// checkModel returns an error if config has no model, because the model
// picks the driver.
func checkModel(config Config) error {
	if config.Model == "" {
		return errors.New("no model; give a spec in Model")
	}
	return nil
}

// checkEffort returns an error if the effort of config is not a
// thinking level, so that a typo fails Create and not the first model
// call.
func checkEffort(config Config) error {
	if config.Effort == "" {
		return nil
	}
	_, err := ai.ParseThinking(string(config.Effort))
	return err
}

// checkMode returns an error if the mode of config is not a mode of
// gopi. Without it, an unknown mode fails only the next start.
func checkMode(config Config) error {
	_, err := permission.ParseMode(string(config.Mode))
	return err
}

// rules returns the Allow, Ask, and Deny rules of config.
func (config Config) rules() permission.Rules {
	return permission.Rules{
		Allow: config.Allow,
		Ask:   config.Ask,
		Deny:  config.Deny,
	}
}

// checkTools returns an error that wraps [tool.ErrUnknownTool] for a
// name of config that names no tool of the host.
func (h *Host) checkTools(config Config) error {
	_, err := tool.Select(h.tools, config.ToolNames)
	if err != nil {
		return fmt.Errorf("%w; add the tool to host.Tools", err)
	}
	return nil
}

// add writes the session of config to the store, with entries as its
// log, and adds it to the index. It holds the lock of the host during
// the writes, so two calls cannot add one ID, and no run starts before
// the log has entries. If a write after the record fails, add deletes
// the session from the store.
func (h *Host) add(ctx context.Context, config Config, entries []session.Entry) (*hosted, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, ErrClosed
	}
	if _, ok := h.sessions[config.ID]; ok {
		return nil, fmt.Errorf("host: session %s: %w", config.ID, ErrExists)
	}
	created := now()
	err := h.store.Create(ctx, session.Session{
		ID:        config.ID,
		CreatedAt: created,
	})
	if errors.Is(err, session.ErrExists) {
		return nil, fmt.Errorf("host: session %s: %w", config.ID, ErrExists)
	}
	if err != nil {
		return nil, fmt.Errorf("host: create session %s: %w", config.ID, err)
	}
	sess := Session{
		ID:        config.ID,
		Status:    StatusIdle,
		CreatedAt: created,
		UpdatedAt: created,
	}
	sess.setConfig(config)
	if err := h.fill(ctx, sess, config, entries); err != nil {
		// The session is half made, so no restart may list it. The
		// write ignores the cancel of ctx, as a cancel can be the cause.
		del := h.store.Delete(context.WithoutCancel(ctx), config.ID)
		return nil, errors.Join(err, del)
	}
	s := newHosted(h, sess)
	h.sessions[config.ID] = s
	h.hub.publish(Event{Session: sess})
	return s, nil
}

// fill writes entries as the log of the new session of config, then its
// config and sess as its values.
func (h *Host) fill(ctx context.Context, sess Session, config Config, entries []session.Entry) error {
	if err := seed(ctx, h.store, config.ID, entries); err != nil {
		return err
	}
	if err := setStored(ctx, h.store, config.ID, configValue, config); err != nil {
		return err
	}
	return setStored(ctx, h.store, config.ID, sessionValue, sess)
}

// session returns the session id, or [ErrNotFound].
func (h *Host) session(id string) (*hosted, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.sessions[id]
	if !ok {
		return nil, fmt.Errorf("host: session %s: %w", id, ErrNotFound)
	}
	return s, nil
}

// all returns each session of the host.
func (h *Host) all() []*hosted {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Collect(maps.Values(h.sessions))
}

// Get returns the session id. If the host does not know the
// session, ok is false.
func (h *Host) Get(id string) (Session, bool) {
	s, err := h.session(id)
	if err != nil {
		return Session{}, false
	}
	return s.snapshot(), true
}

// List returns each session, by ID.
func (h *Host) List() []Session {
	sessions := h.all()
	out := make([]Session, len(sessions))
	for i, s := range sessions {
		out[i] = s.snapshot()
	}
	slices.SortFunc(out, func(a, b Session) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

// Log returns the log of the session id, to read its entries and to set
// its values. While the agent runs, it is the log of the agent, so the
// agent and the store agree. Otherwise it is the log in the store. The
// session of a subagent has no agent in the host: the run of its parent
// writes it, so Log gives a copy of the store to read, and a caller does
// not write to it.
func (h *Host) Log(ctx context.Context, id string) (session.Writer, error) {
	s, err := h.session(id)
	if err != nil {
		return nil, err
	}
	return s.log(ctx)
}

// Stream returns the state of the agent of the session id, and the
// stream of its agent events after that state. The stream has the
// events of each run, also of a run that starts after the call. A
// reader applies each event to the state with [agent.State.Apply].
//
// The state is a copy for a viewer: [agent.State.Steer] on it does
// nothing. To steer, call [Host.Send].
//
// The stream ends when the host closes, with the error of ctx when ctx
// ends, or with [ErrSlowReader]. After ErrSlowReader, call Stream
// again.
func (h *Host) Stream(ctx context.Context, id string) (agent.State, iter.Seq2[agent.Event, error], error) {
	s, err := h.session(id)
	if err != nil {
		return agent.State{}, nil, err
	}
	state, events := s.agents.subscribe(ctx)
	return state, events, nil
}

// Events returns each session, and the stream of the
// changes after it. Each event has the new value of one session. A
// reader applies each event to the state with [State.Apply].
//
// The stream ends when the host closes, with the error of ctx when ctx
// ends, or with [ErrSlowReader]. After ErrSlowReader, call Events
// again.
func (h *Host) Events(ctx context.Context) (State, iter.Seq2[Event, error]) {
	return h.hub.subscribe(ctx)
}

// Close stops the agent of each session, and then ends each stream of
// the host. A run that Close cuts ends with [StopRestarted]. The logs
// stay. A second Close does nothing. Do not call Close from a tool or
// from a [RulesReader], because Close waits for each run.
func (h *Host) Close() error {
	h.mu.Lock()
	closed := h.closed
	h.closed = true
	h.mu.Unlock()
	if closed {
		return nil
	}

	h.stopCalls(ErrClosed)
	h.calls.Wait()

	var errs []error
	for _, s := range h.all() {
		errs = append(errs, s.stop())
	}
	h.hub.close()
	return errors.Join(errs...)
}
