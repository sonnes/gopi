package host_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/host"
	"github.com/sonnes/gopi/pkg/session"
)

// forkEntries returns the log of a source session: a question, a
// reply with a Ref, and a person message with no Ref.
func forkEntries() []session.Entry {
	at := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	q := session.Text("Draft the post", session.By(session.User("ravi", "Ravi")))
	q.ID, q.CreatedAt = "e1", at
	a := session.NewEntry(reply("Here is a draft"))
	a.ID, a.CreatedAt, a.Ref = "e2", at, "claude:src-sess/line-2"
	n := session.Text("Make it short")
	n.ID, n.CreatedAt = "e3", at
	return []session.Entry{q, a, n}
}

func TestFork(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	entries := forkEntries()

	sess, err := f.h.Fork(ctx, host.Config{ID: "s2", Model: "fake/m"}, entries)
	require.NoError(t, err)

	assert.Equal(t, "s2", sess.ID)
	assert.Equal(t, host.StatusIdle, sess.Status)
	assert.Empty(t, sess.StopReason)
	assert.Zero(t, f.driver.starts(), "a fork starts no agent")

	snap, err := f.store.Load(ctx, "s2")
	require.NoError(t, err)
	assert.Equal(t, entries, snap.Entries, "the entries keep each field")
	var fork json.RawMessage
	for _, v := range snap.Values {
		if v.Namespace == "gopi.cli" && v.Key == "fork" {
			fork = v.Data
		}
	}
	assert.JSONEq(t, `{"cli":"claude","conversation":"src-sess","message":"line-2"}`, string(fork),
		"the last Ref is the point of the fork")

	_, events := f.watch(t)
	f.send(t, "s2", "Go on")
	assert.Equal(t, host.StopEndTurn, runEnd(t, events).StopReason)
	require.Len(t, f.model.calls, 1)
	texts := make([]string, 0, 4)
	for _, m := range f.model.calls[0] {
		if m.Role != ai.RoleSystem {
			texts = append(texts, m.Text())
		}
	}
	assert.Equal(t, []string{"Draft the post", "Here is a draft", "Make it short", "Go on"}, texts,
		"the harness reads the copied log")
}

func TestForkWithNoRef(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	q := session.Text("a")
	eph := session.Text("now", session.Ephemeral())

	_, err := f.h.Fork(ctx, host.Config{ID: "s2", Model: "fake/m"}, []session.Entry{q, eph})
	require.NoError(t, err)

	snap, err := f.store.Load(ctx, "s2")
	require.NoError(t, err)
	require.Len(t, snap.Entries, 1, "the log does not keep an ephemeral entry")
	assert.NotEmpty(t, snap.Entries[0].ID, "an entry with no ID gets one")
	for _, v := range snap.Values {
		assert.NotEqual(t, "fork", v.Key, "no Ref gives no fork")
	}
}

func TestForkRefusesWhatCreateRefuses(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.create(t, host.Config{ID: "s1"})

	_, err := f.h.Fork(ctx, host.Config{ID: "s1", Model: "fake/m"}, forkEntries())
	require.ErrorIs(t, err, host.ErrExists)

	_, err = f.h.Fork(ctx, host.Config{ID: "s2", Model: "fake/m", Mode: "plan"}, forkEntries())
	require.ErrorIs(t, err, host.ErrInvalid)
	_, ok := f.h.Get("s2")
	assert.False(t, ok, "a bad config makes no session")
}

// failingAppend is a store whose Append fails.
type failingAppend struct {
	*session.MemoryStore
}

func (failingAppend) Append(context.Context, string, ...session.Entry) error {
	return errors.New("disk full")
}

func TestForkDeletesTheSessionWhenTheSeedFails(t *testing.T) {
	store := failingAppend{MemoryStore: session.NewMemoryStore()}
	f := newFixture(t, host.Store(store))
	ctx := context.Background()

	_, err := f.h.Fork(ctx, host.Config{ID: "s2", Model: "fake/m"}, forkEntries())
	require.ErrorContains(t, err, "disk full")

	_, ok := f.h.Get("s2")
	assert.False(t, ok, "the host does not list the session")
	_, err = store.Load(ctx, "s2")
	require.ErrorIs(t, err, session.ErrNotFound, "the store has no half-made session")
}

func TestReadsHistory(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	ok, err := f.h.ReadsHistory(ctx, host.Config{ID: "s2", Model: "fake/m"}, forkEntries())
	require.NoError(t, err)
	assert.True(t, ok, "the agent of the fake driver reads the log")

	_, err = f.h.ReadsHistory(ctx, host.Config{ID: "s2", Model: "nope/m"}, forkEntries())
	require.Error(t, err)
	_, found := f.h.Get("s2")
	assert.False(t, found, "ReadsHistory makes no session")
}
