package agy

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/session"
	"github.com/sonnes/gopi/pkg/tool"
	"github.com/sonnes/gopi/pkg/tool/askquestion"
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

func TestDriverQuestion(t *testing.T) {
	tests := []struct {
		name       string
		trace      string
		allow      bool
		wantResult string
		wantError  bool
	}{
		{
			name:       "accept",
			trace:      "testdata/question_accept.trace",
			allow:      true,
			wantResult: `{"answers":[{"header":"Question 1","answer":"Go"}]}`,
		},
		{
			name:       "decline",
			trace:      "testdata/question_decline.trace",
			wantResult: "the person skipped the question",
			wantError:  true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			replay(t, nil, tt.trace)
			var asked []agent.ApprovalRequest
			r, err := Driver(Env(apiKeyVar+"=")).Start(context.Background(), agent.Config{
				SessionID: "s1",
				Dir:       "/work",
				Model:     ai.Model{ID: "gemini-4-hydrogen"},
				Mode:      permission.Default,
				Approve: func(_ context.Context, req agent.ApprovalRequest) (agent.Decision, error) {
					asked = append(asked, req)
					if !tt.allow {
						return agent.Decision{}, nil
					}
					var in askquestion.Input
					if err := json.Unmarshal(req.Call.Input, &in); err != nil {
						return agent.Decision{}, err
					}
					answers := map[string]string{in.Questions[0].Question: "Go"}
					input, err := askquestion.WithAnswers(req.Call.Input, answers)
					return agent.Decision{
						Allow: true,
						Input: input,
					}, err
				},
			})
			require.NoError(t, err)
			t.Cleanup(func() { _ = r.Close() })

			msgs, err := r.Run(
				context.Background(),
				session.Text("Use the ask_question tool to ask me which language to use, with the options Go and Rust. Then reply with the answer in one word."),
			).Wait()

			require.NoError(t, err, "the trace checks the answer of the form")
			require.Len(t, asked, 1)
			assert.Equal(t, tool.AskUserQuestion, asked[0].Call.Name)
			var in askquestion.Input
			require.NoError(t, json.Unmarshal(asked[0].Call.Input, &in))
			require.Len(t, in.Questions, 1)
			labels := []string{in.Questions[0].Options[0].Label, in.Questions[0].Options[1].Label}
			assert.Equal(t, []string{"Go", "Rust"}, labels)
			var result *ai.Message
			for i := range msgs {
				if msgs[i].Role == ai.RoleToolResult {
					result = &msgs[i]
				}
			}
			require.NotNil(t, result)
			assert.Equal(t, asked[0].Call.ID, result.ToolCallID, "the question has the ID of the ask_question call")
			assert.Equal(t, tt.wantResult, result.Text())
			assert.Equal(t, tt.wantError, result.IsError)
		})
	}
}
