// Package codex runs the OpenAI Codex CLI as a gopi agent. An [Agent]
// starts `codex app-server` and talks JSON-RPC to it over stdio. The
// CLI runs its own loop and its own tools. The Agent turns the output
// into [agent.Event] values with the same order as [agent.Agent], and
// it writes each message to a [session.Log].
//
// A caller must obey these rules:
//
//   - Runs on one Agent are sequential. A second Run fails on its
//     stream.
//   - A Run needs an entry with text or a file, because a Codex turn
//     needs input.
//   - Call [Agent.Close] when the agent is done. Close stops the
//     process.
//
// The Codex thread ID is a value on the log, so a [Durable] agent over
// a stored session resumes the same thread. Each assistant message and
// tool result gets the turn as its [session.Entry.Ref]. A session with
// a fork mark of [agent.SetFork] and no thread forks the thread of the
// mark after its turn, with thread/fork.
//
// The agent declines every approval request from the CLI, unless the
// Approve function of the config answers it.
//
// The agent sets the permission keys of the CLI with -c flags, so the
// config.toml of the user does not decide them. The exec policy rules
// in ~/.codex/rules still apply, because Codex has no key that turns
// them off. An allow rule there runs a command outside the sandbox.
//
// A subagent of the CLI, which a spawn_agent call starts, keeps its
// messages in a child session. The stream of the run carries its
// start, its events, and its end. A run waits for each subagent that
// still runs when the turn completes. If a direct subagent ends after
// the turn, the run starts a report turn that gives the model its
// result. A report turn can start more subagents, so the run sends a
// report turn after each round of late subagents. The wait has no time
// limit, and a cancel of the run ends it. A run that ends with a
// subagent that runs, such as a turn that failed, stops the subagent,
// and the next run starts a new process. An agent of [New] has unsaved
// children.
//
// # The Session Config
//
// [New] and [Durable] take an [agent.Config]. The agent reads its
// fields as follows:
//
//   - The ID of Model is the model of the thread. Without it, the CLI
//     uses its configured model. Dir is the working directory of the
//     process and of the thread.
//   - Effort is the reasoning effort of each turn. [ai.ThinkingOff]
//     keeps the default effort of the model, because not every model
//     accepts an effort of none. AutoCompact sets the size of the
//     context, in tokens, that starts a compaction. Without them, the
//     CLI uses its defaults.
//   - The agent calls Sections before each run. The sections are the
//     developer instructions of the thread, and the CLI keeps its own
//     base instructions. The first sections of a session are the
//     developer instructions, and the log keeps them as its base, so
//     each start and each resume of the thread gets the same
//     instructions. A later change goes as a developer message in the
//     history of the thread, before the next turn, because a Codex
//     model keeps a reminder in a user message only for its own turn.
//     If Sections returns an error, the run fails.
//   - MCP is the mcp_servers table of the config of the thread. The CLI
//     connects to each server. The servers of the config.toml of the
//     CLI stay, so a server of MCP replaces a server of the config with
//     the same name.
//   - Each folder of AddDirs is a writable root of the workspace-write
//     sandbox, as Dir is. The read-only sandbox stays read-only, and
//     the full access sandbox has no limits.
//   - NoNativeMemory starts the app server with
//     -c features.memories=false.
//   - The agent ignores Compaction, Idle, Wake, Tools, and ToolNames,
//     and each point of the loop other than BeforeTool. Codex has no
//     hook callback over its protocol and no list of tools. The CLI runs
//     only its own tools, and the model sees each tool of the CLI and of
//     MCP. A hook at a host point fails the start, because only a host
//     calls it.
//   - A Deny rule and a BeforeTool hook check each approval request,
//     before Approve. See "Rules and Hooks" below.
//
// The Mode sets the approval policy and the sandbox of the thread:
//
//   - The default mode is the read-only sandbox with the policy
//     "untrusted". A command that is not known to be safe asks, and so
//     does each file change, because the sandbox does not let it write.
//   - The accept edits mode is the workspace-write sandbox with the
//     policy "on-request". A file change and a command in the working
//     directory run with no question. A command that needs more asks.
//     So the mode asks less than the accept edits mode of Claude Code.
//   - The bypass mode is the danger-full-access sandbox with the policy
//     "never". With the limit BlockWritesOutside or Fence, it is the
//     workspace-write sandbox with the policy "never".
//   - Without a Mode, the CLI keeps its configured sandbox. With the
//     limit BlockWritesOutside or Fence, the sandbox is
//     workspace-write. The policy is "untrusted" with an Approve
//     function, so that the CLI asks before a command that is not known
//     to be safe. Without Approve, the policy is "never", because the
//     agent has nobody to ask.
//
// # Rules and Hooks
//
// A config with a Deny rule or a BeforeTool hook runs the thread with
// the policy "untrusted" in each Mode. In this policy, Codex 0.163 asks
// about each command, each file change, and each MCP tool call. The
// sandbox of the Mode stays. At each approval request, the agent checks the call in this
// order:
//
//  1. If a Deny rule matches the call, the agent declines it.
//  2. The BeforeTool hooks check the call, as [agent.RunBeforeTool] runs
//     them. An Ask of a hook asks Approve. If a hook denies the call or
//     changes its input, the agent declines it, because Codex cannot
//     change the input of an action.
//  3. The [permission.Policy] of the Mode, the Deny rules, the Limits,
//     and the roots decides the call. A call that the policy allows
//     runs. Approve decides each other call. With no Mode, the policy
//     uses [permission.Default].
//
// Codex runs an accepted command with no sandbox. So in the accept
// edits mode, a command that is not read-only asks Approve, and the
// sandbox of the mode does not apply to it. A config with these checks
// in the bypass mode and the limit BlockWritesOutside or Fence fails
// [Durable] with [errors.ErrUnsupported], because the agent accepts
// each command in that mode.
//
// A rule reads the command of the model. Codex runs each command in a
// shell wrapper, such as /bin/zsh -lc 'rm b.txt', and the bash call of
// the agent has the script of the wrapper as its command. A call that
// Codex runs with no approval request, such as a web search, does not
// reach the checks.
//
// Codex has no control for reads outside the roots, so a config with
// the limit BlockReadsOutside fails [Durable] with
// [errors.ErrUnsupported].
//
// Approve answers each approval request of the CLI. If Approve returns
// an error, the agent declines the request. The call is the tool call
// of the item that the request names, as the log has it: a bash call
// for a command, an apply_patch call with the changes for a file
// change, and an mcp__<server>__<tool> call for an MCP tool call.
// Codex asks about an MCP tool call with an mcpServer/elicitation/request
// of the kind mcp_tool_call. The request names only the server, so the
// agent finds the open MCP tool item of the server. If it finds no such
// item, or two different calls, it declines the request. An
// elicitation of another kind gets a method-not-found error. A file change request has no changes. So if it comes before
// its item, the agent declines it and does not call Approve. An Always
// decision accepts only this action. The agent and the CLI keep no
// rule for it. The caller keeps the rule of Always, as the host does.
// Codex cannot change the input of an action, so a decision with an
// Input declines it. Codex has no field for the Message of a decision,
// so the model does not read it.
//
// At each start of the CLI, the agent loads [def.ForDir] of Defs, Dir,
// and DefsDirs: Defs, then the folders of DefsDirs in the repository.
// It applies the agent file, and writes the whole set to a read-only
// folder in [os.TempDir], because Codex does not read .claude. So an
// edit of a definition file reaches the next start of the CLI. A run on a CLI that
// runs keeps the definitions of its start. The hash of the files names
// the folder, so sessions with the same definitions share it. No session
// removes the folder. A folder that no start used for 7 days goes away.
//
// The agent gives the skills to the CLI with skills/extraRoots/set, and
// each agent as a role in the config of the thread. A CLI with no
// skills/extraRoots/set fails with [errors.ErrUnsupported]. A role has
// no key for the Tools, the DisallowedTools, or the MaxTurns of an
// agent, so a role runs with each tool of the session. Codex has no turn
// limit, so the agent does not apply the maxTurns key of the agent file
// of Agent either. The PermissionMode of an agent file has no effect,
// because Codex 0.163 runs a role with the sandbox of the session. The
// agent applies the agent file of Agent and the skills of Skills with
// the rules of docs/concepts/def/agent-file.md: their text goes in the
// sections. If the first text of a turn is a slash call of a skill, the
// agent writes "$" for "/", because Codex loads a skill from a mention.
// The text of a preloaded skill names its folder in the written set, so
// the model can open its support files. A name of Agent or Skills that
// the definitions do not have fails [Durable], and each run of an agent
// of [New] that starts the CLI. A skill name or an agent name with a
// slash fails the start of the CLI, because the name is a file name. The
// CLI also keeps the skills and the agents of its own folders.
//
// The reasons are in docs/concepts/agent/cli-agent.md,
// docs/concepts/agent/cli-request.md, and
// docs/concepts/agent/subagent.md.
package codex
