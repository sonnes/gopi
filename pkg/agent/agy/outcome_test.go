package agy

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/session"
)

// quotaText is the text of a quota error of agy, from a run of
// 2026-12-14.
const quotaText = "\n⚠ Individual quota reached. Please upgrade your subscription to increase your limits. Resets in 4h15m36s.\n"

// fixNow sets the clock of the check to at for the test.
func fixNow(t *testing.T, at time.Time) {
	t.Helper()
	old := now
	t.Cleanup(func() { now = old })
	now = func() time.Time { return at }
}

func TestCheckTurn(t *testing.T) {
	at := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	fixNow(t, at)
	tests := []struct {
		name        string
		reply       []ai.Content
		wantErr     string
		wantLimit   bool
		wantResetAt time.Time
	}{
		{
			name:        "a quota error with a reset time",
			reply:       []ai.Content{ai.Text{Text: quotaText}},
			wantErr:     "agent: usage limit: Individual quota reached. Please upgrade your subscription to increase your limits. Resets in 4h15m36s.",
			wantLimit:   true,
			wantResetAt: at.Add(4*time.Hour + 15*time.Minute + 36*time.Second),
		},
		{
			name:        "a reset time in days",
			reply:       []ai.Content{ai.Text{Text: "⚠ Weekly quota reached. Resets in 2d3h."}},
			wantErr:     "agent: usage limit: Weekly quota reached. Resets in 2d3h.",
			wantLimit:   true,
			wantResetAt: at.Add(51 * time.Hour),
		},
		{
			name:        "a reset time in milliseconds",
			reply:       []ai.Content{ai.Text{Text: "⚠ Rate limit reached. Resets in 1m500ms."}},
			wantErr:     "agent: usage limit: Rate limit reached. Resets in 1m500ms.",
			wantLimit:   true,
			wantResetAt: at.Add(time.Minute + 500*time.Millisecond),
		},
		{
			name:    "an upstream error with no reset time",
			reply:   []ai.Content{ai.Text{Text: "\n⚠ The model is overloaded.\n"}},
			wantErr: "agy: The model is overloaded.",
		},
		{
			name:  "a normal reply",
			reply: []ai.Content{ai.Text{Text: "Done."}},
		},
		{
			name:  "a ⚠ after the start",
			reply: []ai.Content{ai.Text{Text: "Done. ⚠ The tests are slow."}},
		},
		{
			name: "a ⚠ text block after another block",
			reply: []ai.Content{
				ai.ThinkingBlock{Thinking: "Hmm."},
				ai.Text{Text: "⚠ Careful."},
			},
		},
		{
			name: "no reply",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkTurn("end_turn", tt.reply)

			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.EqualError(t, err, tt.wantErr)
			assert.Equal(t, tt.wantLimit, errors.Is(err, agent.ErrUsageLimit))
			var limit *agent.LimitError
			if tt.wantLimit {
				require.ErrorAs(t, err, &limit)
				assert.Equal(t, tt.wantResetAt, limit.ResetAt)
			}
		})
	}
}

func TestDriverTurnCheck(t *testing.T) {
	at := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	fixNow(t, at)
	tests := []struct {
		name        string
		trace       string
		wantErr     string
		wantLimit   bool
		wantResetAt time.Time
		wantText    string
	}{
		{
			name:        "a quota error",
			trace:       "testdata/quota.trace",
			wantErr:     "Individual quota reached",
			wantLimit:   true,
			wantResetAt: at.Add(4*time.Hour + 15*time.Minute + 36*time.Second),
			wantText:    quotaText,
		},
		{
			name:     "an upstream error with no reset time",
			trace:    "testdata/upstream_error.trace",
			wantErr:  "agy: The model is overloaded. Try again later.",
			wantText: "\n⚠ The model is overloaded. Try again later.\n",
		},
		{
			name:     "a normal reply",
			trace:    "testdata/reply.trace",
			wantText: "Done. ⚠ The tests are slow.",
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

			_, err = r.Run(context.Background(), session.Text("Hi.")).Wait()

			if tt.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tt.wantErr)
			}
			assert.Equal(t, tt.wantLimit, errors.Is(err, agent.ErrUsageLimit))
			if tt.wantLimit {
				var limit *agent.LimitError
				require.ErrorAs(t, err, &limit)
				assert.Equal(t, tt.wantResetAt, limit.ResetAt)
			}
			last := r.Log().Entries()[len(r.Log().Entries())-1].Message
			assert.Equal(t, ai.RoleAssistant, last.Role, "the log keeps the reply")
			assert.Equal(t, tt.wantText, last.Text())
		})
	}
}

func TestDriverCommandExitCode(t *testing.T) {
	replay(t, nil, "testdata/probe_exit.trace")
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

	msgs, err := r.Run(
		context.Background(),
		session.Text("Run the shell command `echo hi; exit 3`. Then reply with its exit code only."),
	).Wait()

	require.NoError(t, err)
	var result *ai.Message
	for i := range msgs {
		if msgs[i].Role == ai.RoleToolResult {
			result = &msgs[i]
		}
	}
	require.NotNil(t, result)
	assert.True(t, result.IsError, "agy reports the call as completed, and the exit code is 3")
	assert.Equal(t, "Command exited with code 3.\n\nCommand output:\nhi\r\n", result.Text())
}
