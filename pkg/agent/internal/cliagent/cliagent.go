// Package cliagent holds the part of a CLI agent that does not depend
// on its CLI. A [Core] opens the session of the agent and starts each
// run. An [Emitter]
// turns the output of the CLI into [agent.Event] values and log
// entries.
//
// The CLI runs its own loop and its own tools. An Emitter mirrors that
// loop, with the same event order as [agent.Agent]:
//
//	agent_start
//	  turn_start
//	    message_start, message_end...                    (input, turn 1 only)
//	    message_start, message_update..., message_end    (assistant)
//	    tool_execution_start, tool_execution_end,
//	    message_start, message_end                       (per tool call)
//	  turn_end
//	  ...
//	agent_end
//
// A turn is one assistant message and the tool results that follow it.
// The next assistant message starts the next turn.
//
// The log stores each message before its message_end, and the
// message_end has the ID of the entry. So a consumer that reads a
// message_end knows that the store has the message. A message_end with
// no content is the end of a message that the log does not keep.
//
// Each event changes a [State] before the stream gets it, so the state
// of a CLI agent follows its runs as the state of [agent.Agent] does.
package cliagent

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/internal/clihook"
	"github.com/sonnes/gopi/pkg/agent/internal/defsdir"
	"github.com/sonnes/gopi/pkg/agent/internal/sections"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/internal/resolve"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/session"
	"github.com/sonnes/gopi/pkg/tool"
)

// Core is the session of a CLI agent: its log, its store, its state,
// and the error of a hook that stopped the CLI. It lives as long as the agent.
type Core struct {
	// name is the name of the CLI, such as "claude". Each error of the
	// core starts with it.
	name  string
	log   *session.Log
	store session.Storer
	state *State
	stops clihook.StopErr
	// actor is the actor of each assistant message and tool result
	// that a run stores. [Open] sets it from [agent.Config.EntryActor].
	actor session.Actor
}

// New returns the core of an agent over an unsaved log.
func New(name string) *Core {
	return newCore(name, session.New(), nil)
}

// Open returns the core of an agent of c over the session c.SessionID.
// Without a Store in c, Open keeps the session in a
// [session.MemoryStore]. Each run writes its messages and its tool
// results as [agent.Config.EntryActor] of c.
func Open(ctx context.Context, name string, c agent.Config) (*Core, error) {
	store := c.Store
	if store == nil {
		store = session.NewMemoryStore()
	}
	log, err := session.Open(ctx, store, c.SessionID)
	if err != nil {
		return nil, err
	}
	core := newCore(name, log, store)
	core.actor = c.EntryActor()
	return core, nil
}

// Resolve returns the plan of an agent of the CLI name with the config
// c. See [resolve.Agent]. The CLI has a skill tool if the Tools of c
// have [tool.Skill]. A preloaded skill names its folder in the folder
// of [defsdir.Write] with enc, so the model can open its support files.
// A nil enc is a CLI that reads no folder of skills, and a preloaded
// skill names no folder.
// The config of the plan blocks each call that a Deny rule with content
// matches, as [withDenyRules] says.
func Resolve(ctx context.Context, name string, c agent.Config, enc defsdir.Encoder) (resolve.Plan, error) {
	rt := runtime{
		enc:       enc,
		skillTool: slices.ContainsFunc(c.Tools, func(t tool.Tool) bool { return t.Info().Name == tool.Skill }),
	}
	plan, err := resolve.Agent(ctx, c, rt)
	if err != nil {
		return resolve.Plan{}, fmt.Errorf("%s: %w", name, err)
	}
	plan.Config = withDenyRules(plan.Config)
	return plan, nil
}

// Configs gives the config of each start of a CLI. A CLI reads its
// definitions when it starts, so the driver resolves the agent file
// again at each start, with [Resolve]. An edit of a definition file then
// reaches the next start of the CLI. C is the config of the driver,
// which build makes from the plan.
type Configs[C any] struct {
	name  string
	base  agent.Config
	enc   defsdir.Encoder
	build func(resolve.Plan) (C, error)

	mu   sync.Mutex
	last C
	// loaded reports that [Configs.Load] resolved last, and no start
	// used it yet.
	loaded bool
}

// NewConfigs returns the configs of an agent of the CLI name with the
// config c. It reads no file.
func NewConfigs[C any](
	name string,
	c agent.Config,
	enc defsdir.Encoder,
	build func(resolve.Plan) (C, error),
) *Configs[C] {
	return &Configs[C]{
		name:  name,
		base:  c,
		enc:   enc,
		build: build,
	}
}

// Base returns the config that the driver got, without the agent file.
func (c *Configs[C]) Base() agent.Config { return c.base }

// Load resolves the agent file with ctx, so a bad config fails before
// the first start. The next start uses this config, and does not
// resolve the file again.
func (c *Configs[C]) Load(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	cfg, err := c.resolve(ctx)
	if err != nil {
		return err
	}
	c.last = cfg
	c.loaded = true
	return nil
}

// Get returns the config of a run. If start is true, the run starts the
// CLI, and Get resolves the agent file with ctx, unless [Configs.Load]
// resolved it for this start. Otherwise Get returns the config of the
// last start. A failed resolve keeps the config of the last start.
func (c *Configs[C]) Get(ctx context.Context, start bool) (C, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !start {
		return c.last, nil
	}
	if c.loaded {
		c.loaded = false
		return c.last, nil
	}
	cfg, err := c.resolve(ctx)
	if err != nil {
		var zero C
		return zero, err
	}
	c.last = cfg
	return cfg, nil
}

// resolve returns the config of a plan of the base config.
func (c *Configs[C]) resolve(ctx context.Context) (C, error) {
	plan, err := Resolve(ctx, c.name, c.base, c.enc)
	if err != nil {
		var zero C
		return zero, err
	}
	return c.build(plan)
}

// withDenyRules returns c with a check of each rule of its Deny that
// has content, such as "Bash(git push *)". A CLI takes only a whole
// tool to remove, so the agent checks such a rule itself:
//
//   - A BeforeTool hook denies a call that a rule matches. Claude Code
//     calls it for each tool call.
//   - The Approve function of c denies a request for such a call. A
//     CLI with no hooks, such as Codex, asks for each call that its
//     approval policy does not trust. A nil Approve stays nil, because
//     it changes the approval policy of Codex.
//
// The rules match as in [permission.Rules.Check], from the Dir of c.
// The caller of a driver can check the same rules, so a call can get
// two checks. Both give the same answer.
func withDenyRules(c agent.Config) agent.Config {
	var content []string
	for _, rule := range c.Deny {
		if _, rest := tool.SplitRule(rule); rest != "" {
			content = append(content, rule)
		}
	}
	if len(content) == 0 {
		return c
	}
	rules := permission.Rules{Deny: content}
	dir := c.Dir
	denied := func(call ai.ToolCall) (string, bool) {
		match, rule, err := rules.Check(call, dir)
		if err != nil {
			return err.Error(), true
		}
		if match != permission.DenyMatch {
			return "", false
		}
		return permission.DenyReason(rule, call.Name), true
	}

	hook := agent.BeforeTool(func(_ context.Context, _ agent.State, call ai.ToolCall) (ai.ToolCall, error) {
		if reason, ok := denied(call); ok {
			return call, agent.Deny(reason)
		}
		return call, nil
	})
	c.Hooks = append(slices.Clip(c.Hooks), hook)
	if approve := c.Approve; approve != nil {
		c.Approve = func(ctx context.Context, req agent.ApprovalRequest) (agent.Decision, error) {
			if reason, ok := denied(req.Call); ok {
				return agent.Decision{Message: reason}, nil
			}
			return approve(ctx, req)
		}
	}
	return c
}

// runtime is the [resolve.Runtime] of a CLI.
type runtime struct {
	enc       defsdir.Encoder
	skillTool bool
}

func (r runtime) SkillTool() bool { return r.skillTool }

// SkillFolder writes set with the encoder of the CLI, and returns the
// folder of s in it. The driver writes the same set at each start of
// the CLI, so the folder is the same. A CLI with no encoder reads no
// folder of skills, so the skill has no folder.
func (r runtime) SkillFolder(set def.Set, s def.Skill) (string, error) {
	if r.enc == nil {
		return "", nil
	}
	dir, err := defsdir.Write(set, r.enc)
	if err != nil {
		return "", err
	}
	return defsdir.SkillFolder(dir, r.enc, s.Name), nil
}

func newCore(name string, log *session.Log, store session.Storer) *Core {
	return &Core{
		name:  name,
		log:   log,
		store: store,
		state: NewState(log),
		stops: clihook.StopErr{Agent: name},
	}
}

// Log returns the log of the agent.
func (c *Core) Log() *session.Log { return c.log }

// Store returns the store of the session, or nil for an unsaved agent.
// A child session of a subagent goes in the same store.
func (c *Core) Store() session.Storer { return c.store }

// SessionID returns the ID of the session, or "" for an unsaved agent.
func (c *Core) SessionID() string {
	if c.store == nil {
		return ""
	}
	return c.log.Session().ID
}

// State returns a copy of the state of the agent. See [State.Get].
func (c *Core) State() agent.State { return c.state.Get() }

// Stops returns the error of the hook that stopped the CLI in the
// active run. Each process and hook server of the agent keeps its error
// there.
func (c *Core) Stops() *clihook.StopErr { return &c.stops }

// Start starts a run that sends its events to push, and returns its
// emitter. It fails with no event if a run is active. It clears the
// error of a hook, because the error belongs to the run that called
// the hook.
func (c *Core) Start(push func(agent.Event)) (*Emitter, error) {
	em := NewEmitter(c.log, c.state, push)
	em.actor = c.actor
	if err := em.Start(); err != nil {
		return nil, fmt.Errorf("%s: %w", c.name, err)
	}
	_ = c.stops.Take()
	return em, nil
}

// StartInput is [Core.Start] for a run with input. Then it stores the
// base of the sections of fn, because the CLI gets the base as its
// system prompt when it starts. It returns the change of the sections,
// which goes to the CLI with the input, or nil. If a step after
// agent_start fails, StartInput ends the run and returns the error.
func (c *Core) StartInput(
	ctx context.Context,
	push func(agent.Event),
	fn agent.SystemFunc,
) (*Emitter, *ai.Message, error) {
	em, err := c.Start(push)
	if err != nil {
		return nil, nil, err
	}
	base, change, err := sections.ForCLI(
		ctx,
		fn,
		c.log.Messages(),
		c.log.History().CompactedAt,
	)
	if err != nil {
		_, err = em.Finish(ctx, ai.Usage{}, fmt.Errorf("%s: %w", c.name, err))
		return nil, nil, err
	}
	if base != nil {
		err := em.Input(ctx, []session.Entry{session.NewEntry(*base)})
		if err != nil {
			_, err = em.Finish(ctx, ai.Usage{}, err)
			return nil, nil, err
		}
	}
	return em, change, nil
}

// InterruptTimeout is how long a cancelled run waits for the CLI to end
// its turn after the interrupt. Then the agent kills the CLI, and the
// next run starts a new one.
const InterruptTimeout = 5 * time.Second

// Interrupt watches the cancel of a run in the select of its loop. A
// case on Done sees the cancel. Then the run calls [Interrupt.Fire],
// sends the interrupt to the CLI, and goes on to read the CLI, so that
// the log keeps what the CLI ends. A case on Deadline ends the wait.
type Interrupt struct {
	// Done is the Done channel of the context of the run, and nil after
	// Fire.
	Done <-chan struct{}
	// Deadline is nil before Fire. It sends [InterruptTimeout] after
	// Fire.
	Deadline <-chan time.Time
}

// Watch returns the Interrupt of a run with the context ctx.
func Watch(ctx context.Context) *Interrupt {
	return &Interrupt{Done: ctx.Done()}
}

// Fire starts the wait for the end of the turn.
func (i *Interrupt) Fire() {
	i.Done = nil
	i.Deadline = time.After(InterruptTimeout)
}
