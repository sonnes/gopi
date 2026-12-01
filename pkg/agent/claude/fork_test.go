package claude_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/claude"
	"github.com/sonnes/gopi/pkg/agent/internal/emittest"
	"github.com/sonnes/gopi/pkg/session"
)

func TestRunSetsRefs(t *testing.T) {
	claude.Replay(t, nil, "testdata/tool.trace")
	a := claude.New(agent.Config{})
	defer closeAgent(t, a)

	_, _, err := run(context.Background(), a, "Run echo hi")
	require.NoError(t, err)

	var refs []string
	for _, e := range a.Log().Entries() {
		refs = append(refs, e.Ref)
	}
	assert.Equal(t, []string{
		"",
		"claude:sess-1/line-a2",
		"claude:sess-1/line-u1",
		"claude:sess-1/line-a3",
	}, refs, "the prompt has no echo; a message gets the uuid of its last line; a result gets the uuid of its user line")
}

// forkStore returns a store with the session "s1", marked as a fork of
// ref.
func forkStore(t *testing.T, ref string) *session.MemoryStore {
	t.Helper()
	ctx := context.Background()
	store := session.NewMemoryStore()
	log, err := session.Open(ctx, store, "s1")
	require.NoError(t, err)
	copied := session.Text("Remember APPLE")
	copied.Ref = ref
	_, err = log.Append(ctx, copied)
	require.NoError(t, err)
	require.NoError(t, agent.SetFork(ctx, log, log.Entries()))
	return store
}

// hasFork reports whether the session "s1" of store has a pending fork.
func hasFork(t *testing.T, store *session.MemoryStore) bool {
	t.Helper()
	snap, err := store.Load(context.Background(), "s1")
	require.NoError(t, err)
	return slices.ContainsFunc(snap.Values, func(v session.StoredValue) bool {
		return v.Namespace == "gopi.cli" && v.Key == "fork"
	})
}

// hasArg reports whether args has an argument that starts with prefix.
func hasArg(args []string, prefix string) bool {
	return slices.ContainsFunc(args, func(s string) bool { return strings.HasPrefix(s, prefix) })
}

func TestForkStartsTheCLIAtTheMessage(t *testing.T) {
	ctx := context.Background()
	store := forkStore(t, "claude:src-sess/line-x")
	starts := claude.Replay(t, nil, "testdata/text.trace", "testdata/resume.trace")

	a, err := claude.Durable(ctx, agent.Config{SessionID: "s1", Store: store})
	require.NoError(t, err)
	defer closeAgent(t, a)
	events, _, err := run(ctx, a, "Say hello")
	require.NoError(t, err)
	emittest.CheckEvents(t, events)
	assert.False(t, hasFork(t, store), "the CLI made the fork, so the agent clears it")

	cmds := starts.Cmds()
	require.Len(t, cmds, 1)
	args := cmds[0].Args
	assert.Contains(t, args, "--resume=src-sess")
	assert.Contains(t, args, "--fork-session")
	assert.Contains(t, args, "--session-id="+cliSessionS1, "the fork gets the UUIDv5 of the gopi session")
	assert.Contains(t, args, "--resume-session-at=line-x")
	checkLog(t, a)

	require.NoError(t, a.Close())
	again, err := claude.Durable(ctx, agent.Config{SessionID: "s1", Store: store})
	require.NoError(t, err)
	defer closeAgent(t, again)
	_, _, err = run(ctx, again, "Again")
	require.NoError(t, err)
	cmds = starts.Cmds()
	require.Len(t, cmds, 2)
	assert.Contains(t, cmds[1].Args, "--resume=sess-1", "the next start resumes the fork")
	assert.NotContains(t, cmds[1].Args, "--fork-session")
}

func TestForkThatTheCLICannotMake(t *testing.T) {
	for _, trace := range []string{"testdata/fork_lost.trace", "testdata/fork_lost_run.trace"} {
		t.Run(trace, func(t *testing.T) {
			ctx := context.Background()
			store := forkStore(t, "claude:src-sess/line-x")
			starts := claude.Replay(t, nil, trace, "testdata/text.trace")

			a, err := claude.Durable(ctx, agent.Config{SessionID: "s1", Store: store})
			require.NoError(t, err)
			defer closeAgent(t, a)
			events, _, err := run(ctx, a, "Say hello")
			require.ErrorIs(t, err, agent.ErrNoConversation, "the lost path of the host runs")
			emittest.CheckEvents(t, events)
			assert.False(t, hasFork(t, store), "the agent clears the fork")
			id, err := claude.SessionID(a)
			require.NoError(t, err)
			assert.Empty(t, id)

			_, _, err = run(ctx, a, "Say hello")
			require.NoError(t, err, "the next run starts a new session")
			cmds := starts.Cmds()
			require.Len(t, cmds, 2)
			assert.Contains(t, cmds[0].Args, "--fork-session")
			assert.False(t, hasArg(cmds[1].Args, "--resume"))
			assert.NotContains(t, cmds[1].Args, "--fork-session")
			assert.Contains(t, cmds[1].Args, "--session-id="+cliSessionS1)
		})
	}
}

func TestForkOfAnotherCLI(t *testing.T) {
	ctx := context.Background()
	store := forkStore(t, "codex:th-1/turn-1")
	starts := claude.Replay(t, nil, "testdata/text.trace")

	a, err := claude.Durable(ctx, agent.Config{SessionID: "s1", Store: store})
	require.NoError(t, err)
	defer closeAgent(t, a)
	_, _, err = run(ctx, a, "Say hello")
	require.NoError(t, err)

	cmds := starts.Cmds()
	require.Len(t, cmds, 1)
	assert.False(t, hasArg(cmds[0].Args, "--resume"), "a fork of Codex starts a new session of Claude Code")
	assert.Contains(t, cmds[0].Args, "--session-id="+cliSessionS1)
}

func TestRunGivesNoRefToAResultOfTheAgent(t *testing.T) {
	claude.Replay(t, nil, "testdata/stale_ref.trace")
	a := claude.New(agent.Config{})
	defer closeAgent(t, a)

	_, _, _ = run(context.Background(), a, "Run echo hi twice")

	var refs []string
	for _, e := range a.Log().Entries() {
		refs = append(refs, e.Ref)
	}
	assert.Equal(t, []string{
		"",
		"claude:sess-1/line-a1",
		"claude:sess-1/line-u1",
		"claude:sess-1/line-a2",
		"",
	}, refs, "the interrupted result of the open call keeps no Ref of an earlier line")
}

func TestForkStaysWhenTheCLIDiesBeforeTheSession(t *testing.T) {
	ctx := context.Background()
	store := forkStore(t, "claude:src-sess/line-x")
	starts := claude.Replay(t, nil, "testdata/fork_died.trace", "testdata/text.trace")

	a, err := claude.Durable(ctx, agent.Config{SessionID: "s1", Store: store})
	require.NoError(t, err)
	defer closeAgent(t, a)
	_, _, err = run(ctx, a, "Say hello")
	require.Error(t, err)
	assert.True(t, hasFork(t, store), "the CLI did not confirm the fork, so it stays")
	id, err := claude.SessionID(a)
	require.NoError(t, err)
	assert.Empty(t, id, "the agent stores no session that the CLI did not confirm")

	_, _, err = run(ctx, a, "Say hello")
	require.NoError(t, err)
	cmds := starts.Cmds()
	require.Len(t, cmds, 2)
	assert.Contains(t, cmds[1].Args, "--fork-session", "the next start makes the fork again")
	assert.Contains(t, cmds[1].Args, "--resume-session-at=line-x")
	assert.False(t, hasFork(t, store), "the init line confirms the fork")
}

func TestForkThatAnEarlierCLIMade(t *testing.T) {
	ctx := context.Background()
	store := forkStore(t, "claude:src-sess/line-x")
	starts := claude.ReplayStderr(t,
		[]string{"Error: Session ID " + cliSessionS1 + " is already in use."},
		"testdata/taken_session.trace",
		"testdata/text.trace",
	)

	a, err := claude.Durable(ctx, agent.Config{SessionID: "s1", Store: store})
	require.NoError(t, err)
	defer closeAgent(t, a)
	_, _, err = run(ctx, a, "Say hello")
	require.NoError(t, err, "the agent resumes the fork that the earlier CLI made")
	assert.False(t, hasFork(t, store))

	cmds := starts.Cmds()
	require.Len(t, cmds, 2)
	assert.Contains(t, cmds[0].Args, "--fork-session")
	assert.Contains(t, cmds[1].Args, "--resume="+cliSessionS1)
	assert.NotContains(t, cmds[1].Args, "--fork-session")
}
