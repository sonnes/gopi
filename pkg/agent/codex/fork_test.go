package codex

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/internal/emittest"
	"github.com/sonnes/gopi/pkg/agent/internal/resume"
	"github.com/sonnes/gopi/pkg/session"
)

func TestRunSetsRefs(t *testing.T) {
	useTraces(t, []string{"lost_thread_new.trace"})
	a := newAgent(t, agent.Config{})

	_, _, err := collect(a.Run(context.Background(), session.Text("Hi.")))
	require.NoError(t, err)

	entries := a.Log().Entries()
	require.Len(t, entries, 2)
	assert.Empty(t, entries[0].Ref, "the input goes before the turn has an ID")
	assert.Equal(t, "codex:th1/tu1", entries[1].Ref, "each message of a turn gets the turn")
}

// markFork marks the log of a as a fork of ref.
func markFork(t *testing.T, a *Agent, ref string) {
	t.Helper()
	require.NoError(t, resume.SetFork(context.Background(), a.Log(), []session.Entry{{Ref: ref}}))
}

func TestRunFork(t *testing.T) {
	ctx := context.Background()
	useTraces(t, []string{"fork.trace"})
	a := newAgent(t, agent.Config{})
	markFork(t, a, "codex:th0/tu0")

	events, msgs, err := collect(a.Run(ctx, session.Text("Hi.")))
	require.NoError(t, err, "the trace has thread/fork at the turn of the fork")
	emittest.CheckEvents(t, events)
	require.Len(t, msgs, 1)
	assert.Equal(t, "Hello", msgs[0].Text())

	id, err := conversation.Get(a.Log())
	require.NoError(t, err)
	assert.Equal(t, "th1", id, "the agent keeps the new thread")
	_, ok, err := resume.Fork(a.Log(), cliName)
	require.NoError(t, err)
	assert.False(t, ok, "the CLI made the fork, so the agent clears it")
}

func TestRunForkThatTheCLICannotMake(t *testing.T) {
	ctx := context.Background()
	useTraces(t, []string{"fork_lost.trace", "lost_thread_new.trace"})
	a := newAgent(t, agent.Config{})
	markFork(t, a, "codex:th0/tu0")

	events, _, err := collect(a.Run(ctx, session.Text("Hi.")))
	require.ErrorIs(t, err, agent.ErrNoConversation, "the lost path of the host runs")
	emittest.CheckEvents(t, events)
	_, ok, err := resume.Fork(a.Log(), cliName)
	require.NoError(t, err)
	assert.False(t, ok, "the agent clears the fork")

	_, msgs, err := collect(a.Run(ctx, session.Text("Hi.")))
	require.NoError(t, err, "the next run starts a new thread")
	require.Len(t, msgs, 1)
}

func TestRunForkOfAnotherCLI(t *testing.T) {
	useTraces(t, []string{"lost_thread_new.trace"})
	a := newAgent(t, agent.Config{})
	markFork(t, a, "claude:sess-1/line-1")

	_, _, err := collect(a.Run(context.Background(), session.Text("Hi.")))
	require.NoError(t, err, "the trace has thread/start: a fork of Claude Code starts a new thread")
}
