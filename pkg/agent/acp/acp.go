package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"sync"

	"github.com/sonnes/gopi/internal/transcript"
	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/internal/acphook"
	"github.com/sonnes/gopi/pkg/agent/internal/cliagent"
	"github.com/sonnes/gopi/pkg/agent/internal/cliproc"
	"github.com/sonnes/gopi/pkg/agent/internal/defsdir"
	"github.com/sonnes/gopi/pkg/agent/internal/resume"
	"github.com/sonnes/gopi/pkg/agent/internal/sections"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/internal/resolve"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/session"
	"github.com/sonnes/gopi/pkg/stream"
	"github.com/sonnes/gopi/pkg/tool"
)

// Option sets how the driver starts the agent. The [agent.Config] holds
// the settings of one session.
type Option func(*options)

// toolCallFunc maps the ACP name, kind, and raw input of a tool call to
// its gopi name and input.
type toolCallFunc func(name, kind string, input json.RawMessage) (string, json.RawMessage)

// turnCheckFunc checks a turn from its stop reason and its reply.
type turnCheckFunc func(stopReason string, reply []ai.Content) error

// toolResultFunc gives the result of a finished tool call from its ACP
// name, kind, and raw output, or false for the default result.
type toolResultFunc func(name, kind string, raw json.RawMessage) (ai.ToolResult, bool)

// options are the settings of a driver.
type options struct {
	command    []string
	name       string
	auth       func(env []string) string
	env        []string
	toolCall   toolCallFunc
	toolResult toolResultFunc
	turnCheck  turnCheckFunc
	modes      map[permission.Mode]string
	inputKeys  map[string]string
	steer      bool
	noMemory   []string
}

// Name sets the name of the CLI: the result of CLI, the start of each
// error, and the key of the stored session ID. The default is the base
// name of the first word of the command, such as "gemini".
func Name(cli string) Option {
	return func(o *options) { o.name = cli }
}

// Auth makes the driver call authenticate with the method methodID
// after initialize, such as "oauth-personal". Without it, the driver
// does not call authenticate, and an agent that needs it fails the run
// with [agent.ErrNotLoggedIn].
func Auth(methodID string) Option {
	return AuthFunc(func([]string) string { return methodID })
}

// AuthFunc is [Auth] with a method that pick returns at each start of
// the process. pick gets the environment of the process, so a method
// can follow a variable that changes after the driver is made. An empty
// method calls no authenticate.
func AuthFunc(pick func(env []string) string) Option {
	return func(o *options) { o.auth = pick }
}

// authMethod returns the sign-in method of a start of the process, or
// "" for none.
func (o options) authMethod() string {
	if o.auth == nil {
		return ""
	}
	return o.auth(cliproc.Environ(nil, o.env))
}

// Env adds environment variables to the process, as KEY=VALUE strings.
// The process gets the environment of the caller, then these.
func Env(env ...string) Option {
	return func(o *options) { o.env = append(o.env, env...) }
}

// ToolName sets the function that gives the gopi name of a tool of the
// agent, from its ACP name and its ACP kind. A caller and an approve
// function see that name. Without it, or for a tool that fn gives "",
// the driver maps the kind: read to [tool.ReadFile], edit to
// [tool.EditFile], search to [tool.Grep], execute to [tool.Bash], and
// fetch to [tool.WebFetch]. A tool of another kind keeps its ACP name.
func ToolName(fn func(name, kind string) string) Option {
	return func(o *options) {
		if fn == nil {
			o.toolCall = nil
			return
		}
		o.toolCall = func(name, kind string, input json.RawMessage) (string, json.RawMessage) {
			return fn(name, kind), input
		}
	}
}

// ToolCall sets the function that gives the gopi name and the input of
// a tool call of the agent, from its ACP name, its ACP kind, and its
// raw input. Events, stored messages, permission checks, hooks, and the
// approve function see the mapped name and input. Without it, or when
// fn returns "" for the name, the driver maps the name by kind as
// [ToolName] does. An empty or null input returned by fn becomes {}.
func ToolCall(fn func(name, kind string, input json.RawMessage) (string, json.RawMessage)) Option {
	return func(o *options) { o.toolCall = fn }
}

// ToolResult sets the function that gives the result of a finished
// tool call from its ACP name, its ACP kind, and its raw output. An
// agent can report a failed call as completed, and its raw output then
// tells the failure. If fn returns false, the call keeps the default
// result: the raw output, or the text of its content, with an error for
// the status failed. Without it, each call gets the default result.
func ToolResult(fn func(name, kind string, raw json.RawMessage) (ai.ToolResult, bool)) Option {
	return func(o *options) { o.toolResult = fn }
}

// TurnCheck sets the function that checks a turn after session/prompt
// returns, with the stop reason of the agent and the content of the
// last reply. An agent can report a failed model call as a normal
// reply. A non-nil error of fn fails the run, and the log keeps the
// reply. A cancelled turn gets no check. Without it, each turn that
// the agent ends succeeds.
func TurnCheck(fn func(stopReason string, reply []ai.Content) error) Option {
	return func(o *options) { o.turnCheck = fn }
}

// Steer makes the runner an [agent.Steerer]. A steer goes to the agent
// at once, as a session/prompt during the turn. ACP v1 has no steer, so
// set it only for an agent that takes a prompt during a turn, such as
// the Antigravity CLI from 1.5.0. Such an agent ends the open
// session/prompt when the steer arrives, and the rest of the turn comes
// under the prompt of the steer. Without it, the runner is no steerer,
// and a host holds a message until the run ends.
func Steer() Option {
	return func(o *options) { o.steer = true }
}

// InputKeys maps an input key of the agent to the input key of gopi
// that a permission rule reads, such as "CommandLine" to "command". The
// call of a permission question gets the key of gopi next to the key of
// the agent, so a rule with content, a BeforeTool hook, and the rule of
// an Always decision read it. The log keeps the input of the agent.
// Without it, a rule with content matches only a call with the keys of
// gopi.
func InputKeys(m map[string]string) Option {
	return func(o *options) { o.inputKeys = maps.Clone(m) }
}

// Modes maps each permission mode to the ACP mode id of the agent. The
// default map gives each mode its name in the permission package:
// "default", "acceptEdits", and "bypassPermissions", the ids of
// claude-agent-acp. A run whose Mode has no id in the map, or an id that
// the session does not offer, fails with an error that wraps
// [errors.ErrUnsupported] and names the mode.
func Modes(m map[permission.Mode]string) Option {
	return func(o *options) { o.modes = maps.Clone(m) }
}

// defaultModes is the map of [Modes] without the option.
var defaultModes = map[permission.Mode]string{
	permission.Default:     string(permission.Default),
	permission.AcceptEdits: string(permission.AcceptEdits),
	permission.Bypass:      string(permission.Bypass),
}

// NoMemory sets the arguments that turn off the memory that the agent
// keeps on its own. For a config with [agent.Config.NoNativeMemory],
// the driver puts them after the first word of the command, such as
// []string{"agy", "--disable-memory", "acp"}. Without NoMemory, the
// driver ignores NoNativeMemory.
func NoMemory(args ...string) Option {
	return func(o *options) { o.noMemory = slices.Clone(args) }
}

// Driver returns an [agent.CLIDriver] that runs the ACP v1 agent of
// command on stdio, such as []string{"gemini", "--acp"}. Each Start
// returns a runner over the session of its config. The runner starts the
// process on its first run, and keeps it for the next runs.
//
// The driver also implements [ai.ModelLister] and [agent.SkillLister].
func Driver(command []string, opts ...Option) agent.CLIDriver {
	o := options{command: slices.Clone(command)}
	for _, opt := range opts {
		opt(&o)
	}
	if o.name == "" && len(command) > 0 {
		o.name = filepath.Base(command[0])
	}
	if o.toolCall == nil {
		o.toolCall = defaultToolCall
	}
	if o.modes == nil {
		o.modes = defaultModes
	}
	return driver{
		opts:   o,
		skills: &cliagent.SkillCache{},
	}
}

type driver struct {
	opts options
	// skills keeps the commands that the agent listed in the last run of
	// each folder and set, for [cliagent.SkillTTL].
	skills *cliagent.SkillCache
}

// CLI implements [agent.CLIDriver].
func (d driver) CLI() string { return d.opts.name }

// Start implements [agent.Driver]. It fails with [errors.ErrUnsupported]
// for each hook that is not a BeforeTool hook, and for a field of c that
// ACP cannot honor, as the package doc says.
func (d driver) Start(ctx context.Context, c agent.Config) (agent.Runner, error) {
	if err := agent.CheckHooks(c.Hooks, agent.PointBeforeTool); err != nil {
		return nil, fmt.Errorf("%s: %w", d.opts.name, err)
	}
	c = withoutSkillTool(c)
	cfgs := d.configs(c)
	if err := cfgs.Load(ctx); err != nil {
		return nil, err
	}
	core, err := cliagent.Open(ctx, d.opts.name, c)
	if err != nil {
		return nil, err
	}
	r := &runner{
		opts:       d.opts,
		core:       core,
		cfgs:       cfgs,
		session:    resume.New(d.opts.name),
		skills:     d.skills,
		steerReady: make(chan struct{}, 1),
	}
	if d.opts.steer {
		return steerRunner{r}, nil
	}
	return r, nil
}

// withoutSkillTool returns c with no skill tool. The agent has no skill
// tool of gopi, so the prompt gets no rules for one.
func withoutSkillTool(c agent.Config) agent.Config {
	c.Tools = slices.DeleteFunc(slices.Clone(c.Tools), func(t tool.Tool) bool {
		return t.Info().Name == tool.Skill
	})
	return c
}

// configs returns the configs of an agent of c.
func (d driver) configs(c agent.Config) *cliagent.Configs[config] {
	build := func(plan resolve.Plan) (config, error) {
		cfg, err := newConfig(d.opts, plan.Config)
		if err != nil {
			return config{}, err
		}
		cfg.set = plan.Set
		return cfg, nil
	}
	return cliagent.NewConfigs(d.opts.name, c, encoder{name: d.opts.name}, build)
}

// Skills implements [agent.SkillLister]. The list is the skills of the
// definitions of c, then each command that the agent listed in the last
// run in the same folder with the same set, with the name of the driver
// as its scope. ACP lists the commands only during a prompt, so Skills
// starts no agent, and a folder with no recent run gives only the
// skills of the definitions. ACP does not tell a skill from a built-in
// command, so the list has both.
func (d driver) Skills(ctx context.Context, c agent.Config) ([]agent.Skill, error) {
	cfg, err := d.configs(withoutSkillTool(c)).Get(ctx, true)
	if err != nil {
		return nil, err
	}
	key, err := skillKey(cfg)
	if err != nil {
		return nil, err
	}
	cli, err := d.skills.Get(ctx, key, func() ([]agent.Skill, error) {
		return nil, errNoList
	})
	if err != nil && !errors.Is(err, errNoList) {
		return nil, err
	}
	return cliagent.MergeSkills(cfg.set, cli, d.opts.name), nil
}

// errNoList is the error of a list of skills that no run gave.
var errNoList = errors.New("acp: no run listed the commands")

// skillKey returns the key of the commands of a start of cfg.
func skillKey(cfg config) (cliagent.SkillKey, error) {
	defs, err := defsdir.Name(cfg.set, encoder{name: cfg.name})
	if err != nil {
		return cliagent.SkillKey{}, fmt.Errorf("%s: %w", cfg.name, err)
	}
	return cliagent.NewSkillKey(cfg.Dir, defs, cfg.AddDirs), nil
}

// config is the config of one start of the process.
type config struct {
	agent.Config
	options
	// set is the set of the plan. The agent gets its skills in the
	// folder of [encoder].
	set def.Set
	// state gives the state of the agent to the BeforeTool hooks. Nil
	// gives the zero state, for a process that runs no turn.
	state func() agent.State
	// answer is the mode of gopi that answers each question of the
	// agent after the checks of a guarded config. The default is
	// [permission.Default], which asks the approve function.
	answer permission.Mode
}

// newConfig returns the config of c with o. It fails for a field of c
// that ACP cannot honor. Dir and AddDirs become absolute paths, because
// ACP needs an absolute cwd and absolute additionalDirectories. An
// empty Dir is the working folder of the process.
//
// A config with a check of each call, which [guarded] reports, runs the
// agent in the mode [permission.Default] if o has an id for it, because
// in that mode the agent asks about each edit and each command. The Mode
// of c then answers the questions: see [conn.ask]. A config with no
// check runs the agent in the mode of its Mode.
func newConfig(o options, c agent.Config) (config, error) {
	answer, err := permission.ParseMode(string(c.Mode))
	if err != nil {
		return config{}, fmt.Errorf("%s: %w", o.name, err)
	}
	_, hasDefault := o.modes[permission.Default]
	if guarded(c) && hasDefault {
		c.Mode = permission.Default
	} else {
		answer = permission.Default
	}
	if err := unsupported(c); err != nil {
		return config{}, fmt.Errorf("%s: %w", o.name, err)
	}
	dir, err := filepath.Abs(c.Dir)
	if err != nil {
		return config{}, fmt.Errorf("%s: %w", o.name, err)
	}
	c.Dir = dir
	addDirs := make([]string, 0, len(c.AddDirs))
	for _, d := range c.AddDirs {
		abs, err := filepath.Abs(d)
		if err != nil {
			return config{}, fmt.Errorf("%s: %w", o.name, err)
		}
		addDirs = append(addDirs, abs)
	}
	c.AddDirs = addDirs
	return config{
		Config:  c,
		options: o,
		answer:  answer,
	}, nil
}

// guarded reports whether c checks each call of the agent: a Deny rule
// with content, or a BeforeTool hook. The runner checks a call only when
// the agent asks about it.
func guarded(c agent.Config) bool {
	denyContent := slices.ContainsFunc(c.Deny, func(rule string) bool {
		_, content := tool.SplitRule(rule)
		return content != ""
	})
	return denyContent || len(c.Hooks) > 0
}

// unsupported returns an error that wraps [errors.ErrUnsupported] and
// names the first field of c that ACP cannot honor. ACP has no call to
// limit the paths of the agent, to set the size of a compaction, or to
// remove a tool. A Deny rule with content and a BeforeTool hook need
// the agent in the mode Default, because the runner checks a call when
// the agent asks about it. [newConfig] sets this mode if the [Modes] map
// has an id for it. Without the id, the agent can run calls with no
// question.
func unsupported(c agent.Config) error {
	limits := c.Limits != (permission.Limits{})
	wholeTool := slices.ContainsFunc(c.Deny, func(rule string) bool {
		_, content := tool.SplitRule(rule)
		return content == ""
	})
	asksEach := c.Mode == permission.Default
	mode := string(c.Mode)
	if mode == "" {
		mode = "of the agent"
	}
	if i := slices.IndexFunc(c.Deny, func(rule string) bool {
		_, content := tool.SplitRule(rule)
		return content != ""
	}); i >= 0 && !asksEach {
		return fmt.Errorf("the Deny rule %q in the mode %s: the agent can run a call with no question, so the rule cannot apply: %w", c.Deny[i], mode, errors.ErrUnsupported)
	}
	if len(c.Hooks) > 0 && !asksEach {
		return fmt.Errorf("a BeforeTool hook in the mode %s: the agent can run a call with no question, so the hook cannot apply: %w", mode, errors.ErrUnsupported)
	}
	var field string
	switch {
	case limits:
		field = "Limits"
	case c.AutoCompact > 0:
		field = "AutoCompact"
	case c.ToolNames != nil:
		field = "ToolNames"
	case wholeTool:
		field = "Deny"
	default:
		return nil
	}
	return fmt.Errorf("the config field %s: ACP has no control for it: %w", field, errors.ErrUnsupported)
}

// runner runs one session of an ACP agent. It implements
// [agent.Runner].
type runner struct {
	opts    options
	core    *cliagent.Core
	cfgs    *cliagent.Configs[config]
	session resume.ID
	// skills is the cache of the driver, which each list of commands
	// fills.
	skills *cliagent.SkillCache

	mu sync.Mutex
	// conn is the open process, or nil.
	conn *conn
	// sessionID is the ACP session of conn.
	sessionID string
	// model is the model of the session.
	model string
	// skillKey is the key of the commands of conn.
	skillKey cliagent.SkillKey
	// commands is the last list of the commands of the agent, with the
	// key listedKey. Compact reads it, because the cache of the driver
	// drops a list after [cliagent.SkillTTL].
	commands  []agent.Skill
	listedKey cliagent.SkillKey
	// used is the count of the tokens in the context of the session
	// after the last turn, or 0 if no turn gave one.
	used int
	// blocks is the count of the user text blocks that the session got. The
	// log keeps it as the value [blocksKey].
	blocks int
	// closes counts the calls of Close. A connect that sees a Close
	// after its start stops its process, so Close leaves no process.
	closes int
	// images reports that the agent of conn takes image blocks.
	images bool
	// fresh reports that the session of conn is new and not a fork, and
	// the next prompt must carry the sections of the log, because the
	// agent has no system prompt of the client.
	fresh bool

	// steerMu guards steer, and the send and the drain of steerReady.
	// steer holds the entries of the steers that no turn sent.
	// steerReady tells the active run that a steer waits.
	steerMu    sync.Mutex
	steer      []session.Entry
	steerReady chan struct{}
}

// steerRunner is the runner of a driver with the [Steer] option.
type steerRunner struct {
	*runner
}

// Steer implements [agent.Steerer]. The active run sends the text and
// the files of entries to the agent at once, as a session/prompt. The
// log keeps the entries after the results of the open tool calls,
// before the next reply, because the model reads them at its next
// model call. With no active run, Steer keeps the entries for
// [steerRunner.TakeSteer]. Steer is safe for concurrent use.
func (s steerRunner) Steer(entries ...session.Entry) {
	s.steerMu.Lock()
	defer s.steerMu.Unlock()
	s.steer = append(s.steer, entries...)
	select {
	case s.steerReady <- struct{}{}:
	default:
	}
}

// TakeSteer implements [agent.Steerer]. It removes the entries of the
// steers that no run sent. A host runs them next.
func (s steerRunner) TakeSteer() []session.Entry {
	return s.takeSteer()
}

// takeSteer removes and returns the entries of the steers that no run
// sent, and drains the signal of steerReady. Steer sets the signal
// under the same lock, so a signal stays only while a steer waits, and
// the next run does not send a steer that a host took.
func (r *runner) takeSteer() []session.Entry {
	r.steerMu.Lock()
	defer r.steerMu.Unlock()
	out := r.steer
	r.steer = nil
	select {
	case <-r.steerReady:
	default:
	}
	return out
}

// giveBack puts entries before the waiting steers, for TakeSteer.
func (r *runner) giveBack(entries []session.Entry) {
	r.steerMu.Lock()
	defer r.steerMu.Unlock()
	r.steer = append(slices.Clone(entries), r.steer...)
}

// Log implements [agent.Runner].
func (r *runner) Log() *session.Log { return r.core.Log() }

// State implements [agent.Runner].
func (r *runner) State() agent.State { return r.core.State() }

// compactCommand is the command of the agent that compacts the session.
const compactCommand = "compact"

// Compact implements [agent.Runner]. If the last run of the runner, or
// else the last run in the same folder with the same set in the cache
// of the driver, listed the command "/compact", Compact sends it as
// a prompt, and stores the compaction with Before as the tokens in the
// context after the last turn. ACP reports no size after /compact, so
// After is 0. The agent sends no summary. Compact ignores the
// instructions. If no run listed the command, the run fails with an
// error that wraps [errors.ErrUnsupported].
func (r *runner) Compact(ctx context.Context, _ string) *agent.Stream {
	return stream.New(func(push func(agent.Event)) ([]ai.Message, error) {
		e, err := r.core.Start(push)
		if err != nil {
			return nil, err
		}
		_, live := r.live()
		cfg, err := r.cfgs.Get(ctx, !live)
		if err != nil {
			return e.Finish(ctx, ai.Usage{}, err)
		}
		offered, err := r.offers(ctx, cfg, compactCommand)
		if err != nil {
			return e.Finish(ctx, ai.Usage{}, err)
		}
		if !offered {
			err := fmt.Errorf("%s: compact: %w", r.opts.name, errors.ErrUnsupported)
			return e.Finish(ctx, ai.Usage{}, err)
		}
		c, err := r.ensure(ctx, cfg)
		if err != nil {
			return e.Finish(ctx, ai.Usage{}, err)
		}
		r.mu.Lock()
		t := &turn{
			conn:       c,
			emitter:    e,
			sessionID:  r.sessionID,
			model:      r.model,
			toolCall:   cfg.toolCall,
			toolResult: cfg.toolResult,
			turnCheck:  cfg.turnCheck,
			commands:   r.keepCommands,
		}
		data := session.Compaction{
			Strategy: r.opts.name,
			Trigger:  session.TriggerManual,
			Before:   r.used,
			Model:    r.model,
		}
		r.mu.Unlock()
		prompt := []contentBlock{{Type: "text", Text: "/" + compactCommand}}
		ref, err := r.addBlocks(ctx, textBlocks(prompt))
		if err != nil {
			return e.Finish(ctx, ai.Usage{}, err)
		}
		e.Ref = ref
		e.CompactionStart()
		usage, err := t.run(ctx, prompt)
		err = errors.Join(err, r.endTurn(ctx, c, t, prompt))
		if err != nil {
			e.CompactionFailed(data, err.Error())
			return e.FinishByModel(ctx, map[string]ai.Usage{t.model: usage}, err)
		}
		data.Usage = usage
		err = e.Compaction(ctx, data)
		return e.FinishByModel(ctx, map[string]ai.Usage{t.model: usage}, err)
	})
}

// offers reports whether the last run of cfg listed the command name:
// a run of this runner, or else a run of the driver in the cache.
func (r *runner) offers(ctx context.Context, cfg config, name string) (bool, error) {
	key, err := skillKey(cfg)
	if err != nil {
		return false, err
	}
	r.mu.Lock()
	listed, ok := r.commands, r.commands != nil && r.listedKey == key
	r.mu.Unlock()
	if !ok {
		listed, err = r.skills.Get(ctx, key, func() ([]agent.Skill, error) {
			return nil, errNoList
		})
	}
	if errors.Is(err, errNoList) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(listed, func(s agent.Skill) bool {
		return s.Name == name
	}), nil
}

// endTurn keeps the count of the tokens of t, and drops c if the turn
// left the process in a state that does not serve the next run. If the
// agent did not take prompt, endTurn takes its text blocks out of the
// count, because the replay of the session does not have them.
func (r *runner) endTurn(ctx context.Context, c *conn, t *turn, prompt []contentBlock) error {
	if t.used > 0 {
		r.mu.Lock()
		r.used = t.used
		r.mu.Unlock()
	}
	if t.dead {
		r.drop(c)
	}
	if !t.rejected {
		return nil
	}
	_, err := r.addBlocks(ctx, -textBlocks(prompt))
	return err
}

// Close implements [agent.Runner]. It stops the process. The next Run
// starts a new process, and resumes the session.
func (r *runner) Close() error {
	r.mu.Lock()
	c := r.conn
	r.conn = nil
	r.closes++
	r.mu.Unlock()
	if c == nil {
		return nil
	}
	return c.close()
}

// Run implements [agent.Runner]. It appends entries to the log and
// sends their text and images as one prompt. An image goes as a text
// note to an agent with no image in its promptCapabilities, because
// ACP v1 sets it to false by default. If ctx ends, the runner
// sends session/cancel, and the stream fails with the context error.
func (r *runner) Run(ctx context.Context, entries ...session.Entry) *agent.Stream {
	return stream.New(func(push func(agent.Event)) ([]ai.Message, error) {
		if len(cliagent.Input(entries)) == 0 {
			return nil, fmt.Errorf("%s: a run needs an entry with text or a file", r.opts.name)
		}
		return r.run(ctx, entries, push)
	})
}

// run is the producer behind [runner.Run].
func (r *runner) run(ctx context.Context, entries []session.Entry, push func(agent.Event)) ([]ai.Message, error) {
	_, live := r.live()
	cfg, err := r.cfgs.Get(ctx, !live)
	if err != nil {
		e, startErr := r.core.Start(push)
		if startErr != nil {
			return nil, startErr
		}
		return e.Finish(ctx, ai.Usage{}, err)
	}
	e, change, err := r.core.StartInput(ctx, push, cfg.Sections)
	if err != nil {
		return nil, err
	}
	// Connect before the input, so that a failed start stores no input
	// that the agent never got.
	c, err := r.ensure(ctx, cfg)
	if err != nil {
		return e.Finish(ctx, ai.Usage{}, err)
	}
	stored := entries
	if change != nil {
		stored = append([]session.Entry{session.NewEntry(*change)}, entries...)
	}
	if err := e.Input(ctx, stored); err != nil {
		return e.Finish(ctx, ai.Usage{}, err)
	}
	r.mu.Lock()
	images := r.images
	r.mu.Unlock()
	prompt := promptBlocks(r.system(change), cliagent.Input(entries), images)

	r.mu.Lock()
	t := &turn{
		conn:       c,
		emitter:    e,
		sessionID:  r.sessionID,
		model:      r.model,
		toolCall:   cfg.toolCall,
		toolResult: cfg.toolResult,
		turnCheck:  cfg.turnCheck,
		commands:   r.keepCommands,
	}
	if r.opts.steer {
		t.steer = &steering{
			ready:     r.steerReady,
			take:      r.takeSteer,
			giveBack:  r.giveBack,
			addBlocks: r.addBlocks,
			images:    images,
		}
	}
	fresh := r.fresh
	r.fresh = false
	r.mu.Unlock()
	ref, err := r.addBlocks(ctx, textBlocks(prompt))
	if err != nil {
		return e.Finish(ctx, ai.Usage{}, err)
	}
	e.Ref = ref
	usage, err := t.run(ctx, prompt)
	if t.rejected {
		// The agent did not get the sections, so the next prompt
		// carries them.
		r.mu.Lock()
		r.fresh = fresh
		r.mu.Unlock()
	}
	err = errors.Join(err, r.endTurn(ctx, c, t, prompt))
	return e.FinishByModel(ctx, map[string]ai.Usage{t.model: usage}, err)
}

// textBlocks returns the number of text blocks of prompt.
func textBlocks(prompt []contentBlock) int {
	n := 0
	for _, b := range prompt {
		if b.Type == "text" {
			n++
		}
	}
	return n
}

// blocksKey is the key of the value of the log that keeps the count of
// the user blocks of the session.
const blocksKey = "blocks"

// blocksValue returns the value of the log that keeps the count of the
// user blocks of the session.
func (r *runner) blocksValue() session.Value[int] {
	return resume.Value[int](r.opts.name, blocksKey)
}

// addBlocks adds n to the count of the user blocks of the session, and
// keeps the count in the log. It returns the Ref of the turn that sends
// the blocks: the session and the count. ACP has no ID for a turn. The
// replay of session/load by the Antigravity CLI has one user chunk for
// each text block, and none for an image, so the count has only the
// text blocks, and a fork can tell from it whether its point is the
// last turn.
func (r *runner) addBlocks(ctx context.Context, n int) (string, error) {
	r.mu.Lock()
	r.blocks += n
	count := r.blocks
	sessionID := r.sessionID
	r.mu.Unlock()
	if err := r.blocksValue().Set(context.WithoutCancel(ctx), r.core.Log(), count); err != nil {
		return "", err
	}
	ref := resume.Point{
		CLI:          r.opts.name,
		Conversation: sessionID,
		Message:      strconv.Itoa(count),
	}.Ref()
	return ref, nil
}

// keepCommands keeps the commands of the agent as the CLI skills of
// the key of the open process.
func (r *runner) keepCommands(commands []command) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.keepCommandsLocked(r.skillKey, commands)
}

// keepCommandsLocked keeps commands as the CLI skills of key. The
// caller holds r.mu.
func (r *runner) keepCommandsLocked(key cliagent.SkillKey, commands []command) {
	skills := make([]agent.Skill, 0, len(commands))
	for _, c := range commands {
		skills = append(skills, agent.Skill{
			Name:        c.Name,
			Description: c.Description,
		})
	}
	r.commands = skills
	r.listedKey = key
	r.skills.Put(key, skills)
}

// system returns the text of the system prompt that goes before the
// input: the sections of the log for a new session, then the change of
// the sections. ACP v1 has no field for a system prompt, so the agent
// gets it as text in the prompt.
func (r *runner) system(change *ai.Message) string {
	r.mu.Lock()
	fresh := r.fresh
	r.mu.Unlock()
	var parts []string
	if fresh {
		if text := sections.Text(r.core.Log().Messages()); text != "" {
			parts = append(parts, text)
		}
	}
	if change != nil {
		parts = append(parts, transcript.SystemText(change.Content))
	}
	return joinText(parts)
}

// live returns the open process, and whether a run can use it.
func (r *runner) live() (*conn, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	ok := r.conn != nil && r.conn.alive()
	return r.conn, ok
}

// ensure returns the open process, or starts one with [runner.connect]
// if the process exited, also after the run checked it.
func (r *runner) ensure(ctx context.Context, cfg config) (*conn, error) {
	if c, ok := r.live(); ok {
		return c, nil
	}
	return r.connect(ctx, cfg)
}

// connect starts the process of cfg, and opens the session: it resumes
// the stored session, or starts a new one. Then it sets the mode, the
// model, and the effort of cfg.
func (r *runner) connect(ctx context.Context, cfg config) (*conn, error) {
	r.mu.Lock()
	old := r.conn
	closes := r.closes
	r.mu.Unlock()
	if old != nil {
		r.drop(old)
	}
	stored, err := r.session.Get(r.core.Log())
	if err != nil {
		return nil, err
	}
	cfg.state = r.core.State
	c, err := startProcess(cfg)
	if err != nil {
		return nil, err
	}
	caps, err := c.initialize(ctx, cfg.authMethod())
	if err != nil {
		c.kill()
		return nil, err
	}
	prompt := ""
	if caps.appendsPrompt() {
		prompt = sections.Text(r.core.Log().Messages())
	}
	res, forked, blocks, err := r.open(ctx, c, caps, cfg, stored, prompt)
	if err != nil {
		c.kill()
		return nil, err
	}
	if err := setup(ctx, c, res, cfg); err != nil {
		c.kill()
		return nil, err
	}

	model := cfg.Model.ID
	if model == "" && res.Models != nil {
		model = res.Models.CurrentModelID
	}
	if o, ok := option(res.ConfigOptions, configModel); ok && model == "" {
		model = o.CurrentValue
	}
	key, err := skillKey(cfg)
	if err != nil {
		c.kill()
		return nil, err
	}
	// The runner stores the session only after a start that works, so a
	// failed start leaves no session that never got the sections.
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closes != closes {
		c.kill()
		return nil, fmt.Errorf("%s: the runner closed during the start of the agent", cfg.name)
	}
	if err := r.session.Save(ctx, r.core.Log(), res.SessionID); err != nil {
		c.kill()
		return nil, err
	}
	if forked {
		if err := resume.ClearFork(ctx, r.core.Log()); err != nil {
			c.kill()
			return nil, err
		}
	}
	r.conn = c
	r.skillKey = key
	if commands := c.listedCommands(); commands != nil {
		r.keepCommandsLocked(key, commands)
	}
	r.sessionID = res.SessionID
	r.model = model
	r.blocks = blocks
	r.fresh = stored == "" && !forked && !caps.appendsPrompt()
	r.images = caps.PromptCapabilities.Image
	return c, nil
}

// startProcess starts the process of cfg. A command that is not
// installed fails with [agent.ErrNotInstalled].
func startProcess(cfg config) (*conn, error) {
	if len(cfg.command) == 0 {
		return nil, fmt.Errorf("%s: the driver has no command", cfg.name)
	}
	args := cfg.command[1:]
	if cfg.NoNativeMemory {
		args = slices.Concat(cfg.noMemory, args)
	}
	cmd := exec.Command(cfg.command[0], args...)
	cmd.Dir = cfg.Dir
	cmd.Env = cliproc.Environ(nil, cfg.env)
	p, err := acphook.Start(cmd)
	missing := errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist)
	if missing {
		return nil, fmt.Errorf("%s: start %s: %w: %w", cfg.name, cfg.command[0], agent.ErrNotInstalled, err)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: start %s: %w", cfg.name, cfg.command[0], err)
	}
	return dial(cfg.name, p, cfg), nil
}

// open opens the session of cfg and returns it, with the count of the
// user blocks that the session has. With a stored session ID, it is
// session/resume. With a pending fork of the CLI, it is session/fork,
// and forked is true. Otherwise it is session/new, with prompt in the
// _meta if prompt is not empty. A session that the agent cannot find
// fails with [agent.ErrNoConversation], and open clears the stored ID
// or the fork, so the next run starts a new session.
func (r *runner) open(ctx context.Context, c *conn, caps agentCapabilities, cfg config, stored, prompt string) (res sessionResult, forked bool, blocks int, err error) {
	dirs, err := dirs(cfg)
	if err != nil {
		return res, false, 0, err
	}
	params := sessionParams{
		Cwd:                   cfg.Dir,
		MCPServers:            mcpServers(cfg.MCP),
		AdditionalDirectories: dirs,
	}
	if stored != "" {
		res, err = reopen(ctx, c, caps, params, stored)
		if errors.Is(err, errLost) {
			return res, false, 0, errors.Join(
				fmt.Errorf("%s: %w: %w", cfg.name, agent.ErrNoConversation, err),
				r.session.Clear(ctx, r.core.Log()),
			)
		}
		if res.SessionID == "" {
			res.SessionID = stored
		}
		blocks, _, verr := r.blocksValue().Get(r.core.Log())
		return res, false, blocks, errors.Join(err, verr)
	}
	fork, ok, err := resume.Fork(r.core.Log(), cfg.name)
	if err != nil {
		return res, false, 0, err
	}
	if ok {
		res, err = r.fork(ctx, c, caps, cfg, params, fork)
		if err != nil {
			return res, false, 0, err
		}
		blocks, _ := strconv.Atoi(fork.Message)
		return res, true, blocks, r.blocksValue().Set(context.WithoutCancel(ctx), r.core.Log(), blocks)
	}
	if prompt != "" {
		params.Meta = newSessionMeta(prompt)
	}
	err = c.call(ctx, methodNew, params, &res)
	if err != nil {
		return res, false, 0, err
	}
	return res, false, 0, r.blocksValue().Set(context.WithoutCancel(ctx), r.core.Log(), 0)
}

// fork forks the session of the point p with session/fork. session/fork
// copies the whole session and takes no point in it. So fork first
// replays the session with session/load, and counts its user blocks.
// If the count is not the count of p, p is not the last turn, and fork
// fails with an error that wraps [errors.ErrUnsupported]. The fork
// stays pending, because a new session would have no history. A point
// with no count, and an agent with no session/fork or no session/load,
// fail the same way.
func (r *runner) fork(ctx context.Context, c *conn, caps agentCapabilities, cfg config, params sessionParams, p resume.Point) (sessionResult, error) {
	var res sessionResult
	want, err := strconv.Atoi(p.Message)
	if err != nil || want < 1 {
		return res, fmt.Errorf("%s: fork at %q: %w: the point names no count of user blocks", cfg.name, p.Ref(), errors.ErrUnsupported)
	}
	if !caps.forks() {
		return res, fmt.Errorf("%s: fork: %w: the agent has no session/fork", cfg.name, errors.ErrUnsupported)
	}
	if !caps.LoadSession {
		return res, fmt.Errorf("%s: fork: %w: the agent has no session/load to find the last turn", cfg.name, errors.ErrUnsupported)
	}
	params.SessionID = p.Conversation
	got := 0
	err = c.callEach(ctx, methodLoad, params, nil, func(m message) {
		var u updateParams
		if json.Unmarshal(m.Params, &u) != nil {
			return
		}
		if u.SessionID == p.Conversation && u.Update.SessionUpdate == updateUser {
			got++
		}
	})
	c.forgetCalls()
	if lostSession(err) {
		return res, errors.Join(
			fmt.Errorf("%s: %w: %w", cfg.name, agent.ErrNoConversation, err),
			resume.ClearFork(ctx, r.core.Log()),
		)
	}
	if err != nil {
		return res, err
	}
	if got != want {
		return res, fmt.Errorf(
			"%s: fork at %q: %w: the point is block %d of %d, not the last turn, and session/fork copies the whole session",
			cfg.name,
			p.Ref(),
			errors.ErrUnsupported,
			want,
			got,
		)
	}
	err = c.call(ctx, methodFork, params, &res)
	if lostSession(err) {
		return res, errors.Join(
			fmt.Errorf("%s: %w: %w", cfg.name, agent.ErrNoConversation, err),
			resume.ClearFork(ctx, r.core.Log()),
		)
	}
	return res, err
}

// dirs returns the additionalDirectories of cfg: the AddDirs, then the
// folder of the skills of the set, if the set has skills. The agent reads
// the skills of the folder as the skills of a workspace.
func dirs(cfg config) ([]string, error) {
	folder, err := defsdir.Write(cfg.set, encoder{name: cfg.name})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", cfg.name, err)
	}
	if folder == "" || len(cfg.set.Skills) == 0 {
		return cfg.AddDirs, nil
	}
	return append(slices.Clip(cfg.AddDirs), folder), nil
}

// errLost is the error of a stored session that the agent cannot open.
var errLost = errors.New("the agent cannot open the stored session")

// reopen opens the stored session of params. With session/resume, it
// resumes the session. If the agent has no session/resume, or if the
// resume fails with the code -32603 and the agent has session/load, it
// loads the session, and drops the replay and the calls of the replay.
// The Antigravity CLI fails a resume with -32603 for a session that it
// cannot read, and a load with -32002 for a session that it cannot find. An error that wraps
// [errLost] says that the session is lost: a resume or a load with
// -32002, or an agent with neither method.
func reopen(ctx context.Context, c *conn, caps agentCapabilities, params sessionParams, stored string) (sessionResult, error) {
	var res sessionResult
	params.SessionID = stored
	if caps.resumes() {
		err := c.call(ctx, methodResume, params, &res)
		if lostSession(err) {
			return res, fmt.Errorf("%w: %w", errLost, err)
		}
		if !internalError(err) || !caps.LoadSession {
			return res, err
		}
	}
	if !caps.LoadSession {
		return res, fmt.Errorf("%w: the agent has no session/resume and no session/load", errLost)
	}
	err := c.call(ctx, methodLoad, params, &res)
	c.forgetCalls()
	if lostSession(err) {
		return res, fmt.Errorf("%w: %w", errLost, err)
	}
	return res, err
}

// internalError reports whether err is the JSON-RPC error -32603.
func internalError(err error) bool {
	var rpc *rpcError
	return errors.As(err, &rpc) && rpc.Code == errInternal
}

// lostSession reports whether err says that the agent cannot find the
// session.
func lostSession(err error) bool {
	var rpc *rpcError
	return errors.As(err, &rpc) && rpc.Code == errResourceNotFound
}

// setup sets the mode, the model, and the effort of cfg on the session
// res. An empty field keeps the default of the agent. [ai.ThinkingOff]
// keeps the default effort, because ACP has no level that turns thinking
// off.
func setup(ctx context.Context, c *conn, res sessionResult, cfg config) error {
	sessionID := res.SessionID
	if cfg.Mode != "" {
		id, err := modeID(cfg, res.Modes)
		if err != nil {
			return err
		}
		params := setModeParams{
			SessionID: sessionID,
			ModeID:    id,
		}
		if err := c.call(ctx, methodSetMode, params, nil); err != nil {
			return err
		}
	}
	options := []setConfigParams{}
	if cfg.Model.ID != "" {
		id, err := configID(cfg, res, configModel, "Model")
		if err != nil {
			return err
		}
		options = append(options, setConfigParams{
			SessionID: sessionID,
			ConfigID:  id,
			Value:     cfg.Model.ID,
		})
	}
	effort := cfg.Effort != "" && cfg.Effort != ai.ThinkingOff
	if effort {
		id, err := configID(cfg, res, configEffort, "Effort")
		if err != nil {
			return err
		}
		options = append(options, setConfigParams{
			SessionID: sessionID,
			ConfigID:  id,
			Value:     string(cfg.Effort),
		})
	}
	for _, o := range options {
		if err := c.call(ctx, methodSetConfig, o, nil); err != nil {
			return err
		}
	}
	return nil
}

// configID returns the id of the config option of the category name
// in res. A session that lists no config options and no models gets
// name, because ACP leaves them out of the result of session/load,
// session/resume, and session/fork. Otherwise a session with no such
// option fails with [errors.ErrUnsupported] for field: ACP v1 sets a
// model only with a config option.
func configID(cfg config, res sessionResult, name, field string) (string, error) {
	if o, ok := option(res.ConfigOptions, name); ok {
		return o.ID, nil
	}
	listsNothing := res.ConfigOptions == nil && res.Models == nil
	if listsNothing {
		return name, nil
	}
	return "", fmt.Errorf(
		"%s: %s: the session has no config option of the category %q: %w",
		cfg.name,
		field,
		name,
		errors.ErrUnsupported,
	)
}

// modeID returns the ACP mode id of the Mode of cfg. It fails with
// [errors.ErrUnsupported] if the map of cfg has no id for the mode, or
// if the session offers modes and not the id. A session that offers no
// modes takes the id, because ACP leaves the modes out of the result of
// session/load, session/resume, and session/fork.
func modeID(cfg config, offered *sessionModes) (string, error) {
	id, mapped := cfg.modes[cfg.Mode]
	isOffered := offered == nil || slices.ContainsFunc(offered.AvailableModes, func(m modeInfo) bool {
		return m.ID == id
	})
	if !mapped || !isOffered {
		return "", fmt.Errorf(
			"%s: the mode %q: the session has no mode for it: %w",
			cfg.name,
			cfg.Mode,
			errors.ErrUnsupported,
		)
	}
	return id, nil
}

// mcpServers returns servers as the mcpServers of session/new. The list
// and each list in a server are never nil, because ACP needs the
// fields. The env and the headers are sorted by name, so the request is
// the same on each start.
func mcpServers(servers []agent.MCPServer) []any {
	out := make([]any, 0, len(servers))
	for _, s := range servers {
		if s.Type == agent.MCPHTTP {
			out = append(out, httpServer{
				Type:    agent.MCPHTTP,
				Name:    s.Name,
				URL:     s.URL,
				Headers: entries(s.Headers),
			})
			continue
		}
		args := s.Args
		if args == nil {
			args = []string{}
		}
		out = append(out, stdioServer{
			Name:    s.Name,
			Command: s.Command,
			Args:    args,
			Env:     entries(s.Env),
		})
	}
	return out
}

// entries returns m as entries, sorted by name. The list is never nil.
func entries(m map[string]string) []envEntry {
	out := []envEntry{}
	for _, name := range slices.Sorted(maps.Keys(m)) {
		out = append(out, envEntry{
			Name:  name,
			Value: m[name],
		})
	}
	return out
}

// drop kills c and forgets it, so that the next Run starts a new
// process.
func (r *runner) drop(c *conn) {
	r.mu.Lock()
	if r.conn == c {
		r.conn = nil
	}
	r.mu.Unlock()
	c.kill()
}
