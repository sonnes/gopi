---
title: Antigravity Driver
description: How the agy driver runs the Antigravity CLI through the ACP driver, and maps its sign-in, modes, tool calls, failed turns, and steers to gopi.
package: pkg/agent/agy
read_when:
  - You run the Antigravity CLI from Go
  - A tool call of agy has a name or a result that you do not expect
  - A run of agy fails with a usage limit, or ends with an error as text
---

# Antigravity Driver

The `agy` driver runs the Antigravity CLI as a [CLI agent](cli-agent.md). It starts `agy acp` and runs it with the [ACP driver](acp.md). It adds no protocol code: it sets the options of the ACP driver for the command, the sign-in, the modes, the tool calls, the tool results, the check of a turn, and the steer.

## Design

- `agy` is a Go module of its own that requires `acp`, so a program that does not run agy does not get its code.
- The driver signs in with the Gemini API key if `GEMINI_API_KEY` is set, and with the saved Google account otherwise. So a server with a key and a Mac with a signed-in account use the same driver.
- The mode `bypassPermissions` maps to the agy mode `auto`, which still asks before an action that cannot be undone. So a run in `bypassPermissions` can still ask. The mode `plan` has no agy mode in the map, so it fails with `errors.ErrUnsupported`.
- A table gives each agy tool its gopi name, such as `run_command` to `bash`, so the Deny rules and the hooks of gopi match agy calls. A tool that the table does not have gets the name of its ACP kind, or keeps its agy name.
- agy sends each MCP tool as `call_mcp_tool`, with the server, the tool, and the arguments in its input. The driver gives the call the gopi MCP name and the arguments as its input. Until the input names the server and the tool, the call keeps the name `call_mcp_tool`, so its execute kind does not make it `bash`.
- agy reports a shell command with a nonzero exit code as completed. The driver reads the exit code from the raw output and marks the result as an error, so a failed command shows as failed.
- agy sends an upstream error, such as a quota error, as one text block that starts with `⚠`, and ends the turn with `end_turn`. The driver fails the run with the text of the error. The cost: a reply of the model that is one text block and starts with `⚠` also fails the run.
- A `⚠` text with a reset time, such as a quota error, fails the run with an `agent.LimitError`, which matches `agent.ErrUsageLimit`. A `⚠` text with no reset time fails with a plain error, because the text alone does not show that it is a limit. The driver reads no file of agy, so the check depends only on the ACP stream.
- agy asks a question with an `elicitation/create` form, and the ACP driver turns the form into a call of `ask_user_question`. So the agy tool `ask_question` needs no name in the table.
- `NoNativeMemory` starts `agy --disable-memory acp`, so a session has only the memory of the caller. The flag is a flag of agy, and agy 1.5.32 rejects it after `acp`. The native memory of agy is not released, so no run has shown that the ACP server honors the flag. The driver passes it so that the memory stays off when agy releases it.
- agy from 1.5.0 takes a prompt during a turn, so the driver sets the steer option of the ACP driver, and the runner is a steerer.
- agy 1.5.24 reads a file with no question in its mode `default`, so a read does not reach the Deny rules or the hooks.
- agy runs a subagent as an `invoke_subagent` call, with the gopi name `agent`. The call ends at once, and the text of the subagent comes later as text of the parent, so the runner sends no subagent events.

## Map

| Task | File |
| --- | --- |
| Change the command, the sign-in, or the modes | `pkg/agent/agy/agy.go` |
| Change how a tool call or a tool result maps to gopi | `pkg/agent/agy/names.go` |
| Change how a failed turn becomes an error | `pkg/agent/agy/outcome.go` |
| Change the status or the sign-in command | `pkg/agent/agy/check.go`, `pkg/agent/agy/login.go` |

## Related Concepts

- [ACP Driver](acp.md)
- [CLI Agent](cli-agent.md)
- [CLI Request](cli-request.md)
- [CLI Steer](cli-steer.md)
