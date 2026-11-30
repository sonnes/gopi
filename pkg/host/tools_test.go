package host_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/catalog"
	"github.com/sonnes/gopi/pkg/harness"
	"github.com/sonnes/gopi/pkg/host"
	"github.com/sonnes/gopi/pkg/tool"
)

func TestTheHostGivesItsToolListToTheDriver(t *testing.T) {
	f := newFixture(t)

	f.create(t, host.Config{ToolNames: []string{"Read"}})

	config := f.lastConfig(t)
	assert.Equal(t, fixtureTools, config.Tools, "the driver gets the full list")
	assert.Equal(t, []string{"Read"}, config.ToolNames, "the config picks a subset")
}

func TestCreateFailsOnANameOutsideTheToolList(t *testing.T) {
	f := newFixture(t)

	_, err := f.h.Create(context.Background(), host.Config{
		ID:        "s1",
		Model:     "fake/m",
		ToolNames: []string{"Read", "lookup2"},
	})

	require.ErrorIs(t, err, tool.ErrUnknownTool)
	assert.ErrorIs(t, err, host.ErrInvalid)
	_, ok := f.h.Get("s1")
	assert.False(t, ok, "the host keeps no session")
}

func TestUpdateFailsOnANameOutsideTheToolList(t *testing.T) {
	f := newFixture(t)
	f.create(t, host.Config{ID: "s1"})

	_, err := f.h.Update(context.Background(), "s1", func(c *host.Config) {
		c.ToolNames = []string{"lookup2"}
	})

	assert.ErrorIs(t, err, tool.ErrUnknownTool)
	assert.ErrorIs(t, err, host.ErrInvalid)
}

func TestTheHarnessFailsOnANameOutsideTheToolList(t *testing.T) {
	cat := catalog.New()
	cat.RegisterTextProvider("fake", &fakeModel{}, ai.Model{ID: "m"})
	cat.DefaultDriver(harness.New(harness.Catalog(cat)))
	h, err := host.Open(context.Background(), cat, host.Tools(tool.Func("lookup", nil)))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, h.Close()) })

	_, err = h.Create(context.Background(), host.Config{
		Model:     "fake/m",
		Dir:       t.TempDir(),
		ToolNames: []string{"lookup2"},
	})

	assert.ErrorIs(t, err, tool.ErrUnknownTool)
}

func TestOpenNeedsAToolList(t *testing.T) {
	cat := catalog.New()

	_, err := host.Open(context.Background(), cat)

	assert.ErrorIs(t, err, host.ErrInvalid)
	assert.ErrorContains(t, err, "host.Tools")
}

func TestAnEmptyToolListGivesNoTool(t *testing.T) {
	f := newFixture(t)
	h, err := host.Open(context.Background(), f.cat, host.Tools())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, h.Close()) })

	_, err = h.Create(context.Background(), host.Config{Model: "fake/m"})
	require.NoError(t, err)

	assert.Empty(t, f.lastConfig(t).Tools)
}
