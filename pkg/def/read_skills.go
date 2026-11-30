package def

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
)

// SkillFile is the name of the file that defines a skill in its
// folder.
const SkillFile = "SKILL.md"

// descriptionSep divides the description from when_to_use in
// [Skill.Description].
const descriptionSep = "\n\n"

var errNoDescription = errors.New("the skill has no description and no body")

// readSkills reads one skill from each folder in the skills folder
// that holds a SKILL.md file, in name order:
//
//	skills/<name>/SKILL.md  one skill; the other files of <name> are its support files
//
// It looks one level deep only, as Claude Code does. A folder with no
// SKILL.md is not a skill. The name of a skill is the name of its
// folder, so two skills of one folder never have the same name. If the
// frontmatter gives another name, the skill keeps it in Extra["name"].
// A file that does not parse goes to set.Errors.
func (s fsSource) readSkills(ctx context.Context, set *Set) error {
	entries, err := s.readDir(set, skillsDir)
	if err != nil {
		return err
	}

	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		folder := path.Join(skillsDir, e.Name())
		if s.badLink(set, folder, e) || !e.IsDir() {
			continue
		}

		name := path.Join(folder, SkillFile)
		data, err := fs.ReadFile(s.fsys, name)
		if errors.Is(err, fs.ErrNotExist) || s.linkError(set, name, err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("def: read %s: %w", s.path(name), err)
		}

		skill, err := parseSkill(e.Name(), data)
		if err != nil {
			set.Errors = append(set.Errors, &FileError{Path: s.path(name), Err: err})
			continue
		}

		files, err := fs.Sub(s.fsys, folder)
		if err != nil {
			return err
		}
		skill.Files = files
		skill.Scope = s.scope
		skill.Path = s.diskPath(name)
		set.Skills = append(set.Skills, skill)
	}
	return nil
}

// parseSkill reads a SKILL.md file in the folder name. A skill needs a
// description, because the model picks a skill by its description.
func parseSkill(name string, data []byte) (Skill, error) {
	f, body, err := parseFile(data)
	if err != nil {
		return Skill{}, err
	}

	rawName := f["name"]
	fileName, err := f.text("name")
	if err != nil {
		return Skill{}, err
	}
	isOtherName := fileName != "" && fileName != name
	if isOtherName {
		f["name"] = rawName
	}

	description, err := f.text("description")
	if err != nil {
		return Skill{}, err
	}
	if description == "" {
		description = firstLine(body)
	}
	whenToUse, err := f.text("when_to_use")
	if err != nil {
		return Skill{}, err
	}
	description = joinNonEmpty(description, whenToUse)
	if description == "" {
		return Skill{}, errNoDescription
	}

	allowed, _, err := f.list("allowed-tools")
	if err != nil {
		return Skill{}, err
	}
	if len(allowed) == 0 {
		allowed = nil
	}
	model, err := f.text("model")
	if err != nil {
		return Skill{}, err
	}
	disableModel, err := f.flag("disable-model-invocation")
	if err != nil {
		return Skill{}, err
	}

	return Skill{
		Name:                   name,
		Description:            description,
		Body:                   body,
		AllowedTools:           allowed,
		Model:                  model,
		DisableModelInvocation: disableModel,
		Extra:                  f.meta(),
	}, nil
}

// firstLine returns the first line of body that is not empty, without
// the # marks of a Markdown heading.
func firstLine(body string) string {
	for line := range strings.Lines(body) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		heading := strings.TrimLeft(line, "#")
		isHeading := heading != line && strings.HasPrefix(heading, " ")
		if isHeading {
			return strings.TrimSpace(heading)
		}
		return line
	}
	return ""
}

// joinNonEmpty joins the parts that are not empty with
// [descriptionSep].
func joinNonEmpty(parts ...string) string {
	var kept []string
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, descriptionSep)
}

// readDir reads the entries of dir in fsys, in name order. A dir that
// does not exist, or a link that [Dir] does not follow, has no entries.
func (s fsSource) readDir(set *Set, dir string) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(s.fsys, dir)
	if errors.Is(err, fs.ErrNotExist) || s.linkError(set, dir, err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("def: read %s: %w", s.path(dir), err)
	}
	return entries, nil
}

// linkError reports whether err is a link that [Dir] does not follow,
// and puts it in set.Errors as a [FileError] of name.
func (s fsSource) linkError(set *Set, name string, err error) bool {
	le, ok := errors.AsType[*linkError](err)
	if !ok {
		return false
	}
	set.Errors = append(set.Errors, &FileError{Path: s.path(name), Err: le.Err})
	return true
}

// badLink reports whether e is the entry of a link that [Dir] does not
// follow, and puts it in set.Errors as a [FileError] of name.
func (s fsSource) badLink(set *Set, name string, e fs.DirEntry) bool {
	b, ok := e.(badLink)
	if !ok {
		return false
	}
	set.Errors = append(set.Errors, &FileError{Path: s.path(name), Err: b.err})
	return true
}
