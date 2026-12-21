package agy

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/internal/acpfake"
	"github.com/sonnes/gopi/pkg/agent/internal/drivertest"
	"github.com/sonnes/gopi/pkg/agent/internal/emittest"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/session"
	"github.com/sonnes/gopi/pkg/tool"
)

// fakeCLI writes a shell script with body as the agy binary of the test,
// and returns its path.
func fakeCLI(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agy")
	script := "#!/bin/sh\n" + body + "\n"
	require.NoError(t, os.WriteFile(path, []byte(script), 0o700))
	return path
}

func TestToolCall(t *testing.T) {
	tests := []struct {
		testName  string
		name      string
		kind      string
		input     string
		wantName  string
		wantInput string
	}{
		{testName: "run_command", name: "run_command", kind: "execute", input: `{"CommandLine":"ls"}`, wantName: tool.Bash, wantInput: `{"CommandLine":"ls"}`},
		{testName: "view_file", name: "view_file", kind: "read", input: `{"Path":"a.go"}`, wantName: tool.ReadFile, wantInput: `{"Path":"a.go"}`},
		{testName: "read_file", name: "read_file", kind: "other", input: `{"Path":"a.go"}`, wantName: tool.ReadFile, wantInput: `{"Path":"a.go"}`},
		{testName: "write_to_file", name: "write_to_file", kind: "edit", input: `{"Path":"a.go"}`, wantName: tool.WriteFile, wantInput: `{"Path":"a.go"}`},
		{testName: "write_file", name: "write_file", kind: "edit", input: `{"Path":"a.go"}`, wantName: tool.WriteFile, wantInput: `{"Path":"a.go"}`},
		{testName: "replace_file_content", name: "replace_file_content", kind: "edit", input: `{"Path":"a.go"}`, wantName: tool.EditFile, wantInput: `{"Path":"a.go"}`},
		{testName: "multi_replace_file_content", name: "multi_replace_file_content", kind: "edit", input: `{"Path":"a.go"}`, wantName: tool.EditFile, wantInput: `{"Path":"a.go"}`},
		{testName: "edit_file", name: "edit_file", kind: "other", input: `{"Path":"a.go"}`, wantName: tool.EditFile, wantInput: `{"Path":"a.go"}`},
		{testName: "grep_search", name: "grep_search", kind: "search", input: `{}`, wantName: tool.Grep, wantInput: `{}`},
		{testName: "find_by_name", name: "find_by_name", kind: "search", input: `{}`, wantName: tool.Find, wantInput: `{}`},
		{testName: "search_web", name: "search_web", kind: "fetch", input: `{}`, wantName: tool.WebSearch, wantInput: `{}`},
		{testName: "read_url_content", name: "read_url_content", kind: "fetch", input: `{}`, wantName: tool.WebFetch, wantInput: `{}`},
		{testName: "update_steps", name: "update_steps", kind: "other", input: `{"steps":[]}`, wantName: tool.TodoWrite, wantInput: `{"steps":[]}`},
		{testName: "invoke_subagent", name: "invoke_subagent", kind: "other", input: `{}`, wantName: tool.Agent, wantInput: `{}`},
		{testName: "ask_question stays unmapped", name: "ask_question", kind: "other", input: `{"questions":[]}`, wantName: "", wantInput: `{"questions":[]}`},
		{testName: "list_dir", name: "list_dir", kind: "read", input: `{}`, wantName: "", wantInput: `{}`},
		{testName: "browser_open", name: "browser_open", kind: "other", input: `{}`, wantName: "", wantInput: `{}`},
		{
			testName:  "call_mcp_tool with arguments",
			name:      "call_mcp_tool",
			kind:      "execute",
			input:     `{"ServerName":"lw","ToolName":"browser_open","Arguments":{"url":"https://example.com"}}`,
			wantName:  "mcp__lw__browser_open",
			wantInput: `{"url":"https://example.com"}`,
		},
		{
			testName:  "call_mcp_tool with omitted arguments",
			name:      "call_mcp_tool",
			kind:      "execute",
			input:     `{"ServerName":"lw","ToolName":"help"}`,
			wantName:  "mcp__lw__help",
			wantInput: `{}`,
		},
		{
			testName:  "call_mcp_tool with null arguments",
			name:      "call_mcp_tool",
			kind:      "execute",
			input:     `{"ServerName":"lw","ToolName":"help","Arguments":null}`,
			wantName:  "mcp__lw__help",
			wantInput: `{}`,
		},
		{
			testName:  "call_mcp_tool before rawInput arrives",
			name:      "call_mcp_tool",
			kind:      "execute",
			input:     `{}`,
			wantName:  "call_mcp_tool",
			wantInput: `{}`,
		},
		{
			testName:  "call_mcp_tool missing ToolName",
			name:      "call_mcp_tool",
			kind:      "execute",
			input:     `{"ServerName":"lw"}`,
			wantName:  "call_mcp_tool",
			wantInput: `{"ServerName":"lw"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.testName, func(t *testing.T) {
			gotName, gotInput := toolCall(tt.name, tt.kind, json.RawMessage(tt.input))

			assert.Equal(t, tt.wantName, gotName)
			assert.JSONEq(t, tt.wantInput, string(gotInput))
		})
	}
}

func TestCommandResult(t *testing.T) {
	tests := []struct {
		name   string
		tool   string
		raw    string
		want   ai.ToolResult
		wantOK bool
	}{
		{
			name: "a nonzero exit code",
			tool: "run_command",
			raw:  `{"output":"Command exited with code 3.\n\nCommand output:\nhi\r\n","exit_code":3}`,
			want: ai.ToolResult{
				Content: []ai.Content{ai.Text{Text: "Command exited with code 3.\n\nCommand output:\nhi\r\n"}},
				IsError: true,
			},
			wantOK: true,
		},
		{
			name: "exit code 0",
			tool: "run_command",
			raw:  `{"output":"ok","exit_code":0}`,
			want: ai.ToolResult{
				Content: []ai.Content{ai.Text{Text: "ok"}},
			},
			wantOK: true,
		},
		{
			name: "no exit code",
			tool: "run_command",
			raw:  `{"output":"Command exited with code 0."}`,
		},
		{
			name: "a raw output that is text",
			tool: "run_command",
			raw:  `"Denied"`,
		},
		{
			name: "another tool",
			tool: "read_file",
			raw:  `{"output":"x","exit_code":1}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := commandResult(tt.tool, "execute", json.RawMessage(tt.raw))

			assert.Equal(t, tt.wantOK, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestDriverAuthAtStart(t *testing.T) {
	t.Setenv(apiKeyVar, "")
	d := Driver()
	t.Setenv(apiKeyVar, "k")
	replay(t, nil, "testdata/auth_late.trace")
	r, err := d.Start(context.Background(), agent.Config{
		SessionID: "s1",
		Dir:       "/work",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	_, err = r.Run(context.Background(), session.Text("Hi.")).Wait()

	require.NoError(t, err, "the start reads the environment of the process, as the trace checks")
}

func TestDriverDenyCommand(t *testing.T) {
	t.Setenv(apiKeyVar, "k")
	replay(t, nil, "testdata/deny_command.trace")
	asked := 0
	r, err := Driver().Start(context.Background(), agent.Config{
		SessionID: "s1",
		Dir:       "/work",
		Deny:      []string{"Bash(rm *)"},
		Approve: func(context.Context, agent.ApprovalRequest) (agent.Decision, error) {
			asked++
			return agent.Decision{Allow: true}, nil
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	_, err = r.Run(context.Background(), session.Text("Hi.")).Wait()

	require.NoError(t, err, "the trace checks the mode and the answer deny")
	assert.Equal(t, 0, asked, "the rule reads the key command, which CommandLine gives")
}

func TestDriverMCPTools(t *testing.T) {
	tests := []struct {
		name        string
		trace       string
		wantName    string
		wantInput   string
		wantUpdates []string
	}{
		{
			name:        "call_mcp_tool unwraps on tool_call",
			trace:       "testdata/mcp_tool.trace",
			wantName:    "mcp__lw__browser_open",
			wantInput:   `{"url":"https://example.com"}`,
			wantUpdates: []string{"mcp__lw__browser_open"},
		},
		{
			name:        "call_mcp_tool unwraps when rawInput arrives on tool_call_update",
			trace:       "testdata/mcp_tool_late.trace",
			wantName:    "mcp__lw__browser_open",
			wantInput:   `{"url":"https://example.com"}`,
			wantUpdates: []string{"call_mcp_tool", "mcp__lw__browser_open"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(apiKeyVar, "k")
			replay(t, nil, tt.trace)
			r, err := Driver().Start(context.Background(), agent.Config{
				SessionID: "s1",
				Dir:       "/work",
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = r.Close() })

			var events []agent.Event
			s := r.Run(context.Background(), session.Text("Hi."))
			for ev, err := range s.Events() {
				if err != nil {
					break
				}
				events = append(events, ev)
			}
			msgs, err := s.Wait()

			require.NoError(t, err)
			emittest.CheckEvents(t, events)
			var updates []string
			var starts []agent.EventToolExecutionStart
			for _, ev := range events {
				switch e := ev.(type) {
				case agent.EventMessageUpdate:
					if e.AssistantEvent.Type == ai.EventToolEnd && e.AssistantEvent.ToolCall != nil {
						updates = append(updates, e.AssistantEvent.ToolCall.Name)
					}
				case agent.EventToolExecutionStart:
					starts = append(starts, e)
				}
			}
			assert.Equal(t, tt.wantUpdates, updates)
			require.Len(t, starts, 1)
			assert.Equal(t, tt.wantName, starts[0].ToolName)
			assert.JSONEq(t, tt.wantInput, string(starts[0].Args))

			require.NotEmpty(t, msgs)
			calls := msgs[0].ToolCalls()
			require.Len(t, calls, 1)
			assert.Equal(t, tt.wantName, calls[0].Name)
			assert.JSONEq(t, tt.wantInput, string(calls[0].Input))
		})
	}
}

func TestDriverCurrentTools(t *testing.T) {
	t.Setenv(apiKeyVar, "k")
	replay(t, nil, "testdata/current_tools.trace")
	r, err := Driver().Start(context.Background(), agent.Config{
		SessionID: "s1",
		Dir:       "/work",
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })

	var events []agent.Event
	s := r.Run(context.Background(), session.Text("Hi."))
	for ev, err := range s.Events() {
		if err != nil {
			break
		}
		events = append(events, ev)
	}
	msgs, err := s.Wait()

	require.NoError(t, err)
	emittest.CheckEvents(t, events)
	var started []string
	for _, ev := range events {
		if e, ok := ev.(agent.EventToolExecutionStart); ok {
			started = append(started, e.ToolName)
		}
	}
	assert.Equal(t, []string{tool.TodoWrite, tool.ReadFile, tool.EditFile}, started)
	var logged []string
	for _, m := range msgs {
		for _, tc := range m.ToolCalls() {
			logged = append(logged, tc.Name)
		}
	}
	assert.Equal(t, []string{tool.TodoWrite, tool.ReadFile, tool.EditFile}, logged)
}

func TestDriverMCPPermission(t *testing.T) {
	t.Run("exact MCP rule denies call_mcp_tool", func(t *testing.T) {
		t.Setenv(apiKeyVar, "k")
		replay(t, nil, "testdata/mcp_deny.trace")
		asked := 0
		rules := permission.Rules{Deny: []string{"mcp__lw__browser_open"}}
		r, err := Driver().Start(context.Background(), agent.Config{
			SessionID: "s1",
			Dir:       "/work",
			Hooks: []agent.Hook{agent.BeforeTool(func(_ context.Context, _ agent.State, c ai.ToolCall) (ai.ToolCall, error) {
				m, _, err := rules.Check(c, "/work")
				if err != nil {
					return c, err
				}
				if m == permission.DenyMatch {
					return c, agent.Deny("denied")
				}
				return c, nil
			})},
			Approve: func(context.Context, agent.ApprovalRequest) (agent.Decision, error) {
				asked++
				return agent.Decision{Allow: true}, nil
			},
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = r.Close() })

		_, err = r.Run(context.Background(), session.Text("Hi.")).Wait()

		require.NoError(t, err)
		assert.Equal(t, 0, asked)
	})

	t.Run("wildcard MCP rule denies call_mcp_tool", func(t *testing.T) {
		t.Setenv(apiKeyVar, "k")
		replay(t, nil, "testdata/mcp_deny.trace")
		asked := 0
		rules := permission.Rules{Deny: []string{"mcp__lw__*"}}
		r, err := Driver().Start(context.Background(), agent.Config{
			SessionID: "s1",
			Dir:       "/work",
			Hooks: []agent.Hook{agent.BeforeTool(func(_ context.Context, _ agent.State, c ai.ToolCall) (ai.ToolCall, error) {
				m, _, err := rules.Check(c, "/work")
				if err != nil {
					return c, err
				}
				if m == permission.DenyMatch {
					return c, agent.Deny("denied")
				}
				return c, nil
			})},
			Approve: func(context.Context, agent.ApprovalRequest) (agent.Decision, error) {
				asked++
				return agent.Decision{Allow: true}, nil
			},
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = r.Close() })

		_, err = r.Run(context.Background(), session.Text("Hi.")).Wait()

		require.NoError(t, err)
		assert.Equal(t, 0, asked)
	})

	t.Run("Deny Bash(rm *) does not treat call_mcp_tool as bash", func(t *testing.T) {
		t.Setenv(apiKeyVar, "k")
		replay(t, nil, "testdata/mcp_not_bash.trace")
		var asked []agent.ApprovalRequest
		r, err := Driver().Start(context.Background(), agent.Config{
			SessionID: "s1",
			Dir:       "/work",
			Deny:      []string{"Bash(rm *)"},
			Approve: func(_ context.Context, req agent.ApprovalRequest) (agent.Decision, error) {
				asked = append(asked, req)
				return agent.Decision{Allow: true}, nil
			},
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = r.Close() })

		_, err = r.Run(context.Background(), session.Text("Hi.")).Wait()

		require.NoError(t, err)
		require.Len(t, asked, 1)
		assert.Equal(t, "mcp__lw__browser_open", asked[0].Call.Name)
		assert.JSONEq(t, `{"CommandLine":"rm a.txt","command":"rm a.txt"}`, string(asked[0].Call.Input))
	})
}

func TestTools(t *testing.T) {
	var names []string
	for _, tl := range Tools() {
		names = append(names, tl.Info().Name)
	}

	assert.ElementsMatch(t, []string{
		tool.Bash,
		tool.ReadFile,
		tool.WriteFile,
		tool.EditFile,
		tool.Grep,
		tool.Find,
		tool.WebSearch,
		tool.WebFetch,
		tool.TodoWrite,
		tool.Agent,
	}, names)
}

func TestAuthMethod(t *testing.T) {
	tests := []struct {
		name string
		env  []string
		want string
	}{
		{
			name: "no key",
			env:  []string{"HOME=/home/me"},
			want: authOAuth,
		},
		{
			name: "a key",
			env:  []string{"GEMINI_API_KEY=k"},
			want: authAPIKey,
		},
		{
			name: "an empty key",
			env:  []string{"GEMINI_API_KEY="},
			want: authOAuth,
		},
		{
			name: "a later empty key wins",
			env:  []string{"GEMINI_API_KEY=k", "GEMINI_API_KEY="},
			want: authOAuth,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, authMethod(tt.env))
		})
	}
}

func TestModes(t *testing.T) {
	assert.Equal(t, map[permission.Mode]string{
		permission.Default:     "default",
		permission.AcceptEdits: "accept-edits",
		permission.Bypass:      "auto",
	}, modes)
}

func TestDriverCLI(t *testing.T) {
	assert.Equal(t, "agy", Driver().(agent.CLIDriver).CLI())
}

func TestDriverListsModels(t *testing.T) {
	_, ok := Driver().(ai.ModelLister)

	assert.True(t, ok, "the driver lists the models of the session")
}

func TestDriverListsSkills(t *testing.T) {
	d := Driver()
	lister, ok := d.(agent.SkillLister)
	require.True(t, ok, "the driver lists the skills")
	fake := acpfake.UseFake(t)
	fake.Commands = []string{"compact"}
	c := agent.Config{
		SessionID: "s1",
		Dir:       t.TempDir(),
	}
	r, err := d.Start(context.Background(), c)
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	_, err = r.Run(context.Background(), session.Text("Hi.")).Wait()
	require.NoError(t, err)

	skills, err := lister.Skills(context.Background(), c)

	require.NoError(t, err)
	assert.Equal(t, []agent.Skill{{Name: "compact", Scope: agent.ScopeAgy}}, skills)
}

func TestDriverSuite(t *testing.T) {
	drivertest.Run(t, drivertest.Suite{
		Driver:          Driver(),
		NoCLI:           Driver(Binary(filepath.Join(t.TempDir(), "agy"))),
		Tools:           Tools(),
		UnsupportedHook: afterTool(),
		// The driver rejects each ToolNames, as the acp driver does.
		IgnoresToolNames: true,
		SkillFile:        acpfake.SkillFile,
		Command:          acpfake.Command,
		MemorySwitches:   []string{"--disable-memory"},
	})
}

func TestNoNativeMemoryGoesBeforeTheSubcommand(t *testing.T) {
	drivertest.UseTemp(t)
	r, err := Driver(Binary("/opt/agy")).Start(context.Background(), agent.Config{
		SessionID:      "s1",
		Dir:            t.TempDir(),
		NoNativeMemory: true,
	})
	require.NoError(t, err)
	defer r.Close()

	cmd := acpfake.Command(t, r)

	assert.Equal(t, []string{"/opt/agy", "--disable-memory", "acp"}, cmd.Args)
}

// afterTool returns a hook at the point AfterTool.
func afterTool() agent.Hook {
	return agent.AfterTool(func(_ context.Context, _ agent.State, _ ai.ToolCall, r ai.ToolResult) (ai.ToolResult, error) {
		return r, nil
	})
}
