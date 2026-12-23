package host

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
)

// Update changes the config of the session id with change, keeps the new
// config in the session, and returns the session. Use it to change the
// model, the effort, the mode, the system text, the skills, the rules,
// or the MCP servers of a session.
//
// The agent of an active run keeps its config to the end of the run. The
// next run starts the agent again from the new config, and the driver
// resumes the log. A change that leaves the config the same keeps the
// agent.
//
// Update returns [ErrInvalid] if change sets another ID, Dir, AddDirs,
// or Agent, or a model of another kind of agent, or changes Model when
// the provider of the old model has no driver, because the new agent
// then cannot resume the conversation. It also returns [ErrInvalid] for
// a config that [Host.Create] refuses, apart from an unchanged Model
// that left the catalog. Such a change changes nothing.
// If the host does not know the session, Update returns [ErrNotFound].
func (h *Host) Update(ctx context.Context, id string, change func(*Config)) (Session, error) {
	s, err := h.session(id)
	if err != nil {
		return Session{}, err
	}
	if err := s.writable(); err != nil {
		return Session{}, err
	}
	return s.update(ctx, change)
}

// update changes the config value of s. It holds startMu, so no agent
// starts from the old config during the change.
func (s *hosted) update(ctx context.Context, change func(*Config)) (Session, error) {
	s.startMu.Lock()
	defer s.startMu.Unlock()
	if s.closing {
		return Session{}, fmt.Errorf("host: session %s: %w", s.id, ErrClosed)
	}

	w, err := s.log(ctx)
	if err != nil {
		return Session{}, err
	}
	// Two reads give two copies, so change cannot alter the old config
	// through a shared slice.
	old, err := s.storedConfig(configValue.Get(w))
	if err != nil {
		return Session{}, err
	}
	config, err := s.storedConfig(configValue.Get(w))
	if err != nil {
		return Session{}, err
	}
	change(&config)

	// A change that changes nothing keeps the agent, so a caller can set
	// the rules before each run with no new start of a CLI.
	if reflect.DeepEqual(old, config) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.sess.clone(), nil
	}

	if err := s.host.checkChange(old, config); err != nil {
		return Session{}, fmt.Errorf("host: session %s: %w", s.id, err)
	}
	if err := configValue.Set(ctx, w, config); err != nil {
		return Session{}, fmt.Errorf("host: session %s: write the config: %w", s.id, err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.sess.setConfig(config)
	s.stale = s.runner != nil
	s.updateLocked()
	return s.sess.clone(), nil
}

// checkChange returns an error that wraps [ErrInvalid] if the agent of
// config cannot resume the conversation of the agent of old.
func (h *Host) checkChange(old, config Config) error {
	fixed := old.ID == config.ID &&
		old.Dir == config.Dir &&
		slices.Equal(old.AddDirs, config.AddDirs) &&
		old.Agent == config.Agent
	if !fixed {
		return fmt.Errorf("the ID, the folders, and the agent file cannot change: %w", ErrInvalid)
	}
	if config.Model == old.Model {
		err := errors.Join(
			checkModel(config),
			checkEffort(config),
			checkMode(config),
			config.rules().Validate(),
			h.checkTools(config),
		)
		if err != nil {
			return fmt.Errorf("%w: %w", err, ErrInvalid)
		}
		return nil
	}
	driver, _, err := h.agentConfig(config)
	if err != nil {
		if !errors.Is(err, ErrInvalid) {
			return fmt.Errorf("%w: %w", err, ErrInvalid)
		}
		return err
	}
	oldDriver, ok := h.cat.ProviderDriver(old.Model)
	if !ok {
		return fmt.Errorf("the model %s has no driver: %w", old.Model, ErrInvalid)
	}
	// Each kind of agent keeps its own conversation, so the type of the
	// driver names the conversation that the agent resumes. A driver
	// value of a CLI holds a slice, so == on two of them panics.
	if reflect.TypeOf(driver) != reflect.TypeOf(oldDriver) {
		return fmt.Errorf("the model %s runs another kind of agent: %w", config.Model, ErrInvalid)
	}
	return nil
}
