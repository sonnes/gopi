package acp

import (
	"context"
	"encoding/json"
	"strconv"
)

// The types in this file are the parts of ACP v1 that the agent uses.
// They stay unexported, because the v2 draft of ACP changes
// session/prompt, and exported types would break with it.

// protocolVersion is the version of ACP that the client speaks.
// initialize fails if the agent answers with another version.
const protocolVersion = 1

// jsonrpcVersion is the "jsonrpc" field of each message.
const jsonrpcVersion = "2.0"

// clientName and clientVersion identify the client in initialize.
const (
	clientName    = "gopi"
	clientVersion = "0.0.0"
)

// The JSON-RPC error codes that the agent reads or sends.
const (
	// errMethodNotFound answers a request that the client does not
	// handle.
	errMethodNotFound = -32601
	// errAuthRequired is the error of a call that needs authenticate
	// first.
	errAuthRequired = -32000
	// errResourceNotFound is the error of a call on a session that the
	// agent cannot find.
	errResourceNotFound = -32002
	// errInvalidParams is the error of a request that the agent does
	// not take, such as a prompt with a block that it cannot read.
	errInvalidParams = -32602
	// errInternal is the error of a call that failed in the agent.
	errInternal = -32603
)

// The methods of the client.
const (
	methodInitialize   = "initialize"
	methodAuthenticate = "authenticate"
	methodNew          = "session/new"
	methodResume       = "session/resume"
	methodFork         = "session/fork"
	methodLoad         = "session/load"
	methodPrompt       = "session/prompt"
	methodCancel       = "session/cancel"
	methodSetMode      = "session/set_mode"
	methodSetConfig    = "session/set_config_option"
)

// The methods of the agent.
const (
	methodUpdate     = "session/update"
	methodPermission = "session/request_permission"
	methodElicit     = "elicitation/create"
)

// message is one line from the agent: a response, a notification, or
// a request.
type message struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`

	// run is the context of the turn that got a permission request or a
	// form. It is not on the wire.
	run context.Context
}

// isRequest reports whether m is a request from the agent.
func (m message) isRequest() bool {
	return m.Method != "" && len(m.ID) > 0
}

// isResponse reports whether m is the response to the request id.
func (m message) isResponse(id int64) bool {
	if m.Method != "" || len(m.ID) == 0 {
		return false
	}
	return string(m.ID) == strconv.FormatInt(id, 10)
}

// rpcError is the error of a response.
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Error returns the message and the code of the error.
func (e *rpcError) Error() string {
	return e.Message + " (" + strconv.Itoa(e.Code) + ")"
}

// request is a request or a notification of the client. A notification
// has no ID.
type request struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

// response is the answer of the client to a request of the agent.
type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type initializeParams struct {
	ProtocolVersion    int                `json:"protocolVersion"`
	ClientCapabilities clientCapabilities `json:"clientCapabilities"`
	ClientInfo         clientInfo         `json:"clientInfo"`
}

// clientCapabilities are the capabilities that the client declares in
// initialize.
type clientCapabilities struct {
	Elicitation elicitationCapability `json:"elicitation"`
}

// elicitationCapability declares the modes of elicitation/create that
// the client answers. An agent sends no form to a client that does not
// declare the mode form. The client answers no form of the mode url.
type elicitationCapability struct {
	Form struct{} `json:"form"`
}

type clientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type initializeResult struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentCapabilities agentCapabilities `json:"agentCapabilities"`
}

// agentCapabilities are the capabilities of the agent that the client
// reads.
type agentCapabilities struct {
	// LoadSession reports that the agent has session/load.
	LoadSession bool `json:"loadSession"`
	// PromptCapabilities has the kinds of blocks that a prompt can
	// have besides text. Each is false by default.
	PromptCapabilities struct {
		Image bool `json:"image"`
	} `json:"promptCapabilities"`
	// SessionCapabilities has a field for each session method that the
	// agent has, such as resume and fork.
	SessionCapabilities struct {
		Resume *struct{} `json:"resume"`
		Fork   *struct{} `json:"fork"`
	} `json:"sessionCapabilities"`
	Meta struct {
		Antigravity struct {
			SystemPrompt struct {
				Append bool `json:"append"`
			} `json:"systemPrompt"`
		} `json:"antigravity"`
	} `json:"_meta"`
}

// resumes reports whether the agent has session/resume.
func (c agentCapabilities) resumes() bool {
	return c.SessionCapabilities.Resume != nil
}

// forks reports whether the agent has session/fork.
func (c agentCapabilities) forks() bool {
	return c.SessionCapabilities.Fork != nil
}

// appendsPrompt reports whether the agent takes text to append to its
// system prompt, in the _meta of session/new. The Antigravity CLI
// does.
func (c agentCapabilities) appendsPrompt() bool {
	return c.Meta.Antigravity.SystemPrompt.Append
}

// sessionMeta is the _meta of session/new that appends text to the
// system prompt of the session. The agent keeps the text in the session,
// so session/resume needs no _meta.
type sessionMeta struct {
	Antigravity struct {
		SystemPrompt struct {
			Append string `json:"append"`
		} `json:"systemPrompt"`
	} `json:"antigravity"`
}

// newSessionMeta returns the _meta that appends text.
func newSessionMeta(text string) *sessionMeta {
	m := &sessionMeta{}
	m.Antigravity.SystemPrompt.Append = text
	return m
}

type authenticateParams struct {
	MethodID string `json:"methodId"`
}

// sessionParams are the parameters of session/new, and of
// session/resume, session/load, and session/fork with a SessionID.
type sessionParams struct {
	SessionID string `json:"sessionId,omitempty"`
	Cwd       string `json:"cwd"`
	// MCPServers holds a [stdioServer] or an [httpServer] for each
	// server.
	MCPServers            []any        `json:"mcpServers"`
	AdditionalDirectories []string     `json:"additionalDirectories,omitempty"`
	Meta                  *sessionMeta `json:"_meta,omitempty"`
}

// stdioServer is a stdio MCP server of session/new. It has no type.
// The ACP v1 schema requires args and env, also when they are empty.
type stdioServer struct {
	Name    string     `json:"name"`
	Command string     `json:"command"`
	Args    []string   `json:"args"`
	Env     []envEntry `json:"env"`
}

// httpServer is an HTTP MCP server of session/new. The ACP v1 schema
// requires headers, also when they are empty.
type httpServer struct {
	Type    string     `json:"type"`
	Name    string     `json:"name"`
	URL     string     `json:"url"`
	Headers []envEntry `json:"headers"`
}

// envEntry is one variable of a stdio server or one header of an HTTP
// server.
type envEntry struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type sessionResult struct {
	SessionID     string         `json:"sessionId"`
	Models        *sessionModel  `json:"models"`
	Modes         *sessionModes  `json:"modes"`
	ConfigOptions []configOption `json:"configOptions"`
}

// configOption is a config option of a session, such as the model or
// the effort.
type configOption struct {
	ID string `json:"id"`
	// Category names what the option sets, such as "model". It is
	// optional in ACP v1.
	Category     string        `json:"category"`
	CurrentValue string        `json:"currentValue"`
	Options      []configValue `json:"options"`
}

// UnmarshalJSON reads o. ACP v1 lets the options of a select be values
// or groups of values, so the values of each group join the list.
func (o *configOption) UnmarshalJSON(data []byte) error {
	var raw struct {
		ID           string            `json:"id"`
		Category     string            `json:"category"`
		CurrentValue string            `json:"currentValue"`
		Options      []json.RawMessage `json:"options"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*o = configOption{
		ID:           raw.ID,
		Category:     raw.Category,
		CurrentValue: raw.CurrentValue,
	}
	for _, item := range raw.Options {
		var entry struct {
			configValue
			Group   string        `json:"group"`
			Options []configValue `json:"options"`
		}
		if err := json.Unmarshal(item, &entry); err != nil {
			return err
		}
		if entry.Group != "" {
			o.Options = append(o.Options, entry.Options...)
			continue
		}
		o.Options = append(o.Options, entry.configValue)
	}
	return nil
}

// configValue is one value of a [configOption].
type configValue struct {
	Value string `json:"value"`
	Name  string `json:"name"`
}

type sessionModes struct {
	AvailableModes []modeInfo `json:"availableModes"`
	CurrentModeID  string     `json:"currentModeId"`
}

type modeInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type sessionModel struct {
	AvailableModels []modelInfo `json:"availableModels"`
	CurrentModelID  string      `json:"currentModelId"`
}

type modelInfo struct {
	ModelID     string `json:"modelId"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

type setModeParams struct {
	SessionID string `json:"sessionId"`
	ModeID    string `json:"modeId"`
}

type setConfigParams struct {
	SessionID string `json:"sessionId"`
	ConfigID  string `json:"configId"`
	Value     string `json:"value"`
}

// The IDs of the config options of a session.
const (
	configModel  = "model"
	configEffort = "thought_level"
)

type promptParams struct {
	SessionID string         `json:"sessionId"`
	Prompt    []contentBlock `json:"prompt"`
}

type cancelParams struct {
	SessionID string `json:"sessionId"`
}

// contentBlock is a block of a prompt or of an update. A text block
// has Text. An image block has Data and MimeType.
type contentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

type promptResult struct {
	StopReason string       `json:"stopReason"`
	Usage      *promptUsage `json:"usage"`
}

// promptUsage is the token usage of a prompt or of a usage_update.
type promptUsage struct {
	InputTokens       int `json:"inputTokens"`
	OutputTokens      int `json:"outputTokens"`
	CachedReadTokens  int `json:"cachedReadTokens"`
	CachedWriteTokens int `json:"cachedWriteTokens"`
}

// The stop reasons of a turn.
const (
	stopEndTurn         = "end_turn"
	stopMaxTokens       = "max_tokens"
	stopMaxTurnRequests = "max_turn_requests"
	stopRefusal         = "refusal"
	stopCancelled       = "cancelled"
)

type updateParams struct {
	SessionID string `json:"sessionId"`
	Update    update `json:"update"`
}

// update is one session/update. SessionUpdate names its kind, and the
// kind decides the other fields.
type update struct {
	SessionUpdate string          `json:"sessionUpdate"`
	Content       json.RawMessage `json:"content"`
	toolCallFields
	Used              int         `json:"used"`
	Size              int         `json:"size"`
	AvailableCommands []command   `json:"availableCommands"`
	Meta              *updateMeta `json:"_meta"`
}

// updateMeta is the _meta of a session/update. The Antigravity CLI
// sends the cumulative token usage of the active session/prompt in
// turnUsage on each usage_update.
type updateMeta struct {
	Antigravity struct {
		TurnUsage *promptUsage `json:"turnUsage"`
	} `json:"antigravity"`
}

// command is a slash command of the agent, such as a skill or a
// built-in command. The client sends it as a prompt that starts with
// "/" and its name.
type command struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// The kinds of a session/update that the runner reads.
const (
	updateMessage  = "agent_message_chunk"
	updateUser     = "user_message_chunk"
	updateThought  = "agent_thought_chunk"
	updateToolCall = "tool_call"
	updateTool     = "tool_call_update"
	updateUsage    = "usage_update"
	updateCommands = "available_commands_update"
)

// toolCallFields are the fields of a tool call, in a tool_call update,
// a tool_call_update, and a permission request.
type toolCallFields struct {
	ToolCallID string          `json:"toolCallId"`
	Title      string          `json:"title"`
	Name       string          `json:"name"`
	Kind       string          `json:"kind"`
	Status     string          `json:"status"`
	RawInput   json.RawMessage `json:"rawInput"`
	RawOutput  json.RawMessage `json:"rawOutput"`
}

// The statuses of a tool call.
const (
	statusCompleted = "completed"
	statusFailed    = "failed"
)

// toolContent is one item of the content of a tool call.
type toolContent struct {
	Type    string       `json:"type"`
	Content contentBlock `json:"content"`
	Path    string       `json:"path"`
}

type permissionParams struct {
	SessionID string             `json:"sessionId"`
	ToolCall  permissionToolCall `json:"toolCall"`
	Options   []permissionOption `json:"options"`
}

type permissionToolCall struct {
	toolCallFields
	Content []toolContent `json:"content"`
}

type permissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

// The kinds of a permission option.
const (
	optionAllowOnce    = "allow_once"
	optionAllowAlways  = "allow_always"
	optionRejectOnce   = "reject_once"
	optionRejectAlways = "reject_always"
)

type permissionResult struct {
	Outcome permissionOutcome `json:"outcome"`
}

type permissionOutcome struct {
	Outcome  string `json:"outcome"`
	OptionID string `json:"optionId,omitempty"`
}

// The outcomes of a permission request.
const (
	outcomeSelected  = "selected"
	outcomeCancelled = "cancelled"
)

// elicitParams are the params of elicitation/create.
type elicitParams struct {
	SessionID string `json:"sessionId"`
	// ToolCallID is the tool call that asks, or "" if the form belongs
	// to no call.
	ToolCallID      string          `json:"toolCallId"`
	Mode            string          `json:"mode"`
	Message         string          `json:"message"`
	RequestedSchema json.RawMessage `json:"requestedSchema"`
}

// The modes of a form.
const (
	elicitForm = "form"
	elicitURL  = "url"
)

// formSchema is the requestedSchema of a form: an object with flat
// fields. The order of the fields is in the JSON only, so [formFields]
// reads it.
type formSchema struct {
	Properties map[string]formField `json:"properties"`
	Required   []string             `json:"required"`
}

// formField is one field of a form. A choice field has the options in
// oneOf, anyOf, or enum. A multi-select field is an array with the
// options in items.
type formField struct {
	Type        string       `json:"type"`
	Title       string       `json:"title"`
	Description string       `json:"description"`
	Enum        []string     `json:"enum"`
	OneOf       []formOption `json:"oneOf"`
	AnyOf       []formOption `json:"anyOf"`
	Items       *formField   `json:"items"`
}

// formOption is one option of a choice field: its value and its label.
type formOption struct {
	Const string `json:"const"`
	Title string `json:"title"`
}

// elicitResult is the answer of the client to a form.
type elicitResult struct {
	Action  string         `json:"action"`
	Content map[string]any `json:"content,omitempty"`
}

// The actions of an answer to a form.
const (
	actionAccept  = "accept"
	actionDecline = "decline"
	actionCancel  = "cancel"
)
