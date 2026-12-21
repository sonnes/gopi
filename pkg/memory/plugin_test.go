package memory_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/memory"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/plugin"
	"github.com/sonnes/gopi/pkg/session"
)

var (
	ravi = session.User("ravi", "Ravi")
	sam  = session.User("sam", "Sam <dev>")
)

// tempDir returns a temporary folder with no symlink in its path, so a
// folder in it has one Allow rule.
func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	return dir
}

// userFolders returns an Options.User that gives each person the folder
// root/<id>.
func userFolders(root string) func(session.Actor) memory.Folder {
	return func(u session.Actor) memory.Folder {
		return memory.Folder{
			Name: "user",
			Path: filepath.Join(root, u.ID),
		}
	}
}

// chat is a session log that runs the hooks of a plugin before each
// input, as a host does.
type chat struct {
	t     *testing.T
	log   *session.Log
	hooks []agent.Hook
}

func newChat(t *testing.T, p plugin.Plugin) *chat {
	t.Helper()
	parts, err := plugin.Bind(t.Context(), plugin.Session{ID: "s1"}, p)
	require.NoError(t, err)
	return &chat{
		t:     t,
		log:   session.New(),
		hooks: agent.HostHooks(parts.Hooks),
	}
}

// send runs the BeforeInput hooks for text from actor, and appends
// their entries and the input to the log. It returns the entries of
// the hooks.
func (c *chat) send(actor session.Actor, text string) []session.Entry {
	c.t.Helper()
	ctx := c.t.Context()
	input := []session.Entry{session.Text(text, session.By(actor))}
	state := agent.NewState(c.log)
	added, err := agent.RunBeforeInput(ctx, c.hooks, state, agent.Input{
		Actor:   agent.InputActor(input),
		Entries: input,
	})
	require.NoError(c.t, err)
	_, err = c.log.Append(ctx, append(added, input...)...)
	require.NoError(c.t, err)
	return added
}

// compact replaces each entry of the log with a summary.
func (c *chat) compact() {
	c.t.Helper()
	entries := c.log.Entries()
	e, err := session.Custom(session.KindCompaction, session.Compaction{
		Edits: []session.Edit{{
			First:    entries[0].ID,
			Last:     entries[len(entries)-1].ID,
			Messages: []ai.Message{ai.UserMessage("summary")},
		}},
	})
	require.NoError(c.t, err)
	_, err = c.log.Append(c.t.Context(), e)
	require.NoError(c.t, err)
}

func TestBeforeInputAddsTheMemoryOfAPersonWhenTheModelNeedsIt(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "ravi"), memory.DefaultEntryFile, "- Ravi likes rebase.\n")
	writeFile(t, filepath.Join(root, "sam"), memory.DefaultEntryFile, "- Sam likes tabs.\n")
	c := newChat(t, memory.Plugin(memory.Options{User: userFolders(root)}))

	first := c.send(ravi, "fix the test")
	require.Len(t, first, 1, "the first input of a person adds the memory")
	e := first[0]
	assert.Equal(t, session.SystemActor(memory.EntryActorID), e.Actor)
	assert.Equal(t, "memory:user:ravi", e.Tag.Key)
	assert.NotEmpty(t, e.Tag.Hash)
	text := e.Message.Text()
	assert.Contains(t, text, `<user-memory person="Ravi" id="ravi" path="`+filepath.Join(root, "ravi")+`" entry="MEMORY.md">`)
	assert.Contains(t, text, "- Ravi likes rebase.")

	assert.Empty(t, c.send(ravi, "and the docs"), "a file that did not change adds nothing")

	other := c.send(sam, "add a case")
	require.Len(t, other, 1, "another person gets their own memory")
	assert.Equal(t, "memory:user:sam", other[0].Tag.Key)
	assert.Contains(t, other[0].Message.Text(), `person="Sam &lt;dev&gt;"`, "the name cannot close the tag")
	assert.Contains(t, other[0].Message.Text(), "- Sam likes tabs.")

	writeFile(t, filepath.Join(root, "ravi"), memory.DefaultEntryFile, "- Ravi likes merge.\n")
	changed := c.send(ravi, "go on")
	require.Len(t, changed, 1, "a changed file adds the memory again")
	assert.Contains(t, changed[0].Message.Text(), "- Ravi likes merge.")
	assert.NotEqual(t, e.Tag.Hash, changed[0].Tag.Hash)

	c.compact()
	again := c.send(ravi, "next")
	require.Len(t, again, 1, "a compaction adds the memory again")
	assert.Equal(t, changed[0].Tag.Hash, again[0].Tag.Hash)
}

func TestBeforeInputIgnoresAnInputWithNoPerson(t *testing.T) {
	root := t.TempDir()
	c := newChat(t, memory.Plugin(memory.Options{User: userFolders(root)}))

	tests := []struct {
		name  string
		actor session.Actor
	}{
		{name: "no actor", actor: session.Actor{}},
		{name: "a system actor", actor: session.SystemActor("cron")},
		{name: "a person with no ID", actor: session.User("", "Nobody")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Empty(t, c.send(tt.actor, "hi"))
		})
	}
}

func TestBeforeInputSkipsAPersonWithNoFolder(t *testing.T) {
	c := newChat(t, memory.Plugin(memory.Options{
		User: func(session.Actor) memory.Folder { return memory.Folder{} },
	}))

	assert.Empty(t, c.send(ravi, "hi"))
}

func TestBind(t *testing.T) {
	root := tempDir(t)
	global := filepath.Join(root, "global")
	project := filepath.Join(root, "project")
	users := filepath.Join(root, "users")
	p := memory.Plugin(memory.Options{
		Folders: func(plugin.Session) []memory.Folder {
			return []memory.Folder{
				{Name: "global", Path: global, ReadOnly: true},
				{Name: "project", Path: project},
			}
		},
		User:  userFolders(users),
		Users: func(plugin.Session) []session.Actor { return []session.Actor{ravi} },
	})

	parts, err := plugin.Bind(t.Context(), plugin.Session{ID: "s1"}, p)

	require.NoError(t, err)
	assert.True(t, parts.NoNativeMemory)
	assert.Equal(t, []string{project, filepath.Join(users, "ravi")}, parts.Dirs)
	assert.Equal(t, []string{
		permission.EditRule(project),
		permission.EditRule(filepath.Join(users, "ravi")),
	}, parts.Allow)
	assert.Equal(t, []string{permission.EditRule(global)}, parts.Deny)
	assert.DirExists(t, project, "a writable folder exists after the bind")
	assert.NoDirExists(t, global, "a read-only folder is not made")
	require.NotNil(t, parts.Sections)
	sections, err := parts.Sections(t.Context())
	require.NoError(t, err)
	require.Len(t, sections, 1)
	assert.Equal(t, memory.SectionName, sections[0].Name)
	assert.Contains(t, sections[0].Text, `name="project"`)
	assert.NotContains(t, sections[0].Text, `name="user"`, "the memory of a person goes in an entry, not the section")
	require.Len(t, parts.Hooks, 1)
	assert.Equal(t, []agent.Point{agent.PointBeforeInput}, agent.Points(parts.Hooks[0]))
}

func TestBindAddsTheFoldersOfThePeopleOfAResumedSession(t *testing.T) {
	users := tempDir(t)
	log := session.New()
	_, err := log.Append(
		t.Context(),
		session.Text("hi", session.By(sam)),
		session.Text("hello", session.By(ravi)),
		session.Text("again", session.By(sam)),
	)
	require.NoError(t, err)
	p := memory.Plugin(memory.Options{
		User:  userFolders(users),
		Users: func(plugin.Session) []session.Actor { return []session.Actor{sam} },
	})

	parts, err := plugin.Bind(t.Context(), plugin.Session{ID: "s1", State: agent.NewState(log)}, p)

	require.NoError(t, err)
	assert.Equal(t, []string{
		filepath.Join(users, "sam"),
		filepath.Join(users, "ravi"),
	}, parts.Dirs, "each folder once: the people of Users, then the people of the log by ID")
	assert.Len(t, parts.Allow, 2)
	assert.Nil(t, parts.Sections, "no session folder, so no section")
}

func TestBindAllowsTheResolvedPathOfALinkedFolder(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	require.NoError(t, os.MkdirAll(target, 0o755))
	link := filepath.Join(root, "link")
	require.NoError(t, os.Symlink(target, link))
	resolved, err := filepath.EvalSymlinks(target)
	require.NoError(t, err)
	p := memory.Plugin(memory.Options{
		Folders: func(plugin.Session) []memory.Folder {
			return []memory.Folder{{Name: "project", Path: link}}
		},
	})

	parts, err := plugin.Bind(t.Context(), plugin.Session{}, p)

	require.NoError(t, err)
	assert.Equal(t, []string{
		permission.EditRule(link),
		permission.EditRule(resolved),
	}, parts.Allow)
}

func TestPluginKeepsNoState(t *testing.T) {
	p := memory.Plugin(memory.Options{})

	assert.Equal(t, "memory", p.Name())
	parts, err := p.Bind(context.Background(), plugin.Session{})
	require.NoError(t, err)
	assert.True(t, parts.NoNativeMemory, "a plugin with no folder still turns off the memory of the CLI")
	assert.Empty(t, parts.Hooks, "no User, so no hook")
}
