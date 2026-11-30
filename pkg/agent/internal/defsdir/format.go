package defsdir

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"

	"go.yaml.in/yaml/v4"

	"github.com/sonnes/gopi/pkg/def"
)

// The names of the files that [def.FS] reads.
const (
	skillFile = "SKILL.md"
	agentExt  = ".md"
	fence     = "---"
	ownerExec = 0o100
)

// AddSkills adds each skill to files under dir, in the format of the
// skills folder of [def.FS]: dir/<name>/SKILL.md and the support files of
// the skill. A name that [CheckName] rejects is an error. A support file
// that is a symbolic link and does not open stays out.
func AddSkills(files map[string]File, dir string, skills []def.Skill) error {
	for _, s := range skills {
		if err := CheckName(s.Name); err != nil {
			return err
		}
		folder := path.Join(dir, s.Name)
		if s.Files != nil {
			if err := addSupport(files, folder, s.Files); err != nil {
				return fmt.Errorf("defsdir: the skill %s: %w", s.Name, err)
			}
		}
		data, err := skillData(s)
		if err != nil {
			return fmt.Errorf("defsdir: the skill %s: %w", s.Name, err)
		}
		files[path.Join(folder, skillFile)] = File{Data: data}
	}
	return nil
}

// AddAgents adds each agent to files under dir, in the format of the
// agents folder of [def.FS]: dir/<name>.md. A name that [CheckName]
// rejects is an error.
func AddAgents(files map[string]File, dir string, agents []def.Agent) error {
	for _, a := range agents {
		if err := CheckName(a.Name); err != nil {
			return err
		}
		data, err := agentData(a)
		if err != nil {
			return fmt.Errorf("defsdir: the agent %s: %w", a.Name, err)
		}
		files[path.Join(dir, a.Name+agentExt)] = File{Data: data}
	}
	return nil
}

// skillData returns the text of the SKILL.md file of s. The name key is
// the name of the skill, so the frontmatter name is the name of the
// folder.
func skillData(s def.Skill) ([]byte, error) {
	keys := maps.Clone(s.Extra)
	if keys == nil {
		keys = def.Extra{}
	}
	keys["name"] = s.Name
	keys["description"] = s.Description
	if len(s.AllowedTools) > 0 {
		keys["allowed-tools"] = s.AllowedTools
	}
	if s.Model != "" {
		keys["model"] = s.Model
	}
	if s.DisableModelInvocation {
		keys["disable-model-invocation"] = true
	}
	return fileData(keys, s.Body)
}

// agentData returns the text of the file of a. A nil Tools list has no
// key, and an empty list has an empty key, as [def.FS] reads them.
func agentData(a def.Agent) ([]byte, error) {
	keys := maps.Clone(a.Extra)
	if keys == nil {
		keys = def.Extra{}
	}
	keys["name"] = a.Name
	keys["description"] = a.Description
	if a.Tools != nil {
		keys["tools"] = a.Tools
	}
	if len(a.DisallowedTools) > 0 {
		keys["disallowedTools"] = a.DisallowedTools
	}
	if a.Model != "" {
		keys["model"] = a.Model
	}
	if a.Effort != "" {
		keys["effort"] = a.Effort
	}
	if a.PermissionMode != "" {
		keys["permissionMode"] = a.PermissionMode
	}
	if a.MaxTurns > 0 {
		keys["maxTurns"] = a.MaxTurns
	}
	if len(a.Skills) > 0 {
		keys["skills"] = a.Skills
	}
	return fileData(keys, a.Prompt)
}

// fileData returns keys as YAML frontmatter, then body.
func fileData(keys def.Extra, body string) ([]byte, error) {
	meta, err := yaml.Marshal(map[string]any(keys))
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString(fence + "\n")
	b.Write(meta)
	b.WriteString(fence + "\n\n")
	b.WriteString(body)
	b.WriteString("\n")
	return b.Bytes(), nil
}

// addSupport adds each file of support to files under folder, without
// the SKILL.md file at the top. A file that the owner can run stays so.
func addSupport(files map[string]File, folder string, support fs.FS) error {
	walk := func(name string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() || name == skillFile {
			return nil
		}
		isLink := e.Type()&fs.ModeSymlink != 0
		data, err := fs.ReadFile(support, name)
		if err != nil {
			if isLink {
				return nil
			}
			return err
		}
		info, err := fs.Stat(support, name)
		exec := err == nil && info.Mode().Perm()&ownerExec != 0
		files[path.Join(folder, name)] = File{
			Data: data,
			Exec: exec,
		}
		return nil
	}
	err := fs.WalkDir(support, ".", walk)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
