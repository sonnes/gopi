package host_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/harness"
	"github.com/sonnes/gopi/pkg/host"
)

// reviewer is an agent file of the host definitions.
var reviewer = def.Agent{
	Name:        "reviewer",
	Description: "Review a diff.",
	Model:       "other/model",
	Effort:      "high",
	Tools:       []string{"Read"},
	Skills:      []string{"lint"},
	Prompt:      "You review.",
}

func TestTheHostPassesTheDefinitionsThrough(t *testing.T) {
	set := def.Set{Agents: []def.Agent{reviewer}}
	f := newFixture(t, host.Defs(set))

	f.create(t, host.Config{
		ID:     "s1",
		Agent:  "reviewer",
		Skills: []string{"deploy"},
	})

	c := f.lastConfig(t)
	assert.Equal(t, "fake/m", c.Spec, "the host does not read the model of the file")
	assert.Equal(t, "reviewer", c.Agent)
	assert.Equal(t, []string{"deploy"}, c.Skills)
	assert.Empty(t, c.Effort, "the driver applies the file")
	assert.Nil(t, c.ToolNames, "the driver applies the file")
	got, err := c.Defs.Load(context.Background())
	require.NoError(t, err)
	assert.Equal(t, set, got)
}

func TestCreateWithNoModelFails(t *testing.T) {
	f := newFixture(t, host.Defs(def.Set{Agents: []def.Agent{reviewer}}))

	_, err := f.h.Create(context.Background(), host.Config{
		ID:    "s1",
		Agent: "reviewer",
	})

	assert.ErrorIs(t, err, host.ErrInvalid)
	_, ok := f.h.Get("s1")
	assert.False(t, ok)
}

func TestABadNameFailsTheFirstStart(t *testing.T) {
	tests := []struct {
		name   string
		config host.Config
	}{
		{name: "agent file", config: host.Config{Agent: "typo"}},
		{name: "preloaded skill", config: host.Config{Skills: []string{"typo"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.cat.DefaultDriver(harness.New(harness.Catalog(f.cat)))
			tt.config.ID = "s1"
			tt.config.Model = "fake/m"

			_, err := f.h.Create(context.Background(), tt.config)

			require.Error(t, err)
			assert.NotErrorIs(t, err, host.ErrInvalid, "Create does not read the definitions")
			sess, ok := f.h.Get("s1")
			require.True(t, ok, "the session stays")
			assert.Equal(t, host.StopError, sess.StopReason)
		})
	}
}

func TestStartWithAnUnknownEffortFails(t *testing.T) {
	f := newFixture(t)

	_, err := f.h.Create(context.Background(), host.Config{Model: "fake/m", Effort: "huge"})

	assert.ErrorIs(t, err, host.ErrInvalid)
	assert.ErrorContains(t, err, `"huge"`)
}

func TestDefsReachEachDriverStart(t *testing.T) {
	inline := def.Skill{Name: "deploy", Description: "D.", Body: "b"}
	f := newFixture(t, host.Defs(def.Set{Skills: []def.Skill{inline}}))

	f.create(t, host.Config{ID: "s1"})

	set, err := f.lastConfig(t).Defs.Load(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []def.Skill{inline}, set.Skills)
}

// noCompactor is a strategy that makes no edits.
type noCompactor struct{}

func (noCompactor) Limit(ai.Model) int { return 0 }

func (noCompactor) Compact(context.Context, agent.CompactInput) (agent.CompactResult, error) {
	return agent.CompactResult{}, nil
}

func TestCompactionReachesEachDriverStart(t *testing.T) {
	f := newFixture(t, host.Compaction(noCompactor{}))

	f.create(t, host.Config{ID: "s1"})

	assert.Equal(t, noCompactor{}, f.lastConfig(t).Compaction)
}
