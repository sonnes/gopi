package agy

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/internal/acpfake"
	"github.com/sonnes/gopi/pkg/agent/internal/drivertest"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/session"
	"github.com/sonnes/gopi/pkg/tool"
)

// fakeCLI writes a shell script with body as the agy binary of the test,
// and returns its path.
func fakeCLI(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agy")
	script := "#!/bin/sh\n" + body + "\n"
	require.NoError(t, os.WriteFile(path, []byte(script), 0o700))
	return path
}

func TestToolName(t *testing.T) {
	tests := []struct {
		name string
		kind string
		want string
	}{
		{name: "run_command", kind: "execute", want: tool.Bash},
		{name: "view_file", kind: "read", want: tool.ReadFile},
		{name: "write_to_file", kind: "edit", want: tool.WriteFile},
		{name: "write_file", kind: "edit", want: tool.WriteFile},
		{name: "replace_file_content", kind: "edit", want: tool.EditFile},
		{name: "multi_replace_file_content", kind: "edit", want: tool.EditFile},
		{name: "grep_search", kind: "search", want: tool.Grep},
		{name: "find_by_name", kind: "search", want: tool.Find},
		{name: "search_web", kind: "fetch", want: tool.WebSearch},
		{name: "read_url_content", kind: "fetch", want: tool.WebFetch},
		{name: "invoke_subagent", kind: "other", want: tool.Agent},
		{name: "list_dir", kind: "read", want: ""},
		{name: "browser_open", kind: "other", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, toolName(tt.name, tt.kind))
		})
	}
}

func TestDriverAuthAtStart(t *testing.T) {
	t.Setenv(apiKeyVar, "")
	d := Driver()
	t.Setenv(apiKeyVar, "k")
	replay(t, nil, "testdata/auth_late.trace")
	r, err := d.Start(context.Background(), agent.Config{
		SessionID: "s1",
		Dir:       "/work",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	_, err = r.Run(context.Background(), session.Text("Hi.")).Wait()

	require.NoError(t, err, "the start reads the environment of the process, as the trace checks")
}

func TestDriverDenyCommand(t *testing.T) {
	t.Setenv(apiKeyVar, "k")
	replay(t, nil, "testdata/deny_command.trace")
	asked := 0
	r, err := Driver().Start(context.Background(), agent.Config{
		SessionID: "s1",
		Dir:       "/work",
		Deny:      []string{"Bash(rm *)"},
		Approve: func(context.Context, agent.ApprovalRequest) (agent.Decision, error) {
			asked++
			return agent.Decision{Allow: true}, nil
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	_, err = r.Run(context.Background(), session.Text("Hi.")).Wait()

	require.NoError(t, err, "the trace checks the mode and the answer deny")
	assert.Equal(t, 0, asked, "the rule reads the key command, which CommandLine gives")
}

func TestTools(t *testing.T) {
	var names []string
	for _, tl := range Tools() {
		names = append(names, tl.Info().Name)
	}

	assert.ElementsMatch(t, []string{
		tool.Bash,
		tool.ReadFile,
		tool.WriteFile,
		tool.EditFile,
		tool.Grep,
		tool.Find,
		tool.WebSearch,
		tool.WebFetch,
		tool.Agent,
	}, names)
}

func TestAuthMethod(t *testing.T) {
	tests := []struct {
		name string
		env  []string
		want string
	}{
		{
			name: "no key",
			env:  []string{"HOME=/home/me"},
			want: authOAuth,
		},
		{
			name: "a key",
			env:  []string{"GEMINI_API_KEY=k"},
			want: authAPIKey,
		},
		{
			name: "an empty key",
			env:  []string{"GEMINI_API_KEY="},
			want: authOAuth,
		},
		{
			name: "a later empty key wins",
			env:  []string{"GEMINI_API_KEY=k", "GEMINI_API_KEY="},
			want: authOAuth,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, authMethod(tt.env))
		})
	}
}

func TestModes(t *testing.T) {
	assert.Equal(t, map[permission.Mode]string{
		permission.Default:     "default",
		permission.AcceptEdits: "accept-edits",
		permission.Bypass:      "auto",
	}, modes)
}

func TestDriverCLI(t *testing.T) {
	assert.Equal(t, "agy", Driver().(agent.CLIDriver).CLI())
}

func TestDriverListsModels(t *testing.T) {
	_, ok := Driver().(ai.ModelLister)

	assert.True(t, ok, "the driver lists the models of the session")
}

func TestDriverListsSkills(t *testing.T) {
	d := Driver()
	lister, ok := d.(agent.SkillLister)
	require.True(t, ok, "the driver lists the skills")
	fake := acpfake.UseFake(t)
	fake.Commands = []string{"compact"}
	c := agent.Config{
		SessionID: "s1",
		Dir:       t.TempDir(),
	}
	r, err := d.Start(context.Background(), c)
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	_, err = r.Run(context.Background(), session.Text("Hi.")).Wait()
	require.NoError(t, err)

	skills, err := lister.Skills(context.Background(), c)

	require.NoError(t, err)
	assert.Equal(t, []agent.Skill{{Name: "compact", Scope: agent.ScopeAgy}}, skills)
}

func TestDriverSuite(t *testing.T) {
	drivertest.Run(t, drivertest.Suite{
		Driver:          Driver(),
		NoCLI:           Driver(Binary(filepath.Join(t.TempDir(), "agy"))),
		Tools:           Tools(),
		UnsupportedHook: afterTool(),
		// The driver rejects each ToolNames, as the acp driver does.
		IgnoresToolNames: true,
		SkillFile:        acpfake.SkillFile,
	})
}

// afterTool returns a hook at the point AfterTool.
func afterTool() agent.Hook {
	return agent.AfterTool(func(_ context.Context, _ agent.State, _ ai.ToolCall, r ai.ToolResult) (ai.ToolResult, error) {
		return r, nil
	})
}
