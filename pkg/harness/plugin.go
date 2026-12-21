package harness

import (
	"context"
	"fmt"
	"slices"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/plugin"
)

// Plugins adds plugins to each agent of [Harness.New] and
// [Harness.Start]. At each call, the harness binds each plugin to the
// session, in order, with the state of the log before the call, and
// merges the parts into the config of the call:
//
//   - Sections go after the sections of the config.
//   - Dirs go after AddDirs, so they are roots of the permission policy
//     and of the fence of [Fence].
//   - Allow goes after the rules of [Allow], and Deny after the Deny
//     rules of the config.
//   - Tools go after the Tools of the config. If the config has
//     ToolNames, the name of each tool of a part goes after them, so
//     ToolNames keeps the tools of the plugins.
//   - Hooks go after the Hooks of the config. The agent runs a hook at
//     a host point around each run, because no host runs it.
//   - NoNativeMemory is true if the config or a part sets it.
//
// A subagent works for its parent, so the plugins do not bind to it,
// and it gets no hook at a host point. It keeps the other parts that it
// gets from the config of its parent. An error of a bind fails the
// call, and names the plugin.
func Plugins(ps ...plugin.Plugin) Option {
	return func(h *Harness) { h.plugins = append(h.plugins, ps...) }
}

// bindPlugins binds the plugins of h to the session id of the call,
// with the state st of its log, and merges their parts into the config and
// the Allow rules of h. Then h has no plugins, so a later step of the
// call binds none.
func (h *Harness) bindPlugins(ctx context.Context, id string, st agent.State) error {
	if len(h.plugins) == 0 {
		return nil
	}
	dir, err := h.workDir()
	if err != nil {
		return err
	}
	s := plugin.Session{
		ID:    id,
		Dir:   dir,
		Agent: h.cfg.EntryActor(),
		State: st,
	}
	parts, err := plugin.Bind(ctx, s, h.plugins...)
	if err != nil {
		return fmt.Errorf("harness: %w", err)
	}
	h.plugins = nil

	c := h.cfg
	c.AddDirs = append(slices.Clip(c.AddDirs), parts.Dirs...)
	c.Deny = append(slices.Clip(c.Deny), parts.Deny...)
	c.Tools = append(slices.Clip(c.Tools), parts.Tools...)
	if c.ToolNames != nil {
		for _, t := range parts.Tools {
			c.ToolNames = append(slices.Clip(c.ToolNames), t.Info().Name)
		}
	}
	c.Hooks = append(slices.Clip(c.Hooks), parts.Hooks...)
	c.Sections = plugin.JoinSections(c.Sections, parts.Sections)
	c.NoNativeMemory = c.NoNativeMemory || parts.NoNativeMemory
	h.cfg = c
	h.allow = append(slices.Clip(h.allow), parts.Allow...)
	return nil
}
