---
title: ACP Driver
description: How a driver runs an agent of the Agent Client Protocol, such as Gemini CLI or the Antigravity CLI, as a CLI agent over stdio.
package: pkg/agent/acp, pkg/agent/agy
read_when:
  - You run an ACP agent from Go
  - You add a driver for another ACP agent
  - A fork, a compaction, or a skill list of an ACP agent fails
---

# ACP Driver

The ACP driver runs an agent of the [Agent Client Protocol](https://agentclientprotocol.com) (ACP) v1 as a [CLI agent](cli-agent.md). It starts the command of the agent and talks JSON-RPC to it over stdio. The `agy` driver is the ACP driver with the command, the sign-in, the mode IDs, and the tool names of the Antigravity CLI.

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

- The driver is public, because the command, the sign-in method, the mode IDs, and the tool names are the only parts that differ between ACP agents. A driver for one agent, such as `agy`, sets them with options and adds no protocol code.
- `acp` and `agy` are Go modules of their own, as the providers under `pkg/ai` are. A program that does not run an ACP agent does not get their code.
- ACP has no fixed mode IDs, so the `Modes` option maps each permission mode to the ID of the agent. A mode with no ID, or an ID that the session does not offer, fails the run with `errors.ErrUnsupported`. A session that lists no modes gets the ID, because ACP leaves the modes out of a resume, a load, and a fork.
- If the agent accepts text for its system prompt in the `_meta` of `session/new`, the sections go there. Otherwise they go as text before the first prompt, because ACP v1 has no field for a system prompt.
- The skills of the definitions go to the agent as a folder in its `additionalDirectories`. The skill list merges them with the commands that the agent lists during a prompt, because ACP has no call that lists the commands without a prompt.
- The Ref of a message is the count of the user text blocks that the session got, because `session/fork` copies the whole session and takes no point. A fork replays the source with `session/load` first, and a fork at a turn that is not the last turn fails with `errors.ErrUnsupported`. The count follows the replay of the Antigravity CLI, one user chunk for each text block, so an agent that splits or joins the chunks fails each fork the same way. The fork stays pending, because a new session would have no history.
- Compact sends the `/compact` command of the agent, if a run listed it. ACP reports no size after `/compact`, so the compaction has no After count and no summary.
- A BeforeTool hook checks a call when the agent asks for approval, before the Approve function, because `session/request_permission` is the one point where a client sees a call before it runs. So a hook needs the mode Default, and a runner with no mode sets it. The cost: a call that the agent runs with no question does not reach the hook.
- A hook at another point fails `Start`, and the runner has no steer and no wake, because ACP v1 has no control for them.
- The runner sends no subagent events, because ACP has none. The Antigravity CLI runs a subagent as a tool call that ends at once, and the text of the subagent comes as text of the parent.

## Map

| Task | File |
| --- | --- |
| Change how a session opens, resumes, or forks | `pkg/agent/acp/acp.go` |
| Change how the updates of a turn become events | `pkg/agent/acp/run.go` |
| Change the JSON-RPC connection or the approvals | `pkg/agent/acp/conn.go` |
| Change the folder of the skills | `pkg/agent/acp/defs.go` |
| Change the command, the modes, or the tool names of agy | `pkg/agent/agy/agy.go` |
| Change the status or the sign-in of agy | `pkg/agent/agy/check.go`, `pkg/agent/agy/login.go` |

## Related Concepts

- [CLI Agent](cli-agent.md)
- [Driver](driver.md)
- [Compaction](compaction.md)
- [Subagent](subagent.md)
