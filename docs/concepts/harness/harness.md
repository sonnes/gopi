---
title: Harness
description: How a harness assembles a coding agent from options, the config of a session, its definition sources, and a catalog, on each call.
package: pkg/harness
read_when:
  - You build a coding agent with instructions, skills, subagents, and permissions
  - You build one agent for each session of many repositories
  - An agent reads an agents file or a skill that you do not expect
  - A resumed session runs on the wrong model
---

# Harness

A harness holds the builders of a coding agent: a catalog, the user folder, the [tool list](../tool/tool-list.md), the Allow rules, a prompt builder, and the seeders. Each call of `New` or `Start` takes the config of one session, reads the [definitions](../def/definition.md) and the agents files of its project again, and resolves one assembly.

```mermaid
flowchart TD
  accTitle: One call of a harness
  accDescr: Each call resolves the spec, reads the files of the project, loads the definitions, and builds the tools into an assembly. The assembly gives the agent its prompt and its permission hook, and seeds an empty log.
  call([New or Start]) --> spec[the spec: the config, or the session value]
  spec --> read[the definitions: the Defs of the config, then DefsDirs from the git root down to Dir]
  read --> tools[the tools: Toolset in order, each Binder bound to the assembly]
  tools --> asm[Assembly]
  asm --> sys[agent.System, from the prompt builder]
  asm --> hook[the permission hook, first]
  asm --> seed[the seeders, if the log is empty]
```

## Design

- The options of `New` set how the harness builds each agent. The config of a call holds the settings of one session, as for each [driver](../agent/driver.md), so the harness is a driver. A call works on a copy of the harness, so one harness serves many sessions at the same time. The cost: no single value holds the builders to print or to load from a file.
- The harness reads the files of its repository, as a CLI does: `CLAUDE.md`, `AGENTS.md`, and the folders of `DefsDirs` (`.claude/` by default) of each folder from the git root down to `Dir`. A project agent or skill wins a name clash, as in Claude Code, so the caller gives only extra definitions. The cost: the harness reads no folder below `Dir`, so the `AGENTS.md` of a repository inside `Dir` stays unread.
- The harness reads no user folder on its own. A caller that wants `~/.claude` puts it first in `Defs`, and gives its `CLAUDE.md` with `AgentsFiles`, which go before the files of the project, as the user files of a CLI do. A harness session then reads nothing of the home folder of the process unless the caller asks for it.
- The harness assembles on each call and caches nothing. An edit to an agents file or a skill then reaches the next agent. A source that is slow caches on its own, because only it knows when its data changes.
- The agent calls the prompt builder before each model call, so a resumed session gets the definitions that the sources give now, as a section change after the history.
- The harness sets the permission hook first and `agent.System` and `agent.Store` after the agent options of the caller. A hook of the caller then sees only the calls that the rules let run, and the prompt of the harness and the store of the config win.
- The harness binds its [plugins](../plugin/plugin.md) once at each call, before it assembles, so the parts reach the policy, the sandbox, the prompt, and the tools as fields of the config. With no host, the agent runs the host points of the plugins around each run. A subagent gets no plugin and no hook at a host point, because it works for its parent, not for a person.
- The harness adds no tool of its own. Each tool comes from `Toolset`, and a `Binder` binds to each assembly, so one harness serves sessions with different folders, skills, and subagents.
- The default sandbox of a `Sandboxed` tool has no fence, so the harness runs on each OS. The [permission policy](../permission/permission.md) asks before a call outside `Dir` and `AddDirs`. `Fence` turns on the workspace fence, which runs only on macOS. On another OS, an assembly with `Fence` fails with a message that names `Sandbox`.

## Map

| Task                                              | File                         |
| ------------------------------------------------- | ---------------------------- |
| Change the steps of one call                      | `pkg/harness/harness.go`     |
| Change how a call binds the plugins               | `pkg/harness/plugin.go`      |
| Change how an assembly loads definitions and tools | `pkg/harness/assembly.go`    |
| Change the folders and the agents files of a project | `pkg/harness/project.go`   |
| Change how a tool binds, or the default sandbox   | `pkg/harness/bind.go`        |
| Change the default prompt or the default seed     | `pkg/harness/prompt.go`      |
| Change how a SKILL.md or an agent file is parsed  | `pkg/def/`                   |
| Change the flags or the folders that `gopi` gives to the host and the harness | `cmd/gopi/main.go` |

## Related Concepts

- [Definition](../def/definition.md)
- [Skill](skill.md)
- [Agent Tool](agent-tool.md)
- [Permission](../permission/permission.md)
- [Catalog](../catalog/catalog.md)
- [Section](../agent/section.md)
- [Value](../session/value.md)
