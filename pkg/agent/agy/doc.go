// Package agy runs the Antigravity CLI as a gopi agent. [Driver] starts
// `agy acp` and runs it with the [acp] driver, so the agent has the
// events, the session resume, and the approvals of each ACP agent. The
// package adds only what is specific to agy: the command, the sign-in
// method, the mode ids, the names of the tools, a check, and a login.
//
// A caller must obey the rules of the [acp] package. The session config
// reads as the [acp] package says, with these differences:
//
//   - The driver signs in with the Gemini API key if GEMINI_API_KEY is
//     set in the environment of the process, and with the Google account
//     of `agy acp --login` otherwise.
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
//   - ask_question keeps its agy name. ACP v1 cannot send the answers
//     of an approval back to the agent.
//   - Skills lists each skill and built-in command of agy with the scope
//     [agent.ScopeAgy], such as compact and goal. agy lists only the
//     skills that it loads for the session, so the list has no other
//     skill of ~/.agents/skills.
//
// agy runs a subagent with its tool invoke_subagent. ACP sends no event
// of the subagent: the tool call has the kind "other" and ends at
// once with no output. The text of the subagent comes later in the turn
// as text of the parent. So the runner sends no [agent.EventSubagent].
// The tool call has the gopi name agent.
package agy
