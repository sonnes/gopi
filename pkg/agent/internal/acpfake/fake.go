// Package acpfake is an ACP agent in memory for the tests of the ACP
// drivers. Only tests import it, so a program that uses a driver does
// not link the testing packages.
package acpfake

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/internal/acphook"
	"github.com/sonnes/gopi/pkg/agent/internal/cliproc"
	"github.com/sonnes/gopi/pkg/def"
	"github.com/sonnes/gopi/pkg/session"
)

// Fake is an ACP agent in memory for a test. It answers initialize,
// authenticate, session/new, session/resume, session/fork, and
// session/prompt, and it keeps the params of each session/new. Each
// prompt sends one available_commands_update with Commands, and then
// ends. A test reads the params to find
// what the client gave the agent, such as the folder of the skills.
type Fake struct {
	// Commands are the names of the commands that each prompt lists.
	// The default is no command.
	Commands []string

	mu   sync.Mutex
	news []SessionParams
	cmds []*exec.Cmd
}

// SessionParams are the params of a session/new that a [Fake] keeps.
type SessionParams struct {
	Cwd                   string   `json:"cwd"`
	AdditionalDirectories []string `json:"additionalDirectories"`
}

// UseFake makes each process start of the test start a [Fake], and
// returns it.
func UseFake(t *testing.T) *Fake {
	t.Helper()
	f := &Fake{}
	old := acphook.Start
	t.Cleanup(func() { acphook.Start = old })
	acphook.Start = func(cmd *exec.Cmd) (cliproc.Pipes, error) {
		f.mu.Lock()
		f.cmds = append(f.cmds, cmd)
		f.mu.Unlock()
		return f.start(), nil
	}
	return f
}

// SkillFile is the SkillFile of a [drivertest.Suite] for a driver over
// ACP. It runs r on a [Fake], and returns the path of the SKILL.md file
// of the skill name in the last additional folder of the session, or
// "" if the session has no additional folder. The folder of the skills
// of the agent is ".agents/skills".
//
// [drivertest.Suite]: github.com/sonnes/gopi/pkg/agent/internal/drivertest.Suite
func SkillFile(t *testing.T, r agent.Runner, name string) string {
	t.Helper()
	fake := UseFake(t)
	_, err := r.Run(context.Background(), session.Text("Hi.")).Wait()
	require.NoError(t, err)
	news := fake.News()
	if len(news) == 0 {
		return ""
	}
	dirs := news[len(news)-1].AdditionalDirectories
	if len(dirs) == 0 {
		return ""
	}
	return filepath.Join(dirs[len(dirs)-1], ".agents", "skills", name, def.SkillFile)
}

// Command is the Command of a [drivertest.Suite] for a driver over ACP.
// It runs r on a [Fake], and returns the command of the first start.
//
// [drivertest.Suite]: github.com/sonnes/gopi/pkg/agent/internal/drivertest.Suite
func Command(t *testing.T, r agent.Runner) *exec.Cmd {
	t.Helper()
	fake := UseFake(t)
	_, err := r.Run(context.Background(), session.Text("Hi.")).Wait()
	require.NoError(t, err)
	cmds := fake.Cmds()
	require.NotEmpty(t, cmds, "the run starts the agent")
	return cmds[0]
}

// Cmds returns the command of each start, in order.
func (f *Fake) Cmds() []*exec.Cmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*exec.Cmd(nil), f.cmds...)
}

// News returns the params of each session/new, in order.
func (f *Fake) News() []SessionParams {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]SessionParams(nil), f.news...)
}

// fakeSession is the session ID of each session of a [Fake].
const fakeSession = "fake-session"

// start starts one process of the agent.
func (f *Fake) start() cliproc.Pipes {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer outW.Close()
		sc := bufio.NewScanner(inR)
		for sc.Scan() {
			for _, line := range f.answer(sc.Bytes()) {
				if _, err := outW.Write(append(line, '\n')); err != nil {
					return
				}
			}
		}
		// The input ends when the client closes it, so the error of the
		// scan is not a failure of the agent.
		_ = sc.Err()
	}()
	stop := func() error {
		inW.Close()
		outR.Close()
		return nil
	}
	return cliproc.Pipes{
		Stdin:  inW,
		Stdout: outR,
		Wait: func() error {
			<-done
			return nil
		},
		Kill: stop,
	}
}

// answer returns the lines that answer the line of the client: the
// notifications, then the response. A notification of the client gets
// no line.
func (f *Fake) answer(line []byte) [][]byte {
	var m struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if json.Unmarshal(line, &m) != nil || len(m.ID) == 0 || m.Method == "" {
		return nil
	}
	var lines [][]byte
	var result any = map[string]any{}
	switch m.Method {
	case "initialize":
		result = map[string]any{"protocolVersion": 1}
	case "session/new", "session/resume", "session/fork":
		if m.Method == "session/new" {
			var p SessionParams
			_ = json.Unmarshal(m.Params, &p)
			f.mu.Lock()
			f.news = append(f.news, p)
			f.mu.Unlock()
		}
		result = map[string]any{"sessionId": fakeSession}
	case "session/prompt":
		lines = append(lines, f.commands())
		result = map[string]any{"stopReason": "end_turn"}
	}
	out, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      m.ID,
		"result":  result,
	})
	if err != nil {
		return nil
	}
	return append(lines, out)
}

// commands returns the available_commands_update of Commands.
func (f *Fake) commands() []byte {
	list := make([]map[string]string, 0, len(f.Commands))
	for _, name := range f.Commands {
		list = append(list, map[string]string{"name": name})
	}
	out, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  "session/update",
		"params": map[string]any{
			"sessionId": fakeSession,
			"update": map[string]any{
				"sessionUpdate":     "available_commands_update",
				"availableCommands": list,
			},
		},
	})
	return out
}
