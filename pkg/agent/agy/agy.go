package agy

import (
	"context"
	"slices"
	"strings"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/acp"
	"github.com/sonnes/gopi/pkg/agent/internal/cliproc"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/session"
)

// cliName is the name of the CLI: the result of CLI, the start of each
// error, and the key of the stored session ID.
const cliName = "agy"

// defaultBinary is the command that starts the CLI.
const defaultBinary = "agy"

// acpArg is the subcommand that starts the ACP server of the CLI.
const acpArg = "acp"

// noMemoryArg turns off the native memory of the CLI for one process.
// It is a flag of agy, not of acp: `agy acp --disable-memory` fails
// with "flags provided but not defined", so it goes before acpArg.
// Checked on agy 1.5.32.
const noMemoryArg = "--disable-memory"

// The sign-in methods of authenticate.
const (
	// authOAuth uses the Google account that `agy acp --login` saved.
	authOAuth = "oauth-personal"
	// authAPIKey uses the key in GEMINI_API_KEY.
	authAPIKey = "gemini-api-key"
)

// apiKeyVar is the variable of the Gemini API key.
const apiKeyVar = "GEMINI_API_KEY"

// modes maps each permission mode to a mode of agy. "auto" is the least
// strict mode of agy, and it still asks before an action that cannot be
// undone, so [permission.Bypass] still asks for such an action.
var modes = map[permission.Mode]string{
	permission.Default:     "default",
	permission.AcceptEdits: "accept-edits",
	permission.Bypass:      "auto",
}

// Option sets how the driver starts the CLI. [Driver], [New], and
// [Durable] take the same options. The [agent.Config] holds the
// settings of one session.
type Option func(*options)

type options struct {
	binary string
	env    []string
}

// Binary sets the path of the agy command. The default is "agy", from
// PATH.
func Binary(path string) Option {
	return func(o *options) { o.binary = path }
}

// Env adds environment variables to the process, as KEY=VALUE strings.
// The process gets the environment of the caller, then these.
func Env(vars ...string) Option {
	return func(o *options) { o.env = append(o.env, vars...) }
}

// newOptions applies opts over the defaults.
func newOptions(opts []Option) options {
	o := options{binary: defaultBinary}
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

// environ returns the environment of the process.
func (o options) environ() []string {
	return cliproc.Environ(nil, o.env)
}

// Driver returns an [agent.Driver] that starts an agy agent for each
// session, with `agy acp` and the [acp] driver. At each start of the
// process, the driver signs in with the Gemini API key if GEMINI_API_KEY
// is set in the environment of the process, and with the saved Google
// account otherwise. It implements
// [agent.CLIDriver], [agent.Checker], [agent.Loginer],
// [agent.SkillLister], and [ai.ModelLister].
func Driver(opts ...Option) agent.Driver {
	o := newOptions(opts)
	d := acp.Driver(
		[]string{o.binary, acpArg},
		acp.Name(cliName),
		acp.AuthFunc(authMethod),
		acp.Env(o.env...),
		acp.Modes(modes),
		acp.ToolCall(toolCall),
		acp.ToolResult(commandResult),
		acp.TurnCheck(checkTurn),
		acp.Steer(),
		acp.InputKeys(inputKeys),
		acp.NoMemory(noMemoryArg),
	)
	return driver{
		CLIDriver: d,
		opts:      o,
	}
}

type driver struct {
	agent.CLIDriver
	opts options
}

// ListModels implements [ai.ModelLister] with the models of a new
// session of the CLI. See the ListModels of the [acp] driver.
func (d driver) ListModels(ctx context.Context) ([]ai.Model, error) {
	return d.CLIDriver.(ai.ModelLister).ListModels(ctx)
}

// Skills implements [agent.SkillLister]. A skill or a command that only
// the CLI lists has the scope [agent.ScopeAgy]. See the Skills of the
// [acp] driver.
func (d driver) Skills(ctx context.Context, c agent.Config) ([]agent.Skill, error) {
	return d.CLIDriver.(agent.SkillLister).Skills(ctx, c)
}

// New returns an agent of the config c over an unsaved session. New
// ignores the Store of c. It fails as [Durable] does.
func New(c agent.Config, opts ...Option) (agent.Runner, error) {
	c.Store = nil
	if c.SessionID == "" {
		c.SessionID = session.NewEntryID()
	}
	return Durable(context.Background(), c, opts...)
}

// Durable returns an agent of the config c over the session
// c.SessionID. Without a Store in c, Durable keeps the session in a
// [session.MemoryStore]. If the session has an agy session, the agent
// resumes it. It fails for a field of c that the [acp] driver cannot
// honor.
func Durable(ctx context.Context, c agent.Config, opts ...Option) (agent.Runner, error) {
	return Driver(opts...).Start(ctx, c)
}

// authMethod returns the sign-in method of the environment env: the API
// key if the last GEMINI_API_KEY of env is not empty, and the Google
// account otherwise.
func authMethod(env []string) string {
	for _, kv := range slices.Backward(env) {
		key, ok := strings.CutPrefix(kv, apiKeyVar+"=")
		if !ok {
			continue
		}
		if key == "" {
			return authOAuth
		}
		return authAPIKey
	}
	return authOAuth
}
