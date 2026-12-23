package agy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/internal/stdiorr"
	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/internal/acphook"
	"github.com/sonnes/gopi/pkg/agent/internal/cliproc"
	"github.com/sonnes/gopi/pkg/agent/internal/emittest"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/session"
	"github.com/sonnes/gopi/pkg/tool"
)

// recordedModel is the model of the recorded traces. It is the model
// with the lowest effort of the free tier.
const recordedModel = "gemini-4-hydrogen-low"

// The fixed values that a scrub puts in a trace.
const (
	scrubbedDir     = "/work"
	scrubbedHome    = "/home/me"
	scrubbedSession = "sess-1"
)

// replay makes each process start of the test replay the next trace in
// files. In record mode, stdiorr runs the real command and writes the
// trace.
func replay(t *testing.T, scrubs []stdiorr.Scrub, files ...string) {
	t.Helper()
	old := acphook.Start
	t.Cleanup(func() { acphook.Start = old })
	acphook.Start = func(cmd *exec.Cmd) (cliproc.Pipes, error) {
		if len(files) == 0 {
			t.Errorf("agy: an unexpected process start")
			return cliproc.Pipes{}, exec.ErrNotFound
		}
		file := files[0]
		files = files[1:]
		p, err := stdiorr.Open(t, file, cmd, scrubs...)
		if err != nil {
			return cliproc.Pipes{}, err
		}
		return cliproc.Pipes{
			Stdin:  p.Stdin,
			Stdout: p.Stdout,
			Wait:   p.Wait,
			Kill:   p.Kill,
		}, nil
	}
}

// scrubDir replaces dir with a fixed value.
func scrubDir(dir, with string) stdiorr.Scrub {
	return func(line []byte) []byte {
		if dir == "" {
			return line
		}
		return bytes.ReplaceAll(line, []byte(dir), []byte(with))
	}
}

// sessionField matches the session ID of a line.
var sessionField = regexp.MustCompile(`"sessionId":"([^"]+)"`)

// scrubSession replaces the session ID of the CLI with a fixed value,
// in each place of each line. It learns the ID from the first line that
// has one.
func scrubSession() stdiorr.Scrub {
	var (
		mu sync.Mutex
		id []byte
	)
	return func(line []byte) []byte {
		mu.Lock()
		defer mu.Unlock()
		if id == nil {
			if m := sessionField.FindSubmatch(line); m != nil {
				id = bytes.Clone(m[1])
			}
		}
		if id == nil {
			return line
		}
		return bytes.ReplaceAll(line, id, []byte(scrubbedSession))
	}
}

// scrubMeta removes the _meta of a result, which holds the tier of the
// account.
func scrubMeta(line []byte) []byte {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(line, &m); err != nil {
		return line
	}
	var result map[string]json.RawMessage
	if err := json.Unmarshal(m["result"], &result); err != nil {
		return line
	}
	if _, ok := result["_meta"]; !ok {
		return line
	}
	delete(result, "_meta")
	data, err := json.Marshal(result)
	if err != nil {
		return line
	}
	m["result"] = data
	out, err := json.Marshal(m)
	if err != nil {
		return line
	}
	return out
}

// TestRecorded runs one short turn of the real CLI: the agent writes a
// file, the test approves the write, and the agent replies. Record it
// with `make record-cli AGENT=agy RUN=TestRecorded`. The account of the
// recording is on the free tier, with a weekly quota.
func TestRecorded(t *testing.T) {
	const trace = "testdata/TestRecorded.trace"
	dir := t.TempDir()
	home, _ := os.UserHomeDir()
	replay(t, []stdiorr.Scrub{
		scrubMeta,
		scrubSession(),
		// macOS reports a temporary directory under /private.
		scrubDir("/private"+dir, scrubbedDir),
		scrubDir(dir, scrubbedDir),
		scrubDir(home, scrubbedHome),
	}, trace)

	var asked []agent.ApprovalRequest
	var mu sync.Mutex
	r, err := Durable(context.Background(), agent.Config{
		SessionID: "s1",
		Dir:       dir,
		Model:     ai.Model{ID: recordedModel},
		Mode:      permission.Default,
		Approve: func(_ context.Context, req agent.ApprovalRequest) (agent.Decision, error) {
			mu.Lock()
			asked = append(asked, req)
			mu.Unlock()
			return agent.Decision{Allow: true}, nil
		},
	}, Env(apiKeyVar+"="))
	require.NoError(t, err)
	defer func() { _ = r.Close() }()

	var events []agent.Event
	s := r.Run(context.Background(), session.Text(
		"Create the file hi.txt in the current folder with the text hi. Then reply with the word done and nothing else.",
	))
	for ev, err := range s.Events() {
		if err != nil {
			break
		}
		events = append(events, ev)
	}
	msgs, err := s.Wait()

	require.NoError(t, err)
	emittest.CheckEvents(t, events)
	emittest.CheckState(t, r.Log(), r.State())
	require.NotEmpty(t, asked, "the write asks for approval")
	assert.Equal(t, tool.WriteFile, asked[0].Call.Name)
	assert.Contains(t, string(asked[0].Call.Input), "hi.txt", "the request has the input of the call")
	require.NotEmpty(t, msgs)
	var result string
	for _, m := range msgs {
		if m.Role == ai.RoleToolResult {
			result = m.Text()
		}
	}
	assert.Equal(t, "Changed /work/hi.txt", result, "the result of write_file is its diff, not its empty raw output")
	last := msgs[len(msgs)-1]
	assert.Equal(t, ai.RoleAssistant, last.Role)
	assert.Contains(t, strings.ToLower(last.Text()), "done")

	end, ok := events[len(events)-1].(agent.EventAgentEnd)
	require.True(t, ok)
	// The close ends the recording, so the trace is complete.
	require.NoError(t, r.Close())
	usage := promptUsage(t, trace)
	assert.Equal(t, usage.Total, usage.Input+usage.Output+usage.CacheRead+usage.CacheWrite,
		"the fields of the usage of ACP do not overlap")
	assert.Equal(t, ai.Usage{
		Input:      usage.Input,
		Output:     usage.Output,
		CacheRead:  usage.CacheRead,
		CacheWrite: usage.CacheWrite,
	}, end.Usage)
	for _, m := range msgs {
		if m.Role == ai.RoleAssistant {
			assert.NotZero(t, m.Usage, "each assistant message has usage")
		}
	}
	assert.NotEqual(t, end.Usage, last.Usage, "the last message does not get the usage of the whole turn")
}

// recordedUsage is the usage of the result of session/prompt.
type recordedUsage struct {
	Input      int `json:"inputTokens"`
	Output     int `json:"outputTokens"`
	CacheRead  int `json:"cachedReadTokens"`
	CacheWrite int `json:"cachedWriteTokens"`
	Total      int `json:"totalTokens"`
}

// promptUsage returns the usage of the last result with a stopReason in
// the trace file.
func promptUsage(t *testing.T, file string) recordedUsage {
	t.Helper()
	f, err := os.Open(filepath.Clean(file))
	require.NoError(t, err)
	defer f.Close()
	var (
		usage recordedUsage
		found bool
	)
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 16<<20)
	for sc.Scan() {
		line, ok := strings.CutPrefix(sc.Text(), "< ")
		if !ok {
			continue
		}
		var m struct {
			Result struct {
				StopReason string         `json:"stopReason"`
				Usage      *recordedUsage `json:"usage"`
			} `json:"result"`
		}
		if json.Unmarshal([]byte(line), &m) != nil || m.Result.StopReason == "" || m.Result.Usage == nil {
			continue
		}
		usage = *m.Result.Usage
		found = true
	}
	require.NoError(t, sc.Err())
	require.True(t, found, "the trace has the result of session/prompt")
	return usage
}
