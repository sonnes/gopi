package codex

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestShellScript(t *testing.T) {
	tests := []struct {
		name    string
		command string
		want    string
	}{
		{
			name:    "a single-quoted script of zsh",
			command: "/bin/zsh -lc 'rm b.txt'",
			want:    "rm b.txt",
		},
		{
			name:    "a script of bash with -c",
			command: "bash -c ls",
			want:    "ls",
		},
		{
			name:    "a double-quoted script with escapes",
			command: `/bin/bash -lc "echo \"hi\" \$HOME"`,
			want:    `echo "hi" $HOME`,
		},
		{
			name:    "a script with a quote in it",
			command: `/bin/zsh -lc 'echo it'"'"'s'`,
			want:    "echo it's",
		},
		{
			name:    "a command with no wrapper",
			command: "rm -rf /tmp/x",
			want:    "rm -rf /tmp/x",
		},
		{
			name:    "a wrapper with a second argument",
			command: "/bin/zsh -lc 'rm b.txt' extra",
			want:    "/bin/zsh -lc 'rm b.txt' extra",
		},
		{
			name:    "a quote that does not close",
			command: "/bin/zsh -lc 'rm b.txt",
			want:    "/bin/zsh -lc 'rm b.txt",
		},
		{
			name:    "a program that is not a shell",
			command: "python3 -c 'print(1)'",
			want:    "python3 -c 'print(1)'",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, shellScript(tt.command))
		})
	}
}
