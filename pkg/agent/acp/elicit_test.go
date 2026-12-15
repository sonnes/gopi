package acp

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/internal/emittest"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/tool"
	"github.com/sonnes/gopi/pkg/tool/askquestion"
)

// answerWith returns an approve function that answers each question
// with the answer in answers, by the text of the question, and keeps
// each request in asked.
func answerWith(answers map[string]string, asked *[]agent.ApprovalRequest) agent.ApproveFunc {
	return func(_ context.Context, req agent.ApprovalRequest) (agent.Decision, error) {
		*asked = append(*asked, req)
		input, err := askquestion.WithAnswers(req.Call.Input, answers)
		if err != nil {
			return agent.Decision{}, err
		}
		return agent.Decision{
			Allow: true,
			Input: input,
		}, nil
	}
}

// deny is an approve function that denies each request.
func deny(context.Context, agent.ApprovalRequest) (agent.Decision, error) {
	return agent.Decision{}, nil
}

func TestRunForm(t *testing.T) {
	tests := []struct {
		name       string
		trace      string
		mode       permission.Mode
		answers    map[string]string
		deny       bool
		noApprove  bool
		wantInput  string
		wantResult ai.ToolResult
	}{
		{
			name:    "a free answer goes to the _other field",
			trace:   "form_other.trace",
			answers: map[string]string{"Which language?": "Zig"},
			wantInput: `{"questions":[{"header":"Question 1","question":"Which language?",` +
				`"options":[{"label":"Go"},{"label":"Rust"}]}]}`,
			wantResult: ai.ToolResult{
				Content: []ai.Content{ai.Text{Text: `{"answers":[{"header":"Question 1","answer":"Zig"}]}`}},
			},
		},
		{
			name:  "a multi-select and an enum field ask in the mode bypassPermissions",
			trace: "form_multi.trace",
			mode:  permission.Bypass,
			answers: map[string]string{
				"Which steps run?": "Lint, Test",
				"Push after?":      "no",
			},
			wantInput: `{"questions":[` +
				`{"header":"Question 1","question":"Which steps run?","options":[{"label":"Lint"},{"label":"Test"},{"label":"Build"}],"multi_select":true},` +
				`{"header":"Question 2","question":"Push after?","options":[{"label":"yes"},{"label":"no"}]}]}`,
			wantResult: ai.ToolResult{
				Content: []ai.Content{ai.Text{Text: `{"answers":[{"header":"Question 1","answer":"Lint, Test"},{"header":"Question 2","answer":"no"}]}`}},
			},
		},
		{
			name:  "a deny declines",
			trace: "form_decline.trace",
			deny:  true,
			wantInput: `{"questions":[{"header":"Question 1","question":"Which language?",` +
				`"options":[{"label":"Go"},{"label":"Rust"}]}]}`,
			wantResult: ai.ToolResult{
				Content: []ai.Content{ai.Text{Text: skippedText}},
				IsError: true,
			},
		},
		{
			name:      "no approve function declines",
			trace:     "form_decline.trace",
			noApprove: true,
			wantResult: ai.ToolResult{
				Content: []ai.Content{ai.Text{Text: skippedText}},
				IsError: true,
			},
		},
		{
			name:  "a form that gopi cannot read declines",
			trace: "form_unreadable.trace",
			wantResult: ai.ToolResult{
				Content: []ai.Content{ai.Text{Text: unreadableText}},
				IsError: true,
			},
		},
		{
			name:    "a required question with no answer declines",
			trace:   "form_required.trace",
			answers: map[string]string{"Second?": "Yes"},
			wantInput: `{"questions":[` +
				`{"header":"Question 1","question":"First?","options":[{"label":"Yes"},{"label":"No"}]},` +
				`{"header":"Question 2","question":"Second?","options":[{"label":"Yes"},{"label":"No"}]}]}`,
			wantResult: ai.ToolResult{
				Content: []ai.Content{ai.Text{Text: skippedText}},
				IsError: true,
			},
		},
		{
			name:  "a question with more than 4 options declines",
			trace: "form_options.trace",
			wantResult: ai.ToolResult{
				Content: []ai.Content{ai.Text{Text: unreadableText}},
				IsError: true,
			},
		},
		{
			name:  "two options with the same label decline",
			trace: "form_labels.trace",
			wantResult: ai.ToolResult{
				Content: []ai.Content{ai.Text{Text: unreadableText}},
				IsError: true,
			},
		},
		{
			name:  "a url form declines",
			trace: "form_url.trace",
			wantResult: ai.ToolResult{
				Content: []ai.Content{ai.Text{Text: unreadableText}},
				IsError: true,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTraces(t, tt.trace)
			var asked []agent.ApprovalRequest
			c := agent.Config{Mode: tt.mode}
			switch {
			case tt.deny:
				c.Approve = func(ctx context.Context, req agent.ApprovalRequest) (agent.Decision, error) {
					asked = append(asked, req)
					return deny(ctx, req)
				}
			case !tt.noApprove:
				c.Approve = answerWith(tt.answers, &asked)
			}
			r := startAgent(t, c)

			_, err := run(t, r, "Hi.")

			require.NoError(t, err)
			if tt.wantInput == "" {
				assert.Empty(t, asked, "the form does not reach the approve function")
			} else {
				require.Len(t, asked, 1)
				assert.Equal(t, tool.AskUserQuestion, asked[0].Call.Name)
				assert.Equal(t, "call-1", asked[0].Call.ID, "the call has the tool call ID of the form")
				assert.JSONEq(t, tt.wantInput, string(asked[0].Call.Input))
				assert.Equal(t, "The agent has a question.", asked[0].Reason)
				assert.True(t, asked[0].Safety, "only a person answers a question")
			}
			msgs := messages(r)
			require.Len(t, msgs, 3, "the call, its result, and the reply")
			assert.Equal(t, ai.RoleToolResult, msgs[1].Role)
			assert.Equal(t, "call-1", msgs[1].ToolCallID)
			assert.Equal(t, tt.wantResult.Content, msgs[1].Content)
			assert.Equal(t, tt.wantResult.IsError, msgs[1].IsError)
			emittest.CheckState(t, r.Log(), r.State())
		})
	}
}

func TestRunFormOutsideTurn(t *testing.T) {
	useTraces(t, "form_outside.trace")
	var asked []agent.ApprovalRequest
	r := startAgent(t, agent.Config{Approve: answerWith(nil, &asked)})

	_, err := run(t, r, "Hi.")

	require.NoError(t, err, "the trace checks the answer cancel")
	assert.Empty(t, asked)
}

func TestFormPickMultiSelect(t *testing.T) {
	q := formQuestion{
		Question: askquestion.Question{
			Options: []askquestion.Option{
				{Label: "Lint, fast"},
				{Label: "Test"},
				{Label: "Lint"},
			},
			MultiSelect: true,
		},
		values: []string{"lint-fast", "test", "lint"},
	}
	tests := []struct {
		name       string
		answer     string
		wantPicked []string
		wantFree   string
	}{
		{
			name:       "a label with the separator",
			answer:     "Lint, fast, Test",
			wantPicked: []string{"lint-fast", "test"},
		},
		{
			name:       "the shorter label",
			answer:     "Test, Lint",
			wantPicked: []string{"test", "lint"},
		},
		{
			name:       "free text after a label",
			answer:     "Test, Docs, now",
			wantPicked: []string{"test"},
			wantFree:   "Docs, now",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			picked, free := q.pick(tt.answer)

			assert.Equal(t, tt.wantPicked, picked)
			assert.Equal(t, tt.wantFree, free)
		})
	}
}

func TestRunRequestAfterTurn(t *testing.T) {
	tests := []struct {
		name  string
		trace string
	}{
		{
			name:  "a form gets cancel",
			trace: "late_form.trace",
		},
		{
			name:  "a permission request gets cancelled",
			trace: "late_permission.trace",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTraces(t, tt.trace)
			asked := 0
			var r agent.Runner
			// The check of the first turn waits until the request is in
			// the inbox, so the request waits there when the turn ends.
			checked := false
			check := TurnCheck(func(string, []ai.Content) error {
				if checked {
					return nil
				}
				checked = true
				// The check runs in the goroutine of Run, after the
				// connect.
				inbox := r.(*runner).conn.inbox
				queued := func() bool { return len(inbox) > 0 }
				assert.Eventually(t, queued, time.Second, time.Millisecond)
				return nil
			})
			r = startAgent(
				t,
				agent.Config{
					Approve: func(context.Context, agent.ApprovalRequest) (agent.Decision, error) {
						asked++
						return agent.Decision{Allow: true}, nil
					},
				},
				check,
			)

			_, err := run(t, r, "Hi.")
			require.NoError(t, err)
			_, err = run(t, r, "Again.")

			require.NoError(t, err, "the trace checks the answer before the next prompt")
			assert.Zero(t, asked, "a request outside a turn does not reach the approve function")
		})
	}
}

func TestKeepAnswerAfterTurn(t *testing.T) {
	c := &conn{
		answers: map[string]ai.ToolResult{},
	}
	ctx, endTurn := context.WithCancel(t.Context())
	endTurn()

	c.keepAnswer(ctx, "call-1", answerResult(nil))

	_, ok := c.takeAnswer("call-1")
	assert.False(t, ok, "an answer after the end of the turn is not kept")
}
