package cliagent

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/internal/resolve"
)

// SkillTTL is how long a [SkillCache] keeps a list. A file watcher
// would cost more than a CLI start, and each start of a CLI for a
// session makes the list new.
const SkillTTL = 5 * time.Minute

// MergeSkills returns the skills of set, then each skill of cli that
// set does not name, with the scope scope. A skill of set keeps its
// scope. A name that cli gives twice is in the list one time.
func MergeSkills(set def.Set, cli []agent.Skill, scope string) []agent.Skill {
	out := resolve.Skills(set)
	seen := make(map[string]bool, len(out)+len(cli))
	for _, s := range out {
		seen[s.Name] = true
	}
	for _, s := range cli {
		if seen[s.Name] {
			continue
		}
		seen[s.Name] = true
		s.Scope = scope
		out = append(out, s)
	}
	return out
}

// Slash reports whether text calls a skill of skills, as
// [def.Set.Slash] reads it, and returns the name and the text after
// the name.
func Slash(skills []agent.Skill, text string) (name, rest string, ok bool) {
	set := def.Set{Skills: make([]def.Skill, len(skills))}
	for i, s := range skills {
		set.Skills[i] = def.Skill{Name: s.Name}
	}
	return set.Slash(text)
}

// SkillKey names the skill list of a start of a CLI. Two starts with
// the same key load the same skills.
type SkillKey struct {
	dir     string
	defs    string
	addDirs string
}

// NewSkillKey returns the key of a CLI that runs in dir, with defs, the
// name of the folder of its definitions from [defsdir.Name], and
// addDirs, the other folders that the CLI reads skills from.
func NewSkillKey(dir, defs string, addDirs []string) SkillKey {
	return SkillKey{
		dir:     dir,
		defs:    defs,
		addDirs: strings.Join(addDirs, "\x00"),
	}
}

// SkillCache keeps the skill list of each [SkillKey] for [SkillTTL]. A
// driver of a CLI keeps one cache for all its sessions. It is safe for
// concurrent use. The zero value is empty and ready. A nil cache keeps
// no list: [SkillCache.Get] lists each time, and [SkillCache.Put] does
// nothing. An agent that no driver made has a nil cache.
type SkillCache struct {
	mu      sync.Mutex
	entries map[SkillKey]skillEntry
	// calls holds each list that is in progress.
	calls map[SkillKey]*skillCall
}

type skillEntry struct {
	skills []agent.Skill
	until  time.Time
}

// skillCall is a list in progress. done closes when the list ends.
type skillCall struct {
	done   chan struct{}
	skills []agent.Skill
	err    error
}

// Get returns the list of key if the cache has one that is not older
// than [SkillTTL]. Otherwise it calls list, and keeps the result if
// list does not fail. If a list of key is in progress, Get waits for it
// and does not call list. A wait ends early when ctx ends.
func (c *SkillCache) Get(ctx context.Context, key SkillKey, list func() ([]agent.Skill, error)) ([]agent.Skill, error) {
	if c == nil {
		return list()
	}
	c.mu.Lock()
	if e, ok := c.entries[key]; ok && time.Now().Before(e.until) {
		c.mu.Unlock()
		return slices.Clone(e.skills), nil
	}
	if call, ok := c.calls[key]; ok {
		c.mu.Unlock()
		select {
		case <-call.done:
			return slices.Clone(call.skills), call.err
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	call := &skillCall{done: make(chan struct{})}
	if c.calls == nil {
		c.calls = make(map[SkillKey]*skillCall)
	}
	c.calls[key] = call
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		delete(c.calls, key)
		if call.err == nil {
			c.put(key, call.skills)
		}
		c.mu.Unlock()
		close(call.done)
	}()
	call.err = errNoList
	call.skills, call.err = list()
	return slices.Clone(call.skills), call.err
}

// errNoList is the error of a waiter if list panics.
var errNoList = errors.New("cliagent: the skill list did not end")

// Put keeps skills as the list of key.
func (c *SkillCache) Put(key SkillKey, skills []agent.Skill) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.put(key, skills)
}

// put keeps skills as the list of key, and drops each list that is
// older than [SkillTTL], so the cache does not grow. The caller holds
// c.mu.
func (c *SkillCache) put(key SkillKey, skills []agent.Skill) {
	now := time.Now()
	if c.entries == nil {
		c.entries = make(map[SkillKey]skillEntry)
	}
	for k, e := range c.entries {
		if now.After(e.until) {
			delete(c.entries, k)
		}
	}
	c.entries[key] = skillEntry{
		skills: slices.Clone(skills),
		until:  now.Add(SkillTTL),
	}
}
