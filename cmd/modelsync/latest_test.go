package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestStale(t *testing.T) {
	cases := []struct {
		name string
		ids  []string
		keep string
		want []string
	}{
		{
			name: "a higher version wins",
			ids:  []string{"claude-opus-4-8", "claude-opus-5", "claude-opus-5-5"},
			want: []string{"claude-opus-4-8", "claude-opus-5"},
		},
		{
			name: "a tier is its own family",
			ids:  []string{"gpt-5.6-sol", "gpt-6-sol", "gpt-6.1-sol", "gpt-6-luna", "gpt-5.6-luna"},
			want: []string{"gpt-5.6-sol", "gpt-6-sol", "gpt-5.6-luna"},
		},
		{
			name: "a variant is its own family",
			ids:  []string{"gemini-3.5-flash-lite", "gemini-3.8-flash", "gemini-3.8-flash-tts", "gemini-3.8-flash-lite-tts"},
		},
		{
			name: "the undated ID wins over its snapshot",
			ids:  []string{"claude-haiku-4-5", "claude-haiku-4-5-20251001", "claude-haiku-5-5"},
			want: []string{"claude-haiku-4-5", "claude-haiku-4-5-20251001"},
		},
		{
			name: "a short snapshot date",
			ids:  []string{"accounts/fireworks/models/deepseek-v4p1-flash", "accounts/fireworks/models/deepseek-v4p1-flash-1017"},
			want: []string{"accounts/fireworks/models/deepseek-v4p1-flash-1017"},
		},
		{
			name: "a month and year snapshot",
			ids:  []string{"cohere/command-r-08-2024", "cohere/command-r-03-2025"},
			want: []string{"cohere/command-r-08-2024"},
		},
		{
			name: "a version with a p and a letter prefix",
			ids:  []string{"openrouter/glm-5p1", "openrouter/glm-5p3", "x/kimi-k2", "x/kimi-k3"},
			want: []string{"openrouter/glm-5p1", "x/kimi-k2"},
		},
		{
			name: "a dotted version in an OpenRouter ID",
			ids:  []string{"anthropic/claude-sonnet-4.6", "anthropic/claude-sonnet-5", "anthropic/claude-sonnet-5.5"},
			want: []string{"anthropic/claude-sonnet-4.6", "anthropic/claude-sonnet-5"},
		},
		{
			name: "a size stays in the family",
			ids:  []string{"meta/llama-4-8b", "meta/llama-4-70b", "meta/llama-3-70b"},
			want: []string{"meta/llama-3-70b"},
		},
		{
			name: "a free variant is its own family",
			ids:  []string{"x/model-2", "x/model-3", "x/model-2:free"},
			want: []string{"x/model-2"},
		},
		{
			name: "an ID with no version stays",
			ids:  []string{"accounts/fireworks/routers/kimi-latest", "inkling", "default"},
		},
		{
			name: "the default stays",
			ids:  []string{"gpt-6-sol", "gpt-6.1-sol"},
			keep: "gpt-6-sol",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, stale(tc.ids, tc.keep))
		})
	}
}
