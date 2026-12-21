package agent

import (
	"encoding/json"
	"maps"
	"slices"
	"time"

	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/session"
)

// Seen is what the model of a session has read: the sections of the
// system prompt, the people who wrote input, and the tagged items of
// context. A hook reads it from [State.Seen] to add an item only when
// the model does not have its current content.
//
// Generation counts the compactions of the session. A compaction can
// replace the entry of an item with a summary, so an item or a person
// from an earlier generation can be gone from the view.
type Seen struct {
	Generation int
	// Sections are the sections of the system prompt, by name.
	Sections map[string]ai.Section
	// Users are the people of the session, by the ID of their actor.
	Users map[string]SeenActor
	// Items are the tagged items of context, by key.
	Items map[string]SeenItem
}

// SeenActor is one person of a [Seen].
type SeenActor struct {
	// Actor is the actor of the last entry of the person.
	Actor session.Actor `json:"actor"`
	// FirstSeen and LastSeen are the times of the first and the last
	// entry of the person.
	FirstSeen time.Time `json:"first_seen,omitzero"`
	LastSeen  time.Time `json:"last_seen,omitzero"`
	// Generation is the generation of the last entry of the person.
	Generation int `json:"generation,omitempty"`
}

// SeenItem is one tagged item of a [Seen].
type SeenItem struct {
	// Hash is the hash of the content of the last entry of the item.
	Hash string `json:"hash"`
	// Generation is the generation of the last entry of the item.
	Generation int `json:"generation,omitempty"`
	// UpdatedAt is the time of the last entry of the item.
	UpdatedAt time.Time `json:"updated_at,omitzero"`
}

// HasUser reports if the person with id wrote an entry of the session.
func (s Seen) HasUser(id string) bool {
	_, ok := s.Users[id]
	return ok
}

// Section returns the section of the system prompt with name.
func (s Seen) Section(name string) (ai.Section, bool) {
	sec, ok := s.Sections[name]
	return sec, ok
}

// Needs reports if the model must read the item with key and hash
// again: the session has no entry of the item, a compaction came after
// its last entry, or its last entry has another hash.
func (s Seen) Needs(key, hash string) bool {
	item, ok := s.Items[key]
	if !ok {
		return true
	}
	compacted := item.Generation < s.Generation
	return compacted || item.Hash != hash
}

// seen is the [Seen] that a [State] keeps. The sections keep their
// order, so [State.Sections] needs no fold of the messages. Each change
// replaces a slice or a map and never changes it in place, because a
// copy of the state shares them.
type seen struct {
	generation int
	sections   []ai.Section
	users      map[string]SeenActor
	items      map[string]SeenItem
}

// entry changes s by one entry of the log. A custom entry changes
// only the generation.
func (s *seen) entry(e session.Entry) {
	if e.Kind != "" {
		if compacts(e) {
			s.generation++
		}
		return
	}
	s.message(e.Message, e.Actor, e.Tag, e.Ephemeral, e.CreatedAt)
}

// compacts reports if e is a compaction entry that decodes and has
// edits.
func compacts(e session.Entry) bool {
	if e.Kind != session.KindCompaction {
		return false
	}
	var c session.Compaction
	if err := json.Unmarshal(e.Data, &c); err != nil {
		return false
	}
	return len(c.Edits) > 0
}

// message changes s by one message. A system message changes the
// sections. A message that is not ephemeral records its person and its
// item. An ephemeral message is gone at the end of the run, so it
// records neither.
func (s *seen) message(m ai.Message, actor session.Actor, tag session.Tag, ephemeral bool, at time.Time) {
	if m.Role == ai.RoleSystem {
		s.sections = foldSections(s.sections, m)
	}
	if ephemeral {
		return
	}
	isUser := actor.Kind == session.ActorUser && actor.ID != ""
	if isUser {
		s.user(actor, at)
	}
	if tag.Key != "" {
		s.items = maps.Clone(s.items)
		if s.items == nil {
			s.items = map[string]SeenItem{}
		}
		s.items[tag.Key] = SeenItem{
			Hash:       tag.Hash,
			Generation: s.generation,
			UpdatedAt:  at,
		}
	}
}

// user records an entry of actor at the time at.
func (s *seen) user(actor session.Actor, at time.Time) {
	u, ok := s.users[actor.ID]
	if !ok {
		u.FirstSeen = at
	}
	u.Actor = actor
	u.LastSeen = at
	u.Generation = s.generation

	s.users = maps.Clone(s.users)
	if s.users == nil {
		s.users = map[string]SeenActor{}
	}
	s.users[actor.ID] = u
}

// foldSections returns shown after the system message m: each
// [ai.Section] sets its name in place or adds it at the end, and each
// [ai.SectionRemoved] removes its name. It returns a new slice if m
// changes a section.
func foldSections(shown []ai.Section, m ai.Message) []ai.Section {
	out := shown
	cloned := false
	clone := func() {
		if !cloned {
			out = slices.Clone(out)
			cloned = true
		}
	}
	for _, c := range m.Content {
		switch v := c.(type) {
		case ai.Section:
			clone()
			i := slices.IndexFunc(out, func(s ai.Section) bool { return s.Name == v.Name })
			if i >= 0 {
				out[i] = v
			} else {
				out = append(out, v)
			}
		case ai.SectionRemoved:
			clone()
			out = slices.DeleteFunc(out, func(s ai.Section) bool { return s.Name == v.Name })
		}
	}
	return out
}

// public returns s as a [Seen] that the caller can change.
func (s seen) public() Seen {
	out := Seen{
		Generation: s.generation,
		Sections:   make(map[string]ai.Section, len(s.sections)),
		Users:      maps.Clone(s.users),
		Items:      maps.Clone(s.items),
	}
	for _, sec := range s.sections {
		out.Sections[sec.Name] = sec
	}
	if out.Users == nil {
		out.Users = map[string]SeenActor{}
	}
	if out.Items == nil {
		out.Items = map[string]SeenItem{}
	}
	return out
}
