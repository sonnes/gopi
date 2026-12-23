package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/internal/stdiorr"
	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/internal/acpfake"
	"github.com/sonnes/gopi/pkg/agent/internal/acphook"
	"github.com/sonnes/gopi/pkg/agent/internal/cliagent"
	"github.com/sonnes/gopi/pkg/agent/internal/cliproc"
	"github.com/sonnes/gopi/pkg/agent/internal/defsdir"
	"github.com/sonnes/gopi/pkg/agent/internal/drivertest"
	"github.com/sonnes/gopi/pkg/agent/internal/emittest"
	"github.com/sonnes/gopi/pkg/agent/internal/resume"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/session"
	"github.com/sonnes/gopi/pkg/tool"
)

// workDir is the working directory in the hand-written traces.
const workDir = "/work"

// testCommand is the command of the driver in the tests. A trace
// replaces the process.
var testCommand = []string{"/bin/fake-acp", "--acp"}

// useTraces replaces the process hook for the test. Each process start
// replays the next trace in files, in order. A start after the last
// file fails the test.
func useTraces(t *testing.T, files ...string) {
	t.Helper()
	useScrubbedTraces(t, nil, files...)
}

// useScrubbedTraces is [useTraces] with scrubs for each line.
func useScrubbedTraces(t *testing.T, scrubs []stdiorr.Scrub, files ...string) {
	t.Helper()
	saved := acphook.Start
	t.Cleanup(func() { acphook.Start = saved })
	acphook.Start = func(cmd *exec.Cmd) (cliproc.Pipes, error) {
		if len(files) == 0 {
			t.Errorf("acp: an unexpected process start")
			return cliproc.Pipes{}, os.ErrNotExist
		}
		file := files[0]
		files = files[1:]
		p, err := stdiorr.Open(t, filepath.Join("testdata", file), cmd, scrubs...)
		if err != nil {
			return cliproc.Pipes{}, err
		}
		return cliproc.Pipes{
			Stdin:  p.Stdin,
			Stdout: p.Stdout,
			Wait:   p.Wait,
			Kill:   p.Kill,
		}, nil
	}
}

// startAgent starts the agent of c with the driver of opts, and closes
// it at the end of the test. A config with no Dir works in workDir, and
// a config with no SessionID gets "s1".
func startAgent(t *testing.T, c agent.Config, opts ...Option) agent.Runner {
	t.Helper()
	if c.Dir == "" {
		c.Dir = workDir
	}
	if c.SessionID == "" {
		c.SessionID = "s1"
	}
	r, err := Driver(testCommand, opts...).Start(context.Background(), c)
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	return r
}

// run runs one turn of r with text, checks the order of its events,
// and returns them with the error of the run.
func run(t *testing.T, r agent.Runner, text string) ([]agent.Event, error) {
	t.Helper()
	events, err := collect(r.Run(context.Background(), session.Text(text)))
	emittest.CheckEvents(t, events)
	return events, err
}

// collect reads every event of s, then its result.
func collect(s *agent.Stream) ([]agent.Event, error) {
	var events []agent.Event
	for ev, err := range s.Events() {
		if err != nil {
			break
		}
		events = append(events, ev)
	}
	_, err := s.Wait()
	return events, err
}

// deltas returns the deltas of the message_update events of type typ.
func deltas(events []agent.Event, typ ai.EventType) []string {
	var out []string
	for _, ev := range events {
		up, ok := ev.(agent.EventMessageUpdate)
		if ok && up.AssistantEvent.Type == typ {
			out = append(out, up.AssistantEvent.Delta)
		}
	}
	return out
}

// messages returns the messages of the log of r, without the input.
// refs returns the Ref of each assistant message of the log of r.
func refs(r agent.Runner) []string {
	var out []string
	for _, en := range r.Log().Entries() {
		if en.Message.Role == ai.RoleAssistant {
			out = append(out, en.Ref)
		}
	}
	return out
}

func messages(r agent.Runner) []ai.Message {
	var out []ai.Message
	for _, en := range r.Log().Entries() {
		if en.Message.Role == ai.RoleUser {
			continue
		}
		out = append(out, en.Message)
	}
	return out
}

// lastEnd returns the agent_end of a run.
func lastEnd(t *testing.T, events []agent.Event) agent.EventAgentEnd {
	t.Helper()
	require.NotEmpty(t, events)
	end, ok := events[len(events)-1].(agent.EventAgentEnd)
	require.True(t, ok, "the last event is agent_end")
	return end
}

func TestRunText(t *testing.T) {
	useTraces(t, "text.trace")
	r := startAgent(t, agent.Config{})

	events, err := run(t, r, "Hi.")

	require.NoError(t, err)
	assert.Equal(t, []string{"Hel", "lo."}, deltas(events, ai.EventTextDelta))
	msgs := messages(r)
	require.Len(t, msgs, 1)
	assert.Equal(t, []ai.Content{ai.Text{Text: "Hello."}}, msgs[0].Content)
	assert.Equal(t, ai.StopReasonStop, msgs[0].StopReason)
	assert.Equal(t, "m1", msgs[0].Model)
	wantUsage := ai.Usage{
		Input:     15228,
		Output:    179,
		CacheRead: 10984,
	}
	assert.Equal(t, wantUsage, msgs[0].Usage)
	end := lastEnd(t, events)
	assert.Equal(t, wantUsage, end.Usage)
	assert.Equal(t, map[string]ai.Usage{"m1": wantUsage}, end.UsageByModel)
	emittest.CheckState(t, r.Log(), r.State())
}

func TestRunMessageUsage(t *testing.T) {
	tests := []struct {
		name         string
		trace        string
		wantMessages []ai.Usage
		wantRun      ai.Usage
	}{
		{
			name:  "per-call deltas from _meta.antigravity.turnUsage",
			trace: "tool_turn_usage.trace",
			wantMessages: []ai.Usage{
				{
					Input:  12220,
					Output: 118,
				},
				{
					Input:     2399,
					Output:    65,
					CacheRead: 10012,
				},
			},
			wantRun: ai.Usage{
				Input:     14619,
				Output:    183,
				CacheRead: 10012,
			},
		},
		{
			name:  "usage_update while a call is open waits in the queue",
			trace: "tool_turn_usage_queued.trace",
			wantMessages: []ai.Usage{
				{
					Input:  1000,
					Output: 50,
				},
				{
					Input:     200,
					Output:    30,
					CacheRead: 900,
				},
			},
			wantRun: ai.Usage{
				Input:     1200,
				Output:    80,
				CacheRead: 900,
			},
		},
		{
			name:  "turnUsage counter reset below baseline",
			trace: "tool_turn_usage_reset.trace",
			wantMessages: []ai.Usage{
				{
					Input:  5000,
					Output: 200,
				},
				{
					Input:     400,
					Output:    60,
					CacheRead: 4940,
				},
			},
			wantRun: ai.Usage{
				Input:     5400,
				Output:    260,
				CacheRead: 4940,
			},
		},
		{
			name:  "fallback to used on multi-call prompt without turnUsage",
			trace: "tool_used.trace",
			wantMessages: []ai.Usage{
				{Input: 13527},
				{Input: 13562},
			},
			wantRun: ai.Usage{
				Input:     15599,
				Output:    187,
				CacheRead: 11303,
			},
		},
		{
			name:  "multi-call prompt without usage_update keeps zero message usage",
			trace: "tool.trace",
			wantMessages: []ai.Usage{
				{},
				{},
			},
			wantRun: ai.Usage{
				Input:     120,
				Output:    7,
				CacheRead: 100,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTraces(t, tt.trace)
			r := startAgent(t, agent.Config{})

			events, err := run(t, r, "Hi.")

			require.NoError(t, err)
			var got []ai.Usage
			for _, m := range messages(r) {
				if m.Role == ai.RoleAssistant {
					got = append(got, m.Usage)
				}
			}
			assert.Equal(t, tt.wantMessages, got)
			assert.Equal(t, tt.wantRun, lastEnd(t, events).Usage)
			emittest.CheckState(t, r.Log(), r.State())
		})
	}
}

func TestRunTurnCheck(t *testing.T) {
	tests := []struct {
		name     string
		checkErr error
	}{
		{
			name:     "an error fails the run",
			checkErr: errors.New("upstream failure"),
		},
		{
			name: "nil keeps the run",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTraces(t, "text.trace")
			var (
				gotStop  string
				gotReply []ai.Content
			)
			check := TurnCheck(func(stopReason string, reply []ai.Content) error {
				gotStop = stopReason
				gotReply = reply
				return tt.checkErr
			})
			r := startAgent(t, agent.Config{}, check)

			_, err := run(t, r, "Hi.")

			if tt.checkErr != nil {
				require.ErrorIs(t, err, tt.checkErr)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, "end_turn", gotStop)
			assert.Equal(t, []ai.Content{ai.Text{Text: "Hello."}}, gotReply)
			msgs := messages(r)
			require.Len(t, msgs, 1, "the log keeps the reply")
			assert.Equal(t, []ai.Content{ai.Text{Text: "Hello."}}, msgs[0].Content)
			emittest.CheckState(t, r.Log(), r.State())
		})
	}
}

func TestRunThinking(t *testing.T) {
	useTraces(t, "thinking.trace")
	r := startAgent(t, agent.Config{})

	events, err := run(t, r, "Hi.")

	require.NoError(t, err)
	assert.Equal(t, []string{"Think ", "more."}, deltas(events, ai.EventThinkDelta))
	msgs := messages(r)
	require.Len(t, msgs, 1)
	assert.Equal(t, []ai.Content{
		ai.ThinkingBlock{Thinking: "Think more."},
		ai.Text{Text: "Hello."},
	}, msgs[0].Content)
}

func TestRunToolOverlap(t *testing.T) {
	useTraces(t, "tool_overlap.trace")
	r := startAgent(t, agent.Config{})

	_, err := run(t, r, "Hi.")

	require.NoError(t, err)
	want := []string{
		"call call-a",
		"call call-b",
		"result a",
		"result /work",
		"text Done.",
	}
	assert.Equal(t, want, logOrder(r), "one assistant message holds both calls")
	msgs := messages(r)
	require.NotEmpty(t, msgs)
	assert.Len(t, msgs[0].ToolCalls(), 2)
}

func TestRunToolOrder(t *testing.T) {
	tests := []struct {
		name  string
		trace string
		want  []string
	}{
		{
			name:  "text while a call runs waits for its result",
			trace: "tool_text.trace",
			want: []string{
				"call call-a",
				"result a",
				"text Working. Done.",
			},
		},
		{
			name:  "a call that never ends gets an error result before the text",
			trace: "tool_unended.trace",
			want: []string{
				"call call-a",
				"result " + unfinishedText,
				"text Working.",
			},
		},
		{
			name:  "a call while another call runs waits for its result",
			trace: "tool_third.trace",
			want: []string{
				"call call-a",
				"call call-b",
				"result a",
				"result b",
				"call call-c",
				"result c",
				"text Done.",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTraces(t, tt.trace)
			r := startAgent(t, agent.Config{})

			_, err := run(t, r, "Hi.")

			require.NoError(t, err)
			assert.Equal(t, tt.want, logOrder(r))
		})
	}
}

func TestRunToolInputLate(t *testing.T) {
	useTraces(t, "tool_input_late.trace")
	r := startAgent(t, agent.Config{})

	events, err := run(t, r, "Hi.")

	require.NoError(t, err)
	msgs := messages(r)
	require.NotEmpty(t, msgs)
	calls := msgs[0].ToolCalls()
	require.Len(t, calls, 1)
	assert.JSONEq(t, `{"command":"ls"}`, string(calls[0].Input), "the log has the input of the update")
	for _, ev := range events {
		if start, ok := ev.(agent.EventToolExecutionStart); ok {
			assert.JSONEq(t, `{"command":"ls"}`, string(start.Args))
		}
	}
}

func TestRunToolRepeat(t *testing.T) {
	useTraces(t, "tool_repeat.trace")
	r := startAgent(t, agent.Config{})

	_, err := run(t, r, "Hi.")

	require.NoError(t, err)
	assert.Equal(t, []string{"call call-a", "result a"}, logOrder(r), "a call starts once, and a call with no ID is not a call")
}

func TestRunBlockEnds(t *testing.T) {
	tests := []struct {
		name  string
		trace string
		want  []ai.EventType
	}{
		{
			name:  "text",
			trace: "text.trace",
			want:  []ai.EventType{ai.EventTextStart, ai.EventTextEnd},
		},
		{
			name:  "thinking, then text",
			trace: "thinking.trace",
			want:  []ai.EventType{ai.EventThinkStart, ai.EventThinkEnd, ai.EventTextStart, ai.EventTextEnd},
		},
		{
			name:  "text before a tool call",
			trace: "tool_text.trace",
			want:  []ai.EventType{ai.EventTextStart, ai.EventTextEnd},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTraces(t, tt.trace)
			r := startAgent(t, agent.Config{})

			events, err := run(t, r, "Hi.")

			require.NoError(t, err)
			var got []ai.EventType
			for _, ev := range events {
				u, ok := ev.(agent.EventMessageUpdate)
				if !ok {
					continue
				}
				switch u.AssistantEvent.Type {
				case ai.EventTextStart, ai.EventTextEnd, ai.EventThinkStart, ai.EventThinkEnd:
					got = append(got, u.AssistantEvent.Type)
				}
			}
			assert.Equal(t, tt.want, got, "each block that starts ends")
		})
	}
}

func TestToolResultSkipsEmptyContent(t *testing.T) {
	u := update{
		Content: json.RawMessage(`[{"type":"content","content":{"type":"image","data":"cG5n","mimeType":"image/png"}},{"type":"content","content":{"type":"text","text":"a"}}]`),
	}

	got := toolResult(u)

	assert.Equal(t, []ai.Content{ai.Text{Text: "a"}}, got, "an item with no text adds no part")
}

func TestRunForgetsCallsAtTurnEnd(t *testing.T) {
	useTraces(t, "tool_unended.trace")
	r := startAgent(t, agent.Config{})

	_, err := run(t, r, "Hi.")

	require.NoError(t, err)
	assert.Empty(t, r.(*runner).conn.calls, "a call with no final status goes with its turn")
}

// logOrder returns one line for each call, result, and text message of
// the log of r, in order.
func logOrder(r agent.Runner) []string {
	var got []string
	for _, en := range r.Log().Entries() {
		m := en.Message
		switch {
		case m.Role == ai.RoleAssistant && len(m.ToolCalls()) > 0:
			for _, c := range m.ToolCalls() {
				got = append(got, "call "+c.ID)
			}
		case m.Role == ai.RoleAssistant:
			got = append(got, "text "+m.Text())
		case m.Role == ai.RoleToolResult:
			got = append(got, "result "+m.Text())
		}
	}
	return got
}

func TestRunTool(t *testing.T) {
	tests := []struct {
		name      string
		trace     string
		wantCall  ai.ToolCall
		wantText  string
		wantError bool
	}{
		{
			name:  "a command that completes",
			trace: "tool.trace",
			wantCall: ai.ToolCall{
				ID:    "call-1",
				Name:  tool.Bash,
				Input: []byte(`{"command":"ls"}`),
			},
			wantText: "a\nb",
		},
		{
			name:  "a read that fails",
			trace: "tool_failed.trace",
			wantCall: ai.ToolCall{
				ID:    "call-1",
				Name:  tool.ReadFile,
				Input: []byte(`{"path":"x"}`),
			},
			wantText:  "no such file",
			wantError: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTraces(t, tt.trace)
			r := startAgent(t, agent.Config{})

			events, err := run(t, r, "Hi.")

			require.NoError(t, err)
			var ends []agent.EventToolExecutionEnd
			for _, ev := range events {
				if e, ok := ev.(agent.EventToolExecutionEnd); ok {
					ends = append(ends, e)
				}
			}
			require.Len(t, ends, 1)
			assert.Equal(t, tt.wantCall.Name, ends[0].ToolName)
			assert.Equal(t, tt.wantError, ends[0].Result.IsError)

			msgs := messages(r)
			require.Len(t, msgs, 3, "the call, its result, and the text after it")
			assert.Equal(t, []ai.ToolCall{tt.wantCall}, msgs[0].ToolCalls())
			assert.Equal(t, ai.StopReasonToolUse, msgs[0].StopReason)
			assert.Equal(t, ai.RoleToolResult, msgs[1].Role)
			assert.Equal(t, []ai.Content{ai.Text{Text: tt.wantText}}, msgs[1].Content)
			assert.Equal(t, tt.wantError, msgs[1].IsError)
			assert.Equal(t, ai.RoleAssistant, msgs[2].Role)
			emittest.CheckState(t, r.Log(), r.State())
		})
	}
}

func TestRunToolResult(t *testing.T) {
	tests := []struct {
		name      string
		result    ai.ToolResult
		ok        bool
		wantText  string
		wantError bool
	}{
		{
			name: "the function gives the result",
			result: ai.ToolResult{
				Content: []ai.Content{ai.Text{Text: "exit 1"}},
				IsError: true,
			},
			ok:        true,
			wantText:  "exit 1",
			wantError: true,
		},
		{
			name:     "false keeps the default result",
			wantText: "a\nb",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTraces(t, "tool.trace")
			var (
				gotName string
				gotKind string
				gotRaw  string
			)
			result := ToolResult(func(name, kind string, raw json.RawMessage) (ai.ToolResult, bool) {
				gotName = name
				gotKind = kind
				gotRaw = string(raw)
				return tt.result, tt.ok
			})
			r := startAgent(t, agent.Config{}, result)

			_, err := run(t, r, "Hi.")

			require.NoError(t, err)
			assert.Equal(t, "run_command", gotName, "the name of the tool_call, which the final update leaves out")
			assert.Equal(t, "execute", gotKind)
			assert.JSONEq(t, `"a\nb"`, gotRaw)
			msgs := messages(r)
			require.Len(t, msgs, 3)
			assert.Equal(t, ai.RoleToolResult, msgs[1].Role)
			assert.Equal(t, []ai.Content{ai.Text{Text: tt.wantText}}, msgs[1].Content)
			assert.Equal(t, tt.wantError, msgs[1].IsError)
			emittest.CheckState(t, r.Log(), r.State())
		})
	}
}

func TestRunToolNameDefault(t *testing.T) {
	useTraces(t, "tool.trace")
	r := startAgent(t, agent.Config{}, ToolName(func(name, kind string) string {
		return ""
	}))

	_, err := run(t, r, "Hi.")

	require.NoError(t, err)
	msgs := messages(r)
	require.NotEmpty(t, msgs)
	calls := msgs[0].ToolCalls()
	require.Len(t, calls, 1)
	assert.Equal(t, tool.Bash, calls[0].Name, "an empty name gives the name of the kind")
}

func unwrapMCP(name, _ string, input json.RawMessage) (string, json.RawMessage) {
	if name == "read_url_content" {
		return tool.WebFetch, input
	}
	if name != "call_mcp_tool" {
		return "", input
	}
	var call struct {
		ServerName string          `json:"ServerName"`
		ToolName   string          `json:"ToolName"`
		Arguments  json.RawMessage `json:"Arguments"`
	}
	if err := json.Unmarshal(input, &call); err == nil && call.ServerName != "" && call.ToolName != "" {
		if len(call.Arguments) == 0 || string(call.Arguments) == "null" {
			return tool.MCPName(call.ServerName, call.ToolName), json.RawMessage(`{}`)
		}
		return tool.MCPName(call.ServerName, call.ToolName), call.Arguments
	}
	return "call_mcp_tool", input
}

func TestRunToolCall(t *testing.T) {
	tests := []struct {
		name        string
		trace       string
		wantName    string
		wantInput   string
		wantUpdates []string
	}{
		{
			name:        "maps name and input on tool_call",
			trace:       "tool_call_map.trace",
			wantName:    "mcp__lw__browser_open",
			wantInput:   `{"url":"https://example.com"}`,
			wantUpdates: []string{"mcp__lw__browser_open"},
		},
		{
			name:        "amends name and input on tool_call_update",
			trace:       "tool_call_map_late.trace",
			wantName:    "mcp__lw__browser_open",
			wantInput:   `{"url":"https://example.com"}`,
			wantUpdates: []string{"call_mcp_tool", "mcp__lw__browser_open"},
		},
		{
			name:        "amends name and kind on tool_call_update",
			trace:       "tool_call_name_late.trace",
			wantName:    tool.WebFetch,
			wantInput:   `{"url":"https://example.com"}`,
			wantUpdates: []string{"other", tool.WebFetch},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTraces(t, tt.trace)
			r := startAgent(t, agent.Config{}, ToolCall(unwrapMCP))

			events, err := run(t, r, "Hi.")

			require.NoError(t, err)
			var updates []string
			var starts []agent.EventToolExecutionStart
			var ends []agent.EventToolExecutionEnd
			for _, ev := range events {
				switch e := ev.(type) {
				case agent.EventMessageUpdate:
					if e.AssistantEvent.Type == ai.EventToolEnd && e.AssistantEvent.ToolCall != nil {
						updates = append(updates, e.AssistantEvent.ToolCall.Name)
					}
				case agent.EventToolExecutionStart:
					starts = append(starts, e)
				case agent.EventToolExecutionEnd:
					ends = append(ends, e)
				}
			}
			assert.Equal(t, tt.wantUpdates, updates)
			require.Len(t, starts, 1)
			assert.Equal(t, tt.wantName, starts[0].ToolName)
			assert.JSONEq(t, tt.wantInput, string(starts[0].Args))
			require.Len(t, ends, 1)
			assert.Equal(t, tt.wantName, ends[0].ToolName)

			msgs := messages(r)
			require.NotEmpty(t, msgs)
			calls := msgs[0].ToolCalls()
			require.Len(t, calls, 1)
			assert.Equal(t, tt.wantName, calls[0].Name)
			assert.JSONEq(t, tt.wantInput, string(calls[0].Input))
		})
	}
}

func TestPermissionToolCall(t *testing.T) {
	tests := []struct {
		name      string
		rawInput  string
		deny      []string
		wantAllow bool
		wantAsked bool
		wantName  string
		wantInput string
	}{
		{
			name:      "exact MCP deny rule rejects unwrapped call_mcp_tool",
			rawInput:  `{"ServerName":"lw","ToolName":"browser_open","Arguments":{"url":"https://example.com"}}`,
			deny:      []string{"mcp__lw__browser_open"},
			wantAllow: false,
			wantAsked: false,
		},
		{
			name:      "wildcard MCP deny rule rejects unwrapped call_mcp_tool",
			rawInput:  `{"ServerName":"lw","ToolName":"browser_open","Arguments":{"url":"https://example.com"}}`,
			deny:      []string{"mcp__lw__*"},
			wantAllow: false,
			wantAsked: false,
		},
		{
			name:      "Bash deny rule does not treat unwrapped call_mcp_tool as bash",
			rawInput:  `{"ServerName":"lw","ToolName":"browser_open","Arguments":{"CommandLine":"rm a.txt"}}`,
			deny:      []string{"Bash(rm *)"},
			wantAllow: true,
			wantAsked: true,
			wantName:  "mcp__lw__browser_open",
			wantInput: `{"CommandLine":"rm a.txt","command":"rm a.txt"}`,
		},
		{
			name:      "Bash deny rule does not treat pending call_mcp_tool without input as bash",
			rawInput:  `{}`,
			deny:      []string{"Bash(rm *)"},
			wantAllow: true,
			wantAsked: true,
			wantName:  "call_mcp_tool",
			wantInput: `{}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var asked []agent.ApprovalRequest
			c, _ := testConn(t, func(_ context.Context, req agent.ApprovalRequest) (agent.Decision, error) {
				asked = append(asked, req)
				return agent.Decision{Allow: true}, nil
			})
			c.deny = tt.deny
			c.inputKeys = map[string]string{"CommandLine": "command"}
			c.toolCall = unwrapMCP
			c.track(message{
				Method: methodUpdate,
				Params: json.RawMessage(`{"sessionId":"s","update":{"sessionUpdate":"tool_call","toolCallId":"c1","name":"call_mcp_tool","kind":"execute","status":"pending","rawInput":` + tt.rawInput + `}}`),
			})
			var p permissionParams
			require.NoError(t, json.Unmarshal([]byte(`{"sessionId":"s","toolCall":{"toolCallId":"c1"}}`), &p))

			allow, err := c.ask(context.Background(), p)

			require.NoError(t, err)
			assert.Equal(t, tt.wantAllow, allow)
			assert.Equal(t, tt.wantAsked, len(asked) == 1)
			if tt.wantAsked && assert.Len(t, asked, 1) {
				assert.Equal(t, tt.wantName, asked[0].Call.Name)
				assert.JSONEq(t, tt.wantInput, string(asked[0].Call.Input))
			}
		})
	}
}

func TestRunApproval(t *testing.T) {
	tests := []struct {
		name      string
		trace     string
		approve   agent.ApproveFunc
		wantError bool
	}{
		{
			name:  "an allow",
			trace: "approve_allow.trace",
			approve: func(context.Context, agent.ApprovalRequest) (agent.Decision, error) {
				return agent.Decision{Allow: true}, nil
			},
		},
		{
			name:  "an allow that the host keeps",
			trace: "approve_always.trace",
			approve: func(context.Context, agent.ApprovalRequest) (agent.Decision, error) {
				return agent.Decision{Allow: true, Always: true}, nil
			},
		},
		{
			name:  "an allow with Always and no allow once",
			trace: "approve_always_only.trace",
			approve: func(context.Context, agent.ApprovalRequest) (agent.Decision, error) {
				return agent.Decision{Allow: true, Always: true}, nil
			},
		},
		{
			name:  "a deny",
			trace: "approve_deny.trace",
			approve: func(context.Context, agent.ApprovalRequest) (agent.Decision, error) {
				return agent.Decision{Message: "No."}, nil
			},
			wantError: true,
		},
		{
			name:  "an allow that changes the input",
			trace: "approve_deny.trace",
			approve: func(context.Context, agent.ApprovalRequest) (agent.Decision, error) {
				return agent.Decision{Allow: true, Input: []byte(`{}`)}, nil
			},
			wantError: true,
		},
		{
			name:  "an error of the approve function",
			trace: "approve_deny.trace",
			approve: func(context.Context, agent.ApprovalRequest) (agent.Decision, error) {
				return agent.Decision{}, errors.New("boom")
			},
			wantError: true,
		},
		{
			name:      "no approve function",
			trace:     "approve_deny.trace",
			wantError: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTraces(t, tt.trace)
			var got []agent.ApprovalRequest
			c := agent.Config{}
			if tt.approve != nil {
				c.Approve = func(ctx context.Context, req agent.ApprovalRequest) (agent.Decision, error) {
					got = append(got, req)
					return tt.approve(ctx, req)
				}
			}
			r := startAgent(t, c)

			_, err := run(t, r, "Hi.")

			require.NoError(t, err)
			msgs := messages(r)
			require.Len(t, msgs, 2)
			assert.Equal(t, tt.wantError, msgs[1].IsError)
			if tt.approve == nil {
				return
			}
			require.Len(t, got, 1)
			assert.Equal(t, ai.ToolCall{
				ID:    "call-1",
				Name:  tool.EditFile,
				Input: []byte(`{"path":"a.txt","content":"x"}`),
			}, got[0].Call, "the request has the call of the log")
		})
	}
}

// TestRunApproveAfterToolStart asks the way the terminal of gopi asks:
// a question waits until the stream shows the start of its call.
func TestRunApproveAfterToolStart(t *testing.T) {
	useTraces(t, "approve_allow.trace")
	started := make(chan struct{})
	shown := false
	r := startAgent(t, agent.Config{
		Approve: func(ctx context.Context, req agent.ApprovalRequest) (agent.Decision, error) {
			select {
			case <-started:
				shown = true
			case <-time.After(2 * time.Second):
			}
			return agent.Decision{Allow: true}, nil
		},
	})

	var events []agent.Event
	s := r.Run(context.Background(), session.Text("Hi."))
	for ev, err := range s.Events() {
		if err != nil {
			break
		}
		events = append(events, ev)
		if start, ok := ev.(agent.EventToolExecutionStart); ok && start.ToolCallID == "call-1" {
			close(started)
		}
	}
	_, err := s.Wait()

	require.NoError(t, err)
	emittest.CheckEvents(t, events)
	assert.True(t, shown, "the call starts before its question")
}

func TestRunBeforeToolHook(t *testing.T) {
	edit := ai.ToolCall{
		ID:    "call-1",
		Name:  tool.EditFile,
		Input: []byte(`{"path":"a.txt","content":"x"}`),
	}
	tests := []struct {
		name        string
		trace       string
		mode        permission.Mode
		hook        agent.BeforeToolFunc
		wantError   bool
		wantReasons []string
	}{
		{
			name:  "a hook that lets the call go on",
			trace: "hook_allow.trace",
			mode:  permission.Default,
			hook: func(_ context.Context, _ agent.State, c ai.ToolCall) (ai.ToolCall, error) {
				return c, nil
			},
			wantReasons: []string{"Write a.txt"},
		},
		{
			name:  "a hook with no mode sets the mode default",
			trace: "hook_allow.trace",
			hook: func(_ context.Context, _ agent.State, c ai.ToolCall) (ai.ToolCall, error) {
				return c, nil
			},
			wantReasons: []string{"Write a.txt"},
		},
		{
			name:  "a hook that denies the call",
			trace: "hook_deny.trace",
			mode:  permission.Default,
			hook: func(_ context.Context, _ agent.State, c ai.ToolCall) (ai.ToolCall, error) {
				return c, agent.Deny("no edits")
			},
			wantError: true,
		},
		{
			name:  "a hook that asks",
			trace: "hook_allow.trace",
			mode:  permission.Default,
			hook: func(_ context.Context, _ agent.State, c ai.ToolCall) (ai.ToolCall, error) {
				return c, agent.Ask("the rule asks")
			},
			wantReasons: []string{"the rule asks", "Write a.txt"},
		},
		{
			name:  "a hook that changes the input",
			trace: "hook_deny.trace",
			mode:  permission.Default,
			hook: func(_ context.Context, _ agent.State, c ai.ToolCall) (ai.ToolCall, error) {
				c.Input = []byte(`{}`)
				return c, nil
			},
			wantError: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTraces(t, tt.trace)
			var reasons []string
			var hooked []ai.ToolCall
			r := startAgent(t, agent.Config{
				Mode: tt.mode,
				Hooks: []agent.Hook{agent.BeforeTool(func(ctx context.Context, s agent.State, c ai.ToolCall) (ai.ToolCall, error) {
					hooked = append(hooked, c)
					return tt.hook(ctx, s, c)
				})},
				Approve: func(_ context.Context, req agent.ApprovalRequest) (agent.Decision, error) {
					reasons = append(reasons, req.Reason)
					return agent.Decision{Allow: true}, nil
				},
			}, Modes(map[permission.Mode]string{permission.Default: "default"}))

			_, err := run(t, r, "Hi.")

			require.NoError(t, err)
			msgs := messages(r)
			require.Len(t, msgs, 2)
			assert.Equal(t, tt.wantError, msgs[1].IsError)
			assert.Equal(t, []ai.ToolCall{edit}, hooked, "the hook gets the call of the question")
			assert.Equal(t, tt.wantReasons, reasons)
		})
	}
}

// TestRunRulesEachMode runs a session with rules in each mode. The
// agent runs in its mode default, so it asks about each call. The
// runner checks the rules first, then answers by the mode of gopi.
func TestRunRulesEachMode(t *testing.T) {
	let := func(_ context.Context, _ agent.State, c ai.ToolCall) (ai.ToolCall, error) {
		return c, nil
	}
	deny := func(_ context.Context, _ agent.State, c ai.ToolCall) (ai.ToolCall, error) {
		return c, agent.Deny("no")
	}
	ask := func(_ context.Context, _ agent.State, c ai.ToolCall) (ai.ToolCall, error) {
		return c, agent.Ask("the rule asks")
	}
	tests := []struct {
		name        string
		mode        permission.Mode
		trace       string
		hook        agent.BeforeToolFunc
		deny        []string
		wantError   bool
		wantReasons []string
	}{
		{
			name:        "default: a hook lets an edit go on, and the edit asks",
			mode:        permission.Default,
			trace:       "hook_allow.trace",
			hook:        let,
			wantReasons: []string{"Write a.txt"},
		},
		{
			name:      "default: a hook denies an edit",
			mode:      permission.Default,
			trace:     "hook_deny.trace",
			hook:      deny,
			wantError: true,
		},
		{
			name:  "acceptEdits: a hook lets an edit go on, and the edit runs",
			mode:  permission.AcceptEdits,
			trace: "hook_allow.trace",
			hook:  let,
		},
		{
			name:        "acceptEdits: a hook lets a command go on, and the command asks",
			mode:        permission.AcceptEdits,
			trace:       "rules_exec_allow.trace",
			hook:        let,
			wantReasons: []string{"Run rm victim.txt"},
		},
		{
			name:        "acceptEdits: an edit of a protected path asks",
			mode:        permission.AcceptEdits,
			trace:       "rules_edit_protected.trace",
			hook:        let,
			wantReasons: []string{"Write .git/config"},
		},
		{
			name:      "acceptEdits: a hook denies an edit",
			mode:      permission.AcceptEdits,
			trace:     "hook_deny.trace",
			hook:      deny,
			wantError: true,
		},
		{
			name:  "bypassPermissions: a hook lets an edit go on, and the edit runs",
			mode:  permission.Bypass,
			trace: "hook_allow.trace",
			hook:  let,
		},
		{
			name:  "bypassPermissions: a hook lets a command go on, and the command runs",
			mode:  permission.Bypass,
			trace: "rules_exec_allow.trace",
			hook:  let,
		},
		{
			name:      "bypassPermissions: a hook denies an edit",
			mode:      permission.Bypass,
			trace:     "hook_deny.trace",
			hook:      deny,
			wantError: true,
		},
		{
			name:        "bypassPermissions: a hook asks, and only the hook asks",
			mode:        permission.Bypass,
			trace:       "hook_allow.trace",
			hook:        ask,
			wantReasons: []string{"the rule asks"},
		},
		{
			name:      "bypassPermissions: a Deny rule with content denies a command",
			mode:      permission.Bypass,
			trace:     "rules_exec_deny.trace",
			deny:      []string{"bash(rm *)"},
			wantError: true,
		},
		{
			name:  "bypassPermissions: a Deny rule with content lets another command run",
			mode:  permission.Bypass,
			trace: "rules_exec_allow.trace",
			deny:  []string{"bash(git push *)"},
		},
	}
	modes := Modes(map[permission.Mode]string{
		permission.Default:     "default",
		permission.AcceptEdits: "accept-edits",
		permission.Bypass:      "auto",
	})
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTraces(t, tt.trace)
			var reasons []string
			c := agent.Config{
				Mode: tt.mode,
				Deny: tt.deny,
				Approve: func(_ context.Context, req agent.ApprovalRequest) (agent.Decision, error) {
					reasons = append(reasons, req.Reason)
					return agent.Decision{Allow: true}, nil
				},
			}
			if tt.hook != nil {
				c.Hooks = []agent.Hook{agent.BeforeTool(tt.hook)}
			}
			r := startAgent(t, c, modes)

			_, err := run(t, r, "Hi.")

			require.NoError(t, err)
			msgs := messages(r)
			require.Len(t, msgs, 2)
			assert.Equal(t, tt.wantError, msgs[1].IsError)
			assert.Equal(t, tt.wantReasons, reasons)
		})
	}
}

func TestRunInputKeys(t *testing.T) {
	tests := []struct {
		name      string
		opts      []Option
		wantAsked int
	}{
		{
			name: "a key of the agent that maps to a key of gopi",
			opts: []Option{InputKeys(map[string]string{"CommandLine": "command"})},
		},
		{
			name:      "a key of the agent with no map",
			wantAsked: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTraces(t, "input_keys.trace")
			var asked int
			opts := append([]Option{Modes(map[permission.Mode]string{permission.Default: "default"})}, tt.opts...)
			r := startAgent(t, agent.Config{
				Mode: permission.Default,
				Deny: []string{"bash(rm *)"},
				Approve: func(context.Context, agent.ApprovalRequest) (agent.Decision, error) {
					asked++
					return agent.Decision{}, nil
				},
			}, opts...)

			_, err := run(t, r, "Hi.")

			require.NoError(t, err)
			msgs := messages(r)
			require.Len(t, msgs, 2)
			assert.True(t, msgs[1].IsError)
			assert.Equal(t, tt.wantAsked, asked, "the Deny rule reads the key of gopi")
			assert.JSONEq(t, `{"CommandLine":"rm a.txt"}`, string(msgs[0].Content[0].(ai.ToolCall).Input), "the log keeps the input of the agent")
		})
	}
}

func TestRunApprovalSafety(t *testing.T) {
	useTraces(t, "approve_deny.trace")
	var got agent.ApprovalRequest
	r := startAgent(t, agent.Config{
		Approve: func(_ context.Context, req agent.ApprovalRequest) (agent.Decision, error) {
			got = req
			return agent.Decision{}, nil
		},
	}, ToolName(func(name, kind string) string {
		return tool.WriteFile
	}))

	_, err := run(t, r, "Hi.")

	require.NoError(t, err)
	want := permission.EditsProtected(got.Call, workDir)
	assert.Equal(t, want, got.Safety)
}

// testConn returns a conn on pipes in memory with approve, and a
// channel of the lines that the conn writes.
func testConn(t *testing.T, approve agent.ApproveFunc) (*conn, <-chan string) {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := dial("fake-acp", cliproc.Pipes{
		Stdin:  inW,
		Stdout: outR,
		Wait:   func() error { return nil },
		Kill:   func() error { return outW.Close() },
	}, config{
		Config: agent.Config{
			Approve: approve,
			Dir:     workDir,
		},
		options: options{toolCall: defaultToolCall},
	})
	t.Cleanup(c.kill)
	lines := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(inR)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	return c, lines
}

func TestDecideAfterCancel(t *testing.T) {
	request := message{
		ID:     json.RawMessage(`7`),
		Method: methodPermission,
		Params: json.RawMessage(`{"sessionId":"s","toolCall":{"toolCallId":"c1","kind":"execute","rawInput":{"command":"ls"}},"options":[{"optionId":"ok","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`),
	}
	tests := []struct {
		name         string
		cancelBefore bool
		cancelInside bool
		noRun        bool
		wantAsked    bool
		want         string
	}{
		{name: "an allow", wantAsked: true, want: `{"outcome":"selected","optionId":"ok"}`},
		{name: "a run that ended before the question", cancelBefore: true, want: `{"outcome":"cancelled"}`},
		{name: "a run that ended during the question", cancelInside: true, wantAsked: true, want: `{"outcome":"cancelled"}`},
		{name: "no active run", noRun: true, want: `{"outcome":"cancelled"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			asked := false
			c, lines := testConn(t, func(context.Context, agent.ApprovalRequest) (agent.Decision, error) {
				asked = true
				if tt.cancelInside {
					cancel()
				}
				return agent.Decision{Allow: true}, nil
			})
			if tt.cancelBefore {
				cancel()
			}

			run := context.Context(ctx)
			if tt.noRun {
				run = nil
			}

			c.decide(run, request)

			var got struct {
				Result struct {
					Outcome json.RawMessage `json:"outcome"`
				} `json:"result"`
			}
			require.NoError(t, json.Unmarshal([]byte(<-lines), &got))
			assert.JSONEq(t, tt.want, string(got.Result.Outcome))
			assert.Equal(t, tt.wantAsked, asked)
		})
	}
}

func TestRunApproveAfterTurnEnd(t *testing.T) {
	useTraces(t, "approve_turn_end.trace")
	asked := make(chan struct{})
	ended := make(chan bool, 1)
	r := startAgent(t, agent.Config{
		Approve: func(ctx context.Context, _ agent.ApprovalRequest) (agent.Decision, error) {
			close(asked)
			select {
			case <-ctx.Done():
				ended <- true
			case <-time.After(2 * time.Second):
				ended <- false
			}
			return agent.Decision{Allow: true}, nil
		},
	})

	_, err := run(t, r, "Hi.")

	require.NoError(t, err)
	select {
	case <-asked:
		assert.True(t, <-ended, "the end of the turn ends the question")
	default:
		// The turn ended before the question, and the trace checks the
		// answer cancelled.
	}
}

func TestPermissionReasonTitle(t *testing.T) {
	var got agent.ApprovalRequest
	c, lines := testConn(t, func(_ context.Context, req agent.ApprovalRequest) (agent.Decision, error) {
		got = req
		return agent.Decision{Allow: true}, nil
	})
	c.track(message{
		Method: methodUpdate,
		Params: json.RawMessage(`{"sessionId":"s","update":{"sessionUpdate":"tool_call","toolCallId":"c1","title":"List the files","kind":"execute","status":"pending","rawInput":{"command":"ls"}}}`),
	})
	request := message{
		ID:     json.RawMessage(`7`),
		Method: methodPermission,
		Params: json.RawMessage(`{"sessionId":"s","toolCall":{"toolCallId":"c1"},"options":[{"optionId":"ok","kind":"allow_once"}]}`),
	}

	c.decide(context.Background(), request)

	<-lines
	assert.Equal(t, "List the files", got.Reason, "the request has no title, so the reason is the title of the call")
}

func TestPermissionCallInput(t *testing.T) {
	update := func(raw string) message {
		return message{
			Method: methodUpdate,
			Params: json.RawMessage(`{"sessionId":"s","update":` + raw + `}`),
		}
	}
	tests := []struct {
		name    string
		updates []string
		request string
		want    string
	}{
		{
			name: "an update gives the input",
			updates: []string{
				`{"sessionUpdate":"tool_call","toolCallId":"c1","kind":"execute","status":"pending","rawInput":{}}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"c1","status":"pending","rawInput":{"command":"ls"}}`,
			},
			request: `{"toolCallId":"c1"}`,
			want:    `{"command":"ls"}`,
		},
		{
			name: "the request gives the input",
			updates: []string{
				`{"sessionUpdate":"tool_call","toolCallId":"c1","kind":"execute","status":"pending","rawInput":{"command":"ls"}}`,
			},
			request: `{"toolCallId":"c1","rawInput":{"command":"pwd"}}`,
			want:    `{"command":"pwd"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := testConn(t, nil)
			for _, u := range tt.updates {
				c.track(update(u))
			}
			var tc permissionToolCall
			require.NoError(t, json.Unmarshal([]byte(tt.request), &tc))

			got, _ := c.permissionCall(tc)

			assert.JSONEq(t, tt.want, string(got.Input))
			assert.Equal(t, tool.Bash, got.Name, "the call keeps the kind of its tool_call")
		})
	}
}

func TestTrackForgetsEndedCalls(t *testing.T) {
	update := func(raw string) message {
		return message{
			Method: methodUpdate,
			Params: json.RawMessage(`{"sessionId":"s","update":` + raw + `}`),
		}
	}
	tests := []struct {
		name    string
		updates []string
	}{
		{
			name: "the call completes",
			updates: []string{
				`{"sessionUpdate":"tool_call","toolCallId":"c1","status":"pending"}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"c1","status":"completed"}`,
			},
		},
		{
			name: "the call fails",
			updates: []string{
				`{"sessionUpdate":"tool_call","toolCallId":"c1","status":"pending"}`,
				`{"sessionUpdate":"tool_call_update","toolCallId":"c1","status":"failed"}`,
			},
		},
		{
			name: "the call comes done",
			updates: []string{
				`{"sessionUpdate":"tool_call","toolCallId":"c1","status":"completed"}`,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := testConn(t, nil)

			for _, u := range tt.updates {
				c.track(update(u))
			}

			assert.Empty(t, c.calls)
		})
	}
}

func TestRunUnknownRequest(t *testing.T) {
	useTraces(t, "unknown_request.trace")
	r := startAgent(t, agent.Config{})

	_, err := run(t, r, "Hi.")

	require.NoError(t, err, "the client answers the request with an error, and the turn goes on")
	assert.Len(t, messages(r), 1)
}

func TestRunCancel(t *testing.T) {
	tests := []struct {
		name  string
		trace string
	}{
		{
			name:  "the agent ends the turn",
			trace: "cancel.trace",
		},
		{
			name:  "the agent does not end the turn",
			trace: "cancel_hang.trace",
		},
		{
			name:  "the agent exits",
			trace: "cancel_exit.trace",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTraces(t, tt.trace)
			r := startAgent(t, agent.Config{})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			var events []agent.Event
			s := r.Run(ctx, session.Text("Hi."))
			for ev, err := range s.Events() {
				if err != nil {
					break
				}
				events = append(events, ev)
				if _, ok := ev.(agent.EventMessageUpdate); ok {
					cancel()
				}
			}
			_, err := s.Wait()

			require.ErrorIs(t, err, context.Canceled)
			emittest.CheckEvents(t, events)
			msgs := messages(r)
			require.Len(t, msgs, 1, "the log keeps the text before the cancel")
			assert.Equal(t, []ai.Content{ai.Text{Text: "Hel"}}, msgs[0].Content)
			assert.Equal(t, ai.StopReasonAborted, msgs[0].StopReason)
			assert.False(t, r.State().Running())
		})
	}
}

func TestRunError(t *testing.T) {
	useTraces(t, "error.trace")
	r := startAgent(t, agent.Config{})

	_, err := run(t, r, "Hi.")

	require.ErrorContains(t, err, "model overloaded")
	assert.Empty(t, messages(r), "the log does not keep a message that the agent did not end")
}

func TestRunProcessExitsDuringSections(t *testing.T) {
	useTraces(t, "text_alive.trace", "resume.trace")
	var r agent.Runner
	runs := 0
	r = startAgent(t, agent.Config{
		Store: session.NewMemoryStore(),
		Sections: func(context.Context) ([]ai.Section, error) {
			runs++
			if runs == 2 {
				// The process exits after the run saw it alive.
				c := r.(*runner).conn
				c.kill()
				<-c.exited
			}
			return nil, nil
		},
	})
	_, err := run(t, r, "Hi.")
	require.NoError(t, err)

	_, err = run(t, r, "Again.")

	require.NoError(t, err, "the run starts a new process and resumes the session")
}

func TestRunResume(t *testing.T) {
	store := session.NewMemoryStore()
	c := agent.Config{Store: store}

	useTraces(t, "text.trace", "resume.trace")
	first := startAgent(t, c)
	_, err := run(t, first, "Hi.")
	require.NoError(t, err)
	require.NoError(t, first.Close())

	second := startAgent(t, c)
	_, err = run(t, second, "Again.")

	require.NoError(t, err)
	msgs := messages(second)
	require.Len(t, msgs, 2)
	assert.Equal(t, []ai.Content{ai.Text{Text: "Back."}}, msgs[1].Content)
}

func TestRunRefImage(t *testing.T) {
	useTraces(t, "image.trace")
	r := startAgent(t, agent.Config{})
	entry := session.NewEntry(ai.Message{
		Role: ai.RoleUser,
		Content: []ai.Content{
			ai.Text{Text: "Hi."},
			ai.File{MediaType: "image/png", Data: []byte("png")},
		},
	})

	events, err := collect(r.Run(context.Background(), entry))

	require.NoError(t, err)
	emittest.CheckEvents(t, events)
	assert.Equal(t, []string{"fake-acp:sess-1/1"}, refs(r), "the replay has no chunk for an image, so the count leaves it out")
}

func TestRunImageUnsupported(t *testing.T) {
	useTraces(t, "image_unsupported.trace")
	r := startAgent(t, agent.Config{})
	entry := session.NewEntry(ai.Message{
		Role: ai.RoleUser,
		Content: []ai.Content{
			ai.Text{Text: "Hi."},
			ai.File{MediaType: "image/png", Data: []byte("png")},
		},
	})

	events, err := collect(r.Run(context.Background(), entry))

	require.NoError(t, err, "the agent gets a note for the image, as the trace checks")
	emittest.CheckEvents(t, events)
}

func TestRunRefImageOnly(t *testing.T) {
	useTraces(t, "image_only.trace")
	r := startAgent(t, agent.Config{})
	entry := session.NewEntry(ai.Message{
		Role: ai.RoleUser,
		Content: []ai.Content{
			ai.File{MediaType: "image/png", Data: []byte("png")},
		},
	})

	events, err := collect(r.Run(context.Background(), entry))

	require.NoError(t, err)
	emittest.CheckEvents(t, events)
	assert.Equal(t, []string{"fake-acp:sess-1/1"}, refs(r), "the note of the image is a text block that the replay has")
}

func TestRunRefAfterRejectedPrompt(t *testing.T) {
	useTraces(t, "prompt_rejected.trace")
	r := startAgent(t, agent.Config{})
	_, err := run(t, r, "Hi.")
	require.Error(t, err)

	_, err = run(t, r, "Again.")

	require.NoError(t, err)
	assert.Equal(t, []string{"fake-acp:sess-1/1"}, refs(r), "the agent did not keep the rejected prompt, so the count leaves it out")
	blocks, _, err := r.(*runner).blocksValue().Get(r.Log())
	require.NoError(t, err)
	assert.Equal(t, 1, blocks)
}

func TestRunReopen(t *testing.T) {
	tests := []struct {
		name     string
		trace    string
		wantLost bool
	}{
		{name: "session/load if the agent has no session/resume", trace: "resume_by_load.trace"},
		{name: "session/load after a resume that fails with -32603", trace: "resume_then_load.trace"},
		{name: "lost if session/load cannot find the session", trace: "resume_lost_agy.trace", wantLost: true},
		{name: "lost if the agent has no resume and no load", trace: "resume_none.trace", wantLost: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := session.NewMemoryStore()
			c := agent.Config{Store: store}
			useTraces(t, "text.trace", tt.trace)
			first := startAgent(t, c)
			_, err := run(t, first, "Hi.")
			require.NoError(t, err)
			require.NoError(t, first.Close())

			second := startAgent(t, c)
			_, err = run(t, second, "Again.")

			if tt.wantLost {
				require.ErrorIs(t, err, agent.ErrNoConversation)
				id, getErr := second.(*runner).session.Get(second.Log())
				require.NoError(t, getErr)
				assert.Empty(t, id, "the runner clears the lost session")
				return
			}
			require.NoError(t, err)
			msgs := messages(second)
			require.Len(t, msgs, 2, "the replay sends no event")
			assert.Equal(t, []ai.Content{ai.Text{Text: "Back."}}, msgs[1].Content)
			assert.Empty(t, second.(*runner).conn.calls, "the runner forgets the calls of the replay")
		})
	}
}

// failOnce is a store whose first append of an assistant message
// fails.
type failOnce struct {
	session.Storer
	failed bool
}

func (f *failOnce) Append(ctx context.Context, id string, entries ...session.Entry) error {
	for _, en := range entries {
		if en.Message.Role == ai.RoleAssistant && !f.failed {
			f.failed = true
			return errors.New("the disk is full")
		}
	}
	return f.Storer.Append(ctx, id, entries...)
}

func TestRunStoreFails(t *testing.T) {
	store := &failOnce{Storer: session.NewMemoryStore()}
	useTraces(t, "tool_alive.trace", "resume.trace")
	r := startAgent(t, agent.Config{Store: store})
	_, err := run(t, r, "Hi.")
	require.ErrorContains(t, err, "the disk is full")

	_, err = run(t, r, "Again.")

	require.NoError(t, err, "the next run starts a new process, which resumes the session")
}

func TestRunCloseDuringConnect(t *testing.T) {
	useTraces(t, "text.trace")
	start := acphook.Start
	var r agent.Runner
	killed := false
	acphook.Start = func(cmd *exec.Cmd) (cliproc.Pipes, error) {
		p, err := start(cmd)
		require.NoError(t, r.Close(), "the close runs while the run connects")
		kill := p.Kill
		p.Kill = func() error {
			killed = true
			return kill()
		}
		return p, err
	}
	r = startAgent(t, agent.Config{})

	_, err := run(t, r, "Hi.")

	require.Error(t, err, "the run fails, because the runner closed")
	assert.True(t, killed, "the runner stops the process that it started")
	_, live := r.(*runner).live()
	assert.False(t, live, "the runner keeps no process")
}

func TestRunLostSession(t *testing.T) {
	store := session.NewMemoryStore()
	c := agent.Config{Store: store}

	useTraces(t, "text.trace", "resume_lost.trace", "text.trace")
	first := startAgent(t, c)
	_, err := run(t, first, "Hi.")
	require.NoError(t, err)
	require.NoError(t, first.Close())

	second := startAgent(t, c)
	_, err = run(t, second, "Again.")
	require.ErrorIs(t, err, agent.ErrNoConversation)

	_, err = run(t, second, "Hi.")
	require.NoError(t, err, "the next run starts a new session")
}

// markFork marks the session of r as a fork at the ref.
func markFork(t *testing.T, r agent.Runner, ref string) {
	t.Helper()
	entries := []session.Entry{{Ref: ref}}
	require.NoError(t, resume.SetFork(context.Background(), r.Log(), entries))
}

func TestRunFork(t *testing.T) {
	useTraces(t, "fork.trace")
	r := startAgent(t, agent.Config{})
	markFork(t, r, "fake-acp:sess-0/2")

	_, err := run(t, r, "Again.")

	require.NoError(t, err, "the trace has session/load, then session/fork of sess-0")
	msgs := messages(r)
	require.Len(t, msgs, 1)
	assert.Equal(t, []ai.Content{ai.Text{Text: "Forked."}}, msgs[0].Content)
	assert.Equal(t, []string{"fake-acp:sess-2/3"}, refs(r), "the fork has the 2 blocks of the source, then 1")
	id, err := r.(*runner).session.Get(r.Log())
	require.NoError(t, err)
	assert.Equal(t, "sess-2", id, "the runner keeps the new session")
	_, ok, err := resume.Fork(r.Log(), "fake-acp")
	require.NoError(t, err)
	assert.False(t, ok, "the agent made the fork, so the runner clears it")
	assert.Empty(t, r.(*runner).conn.calls, "the runner forgets the calls of the replay")
}

func TestRunForkAfterCompact(t *testing.T) {
	useTraces(t, "fork_after_compact.trace")
	r := startAgent(t, agent.Config{})
	markFork(t, r, "fake-acp:sess-0/2")

	_, err := run(t, r, "Again.")

	require.NoError(t, err, "the replay counts the /compact prompt, so the compaction is the last turn")
}

func TestRunForkUnsupported(t *testing.T) {
	tests := []struct {
		name     string
		trace    string
		ref      string
		wantText string
	}{
		{
			name:     "the point is not the last turn",
			trace:    "fork_not_last.trace",
			ref:      "fake-acp:sess-0/2",
			wantText: "session/fork copies the whole session",
		},
		{
			name:     "the agent has no session/load",
			trace:    "fork_no_load.trace",
			ref:      "fake-acp:sess-0/2",
			wantText: "session/load",
		},
		{
			name:     "the agent has no session/fork",
			trace:    "fork_no_fork.trace",
			ref:      "fake-acp:sess-0/2",
			wantText: "session/fork",
		},
		{
			name:     "the agent joins the text blocks of a turn in one replay chunk",
			trace:    "fork_joined.trace",
			ref:      "fake-acp:sess-0/2",
			wantText: "session/fork copies the whole session",
		},
		{
			name:     "the point names no count of blocks",
			trace:    "fork_bad_point.trace",
			ref:      "fake-acp:sess-0/turn-1",
			wantText: "turn-1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTraces(t, tt.trace)
			r := startAgent(t, agent.Config{})
			markFork(t, r, tt.ref)

			_, err := run(t, r, "Again.")

			require.ErrorIs(t, err, errors.ErrUnsupported)
			assert.Contains(t, err.Error(), tt.wantText)
			assert.Empty(t, r.Log().Messages(), "the run stores no input")
			_, ok, err := resume.Fork(r.Log(), "fake-acp")
			require.NoError(t, err)
			assert.True(t, ok, "the fork stays pending")
		})
	}
}

func TestRunForkLost(t *testing.T) {
	tests := []struct {
		name  string
		trace string
	}{
		{name: "session/load cannot find the source", trace: "fork_lost.trace"},
		{name: "session/fork cannot find the source", trace: "fork_lost_at_fork.trace"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTraces(t, tt.trace, "text.trace")
			r := startAgent(t, agent.Config{})
			markFork(t, r, "fake-acp:sess-0/2")

			_, err := run(t, r, "Again.")
			require.ErrorIs(t, err, agent.ErrNoConversation)
			_, ok, err := resume.Fork(r.Log(), "fake-acp")
			require.NoError(t, err)
			assert.False(t, ok, "the runner clears the fork")

			_, err = run(t, r, "Hi.")
			require.NoError(t, err, "the next run starts a new session")
		})
	}
}

func TestRunForkOfAnotherCLI(t *testing.T) {
	useTraces(t, "text.trace")
	r := startAgent(t, agent.Config{})
	markFork(t, r, "codex:th0/tu0")

	_, err := run(t, r, "Hi.")

	require.NoError(t, err, "the trace has session/new")
}

func TestRunRef(t *testing.T) {
	store := session.NewMemoryStore()
	c := agent.Config{Store: store}
	useTraces(t, "text.trace", "resume.trace")
	first := startAgent(t, c)
	_, err := run(t, first, "Hi.")
	require.NoError(t, err)
	require.NoError(t, first.Close())

	second := startAgent(t, c)
	_, err = run(t, second, "Again.")

	require.NoError(t, err)
	want := []string{
		"fake-acp:sess-1/1",
		"fake-acp:sess-1/2",
	}
	assert.Equal(t, want, refs(second), "the count of the user blocks goes on after a resume")
}

// compactions returns the compactions of the log of r.
func compactions(t *testing.T, r agent.Runner) []session.Compaction {
	t.Helper()
	var out []session.Compaction
	for _, en := range r.Log().Entries() {
		if en.Kind != session.KindCompaction {
			continue
		}
		var c session.Compaction
		require.NoError(t, json.Unmarshal(en.Data, &c))
		out = append(out, c)
	}
	return out
}

func TestCompact(t *testing.T) {
	useTraces(t, "compact.trace")
	r := startAgent(t, agent.Config{})
	_, err := run(t, r, "Hi.")
	require.NoError(t, err)

	events, err := collect(r.Compact(context.Background(), ""))

	require.NoError(t, err, "the trace has the prompt /compact")
	emittest.CheckEvents(t, events)
	var starts, ends int
	for _, ev := range events {
		switch ev.(type) {
		case agent.EventCompactionStart:
			starts++
		case agent.EventCompaction:
			ends++
		}
	}
	assert.Equal(t, 1, starts)
	assert.Equal(t, 1, ends)
	want := session.Compaction{
		Strategy: "fake-acp",
		Trigger:  session.TriggerManual,
		Before:   230,
		Model:    "m1",
		Usage: ai.Usage{
			Input:     3611,
			Output:    755,
			CacheRead: 44814,
		},
	}
	assert.Equal(t, []session.Compaction{want}, compactions(t, r))
	var ref string
	for _, en := range r.Log().Entries() {
		if en.Kind == session.KindCompaction {
			ref = en.Ref
		}
	}
	assert.Equal(t, "fake-acp:sess-1/2", ref, "the /compact prompt is the second user block of the session")
}

func TestCompactAfterSkillTTL(t *testing.T) {
	useTraces(t, "compact.trace")
	r := startAgent(t, agent.Config{})
	_, err := run(t, r, "Hi.")
	require.NoError(t, err)
	// An empty cache is the cache after cliagent.SkillTTL.
	r.(*runner).skills = &cliagent.SkillCache{}

	_, err = collect(r.Compact(context.Background(), ""))

	require.NoError(t, err, "the runner keeps the commands of its session")
}

func TestCompactCommandsBeforeSetup(t *testing.T) {
	useTraces(t, "commands_setup.trace")
	r := startAgent(t, agent.Config{Mode: permission.AcceptEdits}, Modes(map[permission.Mode]string{
		permission.AcceptEdits: "accept-edits",
	}))
	_, err := run(t, r, "Hi.")
	require.NoError(t, err)

	_, err = collect(r.Compact(context.Background(), ""))

	require.NoError(t, err, "the runner keeps the commands that the agent lists during the setup")
}

func TestCompactUnsupported(t *testing.T) {
	tests := []struct {
		name   string
		traces []string
	}{
		{name: "no run listed the commands"},
		{name: "the agent lists no compact", traces: []string{"thinking.trace"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTraces(t, tt.traces...)
			r := startAgent(t, agent.Config{})
			for range tt.traces {
				_, err := run(t, r, "Hi.")
				require.NoError(t, err)
			}

			_, err := collect(r.Compact(context.Background(), ""))

			require.ErrorIs(t, err, errors.ErrUnsupported)
			assert.Empty(t, compactions(t, r))
		})
	}
}

func TestRunAuth(t *testing.T) {
	useTraces(t, "auth.trace")
	r := startAgent(t, agent.Config{}, Auth("oauth-personal"))

	_, err := run(t, r, "Hi.")

	require.NoError(t, err)
}

func TestRunStartErrors(t *testing.T) {
	tests := []struct {
		name     string
		trace    string
		wantIs   error
		wantText string
	}{
		{
			name:   "no account",
			trace:  "not_logged_in.trace",
			wantIs: agent.ErrNotLoggedIn,
		},
		{
			name:     "another version of ACP",
			trace:    "version.trace",
			wantText: "protocol version 2",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTraces(t, tt.trace)
			r := startAgent(t, agent.Config{})

			_, err := run(t, r, "Hi.")

			require.Error(t, err)
			if tt.wantIs != nil {
				assert.ErrorIs(t, err, tt.wantIs)
			}
			assert.ErrorContains(t, err, tt.wantText)
		})
	}
}

func TestRunNotInstalled(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "agent")
	r, err := Driver([]string{missing}).Start(context.Background(), agent.Config{
		SessionID: "s1",
		Dir:       t.TempDir(),
	})
	require.NoError(t, err)
	defer func() { _ = r.Close() }()

	_, err = run(t, r, "Hi.")

	require.ErrorIs(t, err, agent.ErrNotInstalled)
}

func TestRunConfig(t *testing.T) {
	useTraces(t, "config.trace")
	r := startAgent(t, agent.Config{
		Model:   ai.Model{ID: "m2"},
		Effort:  ai.ThinkingLow,
		Mode:    permission.AcceptEdits,
		AddDirs: []string{"/extra"},
		MCP: []agent.MCPServer{
			{
				Name:    "lw",
				Type:    agent.MCPHTTP,
				URL:     "http://127.0.0.1:1/mcp",
				Headers: map[string]string{"Authorization": "Bearer t"},
			},
			{
				Name:    "local",
				Command: "lw-mcp",
				Args:    []string{"--quiet"},
				Env:     map[string]string{"A": "1"},
			},
		},
	})

	_, err := run(t, r, "Hi.")

	require.NoError(t, err)
	msgs := messages(r)
	require.Len(t, msgs, 1)
	assert.Equal(t, "m2", msgs[0].Model)
}

func TestMCPServersRequiredFields(t *testing.T) {
	tests := []struct {
		name   string
		server agent.MCPServer
		want   string
	}{
		{
			name: "a stdio server with no args and no env",
			server: agent.MCPServer{
				Name:    "local",
				Command: "lw-mcp",
			},
			want: `{"name":"local","command":"lw-mcp","args":[],"env":[]}`,
		},
		{
			name: "an HTTP server with no headers",
			server: agent.MCPServer{
				Name: "lw",
				Type: agent.MCPHTTP,
				URL:  "http://127.0.0.1:1/mcp",
			},
			want: `{"type":"http","name":"lw","url":"http://127.0.0.1:1/mcp","headers":[]}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := json.Marshal(mcpServers([]agent.MCPServer{tt.server}))

			require.NoError(t, err)
			assert.JSONEq(t, "["+tt.want+"]", string(got), "the ACP v1 schema requires these fields")
		})
	}
}

func TestRunModes(t *testing.T) {
	useTraces(t, "modes.trace")
	r := startAgent(t, agent.Config{Mode: permission.AcceptEdits}, Modes(map[permission.Mode]string{
		permission.Default:     "default",
		permission.AcceptEdits: "accept-edits",
	}))

	_, err := run(t, r, "Hi.")

	require.NoError(t, err)
}

func TestRunModeAfterResume(t *testing.T) {
	store := session.NewMemoryStore()
	useTraces(t, "text.trace", "resume_mode.trace")
	first := startAgent(t, agent.Config{Store: store})
	_, err := run(t, first, "Hi.")
	require.NoError(t, err)
	require.NoError(t, first.Close())
	modes := Modes(map[permission.Mode]string{
		permission.AcceptEdits: "accept-edits",
	})
	second := startAgent(t, agent.Config{Store: store, Mode: permission.AcceptEdits}, modes)

	_, err = run(t, second, "Again.")

	require.NoError(t, err, "a resume result with no modes sets the mode of the Modes option")
}

func TestRunModeUnavailable(t *testing.T) {
	tests := []struct {
		name     string
		opts     []Option
		wantText string
	}{
		{
			name:     "an id that the session does not have",
			wantText: `"bypassPermissions"`,
		},
		{
			name: "a mode that the map does not have",
			opts: []Option{Modes(map[permission.Mode]string{
				permission.Default: "default",
			})},
			wantText: `"bypassPermissions"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTraces(t, "mode_unavailable.trace")
			r := startAgent(t, agent.Config{Mode: permission.Bypass}, tt.opts...)

			_, err := run(t, r, "Hi.")

			require.ErrorIs(t, err, errors.ErrUnsupported)
			assert.ErrorContains(t, err, tt.wantText)
		})
	}
}

func TestRunSectionsAfterFailure(t *testing.T) {
	modes := Modes(map[permission.Mode]string{
		permission.AcceptEdits: "accept-edits",
	})
	tests := []struct {
		name   string
		traces []string
		mode   permission.Mode
	}{
		{
			name:   "the start fails after session/new",
			traces: []string{"sections_setup_fails.trace", "sections_new_again.trace"},
			mode:   permission.AcceptEdits,
		},
		{
			name:   "the agent rejects the prompt",
			traces: []string{"sections_rejected.trace"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTraces(t, tt.traces...)
			r := startAgent(t, agent.Config{
				Mode: tt.mode,
				Sections: func(context.Context) ([]ai.Section, error) {
					return []ai.Section{{Name: "rules", Text: "Be brief."}}, nil
				},
			}, modes)
			_, err := run(t, r, "Hi.")
			require.Error(t, err)

			_, err = run(t, r, "Again.")

			require.NoError(t, err, "the next prompt has the sections, as the trace checks")
		})
	}
}

func TestRunSections(t *testing.T) {
	tests := []struct {
		name  string
		trace string
	}{
		{
			name:  "an agent that appends to its system prompt",
			trace: "sections_meta.trace",
		},
		{
			name:  "an agent with no system prompt of the client",
			trace: "sections_text.trace",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTraces(t, tt.trace)
			r := startAgent(t, agent.Config{
				Sections: func(context.Context) ([]ai.Section, error) {
					return []ai.Section{{Name: "rules", Text: "Be brief."}}, nil
				},
			})

			_, err := run(t, r, "Hi.")

			require.NoError(t, err)
			assert.Equal(t, []ai.Section{{Name: "rules", Text: "Be brief."}}, r.State().Sections())
		})
	}
}

func TestRunDefs(t *testing.T) {
	drivertest.UseTemp(t)
	set := def.Set{Skills: []def.Skill{{
		Name:        "deploy",
		Description: "Deploy.",
		Body:        "Do it.",
	}}}
	folder, err := defsdir.Write(set, encoder{name: "fake-acp"})
	require.NoError(t, err)
	useScrubbedTraces(t, []stdiorr.Scrub{scrubDir(folder, "/defs")}, "defs.trace")
	r := startAgent(t, agent.Config{
		Defs:    set,
		AddDirs: []string{"/extra"},
	})

	_, err = run(t, r, "Hi.")

	require.NoError(t, err)
	data, err := os.ReadFile(filepath.Join(folder, ".agents", "skills", "deploy", def.SkillFile))
	require.NoError(t, err)
	assert.Contains(t, string(data), "Do it.")
}

// scrubDir replaces dir with a fixed value.
func scrubDir(dir, with string) stdiorr.Scrub {
	return func(line []byte) []byte {
		return bytes.ReplaceAll(line, []byte(dir), []byte(with))
	}
}

func TestRunRelativeDir(t *testing.T) {
	wd, err := os.Getwd()
	require.NoError(t, err)
	useScrubbedTraces(t, []stdiorr.Scrub{scrubDir(wd, workDir)}, "dir_relative.trace")
	r := startAgent(t, agent.Config{
		Dir:     ".",
		AddDirs: []string{"sub"},
	})

	_, err = run(t, r, "Hi.")

	require.NoError(t, err, "ACP needs absolute paths, as the trace checks")
}

func TestDriverSkills(t *testing.T) {
	drivertest.UseTemp(t)
	d := Driver(testCommand)
	lister, ok := d.(agent.SkillLister)
	require.True(t, ok, "the driver lists its skills")
	c := agent.Config{
		SessionID: "s1",
		Dir:       workDir,
		Defs: def.Set{Skills: []def.Skill{{
			Name:        "deploy",
			Description: "Deploy.",
			Body:        "Do it.",
		}}},
	}
	deploy := agent.Skill{
		Name:        "deploy",
		Description: "Deploy.",
	}
	folder, err := defsdir.Write(c.Defs.(def.Set), encoder{name: "fake-acp"})
	require.NoError(t, err)
	useScrubbedTraces(t, []stdiorr.Scrub{scrubDir(folder, "/defs")}, "skills.trace")

	before, err := lister.Skills(context.Background(), c)
	require.NoError(t, err)
	assert.Equal(t, []agent.Skill{deploy}, before, "with no run, the list has the skills of the definitions")

	r, err := d.Start(context.Background(), c)
	require.NoError(t, err)
	defer func() { _ = r.Close() }()
	_, err = run(t, r, "Hi.")
	require.NoError(t, err)

	after, err := lister.Skills(context.Background(), c)
	require.NoError(t, err)
	assert.Equal(t, []agent.Skill{
		deploy,
		{
			Name:        "compact",
			Description: "Compact.",
			Scope:       "fake-acp",
		},
	}, after, "a run adds the commands of the agent")
}

func TestStartRejects(t *testing.T) {
	noDefault := Modes(map[permission.Mode]string{permission.AcceptEdits: "accept-edits"})
	tests := []struct {
		name     string
		config   agent.Config
		opts     []Option
		wantText string
	}{
		{
			name:     "a limit",
			config:   agent.Config{Limits: permission.Limits{Fence: true}},
			wantText: "Limits",
		},
		{
			name:     "an auto compaction size",
			config:   agent.Config{AutoCompact: 1000},
			wantText: "AutoCompact",
		},
		{
			name:     "a list of tools",
			config:   agent.Config{ToolNames: []string{tool.Bash}},
			wantText: "ToolNames",
		},
		{
			name:     "a deny rule for a whole tool",
			config:   agent.Config{Deny: []string{tool.Bash}},
			wantText: "Deny",
		},
		{
			name:     "an AfterTool hook",
			config:   agent.Config{Hooks: []agent.Hook{afterTool()}},
			wantText: "AfterTool",
		},
		{
			name: "a hook at a host point, which only a host calls",
			config: agent.Config{
				Hooks: []agent.Hook{agent.AfterRun(func(context.Context, agent.State, agent.Run) error { return nil })},
			},
			wantText: "AfterRun",
		},
		{
			name: "a BeforeTool hook with no mode and no id for the mode default",
			config: agent.Config{
				Hooks: []agent.Hook{beforeTool()},
			},
			opts:     []Option{noDefault},
			wantText: "BeforeTool",
		},
		{
			name: "a deny rule with content, no mode, and no id for the mode default",
			config: agent.Config{
				Deny: []string{"bash(git push *)"},
			},
			opts:     []Option{noDefault},
			wantText: "bash(git push *)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.config.SessionID = "s1"
			tt.config.Dir = t.TempDir()
			tt.config.Tools = allTools

			_, err := Driver(testCommand, tt.opts...).Start(context.Background(), tt.config)

			require.ErrorIs(t, err, errors.ErrUnsupported)
			assert.ErrorContains(t, err, tt.wantText)
		})
	}
}

func TestStartKeepsRulesInEachMode(t *testing.T) {
	for _, mode := range []permission.Mode{permission.Default, permission.AcceptEdits, permission.Bypass} {
		t.Run(string(mode), func(t *testing.T) {
			_, err := Driver(testCommand).Start(context.Background(), agent.Config{
				SessionID: "s1",
				Dir:       t.TempDir(),
				Tools:     allTools,
				Mode:      mode,
				Deny:      []string{"bash(git push *)"},
				Hooks:     []agent.Hook{beforeTool()},
			})

			require.NoError(t, err, "the runner checks the rules at each question of the agent")
		})
	}
}

func TestDriverCLI(t *testing.T) {
	tests := []struct {
		name string
		opts []Option
		want string
	}{
		{
			name: "the base name of the command",
			want: "fake-acp",
		},
		{
			name: "the name of the Name option",
			opts: []Option{Name("gemini")},
			want: "gemini",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, Driver(testCommand, tt.opts...).CLI())
		})
	}
}

func TestToolNames(t *testing.T) {
	tests := []struct {
		kind string
		name string
		want string
	}{
		{kind: "read", name: "view_file", want: tool.ReadFile},
		{kind: "edit", name: "write_file", want: tool.EditFile},
		{kind: "search", name: "grep_search", want: tool.Grep},
		{kind: "execute", name: "run_command", want: tool.Bash},
		{kind: "fetch", name: "read_url_content", want: tool.WebFetch},
		{kind: "other", name: "browser_open", want: "browser_open"},
		{kind: "think", name: "", want: "think"},
	}
	for _, tt := range tests {
		t.Run(tt.kind+" "+tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, defaultToolName(tt.name, tt.kind))
		})
	}
}

func TestListModels(t *testing.T) {
	useTraces(t, "list_models.trace")
	old := listDir
	t.Cleanup(func() { listDir = old })
	listDir = func() (string, error) { return workDir, nil }

	lister, ok := Driver(testCommand).(ai.ModelLister)
	require.True(t, ok, "the driver lists its models")
	got, err := lister.ListModels(context.Background())

	require.NoError(t, err)
	assert.Equal(t, []ai.Model{
		{ID: "m2", Name: "Model Two"},
		{ID: "m1", Name: "Model One"},
	}, got, "the current model is first")
}

func TestListModelsConfig(t *testing.T) {
	useTraces(t, "list_models_config.trace")
	old := listDir
	t.Cleanup(func() { listDir = old })
	listDir = func() (string, error) { return workDir, nil }

	lister := Driver(testCommand).(ai.ModelLister)
	got, err := lister.ListModels(context.Background())

	require.NoError(t, err)
	want := []ai.Model{
		{
			ID:             "gemini-4-neon",
			Name:           "Gemini 4 Neon",
			Reasoning:      true,
			ThinkingLevels: []ai.ThinkingLevel{ai.ThinkingHigh, ai.ThinkingXHigh},
		},
		{
			ID:             "gemini-4-hydrogen",
			Name:           "Gemini 4 Hydrogen",
			Reasoning:      true,
			ThinkingLevels: []ai.ThinkingLevel{ai.ThinkingLow, ai.ThinkingHigh},
		},
		{ID: "gemini-pro-orchestrator", Name: "Orchestrator (Carbon)"},
	}
	assert.Equal(t, want, got, "the base ids of the model option, with the current model first")
}

func TestConfigModelsGroups(t *testing.T) {
	var res sessionResult
	raw := `{"sessionId":"s","configOptions":[{"id":"llm","category":"model","currentValue":"b","options":[{"group":"g","name":"G","options":[{"value":"a","name":"A"},{"value":"b","name":"B"}]},{"value":"c","name":"C"}]}]}`
	require.NoError(t, json.Unmarshal([]byte(raw), &res))

	got, ok := configModels(res)

	require.True(t, ok, "the option of the category model is the model option")
	want := []ai.Model{
		{ID: "b", Name: "B"},
		{ID: "a", Name: "A"},
		{ID: "c", Name: "C"},
	}
	assert.Equal(t, want, got, "the values of a group are models")
}

func TestRunConfigCategory(t *testing.T) {
	tests := []struct {
		name      string
		trace     string
		config    agent.Config
		wantModel string
		wantErr   error
	}{
		{
			name:      "the options of the categories",
			trace:     "config_category.trace",
			config:    agent.Config{Model: ai.Model{ID: "m2"}, Effort: ai.ThinkingLow},
			wantModel: "m2",
		},
		{
			name:      "the current value of the model option",
			trace:     "config_current.trace",
			wantModel: "m1",
		},
		{
			name:    "no model option for a model",
			trace:   "config_no_model.trace",
			config:  agent.Config{Model: ai.Model{ID: "m2"}},
			wantErr: errors.ErrUnsupported,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTraces(t, tt.trace)
			r := startAgent(t, tt.config)

			_, err := run(t, r, "Hi.")

			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			msgs := messages(r)
			require.Len(t, msgs, 1)
			assert.Equal(t, tt.wantModel, msgs[0].Model)
		})
	}
}

func TestDriverSuite(t *testing.T) {
	drivertest.Run(t, drivertest.Suite{
		Driver:          Driver(testCommand),
		NoCLI:           Driver([]string{filepath.Join(t.TempDir(), "agent")}, Name("fake-acp")),
		Tools:           allTools,
		UnsupportedHook: afterTool(),
		// The driver rejects each ToolNames, so the cases of the names
		// do not apply. TestStartRejects checks the reject.
		IgnoresToolNames: true,
		SkillFile:        acpfake.SkillFile,
	})
}

// allTools are the well-known tools of the tests.
var allTools = []tool.Tool{
	tool.Named(tool.Bash),
	tool.Named(tool.ReadFile),
	tool.Named(tool.EditFile),
}

// beforeTool returns a hook at the point BeforeTool.
func afterTool() agent.Hook {
	return agent.AfterTool(func(_ context.Context, _ agent.State, _ ai.ToolCall, r ai.ToolResult) (ai.ToolResult, error) {
		return r, nil
	})
}

func beforeTool() agent.Hook {
	return agent.BeforeTool(func(_ context.Context, _ agent.State, call ai.ToolCall) (ai.ToolCall, error) {
		return call, nil
	})
}
