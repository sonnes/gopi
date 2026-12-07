package codex

import (
	"path/filepath"
	"slices"
	"strings"
)

// shells are the programs whose -c or -lc script [shellScript] reads.
var shells = []string{"bash", "sh", "zsh"}

// shellFlags are the flags before the script of a shell.
var shellFlags = []string{"-c", "-lc"}

// shellScript returns the script of command if command is a shell that
// runs one script, such as /bin/zsh -lc 'rm b.txt'. Codex runs each
// command of the model in this wrapper, and a rule of gopi, such as
// Bash(rm *), reads the command of the model. For any other command,
// or a script that does not parse, shellScript returns command.
func shellScript(command string) string {
	program, rest, ok := strings.Cut(command, " ")
	if !ok || !slices.Contains(shells, filepath.Base(program)) {
		return command
	}
	flag, word, ok := strings.Cut(rest, " ")
	if !ok || !slices.Contains(shellFlags, flag) {
		return command
	}
	script, ok := shellWord(word)
	if !ok {
		return command
	}
	return script
}

// shellWord returns the value of s if s is one word of the POSIX shell:
// unquoted text, single-quoted text, and double-quoted text, with no
// space outside the quotes. ok is false for any other s.
func shellWord(s string) (word string, ok bool) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '\'':
			end := strings.IndexByte(s[i+1:], '\'')
			if end < 0 {
				return "", false
			}
			b.WriteString(s[i+1 : i+1+end])
			i += end + 1
		case '"':
			n, ok := doubleQuoted(s[i+1:], &b)
			if !ok {
				return "", false
			}
			i += n + 1
		case '\\':
			if i+1 == len(s) {
				return "", false
			}
			i++
			b.WriteByte(s[i])
		case ' ', '\t', '\n':
			return "", false
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), true
}

// doubleQuoted writes to b the value of the double-quoted text at the
// start of s, up to its closing quote. It returns the index of the
// closing quote in s. A backslash escapes only $, `, ", \, and a
// newline, as in the POSIX shell.
func doubleQuoted(s string, b *strings.Builder) (end int, ok bool) {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			return i, true
		case c == '\\' && i+1 < len(s) && strings.IndexByte("$`\"\\\n", s[i+1]) >= 0:
			i++
			b.WriteByte(s[i])
		default:
			b.WriteByte(c)
		}
	}
	return 0, false
}
