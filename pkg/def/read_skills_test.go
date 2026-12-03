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

func file(text string) *fstest.MapFile {
	return &fstest.MapFile{Data: []byte(text)}
}

func skillFile(description, body string) *fstest.MapFile {
	return file("---\ndescription: " + description + "\n---\n" + body)
}

func skillNames(skills []def.Skill) []string {
	out := make([]string, len(skills))
	for i, s := range skills {
		out[i] = s.Name
	}
	return out
}

// skillsOf returns the skills that [def.FS] reads from fsys.
func skillsOf(ctx context.Context, fsys fs.FS) ([]def.Skill, error) {
	set, err := def.FS("project", fsys).Load(ctx)
	return set.Skills, err
}

// brokenFS is a MapFS that fails to open the file broken.
// It has only the Open method, so each call of the io/fs functions
// goes through Open.
type brokenFS struct {
	files  fstest.MapFS
	broken string
}

func (b brokenFS) Open(name string) (fs.File, error) {
	if name == b.broken {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrPermission}
	}
	return b.files.Open(name)
}

// readSkill reads the one skill of text as skills/deploy/SKILL.md.
func readSkill(t *testing.T, text string) def.Skill {
	t.Helper()
	fsys := fstest.MapFS{
		"skills/deploy/SKILL.md": file(text),
	}

	got, err := skillsOf(context.Background(), fsys)
	require.NoError(t, err)
	require.Len(t, got, 1)
	return got[0]
}

func TestSkillsReadsEachSkillFolder(t *testing.T) {
	fsys := fstest.MapFS{
		"skills/deploy/SKILL.md":       skillFile("Deploy the service.", "\nRun scripts/run.sh.\n"),
		"skills/deploy/scripts/run.sh": file("echo deploy\n"),
		"skills/review/SKILL.md":       skillFile("Review a diff.", "Read the diff.\n"),
		"skills/notes/README.md":       file("not a skill\n"),
		"skills/README.md":             file("not a skill\n"),
	}

	got, err := skillsOf(context.Background(), fsys)
	require.NoError(t, err)

	require.Equal(t, []string{"deploy", "review"}, skillNames(got))
	deploy := got[0]
	assert.Equal(t, "Deploy the service.", deploy.Description)
	assert.Equal(t, "Run scripts/run.sh.", deploy.Body)
	assert.Empty(t, deploy.Path, "a skill of FS has no path on disk")
	assert.Equal(t, "project", deploy.Scope)
	assert.Nil(t, deploy.Extra)

	script, err := fs.ReadFile(deploy.Files, "scripts/run.sh")
	require.NoError(t, err)
	assert.Equal(t, "echo deploy\n", string(script))
}

func TestSkillsReadGroupFolders(t *testing.T) {
	fsys := fstest.MapFS{
		"skills/research/amazon/SKILL.md":       skillFile("Research Amazon.", "body"),
		"skills/research/amazon/notes/SKILL.md": skillFile("A support file.", "body"),
		"skills/research/amazon/scripts/run.sh": file("echo run\n"),
		"skills/research/web/deep/SKILL.md":     skillFile("Research deep.", "body"),
		"skills/research/README.md":             file("not a skill\n"),
		"skills/deploy/SKILL.md":                skillFile("Deploy.", "body"),
		"skills/empty/notes/README.md":          file("not a skill\n"),
	}

	set := setOf(t, fsys)

	assert.Equal(t, []string{"amazon", "deep", "deploy"}, skillNames(set.Skills))
	assert.Empty(t, set.Errors)
	amazon := set.Skills[0]
	assert.Equal(t, "Research Amazon.", amazon.Description)
	script, err := fs.ReadFile(amazon.Files, "scripts/run.sh")
	require.NoError(t, err)
	assert.Equal(t, "echo run\n", string(script))
}

func TestSkillsWithTheSameNameKeepTheFirstInPathOrder(t *testing.T) {
	fsys := fstest.MapFS{
		"skills/a/deploy/SKILL.md": skillFile("First.", "body"),
		"skills/b/deploy/SKILL.md": skillFile("Second.", "body"),
	}

	set := setOf(t, fsys)

	require.Len(t, set.Skills, 1)
	assert.Equal(t, "First.", set.Skills[0].Description)
	assert.Equal(t, []string{"skills/b/deploy/SKILL.md"}, fileErrorPaths(t, set.Errors))
}

func TestSkillsStopAtTheDepthLimit(t *testing.T) {
	fsys := fstest.MapFS{
		"skills/a/b/c/four/SKILL.md":   skillFile("Four deep.", "body"),
		"skills/a/b/c/d/five/SKILL.md": skillFile("Five deep.", "body"),
	}

	set := setOf(t, fsys)

	assert.Equal(t, []string{"four"}, skillNames(set.Skills))
	assert.Empty(t, set.Errors)
}

func TestSkillsTakeTheNameOfTheFolder(t *testing.T) {
	tests := []struct {
		name      string
		text      string
		wantExtra def.Extra
	}{
		{
			name: "no name",
			text: "---\ndescription: Deploy.\n---\nbody",
		},
		{
			name: "the same name",
			text: "---\nname: deploy\ndescription: Deploy.\n---\nbody",
		},
		{
			name:      "another name",
			text:      "---\nname: ship\ndescription: Deploy.\n---\nbody",
			wantExtra: def.Extra{"name": "ship"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := readSkill(t, tt.text)

			assert.Equal(t, "deploy", got.Name)
			assert.Equal(t, tt.wantExtra, got.Extra)
		})
	}
}

func TestSkillDescription(t *testing.T) {
	tests := []struct {
		name string
		text string
		want string
	}{
		{
			name: "description",
			text: "---\ndescription: Deploy the service.\n---\nbody",
			want: "Deploy the service.",
		},
		{
			name: "description and when_to_use",
			text: "---\ndescription: Deploy the service.\nwhen_to_use: The user asks to ship.\n---\nbody",
			want: "Deploy the service.\n\nThe user asks to ship.",
		},
		{
			name: "no description",
			text: "---\nmodel: haiku\n---\n\n\nDeploy the service.\nRun it.",
			want: "Deploy the service.",
		},
		{
			name: "no description and a heading",
			text: "---\nmodel: haiku\n---\n# Deploy the service\n\nRun it.",
			want: "Deploy the service",
		},
		{
			name: "no description and when_to_use",
			text: "---\nwhen_to_use: The user asks to ship.\n---\nDeploy the service.",
			want: "Deploy the service.\n\nThe user asks to ship.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := readSkill(t, tt.text)

			assert.Equal(t, tt.want, got.Description)
		})
	}
}

func TestSkillFields(t *testing.T) {
	text := `---
description: Deploy.
allowed-tools: Bash(git push *), Read
model: claude-haiku-4-5
disable-model-invocation: "True"
context: fork
agent: deployer
license: MIT
user-invocable: false
argument-hint: "[env]"
metadata:
  owner: ops
---
Run it.
`

	got := readSkill(t, text)

	want := def.Skill{
		Name:        "deploy",
		Description: "Deploy.",
		Body:        "Run it.",
		AllowedTools: []string{
			"Bash(git push *)",
			"Read",
		},
		Model:                  "claude-haiku-4-5",
		DisableModelInvocation: true,
		Scope:                  "project",
		Extra: map[string]any{
			"context":        "fork",
			"agent":          "deployer",
			"license":        "MIT",
			"user-invocable": false,
			"argument-hint":  "[env]",
			"metadata":       map[string]any{"owner": "ops"},
		},
	}
	got.Files = nil
	assert.Equal(t, want, got)
}

func TestSkillAllowedTools(t *testing.T) {
	tests := []struct {
		name string
		line string
		want []string
	}{
		{"absent", "", nil},
		{"empty", "allowed-tools:\n", nil},
		{"commas", "allowed-tools: Read, Grep\n", []string{"Read", "Grep"}},
		{"spaces", "allowed-tools: Read Grep\n", []string{"Read", "Grep"}},
		{"parentheses", "allowed-tools: Bash(git push *) Bash(git status), Read\n", []string{"Bash(git push *)", "Bash(git status)", "Read"}},
		{"a list", "allowed-tools:\n  - Read\n  - Bash(git log *)\n", []string{"Read", "Bash(git log *)"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := readSkill(t, "---\ndescription: Deploy.\n"+tt.line+"---\nbody")

			assert.Equal(t, tt.want, got.AllowedTools)
		})
	}
}

func TestSkillsQuoteValuesThatAreNotValidYAML(t *testing.T) {
	text := `---
description: Deploy. Use when: the user asks to ship.
argument-hint: [env] [region]
---
body`

	got := readSkill(t, text)

	assert.Equal(t, "Deploy. Use when: the user asks to ship.", got.Description)
	assert.Equal(t, def.Extra{"argument-hint": "[env] [region]"}, got.Extra)
}

func TestSkillsReportBadSkills(t *testing.T) {
	tests := []struct {
		name string
		file *fstest.MapFile
	}{
		{"no frontmatter", file("Just text.\n")},
		{"unclosed frontmatter", file("---\ndescription: x\n")},
		{"bad yaml", file("---\ndescription: x\n- item\n---\nbody\n")},
		{"a description that is not text", file("---\ndescription:\n  a: b\n---\nbody\n")},
		{"no description and no body", file("---\nmodel: haiku\n---\n\n")},
		{"a bad bool", file("---\ndescription: x\ndisable-model-invocation: maybe\n---\nbody\n")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := fstest.MapFS{
				"skills/bad/SKILL.md":  tt.file,
				"skills/good/SKILL.md": skillFile("Works.", "body"),
			}

			set := setOf(t, fsys)

			assert.Equal(t, []string{"good"}, skillNames(set.Skills))
			assert.Equal(t, []string{"skills/bad/SKILL.md"}, fileErrorPaths(t, set.Errors))
		})
	}
}

func TestSkillsReadWindowsLineEnds(t *testing.T) {
	got := readSkill(t, "---\r\ndescription: Deploy.\r\n---\r\nRun it.\r\n")

	assert.Equal(t, "Deploy.", got.Description)
	assert.Equal(t, "Run it.", got.Body)
}

func TestSkillsOfASubfolder(t *testing.T) {
	repo := t.TempDir()
	dir := filepath.Join(repo, ".claude", "skills", "deploy")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	data := []byte("---\ndescription: Deploy.\n---\nRun it.\n")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"), data, 0o644))
	root, err := os.OpenRoot(repo)
	require.NoError(t, err)
	t.Cleanup(func() { root.Close() })
	claude, err := fs.Sub(root.FS(), ".claude")
	require.NoError(t, err)

	got, err := skillsOf(context.Background(), claude)
	require.NoError(t, err)

	assert.Equal(t, []string{"deploy"}, skillNames(got))
}

func TestSkillsThatFindNothingGiveNothing(t *testing.T) {
	ctx := context.Background()
	empty := fstest.MapFS{}
	missing := os.DirFS(filepath.Join(t.TempDir(), "missing"))

	for _, fsys := range []fs.FS{empty, missing} {
		got, err := skillsOf(ctx, fsys)
		require.NoError(t, err)
		assert.Empty(t, got)
	}
}

func TestSkillsFailOnAFileThatCannotBeRead(t *testing.T) {
	fsys := brokenFS{
		files: fstest.MapFS{
			"skills/deploy/SKILL.md": skillFile("Deploy.", "body"),
		},
		broken: "skills/deploy/SKILL.md",
	}

	_, err := skillsOf(context.Background(), fsys)
	assert.ErrorIs(t, err, fs.ErrPermission)
}
