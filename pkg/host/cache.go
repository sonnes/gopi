package host

import (
	"cmp"
	"time"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
)

// lastCall is the last model call of a run, as the agent events show it.
type lastCall struct {
	// ok is true if the run made a model call.
	ok bool
	// at is the start of the call.
	at    time.Time
	usage ai.Usage
	// after is the size of the view after a compaction that the call
	// made, or 0.
	after int
}

// callTracker keeps the last model call of a run from its agent events.
type callTracker struct {
	// startedAt is the start of the call that runs, or zero.
	startedAt time.Time
	last      lastCall
}

// track reads one agent event of the run. An assistant message is one
// model call, and a compaction is the call of its strategy.
func (c *callTracker) track(ev agent.Event) {
	switch e := ev.(type) {
	case agent.EventMessageStart:
		if e.Message.Role == ai.RoleAssistant {
			c.startedAt = now()
		}
	case agent.EventCompactionStart:
		c.startedAt = now()
	case agent.EventMessageEnd:
		if e.Message.Role == ai.RoleAssistant && contextOf(e.Message.Usage) > 0 {
			c.end(e.Message.Usage, 0)
		}
	case agent.EventCompaction:
		if e.Error == "" {
			c.end(e.Compaction.Usage, e.Compaction.After)
		}
	}
}

// end keeps the call that ends with usage u. after is the size of the
// view after a compaction, or 0.
func (c *callTracker) end(u ai.Usage, after int) {
	c.last = lastCall{
		ok:    true,
		at:    cmp.Or(c.startedAt, now()),
		usage: u,
		after: after,
	}
	c.startedAt = time.Time{}
}

// contextOf returns the size of the context of a call with usage u.
func contextOf(u ai.Usage) int {
	return u.Input + u.CacheRead + u.CacheWrite
}

// cacheOf returns the cache of a session with the cache old after the
// call last. A run with no call keeps old.
func cacheOf(old Cache, last lastCall) Cache {
	if !last.ok {
		return old
	}
	c := Cache{
		TTL:           old.TTL,
		ContextTokens: cmp.Or(last.after, contextOf(last.usage)),
	}
	switch {
	case last.usage.CacheWriteLong > 0:
		c.TTL = agent.CacheTTLLong
	case last.usage.CacheWrite > 0:
		c.TTL = agent.CacheTTLShort
	}
	if c.TTL > 0 {
		c.WarmUntil = last.at.Add(c.TTL)
	}
	return c
}
