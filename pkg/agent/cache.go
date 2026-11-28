package agent

import (
	"time"

	"github.com/sonnes/gopi/pkg/ai"
)

// The times that a provider keeps the prompt cache after a call. A call
// that reads the cache starts the time again.
const (
	// CacheTTLShort is the time of the default cache of Anthropic. OpenAI
	// keeps its cache for 5 minutes or more, so this time is never late
	// for OpenAI.
	CacheTTLShort = 5 * time.Minute
	// CacheTTLLong is the time of the 1-hour cache of Anthropic.
	CacheTTLLong = time.Hour
)

// CacheRetention sets how long the provider keeps the prompt cache of
// every model call. See [ai.CacheRetention]. Without CacheRetention, the
// provider uses [ai.CacheShort].
func CacheRetention(r ai.Retention) Option {
	return func(a *Agent) { a.cfg.callOpts = ai.JoinOptions(a.cfg.callOpts, ai.CacheRetention(r)) }
}
