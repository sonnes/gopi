package def

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
)

// The parts of a folder that [Dir] and [FS] read.
const (
	agentsDir        = "agents"
	skillsDir        = "skills"
	instructionsFile = "AGENTS.md"
)

// config holds the options of [Dir] and [FS].
type config struct {
	instructions []string
}

// Option configures [Dir] and [FS].
type Option func(*config)

// InstructionFiles sets the names of the instruction files of the
// folder, in order. A missing file gives nothing. Without
// InstructionFiles, the folder has the one file AGENTS.md. A caller
// that wants the file of Claude Code gives "CLAUDE.md".
func InstructionFiles(names ...string) Option {
	return func(c *config) { c.instructions = names }
}

func newConfig(opts []Option) config {
	c := config{instructions: []string{instructionsFile}}
	for _, opt := range opts {
		opt(&c)
	}
	return c
}

// FS returns a source of the definitions in fsys:
//
//	agents/**/*.md     one agent from each file, at any depth
//	skills/*/SKILL.md  one skill from each folder; the other files of
//	                   the folder are its support files
//	AGENTS.md          the instruction text, or the files of
//	                   [InstructionFiles]
//
// An [embed.FS] of files that ship in the binary then reads the same as
// a folder on disk. A missing part gives nothing. Each definition gets
// scope as its Scope, and its path in fsys as its Path. To read another
// layout, such as .claude, give [io/fs.Sub] of it.
func FS(scope string, fsys fs.FS, opts ...Option) Source {
	return fsSource{
		scope: scope,
		fsys:  fsys,
		cfg:   newConfig(opts),
	}
}

// fsSource is the source that [FS] returns, and that [Dir] reads with.
type fsSource struct {
	scope string
	fsys  fs.FS
	cfg   config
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
	instructions, err := s.readInstructions()
	if err != nil {
		return Set{}, err
	}
	set.Instructions = instructions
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

// readInstructions reads each instruction file in fsys, in order. A
// missing file gives nothing.
func (s fsSource) readInstructions() ([]Instruction, error) {
	var out []Instruction
	for _, name := range s.cfg.instructions {
		data, err := fs.ReadFile(s.fsys, name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("def: read %s: %w", s.path(name), err)
		}
		out = append(out, Instruction{
			Path: s.path(name),
			Text: string(data),
		})
	}
	return out, nil
}

// Dir returns a source of the folder on disk at path, in the layout of
// [FS]. A missing folder gives nothing. Each load opens the folder
// again, so an edit or a folder that appears later reaches the next
// load. Each definition gets scope as its Scope, and its path on disk
// as its Path.
//
// The support files of a skill stay inside the folder: a symbolic link
// out of it does not open. A skill from a cloned repository then cannot
// show the model a file outside the repository, such as a credentials
// file. Do not give [os.DirFS] to [FS] for this reason: it follows the
// link.
func Dir(scope, path string, opts ...Option) Source {
	return dirSource{
		scope: scope,
		path:  path,
		cfg:   newConfig(opts),
	}
}

// dirSource is the source that [Dir] returns.
type dirSource struct {
	scope string
	path  string
	cfg   config
}

func (d dirSource) Load(ctx context.Context) (Set, error) {
	fsys, ok, err := openRoot(d.path)
	if err != nil || !ok {
		return Set{}, err
	}
	src := fsSource{
		scope: d.scope,
		fsys:  fsys,
		cfg:   d.cfg,
		base:  d.path,
	}
	return src.Load(ctx)
}

// openRoot returns the FS of an [os.Root] at dir, or false if dir does
// not exist. The root closes when the FS is unreachable, because the
// skill tool reads the support files of a skill after the load.
func openRoot(dir string) (fs.FS, bool, error) {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	fsys := &rootFS{FS: root.FS()}
	runtime.AddCleanup(fsys, func(r *os.Root) { r.Close() }, root)
	return fsys, true, nil
}

// rootFS is the FS of an [os.Root] that closes the root when it is
// unreachable.
type rootFS struct {
	fs.FS
}
