package cliagent_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/internal/cliagent"
	"github.com/sonnes/gopi/pkg/agent/internal/defsdir"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/internal/resolve"
	"github.com/sonnes/gopi/pkg/session"
	"github.com/sonnes/gopi/pkg/tool"
)

// encoder writes each agent in the format of [def.FS].
type encoder struct{}

func (encoder) Name() string { return "test" }

func (encoder) SkillsDir() string { return "skills" }

func (encoder) Skill(s def.Skill) def.Skill { return s }

func (encoder) Files(set def.Set) (map[string]defsdir.File, error) {
	files := map[string]defsdir.File{}
	if err := defsdir.AddAgents(files, "agents", set.Agents); err != nil {
		return nil, err
	}
	return files, nil
}

// TestResolveChecksTheDenyRulesWithContent checks that a
// disallowedTools entry with content blocks the calls that it matches,
// in the hooks and in the approve function, and lets the other calls
// run. On Codex, only the approve function applies.
func TestResolveChecksTheDenyRulesWithContent(t *testing.T) {
	set := def.Set{Agents: []def.Agent{{
		Name:            "pusher",
		Description:     "Push the branch.",
		DisallowedTools: []string{"Bash(git push *)"},
	}}}
	allow := func(context.Context, agent.ApprovalRequest) (agent.Decision, error) {
		return agent.Decision{Allow: true}, nil
	}
	plan, err := cliagent.Resolve(t.Context(), "test", agent.Config{
		Dir:     t.TempDir(),
		Defs:    set,
		Agent:   "pusher",
		Approve: allow,
	}, encoder{})
	require.NoError(t, err)
	c := plan.Config
	state := func() agent.State { return agent.State{} }

	tests := []struct {
		command string
		denied  bool
	}{
		{command: "git push origin main", denied: true},
		{command: "git status"},
	}
	for _, tt := range tests {
		t.Run(tt.command, func(t *testing.T) {
			call := ai.ToolCall{
				ID:    "c1",
				Name:  tool.Bash,
				Input: []byte(`{"command":"` + tt.command + `"}`),
			}

			_, hookErr := agent.RunBeforeTool(t.Context(), c.Hooks, state, c.Approve, call)
			d, err := c.Approve(t.Context(), agent.ApprovalRequest{Call: call})
			require.NoError(t, err)

			if tt.denied {
				var deny *agent.DenyError
				assert.ErrorAs(t, hookErr, &deny, "the hook blocks the call")
				assert.False(t, d.Allow, "the approve function denies the call")
				return
			}
			assert.NoError(t, hookErr)
			assert.True(t, d.Allow)
		})
	}
}

// writeAgent writes the agent file reviewer with prompt in the .claude
// folder of dir.
func writeAgent(t *testing.T, dir, prompt string) {
	t.Helper()
	path := filepath.Join(dir, ".claude", "agents", "reviewer.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	text := "---\nname: reviewer\ndescription: Review.\n---\n" + prompt + "\n"
	require.NoError(t, os.WriteFile(path, []byte(text), 0o644))
}

func TestConfigsResolveAgainAtEachStart(t *testing.T) {
	dir := t.TempDir()
	writeAgent(t, dir, "First.")
	cfgs := cliagent.NewConfigs("test", agent.Config{
		Dir:   dir,
		Agent: "reviewer",
	}, encoder{}, func(p resolve.Plan) (resolve.Plan, error) { return p, nil })

	first, err := cfgs.Get(t.Context(), true)
	require.NoError(t, err)
	writeAgent(t, dir, "Second.")
	same, err := cfgs.Get(t.Context(), false)
	require.NoError(t, err)
	second, err := cfgs.Get(t.Context(), true)
	require.NoError(t, err)

	assert.Equal(t, "First.", agentPrompt(t, first))
	assert.Equal(t, "First.", agentPrompt(t, same), "a run on a running CLI keeps the config of its start")
	assert.Equal(t, "Second.", agentPrompt(t, second), "the next start reads the edit")
}

func TestConfigsFailAStartWithABadConfig(t *testing.T) {
	cfgs := cliagent.NewConfigs("test", agent.Config{
		Dir:   t.TempDir(),
		Agent: "missing",
	}, encoder{}, func(p resolve.Plan) (resolve.Plan, error) { return p, nil })

	_, err := cfgs.Get(t.Context(), true)

	assert.Error(t, err)
}

// agentPrompt returns the text of the section of the agent file of p.
func agentPrompt(t *testing.T, p resolve.Plan) string {
	t.Helper()
	sections, err := p.Config.Sections(t.Context())
	require.NoError(t, err)
	for _, s := range sections {
		if s.Name == resolve.AgentSection {
			return s.Text
		}
	}
	return ""
}

// countingSource counts its loads.
type countingSource struct {
	loads *int
}

func (s countingSource) Load(context.Context) (def.Set, error) {
	*s.loads++
	return def.Set{}, nil
}

func TestConfigsLoadOnceForTheFirstStart(t *testing.T) {
	loads := 0
	cfgs := cliagent.NewConfigs("test", agent.Config{
		Dir:  t.TempDir(),
		Defs: countingSource{loads: &loads},
	}, encoder{}, func(p resolve.Plan) (resolve.Plan, error) { return p, nil })

	require.NoError(t, cfgs.Load(t.Context()))
	_, err := cfgs.Get(t.Context(), true)
	require.NoError(t, err)
	assert.Equal(t, 1, loads, "the first start uses the load of Load")

	_, err = cfgs.Get(t.Context(), true)
	require.NoError(t, err)
	assert.Equal(t, 2, loads, "each later start loads again")
}

func TestMergeSkills(t *testing.T) {
	set := def.Set{Skills: []def.Skill{
		{Name: "lint", Description: "Lint.", Scope: def.RepoScope},
		{Name: "deploy", Description: "Deploy.", Scope: "team", DisableModelInvocation: true},
	}}
	cli := []agent.Skill{
		{Name: "lint", Description: "The CLI lint.", Scope: "repo"},
		{Name: "review", Description: "Review."},
		{Name: "review", Description: "Another review."},
	}

	got := cliagent.MergeSkills(set, cli, agent.ScopeClaude)

	assert.Equal(t, []agent.Skill{
		{Name: "lint", Description: "Lint.", Scope: def.RepoScope},
		{Name: "deploy", Description: "Deploy.", Scope: "team", UserOnly: true},
		{Name: "review", Description: "Review.", Scope: agent.ScopeClaude},
	}, got)
}

// lister returns a list function that gives skills and counts its
// calls in calls.
func lister(calls *int, skills ...agent.Skill) func() ([]agent.Skill, error) {
	return func() ([]agent.Skill, error) {
		*calls++
		return skills, nil
	}
}

func TestSkillCache(t *testing.T) {
	var c cliagent.SkillCache
	calls := 0
	key := cliagent.NewSkillKey("/work", "claude-1", nil)

	first, err := c.Get(t.Context(), key, lister(&calls, agent.Skill{Name: "lint"}))
	require.NoError(t, err)
	second, err := c.Get(t.Context(), key, lister(&calls, agent.Skill{Name: "other"}))
	require.NoError(t, err)

	assert.Equal(t, []agent.Skill{{Name: "lint"}}, first)
	assert.Equal(t, first, second, "a second call in the TTL gets the kept list")
	assert.Equal(t, 1, calls)
}

func TestSkillCache_KeysDiffer(t *testing.T) {
	var c cliagent.SkillCache
	calls := 0
	keys := []cliagent.SkillKey{
		cliagent.NewSkillKey("/work", "claude-1", nil),
		cliagent.NewSkillKey("/work", "claude-2", nil),
		cliagent.NewSkillKey("/other", "claude-1", nil),
		cliagent.NewSkillKey("/work", "claude-1", []string{"/extra"}),
		cliagent.NewSkillKey("/work", "claude-1", []string{"/extra", "/more"}),
	}

	for _, key := range keys {
		_, err := c.Get(t.Context(), key, lister(&calls))
		require.NoError(t, err)
	}

	assert.Equal(t, len(keys), calls, "another folder, set, or add-dir list has another key")
}

func TestSkillCache_KeepsNoError(t *testing.T) {
	var c cliagent.SkillCache
	key := cliagent.NewSkillKey("/work", "claude-1", nil)
	_, err := c.Get(t.Context(), key, func() ([]agent.Skill, error) {
		return nil, errors.New("no CLI")
	})
	require.Error(t, err)

	calls := 0
	_, err = c.Get(t.Context(), key, lister(&calls))

	require.NoError(t, err)
	assert.Equal(t, 1, calls, "a failed list is not kept")
}

func TestSkillCache_TwoCallsListOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c cliagent.SkillCache
		key := cliagent.NewSkillKey("/work", "claude-1", nil)
		release := make(chan struct{})
		calls := 0
		slow := func() ([]agent.Skill, error) {
			calls++
			<-release
			return []agent.Skill{{Name: "lint"}}, nil
		}

		var got [2][]agent.Skill
		var wg sync.WaitGroup
		wg.Go(func() {
			got[0], _ = c.Get(t.Context(), key, slow)
		})
		synctest.Wait()
		wg.Go(func() {
			got[1], _ = c.Get(t.Context(), key, slow)
		})
		synctest.Wait()
		close(release)
		wg.Wait()

		assert.Equal(t, 1, calls, "the second call waits for the list in progress")
		assert.Equal(t, got[0], got[1])
	})
}

func TestSkillCache_ANilCacheListsEachTime(t *testing.T) {
	var c *cliagent.SkillCache
	key := cliagent.NewSkillKey("/work", "claude-1", nil)
	calls := 0
	c.Put(key, []agent.Skill{{Name: "lint"}})

	_, err := c.Get(t.Context(), key, lister(&calls))
	require.NoError(t, err)
	_, err = c.Get(t.Context(), key, lister(&calls))
	require.NoError(t, err)

	assert.Equal(t, 2, calls)
}

func TestSkillCacheExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var c cliagent.SkillCache
		key := cliagent.NewSkillKey("/work", "claude-1", nil)
		c.Put(key, []agent.Skill{{Name: "lint"}})
		calls := 0

		time.Sleep(cliagent.SkillTTL - time.Second)
		_, err := c.Get(t.Context(), key, lister(&calls))
		require.NoError(t, err)
		assert.Equal(t, 0, calls)

		time.Sleep(2 * time.Second)
		_, err = c.Get(t.Context(), key, lister(&calls))
		require.NoError(t, err)
		assert.Equal(t, 1, calls)
	})
}

// A CLI agent writes its messages and its tool results as the actor of
// its config, and the input keeps the actor of the caller.
func TestOpenStampsTheActorOfTheConfig(t *testing.T) {
	ctx := t.Context()
	core, err := cliagent.Open(ctx, "cli", agent.Config{
		SessionID: "s1",
		Agent:     "reviewer",
	})
	require.NoError(t, err)

	var events []agent.Event
	em, err := core.Start(func(ev agent.Event) { events = append(events, ev) })
	require.NoError(t, err)
	ravi := session.User("ravi", "Ravi")
	require.NoError(t, em.Input(ctx, []session.Entry{session.Text("hi", session.By(ravi))}))
	call := ai.ToolCall{
		ID:    "c1",
		Name:  "echo",
		Input: []byte(`{}`),
	}
	require.NoError(t, em.End(ctx, ai.AssistantMessage(call)))
	em.ToolStart(call)
	_, err = em.Finish(ctx, ai.Usage{}, nil)
	require.NoError(t, err)

	reviewer := session.AgentActor("reviewer", "reviewer")
	var actors []session.Actor
	for _, e := range core.Log().Entries() {
		actors = append(actors, e.Actor)
	}
	assert.Equal(t, []session.Actor{ravi, reviewer, reviewer}, actors)

	var ends []session.Actor
	for _, ev := range events {
		if end, ok := ev.(agent.EventMessageEnd); ok {
			ends = append(ends, end.Actor)
		}
	}
	assert.Equal(t, actors, ends, "each message_end carries the actor of its entry")
	assert.True(t, core.State().Seen().HasUser("ravi"))
}
