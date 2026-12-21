---
title: Loop
description: How an agent runs a model with tools until the work is done, and where a hook changes a run.
package: pkg/agent
read_when:
  - You build an agent over a model and tools
  - A run stops earlier or later than you expect
  - You change a model call, a tool call, or the stop of a run from a hook
  - You steer a run that is active
---

# Loop

An agent is the loop that runs a model with tools until the work is done. It stores each message in its [log](../session/log.md) as the message completes, then adds it to the history.

```mermaid
flowchart TD
  accTitle: The turns of one run
  accDescr: Each turn adds the new messages, calls the model, and runs the tool calls. A steer, a tool call, a follow-up, or a BeforeStop entry starts the next turn.
  run([Run: agent_start]) --> turn[turn_start]
  turn --> add[add the interrupted results, the system change, the new messages]
  add --> compact[compaction, if the view is at the limit]
  compact --> mc[BeforeCall, the model call with the view, AfterCall]
  mc --> before[BeforeTool for each call, in call order]
  before --> tools[run the calls: AfterTool, then store each result]
  tools --> tend[turn_end, then AfterTurn]
  tend --> steer{steer queue?}
  steer -- yes --> turn
  steer -- no --> calls{tool calls?}
  calls -- yes --> turn
  calls -- no --> follow{follow-up queue?}
  follow -- yes --> turn
  follow -- no --> stop{BeforeStop entries?}
  stop -- yes --> turn
  stop -- no --> fin([agent_end])
```

## Design

- The agent has an option for each setting that every call needs: `MaxTokens` and `Thinking`. A `BeforeCall` hook sets any other option of a call, such as `ai.Temperature` or `ai.CacheRetention`, in `Request.Options`. A new option in `pkg/ai` then needs no change here.
- The tool calls of one message run at the same time, so the slowest call sets the time of the turn. If a message calls a sequential tool, every call of the message runs in order.
- A Go error from a tool or a tool hook, or an unknown tool, becomes an error result, so the model can correct the call. A canceled or expired context stops the run, because the caller asked for it.
- A finished tool call runs whatever the stop reason, except a refusal. A provider can stop at the output cap after a complete call, and a call that does not run gives the model no result.
- Each hook point is its own interface, such as `BeforeToolHook`, so a hook at two points is one value, and a driver sees the points that a hook uses. A hook with no point fails `New`. The cost: a misspelled method of a hook with another point compiles and never runs.
- A constructor such as `BeforeTool` returns a `Hook`, so one value goes in `Hooks` and in `Config.Hooks`.
- `RunBeforeTool`, `RunAfterTool`, and `RunBeforeStop` run the chains that the CLI agents also run. So the order of the hooks and the answer to `agent.Ask` are the same on each driver.
- The `BeforeTool` hooks run one call at a time, before the calls start. A hook that asks a person to approve a call then asks one question at a time.
- The host points `BeforeInput` and `AfterRun` run around a run, not in it. A host calls them for each driver, as [Plugin](../plugin/plugin.md) says. An agent with no host calls them itself: `BeforeInput` before the input of `Run`, and `AfterRun` before `agent_end`, so the next run starts after it. Each gets the state, so a hook reads [Seen](seen.md) and needs no state of its own. An error of `AfterRun` goes to the log as an entry of kind `gopi.hook_error`, and the run keeps its result.
- `BeforeStop` is the one hook that continues a run, so one place decides the stop. The agent has no turn cap, so a run stops early in one way: a `BeforeCall` hook that reads `State.Turn` returns an error.

## Map

| Task                                                        | File                    |
| ----------------------------------------------------------- | ----------------------- |
| Add an option                                               | `pkg/agent/agent.go`    |
| Change when a turn ends, a run stops, or a queue is drained | `pkg/agent/loop.go`     |
| Change how the model is called                              | `pkg/agent/call.go`     |
| Change how a tool call runs or its result is built          | `pkg/agent/toolcall.go` |
| Change a host point or its input                            | `pkg/agent/hostpoint.go` |
| Add a hook or change its input                              | `pkg/agent/hooks.go`    |

## Related Concepts

- [Compaction](compaction.md)

- [Durability](durability.md)
- [Run Stream](run-stream.md)
- [State](state.md)
- [Log](../session/log.md)
- [Tool](../tool/tool.md)
- [Tool Change](tool-change.md)
