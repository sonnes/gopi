package codex

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"sync"

	"github.com/sonnes/gopi/internal/transcript"
	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/internal/cliagent"
	"github.com/sonnes/gopi/pkg/agent/internal/cliproc"
	"github.com/sonnes/gopi/pkg/agent/internal/resume"
	"github.com/sonnes/gopi/pkg/agent/internal/sections"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/internal/resolve"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/session"
	"github.com/sonnes/gopi/pkg/stream"
)

// conversation is the ID of the Codex thread of the session, so that a
// [Durable] agent resumes the same thread.
var conversation = resume.New("codex")

// defaultBinary is the command that starts the CLI.
const defaultBinary = "codex"

// cliName starts each error of the agent.
const cliName = "codex"

// sandboxMode says what the commands of the CLI can touch.
type sandboxMode string

const (
	// sandboxReadOnly lets commands read files and nothing more.
	sandboxReadOnly sandboxMode = "read-only"
	// sandboxWorkspaceWrite lets commands write in the working
	// directory and in the folders of AddDirs.
	sandboxWorkspaceWrite sandboxMode = "workspace-write"
	// sandboxDangerFullAccess turns the sandbox off.
	sandboxDangerFullAccess sandboxMode = "danger-full-access"
)

// approvalPolicy says when the CLI asks for approval before it acts.
type approvalPolicy string

const (
	// approvalUntrusted asks before a command that is not known to be
	// safe.
	approvalUntrusted approvalPolicy = "untrusted"
	// approvalOnRequest lets the model decide when to ask.
	approvalOnRequest approvalPolicy = "on-request"
	// approvalNever never asks.
	approvalNever approvalPolicy = "never"
)

// Agent runs the Codex CLI. It starts the process on the first Run and
// keeps it for the next runs.
type Agent struct {
	core *cliagent.Core
	cfgs *cliagent.Configs[config]

	mu sync.Mutex
	// conn is the open process, or nil.
	conn *conn
	// model is the model of the thread, from the CLI.
	model string
}

// config is the session config of an agent, its options, and what the
// agent derives from them.
type config struct {
	agent.Config
	binary string
	env    []string
	// policy and sandbox are the permissions of the thread. An empty
	// sandbox keeps the configured mode of the CLI.
	policy  approvalPolicy
	sandbox sandboxMode
	// guarded is true if the config has a Deny rule or a BeforeTool
	// hook, which [guarded] reports. The policy is then "untrusted", and
	// the agent checks each approval request with the rules, the hooks,
	// and answer.
	guarded bool
	// answer decides each approval request of a guarded config that
	// the rules and the hooks pass. See [answerPolicy].
	answer permission.Policy
	// set is the set of the plan, which the CLI gets in the folder of
	// enc.
	set def.Set
	enc encoder
	// skills keeps the skill list of each folder and set. It is nil for
	// an agent that no [Driver] made.
	skills *cliagent.SkillCache
}

// Option sets how an agent starts the CLI. [New], [Durable], and
// [Driver] take the same options. The [agent.Config] holds the
// settings of one session.
type Option func(*config)

// Binary sets the path of the codex command. The default is "codex",
// from PATH.
func Binary(path string) Option {
	return func(c *config) { c.binary = path }
}

// Env adds environment variables to the process, as KEY=VALUE strings.
// The process gets the environment of the caller, then these.
func Env(vars ...string) Option {
	return func(c *config) { c.env = append(c.env, vars...) }
}

// New returns an agent of the config c over an unsaved log. New ignores
// the Store of c. New reads no file and starts no process: each start
// of the process loads the Defs of c with the context of the run. If c
// is not valid, a run that starts the process fails with the error
// that [Durable] returns.
func New(c agent.Config, opts ...Option) *Agent {
	return &Agent{
		core: cliagent.New(cliName),
		cfgs: newConfigs(c, opts),
	}
}

// Durable returns an agent of the config c over the session
// c.SessionID. Without a Store in c, Durable keeps the session in a
// [session.MemoryStore]. If the session has a thread, the agent resumes
// it. Otherwise the first Run starts a thread.
//
// Durable fails before it opens the session if c is not valid: a mode
// that [permission.ParseMode] does not know, the limit
// BlockReadsOutside, or a name of Agent or Skills that the definitions
// do not have.
func Durable(ctx context.Context, c agent.Config, opts ...Option) (*Agent, error) {
	cfgs := newConfigs(c, opts)
	if err := cfgs.Load(ctx); err != nil {
		return nil, err
	}
	core, err := cliagent.Open(ctx, cliName, c)
	if err != nil {
		return nil, err
	}
	return &Agent{
		core: core,
		cfgs: cfgs,
	}, nil
}

// newOptions applies opts over the defaults.
func newOptions(opts []Option) config {
	c := config{binary: defaultBinary}
	for _, opt := range opts {
		opt(&c)
	}
	return c
}

func (c config) environ() []string {
	return cliproc.Environ(nil, c.env)
}

// newConfigs returns the configs of an agent of c with opts. The CLI
// gets the prompt of the agent file and the body of each preloaded
// skill as sections.
func newConfigs(c agent.Config, opts []Option) *cliagent.Configs[config] {
	enc := encoder{spec: c.Spec}
	build := func(plan resolve.Plan) (config, error) {
		cfg, err := newConfig(plan.Config, opts)
		if err != nil {
			return config{}, err
		}
		cfg.set = plan.Set
		cfg.enc = enc
		return cfg, nil
	}
	return cliagent.NewConfigs(cliName, c, enc, build)
}

// newConfig returns the config of an agent of c with opts. It does no
// I/O.
func newConfig(c agent.Config, opts []Option) (config, error) {
	cfg := newOptions(opts)
	cfg.Config = c
	if _, err := permission.ParseMode(string(c.Mode)); err != nil {
		return config{}, fmt.Errorf("codex: %w", err)
	}
	if c.Limits.BlockReadsOutside {
		return config{}, fmt.Errorf(
			"codex: the limit BlockReadsOutside: Codex has no control for reads outside the roots: %w",
			errors.ErrUnsupported,
		)
	}
	if err := (permission.Rules{Deny: c.Deny}).Validate(); err != nil {
		return config{}, fmt.Errorf("codex: %w", err)
	}
	if err := checkHostHooks(c.Hooks); err != nil {
		return config{}, err
	}
	cfg.policy, cfg.sandbox = permissions(c)
	if !guarded(c) {
		return cfg, nil
	}
	limited := c.Limits.BlockWritesOutside || c.Limits.Fence
	if c.Mode == permission.Bypass && limited {
		return config{}, fmt.Errorf(
			"codex: Deny or a BeforeTool hook in the mode %s with the limit Fence or BlockWritesOutside: Codex runs an accepted command outside its sandbox: %w",
			c.Mode,
			errors.ErrUnsupported,
		)
	}
	cfg.policy = approvalUntrusted
	cfg.guarded = true
	cfg.answer = answerPolicy(c)
	return cfg, nil
}

// Log returns the log that the agent writes to.
func (a *Agent) Log() *session.Log { return a.core.Log() }

// State returns a copy of the state of the agent, as
// [agent.Agent.State] does. Each event of a run changes the state
// before the stream gets it. [agent.State.Log] is the log of the
// agent, also in the state that a hook of the config gets. The agent has
// no queues, so [agent.State.Steer] and [agent.State.FollowUp] do
// nothing.
func (a *Agent) State() agent.State { return a.core.State() }

// Run appends entries to the log and runs one Codex turn with their
// text. It returns the stream of the run. If the context ends, the
// agent interrupts the turn and the stream fails with the context
// error.
//
// An ephemeral entry goes to the CLI, and the log does not keep it.
// The CLI keeps it in its thread, so a later turn still reads it. A
// custom entry goes to the log, and not to the CLI.
//
// Runs on one Agent are sequential. If a run is active, the returned
// stream fails with no event.
func (a *Agent) Run(ctx context.Context, entries ...session.Entry) *agent.Stream {
	return stream.New(func(push func(agent.Event)) ([]ai.Message, error) {
		if len(cliagent.Input(entries)) == 0 {
			return nil, errors.New("codex: a run needs an entry with text or a file")
		}
		return a.run(ctx, entries, push)
	})
}

// Close stops the process. The next Run starts a new process.
func (a *Agent) Close() error {
	a.mu.Lock()
	c := a.conn
	a.conn = nil
	a.mu.Unlock()
	var closeErr error
	if c != nil {
		closeErr = c.close()
	}
	return closeErr
}

// run is the producer behind [Agent.Run].
func (a *Agent) run(
	ctx context.Context,
	entries []session.Entry,
	push func(agent.Event),
) ([]ai.Message, error) {
	cfg, err := a.config(ctx)
	if err != nil {
		e, startErr := a.core.Start(push)
		if startErr != nil {
			return nil, startErr
		}
		return e.Finish(ctx, ai.Usage{}, err)
	}
	e, change, err := a.core.StartInput(ctx, push, cfg.Sections)
	if err != nil {
		return nil, err
	}
	// Connect before the input, so that a failed start stores no input
	// that the CLI never got.
	c, threadID, err := a.connect(ctx, cfg)
	if err != nil {
		return e.Finish(ctx, ai.Usage{}, err)
	}
	stored := entries
	if change != nil {
		if err := c.inject(ctx, threadID, transcript.SystemText(change.Content)); err != nil {
			return e.Finish(ctx, ai.Usage{}, fmt.Errorf("codex: send the change of the sections: %w", err))
		}
		stored = append([]session.Entry{session.NewEntry(*change)}, entries...)
	}
	if err := e.Input(ctx, stored); err != nil {
		return e.Finish(ctx, ai.Usage{}, err)
	}
	t := a.newTurn(c, e, cfg, threadID)
	input := cliagent.Input(entries)
	usage, err := t.run(ctx, userInputs(input, c.sessionSkills(ctx, input, cfg.skills)))
	// Codex does not start a turn when a child ends after the turn of
	// the run completed, so the run gives the model the result itself.
	// A report turn can start more children, so the run repeats until
	// no child ends late.
	for err == nil {
		report := t.subs.report()
		if report == "" {
			break
		}
		entry := session.Text(report)
		if err = e.Input(ctx, []session.Entry{entry}); err != nil {
			break
		}
		usage, err = t.run(ctx, userInputs(cliagent.Input([]session.Entry{entry}), nil))
	}
	// A run that ends with a child that runs, such as a turn that failed,
	// stops the child on the server. The server can still send its
	// notifications, so the process does not serve the next run.
	if t.subs.running() {
		_ = t.subs.interrupt()
		t.dead = true
	}
	return e.FinishByModel(ctx, map[string]ai.Usage{t.model: usage}, a.endTurns(ctx, c, t, err))
}

// newTurn returns the turn of a run of cfg on the thread.
func (a *Agent) newTurn(c *conn, e *cliagent.Emitter, cfg config, threadID string) *turn {
	t := &turn{
		conn:     c,
		emitter:  e,
		threadID: threadID,
		model:    a.model,
		effort:   effort(cfg.Effort),
	}
	t.sessionID = a.core.SessionID()
	t.subs = newSubagents(a, t)
	return t
}

// endTurns ends the children of a run, and returns err with the errors
// of the logs of the children.
func (a *Agent) endTurns(ctx context.Context, c *conn, t *turn, err error) error {
	endErr := t.subs.endAll(context.WithoutCancel(ctx))
	err = errors.Join(err, endErr)
	if t.dead {
		a.drop(c)
	}
	return err
}

// live returns the open process and the thread ID, and whether a run
// can use them. A process that ended, or a log with no thread, needs a
// new process.
func (a *Agent) live() (*conn, string, bool, error) {
	a.mu.Lock()
	c := a.conn
	a.mu.Unlock()
	threadID, err := conversation.Get(a.core.Log())
	if err != nil {
		return nil, "", false, err
	}
	ok := c != nil && c.alive() && threadID != ""
	return c, threadID, ok, nil
}

// config returns the config of a run. A run that starts the process
// resolves the agent file again.
func (a *Agent) config(ctx context.Context) (config, error) {
	_, _, ok, err := a.live()
	if err != nil {
		return config{}, err
	}
	return a.cfgs.Get(ctx, !ok)
}

// connect returns the open process and the thread ID. If no process
// runs, connect starts the process of cfg and starts or resumes the
// thread.
func (a *Agent) connect(ctx context.Context, cfg config) (*conn, string, error) {
	c, threadID, ok, err := a.live()
	if err != nil {
		return nil, "", err
	}
	if ok {
		return c, threadID, nil
	}
	if c != nil {
		a.drop(c)
	}

	key, err := skillKey(cfg)
	if err != nil {
		return nil, "", fmt.Errorf("codex: %w", err)
	}
	skillRoot, roles, err := writeDefs(cfg)
	if err != nil {
		return nil, "", fmt.Errorf("codex: %w", err)
	}
	cmd := appServer(cfg)
	p, err := start(cmd)
	if err != nil {
		return nil, "", fmt.Errorf("codex: start %s: %w", cmd.Path, err)
	}
	c = dial(p, cfg.Approve, cfg.Dir)
	if cfg.guarded {
		c.checks = &checks{
			hooks:  cfg.Hooks,
			state:  a.core.State,
			answer: cfg.answer,
		}
	}
	c.set = cfg.set
	c.skillKey = key
	method, params, forked, err := a.open(cfg, threadID, roles)
	if err != nil {
		c.kill()
		return nil, "", err
	}
	res, err := c.handshake(ctx, method, params, skillRoot)
	if err != nil {
		c.kill()
		if (threadID != "" || forked) && lostThread(err) {
			err = errors.Join(
				fmt.Errorf("codex: %w", agent.ErrNoConversation),
				conversation.Clear(ctx, a.core.Log()),
				resume.ClearFork(ctx, a.core.Log()),
			)
		}
		return nil, "", err
	}
	if err := conversation.Save(ctx, a.core.Log(), res.Thread.ID); err != nil {
		c.kill()
		return nil, "", err
	}
	if forked {
		if err := resume.ClearFork(ctx, a.core.Log()); err != nil {
			c.kill()
			return nil, "", err
		}
	}

	a.mu.Lock()
	a.conn = c
	a.model = res.Model
	a.mu.Unlock()
	return c, res.Thread.ID, nil
}

// open returns the method and the parameters that open the thread of
// the session of cfg. With a stored thread ID, it is thread/resume. With a
// pending fork of Codex, it is thread/fork, which copies the thread of
// the fork up to its turn, with the turn, into a new thread, and forked
// is true. Otherwise it is thread/start.
func (a *Agent) open(cfg config, threadID string, roles map[string]any) (method string, params threadParams, forked bool, err error) {
	params = a.threadParams(cfg, threadID, roles)
	if threadID != "" {
		params.ExcludeTurns = true
		return "thread/resume", params, false, nil
	}
	fork, ok, err := resume.Fork(a.core.Log(), cliName)
	if err != nil || !ok {
		return "thread/start", params, false, err
	}
	params.ThreadID = fork.Conversation
	params.LastTurnID = fork.Message
	params.ExcludeTurns = true
	return "thread/fork", params, true, nil
}

// skillMention is the start of a mention of a skill that Codex loads.
const skillMention = "$"

// userInputs returns the inputs of a turn. An image goes as a data URL.
// A file of another type becomes a text note. If the first text calls a
// skill of skills, as [def.Set.Slash] reads it, its "/" and the name
// become "$" and the name that Codex knows. Codex loads a skill from a
// mention, and it reads "/" as text.
func userInputs(input []ai.Content, skills []agent.Skill) []userInput {
	out := make([]userInput, 0, len(input))
	first := true
	for _, c := range input {
		switch c := c.(type) {
		case ai.Text:
			if first {
				c = mentionSkill(c, skills)
				first = false
			}
			out = append(out, textInput(c))
		case ai.File:
			out = append(out, fileInput(c))
		}
	}
	return out
}

// mentionSkill returns t with its call of a skill of skills as a
// mention. Otherwise it returns t.
func mentionSkill(t ai.Text, skills []agent.Skill) ai.Text {
	name, rest, ok := cliagent.Slash(skills, t.Text)
	if !ok {
		return t
	}
	t.Text = skillMention + name + rest
	return t
}

// textInput returns the text input of t.
func textInput(t ai.Text) userInput {
	return userInput{
		Type: "text",
		Text: t.Text,
	}
}

// fileInput returns the image input of f, or a text note if f is not an
// image.
func fileInput(f ai.File) userInput {
	if !strings.HasPrefix(f.MediaType, "image/") {
		return textInput(cliagent.Unread(f))
	}
	data := base64.StdEncoding.EncodeToString(f.Data)
	return userInput{
		Type: "image",
		URL:  "data:" + f.MediaType + ";base64," + data,
	}
}

// lostTexts are in the error of thread/resume or thread/fork when the
// CLI cannot find the thread, or the turn of the fork.
var lostTexts = []string{
	"no rollout found for thread id",
	"turn not found",
}

// lostThread reports whether err says that the CLI cannot find the
// thread to resume, or the turn to fork at.
func lostThread(err error) bool {
	return slices.ContainsFunc(lostTexts, func(text string) bool {
		return strings.Contains(err.Error(), text)
	})
}

// drop stops c and forgets it, so that the next Run starts a new
// process.
func (a *Agent) drop(c *conn) {
	a.mu.Lock()
	if a.conn == c {
		a.conn = nil
	}
	a.mu.Unlock()
	c.kill()
}

// noMemoryKey is the -c flag value that turns off the memories feature
// of the CLI.
const noMemoryKey = "features.memories=false"

// appServer returns the command that starts the app server of c, with
// the permission keys of [permissionArgs]. With NoNativeMemory, it also
// sets noMemoryKey.
func appServer(c config) *exec.Cmd {
	args := append([]string{"app-server"}, permissionArgs(c)...)
	if c.NoNativeMemory {
		args = append(args, "-c", noMemoryKey)
	}
	cmd := exec.Command(c.binary, args...)
	cmd.Dir = c.Dir
	cmd.Env = c.environ()
	return cmd
}

// threadParams returns the parameters of thread/start of cfg, or of
// thread/resume if thread is set. roles is the agents table of the
// config, from [writeDefs].
func (a *Agent) threadParams(cfg config, threadID string, roles map[string]any) threadParams {
	p := threadParams{
		ThreadID:              threadID,
		Model:                 cfg.Model.ID,
		Cwd:                   cfg.Dir,
		ApprovalPolicy:        cfg.policy,
		Sandbox:               cfg.sandbox,
		DeveloperInstructions: sections.Text(a.core.Log().Messages()),
	}
	if cfg.AutoCompact > 0 {
		if p.Config == nil {
			p.Config = make(map[string]any)
		}
		p.Config["model_auto_compact_token_limit"] = cfg.AutoCompact
	}
	if len(cfg.MCP) > 0 {
		if p.Config == nil {
			p.Config = make(map[string]any)
		}
		p.Config["mcp_servers"] = mcpServers(cfg.MCP)
	}
	if len(roles) > 0 {
		if p.Config == nil {
			p.Config = make(map[string]any)
		}
		p.Config["agents"] = roles
	}
	return p
}

// permissionArgs returns the -c flags that set the permission keys of
// the config of the CLI, so the config.toml of the user does not decide
// them:
//
//   - approvals_reviewer is "user", so each approval request reaches
//     the Approve function and no automatic reviewer.
//   - sandbox_mode is the sandbox of the Mode of c, if c has one. The mode
//     selects the sandbox model of the modes, so the CLI does not read a
//     permission profile of default_permissions.
//   - The sandbox_workspace_write table has the AddDirs of c as the
//     writable_roots, no network, and the temp folders as writable.
//
// The flags do not set approval_policy. The approvalPolicy of
// thread/start sets it, and the CLI fails to load a config with the
// policy "untrusted". The config of thread/start has no
// sandbox_workspace_write table, because a table there replaces the
// table of the flags.
func permissionArgs(c config) []string {
	// The value of a -c flag is TOML. A JSON string and a JSON array of
	// strings are also TOML.
	dirs := c.AddDirs
	if dirs == nil {
		dirs = []string{}
	}
	roots, _ := json.Marshal(dirs)
	keys := []string{`approvals_reviewer="user"`}
	if c.sandbox != "" {
		mode, _ := json.Marshal(string(c.sandbox))
		keys = append(keys, "sandbox_mode="+string(mode))
	}
	keys = append(keys,
		"sandbox_workspace_write.writable_roots="+string(roots),
		"sandbox_workspace_write.network_access=false",
		"sandbox_workspace_write.exclude_tmpdir_env_var=false",
		"sandbox_workspace_write.exclude_slash_tmp=false",
	)
	args := make([]string, 0, 2*len(keys))
	for _, k := range keys {
		args = append(args, "-c", k)
	}
	return args
}

// mcpServers returns servers as the mcp_servers table of the config of
// the CLI, by name. A stdio server has command, args, and env. An HTTP
// server has url and http_headers. A server with a timeout has
// tool_timeout_sec, in seconds.
func mcpServers(servers []agent.MCPServer) map[string]any {
	out := make(map[string]any, len(servers))
	for _, s := range servers {
		entry := make(map[string]any)
		if s.Type == agent.MCPHTTP {
			entry["url"] = s.URL
			if len(s.Headers) > 0 {
				entry["http_headers"] = s.Headers
			}
		} else {
			entry["command"] = s.Command
			if len(s.Args) > 0 {
				entry["args"] = s.Args
			}
			if len(s.Env) > 0 {
				entry["env"] = s.Env
			}
		}
		if s.Timeout > 0 {
			entry["tool_timeout_sec"] = s.ToolTimeout().Seconds()
		}
		out[s.Name] = entry
	}
	return out
}

// effort returns the reasoning effort of the CLI for level, or "" for
// the default of the model. [ai.ThinkingOff] gives "", because not
// every model accepts an effort of none.
func effort(level ai.ThinkingLevel) string {
	if level == ai.ThinkingOff {
		return ""
	}
	for name, l := range efforts {
		if l == level {
			return name
		}
	}
	return ""
}

// checkHostHooks returns an error that wraps [errors.ErrUnsupported]
// for the first hook at a host point. Only a host calls a host point,
// so the agent refuses such a hook, and does not ignore it as it
// ignores a point of the loop that Codex does not call.
func checkHostHooks(hooks []agent.Hook) error {
	for i, h := range hooks {
		for _, p := range agent.Points(h) {
			if !slices.Contains(agent.HostPoints, p) {
				continue
			}
			return fmt.Errorf(
				"codex: hook %d (%T) uses %s: %w",
				i+1,
				h,
				p,
				errors.ErrUnsupported,
			)
		}
	}
	return nil
}
