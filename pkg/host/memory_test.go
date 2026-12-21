package host_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/host"
	"github.com/sonnes/gopi/pkg/memory"
	"github.com/sonnes/gopi/pkg/plugin"
	"github.com/sonnes/gopi/pkg/session"
)

// writeMemory writes text to the entry file of the memory folder dir.
func writeMemory(t *testing.T, dir, text string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	path := filepath.Join(dir, memory.DefaultEntryFile)
	require.NoError(t, os.WriteFile(path, []byte(text), 0o644))
}

// firstLines returns the first line of each entry, so a test reads
// the <user-memory> tag without its body.
func firstLines(entries []string) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		line, _, _ := strings.Cut(e, "\n")
		out = append(out, line)
	}
	return out
}

func TestTheMemoryOfEachPersonFollowsTheFileAndTheCompactions(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	users := filepath.Join(root, "users")
	writeMemory(t, project, "- Use make test.\n")
	writeMemory(t, filepath.Join(users, "ravi"), "- Ravi likes rebase.\n")
	writeMemory(t, filepath.Join(users, "sam"), "- Sam likes tabs.\n")
	mem := memory.Plugin(memory.Options{
		Folders: func(plugin.Session) []memory.Folder {
			return []memory.Folder{{Name: "project", Path: project}}
		},
		User: func(u session.Actor) memory.Folder {
			return memory.Folder{Name: "user", Path: filepath.Join(users, u.ID)}
		},
	})
	f := newFixture(t, host.Plugins(mem), host.Compaction(summaryCompactor{}))
	f.create(t, host.Config{ID: "s1"})
	_, events := f.watch(t)

	f.sendBy(t, events, "s1", ravi, "fix the test")
	f.sendBy(t, events, "s1", ravi, "and the docs")
	f.sendBy(t, events, "s1", sam, "add a case")
	writeMemory(t, filepath.Join(users, "ravi"), "- Ravi likes merge.\n")
	f.sendBy(t, events, "s1", ravi, "go on")
	require.NoError(t, f.h.Compact(context.Background(), "s1", ""))
	runEnd(t, events)
	f.sendBy(t, events, "s1", sam, "one more")

	entries := f.userEntries(t, "s1")
	ravin := `memory: <user-memory person="Ravi" id="ravi" path="` + filepath.Join(users, "ravi") + `" entry="MEMORY.md">`
	samn := `memory: <user-memory person="Sam" id="sam" path="` + filepath.Join(users, "sam") + `" entry="MEMORY.md">`
	assert.Equal(t, []string{
		ravin,
		"ravi: fix the test",
		"ravi: and the docs",
		samn,
		"sam: add a case",
		ravin,
		"ravi: go on",
		samn,
		"sam: one more",
	}, firstLines(entries), "a memory loads at the first input of a person, after a change of the file, and after a compaction")
	assert.Contains(t, entries[5], "- Ravi likes merge.")

	c := f.lastConfig(t)
	assert.True(t, c.NoNativeMemory)
	assert.Contains(t, c.AddDirs, project)
	sections, err := c.Sections(context.Background())
	require.NoError(t, err)
	require.NotEmpty(t, sections)
	last := sections[len(sections)-1]
	assert.Equal(t, memory.SectionName, last.Name)
	assert.Contains(t, last.Text, "- Use make test.")
}
