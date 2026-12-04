package agy

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
)

// signedIn and signedOut are the outputs of `agy models` 1.5.24.
const (
	signedIn = `echo 'Fetching available models...'
printf 'gemini-4-hydrogen-low\tGemini 4 Hydrogen (Low)\n'`
	signedOut = `echo 'Fetching available models...'
echo 'Error: Please sign in to view available models. Launch the CLI without arguments to sign in.'
exit 1`
)

func TestDriverCheck(t *testing.T) {
	tests := []struct {
		name   string
		models string
		env    []string
		want   agent.Status
	}{
		{
			name:   "an account",
			models: signedIn,
			want: agent.Status{
				Version:  "1.5.24",
				LoggedIn: true,
				Method:   agent.AuthSubscription,
			},
		},
		{
			name:   "an API key",
			models: signedIn,
			env:    []string{"GEMINI_API_KEY=k"},
			want: agent.Status{
				Version:  "1.5.24",
				LoggedIn: true,
				Method:   agent.AuthAPIKey,
			},
		},
		{
			name:   "no account",
			models: signedOut,
			want:   agent.Status{Version: "1.5.24"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(apiKeyVar, "")
			bin := fakeCLI(t, `case "$1" in
--version) echo '1.5.24' ;;
models) `+tt.models+` ;;
esac`)
			c, ok := Driver(Binary(bin), Env(tt.env...)).(agent.Checker)
			require.True(t, ok, "the driver implements agent.Checker")

			got, err := c.Check(t.Context())

			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestDriverCheckFails(t *testing.T) {
	tests := []struct {
		name   string
		binary func(t *testing.T) string
		wantIs error
		want   string
	}{
		{
			name: "no binary",
			binary: func(t *testing.T) string {
				return t.TempDir() + "/agy"
			},
			wantIs: agent.ErrNotInstalled,
		},
		{
			name: "a list that fails for another reason",
			binary: func(t *testing.T) string {
				return fakeCLI(t, `case "$1" in
--version) echo '1.5.24' ;;
models) echo 'Error: network down' >&2; exit 2 ;;
esac`)
			},
			want: "network down",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := Driver(Binary(tt.binary(t))).(agent.Checker)

			_, err := c.Check(t.Context())

			require.Error(t, err)
			if tt.wantIs != nil {
				assert.ErrorIs(t, err, tt.wantIs)
			}
			assert.ErrorContains(t, err, tt.want)
		})
	}
}

func TestDriverLogin(t *testing.T) {
	bin := fakeCLI(t, `echo "$@ $AGY_TEST"`)
	l, ok := Driver(Binary(bin), Env("AGY_TEST=1")).(agent.Loginer)
	require.True(t, ok, "the driver implements agent.Loginer")

	out, err := l.Login(t.Context()).Output()

	require.NoError(t, err)
	assert.Equal(t, "acp --login 1\n", string(out))
}
