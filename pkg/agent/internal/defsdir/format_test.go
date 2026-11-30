package defsdir_test

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent/internal/defsdir"
	"github.com/sonnes/gopi/pkg/def"
)

// readSet reads the definitions that [def.FS] reads from files.
func readSet(t *testing.T, files map[string]defsdir.File) def.Set {
	t.Helper()
	fsys := fstest.MapFS{}
	for path, f := range files {
		fsys[path] = &fstest.MapFile{Data: f.Data}
	}
	set, err := def.FS("", fsys).Load(t.Context())
	require.NoError(t, err)
	require.Empty(t, set.Errors)
	return set
}

func TestAddSkills_RoundTrip(t *testing.T) {
	files := map[string]defsdir.File{}
	skill := def.Skill{
		Name:                   "deploy",
		Description:            "Deploy the app.\n\nUse when: the user asks.",
		Body:                   "Run the script.",
		AllowedTools:           []string{"Bash(git push *)", "Read"},
		Model:                  "opus",
		DisableModelInvocation: true,
		Extra: def.Extra{
			"license": "MIT",
			"context": "fork",
			"agent":   "ops",
		},
	}

	err := defsdir.AddSkills(files, "skills", []def.Skill{skill})
	require.NoError(t, err)

	got := readSet(t, files).Skills
	require.Len(t, got, 1)
	got[0].Files = nil
	got[0].Path = ""
	assert.Equal(t, skill, got[0])
}

func TestAddSkills_CopiesTheFilesOfASkill(t *testing.T) {
	files := map[string]defsdir.File{}
	skill := def.Skill{
		Name:        "deploy",
		Description: "Deploy.",
		Body:        "New body.",
		Files: fstest.MapFS{
			"SKILL.md":       {Data: []byte("old")},
			"bin/run.sh":     {Data: []byte("#!/bin/sh\n"), Mode: 0o755},
			"docs/notes.txt": {Data: []byte("notes")},
		},
	}

	err := defsdir.AddSkills(files, "skills", []def.Skill{skill})
	require.NoError(t, err)

	assert.Equal(t, "notes", string(files["skills/deploy/docs/notes.txt"].Data))
	assert.True(t, files["skills/deploy/bin/run.sh"].Exec, "a script stays executable")
	assert.False(t, files["skills/deploy/docs/notes.txt"].Exec)
	assert.Contains(t, string(files["skills/deploy/SKILL.md"].Data), "New body.")
}

func TestAddAgents_RoundTrip(t *testing.T) {
	files := map[string]defsdir.File{}
	agent := def.Agent{
		Name:            "reviewer",
		Description:     "Review a diff.",
		Tools:           []string{"Read", "Grep"},
		DisallowedTools: []string{"Bash"},
		Model:           "opus",
		Effort:          "high",
		PermissionMode:  "acceptEdits",
		MaxTurns:        3,
		Skills:          []string{"deploy"},
		Prompt:          "Read the diff.",
		Extra:           def.Extra{"color": "blue"},
	}

	err := defsdir.AddAgents(files, "agents", []def.Agent{agent})
	require.NoError(t, err)

	got := readSet(t, files).Agents
	require.Len(t, got, 1)
	got[0].Path = ""
	assert.Equal(t, agent, got[0])
}

func TestAddAgents_KeepsNoToolsAndAllTools(t *testing.T) {
	files := map[string]defsdir.File{}
	agents := []def.Agent{
		{Name: "all", Description: "All.", Prompt: "p"},
		{Name: "none", Description: "None.", Tools: []string{}, Prompt: "p"},
	}

	err := defsdir.AddAgents(files, "agents", agents)
	require.NoError(t, err)

	got := readSet(t, files).Agents
	require.Len(t, got, 2)
	assert.Nil(t, got[0].Tools)
	assert.NotNil(t, got[1].Tools)
	assert.Empty(t, got[1].Tools)
}
