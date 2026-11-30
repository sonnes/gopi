package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"

	"github.com/sonnes/gopi/pkg/agent/internal/defsdir"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/internal/resolve"
)

// The folders in the folder of the definitions, and the extension of a
// role file.
const (
	skillsDir = "skills"
	rolesDir  = "codex/agents"
	roleExt   = ".toml"
)

// writeDefs loads the Defs of the config and writes the skills and the
// roles. It returns the set, the folder of the skills, and the agents
// table of the next thread. A thread reads a role from its file, so
// each role needs a file.
func (a *Agent) writeDefs(ctx context.Context) (def.Set, string, map[string]any, error) {
	set := def.Set{}
	if a.cfg.Defs != nil {
		loaded, err := a.cfg.Defs.Load(ctx)
		if err != nil {
			return def.Set{}, "", nil, err
		}
		set = loaded
	}
	folder, err := defsdir.Write(set, encoder{spec: a.cfg.Spec})
	if err != nil || folder == "" {
		return set, "", nil, err
	}

	var skillRoot string
	if len(set.Skills) > 0 {
		skillRoot = filepath.Join(folder, skillsDir)
	}
	var roles map[string]any
	if len(set.Agents) > 0 {
		roles = make(map[string]any, len(set.Agents))
	}
	for _, agent := range set.Agents {
		file := filepath.Join(folder, filepath.FromSlash(rolePath(agent.Name)))
		roles[agent.Name] = map[string]any{
			"description": agent.Description,
			"config_file": file,
		}
	}
	return set, skillRoot, roles, nil
}

// encoder gives the files of a set in the layout of Codex: a skill
// folder, and a role file for each agent. A skill file of Codex has no
// key for the model or the allowed tools.
//
// A role has no key for the Tools, the DisallowedTools, or the MaxTurns
// of an agent, so it runs with each tool of the session. The role file
// has no key for the PermissionMode of an agent, because Codex 0.163
// runs a role with the sandbox of the session even if the file sets
// sandbox_mode. It has no key for the Skills of an agent: the CLI lists
// each skill to the role.
type encoder struct {
	spec string
}

func (encoder) Name() string { return cliName }

func (e encoder) Files(set def.Set) (map[string]defsdir.File, error) {
	skills := make([]def.Skill, len(set.Skills))
	for i, s := range set.Skills {
		s.Model = ""
		s.AllowedTools = nil
		skills[i] = s
	}
	files := map[string]defsdir.File{}
	if err := defsdir.AddSkills(files, skillsDir, skills); err != nil {
		return nil, err
	}
	for _, a := range set.Agents {
		if err := defsdir.CheckName(a.Name); err != nil {
			return nil, err
		}
		data, err := roleData(a, resolve.AccountModel(e.spec, a.Model))
		if err != nil {
			return nil, fmt.Errorf("the role %s: %w", a.Name, err)
		}
		files[rolePath(a.Name)] = defsdir.File{Data: data}
	}
	return files, nil
}

// rolePath returns the path of the role file of the agent name.
func rolePath(name string) string {
	return path.Join(rolesDir, name+roleExt)
}

// roleData returns the TOML text of the role of a. The CLI fails on a
// role with no instructions, so an agent with no prompt uses its
// description. model is the model ID of the role, or "".
func roleData(a def.Agent, model string) ([]byte, error) {
	instructions := a.Prompt
	if instructions == "" {
		instructions = a.Description
	}
	keys := []struct{ key, value string }{
		{"name", a.Name},
		{"description", a.Description},
		{"developer_instructions", instructions},
		{"model", model},
		{"model_reasoning_effort", effort(ai.ThinkingLevel(a.Effort))},
	}

	var b bytes.Buffer
	for _, k := range keys {
		if k.value == "" {
			continue
		}
		value, err := tomlString(k.value)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "%s = %s\n", k.key, value)
	}
	return b.Bytes(), nil
}

// tomlString returns s as a TOML basic string. Each escape of a JSON
// string is an escape of a TOML basic string.
func tomlString(s string) (string, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return "", err
	}
	return string(bytes.TrimRight(b.Bytes(), "\n")), nil
}
