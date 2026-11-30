package host_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/harness"
	"github.com/sonnes/gopi/pkg/host"
)

func TestSkillsOfTheHarnessAreTheDefsAndTheRepo(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, ".git"), 0o755))
	path := filepath.Join(dir, ".claude", "skills", "lint", "SKILL.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	text := "---\ndescription: Lint the code.\ndisable-model-invocation: true\n---\nRun make lint.\n"
	require.NoError(t, os.WriteFile(path, []byte(text), 0o644))
	set := def.Set{Skills: []def.Skill{
		{Name: "deploy", Description: "Deploy.", Scope: "team"},
	}}
	f := newFixture(t, host.Defs(set))
	f.cat.DefaultDriver(harness.New(harness.Catalog(f.cat)))

	got, err := f.h.Skills(context.Background(), host.Config{
		Model: "fake/m",
		Dir:   dir,
	})

	require.NoError(t, err)
	assert.Equal(t, []agent.Skill{
		{Name: "deploy", Description: "Deploy.", Scope: "team"},
		{Name: "lint", Description: "Lint the code.", Scope: def.RepoScope, UserOnly: true},
	}, got)
}

func TestSkillsOfAnUnknownAgentFail(t *testing.T) {
	f := newFixture(t)
	f.cat.DefaultDriver(harness.New(harness.Catalog(f.cat)))

	_, err := f.h.Skills(context.Background(), host.Config{
		Model: "fake/m",
		Dir:   t.TempDir(),
		Agent: "missing",
	})

	require.Error(t, err)
}

func TestSkillsOfADriverWithNoListFail(t *testing.T) {
	f := newFixture(t)

	_, err := f.h.Skills(context.Background(), host.Config{Model: "fake/m"})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "fakeDriver", "the error names the driver")
}

func TestSkillsOfABadConfigFail(t *testing.T) {
	f := newFixture(t)

	_, err := f.h.Skills(context.Background(), host.Config{})

	require.ErrorIs(t, err, host.ErrInvalid)
}
