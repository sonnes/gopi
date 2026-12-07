package codex

import (
	"context"
	"slices"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/internal/cliagent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/permission"
)

// Driver returns an [agent.Driver] that starts a Codex agent for each
// session. Its Start calls [Durable] with the config of the session and
// opts. The driver keeps the skill list of each folder and set for
// [cliagent.SkillTTL].
func Driver(opts ...Option) agent.Driver {
	return driver{
		opts:   opts,
		skills: &cliagent.SkillCache{},
	}
}

type driver struct {
	opts   []Option
	skills *cliagent.SkillCache
}

// options returns the options of the driver, then the option of its
// skill cache.
func (d driver) options() []Option {
	return append(slices.Clip(d.opts), skillCache(d.skills))
}

// Skills implements [agent.SkillLister]. The list is the skills of the
// definitions of c, then each enabled skill of skills/list that they do
// not name, with the scope [agent.ScopeCodex]. For a list that is not
// in the cache, Skills starts the app server, gives it the folder of
// the definitions with skills/extraRoots/set, and asks skills/list for
// the Dir of c. It starts no thread, so it makes no model call. The list
// fails if the app server does not answer in 30 seconds.
func (d driver) Skills(ctx context.Context, c agent.Config) ([]agent.Skill, error) {
	cfg, err := newConfigs(c, d.options()).Get(ctx, true)
	if err != nil {
		return nil, err
	}
	return listSkills(ctx, cfg)
}

// ListModels starts the app server, and lists the models that the CLI
// serves to its login with model/list. The options of the driver choose
// the binary and the environment. The list skips a hidden model, and
// puts the default model first. A catalog calls it from
// FetchDriverModels.
func (d driver) ListModels(ctx context.Context) ([]ai.Model, error) {
	return listModels(ctx, newOptions(d.opts))
}

// CLI implements [agent.CLIDriver].
func (d driver) CLI() string { return cliName }

// Start starts the durable agent of the session c.SessionID.
func (d driver) Start(ctx context.Context, c agent.Config) (agent.Runner, error) {
	a, err := Durable(ctx, c, d.options()...)
	if err != nil {
		return nil, err
	}
	return a, nil
}

// permissions returns the approval policy and the sandbox of the Mode
// of c. The package doc gives the reason for each pair. In
// [permission.Bypass] and with no Mode, a limit on writes or the fence
// of the Limits gives the workspace-write sandbox, so the commands
// write only in the roots.
func permissions(c agent.Config) (approvalPolicy, sandboxMode) {
	limited := c.Limits.BlockWritesOutside || c.Limits.Fence
	switch c.Mode {
	case permission.Default:
		return approvalUntrusted, sandboxReadOnly
	case permission.AcceptEdits:
		return approvalOnRequest, sandboxWorkspaceWrite
	case permission.Bypass:
		if limited {
			return approvalNever, sandboxWorkspaceWrite
		}
		return approvalNever, sandboxDangerFullAccess
	}
	policy := approvalNever
	if c.Approve != nil {
		policy = approvalUntrusted
	}
	if limited {
		return policy, sandboxWorkspaceWrite
	}
	return policy, ""
}

// guarded reports if c has a check of each call: a Deny rule, or a
// BeforeTool hook. The agent then runs the checks at each approval
// request, and the policy "untrusted" makes the CLI ask about each
// command and each file change.
func guarded(c agent.Config) bool {
	hook := slices.ContainsFunc(c.Hooks, func(h agent.Hook) bool {
		_, ok := h.(agent.BeforeToolHook)
		return ok
	})
	return len(c.Deny) > 0 || hook
}

// answerPolicy returns the policy of gopi that answers each approval
// request of a guarded config c after its hooks: the Deny rules, the
// Limits, and the roots of c, in the Mode of c. With no Mode, the policy
// is [permission.Default], so a call that the mode default of gopi asks
// about goes to the approve function.
func answerPolicy(c agent.Config) permission.Policy {
	mode := c.Mode
	if mode == "" {
		mode = permission.Default
	}
	return permission.Policy{
		Mode:   mode,
		Rules:  permission.Rules{Deny: c.Deny},
		Limits: c.Limits,
		Dir:    c.Dir,
		Roots:  append([]string{"."}, c.AddDirs...),
	}
}
