---
title: Seen
description: How the state records the sections, the people, and the tagged items that the model read, so a hook adds context only when the model needs it.
package: pkg/agent, pkg/session
read_when:
  - You add context for a person or an item once per session
  - You read who wrote the entries of a session
  - You change what a compaction does to the context of a session
---

# Seen

Seen is what the model of a session read: the sections of the system prompt, the people who wrote input, and the tagged items of context. The [state](state.md) computes it from the [log](../session/log.md) when it starts, and each event changes it after that. A hook reads it from `State.Seen`.

An entry carries two facts for Seen. The actor says who wrote the entry: a user, an agent, or a part of the system. The tag names an item of context, such as a memory file, with the hash of its content.

```mermaid
flowchart LR
  accTitle: Where Seen comes from
  accDescr: NewState walks the entries of the log once. After that, each message_end and each compaction event changes Seen in State.Apply.
  L[entries of the log] -->|NewState| S[Seen]
  E[message_end] -->|Apply| S
  C[compaction] -->|Apply| S
  S -->|State.Seen| H[hook]
```

## Design

- Seen comes from the log and the events, not from a store of its own. A resumed agent and a viewer get the same Seen as the agent that wrote the log.
- A `message_end` carries the actor, the tag, and the time of its entry. A viewer that applies the events gets the same Seen, also the same times.
- Each compaction with edits starts a new generation. A compaction can replace an entry with a summary, so an item from an earlier generation can be gone from the view. `Needs` then reports that the model must read the item again.
- `Needs` reports an item that has no entry, an item from an earlier generation, and an item with another hash. A hook adds the item only then, so the model does not read the same content twice.
- An ephemeral message changes no person and no item, because the next run does not read it.
- Only a user actor with an ID counts as a person. An agent writes its assistant messages and tool results as an agent actor. A subagent writes as its own agent file, not as its parent.
- Apply replaces the maps and the slice of the sections and never changes them in place. A copy of the state then reads its own Seen while the agent applies events. `State.Seen` returns maps that the caller can change.

## Map

| Task                                       | File                       |
| ------------------------------------------ | -------------------------- |
| Change what an entry or an event adds      | `pkg/agent/seen.go`        |
| Change when the state updates Seen         | `pkg/agent/state.go`       |
| Change the actor and the tag of an entry   | `pkg/session/actor.go`     |
| Change the actor that a driver writes as   | `pkg/agent/driver.go`      |

## Related Concepts

- [State](state.md)
- [Section](section.md)
- [Compaction](compaction.md)
- [Log](../session/log.md)
