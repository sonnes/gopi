package agent_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/session"
)

var (
	ravi  = session.User("ravi", "Ravi")
	priya = session.User("priya", "Priya")
)

// systemMessage returns a system message with blocks.
func systemMessage(blocks ...ai.Content) ai.Message {
	return ai.Message{
		Role:    ai.RoleSystem,
		Content: blocks,
	}
}

// compactionEntry returns a compaction entry that replaces first to
// last with a summary.
func compactionEntry(t *testing.T, first, last string) session.Entry {
	t.Helper()
	e, err := session.Custom(session.KindCompaction, session.Compaction{
		Edits: []session.Edit{{
			First:    first,
			Last:     last,
			Messages: []ai.Message{ai.UserMessage("summary")},
		}},
	})
	require.NoError(t, err)
	return e
}

// seenLog returns a log with sections, two people, a tagged item, and
// a compaction after the tagged item, and the stored entries.
func seenLog(t *testing.T) (*session.Log, []session.Entry) {
	t.Helper()
	ctx := t.Context()
	log := session.New()
	var stored []session.Entry
	add := func(e session.Entry) {
		out, err := log.Append(ctx, e)
		require.NoError(t, err)
		stored = append(stored, out...)
	}
	add(session.NewEntry(systemMessage(
		ai.Section{Name: "base", Text: "Be brief."},
		ai.Section{Name: "rules", Text: "No lists."},
	)))
	add(session.Text("hi", session.By(ravi)))
	add(session.Text("user scope", session.WithTag("memory/user/ravi", "h1")))
	add(session.Text("hello", session.By(priya)))
	add(compactionEntry(t, stored[1].ID, stored[2].ID))
	add(session.NewEntry(systemMessage(
		ai.SectionRemoved{Name: "rules"},
		ai.Section{Name: "base", Text: "Be very brief."},
	)))
	add(session.Text("again", session.By(ravi)))
	add(session.Text("now", session.By(ravi), session.Ephemeral()))
	return log, stored
}

func TestNewStateSeen(t *testing.T) {
	log, stored := seenLog(t)

	seen := agent.NewState(log).Seen()

	assert.Equal(t, 1, seen.Generation)
	assert.Equal(t, map[string]ai.Section{
		"base": {Name: "base", Text: "Be very brief."},
	}, seen.Sections)
	assert.Equal(t, map[string]agent.SeenActor{
		"ravi": {
			Actor:      ravi,
			FirstSeen:  stored[1].CreatedAt,
			LastSeen:   stored[6].CreatedAt,
			Generation: 1,
		},
		"priya": {
			Actor:      priya,
			FirstSeen:  stored[3].CreatedAt,
			LastSeen:   stored[3].CreatedAt,
			Generation: 0,
		},
	}, seen.Users)
	assert.Equal(t, map[string]agent.SeenItem{
		"memory/user/ravi": {
			Hash:       "h1",
			Generation: 0,
			UpdatedAt:  stored[2].CreatedAt,
		},
	}, seen.Items)
	assert.True(t, seen.HasUser("ravi"))
	assert.False(t, seen.HasUser("sam"))
	base, ok := seen.Section("base")
	assert.True(t, ok)
	assert.Equal(t, "Be very brief.", base.Text)
	_, ok = seen.Section("rules")
	assert.False(t, ok)
}

func TestNewStateSkipsAFailedCompaction(t *testing.T) {
	log := session.New()
	empty, err := session.Custom(session.KindCompaction, session.Compaction{})
	require.NoError(t, err)
	_, err = log.Append(t.Context(), empty, session.Entry{Kind: session.KindCompaction, Data: json.RawMessage(`"bad"`)})
	require.NoError(t, err)

	assert.Zero(t, agent.NewState(log).Seen().Generation)
}

// The events of the entries of a log give the Seen of NewState over
// the log, so a viewer and a resumed agent agree.
func TestStateApplySeenMatchesNewState(t *testing.T) {
	log, stored := seenLog(t)

	var st agent.State
	for _, e := range stored {
		if e.Kind == session.KindCompaction {
			var c session.Compaction
			require.NoError(t, json.Unmarshal(e.Data, &c))
			st.Apply(agent.EventCompaction{Compaction: c})
			continue
		}
		st.Apply(agent.EventMessageEnd{
			Message:   e.Message,
			Ephemeral: e.Ephemeral,
			EntryID:   e.ID,
			Actor:     e.Actor,
			Tag:       e.Tag,
			CreatedAt: e.CreatedAt,
		})
	}
	st.Apply(agent.EventMessageEnd{
		Message:   ai.UserMessage("now"),
		Actor:     session.User("sam", "Sam"),
		Tag:       session.Tag{Key: "memory/user/sam", Hash: "h9"},
		Ephemeral: true,
	})

	assert.Equal(t, agent.NewState(log).Seen(), st.Seen(), "an ephemeral message is not seen")
	assert.Equal(t, []ai.Section{{Name: "base", Text: "Be very brief."}}, st.Sections())
}

func TestStateApplySkipsAFailedCompaction(t *testing.T) {
	var st agent.State
	st.Apply(agent.EventCompaction{Error: "boom"})
	st.Apply(agent.EventCompaction{})

	assert.Zero(t, st.Seen().Generation)
}

func TestSeenNeeds(t *testing.T) {
	seen := agent.Seen{
		Generation: 2,
		Items: map[string]agent.SeenItem{
			"current": {
				Hash:       "h1",
				Generation: 2,
			},
			"compacted": {
				Hash:       "h1",
				Generation: 1,
			},
		},
	}
	tests := []struct {
		name string
		key  string
		hash string
		want bool
	}{
		{
			name: "unseen",
			key:  "other",
			hash: "h1",
			want: true,
		},
		{
			name: "unchanged",
			key:  "current",
			hash: "h1",
			want: false,
		},
		{
			name: "hash changed",
			key:  "current",
			hash: "h2",
			want: true,
		},
		{
			name: "compacted away",
			key:  "compacted",
			hash: "h1",
			want: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, seen.Needs(tt.key, tt.hash))
		})
	}
}

func TestStateSeenIsACopy(t *testing.T) {
	log, _ := seenLog(t)
	st := agent.NewState(log)

	seen := st.Seen()
	seen.Users["sam"] = agent.SeenActor{}
	seen.Items["x"] = agent.SeenItem{}
	seen.Sections["x"] = ai.Section{}

	again := st.Seen()
	assert.False(t, again.HasUser("sam"))
	assert.True(t, again.Needs("x", ""))
	_, ok := again.Section("x")
	assert.False(t, ok)
}

// A clipped copy and the original apply events and read Seen at once.
// Run with -race.
func TestStateSeenCopiesAreRaceFree(t *testing.T) {
	log, _ := seenLog(t)
	st := agent.NewState(log)
	const events = 50

	apply := func(s agent.State, id string) agent.State {
		for i := range events {
			s.Apply(agent.EventMessageEnd{
				Message: ai.UserMessage("x"),
				Actor:   session.User(id, id),
				Tag: session.Tag{
					Key:  id,
					Hash: string(rune('a' + i%26)),
				},
			})
			s.Apply(agent.EventMessageEnd{Message: systemMessage(ai.Section{Name: id, Text: "x"})})
			_ = s.Seen()
			_ = s.Sections()
		}
		return s
	}

	var wg sync.WaitGroup
	copies := make([]agent.State, 4)
	for i := range copies {
		c := st.Clip()
		wg.Go(func() { copies[i] = apply(c, string(rune('a'+i))) })
	}
	wg.Go(func() { st = apply(st, "original") })
	wg.Wait()

	for i, c := range copies {
		id := string(rune('a' + i))
		assert.True(t, c.Seen().HasUser(id))
		assert.False(t, c.Seen().HasUser("original"), "a copy does not see the original")
	}
	assert.True(t, st.Seen().HasUser("original"))
	assert.False(t, st.Seen().HasUser("a"), "the original does not see a copy")
}

func TestStateSnapshotKeepsSeen(t *testing.T) {
	log, _ := seenLog(t)
	st := agent.NewState(log)

	data, err := json.Marshal(st)
	require.NoError(t, err)
	var back agent.State
	require.NoError(t, json.Unmarshal(data, &back))

	want := st.Seen()
	got := back.Seen()
	for id, u := range want.Users {
		assert.True(t, u.FirstSeen.Equal(got.Users[id].FirstSeen))
		assert.True(t, u.LastSeen.Equal(got.Users[id].LastSeen))
		u.FirstSeen, u.LastSeen = time.Time{}, time.Time{}
		want.Users[id] = u
		g := got.Users[id]
		g.FirstSeen, g.LastSeen = time.Time{}, time.Time{}
		got.Users[id] = g
	}
	for key, it := range want.Items {
		assert.True(t, it.UpdatedAt.Equal(got.Items[key].UpdatedAt))
		it.UpdatedAt = time.Time{}
		want.Items[key] = it
		g := got.Items[key]
		g.UpdatedAt = time.Time{}
		got.Items[key] = g
	}
	assert.Equal(t, want, got)
}

// The agent stamps its actor on what it writes, and each message_end of
// an entry carries the actor and the tag of the entry.
func TestActor(t *testing.T) {
	p := &script{responses: []ai.Message{
		toolCall("c1", "echo", `{"s":"x"}`),
		text("done"),
	}}
	helper := session.AgentActor("helper", "Helper")
	a := agent.New(model(p), agent.Toolset(echo), agent.Actor(helper))

	input := session.Text("hi", session.By(ravi), session.WithTag("memory/user/ravi", "h1"))
	events, _, err := collect(t, a.Run(context.Background(), input))
	require.NoError(t, err)

	var actors []string
	for _, e := range a.Log().Entries() {
		actors = append(actors, string(e.Message.Role)+":"+e.Actor.ID)
	}
	assert.Equal(t, []string{
		"system:",
		"user:ravi",
		"assistant:helper",
		"tool_result:helper",
		"assistant:helper",
	}, actors)

	var ends []agent.EventMessageEnd
	for _, e := range events {
		if end, ok := e.(agent.EventMessageEnd); ok && end.Message.Role == ai.RoleUser {
			ends = append(ends, end)
		}
	}
	require.Len(t, ends, 1)
	assert.Equal(t, ravi, ends[0].Actor)
	assert.Equal(t, session.Tag{Key: "memory/user/ravi", Hash: "h1"}, ends[0].Tag)
	assert.False(t, ends[0].CreatedAt.IsZero())

	seen := a.State().Seen()
	assert.True(t, seen.HasUser("ravi"))
	assert.False(t, seen.HasUser("helper"), "an agent is not a user")
	assert.False(t, seen.Needs("memory/user/ravi", "h1"))
}
