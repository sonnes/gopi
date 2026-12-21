---
title: Plugin
description: How a stateless plugin adds sections, folders, rules, tools, and hooks to each session, and how the harness and a host apply them to each driver.
package: pkg/plugin, pkg/harness, pkg/host
read_when:
  - You add a feature that needs prompt text, a folder, a rule, and a hook together
  - You add a plugin to a host or to a harness
  - A plugin fails the start of an agent
---

# Plugin

A plugin adds parts to each session of an agent, on each driver: sections of the system prompt, folders that the agent writes, Allow and Deny rules, tools, hooks, and a switch for the native memory of a CLI. The parts of one plugin come together from one `Bind`, which gets the session with the [state](../agent/state.md) of its log.

```mermaid
flowchart TD
  accTitle: How a host applies its plugins at a start of an agent
  accDescr: At each start, the host builds the state of the log and binds each plugin. It keeps the Allow and Deny rules and the hooks at a host point. It merges the other parts into the config of the driver, and starts the driver.
  start([start of an agent]) --> state[state of the log]
  state --> bind[Bind of each plugin, in order]
  bind --> keep[the host keeps: Allow and Deny rules, hooks at a host point]
  bind --> merge[the config gets: sections, folders, Deny rules, tools, loop hooks]
  merge --> driver[Driver.Start]
  keep --> send[Send: BeforeInput]
  keep --> finish[end of a run: AfterRun]
```

## Design

- A plugin is stateless. `Bind` and each hook read the state of the session, such as [Seen](../agent/seen.md), and the plugin keeps nothing between two starts or two runs. A restart, a resume, and a failed start then give a plugin the same facts as the log.
- A plugin binds at each start of an agent, so it sees the session that starts. An edit of what the plugin reads reaches the next start.
- One plugin gives all of its parts together. A feature can need a section, a hook, and a folder, and the three must agree on the folder.
- A new kind of part is a new field of `Parts`, so a plugin that exists keeps working.
- The host merges the parts into the agent config before `Driver.Start`, so a driver sees only fields that it already reads. The harness merges them into the config of its call.
- The agent config has no Allow rules, so the host and the harness check them. A write in a folder of a plugin then asks no person.
- A hook at a host point, `BeforeInput` or `AfterRun`, runs in the host and not in the driver. Each driver then gets it, also Codex and agy, which cannot call most points of the loop. The host gives the driver only the hooks at points of the loop.
- A driver of a CLI refuses a hook at a host point, and the ACP driver counts each hook of its config to pick the mode of the agent. The host keeps the host points out of the config, so a plugin does not change the mode of agy.
- A hook is at host points or at points of the loop, not both, so no point runs twice. `Bind` refuses a hook at both, and the error names the plugin.
- The harness with no host runs the host points around each run of the agent. A subagent works for its parent, so the harness binds no plugin to it and gives it no hook at a host point.
- `ToolNames` does not remove a tool of a plugin, because the caller picks the plugin.

## Map

| Task                                               | File                     |
| -------------------------------------------------- | ------------------------ |
| Change the parts or `Bind`                         | `pkg/plugin/plugin.go`   |
| Change where the host binds and merges the parts   | `pkg/host/session.go`    |
| Change when the host calls the host points         | `pkg/host/run.go`        |
| Change where the harness binds and merges the parts | `pkg/harness/plugin.go` |
| Change the host points or their input              | `pkg/agent/hostpoint.go` |

## Related Concepts

- [Host](../host/host.md)
- [Harness](../harness/harness.md)
- [Loop](../agent/loop.md)
- [Seen](../agent/seen.md)
- [Driver](../agent/driver.md)
- [Permission](../permission/permission.md)
- [Memory](../memory/memory.md)
