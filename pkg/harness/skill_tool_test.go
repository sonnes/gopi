package harness_test

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/harness"
	"github.com/sonnes/gopi/pkg/internal/resolve"
)

var review = def.Skill{
	Name:        "review",
	Description: "Review a diff.",
	Body:        "Read the diff.",
}

// skillConfig returns the config of a test with the skills skills.
func skillConfig(t *testing.T, skills ...def.Skill) agent.Config {
	t.Helper()
	c := config(t)
	c.Defs = def.Set{Skills: skills}
	return c
}

// callSkill runs an agent whose model calls the skill tool once with
// input, and returns the tool result message.
func callSkill(t *testing.T, input string) ai.Message {
	t.Helper()
	p := &script{responses: []ai.Message{
		callTool("c1", "skill", input),
		reply("done"),
	}}
	a, err := harness.New(with(base(p), skillTool)...).New(context.Background(), skillConfig(t, deploy, review))
	require.NoError(t, err)
	run(t, a, "go")
	return toolResult(t, a)
}

func TestSkillToolSchemaListsTheSkills(t *testing.T) {
	asm := assemblyOf(t, with(base(&script{}), skillTool), skillConfig(t, deploy, review))
	require.Len(t, asm.Tools, 1)

	info := asm.Tools[0]
	assert.Equal(t, "skill", info.Name)
	assert.Equal(t, []any{"deploy", "review"}, info.InputSchema.Properties["name"].Enum)
	assert.Equal(t, []string{"name"}, info.InputSchema.Required)
}

func TestAllowSkillsLimitsTheSkillsOfTheAssembly(t *testing.T) {
	tests := []struct {
		name  string
		allow []string
		want  []any
	}{
		{name: "no limit", allow: nil, want: []any{"deploy", "review"}},
		{name: "a limit", allow: []string{"review", "nope"}, want: []any{"review"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := skillConfig(t, deploy, review)
			c.AllowSkills = tt.allow

			asm := assemblyOf(t, with(base(&script{}), skillTool), c)

			require.Len(t, asm.Tools, 1)
			assert.Equal(t, tt.want, asm.Tools[0].InputSchema.Properties["name"].Enum)
		})
	}
}

func TestAnEmptyLimitGivesNoSkillTool(t *testing.T) {
	c := skillConfig(t, deploy, review)
	c.AllowSkills = []string{}

	asm := assemblyOf(t, with(base(&script{}), skillTool), c)

	assert.Empty(t, asm.Tools)
	assert.Empty(t, asm.Skills)
}

func TestAnAssemblyWithNoSkillsHasNoSkillTool(t *testing.T) {
	asm := assemblyOf(t, with(base(&script{}), skillTool), config(t))

	assert.Empty(t, asm.Tools)
}

func TestSkillToolReturnsTheBody(t *testing.T) {
	m := callSkill(t, `{"name":"review"}`)

	assert.False(t, m.IsError)
	assert.Equal(t, resolve.SkillText(review, ""), m.Text())
}

func TestTheTextOfASkillOfAFolderNamesTheFolder(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, ".claude/skills/lint/SKILL.md", skillFile("Lint.", "Run run.sh."))
	writeFile(t, dir, ".claude/skills/lint/run.sh", "make lint\n")
	p := &script{responses: []ai.Message{
		callTool("c1", "skill", `{"name":"lint"}`),
		reply("done"),
	}}
	a, err := harness.New(with(base(p), skillTool)...).New(context.Background(), inDir(t, dir))
	require.NoError(t, err)
	run(t, a, "go")

	folder := filepath.Join(dir, ".claude", "skills", "lint")
	assert.Contains(t, toolResult(t, a).Text(), "in the folder "+folder+":")
}

func TestTheTextOfASkillOfAnFSNamesNoFolder(t *testing.T) {
	fsys := fstest.MapFS{
		"skills/lint/SKILL.md": {Data: []byte(skillFile("Lint.", "Run run.sh."))},
		"skills/lint/run.sh":   {Data: []byte("make lint\n")},
	}
	p := &script{responses: []ai.Message{
		callTool("c1", "skill", `{"name":"lint"}`),
		reply("done"),
	}}
	c := inDir(t, t.TempDir())
	c.Defs = def.FS("embedded", fsys)
	a, err := harness.New(with(base(p), skillTool)...).New(context.Background(), c)
	require.NoError(t, err)
	run(t, a, "go")

	text := toolResult(t, a).Text()
	assert.Contains(t, text, "relative to its folder:", "a skill of an FS has no folder on disk")
	assert.NotContains(t, text, "in the folder")
	assert.Contains(t, text, "- run.sh")
}

func TestSkillToolListsTheSupportFiles(t *testing.T) {
	m := callSkill(t, `{"name":"deploy"}`)

	assert.Contains(t, m.Text(), "Run scripts/run.sh.")
	assert.Contains(t, m.Text(), "- scripts/run.sh")
	assert.NotContains(t, m.Text(), "SKILL.md")
}

func TestSkillToolReadsASupportFile(t *testing.T) {
	m := callSkill(t, `{"name":"deploy","file":"scripts/run.sh"}`)

	assert.False(t, m.IsError)
	assert.Equal(t, "echo deploy\n", m.Text())
}

func TestSkillToolErrors(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"unknown skill", `{"name":"nope"}`, "deploy, review"},
		{"unknown file", `{"name":"deploy","file":"missing.sh"}`, "missing.sh"},
		{"file outside the skill", `{"name":"deploy","file":"../x"}`, "../x"},
		{"file of a skill with no files", `{"name":"review","file":"a.txt"}`, "a.txt"},
		{"bad input", `{"name":1}`, "input"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := callSkill(t, tt.input)

			assert.True(t, m.IsError)
			assert.Contains(t, m.Text(), tt.want)
		})
	}
}

// lastUser returns the texts of the last user message that p received.
func lastUser(t *testing.T, p *script) []string {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	require.NotEmpty(t, p.calls)
	msgs := p.calls[len(p.calls)-1]
	for _, msg := range slices.Backward(msgs) {
		if msg.Role != ai.RoleUser {
			continue
		}
		var out []string
		for _, c := range msg.Content {
			if text, ok := c.(ai.Text); ok {
				out = append(out, text.Text)
			}
		}
		return out
	}
	t.Fatal("no user message")
	return nil
}

func TestASlashCallLoadsTheSkillBeforeTheText(t *testing.T) {
	userOnly := def.Skill{
		Name:                   "lw-tasks",
		Description:            "File a task.",
		Body:                   "File one task.",
		DisableModelInvocation: true,
	}
	tests := []struct {
		name  string
		input string
		want  []string
	}{
		{
			name:  "a skill",
			input: "/review the diff",
			want:  []string{resolve.SkillText(review, ""), "/review the diff"},
		},
		{
			name:  "the text of the skill tool",
			input: "/deploy",
			want:  []string{resolve.SkillText(deploy, ""), "/deploy"},
		},
		{
			name:  "a skill that the model cannot call",
			input: "/lw-tasks File a task for each decision",
			want:  []string{resolve.SkillText(userOnly, ""), "/lw-tasks File a task for each decision"},
		},
		{
			name:  "no skill",
			input: "/missing now",
			want:  []string{"/missing now"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &script{responses: []ai.Message{reply("done")}}
			c := skillConfig(t, deploy, review, userOnly)
			a, err := harness.New(with(base(p), skillTool)...).New(context.Background(), c)
			require.NoError(t, err)

			run(t, a, tt.input)

			assert.Equal(t, tt.want, lastUser(t, p))
			var logged []string
			for _, m := range a.Log().Messages() {
				if m.Role == ai.RoleUser {
					logged = append(logged, m.Text())
				}
			}
			assert.Equal(t, []string{tt.input}, logged, "the log keeps the text of the user")
		})
	}
}
