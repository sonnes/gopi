package agent

import (
	"context"

	"github.com/sonnes/gopi/pkg/agent/internal/resume"
	"github.com/sonnes/gopi/pkg/session"
)

// SetFork marks the session of w as a fork of the conversation of a CLI.
// The point of the fork is the last entry of entries with a
// [session.Entry.Ref]. The first start of the CLI agent of that CLI
// forks its conversation at that message, and does not start a new
// one. The harness ignores the mark and reads the log. The agent of
// another CLI ignores the mark and starts a new conversation with no
// history, because a CLI agent never reads the log. The caller must
// give that agent the history. If no entry has a Ref, SetFork does
// nothing.
//
// A fork that the CLI cannot make, such as of a deleted conversation,
// fails the run with [ErrNoConversation], as a lost conversation does.
func SetFork(ctx context.Context, w session.Writer, entries []session.Entry) error {
	return resume.SetFork(ctx, w, entries)
}

// CLIDriver is a [Driver] whose agent runs a CLI. The CLI keeps the
// conversation, and the agent never reads the log.
type CLIDriver interface {
	Driver
	// CLI names the CLI as the [session.Entry.Ref] of its entries does,
	// such as "claude" or "codex".
	CLI() string
}

// ReadsHistory reports whether an agent of d that starts on a log of
// entries has their history. The harness reads the log. An agent of a
// [CLIDriver] has the history only if the last entry with a Ref names
// its CLI, because it then forks the conversation of the CLI, as
// [SetFork] says. Otherwise the CLI starts a new conversation with no
// history, and the caller must give it the history.
func ReadsHistory(d Driver, entries []session.Entry) bool {
	cli, isCLI := d.(CLIDriver)
	if !isCLI {
		return true
	}
	p, ok := resume.Last(entries)
	return ok && p.CLI == cli.CLI()
}
