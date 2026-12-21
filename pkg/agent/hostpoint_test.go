package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/session"
)

// mixedHook is a hook at the host point AfterRun and the loop point
// BeforeStop.
type mixedHook struct{ stopHook }

func (mixedHook) AfterRun(context.Context, agent.State, agent.Run) error { return nil }

func TestPointsOfHostHooks(t *testing.T) {
	before := agent.BeforeInput(func(context.Context, agent.State, agent.Input) ([]session.Entry, error) {
		return nil, nil
	})
	after := agent.AfterRun(func(context.Context, agent.State, agent.Run) error { return nil })

	assert.Equal(t, []agent.Point{agent.PointBeforeInput}, agent.Points(before))
	assert.Equal(t, []agent.Point{agent.PointAfterRun}, agent.Points(after))
	assert.Equal(t, []agent.Point{agent.PointBeforeStop, agent.PointAfterRun}, agent.Points(mixedHook{}))
	assert.ElementsMatch(t, agent.AllPoints, append(append([]agent.Point{}, agent.LoopPoints...), agent.HostPoints...))

	hooks := []agent.Hook{before, stopHook{}, after}
	assert.Equal(t, [][]agent.Point{
		{agent.PointBeforeInput},
		{agent.PointAfterRun},
	}, pointsOf(agent.HostHooks(hooks)))
	assert.Equal(t, [][]agent.Point{{agent.PointBeforeStop}}, pointsOf(agent.LoopHooks(hooks)))
}

// pointsOf returns the points of each hook of hooks, in order.
func pointsOf(hooks []agent.Hook) [][]agent.Point {
	var out [][]agent.Point
	for _, h := range hooks {
		out = append(out, agent.Points(h))
	}
	return out
}

func TestCheckHooksOfHostPoints(t *testing.T) {
	after := agent.AfterRun(func(context.Context, agent.State, agent.Run) error { return nil })
	tests := []struct {
		name        string
		hooks       []agent.Hook
		supported   []agent.Point
		unsupported bool
		errText     string
	}{
		{
			name:      "a host hook on a driver of each point",
			hooks:     []agent.Hook{after},
			supported: agent.AllPoints,
		},
		{
			name:        "a host hook on a driver of the loop points",
			hooks:       []agent.Hook{after},
			supported:   agent.LoopPoints,
			unsupported: true,
			errText:     "agent: hook 1 (agent.afterRun) uses AfterRun: unsupported operation",
		},
		{
			name:      "a hook at a host point and a loop point",
			hooks:     []agent.Hook{mixedHook{}},
			supported: agent.AllPoints,
			errText:   "agent: hook 1 (agent_test.mixedHook) uses a host point and a loop point",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := agent.CheckHooks(tt.hooks, tt.supported...)
			if tt.errText == "" {
				require.NoError(t, err)
				return
			}
			require.EqualError(t, err, tt.errText)
			assert.Equal(t, tt.unsupported, errors.Is(err, errors.ErrUnsupported))
		})
	}
}

// userScope is a BeforeInput hook that adds the scope of the person of
// the input before the input, once for each hash, as a plugin does.
func userScope(hash string, inputs *[]agent.Input) agent.Hook {
	return agent.BeforeInput(func(_ context.Context, s agent.State, in agent.Input) ([]session.Entry, error) {
		*inputs = append(*inputs, in)
		key := "scope/" + in.Actor.ID
		if !s.Seen().Needs(key, hash) {
			return nil, nil
		}
		scope := session.Text(
			"scope of "+in.Actor.Name,
			session.By(session.SystemActor("scope")),
			session.WithTag(key, hash),
		)
		return []session.Entry{scope}, nil
	})
}

func TestBeforeInputAddsEntriesBeforeTheInput(t *testing.T) {
	ctx := context.Background()
	p := &script{responses: []ai.Message{text("one"), text("two"), text("three")}}
	var inputs []agent.Input
	a := agent.New(model(p), agent.Hooks(userScope("h1", &inputs)))

	_, _, err := collect(t, a.Run(ctx, session.Text("first", session.By(ravi))))
	require.NoError(t, err)
	_, _, err = collect(t, a.Run(ctx, session.Text("second", session.By(ravi))))
	require.NoError(t, err)
	_, _, err = collect(t, a.Run(ctx, session.Text("third", session.By(priya))))
	require.NoError(t, err)

	assert.Equal(t, []string{
		"scope of Ravi", "first", "one",
		"second", "two",
		"scope of Priya", "third", "three",
	}, msgTexts(a.State().Messages()), "a scope goes once, before the input of its person")
	require.Len(t, inputs, 3)
	assert.Equal(t, ravi, inputs[0].Actor)
	assert.Equal(t, "first", inputs[0].Entries[0].Message.Text())
	assert.Equal(t, priya, inputs[2].Actor)
}

func TestBeforeInputErrorFailsTheRun(t *testing.T) {
	p := &script{responses: []ai.Message{text("one")}}
	boom := errors.New("boom")
	hook := agent.BeforeInput(func(context.Context, agent.State, agent.Input) ([]session.Entry, error) {
		return nil, boom
	})
	a := agent.New(model(p), agent.Hooks(hook))

	_, _, err := collect(t, a.Run(context.Background(), session.Text("hi")))

	require.ErrorIs(t, err, boom)
	assert.Empty(t, p.received(), "the model is not called")
	assert.Empty(t, a.Log().Messages(), "the input is not stored")
}

func TestAfterRun(t *testing.T) {
	boom := errors.New("boom")
	tests := []struct {
		name    string
		p       *script
		input   []session.Entry
		hookErr error
		wantErr bool
		want    agent.Run
	}{
		{
			name:  "a run that ends",
			p:     &script{responses: []ai.Message{text("one")}},
			input: []session.Entry{session.Text("hi", session.By(ravi))},
			want:  agent.Run{Actor: ravi},
		},
		{
			name:    "a run that fails",
			p:       &script{fail: boom},
			input:   []session.Entry{session.Text("hi", session.By(ravi))},
			wantErr: true,
			want:    agent.Run{Actor: ravi},
		},
		{
			name: "an ephemeral entry names no person",
			p:    &script{responses: []ai.Message{text("one")}},
			input: []session.Entry{
				session.Text("now", session.By(priya), session.Ephemeral()),
				session.Text("hi"),
			},
		},
		{
			name:    "an error of the hook does not fail the run",
			p:       &script{responses: []ai.Message{text("one")}},
			input:   []session.Entry{session.Text("hi", session.By(ravi))},
			hookErr: boom,
			want:    agent.Run{Actor: ravi},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var runs []agent.Run
			var states []agent.State
			hook := agent.AfterRun(func(_ context.Context, s agent.State, r agent.Run) error {
				runs = append(runs, r)
				states = append(states, s)
				return tt.hookErr
			})
			a := agent.New(model(tt.p), agent.Hooks(hook))

			_, _, err := collect(t, a.Run(context.Background(), tt.input...))
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}

			require.Len(t, runs, 1, "AfterRun runs once")
			assert.Equal(t, tt.want.Actor, runs[0].Actor)
			assert.Equal(t, tt.wantErr, runs[0].Err != nil)
			assert.NotEmpty(t, states[0].Messages(), "the state has the input")

			var hookErrs []agent.HookError
			for _, e := range a.Log().Entries() {
				if e.Kind != agent.KindHookError {
					continue
				}
				var he agent.HookError
				require.NoError(t, json.Unmarshal(e.Data, &he))
				hookErrs = append(hookErrs, he)
			}
			if tt.hookErr == nil {
				assert.Empty(t, hookErrs)
				return
			}
			assert.Equal(t, []agent.HookError{{
				Point: agent.PointAfterRun,
				Error: "boom",
			}}, hookErrs)
		})
	}
}
