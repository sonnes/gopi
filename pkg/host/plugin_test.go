package host_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/host"
	"github.com/sonnes/gopi/pkg/plugin"
	"github.com/sonnes/gopi/pkg/session"
	"github.com/sonnes/gopi/pkg/tool"
)

// notesPlugin gives each session a notes folder that the agent writes
// with no question, a read-only team folder, a section, a write tool,
// and a hook at each host point. It keeps no state of a session: its
// BeforeInput hook reads the state to add the notes of a person once,
// and again after a compaction. It records what it gets.
type notesPlugin struct {
	dir string
	// runErr, if set, is the error of each AfterRun hook.
	runErr error

	mu       sync.Mutex
	sessions []plugin.Session
	inputs   []agent.Input
	runs     []agent.Run
}

// teamRule is the Deny rule of the read-only folder of [notesPlugin].
const teamRule = "Edit(//srv/team/**)"

// notesHash is the hash of the notes of each person.
const notesHash = "h1"

func (p *notesPlugin) Name() string { return "notes" }

func (p *notesPlugin) Bind(_ context.Context, s plugin.Session) (plugin.Parts, error) {
	p.mu.Lock()
	p.sessions = append(p.sessions, s)
	p.mu.Unlock()
	write := tool.Func(tool.WriteFile, func(context.Context, ai.ToolCall) (ai.ToolResult, error) {
		return ai.ToolResult{Content: []ai.Content{ai.Text{Text: "written"}}}, nil
	})
	return plugin.Parts{
		Sections: func(context.Context) ([]ai.Section, error) {
			return []ai.Section{{Name: "notes", Text: "Keep notes in " + p.dir}}, nil
		},
		Dirs:  []string{p.dir},
		Allow: []string{"Edit(/" + p.dir + "/**)"},
		Deny:  []string{teamRule},
		Tools: []tool.Tool{write},
		Hooks: []agent.Hook{
			agent.BeforeInput(p.beforeInput),
			agent.AfterRun(p.afterRun),
		},
	}, nil
}

func (p *notesPlugin) beforeInput(_ context.Context, s agent.State, in agent.Input) ([]session.Entry, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.inputs = append(p.inputs, in)
	key := "notes/" + in.Actor.ID
	if !s.Seen().Needs(key, notesHash) {
		return nil, nil
	}
	notes := session.Text(
		"<notes person=\""+in.Actor.ID+"\"/>",
		session.By(session.SystemActor("notes")),
		session.WithTag(key, notesHash),
	)
	return []session.Entry{notes}, nil
}

func (p *notesPlugin) afterRun(_ context.Context, _ agent.State, r agent.Run) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.runs = append(p.runs, r)
	return p.runErr
}

func (p *notesPlugin) recorded() ([]plugin.Session, []agent.Input, []agent.Run) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sessions, p.inputs, p.runs
}

// sendBy sends text from the person to the session id, and waits for
// the end of the run.
func (f fixture) sendBy(t *testing.T, events <-chan host.Event, id string, person session.Actor, text string) host.Session {
	t.Helper()
	err := f.h.Send(context.Background(), id, host.Text(text, session.By(person)))
	require.NoError(t, err)
	return runEnd(t, events)
}

// writeCall returns a message that calls write_file with path.
func writeCall(id, path string) ai.Message {
	input, _ := json.Marshal(map[string]string{"path": path, "content": "x"})
	return callTool(id, tool.WriteFile, string(input))
}

// userEntries returns "<actor>: <text>" for each user message of the
// log of the session id.
func (f fixture) userEntries(t *testing.T, id string) []string {
	t.Helper()
	log, err := f.h.Log(context.Background(), id)
	require.NoError(t, err)
	var out []string
	for _, e := range log.Entries() {
		if e.Kind == "" && e.Message.Role == ai.RoleUser {
			out = append(out, e.Actor.ID+": "+e.Message.Text())
		}
	}
	return out
}

var (
	ravi = session.User("ravi", "Ravi")
	sam  = session.User("sam", "Sam")
)

func TestAPluginReachesTheDriverWithNoHostPoint(t *testing.T) {
	notes := &notesPlugin{dir: t.TempDir()}
	f := newFixture(t, host.Plugins(notes))
	dir := t.TempDir()
	f.create(t, host.Config{ID: "s1", Dir: dir, Agent: ""})

	c := f.lastConfig(t)

	assert.Contains(t, c.AddDirs, notes.dir)
	assert.Contains(t, c.Deny, teamRule)
	assert.Equal(t, tool.WriteFile, c.Tools[len(c.Tools)-1].Info().Name)
	assert.Empty(t, agent.HostHooks(c.Hooks), "the host keeps the host points, so no driver gets one")
	assert.Len(t, c.Hooks, 1, "the driver gets only the rules hook, which checks the Deny rule of the plugin")
	sections, err := c.Sections(context.Background())
	require.NoError(t, err)
	require.NotEmpty(t, sections)
	assert.Equal(t, "notes", sections[len(sections)-1].Name)
	sessions, _, _ := notes.recorded()
	require.Len(t, sessions, 1)
	assert.Equal(t, "s1", sessions[0].ID)
	assert.Equal(t, dir, sessions[0].Dir)
	assert.Zero(t, sessions[0].Agent)
	assert.Empty(t, sessions[0].State.Messages(), "a new session has no messages")
}

func TestAWriteInTheFolderOfAPluginAsksNoPerson(t *testing.T) {
	notes := &notesPlugin{dir: t.TempDir()}
	f := newFixture(t, host.Plugins(notes))
	f.driver.ask = true
	f.model.replies = []ai.Message{
		writeCall("call_1", filepath.Join(notes.dir, "a.md")),
		reply("done"),
	}
	f.create(t, host.Config{ID: "s1"})
	_, events := f.watch(t)

	f.send(t, "s1", "save a note")

	end := runEnd(t, events)
	assert.Equal(t, host.StopEndTurn, end.StopReason)
	assert.Equal(t, []string{"written"}, f.toolResults(t, "s1"))
}

func TestBeforeInputAddsTheNotesOfEachPersonOnce(t *testing.T) {
	notes := &notesPlugin{dir: t.TempDir()}
	f := newFixture(t, host.Plugins(notes), host.Compaction(summaryCompactor{}))
	f.create(t, host.Config{ID: "s1"})
	_, events := f.watch(t)

	f.sendBy(t, events, "s1", ravi, "fix the test")
	f.sendBy(t, events, "s1", ravi, "and the docs")
	f.sendBy(t, events, "s1", sam, "add a case")
	require.NoError(t, f.h.Compact(context.Background(), "s1", ""))
	runEnd(t, events)
	f.sendBy(t, events, "s1", ravi, "go on")

	_, inputs, runs := notes.recorded()
	var actors []string
	for _, in := range inputs {
		actors = append(actors, in.Actor.ID)
	}
	assert.Equal(t, []string{"ravi", "ravi", "sam", "ravi"}, actors)
	assert.Equal(t, []string{
		`notes: <notes person="ravi"/>`,
		"ravi: fix the test",
		"ravi: and the docs",
		`notes: <notes person="sam"/>`,
		"sam: add a case",
		`notes: <notes person="ravi"/>`,
		"ravi: go on",
	}, f.userEntries(t, "s1"), "a compaction makes the notes of a person go again")
	require.Len(t, runs, 5, "AfterRun runs once for each run, also a compaction")
	assert.Equal(t, ravi, runs[0].Actor)
	assert.Equal(t, sam, runs[2].Actor)
	assert.Zero(t, runs[3].Actor, "a compaction has no person")
}

func TestAfterRunErrorsGoToTheLog(t *testing.T) {
	notes := &notesPlugin{
		dir:    t.TempDir(),
		runErr: errors.New("no commit"),
	}
	f := newFixture(t, host.Plugins(notes))
	f.create(t, host.Config{ID: "s1"})
	_, events := f.watch(t)

	first := f.sendBy(t, events, "s1", ravi, "a")
	f.sendBy(t, events, "s1", ravi, "b")

	assert.Equal(t, host.StopEndTurn, first.StopReason, "an error of AfterRun does not fail the session")
	log, err := f.h.Log(context.Background(), "s1")
	require.NoError(t, err)
	var errs []agent.HookError
	for _, e := range log.Entries() {
		if e.Kind != agent.KindHookError {
			continue
		}
		var he agent.HookError
		require.NoError(t, json.Unmarshal(e.Data, &he))
		errs = append(errs, he)
	}
	assert.Equal(t, []agent.HookError{
		{Point: agent.PointAfterRun, Error: "no commit"},
		{Point: agent.PointAfterRun, Error: "no commit"},
	}, errs)
}

func TestAFailedStartRunsAfterRunAndKeepsNoNotes(t *testing.T) {
	ctx := context.Background()
	notes := &notesPlugin{dir: t.TempDir()}
	f := newFixture(t, host.Plugins(notes))
	f.create(t, host.Config{ID: "s1"})
	_, events := f.watch(t)
	_, err := f.h.Update(ctx, "s1", func(c *host.Config) { c.Effort = ai.ThinkingHigh })
	require.NoError(t, err)
	f.driver.setErr(errors.New("no agent"))

	failed := f.sendBy(t, events, "s1", ravi, "fix the test")
	f.driver.setErr(nil)
	f.sendBy(t, events, "s1", ravi, "fix the test")

	assert.Equal(t, host.StopError, failed.StopReason)
	_, inputs, runs := notes.recorded()
	assert.Len(t, inputs, 2)
	require.Len(t, runs, 2)
	assert.ErrorContains(t, runs[0].Err, "no agent", "AfterRun runs also for a failed start")
	assert.Equal(t, ravi, runs[0].Actor)
	assert.NoError(t, runs[1].Err)
	assert.Equal(t, []string{
		`notes: <notes person="ravi"/>`,
		"ravi: fix the test",
	}, f.userEntries(t, "s1"), "the dropped message keeps no notes, so the next one adds them")
}

func TestAPluginReadsThePeopleOfAResumedSession(t *testing.T) {
	notes := &notesPlugin{dir: t.TempDir()}
	f := newFixture(t, host.Plugins(notes))
	f.create(t, host.Config{ID: "s1"})
	_, events := f.watch(t)
	f.sendBy(t, events, "s1", ravi, "fix the test")

	require.NoError(t, f.h.Close())
	f.h = f.open(t, host.Plugins(notes))
	_, events = f.watch(t)
	f.sendBy(t, events, "s1", ravi, "go on")

	sessions, _, _ := notes.recorded()
	require.Len(t, sessions, 2)
	assert.False(t, sessions[0].State.Seen().HasUser("ravi"))
	assert.True(t, sessions[1].State.Seen().HasUser("ravi"), "the bind of a resumed session sees its people")
	assert.Equal(t, []string{
		`notes: <notes person="ravi"/>`,
		"ravi: fix the test",
		"ravi: go on",
	}, f.userEntries(t, "s1"), "a resumed session does not add the notes again")
}

func TestABindErrorFailsTheStart(t *testing.T) {
	f := newFixture(t, host.Plugins(brokenPlugin{}))

	_, err := f.h.Create(context.Background(), host.Config{ID: "s1", Model: "fake/m"})

	assert.ErrorContains(t, err, `plugin "broken": no folder`)
}

func TestAMixedHookOfAPluginFailsTheStart(t *testing.T) {
	f := newFixture(t, host.Plugins(mixedPlugin{}))

	_, err := f.h.Create(context.Background(), host.Config{ID: "s1", Model: "fake/m"})

	assert.ErrorContains(t, err, `plugin "mixed"`)
	assert.ErrorContains(t, err, "a host point and a loop point")
}

// mixedPlugin gives a hook at a host point and at a point of the loop.
type mixedPlugin struct{}

func (mixedPlugin) Name() string { return "mixed" }

func (mixedPlugin) Bind(context.Context, plugin.Session) (plugin.Parts, error) {
	return plugin.Parts{Hooks: []agent.Hook{mixedHook{}}}, nil
}

// mixedHook is a hook at AfterRun and at BeforeStop.
type mixedHook struct{ agent.BaseHook }

func (mixedHook) AfterRun(context.Context, agent.State, agent.Run) error { return nil }

func (mixedHook) BeforeStop(context.Context, agent.State) ([]session.Entry, error) {
	return nil, nil
}

// brokenPlugin fails each bind.
type brokenPlugin struct{}

func (brokenPlugin) Name() string { return "broken" }

func (brokenPlugin) Bind(context.Context, plugin.Session) (plugin.Parts, error) {
	return plugin.Parts{}, errors.New("no folder")
}
