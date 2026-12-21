---
title: Driver
description: How one interface starts the harness, Claude Code, Codex, or an ACP agent for a session, and what a driver does with a field or a hook point that its agent cannot honor.
package: pkg/agent, pkg/harness, pkg/agent/claude, pkg/agent/codex, pkg/agent/acp, pkg/agent/agy
read_when:
  - You start an agent of any kind for a session
  - You add a driver for another agent
  - A driver rejects a config field or a hook
  - You show the driver status of an agent CLI
---

# Driver

A driver starts an agent of one kind for one session. The harness, the Claude Code agent, the Codex agent, and each [ACP agent](acp.md), such as agy, have one. The caller gives a driver one config, and the driver returns a runner, the part of the agent that the caller uses.

```
  Driver.Start(ctx, Config)
    |-- harness ........ Harness.Start
    |-- claude-code .... claude.Durable
    |-- codex .......... codex.Durable
    +-- acp, agy ....... the ACP runner
    |
  Runner: Run, Log, State, Compact, Close
    + Steerer ......... the harness, claude-code, and agy
    + Waker ........... claude-code only
  Checker ............. claude-code, codex, and agy
  Loginer ............. claude-code, codex, and agy
    + LinkReader ...... claude-code and codex
  SkillLister ......... the harness, claude-code, codex, acp, and agy
```

## Design

- One interface starts each kind of agent, so a caller has one code path for the harness and the CLIs.
- Each agent takes the config itself, and its driver only passes the config on. A field of the config is a setting of one session. An option sets how a component is built, such as the path of a CLI binary or the tool readers of a harness. So a setting has one name for each agent, and no driver maps a field to an option of its own.
- A runner shows an extra feature with another interface, such as a steerer or a waker. The caller asks with a type assertion and fills the gap when the answer is no. The cost: a new feature needs a new interface.
- If a driver cannot honor a field of the config, `Start` fails with an error that wraps `errors.ErrUnsupported` and names the field. An agent that drops a rule or a tool does something that its caller did not ask for. Each `Driver` doc comment names the rejected fields.
- The Codex driver ignores `Tools`, `ToolNames`, and each hook point other than `BeforeTool`, because Codex has no hook callback over its protocol and no list of tools, and a host gives these fields to each session.
- A session with a Deny rule or a `BeforeTool` hook runs Codex with the approval policy `untrusted`, because in that policy Codex 0.163 asks about each command, each file change, and each MCP tool call. The driver checks the Deny rules and the hooks at each request, and the policy of gopi for the mode answers each call that they pass. The cost: one more round trip for each call, and in `acceptEdits` a command asks, because Codex runs an accepted command with no sandbox.
- Codex 0.163 asks for approval of an MCP tool call with an MCP elicitation of its own, `mcpServer/elicitation/request` with `codex_approval_kind` set to `mcp_tool_call`. The driver answers it on the same path as a command: the Deny rules, the hooks, the policy of the mode, then the approve function. The request names only the server and the arguments, so the driver finds the call in the open MCP tool items of that server. The cost: two open calls of one server that differ only in the tool name pick the call by the quoted tool name in the message of the request. Each other elicitation gets a method-not-found error, because gopi has no form for a person.
- A session with a Deny rule or a `BeforeTool` hook in `bypassPermissions` with the limit `Fence` or `BlockWritesOutside` fails at `Start`, because the driver accepts each command in that mode, and Codex runs an accepted command outside its sandbox.
- Each driver loads `def.ForDir` of `Defs`, `Dir`, and `DefsDirs`: the [definitions](../def/definition.md) of the caller, then the folders of `DefsDirs` in the repository. So each driver shows the same names and the same winner for a clash. A driver of a CLI writes the set at each start of the CLI, because a CLI reads only files. The folder is `$TMPDIR/gopi-defs-<uid>/<cli>-<hash>`, and the hash covers the files. The uid keeps the root of each user apart on a shared `/tmp`. Sessions with the same definitions share one folder, and an edit gives a new folder at the next start. No session removes a folder, so `Close` has no cleanup and a process that stops leaves no folder of its own. The files and the folders are read only, so a stray write fails. The owner can still change them, so a start compares the folder with the files, and writes the folder again if a file differs, is missing, or is extra. The first start of a process removes each folder that no start used for 7 days. The cost: each edit leaves an old folder on disk for up to 7 days.
- A skill name or an agent name with a slash fails the start of a CLI, because the name is a file name and a skipped definition would go away with no message. The harness has no folder, so it takes this name.
- `Defs` is a source and not a list of folders, because a program can ship skills with no file on disk. The host keeps its own source in memory and the folders in the session file, so a session that started earlier gets the definitions of the program. The folders are higher, so a person can replace a skill of the program.
- Claude Code gets the folder with `--add-dir`, because `--plugin-dir` adds the name of the folder to each name, and because an agent file keeps the keys that `--agents` does not take. A subagent gets the model of its file only if the spec has the account of the parent, because a CLI runs on one account. Codex gets the skills with `skills/extraRoots/set`, and each agent as a role in the config of the thread.
- `AddDirs` names the folders outside `Dir` that the agent can write. Claude Code gets one `--add-dir` for each folder. Codex gets them as `sandbox_workspace_write.writable_roots`, which only the `workspace-write` sandbox reads. The harness gives them to its permission policy as roots, and to `fence.Workspace` when the fence is on. `Defs` does not do this job, because it holds only definitions.
- `NoNativeMemory` turns off the memory that a CLI keeps on its own, so a session has one memory, such as the memory of a [plugin](../plugin/plugin.md). Claude Code gets `autoMemoryEnabled` false in `--settings` and `CLAUDE_CODE_DISABLE_AUTO_MEMORY=1`, because the variable wins over the setting. Codex gets `-c features.memories=false`. agy starts as `agy --disable-memory acp`. Another ACP agent ignores the field, because ACP has no memory switch. The harness keeps no memory, so it ignores the field too.
- `Limits` are hard limits that hold in each mode, also in bypass mode. Each driver maps a limit to the control of its agent: the harness to its permission policy and its fence, Claude Code to its settings, and Codex to the `workspace-write` sandbox. Codex has no control for reads outside the roots, so that limit fails its start. The zero `Limits` sets no limit, so a caller asks for each limit by name.
- A Codex role has no key for the tools or the turn limit of an agent, so a role runs with each tool of the session. The driver gives the role and does not fail, because an agent file with a `tools` key is common. Codex 0.163 also runs a role with the sandbox of the session, even if the role file sets `sandbox_mode`, so the file does not hold the mode of an agent. The cost: a read-only agent can write on Codex.
- Each driver applies the [agent file](../def/agent-file.md) and the preloaded skills of its config at each start, with one package, so a field means the same on each driver. A name of `Agent` or `Skills` that the definitions do not have fails `Start` on each driver.
- A driver of a CLI writes a slash call of a listed skill in the form that its CLI loads. Claude Code loads a skill only from the start of the last text block of a user line, so the driver moves the text of the call after the files. Codex loads a skill from a mention, so the driver writes `$` for `/`. A text that names no listed skill goes as it is. Codex asks `skills/list` only for a call of a name that the gopi set does not have, so a run with no such call sends no extra request.
- A driver of a CLI writes the whole set, with the definitions of the repository. Codex does not read `.claude`. Claude Code reads it too, but the repository wins there as in `def.ForDir`, so the CLI sees the same content.
- The text of a preloaded skill names the folder of its support files: the folder in the written set on a CLI, and the folder of its `SKILL.md` on the harness. The model then opens a support file with its file tools.
- Claude Code gets the `maxTurns` key of the agent file as `--max-turns`. Codex has no turn limit, so a Codex agent runs with no limit.
- The config has only Deny rules. A [host](../host/host.md) checks the Allow rules and the Ask rules for each driver, so one rule matches the same calls on each driver. The Claude Code driver gives its CLI only the Deny rules that name a whole tool, because a CLI matches a rule with content in its own way.
- Claude Code reads the settings of the user in `~/.claude`, so an Allow rule there runs a call before the host sees it. The Codex driver sets each permission key with `-c`, so `~/.codex/config.toml` does not change one. The exec policy rules of Codex still apply, because Codex has no key that turns them off.
- The config names a permission mode with the names of Claude Code, as the harness does. Codex has no rule for each tool, so the [Codex agent](https://pkg.go.dev/github.com/sonnes/gopi/pkg/agent/codex) maps each mode to a sandbox and an approval policy of Codex.
- A driver of a CLI refuses a hook at a host point, `BeforeInput` or `AfterRun`, because a host calls the host points for each driver, as [Plugin](../plugin/plugin.md) says. A host gives a driver only the hooks at points of the loop, so the ACP driver does not count a host hook, and the hook does not change the mode of the agent.
- If the harness or Claude Code cannot call a hook point of a hook, `Start` fails, because a hook that guards a call must not miss one. A hook that implements no point fails too, because its method is misspelled. The cost: one set of hooks does not run on every driver.
- The approve function and the hook points have the same types for each driver, so a caller writes them once. The approve function takes one `agent.ApprovalRequest`, so an agent can add a field with no change to each approve function. Each driver gives the gopi name of a tool, as [Tool Name](../tool/name.md) describes, so a rule and a hook also match on each driver.
- A driver of a CLI reads the model ID of the resolved model, and the harness resolves the spec in its own catalog.
- A skill lister gives the skills that a session of a config can call, from the source that the session loads. The harness lists the set of its plan, Claude Code adds the commands of its initialize response, Codex adds the enabled skills of `skills/list`, and an ACP agent adds the commands of its last prompt. So a list has the skills of `~/.claude`, of a plugin, and of Codex, and a gopi skill keeps its scope.
- A driver of a CLI keeps each list in a cache, by folder and by the hash of the set, because a list costs one start of the CLI. On Claude Code, the key also has the `AddDirs`, because the CLI reads the skills of each `--add-dir` folder. The driver computes the hash before it writes the folder, so a hit does no work on the folder. A second list of a key waits for the list in progress, so one key starts at most one CLI at a time. Each start of the CLI for a session puts its list in the cache. The cost: a skill that a person adds outside gopi reaches a list only after the cache time ends or the next start of a session.
- A checker reports its [driver status](https://pkg.go.dev/github.com/sonnes/gopi/pkg/agent#Status) with the setup of the driver, so a caller checks what a session starts with.
- A loginer returns the sign-in command of its CLI and does not start it. The caller starts the command on a PTY and shows the screens of the CLI to the person. So the caller names no flag of a CLI. When ctx ends, the command stops with its whole process group, so no helper of the CLI stays. Claude Code runs `claude auth login --claudeai`. Codex runs `codex login --device-auth`. agy runs `agy acp --login`.
- A link reader finds the link of a sign-in in the output, after it removes the escape sequences of the terminal. Claude Code prints a link with no code. Codex prints a link and a code that the person types on the page of the link. The reader gets no token, because the CLI keeps the sign-in in its own config folder.

## Map

| Task                                    | File                         |
| --------------------------------------- | ---------------------------- |
| Change the config or the runner         | `pkg/agent/driver.go`        |
| Change how the harness takes the config | `pkg/harness/harness.go`     |
| Change how Claude Code takes the config | `pkg/agent/claude/claude.go` |
| Change how Codex takes the config       | `pkg/agent/codex/codex.go`   |
| Change how an ACP agent takes the config | `pkg/agent/acp/acp.go`      |
| Find the hook points of Claude Code     | `pkg/agent/claude/hooks.go`  |
| Change how a CLI lists its models       | `pkg/agent/<cli>/models.go`  |
| Change the driver status of a CLI       | `pkg/agent/<cli>/check.go`   |
| Change the sign-in of a CLI             | `pkg/agent/<cli>/login.go`   |
| Change how a CLI lists its skills       | `pkg/agent/<cli>/skills.go`  |
| Change the merge or the cache of a skill list | `pkg/agent/internal/cliagent/skills.go` |
| Add a case that each CLI driver passes  | `pkg/agent/internal/drivertest/drivertest.go` |
| Change the folder of the definitions of a CLI | `pkg/agent/internal/defsdir/defsdir.go` |

## Related Concepts

- [CLI Agent](cli-agent.md)
- [ACP Driver](acp.md)
- [Loop](loop.md)
- [Harness](../harness/harness.md)
- [Permission](../permission/permission.md)
