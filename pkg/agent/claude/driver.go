package claude

import (
	"context"
	"slices"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/internal/cliagent"
	"github.com/sonnes/gopi/pkg/ai"
)

// Driver returns an [agent.Driver] that starts a Claude Code agent for
// each session. Its Start calls [Durable] with the config of the
// session and opts. The driver keeps the skill list of each folder,
// set, and list of AddDirs for [cliagent.SkillTTL], and each start of
// the CLI of a session makes the list new.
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

// ListModels starts the CLI with the options of the driver, and returns
// the models that the initialize response lists: each alias that
// --model takes, such as "opus", then each full ID that an alias
// resolves to. The CLI makes no model call, but it starts as for a run,
// so the hooks of its settings run, such as a SessionStart hook. A
// catalog calls it from FetchDriverModels.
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

// Skills implements [agent.SkillLister]. The list is the skills of the
// definitions of c, then each command of the CLI that they do not name,
// with the scope [agent.ScopeClaude]. A command can be a skill of
// ~/.claude, of a plugin, or of the CLI itself.
//
// For a list that is not in the cache, Skills starts the CLI with the
// arguments of a session start and the folder of the definitions, and
// reads the commands of the initialize response. The CLI sends no
// prompt, so it makes no model call. The hooks of its settings run, such
// as a SessionStart hook. The list fails if the CLI does not answer in
// 30 seconds.
func (d driver) Skills(ctx context.Context, c agent.Config) ([]agent.Skill, error) {
	cfg, err := newConfigs(c, d.options()).Get(ctx, true)
	if err != nil {
		return nil, err
	}
	return listSkills(ctx, cfg)
}
