package harness

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/sonnes/gopi/pkg/def"
)

// agentsFileNames are the agents files of a folder, in order: the file
// of Claude Code, then the file of the other agents.
var agentsFileNames = []string{"CLAUDE.md", "AGENTS.md"}

// AgentsFilePaths returns the paths of the agents files of folder, in
// order: CLAUDE.md, then AGENTS.md. A caller gives the paths of a user
// folder to [AgentsFiles], so the harness and the caller read the same
// files.
func AgentsFilePaths(folder string) []string {
	var out []string
	for _, name := range agentsFileNames {
		out = append(out, filepath.Join(folder, name))
	}
	return out
}

// AgentsFile is the text of one file of rules for the agent, such as
// AGENTS.md.
type AgentsFile struct {
	// Path is the path of the file on disk.
	Path string
	// Text is the content of the file.
	Text string
}

// AgentsFiles adds the paths of more agents files, such as
// ~/.claude/CLAUDE.md. They go before the agents files of the
// repository, in order, as the user files of a CLI do. A missing file
// gives nothing.
func AgentsFiles(paths ...string) Option {
	return func(h *Harness) { h.agentsFiles = append(h.agentsFiles, paths...) }
}

// readAgentsFiles returns the agents files of an assembly in dir: the
// files of [AgentsFiles], then for each folder of [def.RepoFolders],
// the files of the folder, then the files of <folder>/<name> for each
// name of the DefsDirs of the config. A file of the repository follows
// a link only into the repository, as [def.ReadRepoFile] says. A file of
// AgentsFiles follows each link, because the caller chose it.
func (h *Harness) readAgentsFiles(dir string) ([]AgentsFile, error) {
	var out []AgentsFile
	for _, p := range h.agentsFiles {
		data, err := os.ReadFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("harness: read the agents file %s: %w", p, err)
		}
		out = append(out, AgentsFile{Path: p, Text: string(data)})
	}

	names := def.DirNames(h.cfg.DefsDirs)
	folders := def.RepoFolders(dir)
	var paths []string
	for _, folder := range folders {
		paths = append(paths, AgentsFilePaths(folder)...)
		for _, name := range names {
			paths = append(paths, AgentsFilePaths(filepath.Join(folder, name))...)
		}
	}
	for _, p := range paths {
		data, ok, err := def.ReadRepoFile(folders[0], p)
		if err != nil {
			return nil, fmt.Errorf("harness: read the agents file %s: %w", p, err)
		}
		if ok {
			out = append(out, AgentsFile{Path: p, Text: string(data)})
		}
	}
	return out, nil
}
