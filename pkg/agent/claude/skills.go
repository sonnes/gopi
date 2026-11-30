package claude

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/internal/cliagent"
	"github.com/sonnes/gopi/pkg/agent/internal/defsdir"
	"github.com/sonnes/gopi/pkg/def"
)

// skillCache sets the cache of the skill lists. The driver gives each
// agent its cache, so a start of a session fills the list of
// [driver.Skills].
func skillCache(c *cliagent.SkillCache) Option {
	return func(cfg *config) { cfg.skills = c }
}

// listSkills returns the skills of cfg from the cache, or starts the
// CLI of cfg and reads its initialize response. The list fails if the
// CLI does not answer in [listTimeout].
func listSkills(ctx context.Context, cfg config) ([]agent.Skill, error) {
	key, err := skillKey(cfg)
	if err != nil {
		return nil, fmt.Errorf("claude: list skills: %w", err)
	}
	list, err := cfg.skills.Get(ctx, key, func() ([]agent.Skill, error) {
		return startForSkills(ctx, cfg)
	})
	if err != nil {
		return nil, fmt.Errorf("claude: list skills: %w", err)
	}
	return list, nil
}

// skillKey returns the key of the skill list of cfg. The CLI reads the
// skills of each folder of --add-dir, so the key has the AddDirs.
func skillKey(cfg config) (cliagent.SkillKey, error) {
	defs, err := defsdir.Name(cfg.set, cfg.enc)
	if err != nil {
		return cliagent.SkillKey{}, err
	}
	return cliagent.NewSkillKey(cfg.Dir, defs, cfg.AddDirs), nil
}

// startForSkills starts the CLI of cfg, and returns the skills of its
// initialize response.
func startForSkills(ctx context.Context, cfg config) ([]agent.Skill, error) {
	args, err := startArgs(cfg, "")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	proc, err := launch(cliCommand(cfg, args), nil, nil, nil, nil)
	if err != nil {
		return nil, err
	}
	body, err := proc.initialize(ctx)
	// A list keeps no session, so the CLI stops at once.
	proc.terminate()
	if err != nil {
		return nil, err
	}
	return cliSkills(body, cfg.set)
}

// cliSkills returns the skills of set, then each command of the
// initialize response body that set does not name, with the scope
// [agent.ScopeClaude]. A command that the CLI ships is
// [agent.Skill.Builtin].
func cliSkills(body json.RawMessage, set def.Set) ([]agent.Skill, error) {
	var resp initResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, err
	}
	cli := make([]agent.Skill, 0, len(resp.Commands))
	for _, c := range resp.Commands {
		if c.Name == "" {
			continue
		}
		cli = append(cli, agent.Skill{
			Name:        c.Name,
			Description: c.Description,
			Builtin:     c.Builtin,
		})
	}
	return cliagent.MergeSkills(set, cli, agent.ScopeClaude), nil
}
