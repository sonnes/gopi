package agent

import (
	"context"
	"errors"
	"fmt"

	"github.com/sonnes/gopi/pkg/session"
)

// BeforeInputHook adds entries before the input of a run. It is a host
// point: a host calls it in each send, for each driver, and puts the
// entries before the input. An agent with no host calls it at the start
// of each run with input. The log keeps the entries. A hook sets the
// actor of its entries, so a viewer can tell them from the input. See
// [BeforeInput].
type BeforeInputHook interface {
	BeforeInput(ctx context.Context, s State, in Input) ([]session.Entry, error)
}

// AfterRunHook runs once after each run, also after a run that failed.
// It is a host point: a host calls it for each driver, before the next
// run starts. An agent with no host calls it before agent_end. See
// [AfterRun].
type AfterRunHook interface {
	AfterRun(ctx context.Context, s State, r Run) error
}

// Input is the input of one run, as a [BeforeInputHook] sees it.
type Input struct {
	// Actor is the actor of the first entry of Entries that is not
	// ephemeral and has a user actor. It is zero if no entry has one.
	Actor session.Actor
	// Entries are the entries of the input. A hook must not change
	// them.
	Entries []session.Entry
}

// Run is one run that ended, as an [AfterRunHook] sees it.
type Run struct {
	// Actor is the actor of the input of the run, as in [Input]. It is
	// zero for a run with no input of a person, such as a compaction.
	Actor session.Actor
	// Err is the error of the run, or nil.
	Err error
}

type beforeInput struct {
	BaseHook
	fn func(ctx context.Context, s State, in Input) ([]session.Entry, error)
}

func (h beforeInput) BeforeInput(ctx context.Context, s State, in Input) ([]session.Entry, error) {
	return h.fn(ctx, s, in)
}

// BeforeInput returns a hook at the host point BeforeInput. The state
// is the state before the input. A hook reads [State.Seen] to add an
// entry only when the model has not read its content. If a hook
// returns an error, the input does not run, and the caller gets the
// error.
func BeforeInput(fn func(ctx context.Context, s State, in Input) ([]session.Entry, error)) Hook {
	return beforeInput{fn: fn}
}

type afterRun struct {
	BaseHook
	fn func(ctx context.Context, s State, r Run) error
}

func (h afterRun) AfterRun(ctx context.Context, s State, r Run) error {
	return h.fn(ctx, s, r)
}

// AfterRun returns a hook at the host point AfterRun. The state is the
// state at the end of the run. An error of the hook does not fail the
// run: the log keeps it as an entry of kind [KindHookError], and the
// hooks after it still run.
func AfterRun(fn func(ctx context.Context, s State, r Run) error) Hook {
	return afterRun{fn: fn}
}

// KindHookError is the custom entry of an error of a hook that does not
// fail the run, such as an [AfterRunHook]. Its data is a [HookError].
const KindHookError = "gopi.hook_error"

// HookError is the data of an entry of kind [KindHookError].
type HookError struct {
	// Point is the point of the hook.
	Point Point `json:"point"`
	// Error is the text of the error.
	Error string `json:"error"`
}

// HookErrorEntries returns an entry of kind [KindHookError] at the point
// p for each error of err. An error of [errors.Join], such as the error
// of [RunAfterRun], gives one entry for each error that it joins. A nil
// err gives none.
func HookErrorEntries(p Point, err error) []session.Entry {
	if err == nil {
		return nil
	}
	errs := []error{err}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		errs = joined.Unwrap()
	}
	out := make([]session.Entry, 0, len(errs))
	for _, e := range errs {
		data := HookError{
			Point: p,
			Error: e.Error(),
		}
		entry, encErr := session.Custom(KindHookError, data)
		if encErr != nil {
			continue
		}
		out = append(out, entry)
	}
	return out
}

// RunBeforeInput calls the BeforeInput point of each hook of hooks with
// s and in, in order, and returns their entries in order. On an error,
// the hooks after it do not run.
func RunBeforeInput(ctx context.Context, hooks []Hook, s State, in Input) ([]session.Entry, error) {
	var out []session.Entry
	for _, h := range hooks {
		bi, ok := h.(BeforeInputHook)
		if !ok {
			continue
		}
		entries, err := bi.BeforeInput(ctx, s, in)
		if err != nil {
			return nil, fmt.Errorf("agent: a BeforeInput hook: %w", err)
		}
		out = append(out, entries...)
	}
	return out, nil
}

// RunAfterRun calls the AfterRun point of each hook of hooks with s and
// r, in order. Each hook runs, also after an error. It returns the
// errors of the hooks with [errors.Join], or nil. [HookErrorEntries]
// gives an entry for each.
func RunAfterRun(ctx context.Context, hooks []Hook, s State, r Run) error {
	var errs []error
	for _, h := range hooks {
		ar, ok := h.(AfterRunHook)
		if !ok {
			continue
		}
		if err := ar.AfterRun(ctx, s, r); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// InputActor returns the actor of the first entry of entries that is
// not ephemeral and has a user actor, or the zero actor. It is the
// actor of [Input] and [Run].
func InputActor(entries []session.Entry) session.Actor {
	for _, e := range entries {
		isUser := e.Actor.Kind == session.ActorUser && e.Actor.ID != ""
		if !e.Ephemeral && isUser {
			return e.Actor
		}
	}
	return session.Actor{}
}
