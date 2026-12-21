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
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/internal/resolve"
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
	// CLI gets no skill. A driver whose CLI reads no folder of skills
	// leaves it nil, and the cases of the folder do not run.
	SkillFile func(t *testing.T, r agent.Runner, name string) string
	// NoCLI is the driver with a binary that does not exist. A run of
	// its agent writes the base of the prompt to the log, and then fails
	// to start the CLI.
	NoCLI agent.Driver
	// Command runs r once, and returns the command that started the
	// CLI. A driver that leaves it nil skips the case of
	// NoNativeMemory.
	Command func(t *testing.T, r agent.Runner) *exec.Cmd
	// MemorySwitches turn off the native memory of the CLI. With
	// NoNativeMemory, each switch is in an argument or a variable of the
	// command. Without it, no switch is. A variable counts with its last
	// value, as the CLI reads it. The case clears each variable of the
	// switches in the environment of the test first.
	MemorySwitches []string
}

// Run runs every case as a subtest of t.
func Run(t *testing.T, s Suite) {
	t.Run("Rejects", s.rejects)
	t.Run("Preload", s.preload)
	if s.Command != nil {
		t.Run("NoNativeMemory", s.noNativeMemory)
	}
	if s.SkillFile == nil {
		return
	}
	t.Run("Defs", s.defs)
	t.Run("AllowSkills", s.allowSkills)
	t.Run("Project", s.project)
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
			tt.config.Dir = t.TempDir()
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

// noNativeMemory checks that the command of the CLI carries each memory
// switch only with NoNativeMemory.
func (s Suite) noNativeMemory(t *testing.T) {
	tests := []struct {
		name string
		off  bool
	}{
		{name: "on", off: false},
		{name: "off", off: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			UseTemp(t)
			for _, sw := range s.MemorySwitches {
				unsetVar(t, sw)
			}
			c := agent.Config{
				SessionID:      sessionID,
				Store:          session.NewMemoryStore(),
				Tools:          s.Tools,
				Dir:            t.TempDir(),
				NoNativeMemory: tt.off,
			}
			r, err := s.Driver.Start(context.Background(), c)
			require.NoError(t, err)
			t.Cleanup(func() { r.Close() })

			cmd := s.Command(t, r)

			words := append(slices.Clone(cmd.Args), lastValues(cmd.Env)...)
			for _, sw := range s.MemorySwitches {
				has := slices.ContainsFunc(words, func(w string) bool {
					return strings.Contains(w, sw)
				})
				assert.Equal(t, tt.off, has, "switch %q", sw)
			}
		})
	}
}

// envName matches the name of an environment variable.
var envName = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

// unsetVar removes the variable of sw from the environment of the test,
// if sw has the form NAME=VALUE.
func unsetVar(t *testing.T, sw string) {
	name, _, ok := strings.Cut(sw, "=")
	if !ok || !envName.MatchString(name) {
		return
	}
	t.Setenv(name, "")
	require.NoError(t, os.Unsetenv(name))
}

// lastValues returns env with only the last value of each variable.
func lastValues(env []string) []string {
	last := make(map[string]int, len(env))
	for i, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		last[name] = i
	}
	var out []string
	for i, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if last[name] == i {
			out = append(out, kv)
		}
	}
	return out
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
					Dir:       t.TempDir(),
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

// allowSkills checks that the CLI gets only the skills of AllowSkills,
// and each skill with no limit.
func (s Suite) allowSkills(t *testing.T) {
	set := def.Set{Skills: []def.Skill{
		{Name: "deploy", Description: "D.", Body: "Do it."},
		{Name: "lint", Description: "L.", Body: "Lint it."},
	}}
	tests := []struct {
		name       string
		allow      []string
		wantDeploy bool
		wantLint   bool
	}{
		{name: "no limit", allow: nil, wantDeploy: true, wantLint: true},
		{name: "a limit", allow: []string{"lint", "nope"}, wantLint: true},
		{name: "an empty limit", allow: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			UseTemp(t)
			r, err := s.Driver.Start(context.Background(), agent.Config{
				Dir:         t.TempDir(),
				SessionID:   sessionID,
				Store:       session.NewMemoryStore(),
				Tools:       s.Tools,
				Defs:        set,
				AllowSkills: tt.allow,
			})
			require.NoError(t, err)
			defer func() { _ = r.Close() }()

			// SkillFile can start the CLI, so the case calls it one time,
			// and finds deploy in the folder of the skills of lint.
			lint := s.SkillFile(t, r, "lint")
			deploy := ""
			if lint != "" {
				skills := filepath.Dir(filepath.Dir(lint))
				deploy = filepath.Join(skills, "deploy", def.SkillFile)
			}
			assert.Equal(t, tt.wantLint, exists(lint), "lint")
			assert.Equal(t, tt.wantDeploy, exists(deploy), "deploy")
		})
	}
}

// exists reports whether path names a file. An empty path gives false.
func exists(path string) bool {
	if path == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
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
		Dir:       t.TempDir(),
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

	deploy, _ := set.Skill("deploy")
	lint, _ := set.Skill("lint")
	assert.Equal(t, []ai.Section{
		{Name: "agent", Text: "You review."},
		{Name: "skill:deploy", Text: resolve.SkillText(deploy, "")},
		{Name: "skill:lint", Text: resolve.SkillText(lint, "")},
	}, r.State().Sections())
}

// project checks that an agent file in .claude/agents of the Dir
// starts, and that its preloaded skill in .claude/skills of the Dir
// reaches the prompt of the CLI. The text of the skill names the folder
// of the skill that the CLI reads, so the model can open its support
// files.
func (s Suite) project(t *testing.T) {
	UseTemp(t)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".claude", "agents", "reviewer.md"),
		"---\nname: reviewer\ndescription: Review a diff.\nskills: lint\n---\nYou review.\n")
	writeFile(t, filepath.Join(dir, ".claude", "skills", "lint", "SKILL.md"),
		"---\ndescription: Lint.\ndisable-model-invocation: true\n---\nRun run.sh.\n")
	writeFile(t, filepath.Join(dir, ".claude", "skills", "lint", "run.sh"), "make lint\n")
	config := func() agent.Config {
		return agent.Config{
			SessionID: sessionID,
			Store:     session.NewMemoryStore(),
			Tools:     s.Tools,
			Dir:       dir,
			Agent:     "reviewer",
		}
	}

	noCLI, err := s.NoCLI.Start(context.Background(), config())
	require.NoError(t, err)
	defer func() { _ = noCLI.Close() }()
	_, err = noCLI.Run(context.Background(), session.Text("Hi.")).Wait()
	require.Error(t, err, "the CLI does not start")

	r, err := s.Driver.Start(context.Background(), config())
	require.NoError(t, err)
	defer func() { _ = r.Close() }()
	file := s.SkillFile(t, r, "lint")
	require.NotEmpty(t, file, "the CLI gets the skill of the project")
	folder := filepath.Dir(file)
	assert.FileExists(t, filepath.Join(folder, "run.sh"))

	set, err := def.Repo(dir).Load(context.Background())
	require.NoError(t, err)
	lint, ok := set.Skill("lint")
	require.True(t, ok)
	assert.Equal(t, []ai.Section{
		{Name: "agent", Text: "You review."},
		{Name: "skill:lint", Text: resolve.SkillText(lint, folder)},
	}, noCLI.State().Sections())
}

// writeFile writes text to path, with its folders.
func writeFile(t *testing.T, path, text string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o644))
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
