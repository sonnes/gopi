package acp

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/internal/emittest"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/session"
)

func TestSteerOption(t *testing.T) {
	without := startAgent(t, agent.Config{})
	_, ok := without.(agent.Steerer)
	assert.False(t, ok, "a runner with no Steer option is no steerer")

	with := startAgent(t, agent.Config{}, Steer())
	steerer, ok := with.(agent.Steerer)
	require.True(t, ok)
	steerer.Steer(session.Text("Later."))
	taken := steerer.TakeSteer()
	require.Len(t, taken, 1, "a steer that no turn sent stays for TakeSteer")
	assert.Equal(t, "Later.", taken[0].Message.Text())
	assert.Empty(t, steerer.TakeSteer())
	assert.Empty(t, with.(steerRunner).steerReady, "TakeSteer leaves no signal for the next run")
}

func TestRunSteerDuringText(t *testing.T) {
	useTraces(t, "steer_text.trace")
	r := startAgent(t, agent.Config{}, Steer())
	steerer := r.(agent.Steerer)

	s := r.Run(context.Background(), session.Text("Hi."))
	var events []agent.Event
	steered := false
	for ev, err := range s.Events() {
		if err != nil {
			break
		}
		events = append(events, ev)
		up, isUpdate := ev.(agent.EventMessageUpdate)
		if isUpdate && up.AssistantEvent.Type == ai.EventTextDelta && !steered {
			steerer.Steer(session.Text("Be short."))
			steered = true
		}
	}
	_, err := s.Wait()

	require.NoError(t, err)
	emittest.CheckEvents(t, events)
	emittest.CheckState(t, r.Log(), r.State())
	var got []string
	for _, en := range r.Log().Entries() {
		got = append(got, string(en.Message.Role)+": "+en.Message.Text())
	}
	assert.Equal(t, []string{
		"user: Hi.",
		"assistant: Hel",
		"user: Be short.",
		"assistant: OK.",
	}, got, "the reply to the first prompt ends before the steer")
	var msgUsage []ai.Usage
	for _, m := range messages(r) {
		if m.Role == ai.RoleAssistant {
			msgUsage = append(msgUsage, m.Usage)
		}
	}
	assert.Equal(t, []ai.Usage{
		{
			Input:  100,
			Output: 5,
		},
		{
			Input:     20,
			Output:    2,
			CacheRead: 100,
		},
	}, msgUsage)
	assert.Equal(t, ai.Usage{
		Input:     120,
		Output:    7,
		CacheRead: 100,
	}, lastEnd(t, events).Usage)
}

// isToolCall reports whether ev streams a tool call.
func isToolCall(ev agent.Event) bool {
	up, ok := ev.(agent.EventMessageUpdate)
	return ok && up.AssistantEvent.ToolCall != nil
}

// isTextDelta reports whether ev streams text.
func isTextDelta(ev agent.Event) bool {
	up, ok := ev.(agent.EventMessageUpdate)
	return ok && up.AssistantEvent.Type == ai.EventTextDelta
}

// runSteering runs one turn of r with "Hi.", and sends the next text of
// steers as a steer at each event that trigger matches. It returns the
// events and the error of the run.
func runSteering(t *testing.T, r agent.Runner, trigger func(agent.Event) bool, steers ...string) ([]agent.Event, error) {
	t.Helper()
	steerer := r.(agent.Steerer)
	s := r.Run(context.Background(), session.Text("Hi."))
	var events []agent.Event
	for ev, err := range s.Events() {
		if err != nil {
			break
		}
		events = append(events, ev)
		if len(steers) > 0 && trigger(ev) {
			steerer.Steer(session.Text(steers[0]))
			steers = steers[1:]
		}
	}
	_, err := s.Wait()
	emittest.CheckEvents(t, events)
	return events, err
}

// logTexts returns the role and the text of each message of the log.
func logTexts(r agent.Runner) []string {
	var out []string
	for _, en := range r.Log().Entries() {
		out = append(out, string(en.Message.Role)+": "+en.Message.Text())
	}
	return out
}

// blockCount returns the count of the user text blocks of the session
// of r.
func blockCount(r agent.Runner) int {
	sr := r.(steerRunner)
	sr.mu.Lock()
	defer sr.mu.Unlock()
	return sr.blocks
}

func TestRunSteerPromptFails(t *testing.T) {
	tests := []struct {
		name       string
		trace      string
		trigger    func(agent.Event) bool
		wantLog    []string
		wantBack   []string
		wantBlocks int
	}{
		{
			name:    "the failed steer goes back, and the steer that the agent took stays",
			trace:   "steer_fail.trace",
			trigger: isToolCall,
			wantLog: []string{
				"user: Hi.",
				"user: A.",
			},
			wantBack:   []string{"B."},
			wantBlocks: 2,
		},
		{
			name:    "a failed steer that the log keeps leaves the count",
			trace:   "steer_fail_kept.trace",
			trigger: isTextDelta,
			wantLog: []string{
				"user: Hi.",
				"assistant: Hel",
				"user: A.",
			},
			wantBlocks: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTraces(t, tt.trace)
			r := startAgent(t, agent.Config{}, Steer())

			_, err := runSteering(t, r, tt.trigger, "A.", "B.")

			require.ErrorContains(t, err, "bad prompt")
			assert.Equal(t, tt.wantLog, logTexts(r))
			var back []string
			for _, en := range r.(agent.Steerer).TakeSteer() {
				back = append(back, en.Message.Text())
			}
			assert.Equal(t, tt.wantBack, back)
			assert.Equal(t, tt.wantBlocks, blockCount(r), "the count has the run prompt and each steer that the agent took")
		})
	}
}

func TestRunSteerProcessExits(t *testing.T) {
	useTraces(t, "steer_exit.trace")
	r := startAgent(t, agent.Config{}, Steer())

	events, err := runSteering(t, r, isToolCall, "A.")

	require.Error(t, err)
	assert.Equal(t, []string{
		"user: Hi.",
		"user: A.",
	}, logTexts(r), "the log keeps the steer that the agent got")
	assert.Equal(t, ai.Usage{
		Input:  10,
		Output: 1,
	}, lastEnd(t, events).Usage, "the run has the usage of the prompt that ended early")
	assert.Empty(t, r.(agent.Steerer).TakeSteer())
	assert.Equal(t, 2, blockCount(r), "the count has only the blocks that the log holds")
}

func TestRunSteerTurnCheckOfEarlyReply(t *testing.T) {
	useTraces(t, "steer_text.trace")
	failed := errors.New("upstream failure")
	var replies []string
	check := TurnCheck(func(_ string, reply []ai.Content) error {
		text := ai.Message{Content: reply}.Text()
		replies = append(replies, text)
		if text == "Hel" {
			return failed
		}
		return nil
	})
	r := startAgent(t, agent.Config{}, Steer(), check)

	_, err := runSteering(t, r, isTextDelta, "Be short.")

	require.ErrorIs(t, err, failed, "the check of the reply that a steer ended fails the run")
	assert.Equal(t, []string{"Hel"}, replies)
	assert.Equal(t, []string{
		"user: Hi.",
		"assistant: Hel",
		"user: Be short.",
	}, logTexts(r), "the log keeps the reply and the steer")
}
