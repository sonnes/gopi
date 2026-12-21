package memory_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/memory"
)

// writeFile writes text to the file name in dir.
func writeFile(t *testing.T, dir, name, text string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644))
}

func TestFolderRead(t *testing.T) {
	tests := []struct {
		name    string
		file    string
		text    string
		folder  memory.Folder
		want    string
		wantCut bool
	}{
		{
			name: "a short file",
			file: memory.DefaultEntryFile,
			text: "- one\n- two\n",
			want: "- one\n- two\n",
		},
		{
			name:    "more lines than MaxLines",
			file:    memory.DefaultEntryFile,
			text:    "a\nb\nc\nd\n",
			folder:  memory.Folder{MaxLines: 2},
			want:    "a\nb\n",
			wantCut: true,
		},
		{
			name:    "more bytes than MaxBytes cuts at the last line that fits",
			file:    memory.DefaultEntryFile,
			text:    "abc\ndef\nghi\n",
			folder:  memory.Folder{MaxBytes: 9},
			want:    "abc\ndef\n",
			wantCut: true,
		},
		{
			name:    "one long line cuts before a multi-byte character",
			file:    memory.DefaultEntryFile,
			text:    "ab€cd",
			folder:  memory.Folder{MaxBytes: 4},
			want:    "ab",
			wantCut: true,
		},
		{
			name:    "bytes that are not UTF-8 become the replacement character",
			file:    memory.DefaultEntryFile,
			text:    "a\xffb",
			want:    "a�b",
			wantCut: false,
		},
		{
			name:   "a custom EntryFile",
			file:   "NOTES.md",
			text:   "notes",
			folder: memory.Folder{EntryFile: "NOTES.md"},
			want:   "notes",
		},
		{
			name: "no entry file",
			file: "OTHER.md",
			text: "other",
			want: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, tt.file, tt.text)
			f := tt.folder
			f.Path = dir

			got, cut, err := f.Read()

			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantCut, cut)
		})
	}
}

func TestFolderReadUsesTheDefaults(t *testing.T) {
	dir := t.TempDir()
	lines := strings.Repeat("x\n", memory.DefaultMaxLines+1)
	writeFile(t, dir, memory.DefaultEntryFile, lines)

	got, cut, err := memory.Folder{Path: dir}.Read()

	require.NoError(t, err)
	assert.True(t, cut)
	assert.Equal(t, memory.DefaultMaxLines, strings.Count(got, "\n"))

	big := strings.Repeat("y", memory.DefaultMaxBytes+1)
	writeFile(t, dir, memory.DefaultEntryFile, big)

	got, cut, err = memory.Folder{Path: dir}.Read()

	require.NoError(t, err)
	assert.True(t, cut)
	assert.Len(t, got, memory.DefaultMaxBytes)
}

func TestSection(t *testing.T) {
	global := t.TempDir()
	project := t.TempDir()
	writeFile(t, global, memory.DefaultEntryFile, "- [style](style.md) Short sentences.\n")

	got, err := memory.Section(
		t.Context(),
		memory.Folder{Name: "global", Path: global, ReadOnly: true},
		memory.Folder{Name: "project", Path: project, MaxLines: 1},
	)

	require.NoError(t, err)
	assert.Equal(t, memory.SectionName, got.Name)
	assert.Contains(t, got.Text, `<folder name="global" path="`+global+`" entry="MEMORY.md" readonly>`)
	assert.Contains(t, got.Text, "- [style](style.md) Short sentences.")
	assert.Contains(t, got.Text, `<folder name="project" path="`+project+`" entry="MEMORY.md">`)
	assert.Contains(t, got.Text, "MEMORY.md is empty.")
	assert.Less(t, strings.Index(got.Text, "global"), strings.Index(got.Text, "project"), "the folders keep their order")
}

func TestSectionTellsTheModelToShortenACutFile(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, memory.DefaultEntryFile, "a\nb\nc\n")

	got, err := memory.Section(t.Context(), memory.Folder{Name: "project", Path: dir, MaxLines: 2})

	require.NoError(t, err)
	assert.Contains(t, got.Text, "a\nb\n")
	assert.NotContains(t, got.Text, "c\n")
	assert.Contains(t, got.Text, "MEMORY.md is over 2 lines or")
}
