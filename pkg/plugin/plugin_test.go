package plugin_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/plugin"
	"github.com/sonnes/gopi/pkg/session"
	"github.com/sonnes/gopi/pkg/tool"
)

// fixed is a plugin that returns parts, or err.
type fixed struct {
	name  string
	parts plugin.Parts
	err   error
}

func (p fixed) Name() string { return p.name }

func (p fixed) Bind(context.Context, plugin.Session) (plugin.Parts, error) {
	return p.parts, p.err
}

// section returns a function with one section.
func section(name string) agent.SystemFunc {
	return func(context.Context) ([]ai.Section, error) {
		return []ai.Section{{Name: name, Text: name}}, nil
	}
}

func TestBindMergesThePartsInOrder(t *testing.T) {
	ctx := context.Background()
	one := tool.Func("one", nil)
	two := tool.Func("two", nil)
	after := agent.AfterRun(func(context.Context, agent.State, agent.Run) error { return nil })
	stop := agent.BeforeStop(func(context.Context, agent.State) ([]session.Entry, error) { return nil, nil })
	a := fixed{name: "a", parts: plugin.Parts{
		Sections: section("a"),
		Dirs:     []string{"/a"},
		Allow:    []string{"Edit(//a/**)"},
		Deny:     []string{"Bash(rm *)"},
		Tools:    []tool.Tool{one},
		Hooks:    []agent.Hook{after},
	}}
	empty := fixed{name: "empty"}
	b := fixed{name: "b", parts: plugin.Parts{
		Sections:       section("b"),
		Dirs:           []string{"/b"},
		Allow:          []string{"Edit(//b/**)"},
		Tools:          []tool.Tool{two},
		Hooks:          []agent.Hook{stop},
		NoNativeMemory: true,
	}}

	parts, err := plugin.Bind(ctx, plugin.Session{ID: "s1"}, a, empty, b)
	require.NoError(t, err)

	assert.Equal(t, []string{"/a", "/b"}, parts.Dirs)
	assert.Equal(t, []string{"Edit(//a/**)", "Edit(//b/**)"}, parts.Allow)
	assert.Equal(t, []string{"Bash(rm *)"}, parts.Deny)
	require.Len(t, parts.Tools, 2)
	assert.Equal(t, "one", parts.Tools[0].Info().Name)
	assert.Equal(t, "two", parts.Tools[1].Info().Name)
	require.Len(t, parts.Hooks, 2)
	assert.Equal(t, []agent.Point{agent.PointAfterRun}, agent.Points(parts.Hooks[0]))
	assert.Equal(t, []agent.Point{agent.PointBeforeStop}, agent.Points(parts.Hooks[1]))
	assert.True(t, parts.NoNativeMemory)
	require.NotNil(t, parts.Sections)
	got, err := parts.Sections(ctx)
	require.NoError(t, err)
	assert.Equal(t, []ai.Section{{Name: "a", Text: "a"}, {Name: "b", Text: "b"}}, got)
}

func TestBindWithNoPartsHasNoSections(t *testing.T) {
	parts, err := plugin.Bind(context.Background(), plugin.Session{}, fixed{name: "empty"})
	require.NoError(t, err)
	assert.Nil(t, parts.Sections)
	assert.False(t, parts.NoNativeMemory)
}

func TestBindSectionsFail(t *testing.T) {
	boom := errors.New("boom")
	bad := fixed{name: "bad", parts: plugin.Parts{
		Sections: func(context.Context) ([]ai.Section, error) { return nil, boom },
	}}
	parts, err := plugin.Bind(context.Background(), plugin.Session{}, fixed{name: "a", parts: plugin.Parts{Sections: section("a")}}, bad)
	require.NoError(t, err)

	_, err = parts.Sections(context.Background())
	assert.ErrorIs(t, err, boom)
	assert.ErrorContains(t, err, `plugin "bad"`)
}

// mixed is a hook at a host point and a point of the loop.
type mixed struct{ agent.BaseHook }

func (mixed) AfterRun(context.Context, agent.State, agent.Run) error { return nil }

func (mixed) BeforeStop(context.Context, agent.State) ([]session.Entry, error) { return nil, nil }

func TestBindFails(t *testing.T) {
	tests := []struct {
		name    string
		plugin  plugin.Plugin
		errText string
	}{
		{
			name:    "an error of the plugin",
			plugin:  fixed{name: "broken", err: errors.New("no folder")},
			errText: `plugin "broken": no folder`,
		},
		{
			name: "a hook at a host point and a loop point",
			plugin: fixed{name: "mixed", parts: plugin.Parts{
				Hooks: []agent.Hook{mixed{}},
			}},
			errText: `plugin "mixed": agent: hook 1 (plugin_test.mixed) uses a host point and a loop point`,
		},
		{
			name: "a hook with no point",
			plugin: fixed{name: "typo", parts: plugin.Parts{
				Hooks: []agent.Hook{agent.BaseHook{}},
			}},
			errText: `plugin "typo": agent: hook 1 (agent.BaseHook) implements no point`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := plugin.Bind(context.Background(), plugin.Session{}, fixed{name: "ok"}, tt.plugin)
			require.EqualError(t, err, tt.errText)
		})
	}
}

// people is a stateless plugin that reads the people of a resumed
// session from the state of the bind.
type people struct{ seen *[]string }

func (people) Name() string { return "people" }

func (p people) Bind(_ context.Context, s plugin.Session) (plugin.Parts, error) {
	for id := range s.State.Seen().Users {
		*p.seen = append(*p.seen, id)
	}
	return plugin.Parts{}, nil
}

func TestBindGivesTheStateOfTheSession(t *testing.T) {
	ctx := t.Context()
	log := session.New()
	_, err := log.Append(ctx, session.Text("hi", session.By(session.User("ravi", "Ravi"))))
	require.NoError(t, err)

	var seen []string
	s := plugin.Session{
		ID:    "s1",
		Dir:   t.TempDir(),
		Agent: session.AgentActor("main", "main"),
		State: agent.NewState(log),
	}
	_, err = plugin.Bind(ctx, s, people{seen: &seen})
	require.NoError(t, err)

	assert.Equal(t, []string{"ravi"}, seen)
}

func TestJoinSections(t *testing.T) {
	tests := []struct {
		name  string
		first agent.SystemFunc
		more  agent.SystemFunc
		want  []string
	}{
		{
			name: "neither",
		},
		{
			name:  "first only",
			first: section("a"),
			want:  []string{"a"},
		},
		{
			name: "more only",
			more: section("b"),
			want: []string{"b"},
		},
		{
			name:  "both, first then more",
			first: section("a"),
			more:  section("b"),
			want:  []string{"a", "b"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fn := plugin.JoinSections(tt.first, tt.more)
			if tt.want == nil {
				assert.Nil(t, fn)
				return
			}
			got, err := fn(context.Background())
			require.NoError(t, err)
			var names []string
			for _, s := range got {
				names = append(names, s.Name)
			}
			assert.Equal(t, tt.want, names)
		})
	}
}
