package cliagent_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/internal/cliagent"
	"github.com/sonnes/gopi/pkg/agent/internal/defsdir"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/internal/resolve"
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
