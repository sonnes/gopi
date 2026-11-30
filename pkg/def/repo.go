package def

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// RepoScope is the scope of the definitions that [Repo] reads.
const RepoScope = "repo"

// ClaudeDir is the folder of agents and skills that [Repo] reads if the
// caller gives no names, as in Claude Code.
const ClaudeDir = ".claude"

// DirNames returns names, or [ClaudeDir] alone if names is empty. Each
// reader of the folders of definitions calls it, so each has the same
// default.
func DirNames(names []string) []string {
	if len(names) == 0 {
		return []string{ClaudeDir}
	}
	return names
}

// gitEntry marks the root of a repository. It is a folder in a clone,
// and a file in a worktree.
const gitEntry = ".git"

// ForDir returns the definitions of an agent in dir: defs, then the
// [Repo] of dir and names. The repository then wins a name clash, as in
// a CLI. A nil defs gives only the repository. Each driver resolves an
// agent file against ForDir of the Defs, the Dir, and the DefsDirs of
// its config, so every driver sees the same definitions.
func ForDir(defs Source, dir string, names ...string) Source {
	if defs == nil {
		return Repo(dir, names...)
	}
	return Layers(defs, Repo(dir, names...))
}

// Repo returns the definitions of the repository of dir. For each
// folder of [RepoFolders], it reads <folder>/<name> for each of names,
// in that order, with the scope "repo". A later source wins a name
// clash, so a folder deeper in the tree wins, and in one folder the
// last name wins. No names reads .claude. An empty dir is the working
// directory, and a relative dir starts from it. Each load walks the
// folders again.
//
// Repo follows a link as [Dir] does, but only to a target in the
// repository. A link out of the repository, or a link with no target,
// goes to [Set.Errors], and the other files still load. A cloned
// repository then cannot put a file from outside it in a prompt.
func Repo(dir string, names ...string) Source {
	return repo{dir: dir, names: slices.Clone(DirNames(names))}
}

// repo is the source that [Repo] returns.
type repo struct {
	dir   string
	names []string
}

func (r repo) Load(ctx context.Context) (Set, error) {
	dir, err := filepath.Abs(r.dir)
	if err != nil {
		return Set{}, err
	}
	folders := RepoFolders(dir)
	root, err := filepath.EvalSymlinks(folders[0])
	if errors.Is(err, fs.ErrNotExist) {
		return Set{}, nil
	}
	if err != nil {
		return Set{}, err
	}
	var sources []Source
	for _, folder := range folders {
		for _, name := range r.names {
			sources = append(sources, dirSource{
				scope:  RepoScope,
				path:   filepath.Join(folder, name),
				within: root,
			})
		}
	}
	return Layers(sources...).Load(ctx)
}

// ReadRepoFile reads the file path in the repository whose root is
// root, the first folder of [RepoFolders]. It follows a link with the
// rule of [Repo]: only to a target in the repository. ok is false for a
// missing file, a link with no target, and a link out of the
// repository, so a cloned repository cannot put a file from outside it
// in a prompt.
func ReadRepoFile(root, path string) (data []byte, ok bool, err error) {
	within, err := filepath.EvalSymlinks(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	fsys := linkFS{base: filepath.Dir(path), within: within}
	real, err := fsys.real(filepath.Base(path))
	if _, bad := errors.AsType[*linkError](err); bad || errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	data, err = os.ReadFile(real)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

// RepoFolders returns the folders of the repository of dir, from the
// root of the git repository down to dir. A folder or a file named .git
// marks the root. If dir is not in a repository, it returns only dir.
// dir is an absolute path. The harness reads CLAUDE.md and AGENTS.md
// from the same folders.
func RepoFolders(dir string) []string {
	var up []string
	for folder := dir; ; {
		up = append(up, folder)
		if isRepoRoot(folder) {
			slices.Reverse(up)
			return up
		}
		parent := filepath.Dir(folder)
		if parent == folder {
			return []string{dir}
		}
		folder = parent
	}
}

func isRepoRoot(folder string) bool {
	_, err := os.Lstat(filepath.Join(folder, gitEntry))
	return err == nil
}
