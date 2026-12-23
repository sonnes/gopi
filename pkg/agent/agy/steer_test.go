package agy

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/internal/emittest"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/session"
)

// steerText is the steer of probe_steer.trace.
const steerText = "Also count the lines of README.md."

func TestDriverSteer(t *testing.T) {
	replay(t, nil, "testdata/probe_steer.trace")
	r, err := Driver(Env(apiKeyVar+"=")).Start(context.Background(), agent.Config{
		SessionID: "s1",
		Dir:       "/work",
		Model:     ai.Model{ID: "gemini-4-hydrogen"},
		Mode:      permission.Default,
		Approve: func(context.Context, agent.ApprovalRequest) (agent.Decision, error) {
			return agent.Decision{Allow: true}, nil
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = r.Close() })
	steerer, ok := r.(agent.Steerer)
	require.True(t, ok, "the runner of agy is a steerer")

	s := r.Run(
		context.Background(),
		session.Text("List the files, then read README.md, then summarize it in one sentence."),
	)
	var events []agent.Event
	steered := false
	for ev, err := range s.Events() {
		if err != nil {
			break
		}
		events = append(events, ev)
		up, isUpdate := ev.(agent.EventMessageUpdate)
		firstCall := isUpdate && up.AssistantEvent.ToolCall != nil && !steered
		if firstCall {
			// The trace sends the steer after the first tool call.
			steerer.Steer(session.Text(steerText))
			steered = true
		}
	}
	_, err = s.Wait()

	require.NoError(t, err)
	emittest.CheckEvents(t, events)
	emittest.CheckState(t, r.Log(), r.State())
	assert.Empty(t, steerer.TakeSteer(), "the run sent the steer")

	end, ok := events[len(events)-1].(agent.EventAgentEnd)
	require.True(t, ok)
	assert.Equal(t, ai.Usage{
		Input:     12220 + 4876,
		Output:    118 + 844,
		CacheRead: 0 + 20540,
	}, end.Usage, "the usage of the run is the sum of the two prompt results")

	var msgs []ai.Message
	for _, en := range r.Log().Entries() {
		msgs = append(msgs, en.Message)
	}
	var roles []ai.Role
	steerAt := -1
	for i, m := range msgs {
		roles = append(roles, m.Role)
		if m.Role == ai.RoleUser && m.Text() == steerText {
			steerAt = i
		}
	}
	require.GreaterOrEqual(t, steerAt, 3, "the log keeps the steer: %v", roles)
	assert.Equal(t, ai.RoleToolResult, msgs[steerAt-1].Role, "the steer comes after the result of the open call")
	assert.Equal(t, "ls -la", toolInput(t, msgs[steerAt-2]), "the open call is the ls of the first model call")
	last := msgs[len(msgs)-1]
	assert.Equal(t, ai.RoleAssistant, last.Role)
	assert.Contains(t, last.Text(), "4 lines", "the reply answers the steer")

	var refs []string
	var msgUsage []ai.Usage
	for _, en := range r.Log().Entries() {
		if en.Message.Role == ai.RoleAssistant {
			refs = append(refs, en.Ref)
			msgUsage = append(msgUsage, en.Message.Usage)
		}
	}
	require.NotEmpty(t, refs)
	assert.NotEqual(t, refs[0], refs[len(refs)-1], "a message after the steer counts the text block of the steer")
	assert.Equal(t, []ai.Usage{
		{
			Input:  12220,
			Output: 118,
		},
		{
			Input:     2565,
			Output:    173,
			CacheRead: 10012,
		},
		{},
		{
			Input:     2311,
			Output:    671,
			CacheRead: 10528,
		},
	}, msgUsage)
}

// toolInput returns the command of the bash call of the assistant message m.
func toolInput(t *testing.T, m ai.Message) string {
	t.Helper()
	calls := m.ToolCalls()
	require.Len(t, calls, 1)
	var in struct {
		Command string `json:"CommandLine"`
	}
	require.NoError(t, json.Unmarshal(calls[0].Input, &in))
	return in.Command
}
