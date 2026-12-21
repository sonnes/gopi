---
title: Docs
description: The layout of `docs/`, where the rules are, and the glossary.
---

# Docs

The code is the source of truth. `docs/` holds what the code cannot say: the design rules of each part and their reasons, the terms, and a map to the files. If a page and the code disagree, the code is correct and the page has a bug.

These pages are for the developers of gopi. The site shows `concepts/` under Concepts.

## Layout

| Directory   | Contents                                                                  | Name                   | Rules                                                     |
| ----------- | ------------------------------------------------------------------------- | ---------------------- | --------------------------------------------------------- |
| `concepts/` | One page per concept, grouped by layer. `concepts/README.md` is the index. | `<layer>/<concept>.md` | [.claude/rules/concepts.md](../.claude/rules/concepts.md) |

The writing rules for every file here are in [.claude/rules/docs.md](../.claude/rules/docs.md). Claude Code loads each rules file when it works on a matching file.

## Glossary

Add a term when you name a new abstraction. Keep one name for one thing.

| Term          | Meaning                                                     | Do not write                |
| ------------- | ----------------------------------------------------------- | --------------------------- |
| provider      | One backend that answers a model call                        | vendor, service, client     |
| model         | One named model that a provider serves                       | engine, LLM                 |
| decision      | One model call that asks closed questions about one input. The model returns the probability of each answer, and no text | classification, judgment, verdict |
| host provider | A provider for one server that copies an OpenAI API. It sends its calls through the provider of that API, and lists the models of the server | pseudo provider, gateway, wrapper |
| plan route    | The Responses API of api.openai.com with an OAuth token of Sign in with ChatGPT. A call there uses the ChatGPT plan of the user | subscription API, Codex backend |
| login file    | The JSON file of the signed-in accounts of gopi, one key for each provider. `gopi login` writes it | credentials file, token store |
| message       | What one role adds to a conversation, with its content       | turn, entry                 |
| content block | One part of a message: text, thinking, a tool call, a file, a section or its removal, or a tool change | part, chunk, segment        |
| compaction    | A replacement of old messages in what the model reads. The log keeps the originals | truncation, pruning |
| view          | The messages that the model reads: the history with the edits of each compaction | context |
| tool          | One function that a model can call                           | function, action, skill     |
| gopi name     | The one name of a tool in gopi. A well-known tool has a snake case name, such as `bash`. Each other tool keeps its own name, such as `mcp__<server>__<tool>` or `DesignSync` | canonical name, tool ID |
| well-known tool | A tool in the registry of pkg/tool, with its gopi name, its Claude Code names, its kind, and its rule content | builtin name, standard tool |
| tool list     | The full set of tools of each session, which the caller gives to a host or a harness. A config picks a subset of it | toolset, tool registry, built-in tools |
| binder        | A tool that the harness binds to each session before the first call, such as the skill tool | lazy tool, tool factory |
| base          | The first message of a history, if it is a system message. It holds the first sections and the first tools | initial prompt, header |
| section       | A named part of the system prompt. The SystemPrompt option sets it. A system message sets or removes it from its place. | prompt part, fragment, slot |
| tool change   | A system message block that adds or removes a tool from its place | tool update, tool delta  |
| stream        | The events of one run or of one model call, read in order    | channel, feed, subscription |
| event         | One thing that happened inside a run or a model call         | message, update, signal     |
| option        | One typed setting of a model call                            | parameter, flag, config     |
| cost          | What one model response cost, in US dollars                  | price, spend, charge        |
| deferred tool | A tool that the agent can run but does not send until a change adds it | lazy tool, hidden tool |
| sequential tool | A tool whose call runs with no other call of its message at the same time | exclusive tool, serial tool |
| search tool   | The tool of `pkg/agent` that ranks the deferred tools and loads the matches | tool finder, loader   |
| agent         | The loop that runs a model with tools until the work is done | assistant, bot              |
| CLI agent     | An agent that runs an agent CLI, such as Codex, Claude Code, or agy, and reports each run with the events and the log of an agent | wrapper, adapter |
| ACP agent     | An agent CLI that speaks the Agent Client Protocol over stdio, such as Gemini CLI or agy, the Antigravity CLI. The ACP driver runs it as a CLI agent | ACP server, ACP client |
| catalog       | What maps a spec to a model bound to its provider, or to the driver of its agent | registry |
| model file    | One models.json: the default models of each provider and each driver. A program reads it from a path or a URL | manifest, registry |
| model list    | The models that a provider API or an agent CLI returns when gopi lists them. A fetch merges it into a catalog | model listing, model catalog |
| spec          | The name of a model in a catalog: `<provider>/<model-id>`, or a bare model ID | model string, model name |
| detector      | What reads one source and gives a catalog a provider or a driver | probe, loader            |
| harness       | What assembles a coding agent from options, the config of a session, its definition sources, and a catalog, on each call | builder, factory, runtime |
| assembly      | What one call of a harness resolved: the model, the agents files, the skills, the subagents, and the tools | build, config |
| prompt builder | The function of a harness that builds the sections of the system prompt from an assembly, before each model call | prompt template, prompt function |
| actor         | Who wrote an entry: a user, an agent, or a part of the system that adds context | author, sender, owner |
| tag           | The key and the content hash of the item of context that an entry carries | label, marker, fingerprint |
| seen          | What the model of a session read: the sections, the people, the tagged items, and the count of compactions. The state computes it from the log and the events | context map, memory index |
| plugin        | What adds sections, folders, rules, tools, and hooks to each session, on each driver. It keeps no state of its own | extension, add-on, module |
| memory folder | A folder of plain files that the agent reads and writes as its memory. Its entry file loads into the prompt, for the session or for one person | memory scope, memory store, knowledge base |
| host point    | A hook point that the host calls around the runs of a session, for each driver: BeforeInput and AfterRun | session hook, run hook |
| seed          | The first entries of a new session, which the seeders of a harness build once, such as the working directory and the date | preamble, initial context |
| definition    | An agent or a skill that a person writes, and that a store reads for the harness | spec, manifest, config |
| definition source | What gives a set of definitions: a folder of a store, an `fs.FS`, definitions in code, or layers of other sources | reader, loader, provider |
| extra key     | A frontmatter key that no field of a definition takes. The definition keeps it with its value | meta, unknown field |
| agent file    | A Markdown file that defines one agent: its frontmatter, and its prompt as the body | agent spec, agent config |
| agents file   | A file of rules for the agent, such as AGENTS.md or CLAUDE.md. The harness reads it from the folders of its project | instruction file, memory file, rules file |
| skill         | A named body of instructions that the model loads on demand with the skill tool | prompt, recipe, command |
| skill tool    | The tool of the harness that gives the model the body of one skill and the paths of its support files | skill loader, skill command |
| slash call    | A user message whose first text starts with "/" and the name of a skill, such as `/deploy now`. It loads the skill | slash command, skill command |
| subagent      | An agent that one tool call of a parent starts: the agent tool, the Agent tool of Claude Code, or spawn_agent of Codex | worker, delegate, sub-task |
| agent tool    | The tool of the harness that runs a subagent in a child session, and gives the parent the last text of the subagent | task tool, subagent tool |
| session config | The config that a session started with, which the host keeps in a session value. The driver applies its agent file at each start | saved agent, agent snapshot |
| child session | The session of one subagent run, with its parent in a session value | sidechain, sub-session |
| permission mode | What decides a tool call that no rule matches: default, acceptEdits, or bypassPermissions | approval policy, level |
| permission rule | A tool name, with an optional pattern, that allows, asks for, or denies the calls it matches | policy entry, filter |
| permission policy | The permission mode, the permission rules, and the hard limits of an agent, as one value that decides each tool call. The harness turns it into one BeforeTool hook | policy, approval config |
| exact rule    | The narrowest permission rule that allows one tool call: its command, its path, its host, or its tool name | precise rule, call rule |
| grant         | The exact rule of an Always decision, which a host keeps in a session value | kept rule, session permission |
| safety check  | A tool call that a rule or a grant cannot allow, such as an edit of a protected path. A person decides each one | protected call, forced ask |
| root          | A folder where the permission policy runs a read, and an edit in acceptEdits, with no question: Dir and each folder of AddDirs | working directory, workspace |
| spelling      | One name of a path on disk: the path of the input, the target of each symlink on the way, or the real path | alias, resolved path |
| protected path | A path that git, a shell, or an editor runs, such as `.git/hooks` or `.bashrc`. An edit of it asks in default and acceptEdits mode | sensitive file, dangerous path |
| hard limit    | A check of the permission policy that denies a read or an edit outside the roots in each mode | block, restriction |
| tool kind     | What a tool can do: read, edit, exec, or other. The permission mode decides by it for a call that no rule matches | tool type, category |
| run           | One call of the loop, from a prompt to a result              | invocation, request, turn   |
| turn          | One model call of a run, with the tool calls that it makes   | step, iteration, round      |
| state         | What an agent knows: the messages that the model reads, the progress of the run, the queues, and the loaded tools | context, memory |
| history       | The messages that the model reads before each call: the messages of the log, and the ephemeral messages of the run | transcript, conversation |
| session       | One conversation that a store keeps, with an ID that the application chooses | thread, chat            |
| record        | The part of a session that says that it exists: its ID and its creation time | header, metadata  |
| log           | The live handle on one session: its record, its entries in order, and its values | journal, history file |
| entry         | One item of a log: a message, or a custom entry              | record, row, event          |
| ephemeral entry | An entry that the model reads in its run, and that the store does not keep | transient message, temp entry |
| custom entry  | An entry with a kind and data and no message. The model never reads it | marker, meta entry |
| ref           | The ID of the message of an entry in the conversation of a CLI: the CLI, the conversation, and the message | cut point, CLI message ID |
| fork          | A session whose log starts with a copy of the entries of another session | branch, clone |
| value         | One piece of application state in a session, named by a namespace and a key | metadata, attribute, setting |
| store         | What keeps the sessions, with the record, the entries, and the values of each. A store can also read the definitions | database, backend, repository |
| snapshot      | A copy of a state, as JSON, that a viewer applies events to. `session.Snapshot` is a session as a store loads it | dump, checkpoint |
| hook          | A function that the loop calls at a lifecycle point          | callback                    |
| hook point    | One point of the loop at which a hook runs, such as BeforeTool. Each point is its own interface | hook type, lifecycle event |
| approve function | The function that decides a tool call that needs a person, the same type for each agent | permission callback, can-use-tool function |
| host          | What keeps the sessions of any gopi agent for a Go program, each with an ID, a session config, and a status | runtime, orchestrator, platform |
| session status | What a host knows about a session: idle, running, or requires_action, with the stop reason of the last run | status, run state, phase |
| confirmation  | The answer to a tool call that waits in a host, which `Host.Confirm` gives by the ID of the call | approval answer, tool decision |
| driver        | What starts an agent of one kind for one session: the harness, the Claude Code agent, the Codex agent, or an ACP agent | adapter, backend |
| runner        | The part of an agent that a caller of a driver uses: Run, Log, and State | instance, handle, connection |
| steerer       | A runner that takes a steer during a run, such as the agent of the harness or the Claude Code agent | interruptible runner |
| waker         | A runner whose agent starts a turn on its own between runs, such as Claude Code when background work ends | self-starter |
| checker       | A driver that reports its driver status | health check, probe |
| driver status | What a checker reports about its driver: the version of what it runs, and the account that is signed in | status, auth status |
| steer         | An entry that the agent reads before its next model call     | interrupt, injection        |
| follow-up     | An entry that the agent reads when the run would stop        | next prompt, queued prompt  |
| middleware    | A function that wraps a tool and returns a tool              | wrapper, decorator, hook    |
| sandbox       | The place where the tools read files, write files, and run commands | box, environment, workspace |
| fence         | An OS sandbox that limits the writes, reads, network, and environment of a command | jail, cage |
| fence policy  | The options of a fence: the write directories, the hidden paths, the network, and the environment | policy, sandbox profile |
| system reminder | The text of a system message, in a user message, for a model that takes no system messages | injected note, hint |
| effort        | How much a model reasons, in the words of its provider API. A thinking level maps to one | reasoning budget, intensity |
| effort message | A system message with no content that sets the effort of the next assistant turn | effort update, level message |
| cache retention | How long a provider keeps the cached prefix of a call: none, short, or long | cache TTL, cache mode |
| placeholder tool | A deferred tool that a request with tool changes declares, so the first change keeps the cache | dummy tool, stub tool |
| MCP server    | A process or an HTTP endpoint that offers tools over the Model Context Protocol | MCP plugin, tool server |
| MCP session   | One connection of gopi to one MCP server                     | MCP client, connection      |
