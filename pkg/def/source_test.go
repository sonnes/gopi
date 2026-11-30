package def_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/def"
)

// failingSource is a source that always fails.
type failingSource struct{ err error }

func (s failingSource) Load(context.Context) (def.Set, error) {
	return def.Set{}, s.err
}

func TestLayers_LaterItemWinsAndTheEarlierItemGoes(t *testing.T) {
	low := def.Set{
		Instructions: []def.Instruction{{Path: "low", Text: "low"}},
		Agents:       []def.Agent{{Name: "a", Prompt: "low"}, {Name: "b", Prompt: "low"}},
		Skills:       []def.Skill{{Name: "x", Body: "low"}, {Name: "y", Body: "low"}},
	}
	high := def.Set{
		Instructions: []def.Instruction{{Path: "high", Text: "high"}},
		Agents:       []def.Agent{{Name: "a", Prompt: "high"}},
		Skills:       []def.Skill{{Name: "x", Body: "high"}},
	}

	set, err := def.Layers(low, high).Load(t.Context())

	require.NoError(t, err)
	want := def.Set{
		Instructions: []def.Instruction{{Path: "low", Text: "low"}, {Path: "high", Text: "high"}},
		Agents:       []def.Agent{{Name: "b", Prompt: "low"}, {Name: "a", Prompt: "high"}},
		Skills:       []def.Skill{{Name: "y", Body: "low"}, {Name: "x", Body: "high"}},
	}
	assert.Equal(t, want, set)
}

func TestLayers_KeepsTheErrorsOfEachSource(t *testing.T) {
	low := def.Set{Errors: []error{&def.FileError{Path: "low.md", Err: errors.New("bad")}}}
	high := def.Set{Errors: []error{&def.FileError{Path: "high.md", Err: errors.New("bad")}}}

	set, err := def.Layers(low, high).Load(t.Context())

	require.NoError(t, err)
	assert.Equal(t, append(low.Errors, high.Errors...), set.Errors)
}

func TestLayers_ASourceErrorFails(t *testing.T) {
	boom := errors.New("boom")

	_, err := def.Layers(def.Set{}, failingSource{err: boom}).Load(t.Context())

	assert.ErrorIs(t, err, boom)
}

func TestSet_SkillGivesTheLastSkillWithTheName(t *testing.T) {
	set := def.Set{Skills: []def.Skill{
		{Name: "deploy", Body: "first"},
		{Name: "lint"},
		{Name: "deploy", Body: "last"},
	}}

	got, ok := set.Skill("deploy")
	assert.True(t, ok)
	assert.Equal(t, "last", got.Body)

	_, ok = set.Skill("missing")
	assert.False(t, ok)
}

func TestSet_AgentGivesTheLastAgentWithTheName(t *testing.T) {
	set := def.Set{Agents: []def.Agent{
		{Name: "reviewer", Prompt: "first"},
		{Name: "writer"},
		{Name: "reviewer", Prompt: "last"},
	}}

	got, ok := set.Agent("reviewer")
	assert.True(t, ok)
	assert.Equal(t, "last", got.Prompt)

	_, ok = set.Agent("missing")
	assert.False(t, ok)
}

func TestAgent_InheritsModel(t *testing.T) {
	tests := []struct {
		model string
		want  bool
	}{
		{model: "", want: true},
		{model: "inherit", want: true},
		{model: "Inherit", want: true},
		{model: "opus"},
		{model: "anthropic/claude-opus-5-5"},
	}
	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			a := def.Agent{Model: tt.model}
			assert.Equal(t, tt.want, a.InheritsModel())
		})
	}
}

func TestSet_Slash(t *testing.T) {
	set := def.Set{Skills: []def.Skill{
		{Name: "deploy"},
		{Name: "lw-tasks", DisableModelInvocation: true},
	}}

	tests := []struct {
		text string
		name string
		rest string
		ok   bool
	}{
		{text: "/lw-tasks File a task", name: "lw-tasks", rest: " File a task", ok: true},
		{text: "/lw-tasks", name: "lw-tasks", ok: true},
		{text: "/lw-tasks\nFile a task", name: "lw-tasks", rest: "\nFile a task", ok: true},
		{text: "/deploy now", name: "deploy", rest: " now", ok: true},
		{text: "/missing now"},
		{text: "/lw-tasks, now"},
		{text: "lw-tasks now"},
		{text: " /lw-tasks now"},
		{text: "/"},
		{text: ""},
	}
	for _, tt := range tests {
		t.Run(tt.text, func(t *testing.T) {
			name, rest, ok := set.Slash(tt.text)
			assert.Equal(t, tt.ok, ok)
			assert.Equal(t, tt.name, name)
			assert.Equal(t, tt.rest, rest)
		})
	}
}

func TestSet_LoadGivesADeepCopy(t *testing.T) {
	set := def.Set{
		Skills: []def.Skill{{
			Name:         "deploy",
			AllowedTools: []string{"Read"},
			Extra:        def.Extra{"metadata": map[string]any{"owner": "ops"}, "paths": []any{"a"}},
		}},
		Agents: []def.Agent{{
			Name:            "reviewer",
			Tools:           []string{"Read"},
			DisallowedTools: []string{"Bash"},
			Skills:          []string{"deploy"},
			Extra:           def.Extra{"hooks": map[string]any{"pre": []any{"x"}}},
		}},
		Errors: []error{errors.New("bad")},
	}

	got, err := set.Load(t.Context())
	require.NoError(t, err)
	got.Skills[0].AllowedTools[0] = "changed"
	got.Skills[0].Extra["metadata"].(map[string]any)["owner"] = "changed"
	got.Skills[0].Extra["paths"].([]any)[0] = "changed"
	got.Agents[0].Tools[0] = "changed"
	got.Agents[0].DisallowedTools[0] = "changed"
	got.Agents[0].Skills[0] = "changed"
	got.Agents[0].Extra["hooks"].(map[string]any)["pre"].([]any)[0] = "changed"
	got.Errors[0] = nil

	assert.Equal(t, "Read", set.Skills[0].AllowedTools[0])
	assert.Equal(t, "ops", set.Skills[0].Extra["metadata"].(map[string]any)["owner"])
	assert.Equal(t, "a", set.Skills[0].Extra["paths"].([]any)[0])
	assert.Equal(t, "Read", set.Agents[0].Tools[0])
	assert.Equal(t, "Bash", set.Agents[0].DisallowedTools[0])
	assert.Equal(t, "deploy", set.Agents[0].Skills[0])
	assert.Equal(t, "x", set.Agents[0].Extra["hooks"].(map[string]any)["pre"].([]any)[0])
	assert.Error(t, set.Errors[0])
}
