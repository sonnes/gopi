package resolve_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/internal/resolve"
	"github.com/sonnes/gopi/pkg/permission"
)

// runtime is a [resolve.Runtime] that runs the models of models.
type runtime struct {
	models    []string
	skillTool bool
}

func (r runtime) CanRun(model string) bool { return slices.Contains(r.models, model) }

func (r runtime) SkillTool() bool { return r.skillTool }

// withSkills is a runtime with a skill tool.
var withSkills = runtime{skillTool: true}

// sectionsOf returns the sections that the config of p gives.
func sectionsOf(t *testing.T, p resolve.Plan) []ai.Section {
	t.Helper()
	if p.Config.Sections == nil {
		return nil
	}
	out, err := p.Config.Sections(context.Background())
	require.NoError(t, err)
	return out
}

// planOf returns the plan of cfg with the agents and skills of set.
func planOf(t *testing.T, cfg agent.Config, set def.Set, rt resolve.Runtime) resolve.Plan {
	t.Helper()
	cfg.Defs = set
	p, err := resolve.Agent(context.Background(), cfg, rt)
	require.NoError(t, err)
	return p
}

func TestAConfigFieldWinsAndTheFileFillsAnEmptyField(t *testing.T) {
	file := def.Agent{
		Name:     "reviewer",
		Effort:   "high",
		Tools:    []string{"read_file"},
		MaxTurns: 3,
	}
	tests := []struct {
		name      string
		cfg       agent.Config
		effort    ai.ThinkingLevel
		toolNames []string
	}{
		{
			name:      "the file fills each empty field",
			cfg:       agent.Config{Agent: "reviewer"},
			effort:    ai.ThinkingHigh,
			toolNames: []string{"read_file"},
		},
		{
			name: "the config wins",
			cfg: agent.Config{
				Agent:     "reviewer",
				Effort:    ai.ThinkingLow,
				ToolNames: []string{"bash"},
			},
			effort:    ai.ThinkingLow,
			toolNames: []string{"bash"},
		},
		{
			name: "empty tools of the config win",
			cfg: agent.Config{
				Agent:     "reviewer",
				ToolNames: []string{},
			},
			effort:    ai.ThinkingHigh,
			toolNames: []string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := planOf(t, tt.cfg, def.Set{Agents: []def.Agent{file}}, runtime{})
			assert.Equal(t, tt.effort, p.Config.Effort)
			assert.Equal(t, tt.toolNames, p.Config.ToolNames)
			assert.Equal(t, 3, p.MaxTurns)
		})
	}
}

func TestAnEffortOffInAFileIsNoEffort(t *testing.T) {
	set := def.Set{Agents: []def.Agent{
		{Name: "main", Effort: "off"},
		{Name: "sub", Effort: "off"},
	}}
	p := planOf(t, agent.Config{Agent: "main", Effort: ai.ThinkingLow}, set, runtime{})
	assert.Equal(t, ai.ThinkingLow, p.Config.Effort)
	sub, ok := p.Defs.Agent("sub")
	require.True(t, ok)
	assert.Empty(t, sub.Effort, "a CLI writes no effort off")
}

func TestTheModeIsTheStricterMode(t *testing.T) {
	tests := []struct {
		name   string
		config permission.Mode
		file   string
		want   permission.Mode
	}{
		{name: "no file mode keeps the config", config: permission.Bypass, want: permission.Bypass},
		{name: "no modes stay empty", want: ""},
		{name: "a stricter file wins", config: permission.Bypass, file: "acceptEdits", want: permission.AcceptEdits},
		{name: "a looser file loses", config: permission.Default, file: "bypassPermissions", want: permission.Default},
		{name: "an empty config is default", file: "bypassPermissions", want: permission.Default},
	}
	for _, tt := range tests {
		t.Run(tt.name+" for a main agent", func(t *testing.T) {
			set := def.Set{Agents: []def.Agent{{Name: "a", PermissionMode: tt.file}}}
			p := planOf(t, agent.Config{Agent: "a", Mode: tt.config}, set, runtime{})
			assert.Equal(t, tt.want, p.Config.Mode)
		})
		t.Run(tt.name+" for a subagent", func(t *testing.T) {
			set := def.Set{Agents: []def.Agent{{Name: "a", PermissionMode: tt.file}}}
			p := planOf(t, agent.Config{Mode: tt.config}, set, runtime{})
			child, err := resolve.Subagent(p, "a", runtime{})
			require.NoError(t, err)
			assert.Equal(t, tt.want, child.Config.Mode)
		})
	}
}

func TestAnUnknownValueInAFileIsAnError(t *testing.T) {
	tests := []struct {
		name string
		file def.Agent
	}{
		{name: "mode", file: def.Agent{Name: "a", PermissionMode: "yolo"}},
		{name: "effort", file: def.Agent{Name: "a", Effort: "huge"}},
		{name: "skill", file: def.Agent{Name: "a", Skills: []string{"typo"}}},
		{name: "disallowed rule", file: def.Agent{Name: "a", DisallowedTools: []string{"Bash(git push"}}},
	}
	for _, tt := range tests {
		set := def.Set{Agents: []def.Agent{tt.file}}
		t.Run(tt.name+" of a main agent", func(t *testing.T) {
			_, err := resolve.Agent(context.Background(), agent.Config{Agent: "a", Defs: set}, runtime{})
			assert.Error(t, err)
		})
		t.Run(tt.name+" of a subagent", func(t *testing.T) {
			p := planOf(t, agent.Config{}, set, runtime{})
			_, err := resolve.Subagent(p, "a", runtime{})
			assert.Error(t, err)
		})
	}
}

func TestAnUnknownName(t *testing.T) {
	tests := []struct {
		name string
		cfg  agent.Config
	}{
		{name: "agent file", cfg: agent.Config{Agent: "typo"}},
		{name: "preloaded skill", cfg: agent.Config{Skills: []string{"typo"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := resolve.Agent(context.Background(), tt.cfg, runtime{})
			assert.Error(t, err)
		})
	}
	t.Run("subagent", func(t *testing.T) {
		p := planOf(t, agent.Config{}, def.Set{}, runtime{})
		_, err := resolve.Subagent(p, "typo", runtime{})
		assert.Error(t, err)
	})
}

func TestTheSkillsOfTheFileGoAfterTheSkillsOfTheConfig(t *testing.T) {
	set := def.Set{
		Agents: []def.Agent{{Name: "a", Prompt: "You deploy.", Skills: []string{"lint"}}},
		Skills: []def.Skill{
			{Name: "lint", Body: "Run the linter.", DisableModelInvocation: true},
			{Name: "deploy", Body: "Ship it.", DisableModelInvocation: true},
		},
	}
	more := func(context.Context) ([]ai.Section, error) {
		return []ai.Section{{Name: "host", Text: "More."}}, nil
	}
	p := planOf(t, agent.Config{Agent: "a", Skills: []string{"deploy"}, Sections: more}, set, runtime{})
	assert.Equal(t, []string{"deploy", "lint"}, p.Config.Skills)
	assert.Equal(t, []ai.Section{
		{Name: resolve.AgentSection, Text: "You deploy."},
		{Name: "skill:deploy", Text: "## Skill: deploy\n\nShip it."},
		{Name: "skill:lint", Text: "## Skill: lint\n\nRun the linter."},
		{Name: "host", Text: "More."},
	}, sectionsOf(t, p))
}

func TestASubagentPreloadsOnlyTheSkillsOfItsFile(t *testing.T) {
	set := def.Set{
		Agents: []def.Agent{{Name: "sub", Prompt: "You lint.", Skills: []string{"lint"}}},
		Skills: []def.Skill{
			{Name: "lint", Body: "Run the linter.", DisableModelInvocation: true},
			{Name: "deploy", Body: "Ship it.", DisableModelInvocation: true},
		},
	}
	more := func(context.Context) ([]ai.Section, error) {
		return []ai.Section{{Name: "host", Text: "More."}}, nil
	}
	p := planOf(t, agent.Config{Skills: []string{"deploy"}, Sections: more}, set, runtime{})
	child, err := resolve.Subagent(p, "sub", runtime{})
	require.NoError(t, err)
	assert.Equal(t, []string{"lint"}, child.Config.Skills)
	assert.Equal(t, []ai.Section{
		{Name: resolve.AgentSection, Text: "You lint."},
		{Name: "skill:lint", Text: "## Skill: lint\n\nRun the linter."},
	}, sectionsOf(t, child), "a subagent gets no sections of its parent")
}

func TestTheSkillRules(t *testing.T) {
	callable := def.Skill{Name: "deploy", Body: "Ship it."}
	userOnly := def.Skill{Name: "deploy", Body: "Ship it.", DisableModelInvocation: true}
	tests := []struct {
		name  string
		cfg   agent.Config
		skill def.Skill
		rt    runtime
		want  bool
	}{
		{name: "a callable skill and a skill tool", skill: callable, rt: withSkills, want: true},
		{name: "no skill tool", skill: callable, rt: runtime{}},
		{name: "only user skills", skill: userOnly, rt: withSkills},
		{name: "tools without the skill tool", cfg: agent.Config{ToolNames: []string{"bash"}}, skill: callable, rt: withSkills},
		{name: "tools with the Claude name", cfg: agent.Config{ToolNames: []string{"Skill"}}, skill: callable, rt: withSkills, want: true},
		{name: "a Deny rule on the tool", cfg: agent.Config{Deny: []string{"Skill"}}, skill: callable, rt: withSkills},
		{name: "a Deny rule with content", cfg: agent.Config{Deny: []string{"skill(x)"}}, skill: callable, rt: withSkills, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := planOf(t, tt.cfg, def.Set{Skills: []def.Skill{tt.skill}}, tt.rt)
			var want []ai.Section
			if tt.want {
				want = []ai.Section{{Name: resolve.SkillRulesSection, Text: resolve.SkillRulesPrompt}}
			}
			assert.Equal(t, want, sectionsOf(t, p))
		})
	}
}

func TestDisallowedToolsHaveOneMeaning(t *testing.T) {
	file := def.Agent{Name: "a", DisallowedTools: []string{"WebFetch", "Bash(git push *)"}}
	set := def.Set{Agents: []def.Agent{file}}
	check := func(t *testing.T, cfg agent.Config) {
		t.Helper()
		assert.Equal(t, []string{"read_file", "WebFetch", "Bash(git push *)"}, cfg.Deny)
		assert.False(t, resolve.Keeps(cfg, "web_fetch"), "an entry with no content removes the tool")
		assert.True(t, resolve.Keeps(cfg, "bash"), "an entry with content is a Deny rule")
	}
	t.Run("main agent", func(t *testing.T) {
		p := planOf(t, agent.Config{Agent: "a", Deny: []string{"read_file"}}, set, runtime{})
		check(t, p.Config)
		assert.Equal(t, file.DisallowedTools, p.Disallowed, "a driver checks the rules of the file")
	})
	t.Run("subagent", func(t *testing.T) {
		p := planOf(t, agent.Config{Deny: []string{"read_file"}}, set, runtime{})
		child, err := resolve.Subagent(p, "a", runtime{})
		require.NoError(t, err)
		check(t, child.Config)
	})
}

func TestTheModelOfASubagent(t *testing.T) {
	tests := []struct {
		name  string
		model string
		want  string
	}{
		{name: "a model that the runtime runs", model: "p/small", want: "p/small"},
		{name: "a model that the runtime cannot run", model: "sonnet", want: "p/big"},
		{name: "inherit", model: "Inherit", want: "p/big"},
		{name: "no model", want: "p/big"},
	}
	rt := runtime{models: []string{"p/small", "Inherit"}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			set := def.Set{Agents: []def.Agent{{Name: "sub", Model: tt.model}}}
			p := planOf(t, agent.Config{Spec: "p/big"}, set, rt)
			child, err := resolve.Subagent(p, "sub", rt)
			require.NoError(t, err)
			assert.Equal(t, tt.want, child.Config.Spec)
		})
	}
}

func TestAccountModel(t *testing.T) {
	tests := []struct{ spec, model, want string }{
		{"claude-code/opus", "", ""},
		{"claude-code/opus", "inherit", ""},
		{"claude-code/opus", "sonnet", ""},
		{"claude-code/opus", "claude-code/sonnet", "sonnet"},
		{"codex/gpt-6", "claude-code/sonnet", ""},
		{"codex/gpt-6", "codex/gpt-7", "gpt-7"},
	}
	for _, tt := range tests {
		got := resolve.AccountModel(tt.spec, tt.model)

		assert.Equal(t, tt.want, got, "%s on %s", tt.model, tt.spec)
	}
}

func TestTheToolsOfASubagent(t *testing.T) {
	tests := []struct {
		name   string
		parent []string
		file   []string
		want   []string
	}{
		{name: "no lists keep each tool"},
		{name: "the parent list", parent: []string{"bash"}, want: []string{"bash"}},
		{name: "the file list", file: []string{"Read"}, want: []string{"Read"}},
		{name: "the file list that the parent has", parent: []string{"read_file"}, file: []string{"Read", "Bash"}, want: []string{"Read"}},
		{name: "no shared tool", parent: []string{"bash"}, file: []string{"Read"}, want: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			set := def.Set{Agents: []def.Agent{{Name: "sub", Tools: tt.file}}}
			p := planOf(t, agent.Config{ToolNames: tt.parent}, set, runtime{})
			child, err := resolve.Subagent(p, "sub", runtime{})
			require.NoError(t, err)
			assert.Equal(t, tt.want, child.Config.ToolNames)
		})
	}
}

func TestTheEffortOfASubagent(t *testing.T) {
	tests := []struct {
		name string
		file string
		want ai.ThinkingLevel
	}{
		{name: "the file sets one", file: "low", want: ai.ThinkingLow},
		{name: "the file sets none", want: ai.ThinkingHigh},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			set := def.Set{Agents: []def.Agent{{Name: "sub", Effort: tt.file}}}
			p := planOf(t, agent.Config{Effort: ai.ThinkingHigh}, set, runtime{})
			child, err := resolve.Subagent(p, "sub", runtime{})
			require.NoError(t, err)
			assert.Equal(t, tt.want, child.Config.Effort)
		})
	}
}

// countingSource counts the loads of a set.
type countingSource struct {
	set   def.Set
	loads int
}

func (s *countingSource) Load(ctx context.Context) (def.Set, error) {
	s.loads++
	return s.set.Load(ctx)
}

func TestAgentLoadsTheDefinitionsOnce(t *testing.T) {
	src := &countingSource{set: def.Set{
		Agents: []def.Agent{{Name: "a", Prompt: "Hi.", Skills: []string{"deploy"}}},
		Skills: []def.Skill{{Name: "deploy", Body: "Ship it."}},
	}}
	p, err := resolve.Agent(context.Background(), agent.Config{Agent: "a", Defs: src}, withSkills)
	require.NoError(t, err)
	_, err = p.Config.Defs.Load(context.Background())
	require.NoError(t, err)
	sectionsOf(t, p)
	assert.Equal(t, 1, src.loads)
}

func TestTheErrorOfTheDefinitions(t *testing.T) {
	boom := errors.New("boom")
	_, err := resolve.Agent(context.Background(), agent.Config{Defs: failing{boom}}, runtime{})
	assert.ErrorIs(t, err, boom)
}

type failing struct{ err error }

func (f failing) Load(context.Context) (def.Set, error) { return def.Set{}, f.err }
