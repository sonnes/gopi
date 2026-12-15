---
title: ACP Driver
description: How a driver runs an agent of the Agent Client Protocol, such as Gemini CLI or the Antigravity CLI, as a CLI agent over stdio.
package: pkg/agent/acp
read_when:
  - You run an ACP agent from Go
  - You add a driver for another ACP agent
  - An ACP agent asks a question
  - A fork, a compaction, or a skill list of an ACP agent fails
---

# ACP Driver

The ACP driver runs an agent of the [Agent Client Protocol](https://agentclientprotocol.com) (ACP) v1 as a [CLI agent](cli-agent.md). It starts the command of the agent and talks JSON-RPC to it over stdio. The [Antigravity driver](agy.md) is the ACP driver with the options of the Antigravity CLI.

```go
d := acp.Driver(
	[]string{"gemini", "--acp"},
	acp.Auth("oauth-personal"),
)
r, err := d.Start(ctx, agent.Config{
	SessionID: "s1",
	Dir:       ".",
})
```

The program is `ExampleDriver` in `pkg/agent/acp`.

## Design

- The driver is public, because the command, the sign-in method, the mode IDs, the tool calls, and the checks of a result are the only parts that differ between ACP agents. A driver for one agent, such as `agy`, sets them with options and adds no protocol code.
- A driver maps the name and the input of each tool call, with the `ToolCall` option, before an event, a stored message, a rule, or a hook sees the call. So the Deny rules and the hooks of gopi match the calls of each ACP agent.
- A driver can read the result of a finished tool call from its raw output, with the `ToolResult` option, because an agent can report a failed call as completed.
- A driver can check each turn after `session/prompt` returns, with the `TurnCheck` option, because an agent can report a failed model call as a normal reply. A non-nil error of the check fails the run, and the log keeps the reply.
- `acp` is a Go module of its own, as the providers under `pkg/ai` are. A program that does not run an ACP agent does not get its code.
- ACP has no fixed mode IDs, so the `Modes` option maps each permission mode to the ID of the agent. A mode with no ID, or an ID that the session does not offer, fails the run with `errors.ErrUnsupported`. A session that lists no modes gets the ID, because ACP leaves the modes out of a resume, a load, and a fork.
- If the agent accepts text for its system prompt in the `_meta` of `session/new`, the sections go there. Otherwise they go as text before the first prompt, because ACP v1 has no field for a system prompt.
- The skills of the definitions go to the agent as a folder in its `additionalDirectories`. The skill list merges them with the commands that the agent lists during a prompt, because ACP has no call that lists the commands without a prompt.
- The Ref of a message is the count of the user text blocks that the session got, because `session/fork` copies the whole session and takes no point. A fork replays the source with `session/load` first, and a fork at a turn that is not the last turn fails with `errors.ErrUnsupported`. The count follows the replay of the Antigravity CLI, one user chunk for each text block, so an agent that splits or joins the chunks fails each fork the same way. The fork stays pending, because a new session would have no history.
- Compact sends the `/compact` command of the agent, if a run listed it. ACP reports no size after `/compact`, so the compaction has no After count and no summary.
- The driver answers an `elicitation/create` form of the agent with the Approve function, as a call of `ask_user_question` in each mode, because only a person answers a question. Each choice field of the form becomes a question, and a text field `<id>_other` becomes the free answer of question `<id>`. A form that gopi cannot read, a deny, a Deny rule that matches `ask_user_question`, or a session with no Approve function answers `decline`, so the agent goes on without the answer.
- The driver declares the form capability of elicitation in `initialize`, because an agent sends no form without it. The tool result of the question call is the answer of the person, because the agent ends the call with no output.
- A Deny rule with content and a BeforeTool hook check a call when the agent asks for approval, before the Approve function, because `session/request_permission` is the one point where a client sees a call before it runs. So a session with such a check runs the agent in its mode Default in each permission mode of gopi. Then the mode of gopi answers each question that the checks pass. `bypassPermissions` allows the call. `acceptEdits` allows a read, and an edit that is not on a protected path. `default` asks the Approve function. The rules of gopi then hold in each mode, and a person sees no question that the mode of gopi does not ask.
- This design has two costs. A call that the agent runs with no question in its mode Default does not reach the checks, such as a read of `agy`. Each edit and each command of a session with checks also has one more round trip, for the question.
- A hook at another point fails `Start`, and the runner has no wake, because ACP v1 has no control for them.
- With the `Steer` option, the runner is a steerer: a steer goes to the agent at once, as a `session/prompt` during the turn. ACP v1 has no steer, so only a driver whose agent takes a prompt during a turn sets the option, such as `agy`. A steer that no turn sent stays for `TakeSteer`, and the host runs it next.
- The agent ends the open `session/prompt` when a steer arrives, and the rest of the turn comes under the prompt of the steer. So a prompt result does not end the turn while a later prompt is open, and the usage of the turn is the sum of the results, which do not overlap.
- The log keeps a steer after the results of the open tool calls, before the next reply, because the model reads it at its next model call. The agent sends no echo of a steer, so the driver places it at that point.
- The runner sends no subagent events, because ACP has none.

## Map

| Task | File |
| --- | --- |
| Change how a session opens, resumes, or forks | `pkg/agent/acp/acp.go` |
| Change how the updates of a turn become events | `pkg/agent/acp/run.go` |
| Change the JSON-RPC connection or the approvals | `pkg/agent/acp/conn.go` |
| Change how a form of the agent becomes a question | `pkg/agent/acp/elicit.go` |
| Change how a steer reaches the agent | `pkg/agent/acp/run.go` |
| Change the folder of the skills | `pkg/agent/acp/defs.go` |

## Related Concepts

- [Antigravity Driver](agy.md)
- [CLI Agent](cli-agent.md)
- [CLI Request](cli-request.md)
- [CLI Steer](cli-steer.md)
- [Driver](driver.md)
- [Compaction](compaction.md)
- [Subagent](subagent.md)
