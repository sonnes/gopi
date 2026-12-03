package def

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
)

// The parts of a folder that [Dir] and [FS] read.
const (
	agentsDir = "agents"
	skillsDir = "skills"
)

// FS returns a source of the definitions in fsys:
//
//	agents/**/*.md      one agent from each file, at any depth
//	skills/**/SKILL.md  one skill from each folder with a SKILL.md, up
//	                    to 4 folders deep; the other files of the folder
//	                    are its support files
//
// An [embed.FS] of files that ship in the binary then reads the same as
// a folder on disk. A missing part gives nothing. Each definition gets
// scope as its Scope. A definition gets no Path, because Path is a
// path on disk. A [FileError] holds the path in fsys. To read another layout, such as
// .claude, give [io/fs.Sub] of it.
func FS(scope string, fsys fs.FS) Source {
	return fsSource{
		scope: scope,
		fsys:  fsys,
	}
}

// fsSource is the source that [FS] returns, and that [Dir] reads with.
type fsSource struct {
	scope string
	fsys  fs.FS
	// base is the folder on disk of fsys, for [Dir]. It is empty for
	// [FS].
	base string
}

func (s fsSource) Load(ctx context.Context) (Set, error) {
	var set Set
	if err := s.readAgents(ctx, &set); err != nil {
		return Set{}, err
	}
	if err := s.readSkills(ctx, &set); err != nil {
		return Set{}, err
	}
	return set, nil
}

// path returns the path of name, a slash path in fsys, as a definition
// shows it: the path on disk for [Dir], or name for [FS].
func (s fsSource) path(name string) string {
	if s.base == "" {
		return name
	}
	return filepath.Join(s.base, filepath.FromSlash(name))
}

// diskPath returns the path on disk of name, a slash path in fsys, or
// "" for [FS]. A file of [FS] has no folder that the model can open.
func (s fsSource) diskPath(name string) string {
	if s.base == "" {
		return ""
	}
	return s.path(name)
}

// Dir returns a source of the folder on disk at path, in the layout of
// [FS]. A missing folder gives nothing. Each load opens the folder
// again, so an edit or a folder that appears later reaches the next
// load. Each definition gets scope as its Scope, and its path on disk
// as its Path.
//
// Dir follows a symbolic link at agents, at skills, at a group folder
// or a skill folder under skills, or at an agent file, to any target,
// because the caller chose the path. A link with no target goes to
// [Set.Errors]. The depth limit of the skills folder stops a link to a
// folder above it.
//
// The support files of a skill stay inside the real folder of the
// skill: a link out of it does not open. A skill then cannot show the
// model a file outside its folder, such as a credentials file. Do not
// give [os.DirFS] to [FS] for this reason: it follows the link.
func Dir(scope, path string) Source {
	return dirSource{
		scope: scope,
		path:  path,
	}
}

// dirSource is the source that [Dir] returns.
type dirSource struct {
	scope string
	path  string
	// within is the real path of the folder that each link must point
	// into, for [Repo]. It is empty for [Dir], which follows each link.
	within string
}

func (d dirSource) Load(ctx context.Context) (Set, error) {
	fsys := linkFS{base: d.path, within: d.within}
	_, err := fsys.real(".")
	if le, ok := errors.AsType[*linkError](err); ok {
		return Set{Errors: []error{&FileError{Path: d.path, Err: le.Err}}}, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return Set{}, nil
	}
	if err != nil {
		return Set{}, err
	}
	src := fsSource{
		scope: d.scope,
		fsys:  fsys,
		base:  d.path,
	}
	return src.Load(ctx)
}

// linkError is a link that a [linkFS] does not follow: a link with no
// target, or a link out of the folder of [Repo]. A reader puts it in
// [Set.Errors] as a [FileError]. It has no Unwrap, so a link with no
// target is not a missing file.
type linkError struct {
	Err error
}

func (e *linkError) Error() string {
	return e.Err.Error()
}

// linkFS is the FS of a folder on disk that follows each link. If
// within is not empty, a link must point into within.
type linkFS struct {
	base   string
	within string
}

// real returns the real path on disk of name, a slash path in l.
func (l linkFS) real(name string) (string, error) {
	if !fs.ValidPath(name) {
		return "", &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	p := filepath.Join(l.base, filepath.FromSlash(name))
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		if _, lerr := os.Lstat(p); lerr == nil {
			return "", &linkError{Err: err}
		}
		return "", err
	}
	if l.within != "" && !inside(l.within, real) {
		return "", &linkError{Err: fmt.Errorf("the link points to %s, out of the repository %s", real, l.within)}
	}
	return real, nil
}

func (l linkFS) Open(name string) (fs.File, error) {
	real, err := l.real(name)
	if err != nil {
		return nil, err
	}
	return os.Open(real)
}

// ReadDir gives an entry of a link the type of its target, as a
// [linkEntry]. An entry of a link that l does not follow is a
// [badLink].
func (l linkFS) ReadDir(name string) ([]fs.DirEntry, error) {
	real, err := l.real(name)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(real)
	if err != nil {
		return nil, err
	}
	for i, e := range entries {
		if e.Type()&fs.ModeSymlink != 0 {
			entries[i] = l.follow(path.Join(name, e.Name()))
		}
	}
	return entries, nil
}

// follow returns the entry of the target of the link name.
func (l linkFS) follow(name string) fs.DirEntry {
	real, err := l.real(name)
	if err != nil {
		return badLink{name: path.Base(name), err: err}
	}
	info, err := os.Stat(real)
	if err != nil {
		return badLink{name: path.Base(name), err: err}
	}
	return linkEntry{fs.FileInfoToDirEntry(namedInfo{FileInfo: info, name: path.Base(name)})}
}

// linkEntry is the entry of a link that a [linkFS] follows.
type linkEntry struct {
	fs.DirEntry
}

// Sub returns the FS of an [os.Root] at the real folder of dir, so the
// support files of a skill stay inside the folder of the skill.
func (l linkFS) Sub(dir string) (fs.FS, error) {
	real, err := l.real(dir)
	if err != nil {
		return nil, err
	}
	return openRoot(real)
}

// namedInfo is the info of the target of a link, with the name of the
// link.
type namedInfo struct {
	fs.FileInfo
	name string
}

func (i namedInfo) Name() string {
	return i.name
}

// badLink is the entry of a link that a [linkFS] does not follow.
type badLink struct {
	name string
	err  error
}

func (b badLink) Name() string               { return b.name }
func (b badLink) IsDir() bool                { return false }
func (b badLink) Type() fs.FileMode          { return fs.ModeSymlink }
func (b badLink) Info() (fs.FileInfo, error) { return nil, b.err }

// inside reports whether path is root or a path under root.
func inside(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}

// openRoot returns the FS of an [os.Root] at dir. The root closes when
// the FS is unreachable, because the skill tool reads the support files
// of a skill after the load.
func openRoot(dir string) (fs.FS, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	fsys := &rootFS{FS: root.FS()}
	runtime.AddCleanup(fsys, func(r *os.Root) { r.Close() }, root)
	return fsys, nil
}

// rootFS is the FS of an [os.Root] that closes the root when it is
// unreachable.
type rootFS struct {
	fs.FS
}
