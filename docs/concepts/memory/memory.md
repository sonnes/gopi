---
title: Memory
description: How the memory plugin gives each session plain folders of facts, loads the folders of the session into the prompt, and loads the folder of each person before their input.
package: pkg/memory
read_when:
  - You give an agent a memory that each driver shares
  - A person does not get their memory, or gets it twice
  - You change what the agent can write in a memory folder
---

# Memory

Memory is plain folders of files that the agent reads in each session and writes with its own file tools. The memory [plugin](../plugin/plugin.md) gives each session its folders. The entry file of each folder of the session, such as a global and a project folder, loads into the system prompt. The entry file of a person loads as an entry before their input.

```mermaid
flowchart TD
  accTitle: How the memory plugin loads the memory of a session
  accDescr: At each start, the plugin makes the writable folders, allows edits in them, denies edits in the read-only folders, turns off the native memory of the CLI, and adds a section with the entry file of each folder of the session. Before each input of a person, a hook reads the entry file of the person, and adds it as a tagged entry only if the model does not have its current text.
  start([start of an agent]) --> bind[Bind: folders of the session, Users, people of the log]
  bind --> parts[Dirs, Allow, Deny, NoNativeMemory]
  bind --> section[section: entry file of each folder of the session]
  input([input of a person]) --> read[read the entry file of the person]
  read --> needs{Seen.Needs key and hash}
  needs -->|yes| add[tagged entry before the input]
  needs -->|no| skip[nothing]
```

## Design

- The memory is files, so each driver works with it. The agent reads and writes a folder with the file tools that it has, and no driver needs a memory tool.
- The plugin turns off the native memory of each CLI with `NoNativeMemory`, so a session has one memory and a fact does not go to a folder that the caller does not see.
- The caller decides where each folder is, from the session and from the person. The package keeps no list of scopes, so a caller can map folders to teams, projects, or people as it needs.
- Only the entry file of a folder loads, with a cap on lines and bytes. Other files of a folder load when the agent reads them. A cut entry file ends with a note that tells the model to shorten it, so each driver warns the model, also one that runs no hook after a tool call.
- The folders of the session go in the system prompt, because each person of the session shares them. The section changes only when an entry file changes, so the cached prefix of the prompt stays.
- The memory of a person goes in an entry before their input, not in the system prompt, because a session can have several people, and a person can join a running session.
- The entry of a person has a tag with the SHA-256 of its text, and [Seen](../agent/seen.md) tells if the model has that text. The first input of the person, a change of the file, and a compaction each add it again.
- The plugin is stateless. A bind reads the people from `Users` and from the log of the session, so a resumed session gets the folder of each person who wrote in it.
- A writable folder is made at the bind, added to the folders of the agent, and allowed for edits at its path and at its path with no symlink, because a rule matches the spelling of a path. A write there asks no person. A read-only folder is denied for edits.
- A person who first writes during a run gets their memory, but their folder is writable only from the next start. `Users` names a person who can write before their first input.
- The package parses no file, keeps no history, and repairs nothing. A caller that wants a history or an index puts it in the folder, such as a git repository.

## Map

| Task                                                 | File                    |
| ---------------------------------------------------- | ----------------------- |
| Change the caps, the section, or the entry of a person | `pkg/memory/memory.go` |
| Change the bind, the rules, or the hook              | `pkg/memory/plugin.go`  |
| Change the rule of a folder                          | `pkg/permission/exact.go` |
| Change how a CLI turns off its native memory         | `pkg/agent/claude`, `pkg/agent/codex`, `pkg/agent/agy` |

## Related Concepts

- [Plugin](../plugin/plugin.md)
- [Seen](../agent/seen.md)
- [Driver](../agent/driver.md)
- [Permission](../permission/permission.md)
- [Host](../host/host.md)
