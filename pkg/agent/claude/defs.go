package claude

import (
	"github.com/sonnes/gopi/pkg/agent/internal/defsdir"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/internal/resolve"
)

// The folders of the CLI, under a folder of --add-dir. The CLI gives
// these skills and agents their bare names. A folder of --plugin-dir
// adds the name of the folder to each name.
const (
	skillsDir = ".claude/skills"
	agentsDir = ".claude/agents"
)

// encoder gives the files of a set in the layout of Claude Code. It
// writes a copy of each agent file, because the CLI does not load an
// agent file that is a symbolic link. The tool names of a file become
// Claude Code names, and a model becomes a model ID of the account of
// spec.
type encoder struct {
	spec string
}

func (encoder) Name() string { return cliName }

func (encoder) SkillsDir() string { return skillsDir }

func (e encoder) Skill(s def.Skill) def.Skill {
	s.Model = resolve.AccountModel(e.spec, s.Model)
	s.AllowedTools = claudeRules(s.AllowedTools)
	return s
}

func (e encoder) Files(set def.Set) (map[string]defsdir.File, error) {
	agents := make([]def.Agent, len(set.Agents))
	for i, a := range set.Agents {
		a.Model = resolve.AccountModel(e.spec, a.Model)
		if a.Tools != nil {
			a.Tools = claudeRules(a.Tools)
		}
		a.DisallowedTools = claudeRules(a.DisallowedTools)
		agents[i] = a
	}

	files := map[string]defsdir.File{}
	if err := defsdir.AddAgents(files, agentsDir, agents); err != nil {
		return nil, err
	}
	return files, nil
}
