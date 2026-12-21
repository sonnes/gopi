package codex

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/internal/cliproc"
	"github.com/sonnes/gopi/pkg/agent/internal/drivertest"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/session"
	"github.com/sonnes/gopi/pkg/tool"
)

var _ agent.Runner = (*Agent)(nil)

// stopHook is a hook at BeforeStop.
type stopHook struct{ agent.BaseHook }

func (stopHook) BeforeStop(context.Context, agent.State) ([]session.Entry, error) {
	return nil, nil
}

// allTools are the tools of the CLI.
var allTools = []tool.Tool{
	tool.Named(tool.Bash),
	tool.Named(tool.ApplyPatch),
	tool.Named(tool.WebSearch),
	tool.Named(tool.Agent),
}

// startAgent starts the session s1 with d and c, and returns its agent.
// A config with no tools gets [allTools].
func startAgent(t *testing.T, d agent.Driver, c agent.Config) *Agent {
	t.Helper()
	c.SessionID = "s1"
	if c.Tools == nil {
		c.Tools = allTools
	}
	if c.Dir == "" {
		c.Dir = t.TempDir()
	}
	r, err := d.Start(context.Background(), c)
	require.NoError(t, err)
	a, ok := r.(*Agent)
	require.True(t, ok, "the driver starts a *codex.Agent")
	t.Cleanup(func() { a.Close() })
	return a
}

func TestDriverStart(t *testing.T) {
	useTraces(t, []string{"text.trace"})
	d := Driver(Binary("/opt/codex"))
	a := startAgent(t, d, agent.Config{
		Store:    session.NewMemoryStore(),
		Spec:     "codex/gpt-5-codex",
		Model:    ai.Model{ID: "gpt-5-codex"},
		Dir:      workDir,
		Sections: agent.SystemText("Be brief."),
		Mode:     permission.Default,
		Effort:   ai.ThinkingHigh,
	})

	_, msgs, err := collect(a.Run(context.Background(), session.Text("Say hello.")))
	require.NoError(t, err, "the thread has the model, the dir, the system, the mode, and the effort")
	assert.Equal(t, "/opt/codex", appServer(configOf(t, a)).Path, "the driver gives its options")
	require.Len(t, msgs, 1)
	assert.Equal(t, "Hello", msgs[0].Text())
}

func TestDriverAsksWithAnApproveFunction(t *testing.T) {
	useTraces(t, []string{"approval_accept.trace"})
	var asked []string
	a := startAgent(t, Driver(), agent.Config{
		Dir: workDir,
		Approve: func(_ context.Context, req agent.ApprovalRequest) (agent.Decision, error) {
			asked = append(asked, req.Call.Name)
			return agent.Decision{Allow: true}, nil
		},
	})

	_, _, err := collect(a.Run(context.Background(), session.Text("Remove /tmp/x.")))
	require.NoError(t, err, "the thread has the untrusted policy")
	assert.Equal(t, []string{"bash"}, asked)
}

func TestDriverMode(t *testing.T) {
	approve := func(context.Context, agent.ApprovalRequest) (agent.Decision, error) {
		return agent.Decision{}, nil
	}
	tests := []struct {
		name        string
		mode        permission.Mode
		wantPolicy  approvalPolicy
		wantSandbox sandboxMode
	}{
		{
			name:       "no mode keeps the sandbox of the CLI, and asks with an approve function",
			wantPolicy: approvalUntrusted,
		},
		{
			name:        "the default mode reads, and asks before a write or an unsafe command",
			mode:        permission.Default,
			wantPolicy:  approvalUntrusted,
			wantSandbox: sandboxReadOnly,
		},
		{
			name:        "the accept edits mode writes in the workspace, and asks for more",
			mode:        permission.AcceptEdits,
			wantPolicy:  approvalOnRequest,
			wantSandbox: sandboxWorkspaceWrite,
		},
		{
			name:        "the bypass mode turns the sandbox off and never asks",
			mode:        permission.Bypass,
			wantPolicy:  approvalNever,
			wantSandbox: sandboxDangerFullAccess,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := startAgent(t, Driver(), agent.Config{
				Mode:    tt.mode,
				Approve: approve,
			})

			p := a.threadParams(configOf(t, a), "", nil)
			assert.Equal(t, tt.wantPolicy, p.ApprovalPolicy)
			assert.Equal(t, tt.wantSandbox, p.Sandbox)
		})
	}
}

func TestDriverLimits(t *testing.T) {
	tests := []struct {
		name        string
		mode        permission.Mode
		limits      permission.Limits
		wantSandbox sandboxMode
	}{
		{
			name:        "the bypass mode with no limit turns the sandbox off",
			mode:        permission.Bypass,
			wantSandbox: sandboxDangerFullAccess,
		},
		{
			name:        "the bypass mode with a block on writes writes in the workspace",
			mode:        permission.Bypass,
			limits:      permission.Limits{BlockWritesOutside: true},
			wantSandbox: sandboxWorkspaceWrite,
		},
		{
			name:        "the bypass mode with the fence writes in the workspace",
			mode:        permission.Bypass,
			limits:      permission.Limits{Fence: true},
			wantSandbox: sandboxWorkspaceWrite,
		},
		{
			name: "no mode with no limit keeps the sandbox of the CLI",
		},
		{
			name:        "no mode with a block on writes writes in the workspace",
			limits:      permission.Limits{BlockWritesOutside: true},
			wantSandbox: sandboxWorkspaceWrite,
		},
		{
			name:        "no mode with the fence writes in the workspace",
			limits:      permission.Limits{Fence: true},
			wantSandbox: sandboxWorkspaceWrite,
		},
		{
			name:        "the default mode keeps its sandbox",
			mode:        permission.Default,
			limits:      permission.Limits{BlockWritesOutside: true, Fence: true},
			wantSandbox: sandboxReadOnly,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := startAgent(t, Driver(), agent.Config{
				Mode:   tt.mode,
				Limits: tt.limits,
			})

			p := a.threadParams(configOf(t, a), "", nil)
			assert.Equal(t, tt.wantSandbox, p.Sandbox)
		})
	}
}

// defsDir writes a folder with the skill deploy and the agent reviewer.
func defsDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	skills := filepath.Join(dir, "skills", "deploy")
	agents := filepath.Join(dir, "agents")
	require.NoError(t, os.MkdirAll(skills, 0o755))
	require.NoError(t, os.MkdirAll(agents, 0o755))
	skill := "---\ndescription: Deploy.\n---\nDeploy it.\n"
	require.NoError(t, os.WriteFile(filepath.Join(skills, "SKILL.md"), []byte(skill), 0o644))
	reviewer := "---\nname: reviewer\ndescription: \"Review \\\"it\\\".\"\n" +
		"model: codex/gpt-6\neffort: max\ntools: Read\nmaxTurns: 3\n---\nReview\nit.\n"
	require.NoError(t, os.WriteFile(filepath.Join(agents, "reviewer.md"), []byte(reviewer), 0o644))
	return dir
}

func TestDriverWritesOnlyTheSkillKeysOfCodex(t *testing.T) {
	drivertest.UseTemp(t)
	skill := def.Skill{
		Name:         "deploy",
		Description:  "D.",
		Body:         "Do it.",
		Model:        "gpt-6",
		AllowedTools: []string{"bash"},
	}
	a := startAgent(t, Driver(), agent.Config{
		Defs: def.Set{Skills: []def.Skill{skill}},
	})

	skillRoot, _, err := writeDefs(configOf(t, a))
	require.NoError(t, err)

	data, err := os.ReadFile(filepath.Join(skillRoot, "deploy", def.SkillFile))
	require.NoError(t, err)
	assert.NotContains(t, string(data), "model")
	assert.NotContains(t, string(data), "allowed-tools")
}

func TestDriverStartErrorOfTheSkillRoots(t *testing.T) {
	const (
		initialize = "read line\nprintf '{\"id\":1,\"result\":{}}\\n'\nread line\nread line\n"
		unknown    = "unknown variant `skills/extraRoots/set`"
	)
	reply := func(code int, message string) string {
		return initialize + fmt.Sprintf("printf '{\"id\":2,\"error\":{\"code\":%d,\"message\":\"%s\"}}\\n'\nsleep 5\n", code, message)
	}
	tests := []struct {
		name        string
		body        string
		unsupported bool
	}{
		{
			name:        "Codex 0.163 has no method",
			body:        reply(errInvalidRequest, "Invalid request: "+unknown),
			unsupported: true,
		},
		{
			name:        "the method-not-found code",
			body:        reply(errMethodNotFound, "no method"),
			unsupported: true,
		},
		{
			name: "an invalid request for another reason",
			body: reply(errInvalidRequest, "Invalid request: a bad root"),
		},
		{
			name: "the CLI stops",
			body: initialize + "exit 1\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			drivertest.UseTemp(t)
			a := startAgent(t, Driver(Binary(fakeCLI(t, tt.body))), agent.Config{
				Defs: def.Set{Skills: []def.Skill{{Name: "deploy", Description: "D.", Body: "Do it."}}},
			})

			_, _, err := collect(a.Run(context.Background(), session.Text("Say hello.")))

			require.Error(t, err)
			assert.Equal(t, tt.unsupported, errors.Is(err, errors.ErrUnsupported))
		})
	}
}

func TestDriverGivesTheAddDirsAsWritableRoots(t *testing.T) {
	a := startAgent(t, Driver(), agent.Config{
		Spec:    "codex/gpt-5",
		AddDirs: []string{"/lw/repos"},
	})

	args := appServer(configOf(t, a)).Args
	p := a.threadParams(configOf(t, a), "", nil)

	assert.Contains(t, args, `sandbox_workspace_write.writable_roots=["/lw/repos"]`)
	assert.NotContains(t, p.Config, "sandbox_workspace_write", "the config of the thread would replace the table of -c")
}

func TestAppServerPinsThePermissionKeys(t *testing.T) {
	tests := []struct {
		name   string
		config agent.Config
		want   []string
	}{
		{
			name: "no sandbox",
			want: []string{
				"/bin/codex", "app-server",
				"-c", `approvals_reviewer="user"`,
				"-c", `sandbox_workspace_write.writable_roots=[]`,
				"-c", "sandbox_workspace_write.network_access=false",
				"-c", "sandbox_workspace_write.exclude_tmpdir_env_var=false",
				"-c", "sandbox_workspace_write.exclude_slash_tmp=false",
			},
		},
		{
			name: "a sandbox and a writable root",
			config: agent.Config{
				Mode:    permission.AcceptEdits,
				AddDirs: []string{"/lw/repos", `/lw/a "b"`},
			},
			want: []string{
				"/bin/codex", "app-server",
				"-c", `approvals_reviewer="user"`,
				"-c", `sandbox_mode="workspace-write"`,
				"-c", `sandbox_workspace_write.writable_roots=["/lw/repos","/lw/a \"b\""]`,
				"-c", "sandbox_workspace_write.network_access=false",
				"-c", "sandbox_workspace_write.exclude_tmpdir_env_var=false",
				"-c", "sandbox_workspace_write.exclude_slash_tmp=false",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := newConfig(tt.config, []Option{Binary("/bin/codex")})
			require.NoError(t, err)

			cmd := appServer(c)

			assert.Equal(t, tt.want, cmd.Args)
		})
	}
}

func TestDriverConformance(t *testing.T) {
	drivertest.Run(t, drivertest.Suite{
		Driver:           Driver(),
		NoCLI:            Driver(Binary(filepath.Join(t.TempDir(), "codex"))),
		Tools:            allTools,
		IgnoresToolNames: true,
		SkillFile: func(t *testing.T, r agent.Runner, name string) string {
			a, ok := r.(*Agent)
			require.True(t, ok, "the driver starts a *codex.Agent")
			skillRoot, _, err := writeDefs(configOf(t, a))
			require.NoError(t, err)
			if skillRoot == "" {
				return ""
			}
			return filepath.Join(skillRoot, name, def.SkillFile)
		},
		Command: func(t *testing.T, r agent.Runner) *exec.Cmd {
			a, ok := r.(*Agent)
			require.True(t, ok, "the driver starts a *codex.Agent")
			return appServer(configOf(t, a))
		},
		MemorySwitches: []string{"features.memories=false"},
	})
}

func TestDriverGivesTheRolesToTheCLI(t *testing.T) {
	drivertest.UseTemp(t)
	a := startAgent(t, Driver(), agent.Config{
		Spec: "codex/gpt-5",
		Defs: def.Dir("project", defsDir(t)),
	})

	skillRoot, roles, err := writeDefs(configOf(t, a))
	require.NoError(t, err)
	p := a.threadParams(configOf(t, a), "", roles)

	roleFile := filepath.Join(filepath.Dir(skillRoot), "codex", "agents", "reviewer.toml")
	assert.Equal(t, map[string]any{
		"reviewer": map[string]any{
			"description": `Review "it".`,
			"config_file": roleFile,
		},
	}, p.Config["agents"])
	data, err := os.ReadFile(roleFile)
	require.NoError(t, err)
	want := `name = "reviewer"
description = "Review \"it\"."
developer_instructions = "Review\nit."
model = "gpt-6"
model_reasoning_effort = "max"
`
	assert.Equal(t, want, string(data), "a role has no limits: Codex has no key for them")
}

func TestDriverFailsOnARoleNameThatLeavesTheFolder(t *testing.T) {
	drivertest.UseTemp(t)
	a := startAgent(t, Driver(), agent.Config{
		Defs: def.Set{Agents: []def.Agent{{Name: "../evil", Description: "E."}}},
	})

	_, roles, err := writeDefs(configOf(t, a))

	assert.Error(t, err)
	assert.Empty(t, roles)
}

func TestDriverWithNoDefsGivesNoRoles(t *testing.T) {
	a := startAgent(t, Driver(), agent.Config{})

	_, roles, err := writeDefs(configOf(t, a))
	require.NoError(t, err)
	p := a.threadParams(configOf(t, a), "", roles)

	assert.NotContains(t, p.Config, "agents")
}

func TestDriverRejects(t *testing.T) {
	tests := []struct {
		name        string
		config      agent.Config
		unsupported bool
		errText     string
	}{
		{
			name:        "a block on reads outside the roots",
			config:      agent.Config{Limits: permission.Limits{BlockReadsOutside: true}},
			unsupported: true,
			errText:     "codex: the limit BlockReadsOutside: Codex has no control for reads outside the roots: unsupported operation",
		},
		{
			name: "a Deny rule in the mode bypass with the fence",
			config: agent.Config{
				Mode:   permission.Bypass,
				Limits: permission.Limits{Fence: true},
				Deny:   []string{"Bash(rm *)"},
			},
			unsupported: true,
			errText:     "codex: Deny or a BeforeTool hook in the mode bypassPermissions with the limit Fence or BlockWritesOutside: Codex runs an accepted command outside its sandbox: unsupported operation",
		},
		{
			name: "a Deny rule in the mode bypass with a block on writes",
			config: agent.Config{
				Mode:   permission.Bypass,
				Limits: permission.Limits{BlockWritesOutside: true},
				Deny:   []string{"Bash(rm *)"},
			},
			unsupported: true,
			errText:     "codex: Deny or a BeforeTool hook in the mode bypassPermissions with the limit Fence or BlockWritesOutside: Codex runs an accepted command outside its sandbox: unsupported operation",
		},
		{
			name: "a hook at a host point, which only a host calls",
			config: agent.Config{
				Hooks: []agent.Hook{agent.AfterRun(func(context.Context, agent.State, agent.Run) error { return nil })},
			},
			unsupported: true,
			errText:     "codex: hook 1 (agent.afterRun) uses AfterRun: unsupported operation",
		},
		{
			name:    "a Deny rule that does not parse",
			config:  agent.Config{Deny: []string{"Bash(rm *"}},
			errText: `codex: permission: rule "Bash(rm *": the content has no closing parenthesis`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.config.SessionID = "s1"
			tt.config.Dir = t.TempDir()
			_, err := Driver().Start(context.Background(), tt.config)
			require.EqualError(t, err, tt.errText)
			assert.Equal(t, tt.unsupported, errors.Is(err, errors.ErrUnsupported))
		})
	}
}

func TestDriverIgnoresWhatCodexCannotEnforce(t *testing.T) {
	t.Setenv("PATH", "")
	useTraces(t, []string{"text.trace"})
	a := startAgent(t, Driver(), agent.Config{
		Model:     ai.Model{ID: "gpt-5-codex"},
		Dir:       workDir,
		Sections:  agent.SystemText("Be brief."),
		Mode:      permission.Default,
		Effort:    ai.ThinkingHigh,
		Hooks:     []agent.Hook{stopHook{}, agent.BaseHook{}},
		Tools:     []tool.Tool{tool.Func("lookup", nil)},
		ToolNames: []string{"lookup", "mcp__docs__search"},
	})

	_, msgs, err := collect(a.Run(context.Background(), session.Text("Say hello.")))
	require.NoError(t, err, "the thread gets no hooks at other points than BeforeTool, and no tools")
	require.Len(t, msgs, 1)
	assert.Equal(t, "Hello", msgs[0].Text())
}

func TestDriver_ListModels(t *testing.T) {
	useTraces(t, []string{"list_models.trace"})
	lister, ok := Driver().(ai.ModelLister)
	require.True(t, ok)

	got, err := lister.ListModels(context.Background())

	require.NoError(t, err)
	input := []ai.Modality{ai.ModalityText, ai.ModalityImage}
	assert.Equal(t, []ai.Model{
		{
			ID:        "gpt-6.1-sol",
			Name:      "GPT-6.1-Sol",
			Input:     input,
			Reasoning: true,
			ThinkingLevels: []ai.ThinkingLevel{
				ai.ThinkingLow,
				ai.ThinkingMedium,
				ai.ThinkingHigh,
				ai.ThinkingXHigh,
				ai.ThinkingMax,
			},
		},
		{
			ID:             "gpt-6-luna",
			Name:           "GPT-6-Luna",
			Input:          input,
			Reasoning:      true,
			ThinkingLevels: []ai.ThinkingLevel{ai.ThinkingLow, ai.ThinkingMax},
		},
	}, got, "the default model comes first, and the list skips a hidden model")
}

func TestDriver_ListModelsError(t *testing.T) {
	useTraces(t, []string{"list_models_error.trace"})

	_, err := Driver().(ai.ModelLister).ListModels(context.Background())

	require.EqualError(t, err, "codex: list models: codex: model/list: not logged in")
}

// TestRecordedListModels replays a trace of the real CLI. To record it
// again:
//
//	make record-cli AGENT=codex RUN=TestRecordedListModels
func TestRecordedListModels(t *testing.T) {
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	useTraces(t,
		[]string{"TestRecordedListModels.trace"},
		machineScrub,
		replaceScrub(jsonString(home), "/home/me"),
	)

	got, err := Driver().(ai.ModelLister).ListModels(context.Background())

	require.NoError(t, err)
	require.NotEmpty(t, got)
	for _, m := range got {
		assert.NotEmpty(t, m.ID)
		assert.NotEmpty(t, m.Name, m.ID)
		assert.Contains(t, m.Input, ai.ModalityText, m.ID)
	}
}

func TestDriver_ListModelsRepeatedCursor(t *testing.T) {
	useTraces(t, []string{"list_models_repeat.trace"})

	_, err := Driver().(ai.ModelLister).ListModels(context.Background())

	require.EqualError(t, err, `codex: list models: the cursor "same" repeats`)
}

func TestDriver_ListModelsCanceled(t *testing.T) {
	useTraces(t, []string{"list_models_hang.trace"})
	killed := countKills(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := Driver().(ai.ModelLister).ListModels(ctx)

	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 1, *killed, "a failed list kills the app server, and does not wait for it to exit")
}

func TestDriver_ListModelsTimeout(t *testing.T) {
	useTraces(t, []string{"list_models_hang.trace"})
	old := listTimeout
	t.Cleanup(func() { listTimeout = old })
	listTimeout = 10 * time.Millisecond

	_, err := Driver().(ai.ModelLister).ListModels(context.Background())

	require.ErrorIs(t, err, context.DeadlineExceeded, "an app server that never answers does not block the list")
}

// countKills counts the kills of the processes that the test starts.
func countKills(t *testing.T) *int {
	t.Helper()
	var n int
	replay := start
	t.Cleanup(func() { start = replay })
	start = func(cmd *exec.Cmd) (cliproc.Pipes, error) {
		p, err := replay(cmd)
		if err != nil {
			return p, err
		}
		kill := p.Kill
		p.Kill = func() error {
			n++
			return kill()
		}
		return p, nil
	}
	return &n
}

func TestDriverMCP(t *testing.T) {
	servers := []agent.MCPServer{
		{
			Name:    "lw",
			Type:    agent.MCPHTTP,
			URL:     "http://127.0.0.1:1/mcp",
			Headers: map[string]string{"Authorization": "Bearer t"},
			Timeout: 600000,
		},
		{
			Name:    "local",
			Timeout: 1500,
			Command: "lw-mcp",
			Args:    []string{"--quiet"},
			Env:     map[string]string{"A": "1"},
		},
	}
	wantServers := map[string]any{
		"lw": map[string]any{
			"url":              "http://127.0.0.1:1/mcp",
			"http_headers":     map[string]string{"Authorization": "Bearer t"},
			"tool_timeout_sec": 600.0,
		},
		"local": map[string]any{
			"command":          "lw-mcp",
			"args":             []string{"--quiet"},
			"env":              map[string]string{"A": "1"},
			"tool_timeout_sec": 1.5,
		},
	}

	t.Run("the config of the thread holds the servers", func(t *testing.T) {
		a := startAgent(t, Driver(), agent.Config{MCP: servers})

		p := a.threadParams(configOf(t, a), "", nil)
		assert.Equal(t, wantServers, p.Config["mcp_servers"])
	})
}

// configOf resolves the config of a, as a start of the CLI does.
func configOf(t *testing.T, a *Agent) config {
	t.Helper()
	cfg, err := a.cfgs.Get(t.Context(), true)
	require.NoError(t, err)
	return cfg
}

func TestAnEditOfTheAgentFileReachesTheNextStart(t *testing.T) {
	ctx := context.Background()
	drivertest.UseTemp(t)
	dir := t.TempDir()
	writeReviewer := func(prompt string) {
		path := filepath.Join(dir, ".claude", "agents", "reviewer.md")
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		text := "---\nname: reviewer\ndescription: Review.\n---\n" + prompt + "\n"
		require.NoError(t, os.WriteFile(path, []byte(text), 0o644))
	}
	writeReviewer("First.")
	a := New(agent.Config{
		Tools: allTools,
		Dir:   dir,
	}, Binary(fakeCLI(t, "exit 1")))
	defer a.Close()

	_, _, err := collect(a.Run(ctx, session.Text("Hi.")))
	require.ErrorIs(t, err, cliproc.ErrExited)
	writeReviewer("Second.")
	_, _, err = collect(a.Run(ctx, session.Text("Hi.")))
	require.ErrorIs(t, err, cliproc.ErrExited)

	roles, err := filepath.Glob(filepath.Join(os.TempDir(), "*", cliName+"-*", filepath.FromSlash(rolePath("reviewer"))))
	require.NoError(t, err)
	var prompts []string
	for _, role := range roles {
		data, err := os.ReadFile(role)
		require.NoError(t, err)
		prompts = append(prompts, string(data))
	}
	require.Len(t, prompts, 2, "each start writes the role of its definitions")
	assert.True(t, slices.ContainsFunc(prompts, func(p string) bool { return strings.Contains(p, "Second.") }),
		"the second start reads the edit")
}

func TestDriverRulesAskForEachCall(t *testing.T) {
	beforeTool := agent.BeforeTool(func(_ context.Context, _ agent.State, c ai.ToolCall) (ai.ToolCall, error) {
		return c, nil
	})
	tests := []struct {
		name        string
		config      agent.Config
		wantPolicy  approvalPolicy
		wantSandbox sandboxMode
	}{
		{
			name: "a Deny rule in the mode bypass asks for each call and keeps the sandbox",
			config: agent.Config{
				Mode: permission.Bypass,
				Deny: []string{"Bash(rm *)"},
			},
			wantPolicy:  approvalUntrusted,
			wantSandbox: sandboxDangerFullAccess,
		},
		{
			name: "a Deny rule in the mode accept edits asks for each call and keeps the sandbox",
			config: agent.Config{
				Mode: permission.AcceptEdits,
				Deny: []string{"Bash(rm *)"},
			},
			wantPolicy:  approvalUntrusted,
			wantSandbox: sandboxWorkspaceWrite,
		},
		{
			name: "a BeforeTool hook with no mode and no approve function asks for each call",
			config: agent.Config{
				Hooks: []agent.Hook{beforeTool},
			},
			wantPolicy: approvalUntrusted,
		},
		{
			name: "a hook at another point keeps the policy of the mode",
			config: agent.Config{
				Mode:  permission.Bypass,
				Hooks: []agent.Hook{stopHook{}},
			},
			wantPolicy:  approvalNever,
			wantSandbox: sandboxDangerFullAccess,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := startAgent(t, Driver(), tt.config)

			p := a.threadParams(configOf(t, a), "", nil)
			assert.Equal(t, tt.wantPolicy, p.ApprovalPolicy)
			assert.Equal(t, tt.wantSandbox, p.Sandbox)
		})
	}
}
