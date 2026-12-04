package agy

import "github.com/sonnes/gopi/pkg/tool"

// toolNames maps each tool of agy that has a gopi tool to its gopi name.
var toolNames = map[string]string{
	"run_command":                tool.Bash,
	"view_file":                  tool.ReadFile,
	"write_to_file":              tool.WriteFile,
	"write_file":                 tool.WriteFile,
	"replace_file_content":       tool.EditFile,
	"multi_replace_file_content": tool.EditFile,
	"grep_search":                tool.Grep,
	"find_by_name":               tool.Find,
	"search_web":                 tool.WebSearch,
	"read_url_content":           tool.WebFetch,
	"invoke_subagent":            tool.Agent,
}

// inputKeys maps each input key of agy that a permission rule of gopi
// reads to the key of gopi. agy 1.5.24 sends CommandLine for a command,
// and Path for a read, a write, and an edit of a file.
var inputKeys = map[string]string{
	"CommandLine": "command",
	"Path":        "path",
}

// toolName returns the gopi name of the agy tool name, or "" for a tool
// that is not in [toolNames]. The [acp] driver then maps the kind.
func toolName(name, _ string) string {
	return toolNames[name]
}

// Tools returns a [tool.Named] tool for each gopi tool that a tool of
// agy maps to: bash, read_file, write_file, edit_file, grep, find,
// web_search, web_fetch, and agent. A caller adds them to a tool list.
// The agent ignores the tools of its config, and the CLI runs each of
// its tools.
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
		tool.Named(tool.Agent),
	}
}
