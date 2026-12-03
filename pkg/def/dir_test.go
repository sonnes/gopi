package def_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/def"
)

// writeFiles writes each file of files under dir, with its folders.
func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		path := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(text), 0o644))
	}
}

// readFile reads a support file of s.
func readFile(s def.Skill, name string) ([]byte, error) {
	return fs.ReadFile(s.Files, name)
}

func TestDirReadsTheDefinitionsOfAFolder(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"agents/reviewer.md":       "---\nname: reviewer\ndescription: Review a diff.\n---\nRead the diff.\n",
		"skills/deploy/SKILL.md":   "---\ndescription: Deploy the service.\n---\nRun make deploy.\n",
		"skills/deploy/scripts/go": "make deploy\n",
		"skills/bad/SKILL.md":      "no frontmatter\n",
	})

	set, err := def.Dir("project", dir).Load(t.Context())
	require.NoError(t, err)

	require.Len(t, set.Agents, 1)
	assert.Equal(t, "reviewer", set.Agents[0].Name)
	assert.Equal(t, "project", set.Agents[0].Scope)
	assert.Equal(t, filepath.Join(dir, "agents", "reviewer.md"), set.Agents[0].Path)

	require.Len(t, set.Skills, 1)
	assert.Equal(t, "deploy", set.Skills[0].Name)
	assert.Equal(t, "project", set.Skills[0].Scope)
	assert.Equal(t, filepath.Join(dir, "skills", "deploy", "SKILL.md"), set.Skills[0].Path)
	got, err := readFile(set.Skills[0], "scripts/go")
	require.NoError(t, err)
	assert.Equal(t, "make deploy\n", string(got))

	badPath := filepath.Join(dir, "skills", "bad", "SKILL.md")
	assert.Equal(t, []string{badPath}, fileErrorPaths(t, set.Errors))
}

func TestDirThatDoesNotExistGivesNothing(t *testing.T) {
	set, err := def.Dir("project", filepath.Join(t.TempDir(), "missing")).Load(t.Context())

	require.NoError(t, err)
	assert.Equal(t, def.Set{}, set)
}

func TestDirReadsAFolderThatAppearsLater(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "later")
	d := def.Dir("project", dir)

	set, err := d.Load(t.Context())
	require.NoError(t, err)
	assert.Empty(t, set.Skills)

	writeFiles(t, dir, map[string]string{"skills/deploy/SKILL.md": "---\ndescription: Deploy.\n---\nRun it.\n"})
	set, err = d.Load(t.Context())
	require.NoError(t, err)
	assert.Len(t, set.Skills, 1)
}

func TestDirDoesNotFollowALinkOutOfTheFolder(t *testing.T) {
	outside := t.TempDir()
	writeFiles(t, outside, map[string]string{"secret": "token\n"})
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"skills/deploy/SKILL.md": "---\ndescription: Deploy.\n---\nRun it.\n",
	})
	link := filepath.Join(dir, "skills", "deploy", "secret")
	require.NoError(t, os.Symlink(filepath.Join(outside, "secret"), link))

	set, err := def.Dir("project", dir).Load(t.Context())
	require.NoError(t, err)
	require.Len(t, set.Skills, 1)
	_, err = readFile(set.Skills[0], "secret")
	assert.Error(t, err)
}

func TestDirFollowsLinkedFoldersOutOfTheFolder(t *testing.T) {
	shared := t.TempDir()
	writeFiles(t, shared, map[string]string{
		"agents/reviewer.md":       "---\nname: reviewer\ndescription: Review a diff.\n---\nRead the diff.\n",
		"skills/deploy/SKILL.md":   "---\ndescription: Deploy.\n---\nRun it.\n",
		"skills/deploy/scripts/go": "make deploy\n",
	})
	dir := t.TempDir()
	require.NoError(t, os.Symlink(filepath.Join(shared, "agents"), filepath.Join(dir, "agents")))
	require.NoError(t, os.Symlink(filepath.Join(shared, "skills"), filepath.Join(dir, "skills")))

	set, err := def.Dir("user", dir).Load(t.Context())
	require.NoError(t, err)

	assert.Empty(t, set.Errors)
	require.Len(t, set.Agents, 1)
	assert.Equal(t, "reviewer", set.Agents[0].Name)
	require.Len(t, set.Skills, 1)
	assert.Equal(t, "deploy", set.Skills[0].Name)
	got, err := readFile(set.Skills[0], "scripts/go")
	require.NoError(t, err)
	assert.Equal(t, "make deploy\n", string(got))
}

func TestDirFollowsALinkedSkillFolderAndAgentFile(t *testing.T) {
	shared := t.TempDir()
	writeFiles(t, shared, map[string]string{
		"reviewer.md":       "---\nname: reviewer\ndescription: Review a diff.\n---\nRead the diff.\n",
		"deploy/SKILL.md":   "---\ndescription: Deploy.\n---\nRun it.\n",
		"deploy/scripts/go": "make deploy\n",
	})
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "agents"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "skills"), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(shared, "reviewer.md"), filepath.Join(dir, "agents", "reviewer.md")))
	require.NoError(t, os.Symlink(filepath.Join(shared, "deploy"), filepath.Join(dir, "skills", "deploy")))

	set, err := def.Dir("user", dir).Load(t.Context())
	require.NoError(t, err)

	require.Len(t, set.Agents, 1)
	require.Len(t, set.Skills, 1)
	got, err := readFile(set.Skills[0], "scripts/go")
	require.NoError(t, err)
	assert.Equal(t, "make deploy\n", string(got))
}

func TestDirDoesNotLoopOnALinkToAFolderAbove(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"agents/reviewer.md": "---\nname: reviewer\ndescription: Review a diff.\n---\nRead the diff.\n",
	})
	require.NoError(t, os.Symlink(filepath.Join(dir, "agents"), filepath.Join(dir, "agents", "loop")))

	set, err := def.Dir("user", dir).Load(t.Context())
	require.NoError(t, err)

	require.Len(t, set.Agents, 1)
}

func TestDirDoesNotLoopOnALinkInTheSkillsFolder(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"skills/group/deploy/SKILL.md": "---\ndescription: Deploy.\n---\nRun it.\n",
	})
	require.NoError(t, os.Symlink(filepath.Join(dir, "skills"), filepath.Join(dir, "skills", "group", "loop")))

	set, err := def.Dir("user", dir).Load(t.Context())
	require.NoError(t, err)

	assert.Equal(t, []string{"deploy"}, skillNames(set.Skills))
	assert.Equal(t, filepath.Join(dir, "skills", "group", "deploy", "SKILL.md"), set.Skills[0].Path)
}
