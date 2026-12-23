// Package acp runs an agent of the Agent Client Protocol (ACP) v1 as a
// gopi agent. [Driver] starts the command of the agent and talks
// JSON-RPC 2.0 to it over stdio. The agent runs its own loop and its
// own tools. The runner turns the session/update notifications into
// [agent.Event] values with the same order as [agent.Agent], and it
// writes each message to a [session.Log].
//
// A caller must obey these rules:
//
//   - Runs on one runner are sequential. A second Run fails on its
//     stream.
//   - A Run needs an entry with text or a file, because a prompt needs
//     content.
//   - Call Close when the runner is done. Close stops the process.
//
// The ACP session ID is a value on the log, so a runner over a stored
// session opens the same session. It calls session/resume if the
// initialize result lists it in sessionCapabilities. Otherwise, or if
// the resume fails with -32603, it calls session/load and drops the
// replay. If the agent cannot find the session, or has neither method,
// the run fails with [agent.ErrNoConversation], and the next run starts
// a new session. The wire types stay
// unexported, because the v2 draft of ACP changes session/prompt.
//
// # The Session Config
//
// Start reads the fields of [agent.Config] as follows:
//
//   - Dir is the cwd of the session, and AddDirs are its
//     additionalDirectories, as absolute paths. An empty Dir is the
//     working folder of the process. MCP are its mcpServers.
//   - NoNativeMemory adds the arguments of [NoMemory] after the first
//     word of the command. Without NoMemory, the driver ignores it.
//   - The ID of Model goes to the config option of the category
//     "model", and Effort goes to the config option of the category
//     "thought_level". An option with no category matches by its id. A
//     session that lists other config options or models, and not this
//     one, fails the run with [errors.ErrUnsupported], because ACP v1
//     sets a model only with a config option. [ai.ThinkingOff] keeps the
//     default effort, because ACP has no level that turns thinking off.
//   - Mode goes to session/set_mode, with the id of [Modes]. A mode
//     with no id, or with an id that the session does not offer, fails
//     the run with [errors.ErrUnsupported]. A resumed, loaded, or forked
//     session often lists no modes, and then it gets the id of [Modes].
//   - Approve answers each session/request_permission. An allow picks
//     the option of the kind allow_once, also for a decision with
//     Always, because the host keeps the rule of Always. If the agent
//     offers no allow_once, an allow picks allow_always, and the agent
//     keeps the rule of the call. A deny, a decision that changes the
//     input, and a request with no Approve pick reject_once. If the
//     agent offers no reject_once, they pick reject_always. If the
//     agent offers neither option, the answer is the outcome cancelled.
//     A question ends with its turn: if the turn ends before or during
//     the question, the answer is the outcome cancelled. The calls of
//     the open message start before the question, so a host sees the
//     start of a call before the question about it.
//   - Approve also answers each elicitation/create form, as a call of
//     ask_user_question with the tool call ID of the form, in each Mode,
//     because only a person answers a question. The driver declares the
//     form capability in initialize, because an agent sends no form
//     without it. Each choice field of the form, of oneOf, anyOf, or
//     enum, becomes a question, and an array of choices becomes a
//     question with multi_select. A text field <id>_other becomes the
//     free answer of question <id>. The answers come back in the input
//     of the decision, in the format of askquestion.WithAnswers, and a
//     picked label goes back as the value of its option. A form that
//     gopi cannot read, a form of the mode url, a deny, a Deny rule
//     that matches the call, an error, and a config with no Approve
//     answer decline. A form outside a turn, or in a turn that ends
//     before the answer, gets cancel. The tool result of the question
//     call is the answer of the person, because the agent ends the call
//     with no output.
//   - If the initialize result says that the agent accepts text for its
//     system prompt in the _meta of session/new, the sections, the
//     prompt of the agent file, and each preloaded skill go there. The
//     Antigravity CLI accepts it. Otherwise they go as text
//     before the input of the first prompt of a new session, because
//     ACP v1 has no field for a system prompt. A later change of the
//     sections goes as text before the input of its run.
//   - If Defs has skills, the runner writes them to a folder in
//     ".agents/skills", and adds the folder to the
//     additionalDirectories. An agent that reads the skills of a
//     workspace from that path, as the Antigravity CLI does, gets them.
//   - A Deny rule with content and a BeforeTool hook check each call
//     that asks for approval, before Approve. A rule that matches the
//     call rejects it. A hook that denies the call or changes it rejects
//     the call, because ACP cannot change the input of a call. A call
//     that the agent runs with no question does not reach them. So a
//     config with such a check runs the agent in the mode id of
//     [permission.Default] in each Mode, because in that mode the agent
//     asks about each edit and each command. The Mode of the config then
//     answers each question that the checks pass. [permission.Bypass]
//     allows the call. [permission.AcceptEdits] allows a read, and an
//     edit that is not on a protected path. [permission.Default], or no
//     Mode, asks Approve. If [Modes] has no id for [permission.Default],
//     Start fails with [errors.ErrUnsupported]. The checks have three
//     limits. A call that the agent runs with no question in its mode
//     default, such as a read of a file by the Antigravity CLI, does not
//     reach them. Each edit and each command has one more round trip,
//     for the question. A rule reads the input keys of gopi, such as
//     command and path. A call with other input keys does not match it,
//     unless [InputKeys] maps them.
//
// Start fails with an error that wraps [errors.ErrUnsupported] and
// names the field for a hook at another point than BeforeTool, for Limits, for AutoCompact, for
// ToolNames, and for a Deny rule with no content, because ACP has no
// control for them. The runner ignores Compaction, CacheRetention,
// Idle, and Wake, as [agent.Config] allows.
//
// # Events
//
// An agent_message_chunk streams text, and an agent_thought_chunk
// streams thinking. A block of text or thinking ends with its end event
// when the next block starts or when the message ends. A tool_call adds the call to the open assistant
// message, so calls that overlap share one message. The message ends,
// and each of its calls starts, at the next text, thinking, or result.
// A tool_call_update with the status completed or failed ends the call,
// with the raw output or the content as its result. [ToolResult] can
// give the result from the raw output instead, because an agent can
// report a failed call as completed. While a call runs,
// the text, the thinking, each new call, and each usage_update wait
// until the last open call ends, so the log has each result before the
// next message. A call with no result at the end of the turn gets an
// error result. An update with input, a name, a kind, or a title
// changes a call that has not started, and the driver maps its name and
// input again. A tool_call with an ID that the turn has is an update of
// that call, and a tool_call with no ID is dropped. The result of
// session/prompt gives the stop reason of the last message, and the
// usage of the run in agent_end. Each stored assistant message gets the
// per-call delta of _meta.antigravity.turnUsage from usage_update when
// the agent sends it. When the agent sends no turnUsage, a prompt that
// stores one assistant message gives it the usage of session/prompt,
// and a usage_update with used > 0 gives Input as a fallback. The
// first non-empty assistant message after an update consumes the
// pending usage, and a multi-call session/prompt sum is never attached
// to one message. The other updates send no event. [TurnCheck] then checks the stop
// reason and the last reply, because an agent can report a failed model
// call as a normal reply. Its error fails the run, and the log keeps
// the reply.
//
// A cancel of the run sends session/cancel. If the agent does not end
// the turn in 5 seconds, the runner kills the process,
// and the next run starts a new one. A request of the agent that the
// client does not handle, such as fs/read_text_file, gets the error
// -32601.
//
// # Fork, Compact, and Skills
//
// Each assistant message and tool result gets a [session.Entry.Ref]
// with the session and the count of the user text blocks that the
// session got up to its turn. ACP has no ID for a turn. The log keeps
// the count as a value, so it goes on after a resume. A prompt that
// the agent rejects with -32602 does not count, because the agent does
// not keep it. A prompt with no text, such as an image alone, starts
// with a text note, so that each turn counts.
//
// A session that [agent.SetFork] marks with a Ref of the same CLI opens
// with session/fork. session/fork copies the whole session and takes no
// point in it. So the runner first replays the source session with
// session/load, and counts its user_message_chunk updates. The
// Antigravity CLI replays one chunk for each text block, the /compact
// prompt too, and no chunk for an image or for the sections in _meta.
// The count depends on this rule. An agent that splits a text block
// into more chunks, or joins the blocks of a turn in one chunk, fails
// each fork with [errors.ErrUnsupported].
// If the count is not
// the count of the Ref, the point is not the last turn, and the run
// fails with [errors.ErrUnsupported]. An agent with no session/fork or
// no session/load fails the same way. The fork stays pending after this error. A fork
// of a session that the agent cannot find fails with
// [agent.ErrNoConversation], and the runner clears the fork.
//
// ACP lists the commands of the agent in available_commands_update.
// The Antigravity CLI sends it during a prompt only, and another agent
// can send it after session/new. The runner keeps the list from either
// time. The driver keeps the last list of each folder
// and set for 5 minutes. Skills gives the skills of Defs, then
// each listed command with the name of the driver as its scope. ACP
// does not tell a skill from a built-in command, so the list has both.
// Skills starts no agent, so a folder with no recent run gives only the
// skills of Defs.
//
// If the last list has the command compact, Compact sends "/compact" as
// a prompt. The runner keeps the last list of its own runs with no time
// limit, so a session that listed compact can compact after the cache
// drops the list. The compaction has the tokens of the last usage_update as
// Before. ACP reports no size after /compact and no summary, so After
// is 0 and Summary is empty. The compaction gets the Ref of its prompt,
// and the replay of session/load has the prompt, so a fork can start at
// a compaction. Compact ignores the instructions.
// If the last list has no compact, or if no run made a list, Compact
// fails with [errors.ErrUnsupported].
//
// # Steer
//
// ACP v1 has no call that adds a message to a running turn. With the
// [Steer] option, the runner is an [agent.Steerer] for an agent that
// takes a session/prompt during a turn. A steer goes to the agent at
// once, as a second session/prompt. The agent ends the open prompt, and
// the rest of the turn comes under the prompt of the steer. So the
// result of a prompt does not end the run while a later prompt is
// open, and the usage of the run is the sum of the results. The agent
// sends no echo of a steer, and the model reads it at its next model
// call, so the log keeps the steer after the results of the open tool
// calls, before the next reply. The text blocks of a steer add to the
// count of the Ref, as the replay of session/load has them. A steer
// that no turn sent, and a steer of a prompt that the agent failed,
// stay for TakeSteer, and the host runs them next. A cancelled turn
// sends no steer. Without the option, the runner is no steerer.
//
// The runner implements no [agent.Waker], because ACP v1 has no call
// for a turn that the agent starts on its own.
//
// The reasons are in docs/concepts/agent/acp.md.
package acp
