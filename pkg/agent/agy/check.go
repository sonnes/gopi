package agy

import (
	"bytes"
	"context"
	"errors"
	"os/exec"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/agent/internal/cliproc"
)

// signInText is in the output of `agy models` 1.5.24 when no account is
// signed in.
var signInText = []byte("Please sign in")

// Check runs `agy --version` and `agy models`, with the binary and the
// environment of the driver. agy has no status command, so a list of
// the models shows that an account is signed in. A list that asks for a
// sign-in gives LoggedIn false and no error. The method is the API key
// if GEMINI_API_KEY is set, and the subscription of the Google account
// otherwise. agy does not print the plan or the email.
func (d driver) Check(ctx context.Context) (agent.Status, error) {
	env := d.opts.environ()
	out, stderr, err := cliproc.Command(ctx, d.opts.binary, env, "--version")
	if err != nil {
		return agent.Status{}, cliproc.CheckErr(cliName, err, stderr)
	}
	status := agent.Status{Version: cliproc.Version(out)}

	out, stderr, err = cliproc.Command(ctx, d.opts.binary, env, "models")
	var exitErr *exec.ExitError
	signedOut := errors.As(err, &exitErr) &&
		(bytes.Contains(out, signInText) || bytes.Contains(stderr, signInText))
	if signedOut {
		return status, nil
	}
	if err != nil {
		return status, cliproc.CheckErr(cliName, err, stderr)
	}
	status.LoggedIn = true
	status.Method = agent.AuthSubscription
	if authMethod(env) == authAPIKey {
		status.Method = agent.AuthAPIKey
	}
	return status, nil
}
