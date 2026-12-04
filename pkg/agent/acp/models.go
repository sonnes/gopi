package acp

import (
	"context"
	"os"
	"time"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
)

// listTimeout is how long ListModels waits for the agent.
const listTimeout = 30 * time.Second

// listDir returns the working directory of the session of ListModels.
// Tests replace it.
var listDir = os.Getwd

// ListModels implements [ai.ModelLister]. It starts the agent, opens a
// new session in the working directory of the caller, and lists the
// models of the session, with the current model first. If the session
// has the config option "model", the list has its values, the IDs that
// Config.Model sets. Otherwise the list has the available models. ACP has no call
// that lists the models without a session. The session sends no prompt,
// so it makes no model call. The list fails if the agent does not
// answer in 30 seconds.
func (d driver) ListModels(ctx context.Context) ([]ai.Model, error) {
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	dir, err := listDir()
	if err != nil {
		return nil, err
	}
	cfg := config{
		Config:  agent.Config{Dir: dir},
		options: d.opts,
	}
	c, err := startProcess(cfg)
	if err != nil {
		return nil, err
	}
	defer c.kill()
	if _, err := c.initialize(ctx, d.opts.authMethod()); err != nil {
		return nil, err
	}
	params := sessionParams{
		Cwd:        dir,
		MCPServers: mcpServers(nil),
	}
	var res sessionResult
	if err := c.call(ctx, methodNew, params, &res); err != nil {
		return nil, err
	}
	if list, ok := configModels(res); ok {
		return list, nil
	}
	if res.Models == nil {
		return nil, nil
	}
	return models(*res.Models), nil
}

// configModels returns the models of the config option "model" of res,
// with the current value first, and reports false if res has no such
// option. A model takes each value of the option "thought_level" that
// the models of res list as "<model>-<value>", as the Antigravity CLI
// does. So the list has the IDs that Config.Model and Config.Effort set.
func configModels(res sessionResult) ([]ai.Model, bool) {
	model, ok := option(res.ConfigOptions, configModel)
	if !ok {
		return nil, false
	}
	efforts, _ := option(res.ConfigOptions, configEffort)
	listed := make(map[string]bool)
	if res.Models != nil {
		for _, info := range res.Models.AvailableModels {
			listed[info.ModelID] = true
		}
	}
	var out []ai.Model
	for _, v := range model.Options {
		m := ai.Model{
			ID:   v.Value,
			Name: v.Name,
		}
		for _, e := range efforts.Options {
			if listed[v.Value+"-"+e.Value] {
				m.ThinkingLevels = append(m.ThinkingLevels, ai.ThinkingLevel(e.Value))
			}
		}
		m.Reasoning = len(m.ThinkingLevels) > 0
		if v.Value == model.CurrentValue {
			out = append([]ai.Model{m}, out...)
			continue
		}
		out = append(out, m)
	}
	return out, true
}

// option returns the config option of the category name in options,
// or else the option with the id name, and reports whether options has
// one. ACP v1 makes the category optional, and the Antigravity CLI gives
// each option the same id and category.
func option(options []configOption, name string) (configOption, bool) {
	for _, o := range options {
		if o.Category == name {
			return o, true
		}
	}
	for _, o := range options {
		if o.ID == name {
			return o, true
		}
	}
	return configOption{}, false
}

// models returns the models of m, with the current model first.
func models(m sessionModel) []ai.Model {
	var out []ai.Model
	for _, info := range m.AvailableModels {
		model := ai.Model{
			ID:   info.ModelID,
			Name: info.Name,
		}
		if info.ModelID == m.CurrentModelID {
			out = append([]ai.Model{model}, out...)
			continue
		}
		out = append(out, model)
	}
	return out
}
