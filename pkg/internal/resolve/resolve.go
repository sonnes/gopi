// Package resolve applies an agent file to the config of an agent. Each
// driver calls [Agent] at each start of an agent, and runs the
// [Plan]. A driver that starts a subagent calls [Subagent] with the
// plan of the parent.
//
//	plan, err := resolve.Agent(ctx, cfg, rt)
//	if err != nil {
//		return err
//	}
//	start(plan.Config)
//
// The rules:
//
//   - A field that the config sets wins. The agent file fills Effort,
//     a nil ToolNames, and MaxTurns.
//   - The permission mode is the stricter of the mode of the config and
//     the mode of the file, so a file cannot give more access.
//   - The skills of the file go after the skills of the config. A
//     skill name that the definitions do not have is an error.
//   - An entry of DisallowedTools with no content removes the tool. An
//     entry with content is a Deny rule.
//   - A subagent runs the model of its file only if the runtime can run
//     it. Otherwise it runs the model of the parent.
//
// An unknown mode or effort, or a disallowedTools entry that does not
// parse as a rule, is an error.
package resolve

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/tool"
)

// The names of the sections of a plan. The section of a preloaded skill
// is [SkillSectionPrefix] and the name of the skill.
const (
	AgentSection       = "agent"
	SkillRulesSection  = "skill-rules"
	SkillSectionPrefix = "skill:"
)

// SkillRulesPrompt is the text of [SkillRulesSection]. It holds only
// the rules, because each runtime lists the skills itself.
const SkillRulesPrompt = `The runtime lists each skill with one line.
Before you reply, read the list of skills.
If a skill matches the job, even in part, load the skill and obey it.
Load the skill even for a job that you know how to do. The skill holds the method of this workspace for that job.
Do not use a skill that is not in the list.
If a skill that you used had a wrong step, or did not have a step, correct the skill before you end the run.
After a hard job with many tries, offer to save the method as a skill.`

// Plan is what a driver runs: the config with the agent file applied,
// the definitions that [Agent] loaded, and the sections of the prompt.
type Plan struct {
	// Config is the config with the agent file applied. Its Defs is
	// Defs, so a driver reads no file again. Its Sections gives
	// Sections, then the sections of the config that the plan came
	// from.
	Config agent.Config
	// Defs holds the definitions. An agent with the effort "off" has no
	// effort, because an agent file has no value for off.
	Defs def.Set
	// Sections are the prompt of the agent file, the skill rules, and
	// the body of each preloaded skill, in that order.
	Sections []ai.Section
	// Disallowed is the disallowedTools key of the agent file. Config.Deny
	// holds it after the Deny rules of the config. The caller of a
	// driver checks the Deny rules of the config, but not the rules of
	// the file, so a driver that does not check the content of a Deny
	// rule checks these itself.
	Disallowed []string
	// MaxTurns is the maxTurns key of the agent file, or 0 for no
	// limit. agent.Config has no field for it, so a driver reads it
	// here.
	MaxTurns int
}

// Runtime is what a driver can do.
type Runtime interface {
	// CanRun reports whether the driver can start a subagent on the
	// model of an agent file, such as "claude-code/claude-haiku-5-5".
	CanRun(model string) bool
	// SkillTool reports whether the driver gives the model a tool that
	// loads a skill.
	SkillTool() bool
}

// Agent loads cfg.Defs once, and applies the agent file that cfg.Agent
// names. A config with no Agent gets only its preloaded skills and the
// skill rules. Agent does not change the model: the caller picked the
// driver with it.
func Agent(ctx context.Context, cfg agent.Config, rt Runtime) (Plan, error) {
	set, err := load(ctx, cfg.Defs)
	if err != nil {
		return Plan{}, err
	}
	file := def.Agent{}
	if cfg.Agent != "" {
		a, ok := set.Agent(cfg.Agent)
		if !ok {
			return Plan{}, fmt.Errorf("resolve: no agent file is named %q", cfg.Agent)
		}
		file = a
	}

	out := cfg
	effort, err := fileEffort(file)
	if err != nil {
		return Plan{}, err
	}
	out.Effort = cmp.Or(cfg.Effort, effort)
	if cfg.ToolNames == nil {
		out.ToolNames = file.Tools
	}
	out.Mode, err = stricter(cfg.Mode, file)
	if err != nil {
		return Plan{}, err
	}
	if err := checkDisallowed(file); err != nil {
		return Plan{}, err
	}
	out.Deny = joined(cfg.Deny, file.DisallowedTools)
	out.Skills = joined(cfg.Skills, file.Skills)
	return newPlan(out, set, file, cfg.Sections, rt)
}

// Subagent returns the plan of the subagent name of the plan p. The
// subagent gets the config of its parent, with these changes:
//
//   - The model of its file, if rt can run it. "inherit", an empty
//     model, and a model that rt cannot run give the model of the
//     parent.
//   - The effort of its file, if the file sets one.
//   - The tools of its file that the parent has.
//   - The mode of its file, if it is stricter.
//   - Its DisallowedTools after the Deny rules of the parent.
//   - The skills of its file only, and the sections of its file only.
func Subagent(p Plan, name string, rt Runtime) (Plan, error) {
	file, ok := p.Defs.Agent(name)
	if !ok {
		return Plan{}, fmt.Errorf("resolve: no subagent is named %q", name)
	}
	parent := p.Config

	out := parent
	out.Agent = name
	if !file.InheritsModel() && rt.CanRun(file.Model) {
		out.Spec = file.Model
		out.Model = ai.Model{}
	}
	effort, err := fileEffort(file)
	if err != nil {
		return Plan{}, err
	}
	out.Effort = cmp.Or(effort, parent.Effort)
	out.ToolNames = childTools(parent.ToolNames, file.Tools)
	out.Mode, err = stricter(parent.Mode, file)
	if err != nil {
		return Plan{}, err
	}
	if err := checkDisallowed(file); err != nil {
		return Plan{}, err
	}
	out.Deny = joined(parent.Deny, file.DisallowedTools)
	out.Skills = slices.Clone(file.Skills)
	return newPlan(out, p.Defs, file, nil, rt)
}

// newPlan returns the plan of cfg with the sections of file. more gives
// the sections after them.
func newPlan(cfg agent.Config, set def.Set, file def.Agent, more agent.SystemFunc, rt Runtime) (Plan, error) {
	sections, err := planSections(cfg, set, file, rt)
	if err != nil {
		return Plan{}, err
	}
	cfg.Defs = set
	cfg.Sections = withMore(sections, more)
	return Plan{
		Config:     cfg,
		Defs:       set,
		Sections:   sections,
		Disallowed: slices.Clone(file.DisallowedTools),
		MaxTurns:   file.MaxTurns,
	}, nil
}

// planSections returns the prompt of file, the skill rules, and the
// body of each skill of cfg.Skills. A skill name that set does not have
// is an error.
func planSections(cfg agent.Config, set def.Set, file def.Agent, rt Runtime) ([]ai.Section, error) {
	var out []ai.Section
	if file.Prompt != "" {
		out = append(out, ai.Section{Name: AgentSection, Text: file.Prompt})
	}
	if hasSkillRules(cfg, set, rt) {
		out = append(out, ai.Section{Name: SkillRulesSection, Text: SkillRulesPrompt})
	}
	for _, name := range cfg.Skills {
		s, ok := set.Skill(name)
		if !ok {
			return nil, fmt.Errorf("resolve: preload the skill %q: no skill has this name", name)
		}
		out = append(out, ai.Section{Name: SkillSectionPrefix + name, Text: SkillText(s)})
	}
	return out, nil
}

// hasSkillRules reports whether the model gets the skill rules: the
// runtime has a skill tool, cfg keeps it, and the model can call one or
// more skills. The prompt then never gives the rules for a tool that
// the model does not have.
func hasSkillRules(cfg agent.Config, set def.Set, rt Runtime) bool {
	if !rt.SkillTool() || !Keeps(cfg, tool.Skill) {
		return false
	}
	return slices.ContainsFunc(set.Skills, func(s def.Skill) bool {
		return !s.DisableModelInvocation
	})
}

// SkillText returns the text of the skill s in a prompt: a heading with
// its name, then its body.
func SkillText(s def.Skill) string {
	return "## Skill: " + s.Name + "\n\n" + s.Body
}

// Keeps reports whether an agent of cfg keeps the tool name: the
// ToolNames of cfg are nil or name it, and no Deny rule with no content
// names it.
func Keeps(cfg agent.Config, name string) bool {
	listed := cfg.ToolNames == nil || slices.Contains(tool.ListNames(cfg.ToolNames), name)
	return listed && !Removed(cfg.Deny, name)
}

// Removed reports whether a rule of deny with no content names the
// tool name, so a driver removes the tool.
func Removed(deny []string, name string) bool {
	for _, rule := range tool.WholeTools(deny) {
		if slices.Contains(tool.RuleNames(rule), name) {
			return true
		}
	}
	return false
}

// AccountModel returns the model ID of the spec model if it has the
// account of spec. For the spec "claude-code/claude-opus-5-5", the
// model "claude-code/claude-sonnet-5-5" gives "claude-sonnet-5-5". A CLI
// runs on one account, so a spec of another account, a bare model, and
// "inherit" give "", and a definition with that model runs the model of
// its parent.
func AccountModel(spec, model string) string {
	account, id, ok := strings.Cut(model, "/")
	own, _, _ := strings.Cut(spec, "/")
	if !ok || account != own {
		return ""
	}
	return id
}

// childTools returns the tools of a subagent: the entries of file that
// parent keeps. A nil file gives parent. A nil parent gives file.
func childTools(parent, file []string) []string {
	if file == nil {
		return slices.Clone(parent)
	}
	if parent == nil {
		return slices.Clone(file)
	}
	kept := tool.ListNames(parent)
	out := []string{}
	for _, entry := range file {
		names := tool.ListNames([]string{entry})
		if slices.ContainsFunc(names, func(n string) bool { return slices.Contains(kept, n) }) {
			out = append(out, entry)
		}
	}
	return out
}

// stricter returns the stricter of mode and the mode of file. A file
// with no mode keeps mode. An unknown mode in the file is an error.
func stricter(mode permission.Mode, file def.Agent) (permission.Mode, error) {
	if file.PermissionMode == "" {
		return mode, nil
	}
	m, err := permission.ParseMode(file.PermissionMode)
	if err != nil {
		return "", fmt.Errorf("resolve: agent file %q: %w", file.Name, err)
	}
	return permission.Stricter(mode, m), nil
}

// checkDisallowed returns an error for an entry of the disallowedTools
// key of file that does not parse as a rule.
func checkDisallowed(file def.Agent) error {
	for _, rule := range file.DisallowedTools {
		if err := permission.CheckRule(rule); err != nil {
			return fmt.Errorf("resolve: agent file %q: %w", file.Name, err)
		}
	}
	return nil
}

// fileEffort returns the effort of file. An unknown effort is an
// error.
func fileEffort(file def.Agent) (ai.ThinkingLevel, error) {
	if file.Effort == "" {
		return "", nil
	}
	level, err := ai.ParseThinking(file.Effort)
	if err != nil {
		return "", fmt.Errorf("resolve: agent file %q: %w", file.Name, err)
	}
	return level, nil
}

// load returns the definitions of src. An agent with the effort "off"
// gets no effort, because an agent file has no value for off. A nil src
// gives an empty set.
func load(ctx context.Context, src def.Source) (def.Set, error) {
	if src == nil {
		return def.Set{}, nil
	}
	set, err := src.Load(ctx)
	if err != nil {
		return def.Set{}, fmt.Errorf("resolve: %w", err)
	}
	for i := range set.Agents {
		if set.Agents[i].Effort == string(ai.ThinkingOff) {
			set.Agents[i].Effort = ""
		}
	}
	return set, nil
}

// joined returns a new list with a, then b. Two empty lists give nil.
func joined(a, b []string) []string {
	if len(a) == 0 && len(b) == 0 {
		return slices.Clone(a)
	}
	return slices.Concat(a, b)
}

// withMore returns the function that gives sections, then the sections
// of more. A nil more and no sections give nil, so the agent adds no
// prompt.
func withMore(sections []ai.Section, more agent.SystemFunc) agent.SystemFunc {
	if len(sections) == 0 {
		return more
	}
	return func(ctx context.Context) ([]ai.Section, error) {
		out := slices.Clone(sections)
		if more == nil {
			return out, nil
		}
		next, err := more(ctx)
		if err != nil {
			return nil, err
		}
		return append(out, next...), nil
	}
}
