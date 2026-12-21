---
title: Concepts
description: One page for each abstraction in gopi.
---

# Concepts

One page for each abstraction in gopi. A page holds the design rules of the abstraction and a map to its code. The pages are grouped by layer. The rules for a page are in `.claude/rules/concepts.md`.

## ai

| Concept                      | Description                                                                  |
| ---------------------------- | ---------------------------------------------------------------------------- |
| [Message](ai/message.md)     | How one message of a conversation is typed, stored, and sent to a model.     |
| [Stream](ai/stream.md)       | How one model call reports its events and its final message.                 |
| [Provider](ai/provider.md)   | How a provider serves a model call, and how the Anthropic provider builds its requests. |
| [OpenAI Providers](ai/openai.md) | How the two OpenAI providers build their requests, keep reasoning between calls, and serve compatible servers. |
| [Gemini Provider](ai/gemini.md) | How the Gemini provider sends a stateless history to the Interactions API, keeps thought signatures between calls, and calls the models API for images and the model list. |
| [Host Provider](ai/host-provider.md) | How a provider for a server that copies an OpenAI API sends its calls through the provider of that API, and lists the models of the server with their limits and prices. |
| [Decision](ai/decision.md) | How a decision model answers closed questions about one input with probabilities, and how each provider maps the questions to its API. |
| [ChatGPT Plan](ai/chatgpt.md) | How gopi signs in with a ChatGPT account, keeps its rotating tokens, and calls the Responses API on the plan of the user. |
| [ElevenLabs Provider](ai/elevenlabs.md) | How the ElevenLabs provider speaks a text and transcribes an audio file with plain HTTP requests, with no text generation. |
| [Higgsfield Provider](ai/higgsfield.md) | How the Higgsfield provider generates images with the SOUL models through an asynchronous API, and waits for each request to end. |
| [fal Provider](ai/fal.md) | How the fal provider generates images with a sync call to a fixed list of text-to-image endpoints, and maps the size options to the fields of each endpoint. |

## catalog

| Concept                          | Description                                                                                              |
| -------------------------------- | -------------------------------------------------------------------------------------------------------- |
| [Catalog](catalog/catalog.md)    | How a spec resolves to a model bound to its provider or to the driver of its agent, and how detectors fill a catalog from the credentials of a process. |
| [Model Data](catalog/model-data.md) | How make models writes the default models of each provider and driver to models.json, how a program reads the file, and how a fetch updates a catalog at runtime. |

## tool

| Concept                   | Description                                                                  |
| ------------------------- | ---------------------------------------------------------------------------- |
| [Tool](tool/tool.md)      | How a tool is defined, deferred, run, and wrapped by middleware.             |
| [MCP](tool/mcp.md)        | How an agent gets the tools of an MCP server. A CLI agent connects to its own servers, and the harness connects with pkg/mcp. |
| [Tool List](tool/tool-list.md) | How a caller gives the full set of tools of each session, how a config picks a subset, and how each driver reads the list. |
| [Tool Name](tool/name.md) | How each well-known tool has one gopi name on each driver, and where a Claude Code name becomes a gopi name. |

## permission

| Concept                                 | Description                                                                                                      |
| --------------------------------------- | ---------------------------------------------------------------------------------------------------------------- |
| [Permission](permission/permission.md)  | How a permission mode and the allow, ask, and deny rules decide if a tool call runs, asks a person, or is denied. |

## plugin

| Concept                    | Description                                                                                   |
| -------------------------- | --------------------------------------------------------------------------------------------- |
| [Plugin](plugin/plugin.md) | How a stateless plugin adds sections, folders, rules, tools, and hooks to each session, and how the harness and a host apply them to each driver. |

## memory

| Concept                    | Description                                                                                   |
| -------------------------- | --------------------------------------------------------------------------------------------- |
| [Memory](memory/memory.md) | How the memory plugin gives each session plain folders of facts, loads the folders of the session into the prompt, and loads the folder of each person before their input. |

## agent

| Concept                             | Description                                                                                   |
| ----------------------------------- | --------------------------------------------------------------------------------------------- |
| [Loop](agent/loop.md)               | How an agent runs a model with tools until the work is done, and where a hook changes a run. |
| [Durability](agent/durability.md)   | How a run stores each message before its event, what a crash loses, and how an agent resumes a session. |
| [Run Stream](agent/run-stream.md)   | How one run reports its events in order, and what a message_end promises about the log.       |
| [State](agent/state.md)             | How an agent keeps what it knows in one value that only events change, so a viewer and a hook read the same state as the loop. |
| [Seen](agent/seen.md)               | How the state records the sections, the people, and the tagged items that the model read, so a hook adds context only when the model needs it. |
| [Section](agent/section.md)         | How a named part of the system prompt changes from a place in a conversation, and how the agent keeps the history in step with it. |
| [Tool Change](agent/tool-change.md) | How an agent loads a deferred tool on demand, and how it adds and removes the tools that the model can call in a conversation. |
| [CLI Agent](agent/cli-agent.md)     | How an agent CLI such as Codex, Claude Code, or agy runs as a gopi agent, with the same events, state, and log as the loop. |
| [CLI Emitter](agent/cli-emitter.md) | How the output of an agent CLI becomes the events of a run stream, the entries of a log, and a state, in the event order of the loop. |
| [CLI Steer](agent/cli-steer.md)     | How a steer reaches Claude Code during a run, where the log keeps it, and what happens to a steer that the run does not take. |
| [CLI Request](agent/cli-request.md) | How a CLI agent answers the requests of its CLI, an approval, a question, or a hook call, with the approve function and the hooks of gopi. |
| [Driver](agent/driver.md)           | How one interface starts the harness, Claude Code, Codex, or an ACP agent for a session, and what a driver does with a field or a hook point that its agent cannot honor. |
| [ACP Driver](agent/acp.md)          | How a driver runs an agent of the Agent Client Protocol, such as Gemini CLI or the Antigravity CLI, as a CLI agent over stdio. |
| [Antigravity Driver](agent/agy.md) | How the agy driver runs the Antigravity CLI through the ACP driver, and maps its sign-in, modes, tool calls, failed turns, and steers to gopi. |
| [Subagent](agent/subagent.md)       | How a subagent of any driver becomes a child session, and how the run stream of the parent shows its start, its events, and its end. |
| [Compaction](agent/compaction.md)   | How an agent replaces old messages in what the model reads, while the log keeps each original message. |

## def

| Concept                          | Description                                                                                                  |
| -------------------------------- | ------------------------------------------------------------------------------------------------------------ |
| [Definition](def/definition.md)  | How an agent and a skill reach an agent from any store through one source interface. |
| [Agent File](def/agent-file.md)  | How each driver applies an agent file and the preloaded skills to the config of an agent, with one set of rules for a main agent and a subagent. |

## harness

| Concept                              | Description                                                                                                                     |
| ------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------- |
| [Harness](harness/harness.md)        | How a harness assembles a coding agent from options, the config of a session, its definition sources, and a catalog, on each call.     |
| [Skill](harness/skill.md)            | How a skill reaches the model on demand through the skill tool, how the system prompt lists the skills, and how two skills with one name both stay. |
| [Agent Tool](harness/agent-tool.md)    | How the agent tool of the harness runs a subagent in a child session, what the parent model gets back, and how a child resumes.   |

## host

| Concept              | Description                                                                                                                        |
| -------------------- | ---------------------------------------------------------------------------------------------------------------------------------- |
| [Host](host/host.md) | How a host keeps the sessions of any gopi agent for a Go program, each with an ID, a session config, and a session status that survive a restart. |
| [Child Session](host/child-session.md) | How a host keeps the session of a subagent as a read-only session that follows the run of its parent, also in the background and after the run. |

## session

| Concept                    | Description                                                                                   |
| -------------------------- | --------------------------------------------------------------------------------------------- |
| [Log](session/log.md)      | How a session keeps its history as an append-only list of entries that the model reads in order. |
| [Store](session/store.md)  | How a session record, its entry log, and its values are kept, and what a store must promise.  |
| [Value](session/value.md)  | How a session keeps application state next to its entries, and why the model never reads it.  |

## sandbox

| Concept                        | Description                                                                                                      |
| ------------------------------ | ---------------------------------------------------------------------------------------------------------------- |
| [Sandbox](sandbox/sandbox.md)  | How the file and shell tools reach a directory on this host or a remote machine through one small interface.   |
| [Fence](sandbox/fence.md)      | How a command runs inside an OS sandbox that limits its writes, its reads, and its network.   |
