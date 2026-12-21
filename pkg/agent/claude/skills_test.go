package claude_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/claude"
	"github.com/sonnes/gopi/pkg/agent/internal/drivertest"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/session"
)

// lintSet is a gopi set with the skill lint.
var lintSet = def.Set{Skills: []def.Skill{
	{Name: "lint", Description: "Lint.", Body: "Run make lint.", Scope: "team"},
}}

func TestDriver_Skills(t *testing.T) {
	starts := claude.Replay(t, nil, "testdata/skills.trace")
	drivertest.UseTemp(t)
	lister, ok := claude.Driver().(agent.SkillLister)
	require.True(t, ok)

	got, err := lister.Skills(context.Background(), agent.Config{
		Dir:  t.TempDir(),
		Defs: lintSet,
	})

	require.NoError(t, err)
	assert.Equal(t, []agent.Skill{
		{Name: "lint", Description: "Lint.", Scope: "team"},
		{Name: "review", Description: "Review a diff.", Scope: agent.ScopeClaude},
		{Name: "compact", Description: "Compact the conversation.", Scope: agent.ScopeClaude, Builtin: true},
	}, got, "a gopi skill keeps its scope, another command has the scope claude, and the CLI marks what it ships")
	cmds := starts.Cmds()
	require.Len(t, cmds, 1)
	args := cmds[0].Args
	assert.Contains(t, args, "--input-format", "the CLI starts as for a session")
	at := slices.Index(args, "--add-dir")
	require.NotEqual(t, -1, at, "the CLI gets the folder of the definitions")
	assert.True(t, strings.Contains(args[at+1], "claude-"), args[at+1])
}

func TestDriver_SkillsWithNoNativeMemory(t *testing.T) {
	t.Setenv("CLAUDE_CODE_DISABLE_AUTO_MEMORY", "0")
	starts := claude.Replay(t, nil, "testdata/skills.trace")
	drivertest.UseTemp(t)
	lister, ok := claude.Driver().(agent.SkillLister)
	require.True(t, ok)

	_, err := lister.Skills(context.Background(), agent.Config{
		Dir:            t.TempDir(),
		Defs:           lintSet,
		NoNativeMemory: true,
	})

	require.NoError(t, err)
	cmds := starts.Cmds()
	require.Len(t, cmds, 1)
	assert.Equal(t, "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1", cmds[0].Env[len(cmds[0].Env)-1], "the list starts the CLI with its memory off")
	at := slices.Index(cmds[0].Args, "--settings")
	require.NotEqual(t, -1, at)
	assert.Contains(t, cmds[0].Args[at+1], `"autoMemoryEnabled":false`)
}

func TestDriver_SkillsAreCached(t *testing.T) {
	starts := claude.Replay(t, nil, "testdata/skills.trace")
	drivertest.UseTemp(t)
	lister := claude.Driver().(agent.SkillLister)
	cfg := agent.Config{
		Dir:  t.TempDir(),
		Defs: lintSet,
	}

	first, err := lister.Skills(context.Background(), cfg)
	require.NoError(t, err)
	second, err := lister.Skills(context.Background(), cfg)
	require.NoError(t, err)

	assert.Equal(t, first, second)
	assert.Len(t, starts.Cmds(), 1, "a second list in 5 minutes does not start the CLI")
}

func TestDriver_ACacheHitWritesNoDefs(t *testing.T) {
	starts := claude.Replay(t, nil, "testdata/skills.trace")
	drivertest.UseTemp(t)
	lister := claude.Driver().(agent.SkillLister)
	cfg := agent.Config{
		Dir:  t.TempDir(),
		Defs: lintSet,
	}
	_, err := lister.Skills(context.Background(), cfg)
	require.NoError(t, err)
	args := starts.Cmds()[0].Args
	root := filepath.Dir(args[slices.Index(args, "--add-dir")+1])
	// A root that others can write fails each write of the definitions.
	require.NoError(t, os.Chmod(root, 0o777))
	t.Cleanup(func() { _ = os.Chmod(root, 0o700) })
	_, err = claude.Driver().(agent.SkillLister).Skills(context.Background(), cfg)
	require.Error(t, err, "a miss writes the definitions")

	_, err = lister.Skills(context.Background(), cfg)

	require.NoError(t, err, "a hit does not write the definitions")
	assert.Len(t, starts.Cmds(), 1)
}

func TestDriver_AddDirsHaveTheirOwnList(t *testing.T) {
	starts := claude.Replay(t, nil, "testdata/skills.trace", "testdata/skills.trace")
	drivertest.UseTemp(t)
	lister := claude.Driver().(agent.SkillLister)
	dir := t.TempDir()

	_, err := lister.Skills(context.Background(), agent.Config{Dir: dir, Defs: lintSet})
	require.NoError(t, err)
	_, err = lister.Skills(context.Background(), agent.Config{Dir: dir, Defs: lintSet, AddDirs: []string{t.TempDir()}})
	require.NoError(t, err)

	assert.Len(t, starts.Cmds(), 2, "the CLI reads the skills of each --add-dir folder")
}

func TestDriver_ASessionStartFillsTheSkillCache(t *testing.T) {
	starts := claude.Replay(t, nil, "testdata/skill_cli.trace")
	drivertest.UseTemp(t)
	d := claude.Driver()
	cfg := agent.Config{
		Dir:       t.TempDir(),
		SessionID: "s1",
		Store:     session.NewMemoryStore(),
	}
	r, err := d.Start(context.Background(), cfg)
	require.NoError(t, err)
	a := r.(*claude.Agent)
	defer closeAgent(t, a)
	require.NoError(t, claude.Start(context.Background(), a))

	got, err := d.(agent.SkillLister).Skills(context.Background(), agent.Config{Dir: cfg.Dir})

	require.NoError(t, err)
	assert.Equal(t, []agent.Skill{
		{Name: "review", Description: "Review a diff.", Scope: agent.ScopeClaude},
	}, got)
	assert.Len(t, starts.Cmds(), 1, "the list comes from the start of the session")
}

func TestSkillOfTheCLIGoesLast(t *testing.T) {
	claude.Replay(t, nil, "testdata/skill_cli.trace")
	drivertest.UseTemp(t)
	r, err := claude.Driver().Start(context.Background(), agent.Config{
		Dir:       t.TempDir(),
		SessionID: "s1",
		Store:     session.NewMemoryStore(),
	})
	require.NoError(t, err)
	a := r.(*claude.Agent)
	defer closeAgent(t, a)

	input := session.NewEntry(ai.Message{
		Role: ai.RoleUser,
		Content: []ai.Content{
			ai.Text{Text: "/review now"},
			ai.File{MediaType: "image/png", Data: []byte("png")},
		},
	})
	_, err = a.Run(context.Background(), input).Wait()

	require.NoError(t, err, "the trace has the text of a skill of the CLI after the image")
}
