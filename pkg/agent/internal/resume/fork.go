package resume

import (
	"context"
	"strings"

	"github.com/sonnes/gopi/pkg/session"
)

// Point is one message in the conversation of a CLI.
type Point struct {
	// CLI names the CLI, such as "claude" or "codex".
	CLI string `json:"cli"`
	// Conversation is the ID of the conversation, such as the session
	// of Claude Code or the thread of Codex.
	Conversation string `json:"conversation"`
	// Message is the ID of the message in the conversation, such as the
	// uuid of a line of Claude Code or the ID of a turn of Codex.
	Message string `json:"message"`
}

// Ref returns p as the text of a [session.Entry.Ref]:
// "<cli>:<conversation>/<message>". If a part of p is empty, Ref
// returns "".
func (p Point) Ref() string {
	if p.CLI == "" || p.Conversation == "" || p.Message == "" {
		return ""
	}
	return p.CLI + ":" + p.Conversation + "/" + p.Message
}

// Parse returns the point of the text of a [session.Entry.Ref]. It
// reports false for a ref that does not have the three parts.
func Parse(ref string) (Point, bool) {
	cli, rest, ok := strings.Cut(ref, ":")
	if !ok {
		return Point{}, false
	}
	conversation, message, ok := strings.Cut(rest, "/")
	p := Point{
		CLI:          cli,
		Conversation: conversation,
		Message:      message,
	}
	if !ok || p.Ref() == "" {
		return Point{}, false
	}
	return p, true
}

// fork is the address of the pending fork of a session.
var fork = session.Value[Point]{
	Namespace: namespace,
	Key:       "fork",
}

// SetFork stores the point of the last entry of entries with a Ref as
// the pending fork of the session. The first start of the CLI of the
// point forks its conversation at the message. The agent clears the
// value when the CLI reports the new conversation, so a CLI that exits
// before it leaves the fork for the next start. If
// no entry has a Ref that parses, SetFork stores nothing.
func SetFork(ctx context.Context, w session.Writer, entries []session.Entry) error {
	p, ok := Last(entries)
	if !ok {
		return nil
	}
	return fork.Set(ctx, w, p)
}

// Last returns the point of the last entry of entries with a Ref that
// parses. It reports false if no entry has one.
func Last(entries []session.Entry) (Point, bool) {
	for i := len(entries) - 1; i >= 0; i-- {
		p, ok := Parse(entries[i].Ref)
		if ok {
			return p, true
		}
	}
	return Point{}, false
}

// Fork returns the pending fork of the CLI named cli. It reports false
// if the session has no pending fork, or if the fork is of another CLI.
func Fork(r session.Reader, cli string) (Point, bool, error) {
	p, ok, err := fork.Get(r)
	if err != nil || !ok || p.CLI != cli {
		return Point{}, false, err
	}
	return p, true, nil
}

// ClearFork removes the pending fork. The write ignores the cancel of
// ctx, as in [ID.Save].
func ClearFork(ctx context.Context, w session.Writer) error {
	return fork.Delete(context.WithoutCancel(ctx), w)
}
