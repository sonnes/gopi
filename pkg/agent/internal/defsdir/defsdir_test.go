package defsdir_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent/internal/defsdir"
	"github.com/sonnes/gopi/pkg/def"
)

// someDefs is a set with one skill and one agent.
var someDefs = def.Set{
	Skills: []def.Skill{{Name: "deploy", Description: "D.", Body: "Deploy it."}},
	Agents: []def.Agent{{Name: "reviewer", Description: "D.", Prompt: "Review it."}},
}

// encoder writes each skill and agent in the format of [def.FS].
type encoder struct{ name string }

func (e encoder) Name() string { return e.name }

func (e encoder) Files(set def.Set) (map[string]defsdir.File, error) {
	files := map[string]defsdir.File{}
	if err := defsdir.AddSkills(files, "skills", set.Skills); err != nil {
		return nil, err
	}
	if err := defsdir.AddAgents(files, "agents", set.Agents); err != nil {
		return nil, err
	}
	return files, nil
}

// useTemp gives the test its own temporary directory.
func useTemp(t *testing.T) {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
}

// makeWritable lets t.TempDir remove the read-only folders of dir.
func makeWritable(t *testing.T, dir string) {
	t.Helper()
	t.Cleanup(func() {
		_ = filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
			if err == nil && e.IsDir() {
				_ = os.Chmod(path, 0o755)
			}
			return nil
		})
	})
}

func write(t *testing.T, set def.Set, enc defsdir.Encoder) string {
	t.Helper()
	dir, err := defsdir.Write(set, enc)
	require.NoError(t, err)
	makeWritable(t, filepath.Dir(dir))
	return dir
}

func TestWrite_WritesTheFilesOfTheEncoder(t *testing.T) {
	useTemp(t)

	dir := write(t, someDefs, encoder{"test"})

	set, err := def.Dir("written", dir).Load(t.Context())
	require.NoError(t, err)
	require.Len(t, set.Skills, 1)
	assert.Equal(t, "Deploy it.", set.Skills[0].Body)
	require.Len(t, set.Agents, 1)
	assert.Equal(t, "Review it.", set.Agents[0].Prompt)
}

func TestWrite_TheSameContentGivesTheSameFolder(t *testing.T) {
	useTemp(t)

	first := write(t, someDefs, encoder{"test"})
	second := write(t, someDefs, encoder{"test"})

	assert.Equal(t, first, second)
}

func TestWrite_NewContentGivesANewFolder(t *testing.T) {
	useTemp(t)
	edited := someDefs
	edited.Skills = []def.Skill{{Name: "deploy", Description: "D.", Body: "Deploy it now."}}

	first := write(t, someDefs, encoder{"test"})
	second := write(t, edited, encoder{"test"})
	other := write(t, someDefs, encoder{"other"})

	assert.NotEqual(t, first, second)
	assert.NotEqual(t, first, other, "the name of the encoder is in the hash")
	assert.DirExists(t, first, "a session that uses the old folder keeps it")
}

func TestWrite_TwoWritersGetOneFolder(t *testing.T) {
	useTemp(t)
	const writers = 8

	var wg sync.WaitGroup
	dirs := make([]string, writers)
	errs := make([]error, writers)
	for i := range writers {
		wg.Go(func() {
			dirs[i], errs[i] = defsdir.Write(someDefs, encoder{"test"})
		})
	}
	wg.Wait()

	for i := range writers {
		require.NoError(t, errs[i])
		assert.Equal(t, dirs[0], dirs[i])
	}
	makeWritable(t, filepath.Dir(dirs[0]))
	entries, err := os.ReadDir(filepath.Dir(dirs[0]))
	require.NoError(t, err)
	assert.Len(t, entries, 1, "no temporary folder stays")
}

func TestWrite_TheFilesAreReadOnly(t *testing.T) {
	useTemp(t)

	dir := write(t, someDefs, encoder{"test"})

	skill := filepath.Join(dir, "skills", "deploy", "SKILL.md")
	info, err := os.Stat(skill)
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o444), info.Mode().Perm())
	info, err = os.Stat(filepath.Dir(skill))
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o555), info.Mode().Perm())
	assert.Error(t, os.WriteFile(skill, []byte("edit"), 0o644))
}

func TestWrite_KeepsAScriptExecutable(t *testing.T) {
	useTemp(t)
	files := map[string]defsdir.File{"bin/run.sh": {Data: []byte("#!/bin/sh\n"), Exec: true}}

	dir := write(t, someDefs, fixed{files})

	info, err := os.Stat(filepath.Join(dir, "bin", "run.sh"))
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o555), info.Mode().Perm())
}

func TestWrite_RemovesAnOldFolder(t *testing.T) {
	useTemp(t)
	root := filepath.Join(os.TempDir(), "gopi-defs")
	old := filepath.Join(root, "test-old")
	recent := filepath.Join(root, "test-recent")
	require.NoError(t, os.MkdirAll(filepath.Join(old, "skills"), 0o755))
	require.NoError(t, os.MkdirAll(recent, 0o755))
	require.NoError(t, os.Chmod(old, 0o555))
	week := time.Now().Add(-8 * 24 * time.Hour)
	require.NoError(t, os.Chtimes(old, week, week))

	write(t, someDefs, encoder{"test"})

	assert.NoDirExists(t, old, "no use touched it for 7 days")
	assert.DirExists(t, recent)
}

func TestWrite_UsingAFolderKeepsIt(t *testing.T) {
	useTemp(t)
	dir := write(t, someDefs, encoder{"test"})
	week := time.Now().Add(-8 * 24 * time.Hour)
	require.NoError(t, os.Chtimes(dir, week, week))

	again := write(t, someDefs, encoder{"test"})

	info, err := os.Stat(again)
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now(), info.ModTime(), time.Hour, "each use touches the folder")
}

func TestWrite_AnEmptySetGivesNoFolder(t *testing.T) {
	useTemp(t)

	dir, err := defsdir.Write(def.Set{}, encoder{"test"})

	require.NoError(t, err)
	assert.Empty(t, dir)
	assert.NoDirExists(t, filepath.Join(os.TempDir(), "gopi-defs"))
}

// fixed is an encoder that gives the same files for each set.
type fixed struct{ files map[string]defsdir.File }

func (fixed) Name() string { return "fixed" }

func (f fixed) Files(def.Set) (map[string]defsdir.File, error) { return f.files, nil }

func TestWrite_FailsOnAPathThatLeavesTheFolder(t *testing.T) {
	tests := []string{"../evil", "/etc/evil", ""}
	for _, path := range tests {
		t.Run(path, func(t *testing.T) {
			useTemp(t)

			_, err := defsdir.Write(someDefs, fixed{map[string]defsdir.File{path: {}}})

			assert.ErrorContains(t, err, "is not a local path")
		})
	}
}

// A name comes from a file of a folder that a person can clone, so it
// must not write outside the folder.
func TestAdd_FailsOnANameThatLeavesTheFolder(t *testing.T) {
	files := map[string]defsdir.File{}

	err := defsdir.AddAgents(files, "agents", []def.Agent{{Name: "../evil", Description: "E."}})
	assert.ErrorContains(t, err, "../evil")
	err = defsdir.AddSkills(files, "skills", []def.Skill{{Name: "../evil-skill", Description: "E."}})
	assert.ErrorContains(t, err, "../evil-skill")

	assert.Empty(t, files)
}

func TestCheckName(t *testing.T) {
	tests := []struct {
		name string
		ok   bool
	}{
		{name: "deploy", ok: true},
		{name: "ops:deploy", ok: true},
		{name: ""},
		{name: "."},
		{name: ".."},
		{name: "a/b"},
		{name: `a\b`},
		{name: "/abs"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := defsdir.CheckName(tt.name)
			if tt.ok {
				assert.NoError(t, err)
				return
			}
			assert.Error(t, err)
		})
	}
}

func TestWrite_FailsOnAnUnsafeFolder(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, root, folder string)
	}{
		{
			name: "a root that each user can write",
			setup: func(t *testing.T, root, _ string) {
				require.NoError(t, os.Mkdir(root, 0o700))
				require.NoError(t, os.Chmod(root, 0o777))
			},
		},
		{
			name: "a root that is a symbolic link",
			setup: func(t *testing.T, root, _ string) {
				require.NoError(t, os.Symlink(t.TempDir(), root))
			},
		},
		{
			name: "a folder that is a symbolic link",
			setup: func(t *testing.T, root, folder string) {
				require.NoError(t, os.Mkdir(root, 0o700))
				require.NoError(t, os.Symlink(t.TempDir(), folder))
			},
		},
	}
	useTemp(t)
	name := filepath.Base(write(t, someDefs, encoder{"test"}))
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			useTemp(t)
			root := filepath.Join(os.TempDir(), "gopi-defs")
			tt.setup(t, root, filepath.Join(root, name))

			_, err := defsdir.Write(someDefs, encoder{"test"})

			var unsafe *defsdir.UnsafeFolderError
			require.ErrorAs(t, err, &unsafe)
			assert.NotEmpty(t, unsafe.Path)
		})
	}
}
