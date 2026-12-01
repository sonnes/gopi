package resume_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent/internal/resume"
	"github.com/sonnes/gopi/pkg/session"
)

func TestParse(t *testing.T) {
	tests := []struct {
		ref  string
		want resume.Point
		ok   bool
	}{
		{ref: "claude:sess-1/line-1", want: resume.Point{CLI: "claude", Conversation: "sess-1", Message: "line-1"}, ok: true},
		{ref: "codex:019a/turn/7", want: resume.Point{CLI: "codex", Conversation: "019a", Message: "turn/7"}, ok: true},
		{ref: ""},
		{ref: "claude"},
		{ref: "claude:sess-1"},
		{ref: "claude:sess-1/"},
		{ref: ":sess-1/line-1"},
	}
	for _, tt := range tests {
		t.Run(tt.ref, func(t *testing.T) {
			got, ok := resume.Parse(tt.ref)
			assert.Equal(t, tt.ok, ok)
			assert.Equal(t, tt.want, got)
			if ok {
				assert.Equal(t, tt.ref, got.Ref(), "Ref gives the text back")
			}
		})
	}
}

func TestSetForkTakesTheLastRef(t *testing.T) {
	ctx := context.Background()
	log := session.New()
	entries := []session.Entry{
		{Ref: "claude:s/a"},
		{Ref: "claude:s/b"},
		{},
	}
	require.NoError(t, resume.SetFork(ctx, log, entries))

	p, ok, err := resume.Fork(log, "claude")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, resume.Point{CLI: "claude", Conversation: "s", Message: "b"}, p)

	_, ok, err = resume.Fork(log, "codex")
	require.NoError(t, err)
	assert.False(t, ok, "the fork of another CLI is not a fork of codex")

	require.NoError(t, resume.ClearFork(ctx, log))
	_, ok, err = resume.Fork(log, "claude")
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestSetForkWithNoRef(t *testing.T) {
	ctx := context.Background()
	log := session.New()
	require.NoError(t, resume.SetFork(ctx, log, []session.Entry{{}, {Ref: "bad"}}))

	_, ok, err := resume.Fork(log, "claude")
	require.NoError(t, err)
	assert.False(t, ok)
}
