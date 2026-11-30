package codex

import (
	"context"
	"fmt"
	"strings"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/internal/cliagent"
	"github.com/sonnes/gopi/pkg/agent/internal/defsdir"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/def"
)

// methodSkillsList lists the skills that a thread in a folder can call.
const methodSkillsList = "skills/list"

// skillsListParams is the parameters of skills/list. No folder means
// the folder of the app server.
type skillsListParams struct {
	Cwds []string `json:"cwds,omitempty"`
}

// skillsListResult is the result of skills/list: the skills of each
// folder.
type skillsListResult struct {
	Data []struct {
		Cwd    string        `json:"cwd"`
		Skills []listedSkill `json:"skills"`
	} `json:"data"`
}

// listedSkill is one skill of skills/list. A skill that the config of
// the user turns off is not enabled.
type listedSkill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`
}

// skillCache sets the cache of the skill lists. The driver gives each
// agent its cache, so a run fills the list of [driver.Skills].
func skillCache(c *cliagent.SkillCache) Option {
	return func(cfg *config) { cfg.skills = c }
}

// listSkills returns the skills of cfg from the cache, or starts the
// app server of cfg and asks skills/list. The list fails if the app
// server does not answer in [listTimeout].
func listSkills(ctx context.Context, cfg config) ([]agent.Skill, error) {
	key, err := skillKey(cfg)
	if err != nil {
		return nil, fmt.Errorf("codex: list skills: %w", err)
	}
	list, err := cfg.skills.Get(ctx, key, func() ([]agent.Skill, error) {
		return startForSkills(ctx, cfg)
	})
	if err != nil {
		return nil, fmt.Errorf("codex: list skills: %w", err)
	}
	return list, nil
}

// skillKey returns the key of the skill list of cfg. skills/list reads
// no folder of AddDirs, so the key has none.
func skillKey(cfg config) (cliagent.SkillKey, error) {
	defs, err := defsdir.Name(cfg.set, cfg.enc)
	if err != nil {
		return cliagent.SkillKey{}, err
	}
	return cliagent.NewSkillKey(cfg.Dir, defs, nil), nil
}

// startForSkills starts the app server of cfg, and asks skills/list.
func startForSkills(ctx context.Context, cfg config) ([]agent.Skill, error) {
	skillRoot, _, err := writeDefs(cfg)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	pipes, err := start(appServer(cfg))
	if err != nil {
		return nil, err
	}
	conn := dial(pipes, nil, cfg.Dir)
	conn.set = cfg.set
	list, err := askSkills(ctx, conn, skillRoot)
	if err != nil {
		conn.kill()
		return nil, err
	}
	conn.close()
	return list, nil
}

// askSkills initializes conn, gives it the folder of the gopi skills,
// and asks skills/list.
func askSkills(ctx context.Context, conn *conn, skillRoot string) ([]agent.Skill, error) {
	if err := conn.initialize(ctx); err != nil {
		return nil, err
	}
	if err := conn.setSkillRoot(ctx, skillRoot); err != nil {
		return nil, err
	}
	return conn.listSkills(ctx)
}

// listSkills asks skills/list for the folder of conn, and returns the
// gopi skills of conn, then each enabled skill that they do not name,
// with the scope [agent.ScopeCodex].
func (c *conn) listSkills(ctx context.Context) ([]agent.Skill, error) {
	var params skillsListParams
	if c.dir != "" {
		params.Cwds = []string{c.dir}
	}
	var res skillsListResult
	if err := c.call(ctx, methodSkillsList, params, &res); err != nil {
		return nil, err
	}
	var cli []agent.Skill
	for _, entry := range res.Data {
		for _, s := range entry.Skills {
			if !s.Enabled || s.Name == "" {
				continue
			}
			cli = append(cli, agent.Skill{
				Name:        s.Name,
				Description: s.Description,
			})
		}
	}
	return cliagent.MergeSkills(c.set, cli, agent.ScopeCodex), nil
}

// sessionSkills returns the skills that a user of the session of c can
// call, for the input of a run. The gopi set is enough, unless the
// first text calls a skill that the set does not name. Then the list
// comes from the cache, or from skills/list, which fills the cache. If
// skills/list fails, the list is the gopi set, and the text stays as
// the user wrote it.
func (c *conn) sessionSkills(ctx context.Context, input []ai.Content, cache *cliagent.SkillCache) []agent.Skill {
	if c.skills != nil {
		return c.skills
	}
	gopi := cliagent.MergeSkills(c.set, nil, "")
	if !callsOther(input, c.set) {
		return gopi
	}
	list, err := cache.Get(ctx, c.skillKey, func() ([]agent.Skill, error) {
		return c.listSkills(ctx)
	})
	if err != nil {
		return gopi
	}
	c.skills = list
	return list
}

// callsOther reports whether the first text of input starts with "/"
// and does not call a skill of set.
func callsOther(input []ai.Content, set def.Set) bool {
	for _, c := range input {
		t, ok := c.(ai.Text)
		if !ok {
			continue
		}
		if !strings.HasPrefix(t.Text, "/") {
			return false
		}
		_, _, known := set.Slash(t.Text)
		return !known
	}
	return false
}
