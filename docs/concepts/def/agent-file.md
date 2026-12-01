---
title: Agent File
description: How each driver applies an agent file and the preloaded skills to the config of an agent, with one set of rules for a main agent and a subagent.
package: pkg/internal/resolve
read_when:
  - An agent file sets a field that the agent does not get
  - A preloaded skill does not reach the prompt
  - A session sees a skill outside its skill limit
  - A subagent runs on a model, a mode, or tools that you do not expect
---

# Agent File

An agent file is a `def.Agent` that the config of an agent names. Package `resolve` applies it: `Agent` gives the plan of a main agent, and `Subagent` gives the plan of a subagent from the plan of its parent. A plan is the config with the file applied, the loaded definitions, and the prompt sections of the file.

```mermaid
flowchart LR
  accTitle: Each driver applies the agent file
  accDescr: The host passes the config and the definitions to the driver. At each start, the driver calls resolve.Agent and runs the plan. The harness calls resolve.Subagent for each subagent.
  H[host.Config] -->|pass through| C[agent.Config]
  C --> D{driver start}
  D -->|resolve.Agent| P[plan]
  P --> R[harness, Claude Code, Codex]
  P -->|resolve.Subagent| S[plan of a subagent]
```

## Design

- The harness calls `Agent` at each start of an agent, and a CLI driver calls it at each start of its CLI, as a CLI reads its own files when it starts. The host never loads the definitions, so an edit of an agent file reaches the next start. The cost: a typo in an agent name or a skill name fails a run, and not `Create`.
- A field that the config sets wins, and the file fills each empty field. The config of a session is the choice of a person, and the file is a default.
- The permission mode is the stricter of the mode of the config and the mode of the file. A file then cannot give more access than a person gave. An empty mode counts as `default`.
- A mode that gopi does not know, such as `plan`, keeps the mode of the config. An agent file of Claude Code then runs, and the mode stays as strict as the config.
- An entry of `disallowedTools` with no content removes the tool. An entry with content is a Deny rule. The rule is the same for a main agent and a subagent, so one file has one meaning on each path.
- The harness checks a Deny rule with content in its permission policy. A CLI takes only a whole tool to remove, so a CLI driver checks a rule of the file in a `BeforeTool` hook and in the approve function. The host checks the rules of the session config.
- Codex runs no hook, and it asks the approve function only for a call that its approval policy does not trust. So on Codex, a rule with content blocks only a call that asks for approval. A call that the policy trusts, and each call of an agent with no approve function, gets no check.
- The plan gives the prompt of the file, the skill rules, and the body of each preloaded skill as sections. Each driver sends them, so a preload works on Claude Code and Codex, and a CLI session gets the same skill rules as a harness session.
- The skill rules go to the model only if the runtime has a skill tool, the config keeps it, and one skill is callable by the model. The prompt then never names a tool that the model does not have.
- A subagent gets the model of its file only if the runtime can run it. Agent files from other tools name models such as `sonnet`, so such a file runs on the model of the parent.
- An unknown effort or skill name in a file is an error for a main agent and a subagent, so a typo does not change the behavior with no message.
- A skill name that the config and the file both give preloads one time. The first name stays.
- `AllowSkills` of the config removes each other skill from the set of the plan, and each preload of a removed skill. Each driver and each subagent reads only that set, so the limit holds for the skill list, the skill rules, and the CLI folder. The cost: a CLI still gives the skills of its own folders, such as `~/.claude/skills` and `.claude/skills` of the Dir.
- The driver does not take the model of the file for a main agent, because the model picks the driver before the start. `cmd/gopi` reads the model of the file to pick the model.

## Map

| Task                                                 | File                              |
| ---------------------------------------------------- | --------------------------------- |
| Change a rule of an agent file or a preload          | `pkg/internal/resolve/resolve.go` |
| Change what a CLI driver can run or load             | `pkg/agent/internal/cliagent/cliagent.go` |
| Change what the harness can run or load              | `pkg/harness/assembly.go`         |
| Change how the harness starts a subagent             | `pkg/harness/agent_tool.go`       |

## Related Concepts

- [Definition](definition.md)
- [Driver](../agent/driver.md)
- [Section](../agent/section.md)
- [Agent Tool](../harness/agent-tool.md)
- [Permission](../permission/permission.md)
