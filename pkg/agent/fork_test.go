package agent_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/claude"
	"github.com/sonnes/gopi/pkg/agent/codex"
	"github.com/sonnes/gopi/pkg/session"
)

// logDriver is a driver whose agent reads the log, as the harness does.
type logDriver struct{}

func (logDriver) Start(context.Context, agent.Config) (agent.Runner, error) {
	return nil, nil
}

func TestReadsHistory(t *testing.T) {
	withRef := func(refs ...string) []session.Entry {
		var out []session.Entry
		for _, ref := range refs {
			e := session.Text("a")
			e.Ref = ref
			out = append(out, e)
		}
		return out
	}

	tests := []struct {
		name    string
		driver  agent.Driver
		entries []session.Entry
		want    bool
	}{
		{name: "the harness reads the log", driver: logDriver{}, entries: withRef(""), want: true},
		{name: "a CLI forks at a ref of its CLI", driver: claude.Driver(), entries: withRef("claude:s/l"), want: true},
		{name: "a CLI with no ref", driver: claude.Driver(), entries: withRef("", ""), want: false},
		{name: "a CLI with a ref of another CLI", driver: codex.Driver(), entries: withRef("claude:s/l"), want: false},
		{name: "the last ref is the point", driver: claude.Driver(), entries: withRef("claude:s/l", "codex:t/1"), want: false},
		{name: "codex forks at a turn", driver: codex.Driver(), entries: withRef("codex:t/1", ""), want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, agent.ReadsHistory(tt.driver, tt.entries))
		})
	}
}
