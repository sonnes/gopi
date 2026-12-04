package acp

import (
	"github.com/sonnes/gopi/pkg/agent/internal/defsdir"
	"github.com/sonnes/gopi/pkg/def"
)

// skillsDir is the folder of the skills in the folder of the
// definitions: the folder of the workspace skills of the Agent Skills
// layout. The Antigravity CLI reads it in the cwd and in each folder of
// additionalDirectories.
const skillsDir = ".agents/skills"

// encoder gives the skills of a set in the Agent Skills layout, one
// folder with a SKILL.md file for each skill. A skill file has no key
// for the model or the allowed tools. The folder has no agent files,
// because ACP has no format for an agent file.
type encoder struct {
	name string
}

func (e encoder) Name() string { return e.name }

func (encoder) SkillsDir() string { return skillsDir }

func (encoder) Skill(s def.Skill) def.Skill {
	s.Model = ""
	s.AllowedTools = nil
	return s
}

func (encoder) Files(def.Set) (map[string]defsdir.File, error) {
	return nil, nil
}
