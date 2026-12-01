package host

import (
	"context"
	"fmt"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/session"
)

// Fork makes the session of config with entries as the start of its
// log, and keeps config in it, as [Host.Create] does. Fork starts no
// agent. The session is idle, and [Host.Send] starts its agent with the
// next message.
//
// The entries keep their fields, such as the ID, the time, the author,
// and the [session.Entry.Ref]. An entry with no ID gets one. The log
// does not keep an ephemeral entry. Take the entries from the log of
// another session to fork that session.
//
// The last entry with a Ref is the point of the fork. If the model of
// config is of the same CLI as the Ref, the first start of the agent
// forks the conversation of the CLI at that message, so the CLI reads
// the history and its cache. A harness agent reads the log. The agent
// of another CLI ignores the fork and starts a new conversation with no
// history, because a CLI agent never reads the log. The caller must
// then give that agent the history, for example in a handoff. If the
// CLI cannot fork the conversation, the run fails with
// [agent.ErrNoConversation], and the session stops with [StopLost].
//
// Fork returns the errors of [Host.Create]. If a write to the store
// fails, Fork removes the session from the store.
func (h *Host) Fork(ctx context.Context, config Config, entries []session.Entry) (Session, error) {
	config, err := h.prepare(config)
	if err != nil {
		return Session{}, err
	}
	s, err := h.add(ctx, config, entries)
	if err != nil {
		return Session{}, err
	}
	return s.snapshot(), nil
}

// ReadsHistory reports whether the agent of config, on a session that
// [Host.Fork] makes with entries, starts with their history, as
// [agent.ReadsHistory] says. A harness agent reads the log. A CLI agent
// needs the last Ref of entries to name its CLI. If the history is
// missing, the caller must give it to the agent, such as in a handoff.
// ReadsHistory returns the errors of [Host.Create] for config.
func (h *Host) ReadsHistory(ctx context.Context, config Config, entries []session.Entry) (bool, error) {
	d, _, err := h.agentConfig(config)
	if err != nil {
		return false, fmt.Errorf("host: session %s: %w", config.ID, err)
	}
	return agent.ReadsHistory(d, entries), nil
}

// seed appends entries to the log of the session id in store, and marks
// the fork of the CLI of their last Ref. With no entries, seed does
// nothing.
func seed(ctx context.Context, store session.Storer, id string, entries []session.Entry) error {
	kept := make([]session.Entry, 0, len(entries))
	for _, e := range entries {
		if e.Ephemeral {
			continue
		}
		if e.ID == "" {
			e.ID = session.NewEntryID()
		}
		kept = append(kept, e)
	}
	if len(kept) == 0 {
		return nil
	}
	if err := store.Append(ctx, id, kept...); err != nil {
		return fmt.Errorf("host: fork session %s: %w", id, err)
	}
	log, err := session.Open(ctx, store, id)
	if err != nil {
		return fmt.Errorf("host: fork session %s: %w", id, err)
	}
	if err := agent.SetFork(ctx, log, kept); err != nil {
		return fmt.Errorf("host: fork session %s: %w", id, err)
	}
	return nil
}
