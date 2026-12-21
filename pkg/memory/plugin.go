package memory

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/sonnes/gopi/pkg/agent"
	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/permission"
	"github.com/sonnes/gopi/pkg/plugin"
	"github.com/sonnes/gopi/pkg/session"
)

// pluginName is the name of the plugin of [Plugin].
const pluginName = "memory"

// dirPerm is the mode of a folder that [Plugin] makes.
const dirPerm = 0o755

// Options are the folders of a [Plugin]. Each field may be nil.
type Options struct {
	// Folders returns the folders of the session, such as a global and a
	// project folder, in order. Their entry files load into the system
	// prompt.
	Folders func(s plugin.Session) []Folder
	// User returns the folder of the person u. A folder with no Path
	// means that u has none. Without User, no person has a folder.
	User func(u session.Actor) Folder
	// Users returns the people who can write in the session before
	// their first input, so their folders are writable from the first
	// start. The people of the log are added on their own.
	Users func(s plugin.Session) []session.Actor
}

// Plugin returns the memory plugin of o. It is stateless: each bind
// reads the folders from o and the people from the state of the
// session.
//
// A bind does this:
//
//   - It makes each writable folder of the session and of each person,
//     adds it to Dirs, and allows each edit in it, also at its path with
//     no symlink. A person comes from Users, or from an entry of the
//     log before the start.
//   - It denies each edit in a read-only folder.
//   - It turns off the native memory of the CLI.
//   - It adds a [Section] of the folders of the session, if there is
//     one.
//   - With User, it adds a BeforeInput hook. The hook adds the
//     [UserEntry] of the person of the input when the model does not
//     have its current text: the first input of the person, after a
//     change of the entry file, or after a compaction.
//
// A person who first writes during a run has their memory loaded, but
// their folder is writable only from the next start, or if Users names
// them.
func Plugin(o Options) plugin.Plugin {
	return memoryPlugin{o: o}
}

// memoryPlugin is the plugin of [Plugin].
type memoryPlugin struct {
	o Options
}

func (p memoryPlugin) Name() string { return pluginName }

func (p memoryPlugin) Bind(ctx context.Context, s plugin.Session) (plugin.Parts, error) {
	var folders []Folder
	if p.o.Folders != nil {
		folders = p.o.Folders(s)
	}
	parts := plugin.Parts{NoNativeMemory: true}
	seen := make(map[string]bool)
	all := append(slices.Clone(folders), p.userFolders(s)...)
	for _, f := range all {
		path := filepath.Clean(f.Path)
		if f.Path == "" || seen[path] {
			continue
		}
		seen[path] = true
		if err := grant(&parts, f); err != nil {
			return plugin.Parts{}, err
		}
	}
	if len(folders) > 0 {
		parts.Sections = func(ctx context.Context) ([]ai.Section, error) {
			sec, err := Section(ctx, folders...)
			if err != nil {
				return nil, err
			}
			return []ai.Section{sec}, nil
		}
	}
	if p.o.User != nil {
		parts.Hooks = []agent.Hook{agent.BeforeInput(p.beforeInput)}
	}
	return parts, nil
}

// userFolders returns the folder of each person of Users, then of each
// person of the log by ID.
func (p memoryPlugin) userFolders(s plugin.Session) []Folder {
	if p.o.User == nil {
		return nil
	}
	var people []session.Actor
	if p.o.Users != nil {
		people = p.o.Users(s)
	}
	users := s.State.Seen().Users
	for _, id := range slices.Sorted(maps.Keys(users)) {
		people = append(people, users[id].Actor)
	}
	var out []Folder
	for _, u := range people {
		if !isPerson(u) {
			continue
		}
		out = append(out, p.o.User(u))
	}
	return out
}

// grant adds the rules of f to parts. A writable folder is made, and
// added to Dirs.
func grant(parts *plugin.Parts, f Folder) error {
	if !f.ReadOnly {
		if err := os.MkdirAll(f.Path, dirPerm); err != nil {
			return fmt.Errorf("memory: make %s: %w", f.Name, err)
		}
		parts.Dirs = append(parts.Dirs, f.Path)
	}
	rules := []string{permission.EditRule(f.Path)}
	resolved, err := filepath.EvalSymlinks(f.Path)
	if err == nil && filepath.Clean(resolved) != filepath.Clean(f.Path) {
		rules = append(rules, permission.EditRule(resolved))
	}
	if f.ReadOnly {
		parts.Deny = append(parts.Deny, rules...)
		return nil
	}
	parts.Allow = append(parts.Allow, rules...)
	return nil
}

// beforeInput adds the memory of the person of in, if the model does
// not have its current text.
func (p memoryPlugin) beforeInput(ctx context.Context, s agent.State, in agent.Input) ([]session.Entry, error) {
	if !isPerson(in.Actor) {
		return nil, nil
	}
	f := p.o.User(in.Actor)
	if f.Path == "" {
		return nil, nil
	}
	e, err := UserEntry(ctx, in.Actor, f)
	if err != nil {
		return nil, err
	}
	if !s.Seen().Needs(e.Tag.Key, e.Tag.Hash) {
		return nil, nil
	}
	return []session.Entry{e}, nil
}

// isPerson reports if u is a person with an ID.
func isPerson(u session.Actor) bool {
	return u.Kind == session.ActorUser && u.ID != ""
}
