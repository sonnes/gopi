package def

import (
	"io/fs"
	"slices"
)

// Skill is a named body of instructions that the model loads on demand.
// The system prompt holds only the name and the description. The body
// reaches the model as the result of the skill tool, so the prompt does
// not change when the model loads a skill.
//
// The doc comment of each field names its frontmatter key.
type Skill struct {
	// Name identifies the skill. The model gives it to the skill tool.
	// A reader of files sets it to the name of the skill folder. In
	// code, the caller sets it.
	Name string
	// Description tells the model when to load the skill. A reader sets
	// it to "description", then "\n\n" and "when_to_use" if the file
	// has it. If "description" is empty, the reader uses the first line
	// of the body that is not empty.
	Description string
	// Body is the text of the skill, without the frontmatter.
	Body string
	// Files holds the support files of the skill, such as scripts and
	// examples. The skill tool reads a file from it by path. Files is
	// nil if the skill has no support files.
	Files fs.FS
	// AllowedTools lists the tools that the skill can use without a
	// permission prompt. The frontmatter key is "allowed-tools". It is
	// nil by default.
	AllowedTools []string
	// Model is the model that runs the skill. The frontmatter key is
	// "model". If it is empty, the skill uses the model of the agent.
	Model string
	// DisableModelInvocation stops the model from loading the skill.
	// Only the user can then load it. The frontmatter key is
	// "disable-model-invocation". It is false by default.
	DisableModelInvocation bool
	// Scope is the scope of the source that read the skill, such as
	// "user" or "repo". It is empty for a skill in code.
	Scope string
	// Path is the path on disk of the SKILL.md file. It is empty for a
	// skill in code and for a skill of [FS].
	Path string
	// Extra holds each frontmatter key that no field takes, such as
	// "context", "agent", "metadata", "license", "hooks", "paths", and
	// "user-invocable". It also holds "name" if the frontmatter name is
	// not the folder name. It is nil if there are no other keys.
	Extra Extra
}

// clone returns a copy of s with a new list and a new Extra.
func (s Skill) clone() Skill {
	s.AllowedTools = slices.Clone(s.AllowedTools)
	s.Extra = s.Extra.clone()
	return s
}
