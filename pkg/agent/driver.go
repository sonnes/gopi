package agent

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"time"

	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/session"
	"github.com/sonnes/gopi/pkg/tool"
)

// Driver starts an agent of one kind for one session. A host starts
// each session through a driver, so the same code runs the harness, the
// Claude Code agent, and the Codex agent. A catalog holds the driver of
// each provider.
type Driver interface {
	// Start starts the agent of the session c.SessionID, and resumes the
	// session if it exists. If the driver cannot honor a field of c, or
	// a point of a hook, Start returns an error that wraps
	// [errors.ErrUnsupported] and names the field or the point.
	Start(ctx context.Context, c Config) (Runner, error)
}

// Config is what a host gives a [Driver] for one session. A zero field
// keeps the default of the driver.
type Config struct {
	// SessionID is the ID of the session. It is required.
	SessionID string
	// Store keeps the session. If it is nil, the driver keeps the
	// session in memory.
	Store session.Storer
	// Spec is the model spec of the agent, such as
	// "claude-code/claude-opus-5-5". Model is the model that the
	// catalog resolved from it. A driver that resolves models reads
	// Spec. A driver of a CLI reads the ID of Model for its own model,
	// and the account of Spec for the model of each subagent.
	Spec  string
	Model ai.Model
	// Dir is the working directory of the agent.
	Dir string
	// AddDirs are directories outside Dir that the agent can read and
	// write, as it does Dir. The mode still decides which calls ask
	// first. A driver of a CLI gives them to the sandbox of the CLI.
	AddDirs []string
	// NoNativeMemory turns off the memory that a CLI keeps on its own,
	// so the agent has only the memory that the caller gives it, such as
	// the memory of a plugin. The default is false: each CLI keeps its
	// memory. A driver with no such memory, such as the harness, ignores
	// it.
	NoNativeMemory bool
	// Limits are hard limits on the paths of the agent. The zero Limits
	// sets no limit, so the mode and the rules decide each call.
	Limits permission.Limits
	// Sections returns the sections that the agent adds to its own
	// prompt, in order. A native agent calls it before each model call,
	// and an agent CLI calls it before each run. A change of the
	// sections reaches the agent as a change in the conversation, so the
	// start of the conversation stays the same for the cache. If it is
	// nil, the agent adds no prompt.
	Sections SystemFunc
	// Defs gives the skills and the agents of the caller. Each driver
	// loads [def.ForDir] of Defs, Dir, and DefsDirs: Defs, then the
	// folders of DefsDirs in the repository of Dir, so each driver gets
	// the same skills and agents. If Defs is nil, the agent gets only
	// the definitions of the repository.
	Defs def.Source
	// DefsDirs names the folders of agents and skills that each folder
	// of the repository of Dir holds, such as ".agents" and ".claude".
	// A later name wins a name clash. If DefsDirs is nil, the driver
	// reads ".claude", as Claude Code does.
	DefsDirs []string
	// Agent names the agent file in Defs that the agent runs. The file
	// fills each empty field of Effort, a nil ToolNames, and Mode, which
	// it can only make stricter. Its disallowed tools go after Deny,
	// its skills go after Skills, and its prompt is a section before
	// the sections of Sections. Its maxTurns key limits each run on the
	// harness and on Claude Code.
	//
	// Codex has no turn limit, so it does not apply maxTurns. Codex runs
	// no hook, and it asks Approve only for a call that its approval
	// policy does not trust. So on Codex, a disallowedTools entry with
	// content applies only to a call that asks for approval.
	//
	// The harness reads the file at each start of the agent, and a CLI
	// driver reads it at each start of its CLI. An edit of the file then
	// reaches the next start. A name that the definitions do not have
	// fails the start. The driver does not take the model of the file,
	// because the caller picked the driver with Spec.
	Agent string
	// Actor is the actor of each entry that the agent writes: the
	// assistant messages and the tool results. [Config.EntryActor] gives
	// the default.
	Actor session.Actor
	// Skills names the skills to preload. Each driver adds the body of
	// each skill to the prompt, after the prompt of the agent file. A
	// name that the definitions do not have fails the start.
	Skills []string
	// AllowSkills limits the agent to the named skills of the
	// definitions. The agent and its subagents see no other skill of
	// the definitions: not in the list of skills, not in the skill
	// rules, and not in the folder that a CLI reads. A preload of a
	// skill that the limit removes does not happen. A name of no skill
	// does nothing. If AllowSkills is nil, the agent keeps each skill.
	// An empty list that is not nil keeps no skill. A CLI still keeps
	// the skills of its own folders.
	AllowSkills []string
	// Effort is the thinking level of each model call. If it is empty,
	// the driver keeps the default of the model.
	Effort ai.ThinkingLevel
	// Mode is the permission mode of the agent. If it is empty, the
	// driver keeps its own mode. A mode that [permission.ParseMode] does
	// not know fails the start.
	Mode permission.Mode
	// ToolNames limits the agent to the named tools of Tools. A name can
	// be a gopi name or a Claude Code name, such as "Glob", and can have
	// content, such as "bash(git diff *)". [tool.Select] reads it. If it
	// is nil, the agent keeps each tool of Tools. A name of no tool of
	// Tools fails the start with [tool.ErrUnknownTool]. Each driver keeps
	// the tool search, [tool.ToolSearch], because it loads the deferred
	// tools that ToolNames keeps.
	ToolNames []string
	// Deny are the Deny rules of the agent, in the format "Tool" or
	// "Tool(content)". A rule can use a gopi name or a Claude Code name.
	// Each driver removes each tool that a rule with no content names,
	// so the model does not see the tool. The harness also blocks each
	// call that a rule matches. A driver of a CLI does not check a rule
	// with content. A host checks each rule of a session for each driver,
	// so the Config has no Allow rules and no Ask rules.
	Deny []string
	// Approve decides each tool call that needs a person. It also
	// answers a BeforeTool hook that returns an [AskError].
	Approve ApproveFunc
	// Hooks change the loop of the agent. A host gives a driver only the
	// hooks of [LoopHooks], and calls the host points itself. A driver
	// of a CLI refuses a hook at a host point. The harness runs one
	// around each run, for a program with no host.
	Hooks []Hook
	// Compaction is the strategy that compacts the history. Without it,
	// the harness uses its default strategy. A driver of a CLI ignores
	// it, because the CLI compacts its own session.
	Compaction Compactor
	// AutoCompact is the size of the context, in tokens, that starts a
	// compaction. 0 keeps the default of the driver. Each driver honors it.
	// On the harness, a strategy of Compaction wins.
	AutoCompact int
	// CacheRetention is how long the provider keeps the prompt cache of
	// each model call. If it is empty, the provider keeps its default. Only
	// the harness reads it, because a CLI sets its own cache.
	CacheRetention ai.Retention
	// Tools is the full set of tools of the agent. Without Tools, the
	// agent has no tool. A driver of a CLI reads only the name of each
	// tool: it maps a well-known name to a tool of its CLI, and skips a
	// well-known tool that its CLI does not have and a tool of the
	// caller. A tool of the caller that ToolNames names fails the start
	// with [tool.ErrUnknownTool].
	Tools []tool.Tool
	// MCP are the MCP servers of the agent. The agent gets the tools
	// of each server.
	MCP []MCPServer
	// Idle gets the events that the agent sends between its runs, such
	// as the events of a subagent in the background. A driver that has
	// no such events ignores it. Without it, the agent drops them.
	Idle func(Event)
	// Wake is called when the agent starts a turn on its own between
	// runs, such as the Claude Code agent when background work ends.
	// [Waker.Continue] runs that turn. The agent does not call Idle or
	// Wake after its Close returns.
	Wake func()
}

// EntryActor returns the actor of each entry that the agent writes.
// It is Actor, if Actor is not zero. If Actor is zero and Agent is
// set, it is [session.AgentActor] with Agent as the ID and the name, so
// an agent file names the agent of its entries. If both are empty, it
// is zero.
func (c Config) EntryActor() session.Actor {
	if c.Actor.ID != "" || c.Actor.Kind != "" {
		return c.Actor
	}
	if c.Agent != "" {
		return session.AgentActor(c.Agent, c.Agent)
	}
	return session.Actor{}
}

// Checker is a [Driver] that reports its [Status]: whether it can start
// an agent, and with which account. The Claude Code and Codex drivers
// implement it. A caller asks with a type assertion, as for [Steerer]. A
// check uses the setup of the driver, such as its binary and its
// environment, so a caller sees what a session would start.
type Checker interface {
	// Check reports the status of the driver. If the driver needs a
	// program that is not installed, the error wraps [ErrNotInstalled].
	// A driver with no account signed in gives LoggedIn false and no
	// error.
	Check(ctx context.Context) (Status, error)
}

// Loginer is a [Driver] that can sign in to its CLI. The Claude Code and
// Codex drivers implement it. A caller asks with a type assertion, as for
// [Checker]. The command uses the binary and the environment of the
// driver, so the sign-in goes to the config folder of the account.
type Loginer interface {
	// Login returns the command that signs in, not started. The caller
	// starts it on a PTY, so the CLI shows the same screens as in a
	// terminal. When ctx ends, the command stops with its whole process
	// group.
	Login(ctx context.Context) *exec.Cmd
}

// SkillLister is a [Driver] that lists the skills that a session of a
// config can call. The harness, Claude Code, and Codex drivers implement
// it. A caller asks with a type assertion, as for [Checker]. Each driver
// gives the list from the source that its sessions load, so the list
// agrees with what a session can call.
type SkillLister interface {
	// Skills returns the skills that a session of cfg can call. cfg
	// needs no SessionID. A driver of a CLI can start its CLI for the
	// list. The start sends no prompt, so it makes no model call.
	Skills(ctx context.Context, cfg Config) ([]Skill, error)
}

// Skill is one skill of a [SkillLister].
type Skill struct {
	// Name is what a user types after "/" to call the skill.
	Name string
	// Description tells when to use the skill. It is empty if the
	// source has none.
	Description string
	// Scope is the [def.Skill.Scope] of a skill of the definitions. A
	// skill that only the CLI knows has the scope of the CLI, such as
	// [ScopeClaude], [ScopeCodex], or [ScopeAgy].
	Scope string
	// UserOnly reports that only a user can call the skill, and the
	// model cannot. The frontmatter key is "disable-model-invocation".
	UserOnly bool
	// Builtin reports that the runtime ships the item, as a command or
	// as a skill. The Claude Code driver sets it from the "builtin"
	// field of the initialize response. The harness and the Codex
	// driver leave it false.
	Builtin bool
}

// The scopes of a [Skill] that only a CLI knows.
const (
	ScopeClaude = "claude"
	ScopeCodex  = "codex"
	ScopeAgy    = "agy"
)

// Link is the link that a sign-in prints for the person to open. Code
// is the code that the person types on the page of the link. It is
// empty if the sign-in has no code.
type Link struct {
	URL  string
	Code string
}

// LinkReader is a [Loginer] whose sign-in prints a link. ReadLink finds
// the link in the output of the sign-in. It reports false until the
// output holds the whole link. The Claude Code and Codex drivers
// implement it.
type LinkReader interface {
	ReadLink(output []byte) (Link, bool)
}

// Status is what a [Checker] reports about its driver. It never holds a
// key or a token. It can hold the email of the account, so a caller
// decides who sees it.
type Status struct {
	// Version is the version of what the driver runs, such as
	// "2.1.308" for Claude Code. It is empty if the driver has none.
	Version string
	// LoggedIn reports that an account is signed in.
	LoggedIn bool
	// Method is how the driver signs in. It is empty if no account is
	// signed in, or if the driver does not say.
	Method AuthMethod
	// Plan names the plan or the cloud of the account for a person, such
	// as "Claude Max", "ChatGPT Plus", or "Amazon Bedrock". It is empty
	// if the driver does not say.
	Plan string
	// Account is the email of the account. It is empty if the driver
	// does not say.
	Account string
	// Org is the name of the organization of the account. It is empty if
	// the driver does not say.
	Org string
}

// AuthMethod is how a driver signs in to the provider of its models.
type AuthMethod string

// The methods of a [Status].
const (
	// AuthSubscription is a subscription for a person, such as Claude
	// Max or ChatGPT Plus.
	AuthSubscription AuthMethod = "subscription"
	// AuthAPIKey is an API key, from the environment or from a helper.
	AuthAPIKey AuthMethod = "api_key"
	// AuthCloud is the account of a cloud, such as Amazon Bedrock or
	// Google Vertex AI. The plan names the cloud.
	AuthCloud AuthMethod = "cloud"
)

// ErrNotInstalled is the error of a [Checker] whose program is not
// installed, such as a CLI that is not at its path.
var ErrNotInstalled = errors.New("agent: the CLI is not installed")

// ErrNotLoggedIn is the error of a run whose CLI is not logged in. A
// caller asks the user to log in to the CLI, or to give the CLI an API
// key in its environment.
var ErrNotLoggedIn = errors.New("agent: the CLI is not logged in")

// ErrNoConversation is the error of a run whose CLI cannot find the
// stored conversation, such as after its file was deleted. The agent
// clears the stored ID, so the next run starts a new conversation of
// the CLI. The log keeps its messages, and the CLI no longer reads
// them.
var ErrNoConversation = errors.New("agent: the CLI has no conversation to resume")

// ErrUsageLimit is the error of a run whose CLI hit a usage limit of
// its account, such as a quota of a free tier. A caller waits for the
// reset, or picks another model. Use [errors.As] with a [*LimitError]
// for the time of the reset.
var ErrUsageLimit = errors.New("agent: usage limit")

// LimitError is an [ErrUsageLimit] with the time of the reset. A driver
// returns one when its CLI reports the limit.
type LimitError struct {
	// ResetAt is the time when the limit resets. It is zero if the CLI
	// gives no time.
	ResetAt time.Time
	// Text is the message of the CLI.
	Text string
}

func (e *LimitError) Error() string { return "agent: usage limit: " + e.Text }

// Unwrap returns [ErrUsageLimit], so errors.Is matches a LimitError.
func (e *LimitError) Unwrap() error { return ErrUsageLimit }

// Runner is the part of an agent that a host uses. [Agent], the Claude
// Code agent, and the Codex agent implement it. A runner shows an extra
// feature with another interface, such as [Steerer] or [Waker].
type Runner interface {
	Run(ctx context.Context, entries ...session.Entry) *Stream
	Log() *session.Log
	State() State
	// Compact compacts the history now. The stream has agent_start, the
	// events of the compaction, and agent_end. If a run is active, the
	// stream fails with no event. The Codex agent ignores the
	// instructions, because its CLI does not take them.
	Compact(ctx context.Context, instructions string) *Stream
	// Close frees what the agent holds, such as the process of a CLI
	// or the MCP sessions of the harness. The log stays.
	Close() error
}

// Steerer is a [Runner] that reads entries during a run, before its
// next model call. [Agent] and the Claude Code agent implement it, and
// the Codex agent does not.
// A run can end before it reads a steer, so a caller takes the entries
// that no run read with TakeSteer after the run.
type Steerer interface {
	Steer(entries ...session.Entry)
	TakeSteer() []session.Entry
}

// Waker is a [Runner] whose agent can start a turn on its own, such as
// the Claude Code agent when background work ends. The agent calls
// [Config.Wake] when a turn starts outside a run. Continue runs that
// turn: it sends no input, and it ends at the end of the turn. If a run
// already read the turn, Continue ends at once.
type Waker interface {
	Continue(ctx context.Context) *Stream
}

// KindWake is the custom entry that a run of [Waker.Continue] adds first,
// so that a viewer of the log shows where the agent went on by itself.
const KindWake = "gopi.wake"

// Point names a point at which a hook runs: a point of the loop, or a
// host point.
type Point string

// The points of the loop, in the order of the loop.
const (
	PointBeforeCall Point = "BeforeCall"
	PointAfterCall  Point = "AfterCall"
	PointBeforeTool Point = "BeforeTool"
	PointAfterTool  Point = "AfterTool"
	PointAfterTurn  Point = "AfterTurn"
	PointBeforeStop Point = "BeforeStop"
)

// The host points. A host calls them around the runs of a session, for
// each driver, so a driver of a CLI never calls them. An agent with no
// host calls them around each run. See [BeforeInputHook] and
// [AfterRunHook].
const (
	PointBeforeInput Point = "BeforeInput"
	PointAfterRun    Point = "AfterRun"
)

// LoopPoints lists each point of the loop, in the order of the loop.
var LoopPoints = []Point{
	PointBeforeCall,
	PointAfterCall,
	PointBeforeTool,
	PointAfterTool,
	PointAfterTurn,
	PointBeforeStop,
}

// HostPoints lists each host point, in the order of a run.
var HostPoints = []Point{
	PointBeforeInput,
	PointAfterRun,
}

// AllPoints lists each [Point]: the host point BeforeInput, the points
// of the loop in the order of the loop, then the host point AfterRun.
var AllPoints = []Point{
	PointBeforeInput,
	PointBeforeCall,
	PointAfterCall,
	PointBeforeTool,
	PointAfterTool,
	PointAfterTurn,
	PointBeforeStop,
	PointAfterRun,
}

// Points returns the points that h implements, in the order of
// [AllPoints].
func Points(h Hook) []Point {
	var out []Point
	if _, ok := h.(BeforeInputHook); ok {
		out = append(out, PointBeforeInput)
	}
	if _, ok := h.(BeforeCallHook); ok {
		out = append(out, PointBeforeCall)
	}
	if _, ok := h.(AfterCallHook); ok {
		out = append(out, PointAfterCall)
	}
	if _, ok := h.(BeforeToolHook); ok {
		out = append(out, PointBeforeTool)
	}
	if _, ok := h.(AfterToolHook); ok {
		out = append(out, PointAfterTool)
	}
	if _, ok := h.(AfterTurnHook); ok {
		out = append(out, PointAfterTurn)
	}
	if _, ok := h.(BeforeStopHook); ok {
		out = append(out, PointBeforeStop)
	}
	if _, ok := h.(AfterRunHook); ok {
		out = append(out, PointAfterRun)
	}
	return out
}

// CheckHooks returns an error for the first hook that a driver cannot
// run: a hook that uses a point that is not in supported, a hook that
// implements no point, or a hook at a host point and a loop point. The
// error for a point wraps [errors.ErrUnsupported]. A driver fails on
// such a hook, because a hook that guards a point must not miss a call.
// A hook with no point is a hook with a misspelled method.
//
// A host calls the host points of a hook, and gives the driver only
// [LoopHooks]. A hook at both kinds of point would then run in two
// places, so CheckHooks refuses it for each driver. A driver of a CLI
// supports only points of the loop, so it refuses a hook at a host
// point that a caller gives it with no host.
func CheckHooks(hooks []Hook, supported ...Point) error {
	for i, h := range hooks {
		points := Points(h)
		if len(points) == 0 {
			return fmt.Errorf("agent: hook %d (%T) implements no point", i+1, h)
		}
		if isHostHook(h) && isLoopHook(h) {
			return fmt.Errorf("agent: hook %d (%T) uses a host point and a loop point", i+1, h)
		}
		for _, p := range points {
			if !slices.Contains(supported, p) {
				return fmt.Errorf(
					"agent: hook %d (%T) uses %s: %w",
					i+1,
					h,
					p,
					errors.ErrUnsupported,
				)
			}
		}
	}
	return nil
}

// LoopHooks returns the hooks of hooks that implement a point of the
// loop, in order. A host gives them to the driver.
func LoopHooks(hooks []Hook) []Hook {
	var out []Hook
	for _, h := range hooks {
		if isLoopHook(h) {
			out = append(out, h)
		}
	}
	return out
}

// HostHooks returns the hooks of hooks that implement a host point, in
// order. A host keeps them, and calls them itself.
func HostHooks(hooks []Hook) []Hook {
	var out []Hook
	for _, h := range hooks {
		if isHostHook(h) {
			out = append(out, h)
		}
	}
	return out
}

// isHostHook reports if h implements a host point.
func isHostHook(h Hook) bool {
	return slices.ContainsFunc(Points(h), func(p Point) bool {
		return slices.Contains(HostPoints, p)
	})
}

// isLoopHook reports if h implements a point of the loop.
func isLoopHook(h Hook) bool {
	return slices.ContainsFunc(Points(h), func(p Point) bool {
		return slices.Contains(LoopPoints, p)
	})
}
