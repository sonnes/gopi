package harness_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/harness"
)

// listed returns the names of the skills of asm.
func listed(asm *harness.Assembly) []string {
	var out []string
	for _, s := range asm.Skills {
		out = append(out, s.Name)
	}
	return out
}

// files returns the path and the text of each agents file of asm.
func files(asm *harness.Assembly) [][2]string {
	var out [][2]string
	for _, f := range asm.AgentsFiles {
		out = append(out, [2]string{f.Path, f.Text})
	}
	return out
}

func TestTheHarnessReadsTheFilesFromTheGitRootDownToDir(t *testing.T) {
	outer := t.TempDir()
	root := filepath.Join(outer, "repo")
	dir := filepath.Join(root, "pkg")
	writeFile(t, outer, "AGENTS.md", "outside the repo")
	writeFile(t, root, ".git/HEAD", "ref: refs/heads/main\n")
	writeFile(t, root, "CLAUDE.md", "root claude")
	writeFile(t, root, "AGENTS.md", "root agents")
	writeFile(t, root, ".claude/skills/build/SKILL.md", skillFile("Build.", "build"))
	writeFile(t, root, ".claude/agents/reviewer.md", "---\nname: reviewer\ndescription: Review a diff.\n---\nRead it.\n")
	writeFile(t, dir, "AGENTS.md", "pkg agents")
	writeFile(t, dir, ".claude/skills/test/SKILL.md", skillFile("Test.", "test"))

	asm := assemblyOf(t, base(&script{}), inDir(t, dir))

	want := [][2]string{
		{filepath.Join(root, "CLAUDE.md"), "root claude"},
		{filepath.Join(root, "AGENTS.md"), "root agents"},
		{filepath.Join(dir, "AGENTS.md"), "pkg agents"},
	}
	assert.Equal(t, want, files(asm))
	assert.Equal(t, []string{"build", "test"}, listed(asm))
	require.Len(t, asm.Agents, 1)
	assert.Equal(t, "reviewer", asm.Agents[0].Name)
	assert.Equal(t, def.RepoScope, asm.Agents[0].Scope)
}

func TestAGitFileMarksTheRootOfAWorktree(t *testing.T) {
	outer := t.TempDir()
	root := filepath.Join(outer, "wkt")
	writeFile(t, outer, "AGENTS.md", "outside the worktree")
	writeFile(t, root, ".git", "gitdir: /elsewhere\n")
	writeFile(t, root, "AGENTS.md", "worktree")

	asm := assemblyOf(t, base(&script{}), inDir(t, root))

	assert.Equal(t, [][2]string{{filepath.Join(root, "AGENTS.md"), "worktree"}}, files(asm))
}

func TestOutsideARepoTheHarnessReadsOnlyDir(t *testing.T) {
	outer := t.TempDir()
	dir := filepath.Join(outer, "work")
	writeFile(t, outer, "AGENTS.md", "outer")
	writeFile(t, outer, ".claude/skills/outer/SKILL.md", skillFile("Outer.", "outer"))
	writeFile(t, dir, "AGENTS.md", "work")
	writeFile(t, dir, ".claude/skills/work/SKILL.md", skillFile("Work.", "work"))

	asm := assemblyOf(t, base(&script{}), inDir(t, dir))

	assert.Equal(t, [][2]string{{filepath.Join(dir, "AGENTS.md"), "work"}}, files(asm))
	assert.Equal(t, []string{"work"}, listed(asm))
}

func TestAProjectSkillWinsOverASkillOfTheDefs(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, ".claude/skills/deploy/SKILL.md", skillFile("Project deploy.", "project"))

	c := inDir(t, dir)
	c.Defs = def.Set{Skills: []def.Skill{deploy}}

	asm := assemblyOf(t, base(&script{}), c)

	assert.Equal(t, []string{"deploy"}, listed(asm))
	assert.Equal(t, "Project deploy.", asm.Skills[0].Description)
}

func TestALaterSourceOfTheDefsWinsForASkillName(t *testing.T) {
	first := t.TempDir()
	later := t.TempDir()
	writeFile(t, first, "skills/deploy/SKILL.md", skillFile("First deploy.", "first"))
	writeFile(t, later, "skills/deploy/SKILL.md", skillFile("Later deploy.", "later"))

	c := config(t)
	c.Defs = def.Layers(def.Dir("project", first), def.Dir("project", later))

	asm := assemblyOf(t, base(&script{}), c)

	assert.Equal(t, []string{"deploy"}, listed(asm))
	assert.Equal(t, "Later deploy.", asm.Skills[0].Description)
}

func TestAUserFolderInTheDefsLosesToTheProject(t *testing.T) {
	user := t.TempDir()
	dir := t.TempDir()
	writeFile(t, user, "CLAUDE.md", "user rule")
	writeFile(t, user, "skills/deploy/SKILL.md", skillFile("User deploy.", "user"))
	writeFile(t, user, "skills/lint/SKILL.md", skillFile("User lint.", "user"))
	writeFile(t, user, "skills/release/SKILL.md", skillFile("User release.", "user"))
	writeFile(t, dir, "AGENTS.md", "project rule")
	writeFile(t, dir, ".claude/skills/lint/SKILL.md", skillFile("Project lint.", "project"))

	c := inDir(t, dir)
	c.Defs = def.Layers(
		def.Dir("user", user),
		def.Set{Skills: []def.Skill{deploy}},
	)

	opts := with(base(&script{}), harness.AgentsFiles(filepath.Join(user, "CLAUDE.md")))
	asm := assemblyOf(t, opts, c)

	want := [][2]string{
		{filepath.Join(user, "CLAUDE.md"), "user rule"},
		{filepath.Join(dir, "AGENTS.md"), "project rule"},
	}
	assert.Equal(t, want, files(asm))
	descriptions := map[string]string{}
	scopes := map[string]string{}
	for _, s := range asm.Skills {
		descriptions[s.Name] = s.Description
		scopes[s.Name] = s.Scope
	}
	assert.Equal(t, map[string]string{
		"release": "User release.",
		"deploy":  "Deploy the service.",
		"lint":    "Project lint.",
	}, descriptions)
	assert.Equal(t, "user", scopes["release"])
	assert.Equal(t, def.RepoScope, scopes["lint"])
}

func TestTheHarnessReadsNoHomeFolderOnItsOwn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeFile(t, home, ".claude/CLAUDE.md", "user rule")
	writeFile(t, home, ".claude/skills/deploy/SKILL.md", skillFile("User deploy.", "user"))
	dir := t.TempDir()

	asm := assemblyOf(t, base(&script{}), inDir(t, dir))

	assert.Empty(t, asm.AgentsFiles)
	assert.Empty(t, asm.Skills)
}

func TestARepoAgentsFileThatLinksOutIsNotRead(t *testing.T) {
	outer := t.TempDir()
	root := filepath.Join(outer, "repo")
	writeFile(t, outer, "secret.md", "outside the repo")
	writeFile(t, outer, "team.md", "team rule")
	writeFile(t, root, ".git/HEAD", "ref: refs/heads/main\n")
	writeFile(t, root, "docs/rules.md", "repo rule")
	require.NoError(t, os.Symlink(filepath.Join(root, "docs/rules.md"), filepath.Join(root, "CLAUDE.md")))
	require.NoError(t, os.Symlink(filepath.Join(outer, "secret.md"), filepath.Join(root, "AGENTS.md")))
	user := filepath.Join(t.TempDir(), "TEAM.md")
	require.NoError(t, os.Symlink(filepath.Join(outer, "team.md"), user))
	p := &script{responses: []ai.Message{reply("ok")}}
	opts := with(base(p), harness.AgentsFiles(user))

	a, err := harness.New(opts...).New(context.Background(), inDir(t, root))
	require.NoError(t, err)
	run(t, a, "hi")

	want := "Contents of " + user + ":\n\nteam rule\n\n" +
		"Contents of " + filepath.Join(root, "CLAUDE.md") + ":\n\nrepo rule"
	assert.Equal(t, want, section(a, "instructions"), "a link in the repository is read, a link out of it is not, and a file of AgentsFiles follows each link")
}

func TestAgentsFilesGoBeforeTheProjectFiles(t *testing.T) {
	dir := t.TempDir()
	extra := t.TempDir()
	writeFile(t, dir, "CLAUDE.md", "project rule")
	writeFile(t, extra, "TEAM.md", "team rule")
	extraPath := filepath.Join(extra, "TEAM.md")
	p := &script{responses: []ai.Message{reply("ok")}}
	opts := with(base(p), harness.AgentsFiles(extraPath, filepath.Join(extra, "missing.md")))

	a, err := harness.New(opts...).New(context.Background(), inDir(t, dir))
	require.NoError(t, err)
	run(t, a, "hi")

	want := "Contents of " + extraPath + ":\n\nteam rule\n\n" +
		"Contents of " + filepath.Join(dir, "CLAUDE.md") + ":\n\nproject rule"
	assert.Equal(t, want, section(a, "instructions"))
}

func TestTheInstructionsSectionHoldsTheAgentsFilesInOrder(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "CLAUDE.md", "first rule")
	writeFile(t, dir, "AGENTS.md", "later rule")
	p := &script{responses: []ai.Message{reply("ok")}}

	a, err := harness.New(base(p)...).New(context.Background(), inDir(t, dir))
	require.NoError(t, err)
	run(t, a, "hi")

	want := "Contents of " + filepath.Join(dir, "CLAUDE.md") + ":\n\nfirst rule\n\n" +
		"Contents of " + filepath.Join(dir, "AGENTS.md") + ":\n\nlater rule"
	assert.Equal(t, want, section(a, "instructions"))
}

func TestAnAgentsFileEditReachesTheNextCall(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "AGENTS.md", "old rule")
	p := &script{responses: []ai.Message{reply("a"), reply("b")}}
	h := harness.New(base(p)...)

	c := inDir(t, dir)

	run(t, start(t, h, c), "first")
	writeFile(t, dir, "AGENTS.md", "new rule")
	a := start(t, h, c)
	run(t, a, "second")

	assert.Contains(t, section(a, "instructions"), "new rule")
}

func TestASkillThatTheModelCannotCallIsNotListed(t *testing.T) {
	hidden := def.Skill{Name: "release", Description: "Cut a release.", Body: "x", DisableModelInvocation: true}

	c := config(t)
	c.Defs = def.Set{Skills: []def.Skill{deploy, hidden}}

	asm := assemblyOf(t, with(base(&script{}), skillTool), c)

	require.Len(t, asm.Tools, 1)
	assert.Equal(t, []any{"deploy"}, asm.Tools[0].InputSchema.Properties["name"].Enum)
}

func TestTheHarnessReadsTheFilesOfEachDefsDir(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, ".git/HEAD", "ref: refs/heads/main\n")
	writeFile(t, root, "AGENTS.md", "root agents")
	writeFile(t, root, ".agents/AGENTS.md", "agents folder")
	writeFile(t, root, ".claude/CLAUDE.md", "claude folder")
	writeFile(t, root, ".agents/skills/deploy/SKILL.md", skillFile("Agents deploy.", "deploy"))
	writeFile(t, root, ".claude/skills/deploy/SKILL.md", skillFile("Claude deploy.", "deploy"))
	c := inDir(t, root)
	c.DefsDirs = []string{".agents", ".claude"}

	asm := assemblyOf(t, base(&script{}), c)

	want := [][2]string{
		{filepath.Join(root, "AGENTS.md"), "root agents"},
		{filepath.Join(root, ".agents", "AGENTS.md"), "agents folder"},
		{filepath.Join(root, ".claude", "CLAUDE.md"), "claude folder"},
	}
	assert.Equal(t, want, files(asm))
	require.Len(t, asm.Skills, 1)
	assert.Equal(t, "Claude deploy.", asm.Skills[0].Description)
}
