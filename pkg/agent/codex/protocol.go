package codex

import "encoding/json"

// The types in this file are the parts of the app-server protocol that
// the agent uses. `codex app-server generate-json-schema` writes the
// full schema. The protocol is JSON-RPC 2.0 without the "jsonrpc"
// field.

// clientName and clientVersion identify the agent in initialize.
const (
	clientName    = "gopi"
	clientVersion = "0.0.0"
)

// The JSON-RPC error codes. The agent gives errMethodNotFound for a
// request that it does not handle. Codex 0.163 gives errInvalidRequest
// for a method that it does not have.
const (
	errInvalidRequest = -32600
	errMethodNotFound = -32601
)

// message is one line from the server: a response, a notification, or
// a request.
type message struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`
}

// rpcError is the error of a response.
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Error returns the message of the response.
func (e *rpcError) Error() string { return e.Message }

// request is one request from the agent.
type request struct {
	ID     int64  `json:"id"`
	Method string `json:"method"`
	Params any    `json:"params,omitempty"`
}

// notification is one notification from the agent.
type notification struct {
	Method string `json:"method"`
}

// response is the answer of the agent to a request from the server.
type response struct {
	ID     json.RawMessage `json:"id"`
	Result any             `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`
}

type initializeParams struct {
	ClientInfo   clientInfo `json:"clientInfo"`
	Capabilities *struct{}  `json:"capabilities"`
}

type clientInfo struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Version string `json:"version"`
}

// threadParams are the parameters of thread/start, thread/resume, and
// thread/fork. Only thread/resume and thread/fork have a ThreadID and
// ExcludeTurns. Only thread/fork has LastTurnID.
type threadParams struct {
	ThreadID string `json:"threadId,omitempty"`
	// LastTurnID is the last turn of ThreadID that the fork keeps.
	LastTurnID string `json:"lastTurnId,omitempty"`
	// ExcludeTurns leaves the turns out of the result. The agent does not
	// read them, and the turns of a long thread can be more than the
	// longest line that the agent reads.
	ExcludeTurns bool `json:"excludeTurns,omitempty"`

	Model                 string         `json:"model,omitempty"`
	Cwd                   string         `json:"cwd,omitempty"`
	ApprovalPolicy        approvalPolicy `json:"approvalPolicy,omitempty"`
	Sandbox               sandboxMode    `json:"sandbox,omitempty"`
	DeveloperInstructions string         `json:"developerInstructions,omitempty"`
	// Config overrides the config of the CLI for the thread.
	Config map[string]any `json:"config,omitempty"`
}

// skillRootsParams is the parameters of skills/extraRoots/set.
type skillRootsParams struct {
	ExtraRoots []string `json:"extraRoots"`
}

// threadResult is the result of thread/start, thread/resume, and
// thread/fork.
type threadResult struct {
	Thread struct {
		ID string `json:"id"`
	} `json:"thread"`
	Model string `json:"model"`
}

// compactStartParams are the parameters of thread/compact/start.
type compactStartParams struct {
	ThreadID string `json:"threadId"`
}

// injectParams are the parameters of thread/inject_items. Items are raw
// items of the Responses API that the thread appends to its history.
type injectParams struct {
	ThreadID string       `json:"threadId"`
	Items    []injectItem `json:"items"`
}

// injectItem is one message item of thread/inject_items.
type injectItem struct {
	Type    string          `json:"type"`
	Role    string          `json:"role"`
	Content []injectContent `json:"content"`
}

// injectContent is one content part of an [injectItem].
type injectContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type turnStartParams struct {
	ThreadID string      `json:"threadId"`
	Input    []userInput `json:"input"`
	Effort   string      `json:"effort,omitempty"`
}

type userInput struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	// URL is the data URL of an image input.
	URL string `json:"url,omitempty"`
}

// approvalParams are the parameters of an approval request.
type approvalParams struct {
	ItemID  string `json:"itemId"`
	Command string `json:"command"`
	Cwd     string `json:"cwd"`
	Reason  string `json:"reason"`
}

// elicitationParams are the parameters of an mcpServer/elicitation/request
// request. Codex asks for approval of an MCP tool call with a form
// elicitation of its own: Meta.Kind is "mcp_tool_call", and
// Meta.ToolParams holds the arguments of the call. The request names
// the server, but not the tool or the item of the call.
type elicitationParams struct {
	ServerName string `json:"serverName"`
	Message    string `json:"message"`
	Meta       struct {
		Kind       string          `json:"codex_approval_kind"`
		ToolParams json.RawMessage `json:"tool_params"`
	} `json:"_meta"`
}

type turnInterruptParams struct {
	ThreadID string `json:"threadId"`
	TurnID   string `json:"turnId"`
}

// turnResult is the result of turn/start.
type turnResult struct {
	Turn turnInfo `json:"turn"`
}

type turnInfo struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Error  *struct {
		Message string `json:"message"`
		// Info is the kind of the error: a string such as
		// "unauthorized", or an object.
		Info json.RawMessage `json:"codexErrorInfo"`
	} `json:"error"`
}

// errorUnauthorized is the codexErrorInfo of a turn that fails because
// the CLI is not logged in.
const errorUnauthorized = `"unauthorized"`

// The status values of a turn.
const (
	turnCompleted   = "completed"
	turnFailed      = "failed"
	turnInterrupted = "interrupted"
)

// item is one thread item. Type says which fields hold a value. The
// fields with a different shape per type stay raw.
type item struct {
	Type string `json:"type"`
	ID   string `json:"id"`

	// agentMessage
	Text string `json:"text"`

	// reasoning
	Summary json.RawMessage `json:"summary"`
	Content json.RawMessage `json:"content"`

	// commandExecution, fileChange, mcpToolCall
	Status string `json:"status"`

	// commandExecution
	Command          string  `json:"command"`
	AggregatedOutput *string `json:"aggregatedOutput"`
	ExitCode         *int    `json:"exitCode"`

	// fileChange
	Changes json.RawMessage `json:"changes"`

	// mcpToolCall, imageGeneration. Result is an object with the
	// content blocks for mcpToolCall, and the image data for
	// imageGeneration.
	Server    string          `json:"server"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	Result    json.RawMessage `json:"result"`
	Error     *struct {
		Message string `json:"message"`
	} `json:"error"`

	// webSearch
	Query string `json:"query"`

	// imageGeneration. SavedPath is the image file in the folder
	// generated_images of the Codex home.
	RevisedPrompt *string          `json:"revisedPrompt"`
	SavedPath     *string          `json:"savedPath"`
	Failure       *imageGenFailure `json:"failure"`

	// collabAgentToolCall, with Tool and Status. Tool is the call in
	// camel case, such as wait or sendInput.
	ReceiverThreadIDs []string        `json:"receiverThreadIds"`
	AgentsStates      json.RawMessage `json:"agentsStates"`

	// subAgentActivity. Kind is started, interacted, interrupted, or
	// completed. The item of kind started has the ID of the
	// spawn_agent call of the model.
	Kind          string  `json:"kind"`
	AgentThreadID string  `json:"agentThreadId"`
	AgentPath     string  `json:"agentPath"`
	Model         *string `json:"model"`
}

// imageGenFailure is the failure of an imageGeneration item. Type is
// the kind of the failure, such as usageLimitExceeded.
type imageGenFailure struct {
	Type    string `json:"type"`
	LimitID string `json:"limitId"`
}

// The item types that the agent maps.
const (
	itemAgentMessage      = "agentMessage"
	itemContextCompaction = "contextCompaction"
	itemReasoning         = "reasoning"
	itemCommandExecution  = "commandExecution"
	itemFileChange        = "fileChange"
	itemMcpToolCall       = "mcpToolCall"
	itemWebSearch         = "webSearch"
	itemImageGeneration   = "imageGeneration"
	// itemCollabAgentToolCall is a call of the model to a subagent,
	// such as wait.
	itemCollabAgentToolCall = "collabAgentToolCall"
	// itemSubAgentActivity reports the life of a subagent.
	itemSubAgentActivity = "subAgentActivity"
)

// activityStarted is the kind of the subAgentActivity item of a spawn.
const activityStarted = "started"

// The status values of a tool item that mean failure.
const (
	statusFailed   = "failed"
	statusDeclined = "declined"
)

// params holds the fields of the notifications that a turn uses.
type params struct {
	// ThreadID and TurnID say where the notification belongs. The turn
	// notifications have the turn ID in Turn.
	ThreadID string    `json:"threadId"`
	TurnID   string    `json:"turnId"`
	Turn     *turnInfo `json:"turn"`

	// Item is set on item/started and item/completed. It stays raw
	// until the notification is known to belong to the turn.
	Item json.RawMessage `json:"item"`

	// ItemID and Delta are set on the delta notifications.
	ItemID string `json:"itemId"`
	Delta  string `json:"delta"`
	// SummaryIndex and ContentIndex say which part of a reasoning item
	// a delta belongs to.
	SummaryIndex int `json:"summaryIndex"`
	ContentIndex int `json:"contentIndex"`

	// TokenUsage is set on thread/tokenUsage/updated.
	TokenUsage *struct {
		Total tokenBreakdown `json:"total"`
		Last  tokenBreakdown `json:"last"`
	} `json:"tokenUsage"`
}

// turnOf returns the turn ID of the notification, or "".
func (p params) turnOf() string {
	if p.Turn != nil {
		return p.Turn.ID
	}
	return p.TurnID
}

type tokenBreakdown struct {
	InputTokens           int `json:"inputTokens"`
	CachedInputTokens     int `json:"cachedInputTokens"`
	CacheWriteInputTokens int `json:"cacheWriteInputTokens"`
	OutputTokens          int `json:"outputTokens"`
}

// modelListParams are the parameters of model/list. The first page has
// no cursor.
type modelListParams struct {
	Cursor string `json:"cursor,omitempty"`
}

// modelListResult is one page of model/list. NextCursor is empty on the
// last page.
type modelListResult struct {
	Data       []listedModel `json:"data"`
	NextCursor string        `json:"nextCursor"`
}

// listedModel is one model of model/list.
type listedModel struct {
	ID                        string   `json:"id"`
	DisplayName               string   `json:"displayName"`
	Hidden                    bool     `json:"hidden"`
	IsDefault                 bool     `json:"isDefault"`
	InputModalities           []string `json:"inputModalities"`
	SupportedReasoningEfforts []struct {
		ReasoningEffort string `json:"reasoningEffort"`
	} `json:"supportedReasoningEfforts"`
}
