package resolve_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/internal/resolve"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/session"
)

// runtime is a [resolve.SubagentRuntime] that runs the models of
// models. It gives each skill the folder of folder and the skill name.
type runtime struct {
	models    []string
	skillTool bool
	folder    string
}

func (r runtime) CanRun(model string) bool { return slices.Contains(r.models, model) }

func (r runtime) SkillTool() bool { return r.skillTool }

func (r runtime) SkillFolder(_ def.Set, s def.Skill) (string, error) {
	if r.folder == "" {
		return "", nil
	}
	return r.folder + "/" + s.Name, nil
}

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
	if cfg.Dir == "" {
		cfg.Dir = t.TempDir()
	}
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

func TestThePlanKeepsTheSourceOfTheCaller(t *testing.T) {
	src := def.Set{Skills: []def.Skill{{Name: "lint", Description: "Lint."}}}
	cfg := agent.Config{
		Defs: src,
		Dir:  t.TempDir(),
	}

	p, err := resolve.Agent(t.Context(), cfg, runtime{})

	require.NoError(t, err)
	assert.Equal(t, src, p.Config.Defs, "the config keeps the source, so a driver can load it again")
	assert.Equal(t, src.Skills, p.Set.Skills)
}

func TestAnEffortOffInAFileIsNoEffort(t *testing.T) {
	set := def.Set{Agents: []def.Agent{
		{Name: "main", Effort: "off"},
		{Name: "sub", Effort: "off"},
	}}
	p := planOf(t, agent.Config{Agent: "main", Effort: ai.ThinkingLow}, set, runtime{})
	assert.Equal(t, ai.ThinkingLow, p.Config.Effort)
	sub, ok := p.Set.Agent("sub")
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
		{name: "an unknown file mode keeps the config", config: permission.AcceptEdits, file: "plan", want: permission.AcceptEdits},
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
		{name: "effort", file: def.Agent{Name: "a", Effort: "huge"}},
		{name: "skill", file: def.Agent{Name: "a", Skills: []string{"typo"}}},
		{name: "disallowed rule", file: def.Agent{Name: "a", DisallowedTools: []string{"Bash(git push"}}},
	}
	for _, tt := range tests {
		set := def.Set{Agents: []def.Agent{tt.file}}
		t.Run(tt.name+" of a main agent", func(t *testing.T) {
			cfg := agent.Config{
				Agent: "a",
				Defs:  set,
				Dir:   t.TempDir(),
			}
			_, err := resolve.Agent(context.Background(), cfg, runtime{})
			assert.Error(t, err)
		})
		t.Run(tt.name+" of a subagent", func(t *testing.T) {
			p := planOf(t, agent.Config{}, set, runtime{})
			_, err := resolve.Subagent(p, "a", runtime{})
			assert.Error(t, err)
		})
	}
}

func TestAnUnknownNameHoldsTheErrorsOfTheSet(t *testing.T) {
	bad := &def.FileError{Path: "agents/bad.md", Err: errors.New("no name")}
	set := def.Set{Errors: []error{bad}}
	tests := []struct {
		name string
		cfg  agent.Config
	}{
		{name: "agent file", cfg: agent.Config{Agent: "typo"}},
		{name: "preloaded skill", cfg: agent.Config{Skills: []string{"typo"}}},
	}
	check := func(t *testing.T, err error) {
		t.Helper()
		require.Error(t, err)
		got, ok := errors.AsType[*def.FileError](err)
		require.True(t, ok, "the error holds the errors of the set")
		assert.Equal(t, bad.Path, got.Path)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := tt.cfg
			cfg.Defs = set
			cfg.Dir = t.TempDir()
			_, err := resolve.Agent(context.Background(), cfg, runtime{})
			check(t, err)
		})
	}
	t.Run("subagent", func(t *testing.T) {
		p := planOf(t, agent.Config{}, set, runtime{})
		_, err := resolve.Subagent(p, "typo", runtime{})
		check(t, err)
	})
}

func TestAgentReadsTheProjectOfDir(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".claude/agents/reviewer.md"), "---\nname: reviewer\ndescription: Review.\n---\nRead the diff.\n")
	writeFile(t, filepath.Join(dir, ".claude/skills/lint/SKILL.md"), "---\ndescription: Lint.\n---\nRun the linter.\n")
	defs := def.Set{Skills: []def.Skill{{Name: "deploy", Body: "Ship it."}}}

	cfg := agent.Config{
		Agent:  "reviewer",
		Skills: []string{"deploy", "lint"},
		Defs:   defs,
		Dir:    dir,
	}
	p, err := resolve.Agent(context.Background(), cfg, runtime{})
	require.NoError(t, err)

	want := []ai.Section{
		{Name: resolve.AgentSection, Text: "Read the diff."},
		{Name: "skill:deploy", Text: resolve.SkillText(defs.Skills[0], "")},
		{Name: "skill:lint", Text: "## Skill: lint\n\nRun the linter."},
	}
	assert.Equal(t, want, sectionsOf(t, p))
	var skills []string
	for _, s := range p.Set.Skills {
		skills = append(skills, s.Name)
	}
	assert.Equal(t, []string{"deploy", "lint"}, skills, "the plan holds the whole set")
}

// writeFile writes text to path, with its folders.
func writeFile(t *testing.T, path, text string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o644))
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

func TestASubagentWritesAsItsAgentFile(t *testing.T) {
	set := def.Set{Agents: []def.Agent{{Name: "sub"}}}
	parent := agent.Config{Actor: session.AgentActor("main-1", "Main")}
	p := planOf(t, parent, set, runtime{})

	child, err := resolve.Subagent(p, "sub", runtime{})
	require.NoError(t, err)

	assert.Zero(t, child.Config.Actor, "a subagent does not write as its parent")
	assert.Equal(t, session.AgentActor("sub", "sub"), child.Config.EntryActor())
}

func TestAllowSkillsLimitsTheSkills(t *testing.T) {
	set := def.Set{
		Agents: []def.Agent{
			{Name: "a", Prompt: "You deploy.", Skills: []string{"lint", "deploy"}},
			{Name: "sub", Prompt: "You lint.", Skills: []string{"lint", "deploy"}},
		},
		Skills: []def.Skill{
			{Name: "lint", Body: "Run the linter."},
			{Name: "deploy", Body: "Ship it."},
		},
	}
	tests := []struct {
		name       string
		allow      []string
		wantSkills []string
		wantLoaded []string
	}{
		{
			name:       "no limit keeps each skill",
			allow:      nil,
			wantSkills: []string{"lint", "deploy"},
			wantLoaded: []string{"lint", "deploy"},
		},
		{
			name:       "a limit keeps the named skills",
			allow:      []string{"deploy", "nope"},
			wantSkills: []string{"deploy"},
			wantLoaded: []string{"deploy"},
		},
		{
			name:       "an empty limit keeps no skill",
			allow:      []string{},
			wantSkills: []string{},
			wantLoaded: []string{},
		},
	}
	names := func(skills []def.Skill) []string {
		out := []string{}
		for _, s := range skills {
			out = append(out, s.Name)
		}
		return out
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := agent.Config{
				Agent:       "a",
				Skills:      []string{"lint"},
				AllowSkills: tt.allow,
			}
			p := planOf(t, cfg, set, withSkills)
			assert.Equal(t, tt.wantLoaded, names(p.Set.Skills))
			assert.Equal(t, tt.wantSkills, p.Config.Skills, "a preload of a removed skill goes")

			child, err := resolve.Subagent(p, "sub", withSkills)
			require.NoError(t, err)
			assert.Equal(t, tt.wantLoaded, names(child.Set.Skills), "a subagent keeps the limit")
			assert.Equal(t, tt.wantSkills, child.Config.Skills)
		})
	}
}

func TestAnEmptyLimitGivesNoSkillRules(t *testing.T) {
	set := def.Set{Skills: []def.Skill{{Name: "deploy", Body: "Ship it."}}}
	p := planOf(t, agent.Config{AllowSkills: []string{}}, set, withSkills)
	assert.Empty(t, sectionsOf(t, p))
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
		assert.True(t, resolve.Removed(cfg.Deny, "web_fetch"), "an entry with no content removes the tool")
		assert.False(t, resolve.Removed(cfg.Deny, "bash"), "an entry with content is a Deny rule")
	}
	t.Run("main agent", func(t *testing.T) {
		p := planOf(t, agent.Config{Agent: "a", Deny: []string{"read_file"}}, set, runtime{})
		check(t, p.Config)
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
	cfg := agent.Config{
		Agent: "a",
		Defs:  src,
		Dir:   t.TempDir(),
	}
	p, err := resolve.Agent(context.Background(), cfg, withSkills)
	require.NoError(t, err)
	sectionsOf(t, p)
	assert.Equal(t, 1, src.loads)
}

func TestTheErrorOfTheDefinitions(t *testing.T) {
	boom := errors.New("boom")
	cfg := agent.Config{
		Defs: failing{boom},
		Dir:  t.TempDir(),
	}
	_, err := resolve.Agent(context.Background(), cfg, runtime{})
	assert.ErrorIs(t, err, boom)
}

type failing struct{ err error }

func (f failing) Load(context.Context) (def.Set, error) { return def.Set{}, f.err }

func TestSkillTextListsTheSupportFiles(t *testing.T) {
	files := fstest.MapFS{
		"SKILL.md":       {Data: []byte("---\n---\n")},
		"scripts/run.sh": {Data: []byte("echo\n")},
		"notes.md":       {Data: []byte("notes\n")},
	}
	tests := []struct {
		name   string
		files  fstest.MapFS
		folder string
		want   string
	}{
		{
			name: "no files",
			want: "## Skill: deploy\n\nShip it.",
		},
		{
			name: "only SKILL.md",
			files: fstest.MapFS{
				"SKILL.md": {Data: []byte("---\n---\n")},
			},
			folder: "/defs/deploy",
			want:   "## Skill: deploy\n\nShip it.",
		},
		{
			name:   "support files in a folder",
			files:  files,
			folder: "/defs/deploy",
			want:   "## Skill: deploy\n\nShip it.\n\nSupport files of this skill, in the folder /defs/deploy:\n\n- notes.md\n- scripts/run.sh",
		},
		{
			name:  "support files with no folder",
			files: files,
			want:  "## Skill: deploy\n\nShip it.\n\nSupport files of this skill, relative to its folder:\n\n- notes.md\n- scripts/run.sh",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := def.Skill{Name: "deploy", Body: "Ship it.", Files: tt.files}

			assert.Equal(t, tt.want, resolve.SkillText(s, tt.folder))
		})
	}
}

func TestAPreloadedSkillNamesTheFolderOfTheRuntime(t *testing.T) {
	s := def.Skill{
		Name:  "deploy",
		Body:  "Ship it.",
		Files: fstest.MapFS{"run.sh": {Data: []byte("echo\n")}},
	}
	rt := runtime{folder: "/defs"}

	p := planOf(t, agent.Config{Skills: []string{"deploy"}}, def.Set{Skills: []def.Skill{s}}, rt)

	want := []ai.Section{{Name: "skill:deploy", Text: resolve.SkillText(s, "/defs/deploy")}}
	assert.Equal(t, want, sectionsOf(t, p))
}

func TestASubagentGetsNoAgents(t *testing.T) {
	set := def.Set{Agents: []def.Agent{{Name: "a"}, {Name: "b"}}}
	p := planOf(t, agent.Config{}, set, runtime{})

	child, err := resolve.Subagent(p, "a", runtime{})
	require.NoError(t, err)

	assert.Empty(t, child.Set.Agents)
	assert.Len(t, p.Set.Agents, 2, "the plan of the parent keeps its agents")
}

func TestASkillNameTwiceGivesOneSection(t *testing.T) {
	set := def.Set{
		Agents: []def.Agent{{Name: "a", Skills: []string{"lint", "lint"}}},
		Skills: []def.Skill{{Name: "lint", Body: "Run the linter.", DisableModelInvocation: true}},
	}
	want := []ai.Section{{Name: "skill:lint", Text: "## Skill: lint\n\nRun the linter."}}

	p := planOf(t, agent.Config{Agent: "a", Skills: []string{"lint"}}, set, runtime{})
	assert.Equal(t, []string{"lint"}, p.Config.Skills)
	assert.Equal(t, want, sectionsOf(t, p))

	child, err := resolve.Subagent(p, "a", runtime{})
	require.NoError(t, err)
	assert.Equal(t, []string{"lint"}, child.Config.Skills)
	assert.Equal(t, want, sectionsOf(t, child))
}
