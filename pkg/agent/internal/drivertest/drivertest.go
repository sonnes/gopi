// Package drivertest holds the cases that the driver of each CLI agent
// must pass for the fields of [agent.Config]. A driver package runs them
// with [Run]. It is a separate package, so that a driver package does
// not link testify.
package drivertest

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/session"
	"github.com/sonnes/gopi/pkg/tool"
)

// sessionID is the session of each case.
const sessionID = "s1"

// Suite is the setup of one driver for the cases.
type Suite struct {
	// Driver is the driver of the cases.
	Driver agent.Driver
	// Tools are the tools of the config of each case that names no tools
	// of its own.
	Tools []tool.Tool
	// UnsupportedHook is a hook at a point that the CLI does not have. A
	// driver that ignores Hooks leaves it nil, and the cases of the hooks
	// do not run.
	UnsupportedHook agent.Hook
	// IgnoresToolNames is set for a driver that ignores ToolNames, so the
	// cases of ToolNames do not run.
	IgnoresToolNames bool
	// SkillFile starts the CLI of r, and returns the path of the
	// SKILL.md file of the skill name that the CLI reads, or "" if the
	// CLI gets no skill.
	SkillFile func(t *testing.T, r agent.Runner, name string) string
	// NoCLI is the driver with a binary that does not exist. A run of
	// its agent writes the base of the prompt to the log, and then fails
	// to start the CLI.
	NoCLI agent.Driver
	// Config returns the config that the agent r runs, after the driver
	// applied the agent file.
	Config func(r agent.Runner) agent.Config
}

// Run runs every case as a subtest of t.
func Run(t *testing.T, s Suite) {
	t.Run("Rejects", s.rejects)
	t.Run("Defs", s.defs)
	t.Run("Preload", s.preload)
	t.Run("DenyRules", s.denyRules)
}

func (s Suite) rejects(t *testing.T) {
	bash := tool.Named(tool.Bash)
	type test struct {
		name   string
		config agent.Config
		// wantIs is the error that the error of Start wraps, or nil.
		wantIs error
		// wantText is a part of the error of Start, for an error with no
		// sentinel.
		wantText string
	}
	tests := []test{
		{
			name:     "a skill that the Defs do not have",
			config:   agent.Config{Skills: []string{"deploy"}},
			wantText: `"deploy"`,
		},
		{
			name:     "an unknown mode",
			config:   agent.Config{Mode: "auto"},
			wantText: `"auto"`,
		},
	}
	if !s.IgnoresToolNames {
		tests = append(tests, test{
			name: "a tool of the caller that ToolNames names",
			config: agent.Config{
				Tools:     []tool.Tool{bash, tool.Func("echo", nil)},
				ToolNames: []string{"bash", "echo"},
			},
			wantIs: tool.ErrUnknownTool,
		}, test{
			name: "a name outside the tools",
			config: agent.Config{
				Tools:     []tool.Tool{bash},
				ToolNames: []string{"web_search"},
			},
			wantIs: tool.ErrUnknownTool,
		})
	}
	if s.UnsupportedHook != nil {
		tests = append(tests, test{
			name:   "a hook at a point that the CLI does not have",
			config: agent.Config{Hooks: []agent.Hook{s.UnsupportedHook}},
			wantIs: errors.ErrUnsupported,
		}, test{
			name:     "a hook with no point",
			config:   agent.Config{Hooks: []agent.Hook{agent.BaseHook{}}},
			wantText: "implements no point",
		})
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.config.SessionID = sessionID
			if tt.config.Tools == nil {
				tt.config.Tools = s.Tools
			}

			_, err := s.Driver.Start(context.Background(), tt.config)

			require.Error(t, err)
			if tt.wantIs != nil {
				assert.ErrorIs(t, err, tt.wantIs)
				return
			}
			assert.NotErrorIs(t, err, errors.ErrUnsupported)
			assert.ErrorContains(t, err, tt.wantText)
		})
	}
}

// defs checks that a skill of the Defs reaches the CLI, that two
// sessions with the same definitions share the file, and that Close
// leaves the file for the other sessions.
func (s Suite) defs(t *testing.T) {
	inCode := def.Set{Skills: []def.Skill{{
		Name:        "deploy",
		Description: "D.",
		Body:        "Do it.",
	}}}
	tests := []struct {
		name     string
		defs     def.Source
		skills   []string
		wantBody string
	}{
		{
			name:     "a skill of a folder",
			defs:     def.Dir("project", skillDir(t)),
			skills:   []string{"deploy"},
			wantBody: "Deploy it.",
		},
		{
			name:     "a skill in code",
			defs:     inCode,
			wantBody: "Do it.",
		},
		{
			name: "no Defs",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			UseTemp(t)
			start := func(id string) agent.Runner {
				r, err := s.Driver.Start(context.Background(), agent.Config{
					SessionID: id,
					Store:     session.NewMemoryStore(),
					Tools:     s.Tools,
					Defs:      tt.defs,
					Skills:    tt.skills,
				})
				require.NoError(t, err)
				return r
			}
			r := start(sessionID)
			file := s.SkillFile(t, r, "deploy")

			if tt.wantBody == "" {
				assert.Empty(t, file, "a session with no definitions gives the CLI no skill")
				require.NoError(t, r.Close())
				return
			}
			data, err := os.ReadFile(file)
			require.NoError(t, err)
			assert.Contains(t, string(data), tt.wantBody)

			other := start("s2")
			assert.Equal(t, file, s.SkillFile(t, other, "deploy"), "sessions with the same definitions share the file")
			require.NoError(t, r.Close())
			require.NoError(t, other.Close())
			assert.FileExists(t, file, "a session does not remove a shared file")
		})
	}
}

// preload checks that the prompt of the agent file and the body of a
// preloaded skill reach the prompt of the CLI.
func (s Suite) preload(t *testing.T) {
	UseTemp(t)
	set := def.Set{
		Agents: []def.Agent{{
			Name:        "reviewer",
			Description: "Review a diff.",
			Prompt:      "You review.",
			Skills:      []string{"lint"},
		}},
		Skills: []def.Skill{
			{Name: "deploy", Description: "D.", Body: "Do it.", DisableModelInvocation: true},
			{Name: "lint", Description: "L.", Body: "Lint it.", DisableModelInvocation: true},
		},
	}
	r, err := s.NoCLI.Start(context.Background(), agent.Config{
		SessionID: sessionID,
		Store:     session.NewMemoryStore(),
		Tools:     s.Tools,
		Defs:      set,
		Agent:     "reviewer",
		Skills:    []string{"deploy"},
	})
	require.NoError(t, err)
	defer func() { _ = r.Close() }()

	_, err = r.Run(context.Background(), session.Text("Hi.")).Wait()
	require.Error(t, err, "the CLI does not start")

	assert.Equal(t, []ai.Section{
		{Name: "agent", Text: "You review."},
		{Name: "skill:deploy", Text: "## Skill: deploy\n\nDo it."},
		{Name: "skill:lint", Text: "## Skill: lint\n\nLint it."},
	}, r.State().Sections())
}

// denyRules checks that a disallowedTools entry with content of the
// agent file blocks the calls that it matches, in the hooks and in the
// approve function of the agent, and lets the other calls run.
func (s Suite) denyRules(t *testing.T) {
	UseTemp(t)
	set := def.Set{Agents: []def.Agent{{
		Name:            "pusher",
		Description:     "Push the branch.",
		DisallowedTools: []string{"Bash(git push *)"},
	}}}
	allow := func(context.Context, agent.ApprovalRequest) (agent.Decision, error) {
		return agent.Decision{Allow: true}, nil
	}
	r, err := s.Driver.Start(context.Background(), agent.Config{
		SessionID: sessionID,
		Store:     session.NewMemoryStore(),
		Tools:     s.Tools,
		Defs:      set,
		Agent:     "pusher",
		Approve:   allow,
	})
	require.NoError(t, err)
	defer func() { _ = r.Close() }()
	c := s.Config(r)

	tests := []struct {
		command string
		denied  bool
	}{
		{command: "git push origin main", denied: true},
		{command: "git status"},
	}
	for _, tt := range tests {
		t.Run(tt.command, func(t *testing.T) {
			call := ai.ToolCall{
				ID:    "c1",
				Name:  tool.Bash,
				Input: []byte(`{"command":"` + tt.command + `"}`),
			}

			_, hookErr := agent.RunBeforeTool(context.Background(), c.Hooks, r.State, c.Approve, call)
			d, err := c.Approve(context.Background(), agent.ApprovalRequest{Call: call})
			require.NoError(t, err)

			if tt.denied {
				var deny *agent.DenyError
				assert.ErrorAs(t, hookErr, &deny, "the hook blocks the call")
				assert.False(t, d.Allow, "the approve function denies the call")
				return
			}
			assert.NoError(t, hookErr)
			assert.True(t, d.Allow)
		})
	}
}

// UseTemp gives the test its own temporary directory as TMPDIR. At the
// end of the test, it makes each folder in it writable, because the
// folders of the definitions are read only and the test must remove
// them.
func UseTemp(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	t.Cleanup(func() {
		_ = filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
			if err == nil && e.IsDir() {
				_ = os.Chmod(path, writableDir)
			}
			return nil
		})
	})
}

// writableDir is the mode that lets a test remove a folder.
const writableDir = 0o700

// skillDir writes a folder with the skill deploy.
func skillDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	skill := filepath.Join(dir, "skills", "deploy")
	require.NoError(t, os.MkdirAll(skill, 0o755))
	text := "---\ndescription: Deploy.\n---\nDeploy it.\n"
	require.NoError(t, os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte(text), 0o644))
	return dir
}
