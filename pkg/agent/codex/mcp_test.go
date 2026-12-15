package codex

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/internal/emittest"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/session"
)

// mcpServerEnv makes the test binary serve the test MCP server on
// stdio, so a recording of the CLI can start it.
const mcpServerEnv = "GOPI_CODEX_TEST_MCP"

// mcpServerCommand is the command of the test MCP server in a trace.
const mcpServerCommand = "/bin/mcp-test"

func TestMain(m *testing.M) {
	if os.Getenv(mcpServerEnv) != "" {
		serveMCP()
		return
	}
	os.Exit(m.Run())
}

type echoInput struct {
	Message string `json:"message"`
}

// serveMCP serves an MCP server with one tool, echo, on stdio until
// stdin ends.
func serveMCP() {
	server := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "docs"}, nil)
	mcpsdk.AddTool(
		server,
		&mcpsdk.Tool{Name: "echo", Description: "Echo a message."},
		func(_ context.Context, _ *mcpsdk.CallToolRequest, in echoInput) (*mcpsdk.CallToolResult, any, error) {
			res := &mcpsdk.CallToolResult{
				Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: in.Message}},
			}
			return res, nil, nil
		},
	)
	_ = server.Run(context.Background(), &mcpsdk.StdioTransport{})
}

// keepElicitation applies scrub to each line but an elicitation
// request, whose serverName names the MCP server and not the machine.
func keepElicitation(scrub func([]byte) []byte) func([]byte) []byte {
	return func(line []byte) []byte {
		if bytes.Contains(line, []byte(`"method":"`+methodElicitation+`"`)) {
			return line
		}
		return scrub(line)
	}
}

// TestRecordedMCPApproval replays a trace of the real CLI, which asks
// for approval of an MCP tool call. To record it again:
//
//	make record-cli AGENT=codex RUN=TestRecordedMCPApproval
func TestRecordedMCPApproval(t *testing.T) {
	dir := t.TempDir()
	real, err := filepath.EvalSymlinks(dir)
	require.NoError(t, err)
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	useTraces(t, []string{"TestRecordedMCPApproval.trace"},
		replaceScrub(jsonString(os.Args[0]), mcpServerCommand),
		replaceScrub(jsonString(real), workDir),
		replaceScrub(jsonString(dir), workDir),
		replaceScrub(jsonString(home), "/home/me"),
		keepElicitation(machineScrub),
		userHookScrub,
	)
	var asked []ai.ToolCall
	a := New(agent.Config{
		Tools:  allTools,
		Dir:    dir,
		Effort: ai.ThinkingLow,
		MCP: []agent.MCPServer{{
			Name:    "docs",
			Command: os.Args[0],
			Env:     map[string]string{mcpServerEnv: "1"},
		}},
		Approve: func(_ context.Context, req agent.ApprovalRequest) (agent.Decision, error) {
			asked = append(asked, req.Call)
			return agent.Decision{Allow: true}, nil
		},
	})
	t.Cleanup(func() { a.Close() })

	prompt := "Call the echo tool of the docs MCP server with the message hello. Then reply with its output only."
	events, msgs, err := collect(a.Run(context.Background(), session.Text(prompt)))
	require.NoError(t, err)
	emittest.CheckEvents(t, events)
	checkLog(t, a)

	require.Len(t, asked, 1, "the CLI asks before the MCP tool call")
	assert.Equal(t, "mcp__docs__echo", asked[0].Name)
	assert.JSONEq(t, `{"message":"hello"}`, string(asked[0].Input))
	require.NotEmpty(t, msgs)
	assert.Contains(t, msgs[len(msgs)-1].Text(), "hello")
}
