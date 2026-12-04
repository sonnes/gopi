package agy

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/session"
)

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
		entries []session.Entry
		want    bool
	}{
		{name: "agy forks a session", entries: withRef("agy:s/1"), want: true},
		{name: "a ref of another CLI", entries: withRef("codex:t/1"), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, agent.ReadsHistory(Driver(), tt.entries))
		})
	}
}
