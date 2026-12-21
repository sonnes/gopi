package session_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/session"
)

func TestText(t *testing.T) {
	e := session.Text("hi")

	assert.Equal(t, ai.RoleUser, e.Message.Role)
	assert.Equal(t, "hi", e.Message.Text())
	assert.Zero(t, e.Actor)
	assert.Zero(t, e.Tag)
	assert.False(t, e.Ephemeral)
	assert.Empty(t, e.ID, "the log assigns the ID")
}

func TestEntryOptions(t *testing.T) {
	tests := []struct {
		name      string
		opts      []session.Option
		actor     session.Actor
		tag       session.Tag
		ephemeral bool
	}{
		{
			name:  "actor",
			opts:  []session.Option{session.By(session.User("user-42", "Ravi"))},
			actor: session.User("user-42", "Ravi"),
		},
		{
			name: "tag",
			opts: []session.Option{session.WithTag("memory/user", "h1")},
			tag: session.Tag{
				Key:  "memory/user",
				Hash: "h1",
			},
		},
		{
			name:      "ephemeral",
			opts:      []session.Option{session.Ephemeral()},
			ephemeral: true,
		},
		{
			name:      "combined",
			opts:      []session.Option{session.By(session.SystemActor("harness")), session.Ephemeral()},
			actor:     session.SystemActor("harness"),
			ephemeral: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := session.Text("x", tt.opts...)
			assert.Equal(t, tt.actor, e.Actor)
			assert.Equal(t, tt.tag, e.Tag)
			assert.Equal(t, tt.ephemeral, e.Ephemeral)
		})
	}
}

func TestNewEntry(t *testing.T) {
	m := ai.AssistantMessage(ai.Text{Text: "ok"})
	e := session.NewEntry(m, session.By(session.AgentActor("bot", "Bot")))

	assert.Equal(t, m, e.Message)
	assert.Equal(t, session.AgentActor("bot", "Bot"), e.Actor)
}

func TestActors(t *testing.T) {
	tests := []struct {
		name  string
		actor session.Actor
		want  session.Actor
	}{
		{
			name:  "user",
			actor: session.User("u1", "Ravi"),
			want: session.Actor{
				ID:   "u1",
				Kind: session.ActorUser,
				Name: "Ravi",
			},
		},
		{
			name:  "agent",
			actor: session.AgentActor("reviewer", "Reviewer"),
			want: session.Actor{
				ID:   "reviewer",
				Kind: session.ActorAgent,
				Name: "Reviewer",
			},
		},
		{
			name:  "system",
			actor: session.SystemActor("harness"),
			want: session.Actor{
				ID:   "harness",
				Kind: session.ActorSystem,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.actor)
		})
	}
}

func TestEntryJSON(t *testing.T) {
	actor := session.User("user-42", "Ravi")
	actor.Meta = map[string]string{"team": "core"}
	e := session.Text(
		"hi",
		session.By(actor),
		session.WithTag("memory/user", "h1"),
		session.Ephemeral(),
	)
	e.ID = "e1"

	data, err := json.Marshal(e)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"actor":{"id":"user-42","kind":"user","name":"Ravi","meta":{"team":"core"}}`)
	assert.Contains(t, string(data), `"tag":{"key":"memory/user","hash":"h1"}`)

	var got session.Entry
	require.NoError(t, json.Unmarshal(data, &got))
	assert.Equal(t, "e1", got.ID)
	assert.Equal(t, actor, got.Actor)
	assert.Equal(t, session.Tag{Key: "memory/user", Hash: "h1"}, got.Tag)
	assert.True(t, got.Ephemeral)
	assert.Equal(t, "hi", got.Message.Text())
}

func TestEntryJSONOmitsZeroActorAndTag(t *testing.T) {
	data, err := json.Marshal(session.Text("hi"))
	require.NoError(t, err)

	assert.NotContains(t, string(data), `"actor"`)
	assert.NotContains(t, string(data), `"tag"`)
}

func TestCustom(t *testing.T) {
	type summary struct {
		Text string `json:"text"`
	}

	e, err := session.Custom(
		"compaction",
		summary{Text: "short"},
		session.By(session.SystemActor("compactor")),
	)
	require.NoError(t, err)

	assert.Equal(t, "compaction", e.Kind)
	assert.JSONEq(t, `{"text":"short"}`, string(e.Data))
	assert.Equal(t, session.SystemActor("compactor"), e.Actor)
	assert.Zero(t, e.Message, "the model never reads a custom entry")

	data, err := json.Marshal(e)
	require.NoError(t, err)
	assert.NotContains(t, string(data), `"message"`)

	var got session.Entry
	require.NoError(t, json.Unmarshal(data, &got))
	assert.Equal(t, e.Kind, got.Kind)
	assert.JSONEq(t, string(e.Data), string(got.Data))
}

func TestCustomErrors(t *testing.T) {
	tests := []struct {
		name string
		kind string
		data any
	}{
		{
			name: "empty kind",
			kind: "",
			data: 1,
		},
		{
			name: "data that does not encode",
			kind: "x",
			data: make(chan int),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := session.Custom(tt.kind, tt.data)
			assert.Error(t, err)
		})
	}
}

func TestIDOption(t *testing.T) {
	e := session.Text("hi", session.ID("e1"))
	assert.Equal(t, "e1", e.ID)

	stored, err := session.New().Append(context.Background(), e)
	require.NoError(t, err)
	assert.Equal(t, "e1", stored[0].ID, "the log keeps a caller ID")
}
