---
title: Definition
description: How an agent, a skill, and an instruction text reach an agent from any store through one source interface.
package: pkg/def
read_when:
  - You give an agent definitions from a folder, a database, or code
  - You read a frontmatter key that gopi does not know
  - You add a store of definitions
---

# Definition

A definition is a part of an agent that a person writes: an agent, a skill, or an instruction text such as `AGENTS.md`. Package `def` holds the file format: the types, the readers, and one interface, `Source`, that gives them as a `Set`. `Dir` and `FS` give a source of a folder. `Layers` merges sources, and the harness, each driver of a CLI, and the host load the result.

```
  def.Dir, def.FS, def.Set, ...
              |
          def.Layers ---Load---> harness: instructions, skills, agents
                                 CLI driver: files for its CLI
                                 resolve: the agent file of a session
```

## Design

- `def` imports only the standard library and a YAML parser. It keeps each value as the file writes it, so it does not import `pkg/ai`. A program then needs only this package to give definitions, and the harness, the host, and each driver share one type.
- A `Set` is a source of itself. A definition in code then goes in the list of `Layers`, at the place where it must win or lose. Its `Load` gives a deep copy of the lists and the maps, so a driver can change its copy.
- `Layers` holds the one merge rule for agents and skills: a later definition wins by name, and the earlier one goes. A folder with two agent files of one name keeps the later file in path order. The instructions follow in order. Each driver loads the same layers, so each driver shows the same names and the same winner for a clash.
- Each definition has the `Scope` of its source, such as `user` or `project`, so a caller does not read the origin from the shape of `Path`. `Path` is only the path of the file.
- A file that does not parse goes in `Set.Errors` as a `*FileError` with its path, and the other files still load. One typo then does not stop every session, and the caller can show the error. A bad bool or number is an error, not a zero value. A file with no frontmatter in `agents/`, such as a README, is not an agent file and gives no error.
- The fields keep the values as the file writes them, such as a model spec or a permission mode. The harness maps them, so a store needs no catalog.
- A store keeps each key that no field takes in `Extra`, with the value as the store parsed it. A file in the format of Claude Code, Codex, or Agent Skills then loads. A caller reads a key as its own type with `Extra.Read`, because only the caller knows the shape of its own keys.
- `Agent.InheritsModel` holds the rule of the "inherit" model, with no case, so `resolve`, `cmd/gopi`, and the CLI read an agent file the same way.
- `def.Dir` opens a folder on disk as an `os.Root`. `os.DirFS` follows a symbolic link out of the folder, and the skill tool reads the support files of a skill for the model. The root closes when its FS is unreachable, because the skill tool reads files after the assembly.
- A writer of definition files fails on a name that is not one file name, because a name comes from a folder that a person can clone. A skipped definition would go away with no message.

## Map

| Task                                       | File                    |
| ------------------------------------------ | ----------------------- |
| Change the fields of an agent              | `pkg/def/agent.go`      |
| Change the fields of a skill               | `pkg/def/skill.go`      |
| Change the merge or a lookup by name       | `pkg/def/source.go`     |
| Change how a caller reads an unknown key   | `pkg/def/extra.go`      |
| Change how a folder or an `fs.FS` is read  | `pkg/def/dir.go`        |
| Change how an agent file or a skill is read | `pkg/def/read_agents.go`, `pkg/def/read_skills.go` |
| Change how the frontmatter is parsed       | `pkg/def/frontmatter.go` |
| Change how the files of a CLI are written  | `pkg/agent/internal/defsdir/format.go` |

## Related Concepts

- [Skill](../harness/skill.md)
- [Agent Tool](../harness/agent-tool.md)
- [Harness](../harness/harness.md)
