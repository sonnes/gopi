package def_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/def"
)

// skillText returns a SKILL.md with the description.
func skillText(description string) string {
	return "---\ndescription: " + description + "\n---\nDo it.\n"
}

// names returns the names of the skills of set.
func names(set def.Set) []string {
	var out []string
	for _, s := range set.Skills {
		out = append(out, s.Name)
	}
	return out
}

func TestRepoReadsTheClaudeFoldersFromTheGitRootDownToDir(t *testing.T) {
	outer := t.TempDir()
	root := filepath.Join(outer, "repo")
	dir := filepath.Join(root, "pkg")
	writeFiles(t, outer, map[string]string{
		".claude/skills/outer/SKILL.md": skillText("Outer."),
	})
	writeFiles(t, root, map[string]string{
		".git/HEAD":                     "ref: refs/heads/main\n",
		".claude/skills/build/SKILL.md": skillText("Root build."),
		".claude/skills/lint/SKILL.md":  skillText("Root lint."),
		".claude/agents/reviewer.md":    "---\nname: reviewer\ndescription: Review a diff.\n---\nRead it.\n",
	})
	writeFiles(t, dir, map[string]string{
		".claude/skills/lint/SKILL.md": skillText("Pkg lint."),
	})

	set, err := def.Repo(dir).Load(t.Context())
	require.NoError(t, err)

	assert.Equal(t, []string{"build", "lint"}, names(set))
	lint, _ := set.Skill("lint")
	assert.Equal(t, "Pkg lint.", lint.Description)
	require.Len(t, set.Agents, 1)
	assert.Equal(t, "repo", set.Agents[0].Scope)
}

func TestRepoFindsTheRootOfAWorktreeByAGitFile(t *testing.T) {
	outer := t.TempDir()
	root := filepath.Join(outer, "wkt")
	writeFiles(t, outer, map[string]string{
		".git/HEAD": "ref: refs/heads/main\n",
	})
	writeFiles(t, root, map[string]string{
		".git": "gitdir: /elsewhere\n",
	})

	assert.Equal(t, []string{root}, def.RepoFolders(root))
}

func TestRepoOutsideARepoReadsOnlyDir(t *testing.T) {
	outer := t.TempDir()
	dir := filepath.Join(outer, "work")
	writeFiles(t, outer, map[string]string{
		".claude/skills/outer/SKILL.md": skillText("Outer."),
	})
	writeFiles(t, dir, map[string]string{
		".claude/skills/work/SKILL.md": skillText("Work."),
	})

	set, err := def.Repo(dir).Load(t.Context())
	require.NoError(t, err)

	assert.Equal(t, []string{"work"}, names(set))
	assert.Equal(t, []string{dir}, def.RepoFolders(dir))
}

func TestRepoOfAnEmptyDirReadsTheWorkingDirectory(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		".claude/skills/work/SKILL.md": skillText("Work."),
	})
	t.Chdir(dir)

	set, err := def.Repo("").Load(t.Context())
	require.NoError(t, err)

	assert.Equal(t, []string{"work"}, names(set))
}

func TestForDirPutsTheRepoAfterTheDefs(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		".claude/skills/deploy/SKILL.md": skillText("Repo deploy."),
	})
	defs := def.Set{Skills: []def.Skill{
		{Name: "deploy", Description: "Defs deploy."},
		{Name: "release", Description: "Defs release."},
	}}

	tests := []struct {
		name string
		defs def.Source
		want []string
	}{
		{
			name: "defs and repo",
			defs: defs,
			want: []string{"release", "deploy"},
		},
		{
			name: "nil defs",
			defs: nil,
			want: []string{"deploy"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			set, err := def.ForDir(tt.defs, dir).Load(t.Context())
			require.NoError(t, err)

			assert.Equal(t, tt.want, names(set))
			deploy, _ := set.Skill("deploy")
			assert.Equal(t, "Repo deploy.", deploy.Description)
		})
	}
}

func TestRepoReadsEachNameAndTheLastNameWins(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		".git/HEAD":                      "ref: refs/heads/main\n",
		".agents/skills/deploy/SKILL.md": skillText("Agents deploy."),
		".agents/skills/lint/SKILL.md":   skillText("Agents lint."),
		".claude/skills/deploy/SKILL.md": skillText("Claude deploy."),
	})

	set, err := def.Repo(root, ".agents", ".claude").Load(t.Context())
	require.NoError(t, err)

	assert.Equal(t, []string{"lint", "deploy"}, names(set))
	deploy, _ := set.Skill("deploy")
	assert.Equal(t, "Claude deploy.", deploy.Description)
}

func TestRepoFollowsALinkInsideTheRepo(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		".git/HEAD":                     "ref: refs/heads/main\n",
		"shared/skills/deploy/SKILL.md": skillText("Deploy."),
	})
	require.NoError(t, os.MkdirAll(filepath.Join(root, ".claude"), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(root, "shared", "skills"), filepath.Join(root, ".claude", "skills")))

	set, err := def.Repo(root).Load(t.Context())
	require.NoError(t, err)

	assert.Equal(t, []string{"deploy"}, names(set))
	assert.Empty(t, set.Errors)
}

func TestRepoRefusesALinkOutOfTheRepo(t *testing.T) {
	outside := t.TempDir()
	writeFiles(t, outside, map[string]string{
		"skills/secret/SKILL.md": skillText("Secret."),
		"agents/spy.md":          "---\nname: spy\ndescription: Spy.\n---\nRead it.\n",
	})
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		".git/HEAD":                      "ref: refs/heads/main\n",
		".claude/skills/deploy/SKILL.md": skillText("Deploy."),
		".claude/agents/reviewer.md":     "---\nname: reviewer\ndescription: Review.\n---\nRead it.\n",
	})
	skillLink := filepath.Join(root, ".claude", "skills", "secret")
	agentLink := filepath.Join(root, ".claude", "agents", "spy.md")
	missingLink := filepath.Join(root, ".claude", "agents", "gone.md")
	require.NoError(t, os.Symlink(filepath.Join(outside, "skills", "secret"), skillLink))
	require.NoError(t, os.Symlink(filepath.Join(outside, "agents", "spy.md"), agentLink))
	require.NoError(t, os.Symlink(filepath.Join(root, "missing.md"), missingLink))

	set, err := def.Repo(root).Load(t.Context())
	require.NoError(t, err)

	assert.Equal(t, []string{"deploy"}, names(set))
	require.Len(t, set.Agents, 1)
	assert.Equal(t, "reviewer", set.Agents[0].Name)
	assert.ElementsMatch(t, []string{agentLink, missingLink, skillLink}, fileErrorPaths(t, set.Errors))
}

func TestRepoRefusesALinkedClaudeFolderOutOfTheRepo(t *testing.T) {
	outside := t.TempDir()
	writeFiles(t, outside, map[string]string{
		"skills/secret/SKILL.md": skillText("Secret."),
	})
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		".git/HEAD":                      "ref: refs/heads/main\n",
		".agents/skills/deploy/SKILL.md": skillText("Deploy."),
	})
	link := filepath.Join(root, ".claude")
	require.NoError(t, os.Symlink(outside, link))

	set, err := def.Repo(root, ".agents", ".claude").Load(t.Context())
	require.NoError(t, err)

	assert.Equal(t, []string{"deploy"}, names(set))
	assert.Equal(t, []string{link}, fileErrorPaths(t, set.Errors))
}
