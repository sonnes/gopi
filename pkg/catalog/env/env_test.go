package env_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/internal/modelstest"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/ai/fireworks"
	"github.com/sonnes/gopi/pkg/ai/openrouter"
	"github.com/sonnes/gopi/pkg/catalog"
	"github.com/sonnes/gopi/pkg/catalog/env"
)

// The variables that the chain reads. Each test clears all of them, so
// the environment of the machine does not leak in.
var variables = []string{
	"ANTHROPIC_API_KEY",
	"OPENAI_API_KEY",
	"OPENROUTER_API_KEY",
	"FIREWORKS_API_KEY",
	"GEMINI_API_KEY",
	"GOOGLE_API_KEY",
	"ELEVENLABS_API_KEY",
	"FAL_KEY",
	"HF_KEY",
}

// geminiSource is the source of the gemini detector. The Google SDKs
// read both variables.
const geminiSource = "GOOGLE_API_KEY or GEMINI_API_KEY"

func TestDetectors(t *testing.T) {
	tests := []struct {
		name string
		set  []string
		want []catalog.Detection
	}{
		{
			name: "nothing set",
		},
		{
			name: "anthropic",
			set:  []string{"ANTHROPIC_API_KEY"},
			want: []catalog.Detection{
				{Provider: "anthropic", Source: "ANTHROPIC_API_KEY"},
			},
		},
		{
			name: "openai serves the Responses API and the Chat Completions API",
			set:  []string{"OPENAI_API_KEY"},
			want: []catalog.Detection{
				{Provider: "openai", Source: "OPENAI_API_KEY"},
				{Provider: "openaichat", Source: "OPENAI_API_KEY"},
			},
		},
		{
			name: "openrouter",
			set:  []string{"OPENROUTER_API_KEY"},
			want: []catalog.Detection{
				{Provider: "openrouter", Source: "OPENROUTER_API_KEY"},
			},
		},
		{
			name: "fireworks",
			set:  []string{"FIREWORKS_API_KEY"},
			want: []catalog.Detection{
				{Provider: "fireworks", Source: "FIREWORKS_API_KEY"},
			},
		},
		{
			name: "gemini",
			set:  []string{"GEMINI_API_KEY"},
			want: []catalog.Detection{
				{Provider: "gemini", Source: geminiSource},
			},
		},
		{
			name: "gemini from the Google key",
			set:  []string{"GOOGLE_API_KEY"},
			want: []catalog.Detection{
				{Provider: "gemini", Source: geminiSource},
			},
		},
		{
			name: "elevenlabs",
			set:  []string{"ELEVENLABS_API_KEY"},
			want: []catalog.Detection{
				{Provider: "elevenlabs", Source: "ELEVENLABS_API_KEY"},
			},
		},
		{
			name: "fal",
			set:  []string{"FAL_KEY"},
			want: []catalog.Detection{
				{Provider: "fal", Source: "FAL_KEY"},
			},
		},
		{
			name: "higgsfield",
			set:  []string{"HF_KEY"},
			want: []catalog.Detection{
				{Provider: "higgsfield", Source: "HF_KEY"},
			},
		},
		{
			name: "all, in chain order",
			set:  variables,
			want: []catalog.Detection{
				{Provider: "anthropic", Source: "ANTHROPIC_API_KEY"},
				{Provider: "openai", Source: "OPENAI_API_KEY"},
				{Provider: "openrouter", Source: "OPENROUTER_API_KEY"},
				{Provider: "fireworks", Source: "FIREWORKS_API_KEY"},
				{Provider: "gemini", Source: geminiSource},
				{Provider: "elevenlabs", Source: "ELEVENLABS_API_KEY"},
				{Provider: "fal", Source: "FAL_KEY"},
				{Provider: "higgsfield", Source: "HF_KEY"},
				{Provider: "openaichat", Source: "OPENAI_API_KEY"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, v := range variables {
				t.Setenv(v, "")
			}
			for _, v := range tt.set {
				t.Setenv(v, "test-key")
			}
			c := catalog.New()

			got := c.Detect(env.Detectors(repoFile)...)

			assert.Equal(t, tt.want, got)
		})
	}
}

func TestDetectors_Capabilities(t *testing.T) {
	for _, v := range variables {
		t.Setenv(v, "test-key")
	}
	c := catalog.New()
	c.Detect(env.Detectors(repoFile)...)

	_, sonnet := c.LanguageModel("claude-sonnet-5-5")
	_, image := c.ImageModel("gpt-image-2")
	_, gemini := c.LanguageModel("gemini/gemini-3.8-flash")
	_, nanoBanana := c.ImageModel("gemini/gemini-nano-banana-2.1")
	require.NoError(t, sonnet)
	require.NoError(t, image)
	require.NoError(t, gemini)
	require.NoError(t, nanoBanana)

	// The hosts register the models of models.json. openaichat serves
	// any server, so it registers none, and a caller lists them with
	// FetchModels.
	for _, spec := range []string{
		"openrouter/anthropic/claude-sonnet-5.5",
		"fireworks/accounts/fireworks/models/kimi-k3",
	} {
		_, err := c.LanguageModel(spec)
		require.NoError(t, err, spec)
	}
	_, err := c.LanguageModel("openaichat/llama-4")
	require.ErrorIs(t, err, catalog.ErrUnknownModel)

	// ElevenLabs has speech and transcription, and no text.
	c.RegisterModel("elevenlabs", ai.Model{ID: "eleven_v4"})
	_, err = c.SpeechModel("elevenlabs/eleven_v4")
	require.NoError(t, err)
	_, err = c.TranscriptionModel("elevenlabs/eleven_v4")
	require.NoError(t, err)
	_, err = c.LanguageModel("elevenlabs/eleven_v4")
	require.ErrorIs(t, err, errors.ErrUnsupported)

	// OpenRouter, fal, and Higgsfield make images.
	painter := []ai.Output{ai.OutputImage}
	c.RegisterModel("openrouter", ai.Model{ID: "openai/gpt-image-2", Output: painter})
	c.RegisterModel("fal", ai.Model{ID: "google/nano-banana-2.1", Output: painter})
	c.RegisterModel("higgsfield", ai.Model{ID: "higgsfield-ai/soul/v2/standard", Output: painter})
	for _, spec := range []string{
		"openrouter/openai/gpt-image-2",
		"fal/google/nano-banana-2.1",
		"higgsfield/higgsfield-ai/soul/v2/standard",
	} {
		_, err = c.ImageModel(spec)
		require.NoError(t, err, spec)
	}

	// fal and Higgsfield have no text.
	c.RegisterModel("fal", ai.Model{ID: "m"})
	_, err = c.LanguageModel("fal/m")
	require.ErrorIs(t, err, errors.ErrUnsupported)

	// Fireworks has no image API.
	c.RegisterModel("fireworks", ai.Model{ID: "flux"})
	_, err = c.ImageModel("fireworks/flux")
	require.ErrorIs(t, err, errors.ErrUnsupported)
}

func TestDetectors_ListedProviders(t *testing.T) {
	for _, v := range variables {
		t.Setenv(v, "test-key")
	}
	c := catalog.New()
	c.Detect(env.Detectors(repoFile)...)

	for _, id := range []string{"openrouter", "fireworks", "gemini"} {
		c.RegisterModel(id, ai.Model{ID: "m"})
		lm, err := c.LanguageModel(id + "/m")
		require.NoError(t, err, id)
		assert.Implements(t, (*ai.ModelLister)(nil), lm.Provider, id)
	}
	lm, _ := c.LanguageModel("openrouter/m")
	assert.IsType(t, &openrouter.Provider{}, lm.Provider)
	lm, _ = c.LanguageModel("fireworks/m")
	assert.IsType(t, &fireworks.Provider{}, lm.Provider)
}

// TestDetectors_GoogleKeyWins checks that the gemini detector sends
// GOOGLE_API_KEY when both variables are set, as the Google SDKs do.
func TestDetectors_GoogleKeyWins(t *testing.T) {
	var gotKey atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey.Store(r.Header.Get("x-goog-api-key"))
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"models": []}`)
	}))
	t.Cleanup(srv.Close)

	for _, v := range variables {
		t.Setenv(v, "")
	}
	t.Setenv("GOOGLE_API_KEY", "google-key")
	t.Setenv("GEMINI_API_KEY", "gemini-key")
	// The SDK reads the base URL from this variable when the provider
	// sets none.
	t.Setenv("GOOGLE_GEMINI_BASE_URL", srv.URL)

	c := catalog.New()
	c.Detect(env.Detectors(repoFile)...)
	c.RegisterModel("gemini", ai.Model{ID: "m"})
	lm, err := c.LanguageModel("gemini/m")
	require.NoError(t, err)
	checker, ok := lm.Provider.(ai.KeyChecker)
	require.True(t, ok)

	_, err = checker.CheckKey(t.Context())
	require.NoError(t, err)

	assert.Equal(t, "google-key", gotKey.Load())
}

// fakePath sets PATH to a folder that holds an executable file for
// each name.
func fakePath(t *testing.T, names ...string) {
	t.Helper()
	dir := t.TempDir()
	for _, name := range names {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755))
	}
	t.Setenv("PATH", dir)
}

func TestDriverDetectors(t *testing.T) {
	tests := []struct {
		name      string
		path      []string
		want      []catalog.Detection
		wantSpecs []string
	}{
		{
			name: "no CLI",
		},
		{
			name: "claude",
			path: []string{"claude"},
			want: []catalog.Detection{
				{Provider: "claude-code", Source: "claude on PATH"},
			},
			wantSpecs: []string{"claude-code/opus"},
		},
		{
			name: "agy",
			path: []string{"agy"},
			want: []catalog.Detection{
				{Provider: "antigravity", Source: "agy on PATH"},
			},
			wantSpecs: []string{"antigravity/gemini-4-hydrogen"},
		},
		{
			name: "all, in chain order",
			path: []string{"agy", "codex", "claude"},
			want: []catalog.Detection{
				{Provider: "claude-code", Source: "claude on PATH"},
				{Provider: "codex", Source: "codex on PATH"},
				{Provider: "antigravity", Source: "agy on PATH"},
			},
			wantSpecs: []string{"claude-code/opus", "codex/gpt-6.1-sol", "antigravity/gemini-4-hydrogen"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fakePath(t, tt.path...)
			c := catalog.New()

			got := c.DetectDrivers(env.DriverDetectors(repoFile)...)

			assert.Equal(t, tt.want, got)
			assert.Subset(t, c.DriverSpecs(), tt.wantSpecs)
			for _, spec := range tt.wantSpecs {
				_, _, err := c.Driver(spec)
				require.NoError(t, err, spec)
			}
		})
	}
}

// repoFile is models.json of this repository.
var repoFile = modelstest.File()

// TestDetectors_EmptyFile checks that the zero file registers no models,
// so a program that could not load models.json still detects each
// provider and driver.
func TestDetectors_EmptyFile(t *testing.T) {
	for _, d := range env.Detectors(catalog.ModelFile{}) {
		assert.Empty(t, d.Models, d.Provider)
	}
	for _, d := range env.DriverDetectors(catalog.ModelFile{}) {
		assert.Empty(t, d.Models, d.Provider)
	}
}

// TestDetectors_ModelsFromFile checks that each detector with models
// registers the models of its entry in models.json, with the default
// model first.
func TestDetectors_ModelsFromFile(t *testing.T) {
	for _, d := range env.Detectors(repoFile) {
		if len(d.Models) == 0 {
			continue
		}
		assert.Equal(t, repoFile.Of(d.Provider), d.Models, d.Provider)
	}
	for _, d := range env.DriverDetectors(repoFile) {
		require.NotEmpty(t, d.Models, d.Provider)
		assert.Equal(t, repoFile.Of(d.Provider), d.Models, d.Provider)
	}
}

// TestDetectors_HostModels checks that the hosts register the models of
// models.json, so a spec of a host resolves with no fetch.
func TestDetectors_HostModels(t *testing.T) {
	for _, d := range env.Detectors(repoFile) {
		if d.Provider == "openrouter" || d.Provider == "fireworks" {
			assert.NotEmpty(t, d.Models, d.Provider)
		}
	}
}
