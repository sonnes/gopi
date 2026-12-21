// Package plugin adds parts to each session of an agent, on each
// driver: sections of the prompt, folders to write, permission rules,
// tools, hooks, and a switch for the native memory of a CLI. A plugin
// binds at each start of an agent, so it sees the session that starts.
//
// A plugin is stateless. It keeps no state for a session between two
// starts or two runs. It reads what the session has from the state of
// the session: [Session.State] at the bind, and the state that each
// hook gets. A resumed session then gives a plugin the same facts as
// the session that wrote the log.
//
// A caller must obey these rules:
//
//   - The harness and the host bind the plugins of their Plugins
//     option. A program with no harness and no host calls [Bind] and
//     merges the parts into the config of its driver.
//   - A hook of a part is at host points or at points of the loop,
//     never both. [Bind] refuses a hook at both.
//
// The reasons are in docs/concepts/plugin/plugin.md.
package plugin

import (
	"context"
	"fmt"
	"slices"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/session"
	"github.com/sonnes/gopi/pkg/tool"
)

// Plugin adds [Parts] to each session.
type Plugin interface {
	// Name names the plugin in an error.
	Name() string
	// Bind runs at each start of an agent. It returns the zero Parts if
	// the session has no use for the plugin. An error fails the start.
	Bind(ctx context.Context, s Session) (Parts, error)
}

// Session is what a plugin knows about one session at a start of its
// agent.
type Session struct {
	// ID is the ID of the session. It is "" for a session that no store
	// keeps.
	ID string
	// Dir is the working directory of the agent.
	Dir string
	// Agent is the actor of the entries that the agent writes, as
	// [agent.Config.EntryActor] gives it.
	Agent session.Actor
	// State is the state of the agent over the log of the session
	// before the start. A new session has the zero State.
	State agent.State
}

// Parts are the additions of one plugin, or of each plugin of a
// [Bind], to one session. A new kind of part is a new field, so a
// plugin that exists keeps working.
type Parts struct {
	// Sections returns sections of the system prompt. They go after the
	// other sections of the agent.
	Sections agent.SystemFunc
	// Dirs are folders that the agent can read and write. They go after
	// the AddDirs of the config.
	Dirs []string
	// Allow are Allow rules, so a call that a rule matches asks no
	// person. [agent.Config] has no Allow rules, so the harness and the
	// host check them.
	Allow []string
	// Deny are Deny rules. They go after the Deny rules of the config.
	Deny []string
	// Tools go after the tools of the config.
	Tools []tool.Tool
	// Hooks go after the hooks of the config. A host calls a hook at a
	// host point itself, for each driver, and gives the driver the
	// other hooks.
	Hooks []agent.Hook
	// NoNativeMemory turns off the memory that a CLI keeps on its own,
	// as [agent.Config.NoNativeMemory] says.
	NoNativeMemory bool
}

// Bind binds each plugin to s, in order, and returns their parts
// merged in the same order:
//
//   - Sections returns the sections of each plugin, in order. It is nil
//     if no plugin has sections.
//   - Dirs, Allow, Deny, Tools, and Hooks are the lists of each plugin,
//     one after the other.
//   - NoNativeMemory is true if a plugin sets it.
//
// Bind refuses a hook of a part that implements no point, or a host
// point and a point of the loop, because a host calls one part of such
// a hook and the driver the other. An error names the plugin.
func Bind(ctx context.Context, s Session, plugins ...Plugin) (Parts, error) {
	var (
		out      Parts
		sections []named
	)
	for _, p := range plugins {
		parts, err := p.Bind(ctx, s)
		if err == nil {
			err = agent.CheckHooks(parts.Hooks, agent.AllPoints...)
		}
		if err != nil {
			return Parts{}, fmt.Errorf("plugin %q: %w", p.Name(), err)
		}
		out.Dirs = append(out.Dirs, parts.Dirs...)
		out.Allow = append(out.Allow, parts.Allow...)
		out.Deny = append(out.Deny, parts.Deny...)
		out.Tools = append(out.Tools, parts.Tools...)
		out.Hooks = append(out.Hooks, parts.Hooks...)
		out.NoNativeMemory = out.NoNativeMemory || parts.NoNativeMemory
		if parts.Sections != nil {
			sections = append(sections, named{
				name: p.Name(),
				fn:   parts.Sections,
			})
		}
	}
	if len(sections) > 0 {
		out.Sections = join(sections)
	}
	return out, nil
}

// named is the sections function of one plugin.
type named struct {
	name string
	fn   agent.SystemFunc
}

// join returns a function that gives the sections of each function of
// all, in order. An error names its plugin.
func join(all []named) agent.SystemFunc {
	all = slices.Clip(all)
	return func(ctx context.Context) ([]ai.Section, error) {
		var out []ai.Section
		for _, n := range all {
			s, err := n.fn(ctx)
			if err != nil {
				return nil, fmt.Errorf("plugin %q: %w", n.name, err)
			}
			out = append(out, s...)
		}
		return out, nil
	}
}

// JoinSections returns a function that gives the sections of first,
// then the sections of more. A nil function gives no sections. It
// returns nil if both are nil. The harness and the host put the
// sections of the plugins after their own with it.
func JoinSections(first, more agent.SystemFunc) agent.SystemFunc {
	if first == nil {
		return more
	}
	if more == nil {
		return first
	}
	return func(ctx context.Context) ([]ai.Section, error) {
		a, err := first(ctx)
		if err != nil {
			return nil, err
		}
		b, err := more(ctx)
		if err != nil {
			return nil, err
		}
		return append(slices.Clip(a), b...), nil
	}
}
