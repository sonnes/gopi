package agy

import (
	"context"
	"os/exec"

	"github.com/sonnes/gopi/pkg/agent/internal/cliproc"
)

// Login returns `agy acp --login`, with the binary and the environment
// of the driver. It signs in with Google and exits. The ACP server and
// print mode use the same saved account.
func (d driver) Login(ctx context.Context) *exec.Cmd {
	return cliproc.LoginCmd(ctx, d.opts.binary, d.opts.environ(), acpArg, "--login")
}
