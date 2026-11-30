package def

import (
	"slices"
	"strings"
)

// inheritModel is the value of [Agent.Model] that gives the model of the
// parent.
const inheritModel = "inherit"

// Agent is the definition of an agent. The host starts an agent by its
// name. As a subagent, the main agent sees the name and the
// description, and it starts the subagent for a task. The agent runs
// with the prompt as its system prompt.
//
// The doc comment of each field names its frontmatter key.
type Agent struct {
	// Name identifies the agent. The frontmatter key is "name". It is
	// required.
	Name string
	// Description tells the main agent when to start the agent. The
	// frontmatter key is "description". It is required. A reader
	// changes each "\n" escape in it to a newline.
	Description string
	// Tools lists the tools of the agent. The frontmatter key is
	// "tools". If Tools is nil, the agent gets all the tools of the
	// parent. If Tools is empty and not nil, the agent gets no tools. A
	// reader sets Tools to nil for "*" alone.
	Tools []string
	// DisallowedTools lists the tools that the agent cannot use, also
	// when Tools gives them. The frontmatter key is "disallowedTools".
	// It is nil by default.
	DisallowedTools []string
	// Model is the model of the agent, as the file writes it. The
	// frontmatter key is "model". It is "inherit", "", a bare model ID,
	// or a "provider/id" spec. If it is "" or "inherit", in any case,
	// the agent uses the model of the parent: [Agent.InheritsModel]
	// reports it. Other values depend on the reader:
	//
	//   - An agent file of a session: the driver does not read it. A
	//     program such as cmd/gopi reads it to pick the model.
	//   - A subagent of the harness: a value that the catalog does not
	//     know gives the model of the parent.
	//   - A subagent of a CLI: only a spec with the account of the parent
	//     gives its model. A value such as "haiku" gives the model of the
	//     parent with no message, because the CLI runs on one account.
	Model string
	// Effort is the thinking level of the agent, as the file writes it,
	// such as "high". The frontmatter key is "effort". If it is empty,
	// the agent uses the thinking level of the parent.
	Effort string
	// PermissionMode is the permission mode of the agent, as the file
	// writes it. The frontmatter key is "permissionMode". If it is
	// empty, the agent uses the mode of the parent.
	PermissionMode string
	// MaxTurns limits the number of turns of the agent. The frontmatter
	// key is "maxTurns". If it is 0, there is no limit.
	MaxTurns int
	// Skills names the skills that the agent loads at the start. The
	// frontmatter key is "skills". It is nil by default.
	Skills []string
	// Prompt is the system prompt of the agent: the text after the
	// frontmatter.
	Prompt string
	// Scope is the scope of the source that read the agent, such as
	// "user" or "repo". It is empty for an agent in code.
	Scope string
	// Path is the path of the agent file on disk. It is empty for an
	// agent in code and for an agent of [FS].
	Path string
	// Extra holds each frontmatter key that no field takes, such as
	// "mcpServers", "hooks", "memory", "color", and "isolation". It is
	// nil if there are no other keys.
	Extra Extra
}

// InheritsModel reports whether the agent uses the model of its parent:
// Model is "" or "inherit", in any case.
func (a Agent) InheritsModel() bool {
	return a.Model == "" || strings.EqualFold(a.Model, inheritModel)
}

// OwnModel returns the model of the agent file, and false if the agent
// inherits the model of its parent, as [Agent.InheritsModel] reports.
func (a Agent) OwnModel() (string, bool) {
	if a.InheritsModel() {
		return "", false
	}
	return a.Model, true
}

// clone returns a copy of a with new lists and a new Extra.
func (a Agent) clone() Agent {
	a.Tools = slices.Clone(a.Tools)
	a.DisallowedTools = slices.Clone(a.DisallowedTools)
	a.Skills = slices.Clone(a.Skills)
	a.Extra = a.Extra.clone()
	return a
}
