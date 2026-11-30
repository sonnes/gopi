package claude

import (
	"context"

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

// writeDefs loads src and writes its skills and agents for the CLI of
// the model spec. It returns the set and the folder for --add-dir, or
// "" if there is nothing to write.
func writeDefs(ctx context.Context, src def.Source, spec string) (def.Set, string, error) {
	set := def.Set{}
	if src != nil {
		loaded, err := src.Load(ctx)
		if err != nil {
			return def.Set{}, "", err
		}
		set = loaded
	}
	folder, err := defsdir.Write(set, encoder{spec: spec})
	if err != nil {
		return def.Set{}, "", err
	}
	return set, folder, nil
}

// encoder gives the files of a set in the layout of Claude Code. It
// writes a copy of each agent file, because the CLI does not load an
// agent file that is a symbolic link. The tool names of a file become
// Claude Code names, and a model becomes a model ID of the account of
// spec.
type encoder struct {
	spec string
}

func (encoder) Name() string { return cliName }

func (e encoder) Files(set def.Set) (map[string]defsdir.File, error) {
	skills := make([]def.Skill, len(set.Skills))
	for i, s := range set.Skills {
		s.Model = resolve.AccountModel(e.spec, s.Model)
		s.AllowedTools = claudeRules(s.AllowedTools)
		skills[i] = s
	}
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
	if err := defsdir.AddSkills(files, skillsDir, skills); err != nil {
		return nil, err
	}
	if err := defsdir.AddAgents(files, agentsDir, agents); err != nil {
		return nil, err
	}
	return files, nil
}
