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
// Each driver resolves against the same definitions: the [def.ForDir]
// of the Defs, the Dir, and the DefsDirs of the config.
//
// The rules:
//
//   - A field that the config sets wins. The agent file fills Effort,
//     a nil ToolNames, and MaxTurns.
//   - The permission mode is the stricter of the mode of the config and
//     the mode of the file, so a file cannot give more access. A mode
//     that gopi does not know, such as plan, keeps the mode of the
//     config.
//   - The skills of the file go after the skills of the config, and the
//     first of each name stays. A skill name that the definitions do
//     not have is an error.
//   - AllowSkills of the config removes each other skill from the set
//     of the plan, and each preload of a removed skill. A subagent
//     keeps the limit of its parent.
//   - An entry of DisallowedTools with no content removes the tool. An
//     entry with content is a Deny rule.
//   - A subagent runs the model of its file only if the runtime can run
//     it. Otherwise it runs the model of the parent.
//
// An unknown effort, or a disallowedTools entry that does not parse as
// a rule, is an error. The error of an unknown name also holds
// the [def.Set.Errors] of the definitions, so a file that did not parse
// shows up where its name is missing.
package resolve

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/tool"
)

// The names of the sections of a plan. The section of a preloaded skill
// is skillSectionPrefix and the name of the skill.
const (
	AgentSection       = "agent"
	SkillRulesSection  = "skill-rules"
	skillSectionPrefix = "skill:"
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

// Plan is what a driver runs: the config with the agent file applied.
type Plan struct {
	// Config is the config with the agent file applied. Its Defs is the
	// source of the caller. Its Sections gives the prompt of the agent
	// file, the skill rules, and the body of each preloaded skill, then
	// the sections of the config that the plan came from. Its Deny holds
	// the Deny rules of the config, then the disallowedTools key of the
	// agent file.
	Config agent.Config
	// Set is the set that [Agent] loaded, so a driver reads no file
	// again. An agent with the effort "off" has no effort, because an
	// agent file has no value for off.
	Set def.Set
	// MaxTurns is the maxTurns key of the agent file, or 0 for no
	// limit. agent.Config has no field for it, so a driver reads it
	// here.
	MaxTurns int
}

// Runtime is what a driver can do.
type Runtime interface {
	// SkillTool reports whether the driver gives the model a tool that
	// loads a skill.
	SkillTool() bool
	// SkillFolder returns the folder where the model can open the
	// support files of the skill s of set, or "" if the model cannot
	// open them as files. [Agent] calls it only for a preloaded skill
	// with support files.
	SkillFolder(set def.Set, s def.Skill) (string, error)
}

// SubagentRuntime is what a driver that starts a subagent can do.
type SubagentRuntime interface {
	Runtime
	// CanRun reports whether the driver can start a subagent on the
	// model of an agent file, such as "claude-code/claude-haiku-5-5".
	CanRun(model string) bool
}

// Source returns the definitions of an agent of cfg: [def.ForDir] of
// cfg.Defs, cfg.Dir, and cfg.DefsDirs. [Agent] loads it, and a list of
// the skills of a driver reads it, so the two cannot differ.
func Source(cfg agent.Config) def.Source {
	return def.ForDir(cfg.Defs, cfg.Dir, cfg.DefsDirs...)
}

// Skills returns the skills of set as [agent.Skill] values, in the
// order of set.
func Skills(set def.Set) []agent.Skill {
	out := make([]agent.Skill, 0, len(set.Skills))
	for _, s := range set.Skills {
		out = append(out, agent.Skill{
			Name:        s.Name,
			Description: s.Description,
			Scope:       s.Scope,
			UserOnly:    s.DisableModelInvocation,
		})
	}
	return out
}

// Agent loads [Source] of cfg once, and applies the agent file that
// cfg.Agent names. A config with no Agent gets only
// its preloaded skills and the skill rules. Agent does not change the
// model: the caller picked the driver with it.
func Agent(ctx context.Context, cfg agent.Config, rt Runtime) (Plan, error) {
	set, err := load(ctx, Source(cfg))
	if err != nil {
		return Plan{}, err
	}
	set.Skills = allowedSkills(set.Skills, cfg.AllowSkills)
	file := def.Agent{}
	if cfg.Agent != "" {
		a, ok := set.Agent(cfg.Agent)
		if !ok {
			return Plan{}, unknown(set, fmt.Errorf("resolve: no agent file is named %q", cfg.Agent))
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
	out.Mode = stricter(cfg.Mode, file)
	if err := checkDisallowed(file); err != nil {
		return Plan{}, err
	}
	out.Deny = joined(cfg.Deny, file.DisallowedTools)
	out.Skills = allowedNames(firstOfEach(joined(cfg.Skills, file.Skills)), cfg.AllowSkills)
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
//   - The skills of its file only, the first of each name, and the
//     sections of its file only. The AllowSkills of the parent removes
//     a preload of a skill outside the limit.
//   - No agents, so a subagent cannot start a subagent.
func Subagent(p Plan, name string, rt SubagentRuntime) (Plan, error) {
	set := p.Set
	file, ok := set.Agent(name)
	if !ok {
		return Plan{}, unknown(set, fmt.Errorf("resolve: no subagent is named %q", name))
	}
	parent := p.Config

	out := parent
	out.Agent = name
	if model, ok := file.OwnModel(); ok && rt.CanRun(model) {
		out.Spec = model
		out.Model = ai.Model{}
	}
	effort, err := fileEffort(file)
	if err != nil {
		return Plan{}, err
	}
	out.Effort = cmp.Or(effort, parent.Effort)
	out.ToolNames = childTools(parent.ToolNames, file.Tools)
	out.Mode = stricter(parent.Mode, file)
	if err := checkDisallowed(file); err != nil {
		return Plan{}, err
	}
	out.Deny = joined(parent.Deny, file.DisallowedTools)
	out.Skills = allowedNames(firstOfEach(file.Skills), parent.AllowSkills)
	set.Agents = nil
	return newPlan(out, set, file, nil, rt)
}

// newPlan returns the plan of cfg with the sections of file. more gives
// the sections after them.
func newPlan(cfg agent.Config, set def.Set, file def.Agent, more agent.SystemFunc, rt Runtime) (Plan, error) {
	sections, err := planSections(cfg, set, file, rt)
	if err != nil {
		return Plan{}, err
	}
	cfg.Sections = withMore(sections, more)
	return Plan{
		Config:   cfg,
		Set:      set,
		MaxTurns: file.MaxTurns,
	}, nil
}

// unknown returns err, the error of a name that set does not have,
// joined with the errors of set. A file that did not parse can be the
// definition of the name.
func unknown(set def.Set, err error) error {
	return errors.Join(append([]error{err}, set.Errors...)...)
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
			return nil, unknown(set, fmt.Errorf("resolve: preload the skill %q: no skill has this name", name))
		}
		folder, err := preloadFolder(set, s, rt)
		if err != nil {
			return nil, fmt.Errorf("resolve: preload the skill %q: %w", name, err)
		}
		out = append(out, ai.Section{Name: skillSectionPrefix + name, Text: SkillText(s, folder)})
	}
	return out, nil
}

// preloadFolder returns the folder of the support files of the skill
// s, from rt. A skill with no support files gives "".
func preloadFolder(set def.Set, s def.Skill, rt Runtime) (string, error) {
	if len(supportFiles(s.Files)) == 0 {
		return "", nil
	}
	return rt.SkillFolder(set, s)
}

// hasSkillRules reports whether the model gets the skill rules: the
// runtime has a skill tool, cfg keeps it, and the model can call one or
// more skills. The prompt then never gives the rules for a tool that
// the model does not have.
func hasSkillRules(cfg agent.Config, set def.Set, rt Runtime) bool {
	if !rt.SkillTool() || !keeps(cfg, tool.Skill) {
		return false
	}
	return slices.ContainsFunc(set.Skills, func(s def.Skill) bool {
		return !s.DisableModelInvocation
	})
}

// maxListedFiles caps the support files that [SkillText] lists, so a
// skill with a large tree does not fill the context.
const maxListedFiles = 50

// skillHeading starts the text of each skill, before its name.
const skillHeading = "## Skill: "

// SkillText returns the text of the skill s: a heading with its name,
// its body, then the paths of its support files. folder is the folder
// where the model can open the support files, such as the folder of the
// skill in the folder that a CLI reads. An empty folder gives the paths
// with no folder. A preload, a slash call, and the skill tool each give
// this text.
func SkillText(s def.Skill, folder string) string {
	var b strings.Builder
	b.WriteString(skillHeading)
	b.WriteString(s.Name)
	b.WriteString("\n\n")
	b.WriteString(s.Body)
	files := supportFiles(s.Files)
	if len(files) == 0 {
		return b.String()
	}
	if folder == "" {
		b.WriteString("\n\nSupport files of this skill, relative to its folder:\n")
	} else {
		b.WriteString("\n\nSupport files of this skill, in the folder " + folder + ":\n")
	}
	for _, f := range files {
		b.WriteString("\n- ")
		b.WriteString(f)
	}
	return b.String()
}

// supportFiles returns the paths of the files in fsys, other than
// [def.SkillFile], up to maxListedFiles. The body of the skill file is
// the text, so the list leaves it out.
func supportFiles(fsys fs.FS) []string {
	if fsys == nil {
		return nil
	}
	var out []string
	_ = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || p == def.SkillFile {
			return nil
		}
		if len(out) == maxListedFiles {
			return fs.SkipAll
		}
		out = append(out, p)
		return nil
	})
	return out
}

// keeps reports whether an agent of cfg keeps the tool name: the
// ToolNames of cfg are nil or name it, and no Deny rule with no content
// names it.
func keeps(cfg agent.Config, name string) bool {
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
// with no mode, or with a mode that gopi does not know, keeps mode. A
// mode of Claude Code such as plan then does not stop the agent.
func stricter(mode permission.Mode, file def.Agent) permission.Mode {
	m, err := permission.ParseMode(file.PermissionMode)
	if file.PermissionMode == "" || err != nil {
		return mode
	}
	return permission.Stricter(mode, m)
}

// allowedSkills returns the skills of skills that allow names. A nil
// allow keeps each skill.
func allowedSkills(skills []def.Skill, allow []string) []def.Skill {
	if allow == nil {
		return skills
	}
	out := []def.Skill{}
	for _, s := range skills {
		if slices.Contains(allow, s.Name) {
			out = append(out, s)
		}
	}
	return out
}

// allowedNames returns the names of names that allow has. A nil allow
// keeps each name, and a nil names gives nil.
func allowedNames(names, allow []string) []string {
	if allow == nil || names == nil {
		return names
	}
	out := []string{}
	for _, name := range names {
		if slices.Contains(allow, name) {
			out = append(out, name)
		}
	}
	return out
}

// firstOfEach returns names with the first of each name. Two sections
// of one skill would have one name, and a driver refuses that.
func firstOfEach(names []string) []string {
	if names == nil {
		return nil
	}
	out := []string{}
	for _, name := range names {
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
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
// gets no effort, because an agent file has no value for off.
func load(ctx context.Context, src def.Source) (def.Set, error) {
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

// joined returns a new list with a, then b. If both are empty, it
// returns a copy of a, so a nil a gives nil and an empty a gives an
// empty list.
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
