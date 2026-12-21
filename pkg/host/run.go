package host

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/session"
)

// ErrInterrupted is the cause of a run that [Host.Interrupt] ended.
var ErrInterrupted = errors.New("host: the run was interrupted")

// ErrNoRun is the error of an approval that an agent asks for while the
// session runs no message. The host does not wait for a Confirm of such
// an approval, because no run can take its answer.
var ErrNoRun = errors.New("host: no run is active")

// Message is the input of one message to a session.
type Message []session.Entry

// Text returns a message with one user text entry with opts, such as
// [session.By] for the person of the message.
func Text(s string, opts ...session.Option) Message {
	return Message{session.Text(s, opts...)}
}

// Send gives m to the session id, and returns when the session takes m.
// It does not wait for the run. It is the user.message event of Claude
// Managed Agents.
//
//   - On an idle session, m runs at once, and the status is running when
//     Send returns.
//   - On a running session, m steers the run, before its next model call.
//   - If the agent cannot steer, such as a Codex agent,
//     the host holds m, and m runs after the run.
//
// If no agent runs, Send starts it from the config of the session, and the
// driver resumes the log. If m is empty, Send returns [ErrInvalid]. If
// the host does not know the session, Send returns [ErrNotFound]. If the
// host closed, Send returns [ErrClosed].
//
// Send calls each BeforeInput hook of the plugins with the state of the
// agent and the person of m: the actor of its first entry that is not
// ephemeral and has a user actor, as [agent.InputActor] gives. It puts
// the entries of the hooks before m. If a hook fails, m does not run,
// and Send returns the error. A hook runs while Send holds the session,
// so a hook must not call the host.
func (h *Host) Send(ctx context.Context, id string, m Message) error {
	if len(m) == 0 {
		return fmt.Errorf("host: the message has no entries: %w", ErrInvalid)
	}
	s, err := h.session(id)
	if err != nil {
		return err
	}
	if err := s.writable(); err != nil {
		return err
	}
	if err := s.lockStarted(ctx); err != nil {
		return err
	}
	defer s.mu.Unlock()
	if s.closing {
		return fmt.Errorf("host: session %s: %w", s.id, ErrClosed)
	}
	m, err = s.inputLocked(ctx, m)
	if err != nil {
		return err
	}
	steerer, canSteer := s.runner.(agent.Steerer)
	switch {
	case s.run == nil:
		s.startRunLocked(m)
	case canSteer:
		steerer.Steer(m...)
	default:
		s.queue = append(s.queue, m)
	}
	return nil
}

// inputLocked returns m as the run reads it: the entries of the
// BeforeInput hooks of s, then m. The caller holds mu, and the agent
// runs.
func (s *hosted) inputLocked(ctx context.Context, m Message) (Message, error) {
	if len(s.hostHooks) == 0 {
		return m, nil
	}
	in := agent.Input{
		Actor:   agent.InputActor(m),
		Entries: m,
	}
	added, err := agent.RunBeforeInput(ctx, s.hostHooks, s.runner.State(), in)
	if err != nil {
		return nil, fmt.Errorf("host: session %s: %w", s.id, err)
	}
	if len(added) == 0 {
		return m, nil
	}
	return append(Message(added), m...), nil
}

// afterRun calls each AfterRun hook of the plugins of s once, with the
// actor and the error of the run, and keeps an entry of kind
// [agent.KindHookError] in the log of runner for each error of a hook.
// A nil runner, of an agent that did not start, gives the hooks the
// zero state, and its errors go nowhere, because it has no log. An
// error of a hook does not fail the session. The hooks run with no
// lock of s held, and with a context that is not canceled, so they run
// after an interrupt too.
func (s *hosted) afterRun(ctx context.Context, runner agent.Runner, actor session.Actor, err error) {
	s.mu.Lock()
	hooks := s.hostHooks
	s.mu.Unlock()
	if len(hooks) == 0 {
		return
	}
	ctx = context.WithoutCancel(ctx)
	var st agent.State
	if runner != nil {
		st = runner.State()
	}
	r := agent.Run{
		Actor: actor,
		Err:   err,
	}
	hookErr := agent.RunAfterRun(ctx, hooks, st, r)
	entries := agent.HookErrorEntries(agent.PointAfterRun, hookErr)
	if len(entries) > 0 && runner != nil {
		_, _ = runner.Log().Append(ctx, entries...)
	}
}

// TakeHeld removes the held messages of the session id, and returns
// them, the oldest first. A run that ended with [StopLost] starts no
// held message, so a caller can give them to a new session. If the host
// does not know the session, TakeHeld returns [ErrNotFound].
func (h *Host) TakeHeld(id string) ([]Message, error) {
	s, err := h.session(id)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	held := s.queue
	s.queue = nil
	return held, nil
}

// CompactOption sets an option of [Host.Compact].
type CompactOption func(*compactOpts)

// compactOpts are the options of one [Host.Compact].
type compactOpts struct {
	// trigger is the trigger of the compaction entry, or "".
	trigger string
}

// TriggerIdle marks a compaction that the caller starts while the
// session is idle, such as before the prompt cache expires. The
// gopi.compaction entry of the run stores the trigger
// [session.TriggerIdle], for each driver.
func TriggerIdle(o *compactOpts) { o.trigger = session.TriggerIdle }

// Compact compacts the session id now, in a run of its own. The events of
// the run go to the agent stream, as the events of each run do. A held
// message runs after it. The instructions go to the strategy or the CLI of
// the agent. A Codex agent ignores them. The end of the run sets
// [Session.Cache] and [Session.LastRunCompact].
//
// If a run is active, Compact returns [ErrBusy]. If the session has no
// message, Compact returns [ErrInvalid].
func (h *Host) Compact(ctx context.Context, id, instructions string, opts ...CompactOption) error {
	var o compactOpts
	for _, opt := range opts {
		opt(&o)
	}
	s, err := h.session(id)
	if err != nil {
		return err
	}
	if err := s.writable(); err != nil {
		return err
	}
	if err := s.lockStarted(ctx); err != nil {
		return err
	}
	defer s.mu.Unlock()
	if s.closing {
		return fmt.Errorf("host: session %s: %w", s.id, ErrClosed)
	}
	if s.run != nil {
		return fmt.Errorf("host: session %s: %w", s.id, ErrBusy)
	}
	if len(s.runner.Log().Messages()) == 0 {
		return fmt.Errorf("host: session %s: nothing to compact: %w", s.id, ErrInvalid)
	}
	s.beginRunLocked(true, session.Actor{}, func(ctx context.Context, runner agent.Runner) *agent.Stream {
		if o.trigger != "" {
			ctx = agent.WithCompactTrigger(ctx, o.trigger)
		}
		return runner.Compact(ctx, instructions)
	})
	return nil
}

// Interrupt cancels the active run of the session id. The log keeps its
// entries, and a held message runs next. If no run is active, Interrupt
// does nothing. It is the user.interrupt event of Claude Managed Agents.
// If the host does not know the session, Interrupt returns
// [ErrNotFound].
func (h *Host) Interrupt(_ context.Context, id string) error {
	s, err := h.session(id)
	if err != nil {
		return err
	}
	if err := s.writable(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancelRun != nil {
		s.cancelRun(ErrInterrupted)
	}
	return nil
}

// startRunLocked sets the session running, and runs m in a new
// goroutine. The context of the run exists when it returns, so an
// Interrupt right after Send stops the run. With no m, the run is the
// turn that the agent started on its own. A run with m reads that turn
// first, so a wake that waits goes.
func (s *hosted) startRunLocked(m Message) {
	if m != nil {
		s.wakePending = false
	}
	actor := agent.InputActor(m)
	s.beginRunLocked(false, actor, func(ctx context.Context, runner agent.Runner) *agent.Stream {
		return s.stream(ctx, runner, m)
	})
}

// beginRunLocked sets the session running, and runs the stream of start in
// a new goroutine. compact marks the run of a [Host.Compact], and actor
// is the person of the run, or zero.
func (s *hosted) beginRunLocked(compact bool, actor session.Actor, start func(context.Context, agent.Runner) *agent.Stream) {
	ctx, cancel := context.WithCancelCause(context.Background())
	s.run = ctx
	s.cancelRun = cancel
	s.stopIdleLocked()
	s.sess.Compacting = compact
	s.sess.StopReason = ""
	s.sess.Error = ""
	s.updateLocked()
	s.runs.Go(func() { s.execute(ctx, compact, actor, start) })
}

// outcome is what a run did, for [hosted.finish].
type outcome struct {
	end agent.EventAgentEnd
	// compact marks the run of a [Host.Compact].
	compact bool
	// last is the last model call of the run.
	last lastCall
}

// execute runs the stream of start, and sends each agent event to the
// agent stream. Then it calls the AfterRun hooks, and ends the run.
// compact marks the run of a [Host.Compact], and actor is the person of
// the run. If the agent fails to start, the AfterRun hooks still run
// once with the error.
func (s *hosted) execute(ctx context.Context, compact bool, actor session.Actor, start func(context.Context, agent.Runner) *agent.Stream) {
	out := outcome{compact: compact}
	runner, err := s.freshRunner(ctx)
	if err != nil {
		s.afterRun(ctx, nil, actor, err)
		s.finish(ctx, out, err)
		return
	}
	stream := start(ctx, runner)
	var calls callTracker
	for ev, err := range stream.Events() {
		if err != nil {
			break
		}
		calls.track(ev)
		switch e := ev.(type) {
		case agent.EventAgentEnd:
			out.end = e
		case agent.EventBackground:
			s.setTasks(e)
		case agent.EventCompactionStart:
			s.setCompacting(true)
		case agent.EventCompaction:
			s.setCompacting(false)
		}
		// The child exists before a reader of the parent sees its start.
		s.host.relay(s.id, ev)
		s.agents.publish(ev)
	}
	_, err = stream.Wait()
	// A child that the run left open ends as the run did: restarted when
	// Close cut it, and interrupted otherwise. A child in the background
	// goes on, unless Close cut the run.
	reason := StopInterrupted
	closed := errors.Is(context.Cause(ctx), ErrClosed)
	if closed {
		reason = StopRestarted
	}
	s.host.endChildren(s.id, reason, closed)
	out.last = calls.last
	// The hooks run before finish, so a held message starts after them.
	s.afterRun(ctx, runner, actor, err)
	s.finish(ctx, out, err)
}

// stream starts the run of m on runner. With no m, it continues the
// turn of an [agent.Waker]. A runner that is not a Waker does not wake,
// so it never gets a run with no m.
func (s *hosted) stream(ctx context.Context, runner agent.Runner, m Message) *agent.Stream {
	if w, ok := runner.(agent.Waker); ok && m == nil {
		return w.Continue(ctx)
	}
	return runner.Run(ctx, m...)
}

// finish ends the active run, and starts the run of the next held
// message. After [StopLost], it starts none. It sets the cache of the
// session from the last model call of the run.
func (s *hosted) finish(ctx context.Context, out outcome, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// A session that ends its last run waits for its idle time.
	defer func() {
		if s.run == nil {
			s.armIdleLocked()
		}
	}()
	reason, msg := stopOf(context.Cause(ctx), err)
	s.cancelRun(nil)
	s.run = nil
	s.cancelRun = nil
	s.allowed = nil
	// A call that waits ends with its run. Its approve function sees the
	// end of the run in its context.
	s.calls = nil
	s.sess.Compacting = false
	s.sess.StopReason = reason
	s.sess.Error = msg
	s.sess.Usage = out.end.Usage
	s.sess.UsageByModel = out.end.UsageByModel
	s.sess.Cache = cacheOf(s.sess.Cache, out.last)
	s.sess.LastRunCompact = out.compact
	s.updateLocked()
	if s.closing {
		return
	}

	// The agent keeps a steer that the run did not read, because the
	// steer came after the last read, or the run failed first. The steer
	// was meant for the work, so it runs next, also after an interrupt.
	if steerer, ok := s.runner.(agent.Steerer); ok {
		unread := steerer.TakeSteer()
		if len(unread) > 0 {
			s.queue = slices.Insert(s.queue, 0, Message(unread))
		}
	}
	// A lost conversation has no context for a held message or a wake.
	// The held messages wait for [Host.TakeHeld], and the wake goes.
	if reason == StopLost {
		s.wakePending = false
		return
	}
	if len(s.queue) == 0 {
		if s.wakePending {
			s.wakePending = false
			s.startRunLocked(nil)
		}
		return
	}
	next := s.queue[0]
	s.queue = s.queue[1:]
	s.startRunLocked(next)
}

// failedOf returns the stop reason of a run or a start that failed with
// err: [StopLost] for a lost conversation of the CLI, else [StopError].
func failedOf(err error) StopReason {
	if errors.Is(err, agent.ErrNoConversation) {
		return StopLost
	}
	return StopError
}

// stopOf returns the stop reason and the error of a run that ended with
// err. A run that a caller canceled reports the cause, such as
// [ErrInterrupted], and not context.Canceled.
func stopOf(cause, err error) (StopReason, string) {
	canceled := cause != nil && errors.Is(err, context.Canceled)
	switch {
	case err == nil:
		return StopEndTurn, ""
	case canceled && errors.Is(cause, ErrInterrupted):
		return StopInterrupted, ""
	case canceled && errors.Is(cause, ErrClosed):
		return StopRestarted, ""
	case canceled:
		return StopError, cause.Error()
	default:
		return failedOf(err), err.Error()
	}
}
