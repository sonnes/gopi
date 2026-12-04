package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/internal/modelstest"
	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/ai/openaichat"
	"github.com/sonnes/gopi/pkg/catalog"
	"github.com/sonnes/gopi/pkg/sandbox/fence"
	"github.com/sonnes/gopi/pkg/session"
)

// lister is a text provider that lists its models, or fails. It counts
// its lists in calls, if calls is not nil.
type lister struct {
	*openaichat.Provider
	models []ai.Model
	err    error
	calls  *int
}

func (l lister) ListModels(context.Context) ([]ai.Model, error) {
	if l.calls != nil {
		*l.calls++
	}
	return l.models, l.err
}

// repoFile is models.json of this repository.
var repoFile = modelstest.File()

// detector returns a detector of the provider id with models. It finds
// its credential if found is true. Its provider lists no models.
func detector(id string, found bool, models ...ai.Model) catalog.Detector {
	return catalog.Detector{
		Provider: id,
		Source:   strings.ToUpper(id) + "_KEY",
		Models:   models,
		Detect: func() (any, bool) {
			return lister{}, found
		},
	}
}

// listingDetector returns a detector of the provider id that registers
// no models. Its provider lists listed, or fails with err.
func listingDetector(id string, listed []ai.Model, err error) catalog.Detector {
	return countingDetector(id, listed, err, nil)
}

// countingDetector is a listingDetector that counts the lists of its
// provider in calls.
func countingDetector(id string, listed []ai.Model, err error, calls *int) catalog.Detector {
	return catalog.Detector{
		Provider: id,
		Source:   strings.ToUpper(id) + "_KEY",
		Detect: func() (any, bool) {
			p := lister{
				models: listed,
				err:    err,
				calls:  calls,
			}
			return p, true
		},
	}
}

// listingDriver is a driver that lists its models, or fails. Its agent
// is an [idleRunner].
type listingDriver struct {
	models []ai.Model
	err    error
}

func (listingDriver) Start(context.Context, agent.Config) (agent.Runner, error) {
	return idleRunner{log: session.New()}, nil
}

// idleRunner is the agent of a [listingDriver]. It runs nothing.
type idleRunner struct{ log *session.Log }

func (idleRunner) Run(context.Context, ...session.Entry) *agent.Stream { return nil }
func (r idleRunner) Log() *session.Log                                 { return r.log }
func (idleRunner) State() agent.State                                  { return agent.State{} }
func (idleRunner) Compact(context.Context, string) *agent.Stream       { return nil }
func (idleRunner) Close() error                                        { return nil }

func (d listingDriver) ListModels(context.Context) ([]ai.Model, error) {
	return d.models, d.err
}

// driverDetector returns a detector of the driver id with models. It
// finds its CLI if found is true. Its driver lists listed.
func driverDetector(id string, found bool, listed []ai.Model, models ...ai.Model) catalog.DriverDetector {
	return catalog.DriverDetector{
		Provider: id,
		Source:   id + " on PATH",
		Models:   models,
		Detect: func() (agent.Driver, bool) {
			return listingDriver{models: listed}, found
		},
	}
}

func TestFenceError(t *testing.T) {
	err := fenceError(fmt.Errorf("sandbox: %w", fence.ErrNoBackend))

	require.ErrorIs(t, err, errors.ErrUnsupported)
	assert.ErrorContains(t, err, "--fence=false")
	assert.Equal(t, errors.New("boom"), fenceError(errors.New("boom")))
	hook := fmt.Errorf("agy: a BeforeTool hook: %w", errors.ErrUnsupported)
	assert.Equal(t, hook, fenceError(hook), "an error of a driver is not about the fence")
}

func TestSessionsDir(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{
			name: "GOPI_HOME",
			env:  map[string]string{"GOPI_HOME": "/data/gopi", "HOME": "/home/ada"},
			want: "/data/gopi/sessions",
		},
		{
			name: "the home of the user",
			env:  map[string]string{"HOME": "/home/ada"},
			want: "/home/ada/.gopi/sessions",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			getenv := func(k string) string { return tt.env[k] }
			got, err := sessionsDir(getenv)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestModelsSource(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{
			name: "GOPI_MODELS",
			env:  map[string]string{"GOPI_MODELS": "https://example.com/models.json", "GOPI_HOME": "/data/gopi"},
			want: "https://example.com/models.json",
		},
		{
			name: "GOPI_HOME",
			env:  map[string]string{"GOPI_HOME": "/data/gopi", "HOME": "/home/ada"},
			want: "/data/gopi/models.json",
		},
		{
			name: "the home of the user",
			env:  map[string]string{"HOME": "/home/ada"},
			want: "/home/ada/.gopi/models.json",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			getenv := func(k string) string { return tt.env[k] }
			got, err := modelsSource(getenv)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestPrintModels(t *testing.T) {
	alpha := ai.Model{ID: "alpha"}
	listed := ai.Model{ID: "vendor/next"}
	detectors := []catalog.Detector{
		detector("a", true, alpha),
		countingDetector("router", []ai.Model{listed}, nil, nil),
		countingDetector("broken", nil, errors.New("broken: 401 Unauthorized"), nil),
		detector("missing", false, alpha),
	}
	drivers := []catalog.DriverDetector{
		driverDetector("cli", true, []ai.Model{{ID: "listed"}}),
		driverDetector("gone", false, nil),
	}

	tests := []struct {
		name       string
		providers  []string
		wantOut    string
		wantErrOut string
		wantErr    string
	}{
		{
			name:       "every provider and driver",
			wantOut:    "a/alpha\ncli/listed\nrouter/vendor/next\n",
			wantErrOut: "gopi: broken: 401 Unauthorized\n",
		},
		{
			name:      "one provider",
			providers: []string{"router"},
			wantOut:   "router/vendor/next\n",
		},
		{
			name:      "one driver",
			providers: []string{"cli"},
			wantOut:   "cli/listed\n",
		},
		{
			name:      "a provider with no credential",
			providers: []string{"missing"},
			wantErr:   `provider "missing" has no credential: set MISSING_KEY`,
		},
		{
			name:      "a driver that gopi does not find",
			providers: []string{"gone"},
			wantErr:   `driver "gone" is not found: install gone on PATH`,
		},
		{
			name:      "a provider that gopi does not know",
			providers: []string{"nope"},
			wantErr:   `no provider "nope": use one of a, broken, cli, gone, missing, router`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut strings.Builder

			err := printModels(t.Context(), &out, &errOut, detectors, drivers, tt.providers)

			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantOut, out.String())
			assert.Equal(t, tt.wantErrOut, errOut.String())
		})
	}
}

func TestDefsPutTheDirFlagsAfterTheHomeFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := t.TempDir()
	writeAgent(t, filepath.Join(home, ".claude"), "reviewer", "model: home/a\n")
	writeAgent(t, filepath.Join(home, ".claude"), "planner", "model: home/b\n")
	writeAgent(t, dir, "reviewer", "model: dir/a\n")

	set, err := defs(options{dirs: []string{dir}, defsDirs: []string{".claude"}}).Load(t.Context())
	require.NoError(t, err)

	got := map[string]string{}
	for _, a := range set.Agents {
		got[a.Name] = a.Scope + ": " + a.Model
	}
	assert.Equal(t, map[string]string{
		"planner":  "user: home/b",
		"reviewer": "repo: dir/a",
	}, got)
}
