package agy

import (
	"encoding/json"

	"github.com/sonnes/gopi/pkg/tool"
)

// callMCPTool is the agy wrapper tool that invokes an MCP server tool.
const callMCPTool = "call_mcp_tool"

// toolNames maps each tool of agy that has a gopi tool to its gopi name.
// ask_question is not mapped to [tool.AskUserQuestion], because ACP v1
// session/request_permission cannot return modified Input with the
// Picked answers.
var toolNames = map[string]string{
	"run_command":                tool.Bash,
	"view_file":                  tool.ReadFile,
	"read_file":                  tool.ReadFile,
	"write_to_file":              tool.WriteFile,
	"write_file":                 tool.WriteFile,
	"replace_file_content":       tool.EditFile,
	"multi_replace_file_content": tool.EditFile,
	"edit_file":                  tool.EditFile,
	"grep_search":                tool.Grep,
	"find_by_name":               tool.Find,
	"search_web":                 tool.WebSearch,
	"read_url_content":           tool.WebFetch,
	"update_steps":               tool.TodoWrite,
	"invoke_subagent":            tool.Agent,
}

// inputKeys maps each input key of agy that a permission rule of gopi
// reads to the key of gopi. agy 1.5.24 sends CommandLine for a command,
// and Path for a read, a write, and an edit of a file.
var inputKeys = map[string]string{
	"CommandLine": "command",
	"Path":        "path",
}

// mcpToolInput is the RawInput of a call_mcp_tool call in agy.
type mcpToolInput struct {
	ServerName string          `json:"ServerName"`
	ToolName   string          `json:"ToolName"`
	Arguments  json.RawMessage `json:"Arguments"`
}

// toolCall returns the gopi name and input of an agy tool call. For
// call_mcp_tool, it unwraps ServerName, ToolName, and Arguments to
// mcp__<server>__<tool> with Arguments as Input, or {} if Arguments is
// empty or null. If ServerName or ToolName is not
// present yet, toolCall keeps call_mcp_tool, so that the [acp] driver
// does not map the execute kind of the call to bash. For another tool,
// it returns the name from [toolNames], or "" so that the [acp] driver
// maps the kind.
func toolCall(name, _ string, input json.RawMessage) (string, json.RawMessage) {
	if name != callMCPTool {
		return toolNames[name], input
	}
	var call mcpToolInput
	err := json.Unmarshal(input, &call)
	unwrapped := err == nil &&
		call.ServerName != "" &&
		call.ToolName != ""
	if !unwrapped {
		return callMCPTool, input
	}
	args := call.Arguments
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage(`{}`)
	}
	return tool.MCPName(call.ServerName, call.ToolName), args
}

// Tools returns a [tool.Named] tool for each gopi tool that a tool of
// agy maps to: bash, read_file, write_file, edit_file, grep, find,
// web_search, web_fetch, todo_write, and agent. A caller adds them to a
// tool list. The agent ignores the tools of its config, and the CLI
// runs each of its tools.
func Tools() []tool.Tool {
	return []tool.Tool{
		tool.Named(tool.Bash),
		tool.Named(tool.ReadFile),
		tool.Named(tool.WriteFile),
		tool.Named(tool.EditFile),
		tool.Named(tool.Grep),
		tool.Named(tool.Find),
		tool.Named(tool.WebSearch),
		tool.Named(tool.WebFetch),
		tool.Named(tool.TodoWrite),
		tool.Named(tool.Agent),
	}
}
