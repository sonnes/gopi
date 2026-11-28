package host_test

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/host"
	"github.com/sonnes/gopi/pkg/session"
)

// withUsage returns m with the usage u.
func withUsage(m ai.Message, u ai.Usage) ai.Message {
	m.Usage = u
	return m
}

// checkWarm fails t if c is not warm for ttl from about now.
func checkWarm(t *testing.T, c host.Cache, ttl time.Duration) {
	t.Helper()
	assert.Equal(t, ttl, c.TTL)
	assert.WithinDuration(t, time.Now().Add(ttl), c.WarmUntil, waitTimeout)
}

func TestCacheOfARunWithLongCacheWrites(t *testing.T) {
	f := newFixture(t)
	f.model.replies = []ai.Message{
		withUsage(callTool("c1", "echo", `{"s":"x"}`), ai.Usage{
			Input:      1_000,
			CacheWrite: 9_000,
		}),
		withUsage(reply("done"), ai.Usage{
			Input:          10,
			Output:         5,
			CacheRead:      9_000,
			CacheWrite:     1_100,
			CacheWriteLong: 1_100,
		}),
	}
	f.create(t, host.Config{ID: "s1"})
	_, events := f.watch(t)

	f.send(t, "s1", "a")
	sess := runEnd(t, events)

	checkWarm(t, sess.Cache, time.Hour)
	assert.Equal(t, 10+9_000+1_100, sess.Cache.ContextTokens, "the last call, not the sum")
	assert.False(t, sess.LastRunCompact)
}

func TestCacheOfARunWithShortCacheWrites(t *testing.T) {
	f := newFixture(t)
	f.model.replies = []ai.Message{
		withUsage(reply("done"), ai.Usage{
			Input:      10,
			CacheWrite: 1_000,
		}),
	}
	f.create(t, host.Config{ID: "s1", CacheRetention: ai.CacheLong})
	_, events := f.watch(t)

	f.send(t, "s1", "a")

	checkWarm(t, runEnd(t, events).Cache, 5*time.Minute)
}

func TestCacheOfARunWithNoCacheWrites(t *testing.T) {
	t.Run("a new session has no TTL", func(t *testing.T) {
		f := newFixture(t)
		f.create(t, host.Config{ID: "s1", CacheRetention: ai.CacheLong})
		_, events := f.watch(t)

		f.send(t, "s1", "a")
		sess := runEnd(t, events)

		assert.Zero(t, sess.Cache.TTL, "the TTL of the config is a guess")
		assert.Zero(t, sess.Cache.WarmUntil)
		assert.Equal(t, 10, sess.Cache.ContextTokens)
	})

	t.Run("a session keeps the TTL of its last write", func(t *testing.T) {
		f := newFixture(t)
		f.model.replies = []ai.Message{
			withUsage(reply("one"), ai.Usage{
				Input:          10,
				CacheWrite:     100,
				CacheWriteLong: 100,
			}),
		}
		f.create(t, host.Config{ID: "s1"})
		_, events := f.watch(t)
		f.send(t, "s1", "a")
		runEnd(t, events)

		f.send(t, "s1", "b")
		sess := runEnd(t, events)

		checkWarm(t, sess.Cache, time.Hour)
		assert.Equal(t, 10, sess.Cache.ContextTokens)
	})
}

func TestCacheRetentionReachesEachDriverStart(t *testing.T) {
	f := newFixture(t)

	f.create(t, host.Config{ID: "s1", CacheRetention: ai.CacheLong})

	assert.Equal(t, ai.CacheLong, f.lastConfig(t).CacheRetention)
}

// summaryCompactor replaces the view after the base of the prompt with
// one summary message.
type summaryCompactor struct{}

func (summaryCompactor) Limit(ai.Model) int { return 0 }

func (summaryCompactor) Compact(_ context.Context, in agent.CompactInput) (agent.CompactResult, error) {
	first := slices.IndexFunc(in.Entries, func(e session.Entry) bool {
		return e.Message.Role != ai.RoleSystem
	})
	edit := session.Edit{
		First:    in.Entries[first].ID,
		Last:     in.Entries[len(in.Entries)-1].ID,
		Messages: []ai.Message{ai.UserMessage("summary")},
	}
	return agent.CompactResult{
		Strategy: "summary",
		Edits:    []session.Edit{edit},
		Usage: ai.Usage{
			Input:      5,
			CacheRead:  1_000,
			CacheWrite: 50,
		},
	}, nil
}

// compactions returns the data of each compaction entry of the session
// id.
func (f fixture) compactions(t *testing.T, id string) []session.Compaction {
	t.Helper()
	log, err := f.h.Log(context.Background(), id)
	require.NoError(t, err)
	var out []session.Compaction
	for _, e := range log.Entries() {
		if e.Kind != session.KindCompaction {
			continue
		}
		var c session.Compaction
		require.NoError(t, json.Unmarshal(e.Data, &c))
		out = append(out, c)
	}
	return out
}

func TestCompactWithTriggerIdle(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, host.Compaction(summaryCompactor{}))
	f.create(t, host.Config{ID: "s1"})
	_, events := f.watch(t)
	f.send(t, "s1", "a")
	runEnd(t, events)

	require.NoError(t, f.h.Compact(ctx, "s1", "", host.TriggerIdle))
	sess := runEnd(t, events)

	compactions := f.compactions(t, "s1")
	require.Len(t, compactions, 1)
	assert.Equal(t, session.TriggerIdle, compactions[0].Trigger)
	assert.True(t, sess.LastRunCompact)
	checkWarm(t, sess.Cache, 5*time.Minute)
	assert.Equal(t, compactions[0].After, sess.Cache.ContextTokens, "the size after the compaction")

	f.send(t, "s1", "b")
	assert.False(t, runEnd(t, events).LastRunCompact)
}

func TestCompactWithNoTriggerStoresNone(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, host.Compaction(summaryCompactor{}))
	f.create(t, host.Config{ID: "s1"})
	_, events := f.watch(t)
	f.send(t, "s1", "a")
	runEnd(t, events)

	require.NoError(t, f.h.Compact(ctx, "s1", ""))
	sess := runEnd(t, events)

	compactions := f.compactions(t, "s1")
	require.Len(t, compactions, 1)
	assert.Empty(t, compactions[0].Trigger)
	assert.True(t, sess.LastRunCompact)
}

func TestCacheSurvivesARestart(t *testing.T) {
	f := newFixture(t, host.Compaction(summaryCompactor{}))
	f.model.replies = []ai.Message{
		withUsage(reply("done"), ai.Usage{
			Input:          10,
			CacheWrite:     100,
			CacheWriteLong: 100,
		}),
	}
	f.create(t, host.Config{ID: "s1"})
	_, events := f.watch(t)
	f.send(t, "s1", "a")
	runEnd(t, events)
	require.NoError(t, f.h.Compact(context.Background(), "s1", "", host.TriggerIdle))
	before := runEnd(t, events)
	require.NotZero(t, before.Cache.TTL)

	f = f.restart(t)

	got, ok := f.h.Get("s1")
	require.True(t, ok)
	assert.Equal(t, before.Cache, got.Cache)
	assert.True(t, got.LastRunCompact)
}
