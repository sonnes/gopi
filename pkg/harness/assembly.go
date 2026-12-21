package harness

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/compact"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/catalog"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/internal/resolve"
	"github.com/sonnes/gopi/pkg/sandbox"
	"github.com/sonnes/gopi/pkg/session"
	"github.com/sonnes/gopi/pkg/tool"
)

// Assembly is what one assembly resolved. The prompt builder and the
// seeders read it. Only a builder gets one, so a caller cannot resolve
// an assembly without an agent.
type Assembly struct {
	// Spec is the model spec of the assembly.
	Spec string
	// Model is the model that Spec resolves to.
	Model ai.Model
	// System is the base text that [System] set. A subagent has none,
	// because its file is its prompt.
	System string
	// AgentsFiles holds the agents files: the files of [AgentsFiles],
	// then the CLAUDE.md and AGENTS.md of each folder of
	// [def.RepoFolders] of Dir and of each folder of DefsDirs in it. A
	// subagent gets the files of its parent.
	AgentsFiles []AgentsFile
	// Tools describes the tools that the model can call, in the order of
	// [Toolset], then the Tools of the config, then the MCP tools. A
	// deferred tool is not in the list, because the model cannot call it
	// until the search of the agent loads it.
	Tools []ai.ToolInfo
	// Skills holds the skills of the sources, merged by name.
	Skills []def.Skill
	// Agents holds the subagents, merged by name. The assembly of a
	// subagent has none, so a subagent cannot start a subagent.
	Agents []def.Agent
	// Dir is the folder that the agent works in.
	Dir string

	// h is the harness of the call that the assembly came from.
	h *Harness
	// sessionID is the ID of the session, or "" for an unsaved agent.
	sessionID string
	// plan is the config of the call with the agent file applied.
	plan resolve.Plan
	// rt is what the harness can do for this assembly.
	rt planRuntime
	// userInput reports whether a person writes the input. See
	// [origin].
	userInput bool
	// tools are the tools that go to the agent, deferred or not.
	tools []tool.Tool
	// askApprover reports that the ask_user_question tool of the
	// assembly is the tool of [AskTool], so each call of it goes to the
	// approver.
	askApprover bool
	// box is the sandbox of the tools of [Sandboxed]. It is nil until
	// the first of them binds.
	box sandbox.Sandbox
}

// origin is what an assembly starts from. An agent and its subagent
// differ only in their origin.
type origin struct {
	// plan is the config with the agent file applied.
	plan resolve.Plan
	// files are the agents files.
	files []AgentsFile
	// system is the text of [System].
	system string
	// userInput reports whether a person writes the input, so a message
	// can call a skill with a slash. The model writes the input of a
	// subagent, and the model must not load a skill that only a user can
	// call.
	userInput bool
}

// planner returns the origin of an assembly of h in dir. rt is what
// the harness can do.
type planner func(ctx context.Context, h *Harness, dir string, rt planRuntime) (origin, error)

// agentOrigin is the planner of [Harness.New] and [Harness.Start]. It
// reads the agents files of dir, and applies the agent file of the
// config against [def.ForDir] of the Defs, the Dir, and the DefsDirs of
// the config.
func agentOrigin(ctx context.Context, h *Harness, dir string, rt planRuntime) (origin, error) {
	files, err := h.readAgentsFiles(dir)
	if err != nil {
		return origin{}, err
	}
	plan, err := resolve.Agent(ctx, h.cfg, rt)
	if err != nil {
		return origin{}, fmt.Errorf("harness: %w", err)
	}
	return origin{
		plan:      plan,
		files:     files,
		system:    h.system,
		userInput: true,
	}, nil
}

// startSubagent starts the subagent of plan over the session id, or
// over an unsaved log if id is "". The subagent shares the store and
// the MCP sessions of a, and gets the agents files of a.
func (a *Assembly) startSubagent(ctx context.Context, plan resolve.Plan, id string) (*agent.Agent, error) {
	plan.Config.SessionID = id
	// A host point runs around the input of a person. The input of a
	// subagent is the prompt of its parent, so it gets no host hook.
	plan.Config.Hooks = agent.LoopHooks(plan.Config.Hooks)
	call, err := a.h.call(plan.Config)
	if err != nil {
		return nil, err
	}
	files := a.AgentsFiles
	from := func(context.Context, *Harness, string, planRuntime) (origin, error) {
		return origin{
			plan:  plan,
			files: files,
		}, nil
	}
	if id == "" {
		return call.newAgent(ctx, from)
	}
	return call.start(ctx, from)
}

// hasTool reports if the assembly has a tool with the name, deferred or
// not.
func (a *Assembly) hasTool(name string) bool {
	for _, t := range a.tools {
		if t.Info().Name == name {
			return true
		}
	}
	return false
}

// assemble reads the tools of h, gets the origin from from, and fills
// in an Assembly. id is the ID of the session, or "".
func (h *Harness) assemble(ctx context.Context, id string, from planner) (*Assembly, error) {
	model, err := h.model()
	if err != nil {
		return nil, err
	}
	dir, err := h.workDir()
	if err != nil {
		return nil, err
	}
	read, err := h.readTools(ctx)
	if err != nil {
		return nil, err
	}
	rt := planRuntime{
		cat:       h.cat,
		skillTool: slices.ContainsFunc(read, func(t tool.Tool) bool { return t.Info().Name == tool.Skill }),
	}
	o, err := from(ctx, h, dir, rt)
	if err != nil {
		return nil, err
	}
	h.cfg = o.plan.Config
	set := o.plan.Set

	asm := &Assembly{
		Spec:        h.cfg.Spec,
		Model:       model,
		System:      o.system,
		AgentsFiles: o.files,
		Skills:      set.Skills,
		Agents:      set.Agents,
		Dir:         dir,
		h:           h,
		sessionID:   id,
		plan:        o.plan,
		rt:          rt,
		userInput:   o.userInput,
	}
	asm.tools, err = asm.pickTools(read)
	if err != nil {
		return nil, err
	}
	for _, t := range asm.tools {
		if info := t.Info(); !info.Deferred {
			asm.Tools = append(asm.Tools, info)
		}
	}
	if err := h.policy(dir).Validate(); err != nil {
		return nil, fmt.Errorf("harness: %w", err)
	}
	return asm, nil
}

// planRuntime is the [resolve.SubagentRuntime] of the harness.
type planRuntime struct {
	cat       *catalog.Catalog
	skillTool bool
}

// CanRun reports whether the catalog can resolve the model. A model
// that two providers serve is not unknown, so the start of the
// subagent fails on it, and the subagent does not run on a model that
// its file did not name.
func (r planRuntime) CanRun(model string) bool {
	_, err := r.cat.Model(model)
	return !errors.Is(err, catalog.ErrUnknownModel)
}

func (r planRuntime) SkillTool() bool { return r.skillTool }

func (r planRuntime) SkillFolder(_ def.Set, s def.Skill) (string, error) {
	return skillFolder(s), nil
}

// skillFolder returns the folder of the SKILL.md of s, or "" for a
// skill with no Path, such as a skill in code.
func skillFolder(s def.Skill) string {
	if s.Path == "" {
		return ""
	}
	return filepath.Dir(s.Path)
}

// model returns the model of the spec of h in its catalog.
func (h *Harness) model() (ai.Model, error) {
	if h.cat == nil {
		return ai.Model{}, errors.New("harness: no catalog; give one with Catalog")
	}
	if h.cfg.Spec == "" {
		return ai.Model{}, errors.New("harness: no model; give a Spec in the config")
	}
	model, err := h.cat.Model(h.cfg.Spec)
	if err != nil {
		return ai.Model{}, fmt.Errorf("harness: model %q: %w", h.cfg.Spec, err)
	}
	return model, nil
}

// workDir returns the absolute path of the Dir of the config, or the
// working directory.
func (h *Harness) workDir() (string, error) {
	if h.cfg.Dir == "" {
		return os.Getwd()
	}
	return filepath.Abs(h.cfg.Dir)
}

// readTools returns the tools of each reader of [Toolset] in order,
// the Tools of the config, and the MCP tools.
func (h *Harness) readTools(ctx context.Context) ([]tool.Tool, error) {
	var read []tool.Tool
	for i, r := range h.tools {
		tools, err := r.ReadTools(ctx)
		if err != nil {
			return nil, fmt.Errorf("harness: tools reader %d (%T): %w", i, r, err)
		}
		read = append(read, tools...)
	}
	read = append(read, h.cfg.Tools...)
	read = append(read, h.mcpTools...)
	return read, nil
}

// pickTools returns the tools of read that the ToolNames of the config
// keep, without each tool that a Deny rule with no content names, each
// bound to the assembly. A name of ToolNames that names no tool fails
// with [tool.ErrUnknownTool], so a typo does not remove a tool
// silently.
//
// It picks the tools by name before it binds them. A name of the list
// then passes ToolNames also when its tool binds to nothing, such as
// the skill tool in a folder with no skill, and a tool that ToolNames
// leaves out makes no sandbox.
func (a *Assembly) pickTools(read []tool.Tool) ([]tool.Tool, error) {
	kept, err := tool.Select(read, a.h.cfg.ToolNames)
	if err != nil {
		return nil, fmt.Errorf("harness: %w", err)
	}
	kept = withoutDenied(kept, a.h.cfg.Deny)
	out, err := a.bindTools(kept)
	if err != nil {
		return nil, err
	}
	if err := uniqueNames(out); err != nil {
		return nil, err
	}
	return out, nil
}

// withoutDenied returns the tools without each tool that a deny rule
// with no content names, as Claude Code removes it. A rule with
// content, such as "bash(git push *)", keeps the tool, and the policy
// denies the calls that the rule matches.
func withoutDenied(tools []tool.Tool, rules []string) []tool.Tool {
	return slices.DeleteFunc(slices.Clone(tools), func(t tool.Tool) bool {
		return resolve.Removed(rules, t.Info().Name)
	})
}

// uniqueNames returns an error if two tools have one name. The
// assembly then fails, and the agent does not fail later.
func uniqueNames(tools []tool.Tool) error {
	names := make(map[string]bool, len(tools))
	for _, t := range tools {
		name := t.Info().Name
		if names[name] {
			return fmt.Errorf("harness: two tools are named %q", name)
		}
		names[name] = true
	}
	return nil
}

// prepare resolves the language model. It returns the agent options in
// the order that the harness promises: the permission hook, the hook
// that loads the skill of a slash call, the options of [AgentDefaults],
// the options of the config, then the prompt and the tools. The agent
// builds the prompt before each model call, through [agent.System]: the
// section of [Assembly.System], the sections of the prompt builder,
// the sections of the agent file and of the preloaded skills, then the
// sections of the config.
func (a *Assembly) prepare() (ai.LanguageModel, []agent.Option, error) {
	lm, err := a.h.cat.LanguageModel(a.Spec)
	if err != nil {
		return ai.LanguageModel{}, nil, fmt.Errorf("harness: model %q: %w", a.Spec, err)
	}

	build := a.h.prompt
	if build == nil {
		build = DefaultPrompt
	}
	system := func(ctx context.Context) ([]ai.Section, error) {
		built, err := build(ctx, a)
		if err != nil {
			return nil, fmt.Errorf("harness: build the prompt: %w", err)
		}
		if a.System != "" {
			built = append([]ai.Section{{Name: SystemSection, Text: a.System}}, built...)
		}
		sections := a.h.cfg.Sections
		if sections == nil {
			return built, nil
		}
		more, err := sections(ctx)
		if err != nil {
			return nil, fmt.Errorf("harness: build the prompt: %w", err)
		}
		return append(built, more...), nil
	}

	approve := a.h.cfg.Approve
	opts := []agent.Option{
		agent.Hooks(policyHook(a.h.policy(a.Dir), approve, a.askApprover)),
		agent.Approve(approve),
		// The first option, so [AgentDefaults] can replace it.
		agent.Compaction(compact.Summarize()),
	}
	if a.plan.MaxTurns > 0 {
		opts = append(opts, agent.Hooks(agent.MaxTurns(a.plan.MaxTurns)))
	}
	if a.userInput && len(a.Skills) > 0 {
		opts = append(opts, agent.Hooks(a.slashSkills()))
	}
	opts = append(opts, a.h.agentOpts...)
	opts = append(opts, configOptions(a.h.cfg)...)
	opts = append(opts, agent.System(system))
	opts = append(opts, agent.Toolset(a.tools...))
	return lm, opts, nil
}

// seed appends the entries of the seeders to log if log has no
// entries. It runs the seeders in order, and appends all of their
// entries at once, so a failed seeder leaves the log empty.
func (a *Assembly) seed(ctx context.Context, log *session.Log) error {
	if len(log.Entries()) > 0 {
		return nil
	}
	seeders := a.h.seeds
	if len(seeders) == 0 {
		seeders = []Seeder{DefaultSeed}
	}

	var entries []session.Entry
	for _, build := range seeders {
		if build == nil {
			continue
		}
		next, err := build(ctx, a)
		if err != nil {
			return fmt.Errorf("harness: build the seed: %w", err)
		}
		entries = append(entries, next...)
	}
	if len(entries) == 0 {
		return nil
	}
	_, err := log.Append(ctx, entries...)
	return err
}
