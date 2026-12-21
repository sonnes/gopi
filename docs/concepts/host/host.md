---
title: Host
description: How a host keeps the sessions of any gopi agent for a Go program, each with an ID, a session config, and a session status that survive a restart.
package: pkg/host
read_when:
  - You run sessions of agents in a Go program
  - A session has a wrong session status after a restart
  - A tool call waits and no one answers it
---

# Host

A host keeps the sessions of gopi agents for a Go program. The program creates it with a session config, and sends it user events by its ID: a message, an interrupt, or a confirmation. The [driver](../agent/driver.md) of its model spec starts the agent.

```mermaid
flowchart LR
  accTitle: The parts of a hosted session
  accDescr: Send starts the agent if no agent runs. A tool call waits for Confirm. The session changes go to Host.Events, and the agent events go to Host.Stream.
  send([Send]) --> start[Driver.Start, if no agent runs]
  start --> run[one run at a time]
  run -- a call waits --> confirm([Confirm])
  confirm --> run
  run -- agent events --> stream[Host.Stream]
  run -- session changes --> events[Host.Events]
```

## Design

- The host gives its [tool list](../tool/tool-list.md) to each driver, and the config of a session picks a subset by name. The config keeps names and not tools, because a tool is code.
- A session is a resource with an ID, and a caller holds no handle. The host knows each session of the store, also one with no agent, so a read never asks if one runs.
- If a config has no ID, the host makes one with the function of `IDs`, or a UUIDv4 without it. A caller with its own form of ID gives its function, so its records and its sessions have one form.
- The user events and the names of the session status come from [Claude Managed Agents](https://web.archive.org/web/20261017131318/https://platform.claude.com/docs/en/managed-agents/events-and-streaming).
- `Create`, `Update`, and `Call` build the agent config with one function, which runs one check of the session config: the model, the effort, the mode, the rules, and the tool names. A bad config then fails the call with `ErrInvalid`, and not the next start of the agent.
- The host passes `Defs`, the agent name, the preloaded skills, and the skill limit to the driver, and never loads the definitions. Each driver applies the [agent file](../def/agent-file.md) at each start. The model is required, because it picks the driver before the start.
- `Create` keeps the session config, and each start of the agent reads it, so a session keeps its agent, its model, and its folder after a restart.
- The session config holds no prompt. The driver calls the function of `Sections` before each run, and sends only the [sections](../agent/section.md) that changed. A prompt depends on a state that changes during a session, so a stored copy goes stale.
- `Fork` makes a session whose log starts with the entries of another session, and starts no agent. The entries keep their IDs, so a caller can find each entry of the fork in its source. A CLI agent then forks the conversation of its CLI, as [CLI agent](../agent/cli-agent.md) says. A harness agent reads the copied log. The agent of another CLI starts with no history, so the application must give it the history. If a write fails, `Fork` removes the session from the store, so no half-made session stays.
- `Open` makes each session that ran or waited idle, with the stop reason `restarted`, because no agent outlives a restart.
- A run or a start that fails with `agent.ErrNoConversation` ends with the stop reason `lost`. The CLI lost its conversation, and the next run starts with an empty context. A caller can then give the next run the context again, for example with a summary. After `lost`, the host starts no held message and no wake, because the conversation is gone. `TakeHeld` gives the held messages back, so the caller can send them to a new session.
- `Release` stops the agent of an idle session, and `IdleTimeout` does it after an idle time. The agent of a CLI then frees its process, and the next message starts the agent again from the session config. An agent that ran to `Close` lost, because each idle session then kept a CLI process alive. A session that runs a child in the background keeps its agent. A session with an open background task, such as a build or a wakeup of the Claude Code agent, keeps its agent until the task ends or `HoldLimit` passes, 4 hours by default. A release that ignored the tasks lost, because the close of the CLI stopped each build and each wakeup in the middle. `EndBackground` stops the agent of an idle session that has open work, for the stop of a person.
- The end of each run sets the cache state of the session from the last model call of the run. The sum in `Usage` counts the context once for each call, so it does not give the size of the next call. A caller then knows when the prompt cache expires, and how much a call after that time writes again.
- The TTL of the cache comes from the cache writes of the last call, then from the TTL that the session has, then from the agent. A call that reads the cache and writes none keeps the TTL of the last write, because the provider keeps the time of the write. The host keeps the cache state in the stored session, so a restart keeps it.
- `Compact` with `TriggerIdle` marks a compaction that the caller starts on an idle session, and the compaction entry stores the trigger `idle` on each driver. The host gives the trigger on the context of the run, because `Runner.Compact` takes only the instructions, and a CLI reports its own trigger. `LastRunCompact` tells a caller that the context in the cache is the compacted one.
- The host applies its [plugins](../plugin/plugin.md) at each start of an agent, with the state of the log of the session, and calls the host points of their hooks for each driver. `BeforeInput` runs in `Send`, so its entries go before the message also when the message steers a run or waits. `AfterRun` runs once after each run, also after a failed start, before a held message starts, so the next run sees what it did.
- The person of a message is the actor of its first entry that is not ephemeral and has a user actor. The caller sets it with `session.By` on the entries of `Text`, so the log tells each person apart, and the host needs no option of its own for it.
- A message to a running session steers it, if the agent is a steerer. Otherwise the host holds the message for the end of the run, so a message is never lost.
- A call waits for its confirmation on a channel of its own, so calls wait at the same time and end in any order.
- The host checks the [permission rules](../permission/permission.md) of a session for each driver: the rules of the config, the rules of `Rules`, and the grants. One rule then matches the same calls on each driver that runs the rules hook. The driver gets only the Deny rules, to remove a tool.
- The host reads `Rules` at each checked call and keeps nothing, so an edit of a settings file reaches the next call. The cost: one read for each checked call. A read error blocks the call, so a broken settings file fails closed.
- A Deny rule or an Ask rule needs a `BeforeTool` hook, because a CLI runs a call that its mode allows with no approval request. The host adds the hook only to a session that can have such a rule. The Codex driver and the ACP driver run the hook in each mode, because they make the agent ask about each call when the session has a hook, and answer each question by the mode of gopi.
- The host keeps the exact rule of an `Always` decision as a grant in a session value, so the grant survives a restart and reaches each agent of the session. The agent gets the decision with no `Always`, so a CLI keeps no rule that the host cannot see. The exception is an ACP agent that offers only `allow_always`: an allow keeps a rule in the agent.
- A safety check and a call that an Ask rule matches have no exact rule, so a person decides each one.
- The hook and the agent can ask about one call. The host remembers each call that a person allowed in the run, so the person answers once.
- Each event of `Events` has the whole session, so a reader needs no history.
- Each `Events` and `Stream` call gives a copy of the state and each event after it, under one lock, so a reader gets no gap and no repeat. A stalled reader loses its stream, so it cannot hold the events in memory.
- Two hosts on one store must not run the same session, because their entries interleave in one log.
- `Call` runs one prompt on a driver and returns the last assistant message. It keeps no session: the agent writes to `session.Discard`, and `List` and `Events` never show it. A one-shot task, such as a title, then leaves no record and needs no cleanup. The cost: a call has no approvals, so the host denies each tool call that asks.
- `Close` cancels each running call and waits for it, so no driver outlives the host.

## Map

| Task                                                | File                    |
| --------------------------------------------------- | ----------------------- |
| Create, read, or list a session                     | `pkg/host/host.go`      |
| Change the check of a session config, or the agent config | `pkg/host/host.go` |
| Change the session status, or the recovery at Open  | `pkg/host/status.go`    |
| Change how the agent of a session starts or stops   | `pkg/host/session.go`   |
| Change how a start applies the plugins              | `pkg/host/session.go`   |
| Change how a message steers, waits, or runs         | `pkg/host/run.go`       |
| Change the cache state of a session                 | `pkg/host/cache.go`     |
| Change how a call waits for Confirm                 | `pkg/host/approval.go`  |
| Change how the rules and the grants decide a call   | `pkg/host/rules.go`     |
| Change how a reader gets the state and the events   | `pkg/host/hub.go`       |
| Change a one-shot call                              | `pkg/host/call.go`      |
| List the skills that a session of a config can call | `pkg/host/host.go`      |

## Related Concepts

- [Plugin](../plugin/plugin.md)
- [Driver](../agent/driver.md)
- [Child Session](child-session.md)
- [Section](../agent/section.md)
- [Definition](../def/definition.md)
- [Permission](../permission/permission.md)
