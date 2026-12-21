package harness_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/harness"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/plugin"
	"github.com/sonnes/gopi/pkg/session"
	"github.com/sonnes/gopi/pkg/tool"
)

// fakePlugin is a plugin that returns parts, or err, and records each
// session that it binds to.
type fakePlugin struct {
	parts    plugin.Parts
	err      error
	sessions *[]plugin.Session
}

func (fakePlugin) Name() string { return "fake" }

func (p fakePlugin) Bind(_ context.Context, s plugin.Session) (plugin.Parts, error) {
	if p.sessions != nil {
		*p.sessions = append(*p.sessions, s)
	}
	return p.parts, p.err
}

var ravi = session.User("ravi", "Ravi")

func TestPluginsAddTheirPartsToNew(t *testing.T) {
	ctx := context.Background()
	p := &script{responses: []ai.Message{reply("hi")}}
	var sessions []plugin.Session
	var runs []agent.Run
	scope := agent.BeforeInput(func(context.Context, agent.State, agent.Input) ([]session.Entry, error) {
		return []session.Entry{session.Text("scope", session.By(session.SystemActor("fake")))}, nil
	})
	after := agent.AfterRun(func(_ context.Context, _ agent.State, r agent.Run) error {
		runs = append(runs, r)
		return nil
	})
	fake := fakePlugin{
		sessions: &sessions,
		parts: plugin.Parts{
			Sections: func(context.Context) ([]ai.Section, error) {
				return []ai.Section{{Name: "memory", Text: "Remember this."}}, nil
			},
			Tools: []tool.Tool{echo},
			Hooks: []agent.Hook{scope, after},
		},
	}
	h := harness.New(with(base(p), harness.Plugins(fake))...)
	c := config(t)
	c.Agent = ""
	c.Actor = session.AgentActor("main", "Main")
	c.Sections = func(context.Context) ([]ai.Section, error) {
		return []ai.Section{{Name: "custom", Text: "custom"}}, nil
	}

	a, err := h.New(ctx, c)
	require.NoError(t, err)
	_, err = a.Run(ctx, session.Text("hello", session.By(ravi))).Wait()
	require.NoError(t, err)

	require.Len(t, sessions, 1)
	assert.Equal(t, "", sessions[0].ID, "an unsaved session has no ID")
	assert.Equal(t, c.Dir, sessions[0].Dir)
	assert.Equal(t, c.Actor, sessions[0].Agent)
	assert.Empty(t, sessions[0].State.Messages(), "a new session has the zero state")

	var names []string
	for _, s := range a.State().Sections() {
		names = append(names, s.Name)
	}
	assert.Equal(t, []string{"custom", "memory"}, names, "the sections of the plugins go last")
	assert.Contains(t, toolNames(a), "echo")
	assert.Equal(t, []string{"scope", "hello", "hi"}, texts(a.State().Messages()))
	assert.Equal(t, []agent.Run{{Actor: ravi}}, runs)
}

// texts returns the text of each message of msgs that is not a system
// message.
func texts(msgs []ai.Message) []string {
	var out []string
	for _, m := range msgs {
		if m.Role != ai.RoleSystem {
			out = append(out, m.Text())
		}
	}
	return out
}

func TestPluginsSeeTheStateOfAResumedSession(t *testing.T) {
	ctx := context.Background()
	store := session.NewMemoryStore()
	p := &script{responses: []ai.Message{reply("hi")}}
	var sessions []plugin.Session
	h := harness.New(with(base(p), harness.Plugins(fakePlugin{sessions: &sessions}))...)
	c := config(t)
	c.Store = store

	a := start(t, h, c)
	_, err := a.Run(ctx, session.Text("hello", session.By(ravi))).Wait()
	require.NoError(t, err)
	start(t, h, c)

	require.Len(t, sessions, 2)
	assert.Equal(t, "s1", sessions[1].ID)
	assert.False(t, sessions[0].State.Seen().HasUser("ravi"), "a new session has no people")
	assert.True(t, sessions[1].State.Seen().HasUser("ravi"), "the state of the bind has the people of the log")
}

func TestPluginsAddRulesAndDirs(t *testing.T) {
	t.Run("an Allow rule", func(t *testing.T) {
		allow := fakePlugin{parts: plugin.Parts{Allow: []string{"echo"}}}
		m := callEcho(t, agent.Config{}, harness.Plugins(allow))
		assert.False(t, m.IsError, m.Text())
	})
	t.Run("a Deny rule", func(t *testing.T) {
		deny := fakePlugin{parts: plugin.Parts{Deny: []string{"echo"}}}
		m := callEcho(t, agent.Config{Mode: permission.Bypass}, harness.Plugins(deny))
		assert.True(t, m.IsError, m.Text())
	})
	t.Run("a folder", func(t *testing.T) {
		extra := t.TempDir()
		dirs := fakePlugin{parts: plugin.Parts{Dirs: []string{extra}}}
		m := readIn(t, filepath.Join(extra, "a.txt"), agent.Config{Dir: t.TempDir()}, harness.Plugins(dirs))
		assert.False(t, m.IsError, m.Text())
	})
}

func TestAPluginErrorFailsTheStart(t *testing.T) {
	broken := fakePlugin{err: errors.New("no folder")}
	h := harness.New(with(base(&script{}), harness.Plugins(broken))...)

	_, err := h.Start(context.Background(), config(t))

	require.Error(t, err)
	assert.ErrorContains(t, err, `plugin "fake": no folder`)
}

// A subagent works for its parent, not for a person, so the plugins do
// not bind to it, and the host points of the parent do not run in it.
func TestPluginsBindOnlyToTheAgentOfTheCall(t *testing.T) {
	p := &script{responses: []ai.Message{
		callTool("c1", "agent", `{"agent":"reviewer","prompt":"Review auth.go"}`),
		reply("2 problems"),
		reply("done"),
	}}
	var sessions []plugin.Session
	var runs []agent.Run
	after := agent.AfterRun(func(_ context.Context, _ agent.State, r agent.Run) error {
		runs = append(runs, r)
		return nil
	})
	fake := fakePlugin{
		sessions: &sessions,
		parts:    plugin.Parts{Hooks: []agent.Hook{after}},
	}
	h := harness.New(with(base(p), agentTool, harness.Plugins(fake))...)
	c := agentConfig(t, session.NewMemoryStore(), reviewer)

	a := start(t, h, c)
	_, err := a.Run(context.Background(), session.Text("fix it", session.By(ravi))).Wait()
	require.NoError(t, err)

	assert.Contains(t, toolResult(t, a).Text(), "2 problems")
	assert.Len(t, sessions, 1, "the subagent binds no plugin")
	assert.Equal(t, []agent.Run{{Actor: ravi}}, runs, "AfterRun runs for the parent only")
}
