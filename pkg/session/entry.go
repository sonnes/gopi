package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/sonnes/gopi/pkg/ai"
)

// Entry is one item of the log: one message and who wrote it, or one
// custom entry. An Entry round-trips through JSON, so a store keeps it
// without a schema.
//
// The log sets ID and CreatedAt on [Log.Append]. The caller sets Actor,
// Tag, and Ephemeral. They live here and not on [ai.Message] because a
// provider never reads them. They are facts about the application and
// the store.
type Entry struct {
	// ID identifies the entry in its session.
	ID string `json:"id"`
	// CreatedAt is the time of the append.
	CreatedAt time.Time `json:"created_at"`

	// Actor is who wrote the entry: a person, an agent, or a part of the
	// system that adds context. The zero Actor means unknown.
	Actor Actor `json:"actor,omitzero"`
	// Tag names the item of context that the entry carries, with the
	// hash of its content. The zero Tag means that the entry carries no
	// tagged item.
	Tag Tag `json:"tag,omitzero"`
	// Ephemeral marks context that is true only now, such as a reminder
	// built from live state. The model reads it in this run. The store
	// skips it, so the next run does not read it.
	Ephemeral bool `json:"ephemeral,omitempty"`

	// Ref is the ID of the message in the conversation of an agent CLI,
	// as "<cli>:<conversation>/<message>", such as
	// "claude:<session>/<line uuid>" or "codex:<thread>/<turn>". Empty
	// means none. A fork of the log cuts the conversation of the CLI at
	// the last Ref that it copies.
	Ref string `json:"ref,omitempty"`

	// Kind names a custom entry, such as "compaction". Empty means a
	// message entry. The kind "gopi" and every kind that starts with
	// "gopi." are reserved for this module.
	Kind string `json:"kind,omitempty"`

	// Message is the message of a message entry. A custom entry has
	// none.
	Message ai.Message `json:"message,omitzero"`

	// Data is the content of a custom entry. The model never reads it.
	Data json.RawMessage `json:"data,omitempty"`
}

// Custom returns a custom entry of kind with data encoded as JSON. The
// log stores a custom entry in its place among the messages, and
// [Log.Messages] skips it. Use one for a fact that the application
// reads back in order, such as the summary of a compaction. If kind is
// empty, or data does not encode, Custom returns an error.
func Custom(kind string, data any, opts ...Option) (Entry, error) {
	if kind == "" {
		return Entry{}, errors.New("session: custom entry kind is required")
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return Entry{}, fmt.Errorf("session: encode custom entry %q: %w", kind, err)
	}
	e := Entry{
		Kind: kind,
		Data: raw,
	}
	for _, opt := range opts {
		opt(&e)
	}
	return e, nil
}

// Option sets a field of a new [Entry]. [Text] and [NewEntry] take
// options.
type Option func(*Entry)

// By sets the actor of the entry.
func By(a Actor) Option {
	return func(e *Entry) { e.Actor = a }
}

// WithTag sets the tag of the entry: the key of the item of context
// that it carries, and the hash of the content of the item.
func WithTag(key, hash string) Option {
	return func(e *Entry) {
		e.Tag = Tag{
			Key:  key,
			Hash: hash,
		}
	}
}

// ID sets the ID of the entry. The log keeps a non-empty ID, so a caller
// that knows the ID before the append, such as a client that shows the
// message at once, shares it with the log.
func ID(id string) Option {
	return func(e *Entry) { e.ID = id }
}

// Ephemeral marks the entry as context that the store skips.
func Ephemeral() Option {
	return func(e *Entry) { e.Ephemeral = true }
}

// NewEntry returns an entry for m with opts applied. The log sets
// CreatedAt on append, and the ID if the entry has none.
func NewEntry(m ai.Message, opts ...Option) Entry {
	e := Entry{Message: m}
	for _, opt := range opts {
		opt(&e)
	}
	return e
}

// Text returns an entry with one user text message.
func Text(s string, opts ...Option) Entry {
	return NewEntry(ai.UserMessage(s), opts...)
}
