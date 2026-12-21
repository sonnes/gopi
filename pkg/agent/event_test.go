package agent_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/session"
)

func TestEventJSON(t *testing.T) {
	msg := ai.Message{
		Role:    ai.RoleAssistant,
		Content: []ai.Content{ai.Text{Text: "hi"}},
	}
	tests := []struct {
		name  string
		event agent.Event
		want  string
	}{
		{
			name:  "agent_start has only a type",
			event: agent.EventAgentStart{},
			want:  `{"type":"agent_start"}`,
		},
		{
			name:  "agent_end carries usage and the error",
			event: agent.EventAgentEnd{Usage: ai.Usage{Input: 2}, Error: "boom"},
			want:  `{"type":"agent_end","usage":{"input":2},"error":"boom"}`,
		},
		{
			name:  "turn_start carries the turn",
			event: agent.EventTurnStart{Turn: 1},
			want:  `{"type":"turn_start","turn":1}`,
		},
		{
			name:  "turn_end with no message",
			event: agent.EventTurnEnd{},
			want:  `{"type":"turn_end"}`,
		},
		{
			name: "turn_end carries the message and the tool results",
			event: agent.EventTurnEnd{
				Message:     &msg,
				ToolResults: []ai.Message{ai.ToolResultMessage("c1", ai.Text{Text: "ok"})},
			},
		},
		{
			name:  "message_start carries the message",
			event: agent.EventMessageStart{Message: msg},
		},
		{
			name: "message_update carries the snapshot and the model event",
			event: agent.EventMessageUpdate{
				Message:        msg,
				AssistantEvent: ai.Event{Type: ai.EventTextDelta, Delta: "hi"},
			},
		},
		{
			name:  "message_end carries the message",
			event: agent.EventMessageEnd{Message: msg},
			want:  `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"hi"}]}}`,
		},
		{
			name: "message_start carries the entry ID",
			event: agent.EventMessageStart{
				Message: msg,
				EntryID: "e1",
			},
			want: `{"type":"message_start","message":{"role":"assistant","content":[{"type":"text","text":"hi"}]},"entry_id":"e1"}`,
		},
		{
			name: "message_update carries the entry ID",
			event: agent.EventMessageUpdate{
				Message:        msg,
				AssistantEvent: ai.Event{Type: ai.EventTextDelta, Delta: "hi"},
				EntryID:        "e1",
			},
		},
		{
			name: "message_end carries the entry ID",
			event: agent.EventMessageEnd{
				Message: msg,
				EntryID: "e1",
			},
			want: `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"hi"}]},"entry_id":"e1"}`,
		},
		{
			name: "message_end marks an ephemeral message",
			event: agent.EventMessageEnd{
				Message:   msg,
				Ephemeral: true,
			},
			want: `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"hi"}]},"ephemeral":true}`,
		},
		{
			name: "message_end carries the actor, the tag, and the time of the entry",
			event: agent.EventMessageEnd{
				Message: msg,
				EntryID: "e1",
				Actor:   session.User("u1", "Ravi"),
				Tag: session.Tag{
					Key:  "memory/user/u1",
					Hash: "h1",
				},
				CreatedAt: time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC),
			},
			want: `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"hi"}]},"entry_id":"e1","actor":{"id":"u1","kind":"user","name":"Ravi"},"tag":{"key":"memory/user/u1","hash":"h1"},"created_at":"2026-12-21T09:00:00Z"}`,
		},
		{
			name: "tool_execution_start carries the call",
			event: agent.EventToolExecutionStart{
				ToolCallID: "c1",
				ToolName:   "echo",
				Args:       json.RawMessage(`{"s":"x"}`),
			},
			want: `{"type":"tool_execution_start","tool_call_id":"c1","tool_name":"echo","args":{"s":"x"}}`,
		},
		{
			name: "tool_execution_end carries the result",
			event: agent.EventToolExecutionEnd{
				ToolCallID: "c1",
				ToolName:   "echo",
				Result:     ai.ToolResult{Content: []ai.Content{ai.Text{Text: "ok"}}},
			},
		},
		{
			name: "subagent_start carries the child",
			event: agent.EventSubagentStart{
				ToolCallID: "c1",
				SessionID:  "s1.helper-01",
				Name:       "helper",
				Title:      "Read the code",
				Prompt:     "read pkg/agent",
				Model:      "claude-haiku-5-5",
			},
			want: `{"type":"subagent_start","tool_call_id":"c1","session_id":"s1.helper-01","name":"helper","title":"Read the code","prompt":"read pkg/agent","model":"claude-haiku-5-5"}`,
		},
		{
			name: "subagent wraps one event of the child",
			event: agent.EventSubagent{
				ToolCallID: "c1",
				SessionID:  "s1.helper-01",
				Event:      agent.EventTurnStart{Turn: 1},
			},
			want: `{"type":"subagent","tool_call_id":"c1","session_id":"s1.helper-01","event":{"type":"turn_start","turn":1}}`,
		},
		{
			name: "subagent_end carries the status and the text",
			event: agent.EventSubagentEnd{
				ToolCallID: "c1",
				SessionID:  "s1.helper-01",
				Status:     agent.SubagentFailed,
				Text:       "no access",
			},
			want: `{"type":"subagent_end","tool_call_id":"c1","session_id":"s1.helper-01","status":"failed","text":"no access"}`,
		},
		{
			name: "background carries the open tasks",
			event: agent.EventBackground{
				Tasks: []agent.Task{
					{
						ID:        "b1",
						Kind:      agent.TaskWakeup,
						Title:     "Check the build",
						StartedAt: time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC),
						Due:       time.Date(2026, 11, 18, 9, 30, 0, 0, time.UTC),
					},
				},
			},
			want: `{"type":"background","tasks":[{"id":"b1","kind":"wakeup","title":"Check the build","started_at":"2026-11-18T09:00:00Z","due":"2026-11-18T09:30:00Z"}]}`,
		},
		{
			name:  "background with no task keeps an empty list",
			event: agent.EventBackground{Tasks: []agent.Task{}},
			want:  `{"type":"background","tasks":[]}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, err := json.Marshal(tt.event)
			require.NoError(t, err)
			if tt.want != "" {
				assert.JSONEq(t, tt.want, string(data))
			}

			back, err := agent.UnmarshalEvent(data)
			require.NoError(t, err)
			assert.Equal(t, tt.event, back)
		})
	}
}

func TestUnmarshalEventUnknownType(t *testing.T) {
	_, err := agent.UnmarshalEvent([]byte(`{"type":"nope"}`))
	assert.ErrorContains(t, err, `unknown event type "nope"`)
}
