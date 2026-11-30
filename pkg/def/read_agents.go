package def

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
)

// agentExt is the extension of an agent file.
const agentExt = ".md"

var (
	errNoName        = errors.New("the agent has no name")
	errNoAgentDetail = errors.New("the agent has no description")
)

// readAgents reads one agent from each *.md file under the agents
// folder, at any depth, in path order, as Claude Code does:
//
//	agents/<file>.md         one agent
//	agents/<team>/<file>.md  one agent
//
// A file with no frontmatter is not an agent file, such as a README,
// and readAgents skips it. Another file that does not parse goes to
// set.Errors. If two files give one name, the later file in path order
// wins.
func (s fsSource) readAgents(ctx context.Context, set *Set) error {
	names, err := s.agentFiles(set)
	if err != nil {
		return err
	}

	var agents []Agent
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}

		data, err := fs.ReadFile(s.fsys, name)
		if s.linkError(set, name, err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("def: read %s: %w", s.path(name), err)
		}
		a, err := parseAgent(data)
		if errors.Is(err, errNoFrontmatter) {
			continue
		}
		if err != nil {
			set.Errors = append(set.Errors, &FileError{Path: s.path(name), Err: err})
			continue
		}
		a.Scope = s.scope
		a.Path = s.diskPath(name)
		agents = append(agents, a)
	}
	set.Agents = laterWins(agents, func(a Agent) string { return a.Name })
	return nil
}

// agentFiles returns the path of each *.md file under the agents
// folder, sorted. A folder that does not exist has no files. A link
// that [Dir] does not follow goes to set.Errors.
func (s fsSource) agentFiles(set *Set) ([]string, error) {
	var names []string
	walk := func(name string, e fs.DirEntry, err error) error {
		isMissingRoot := name == agentsDir && errors.Is(err, fs.ErrNotExist)
		if isMissingRoot {
			return fs.SkipAll
		}
		if s.linkError(set, name, err) {
			return fs.SkipDir
		}
		if err != nil {
			return fmt.Errorf("def: read %s: %w", s.path(name), err)
		}
		if s.badLink(set, name, e) {
			return nil
		}
		// A linked folder under agents can point to a folder above it.
		if _, ok := e.(linkEntry); ok && e.IsDir() {
			return fs.SkipDir
		}
		if !e.IsDir() && path.Ext(name) == agentExt {
			names = append(names, name)
		}
		return nil
	}
	if err := fs.WalkDir(s.fsys, agentsDir, walk); err != nil {
		return nil, err
	}

	slices.Sort(names)
	return names, nil
}

// parseAgent reads an agent file.
func parseAgent(data []byte) (Agent, error) {
	f, prompt, err := parseFile(data)
	if err != nil {
		return Agent{}, err
	}

	name, err := f.text("name")
	if err != nil {
		return Agent{}, err
	}
	if name == "" {
		return Agent{}, errNoName
	}
	description, err := f.text("description")
	if err != nil {
		return Agent{}, err
	}
	if description == "" {
		return Agent{}, errNoAgentDetail
	}
	description = strings.ReplaceAll(description, `\n`, "\n")

	tools, err := agentTools(f)
	if err != nil {
		return Agent{}, err
	}
	disallowed, err := optionalList(f, "disallowedTools")
	if err != nil {
		return Agent{}, err
	}
	skills, err := optionalList(f, "skills")
	if err != nil {
		return Agent{}, err
	}
	model, err := f.text("model")
	if err != nil {
		return Agent{}, err
	}
	effort, err := f.text("effort")
	if err != nil {
		return Agent{}, err
	}
	mode, err := f.text("permissionMode")
	if err != nil {
		return Agent{}, err
	}
	maxTurns, err := f.count("maxTurns")
	if err != nil {
		return Agent{}, err
	}

	return Agent{
		Name:            name,
		Description:     description,
		Tools:           tools,
		DisallowedTools: disallowed,
		Model:           model,
		Effort:          effort,
		PermissionMode:  mode,
		MaxTurns:        maxTurns,
		Skills:          skills,
		Prompt:          prompt,
		Extra:           f.meta(),
	}, nil
}

// agentTools reads the "tools" key. A missing key and "*" alone give
// nil: all the tools of the parent. A key with no value gives an empty
// list that is not nil: no tools.
func agentTools(f fields) ([]string, error) {
	tools, ok, err := f.list("tools")
	if err != nil || !ok {
		return nil, err
	}
	isAll := len(tools) == 1 && tools[0] == star
	if isAll {
		return nil, nil
	}
	return tools, nil
}

// optionalList reads a list key. A missing key and an empty list both
// give nil.
func optionalList(f fields, key string) ([]string, error) {
	list, _, err := f.list(key)
	if len(list) == 0 {
		return nil, err
	}
	return list, err
}
