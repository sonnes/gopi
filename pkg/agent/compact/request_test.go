package compact_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent/compact"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/session"
)

func ids(entries []session.Entry) []string {
	var out []string
	for _, e := range entries {
		out = append(out, e.ID)
	}
	return out
}

func TestCut(t *testing.T) {
	noted := []session.Entry{
		msg("e1", ai.UserMessage("first")),
		{ID: "n1", Ephemeral: true, Message: ai.UserMessage("now")},
		msg("e2", ai.AssistantMessage(ai.Text{Text: words(10_000)})),
		{ID: "n2", Ephemeral: true, Message: ai.UserMessage("now")},
		msg("e3", ai.UserMessage(words(30_000))),
	}
	tests := []struct {
		name       string
		entries    []session.Entry
		keepFirst  int
		keepRecent int
		wantFirst  []string
		wantOld    []string
		wantRecent []string
	}{
		{
			name:       "the base stays with the first message",
			entries:    sampleEntries(),
			keepFirst:  1,
			keepRecent: 5_000,
			wantFirst:  []string{"base", "e1"},
			wantOld:    []string{"e2", "e3", "e4", "e5"},
			wantRecent: []string{"e6", "e7", "e8", "e9", "e10"},
		},
		{
			name:       "no first message",
			entries:    sampleEntries(),
			keepRecent: 5_000,
			wantFirst:  []string{"base"},
			wantOld:    []string{"e1", "e2", "e3", "e4", "e5"},
			wantRecent: []string{"e6", "e7", "e8", "e9", "e10"},
		},
		{
			name:       "the recent part starts at a call and not at its result",
			entries:    sampleEntries(),
			keepFirst:  1,
			keepRecent: 100_000,
			wantFirst:  []string{"base", "e1"},
			wantOld:    []string{"e2", "e3"},
			wantRecent: []string{"e4", "e5", "e6", "e7", "e8", "e9", "e10"},
		},
		{
			name:      "no recent part",
			entries:   sampleEntries(),
			keepFirst: 1,
			wantFirst: []string{"base", "e1"},
			wantOld:   []string{"e2", "e3", "e4", "e5", "e6", "e7", "e8", "e9", "e10"},
		},
		{
			name:       "a history smaller than the recent part is all recent",
			entries:    sampleEntries(),
			keepFirst:  1,
			keepRecent: 1_000_000,
			wantRecent: ids(sampleEntries()),
		},
		{
			name:       "the old part does not start or end at an ephemeral entry",
			entries:    noted,
			keepFirst:  1,
			keepRecent: 20_000,
			wantFirst:  []string{"e1", "n1"},
			wantOld:    []string{"e2"},
			wantRecent: []string{"n2", "e3"},
		},
		{
			name:       "no entries",
			keepFirst:  1,
			keepRecent: 20_000,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			first, old, recent := compact.Cut(tt.entries, tt.keepFirst, tt.keepRecent)
			assert.Equal(t, tt.wantFirst, ids(first))
			assert.Equal(t, tt.wantOld, ids(old))
			assert.Equal(t, tt.wantRecent, ids(recent))
		})
	}
}

// readEntries is a request and 8 tool results of 15k tokens.
func readEntries() []session.Entry {
	entries := []session.Entry{msg("e1", ai.UserMessage("fix the test"))}
	for i := range 8 {
		id := fmt.Sprintf("c%d", i)
		entries = append(entries,
			msg("a"+id, call(id, "bash")),
			msg("r"+id, result(id, 15_000)),
		)
	}
	return entries
}

func TestSummaryRequest(t *testing.T) {
	const clipMark = "characters clipped]"
	tests := []struct {
		name     string
		window   int
		wantClip bool
	}{
		{
			name:   "the text fits",
			window: 200_000,
		},
		{
			name:     "the text fits only after a clip",
			window:   100_000,
			wantClip: true,
		},
		{
			name: "an unknown window",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := compact.SummaryRequest(readEntries(), tt.window)
			require.NoError(t, err)

			assert.True(t, strings.HasPrefix(got, "<history>\n[e1] user: fix the test\n"))
			_, prompt, found := strings.Cut(got, "\n</history>\n\n")
			require.True(t, found)
			assert.Contains(t, prompt, "write a summary of the conversation so far")
			assert.Equal(t, tt.wantClip, strings.Contains(got, clipMark))
			if tt.window > 0 {
				assert.Less(t, ai.EstimateTokens(ai.UserMessage(got)), tt.window)
			}
		})
	}
}

func TestSummaryRequestWithAnUnknownWindowClipsAHugeResult(t *testing.T) {
	entries := []session.Entry{
		msg("e1", call("c1", "bash")),
		msg("e2", result("c1", 500_000)),
	}
	got, err := compact.SummaryRequest(entries, 0)
	require.NoError(t, err)
	assert.Less(t, ai.EstimateTokens(ai.UserMessage(got)), 20_000)
}

func TestSummaryRequestTooLarge(t *testing.T) {
	entries := []session.Entry{msg("e1", ai.UserMessage(words(90_000)))}
	got, err := compact.SummaryRequest(entries, 20_000)
	require.ErrorIs(t, err, compact.ErrTooLarge)
	assert.Empty(t, got)
}

func TestSummaryRequestWithAnEarlierSummary(t *testing.T) {
	entries := []session.Entry{
		msg("s1", compact.SummaryMessage("the old summary")),
		msg("e9", ai.UserMessage("next")),
	}
	got, err := compact.SummaryRequest(entries, 200_000)
	require.NoError(t, err)

	want := "<history>\n" +
		"[s1] user: A summary of the earlier conversation:\n\nthe old summary\n" +
		"[e9] user: next\n"
	assert.True(t, strings.HasPrefix(got, want))
	assert.Contains(t, got, "If the conversation starts with an earlier summary")
}
