// Package agy runs the Antigravity CLI as a gopi agent. [Driver] starts
// `agy acp` and runs it with the [acp] driver, so the agent has the
// events, the session resume, and the approvals of each ACP agent. The
// package adds only what is specific to agy: the command, the sign-in
// method, the mode ids, the names and the results of the tools, the
// check of a turn, a status check, and a login.
//
// A caller must obey the rules of the [acp] package. The session config
// reads as the [acp] package says, with these differences:
//
//   - The driver signs in with the Gemini API key if GEMINI_API_KEY is
//     set in the environment of the process, and with the Google account
//     of `agy acp --login` otherwise.
//   - NoNativeMemory starts `agy --disable-memory acp`. The flag is a
//     flag of agy, and `agy acp` rejects it after the subcommand.
//   - Mode maps to the modes of agy: [permission.Default] to "default",
//     [permission.AcceptEdits] to "accept-edits", and [permission.Bypass]
//     to "auto". The "auto" mode still asks before an action that cannot
//     be undone. A session with a Deny rule with content or a BeforeTool
//     hook runs agy in "default", and the Mode of gopi answers each
//     question, as the [acp] package says. agy 1.5.24 reads a file with
//     no question in "default", so a read does not reach the rules.
//   - A tool of agy gets a gopi name from a table, such as run_command
//     to bash, read_file to read_file, and update_steps to todo_write.
//     A tool that the table does not have gets the name of its ACP
//     kind, or its agy name.
//   - A call_mcp_tool call gets the name mcp__<server>__<tool>, and its
//     Arguments become its input. Until its input names the server and
//     the tool, the call keeps the name call_mcp_tool and not bash.
//   - agy reports a run_command call with each exit code as
//     completed. The driver reads the exit_code of the raw output, and
//     a code that is not 0 gives an error result, with the output of
//     the command as its text.
//   - agy sends an upstream error as one text block that starts with
//     ⚠, and ends the turn with end_turn. Such a reply fails the run
//     with the text of agy, and the log keeps the reply. A text with
//     "Resets in", such as a quota error, gives an [agent.LimitError],
//     so [agent.ErrUsageLimit] matches it, with the reset time. A reply
//     of the model that is one text block and starts with ⚠ also fails
//     the run. The driver reads no file of agy.
//   - Skills lists each skill and built-in command of agy with the scope
//     [agent.ScopeAgy], such as compact and goal. agy lists only the
//     skills that it loads for the session, so the list has no other
//     skill of ~/.agents/skills.
//
// agy from 1.5.0 takes a session/prompt during a turn, so the driver
// sets the [acp.Steer] option, and the runner is an [agent.Steerer]. A
// probe of agy 1.5.31 showed that agy ends the open prompt with
// end_turn when the steer arrives, while a tool call still runs, and
// that the model reads the steer at its next model call.
//
// agy runs a subagent with its tool invoke_subagent. ACP sends no event
// of the subagent: the tool call has the kind "other" and ends at
// once with no output. The text of the subagent comes later in the turn
// as text of the parent. So the runner sends no [agent.EventSubagent].
// The tool call has the gopi name agent.
package agy
