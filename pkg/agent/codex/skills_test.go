package codex

import (
	"context"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/internal/drivertest"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/session"
)

// extraRoots matches the folder of the skills, which changes on every
// run.
var extraRoots = regexp.MustCompile(`"extraRoots":\["[^"]*"\]`)

// scrubRoots replaces the folder of the skills in a line.
func scrubRoots(line []byte) []byte {
	return extraRoots.ReplaceAll(line, []byte(`"extraRoots":["<root>"]`))
}

// lintSet is a gopi set with the skill lint.
var lintSet = def.Set{Skills: []def.Skill{
	{Name: "lint", Description: "Lint.", Body: "Run make lint.", Scope: "team"},
}}

func TestDriver_Skills(t *testing.T) {
	useTraces(t, []string{"skills.trace"}, scrubRoots)
	drivertest.UseTemp(t)
	lister, ok := Driver().(agent.SkillLister)
	require.True(t, ok)

	got, err := lister.Skills(context.Background(), agent.Config{
		Dir:  workDir,
		Defs: lintSet,
	})

	require.NoError(t, err)
	assert.Equal(t, []agent.Skill{
		{Name: "lint", Description: "Lint.", Scope: "team"},
		{Name: "review", Description: "Review a diff.", Scope: agent.ScopeCodex},
	}, got, "a gopi skill keeps its scope, another skill has the scope codex, and a disabled skill is not listed")
}

func TestDriver_SkillsAreCached(t *testing.T) {
	useTraces(t, []string{"skills.trace"}, scrubRoots)
	drivertest.UseTemp(t)
	lister := Driver().(agent.SkillLister)
	cfg := agent.Config{
		Dir:  workDir,
		Defs: lintSet,
	}

	first, err := lister.Skills(context.Background(), cfg)
	require.NoError(t, err)
	second, err := lister.Skills(context.Background(), cfg)

	require.NoError(t, err, "a second list in 5 minutes does not start the CLI")
	assert.Equal(t, first, second)
}

func TestASkillOfCodexBecomesAMention(t *testing.T) {
	useTraces(t, []string{"skill_cli.trace"})
	d := Driver()
	a := startAgent(t, d, agent.Config{Dir: workDir})

	_, _, err := collect(a.Run(context.Background(), session.Text("/review now")))
	require.NoError(t, err, "the turn has the mention of the skill")

	got, err := d.(agent.SkillLister).Skills(context.Background(), agent.Config{Dir: workDir})
	require.NoError(t, err, "the run filled the cache, so the list starts no CLI")
	assert.Equal(t, []agent.Skill{
		{Name: "review", Description: "Review a diff.", Scope: agent.ScopeCodex},
	}, got)
}
