package def_test

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/def"
)

func agentFile(name, description, prompt string) *fstest.MapFile {
	return file("---\nname: " + name + "\ndescription: " + description + "\n---\n" + prompt)
}

func agentNames(agents []def.Agent) []string {
	out := make([]string, len(agents))
	for i, a := range agents {
		out[i] = a.Name
	}
	return out
}

// setOf returns the set that [def.FS] reads from fsys.
func setOf(t *testing.T, fsys fs.FS) def.Set {
	t.Helper()
	set, err := def.FS("project", fsys).Load(t.Context())
	require.NoError(t, err)
	return set
}

// fileErrorPaths returns the path of each [*def.FileError] of errs.
func fileErrorPaths(t *testing.T, errs []error) []string {
	t.Helper()
	var out []string
	for _, err := range errs {
		var fe *def.FileError
		require.ErrorAs(t, err, &fe)
		out = append(out, fe.Path)
	}
	return out
}

// agentsOf returns the agents that [def.FS] reads from fsys.
func agentsOf(ctx context.Context, fsys fs.FS) ([]def.Agent, error) {
	set, err := def.FS("project", fsys).Load(ctx)
	return set.Agents, err
}

// readAgent reads the one agent of text as agents/a.md.
func readAgent(t *testing.T, text string) def.Agent {
	t.Helper()
	fsys := fstest.MapFS{
		"agents/a.md": file(text),
	}

	got, err := agentsOf(context.Background(), fsys)
	require.NoError(t, err)
	require.Len(t, got, 1)
	return got[0]
}

func TestAgentsReadEveryFileInPathOrder(t *testing.T) {
	fsys := fstest.MapFS{
		"agents/review.md":        agentFile("reviewer", "Review a diff.", "Read the diff.\n"),
		"agents/team/deploy.md":   agentFile("deployer", "Deploy.", "Ship it.\n"),
		"agents/team/a/b/deep.md": agentFile("deep", "Deep.", "body"),
		"agents/team.md":          agentFile("team", "Team.", "body"),
		"agents/README.md":        file("# Agents\n\nThe agents of the team.\n"),
		"agents/notes.txt":        agentFile("notes", "Not markdown.", "body"),
	}

	got, err := agentsOf(context.Background(), fsys)
	require.NoError(t, err)

	assert.Equal(t, []string{"reviewer", "team", "deep", "deployer"}, agentNames(got))
	assert.Equal(t, "agents/review.md", got[0].Path)
	assert.Equal(t, "Read the diff.", got[0].Prompt)
}

func TestAgentFields(t *testing.T) {
	text := `---
name: reviewer
description: Review a diff.\nUse it after each change.
tools: Read, Grep, Bash(git diff *)
disallowedTools: [Write]
model: anthropic/claude-sonnet-4-5
effort: high
permissionMode: acceptEdits
maxTurns: 12
skills: lint, test
color: blue
background: true
mcpServers:
  - github
---
Read the diff.
`

	got := readAgent(t, text)

	want := def.Agent{
		Name:        "reviewer",
		Description: "Review a diff.\nUse it after each change.",
		Tools: []string{
			"Read",
			"Grep",
			"Bash(git diff *)",
		},
		DisallowedTools: []string{"Write"},
		Model:           "anthropic/claude-sonnet-4-5",
		Effort:          "high",
		PermissionMode:  "acceptEdits",
		MaxTurns:        12,
		Skills: []string{
			"lint",
			"test",
		},
		Prompt: "Read the diff.",
		Scope:  "project",
		Path:   "agents/a.md",
		Extra: map[string]any{
			"color":      "blue",
			"background": true,
			"mcpServers": []any{"github"},
		},
	}
	assert.Equal(t, want, got)
}

func TestAgentTools(t *testing.T) {
	tests := []struct {
		name string
		line string
		want []string
	}{
		{"absent", "", nil},
		{"empty", "tools:\n", []string{}},
		{"an empty string", "tools: \"\"\n", []string{}},
		{"an empty list", "tools: []\n", []string{}},
		{"a star", "tools: \"*\"\n", nil},
		{"a star in a list", "tools: [\"*\"]\n", nil},
		{"commas", "tools: Read, Grep\n", []string{"Read", "Grep"}},
		{"spaces", "tools: Read Grep\n", []string{"Read", "Grep"}},
		{"parentheses", "tools: Bash(git push *), Read\n", []string{"Bash(git push *)", "Read"}},
		{"a list", "tools:\n  - Read\n  - Bash(git push *)\n", []string{"Read", "Bash(git push *)"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := readAgent(t, "---\nname: a\ndescription: A.\n"+tt.line+"---\nbody")

			assert.Equal(t, tt.want, got.Tools)
		})
	}
}

func TestAgentMaxTurns(t *testing.T) {
	tests := []struct {
		name string
		line string
		want int
	}{
		{"absent", "", 0},
		{"a number", "maxTurns: 5\n", 5},
		{"a string", "maxTurns: \"7\"\n", 7},
		{"zero", "maxTurns: 0\n", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := readAgent(t, "---\nname: a\ndescription: A.\n"+tt.line+"---\nbody")

			assert.Equal(t, tt.want, got.MaxTurns)
		})
	}
}

func TestAgentsQuoteValuesThatAreNotValidYAML(t *testing.T) {
	got := readAgent(t, "---\nname: a\ndescription: Use when: the user asks for #review.\n---\nbody")

	assert.Equal(t, "Use when: the user asks for #review.", got.Description)
}

func TestAgentsReportBadMaxTurns(t *testing.T) {
	for _, line := range []string{"maxTurns: -3\n", "maxTurns: many\n", "maxTurns: [1]\n"} {
		t.Run(line, func(t *testing.T) {
			fsys := fstest.MapFS{
				"agents/a.md": file("---\nname: a\ndescription: A.\n" + line + "---\nbody"),
			}

			set := setOf(t, fsys)

			assert.Empty(t, set.Agents)
			assert.Equal(t, []string{"agents/a.md"}, fileErrorPaths(t, set.Errors))
		})
	}
}

func TestAgentsReportBadFiles(t *testing.T) {
	tests := []struct {
		name string
		file *fstest.MapFile
	}{
		{"unclosed frontmatter", file("---\nname: x\ndescription: X.\n")},
		{"bad yaml", file("---\nname: x\ndescription: X.\n- item\n---\nbody\n")},
		{"no name", file("---\ndescription: X.\n---\nbody\n")},
		{"no description", file("---\nname: x\n---\nbody\n")},
		{"a name that is not text", file("---\nname: [x, y]\ndescription: X.\n---\nbody\n")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := fstest.MapFS{
				"agents/bad.md":  tt.file,
				"agents/good.md": agentFile("good", "Works.", "body"),
			}

			set := setOf(t, fsys)

			assert.Equal(t, []string{"good"}, agentNames(set.Agents))
			assert.Equal(t, []string{"agents/bad.md"}, fileErrorPaths(t, set.Errors))
		})
	}
}

// A file with no frontmatter, such as a README, is not an agent file.
func TestAgentsSkipAFileWithNoFrontmatter(t *testing.T) {
	fsys := fstest.MapFS{
		"agents/README.md": file("# Notes\n"),
		"agents/good.md":   agentFile("good", "Works.", "body"),
	}

	set := setOf(t, fsys)

	assert.Equal(t, []string{"good"}, agentNames(set.Agents))
	assert.Empty(t, set.Errors)
}

func TestAgentsOfOneNameKeepTheLaterFileInPathOrder(t *testing.T) {
	fsys := fstest.MapFS{
		"agents/a.md":      agentFile("reviewer", "First.", "first"),
		"agents/b.md":      agentFile("writer", "Writer.", "body"),
		"agents/team/c.md": agentFile("reviewer", "Last.", "last"),
	}

	set := setOf(t, fsys)

	require.Equal(t, []string{"writer", "reviewer"}, agentNames(set.Agents))
	assert.Equal(t, "agents/team/c.md", set.Agents[1].Path)
}

func TestAgentsThatFindNothingGiveNothing(t *testing.T) {
	ctx := context.Background()
	missing := os.DirFS(filepath.Join(t.TempDir(), "missing"))

	got, err := agentsOf(ctx, missing)
	require.NoError(t, err)
	assert.Empty(t, got)

	got, err = agentsOf(ctx, fstest.MapFS{})
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestAgentsFailOnAFileThatCannotBeRead(t *testing.T) {
	fsys := brokenFS{
		files: fstest.MapFS{
			"agents/a.md": agentFile("a", "A.", "body"),
		},
		broken: "agents/a.md",
	}

	_, err := agentsOf(context.Background(), fsys)
	assert.Error(t, err)
}
