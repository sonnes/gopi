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

// SkillFile is the name of the file that defines a skill in its
// folder.
const SkillFile = "SKILL.md"

// descriptionSep divides the description from when_to_use in
// [Skill.Description].
const descriptionSep = "\n\n"

var errNoDescription = errors.New("the skill has no description and no body")

// maxSkillDepth is the most folders from the skills folder to a skill
// folder, such as skills/a/b/c/<name>. A deeper folder is not read, so
// a link to a folder above or a large tree does not stall a load.
const maxSkillDepth = 4

// readSkills reads one skill from each folder under the skills folder
// that holds a SKILL.md file, at a depth of up to [maxSkillDepth]
// folders:
//
//	skills/<name>/SKILL.md          one skill; the other files of <name> are its support files
//	skills/<group>/<name>/SKILL.md  one skill in a group folder
//
// A folder with a SKILL.md is a skill, and the walk does not go into
// it. A folder with no SKILL.md is a group folder, and the walk goes
// into it. The name of a skill is the name of its own folder, not its
// path. If two folders give one name, the first in path order wins,
// and the second goes to set.Errors. If the frontmatter gives another
// name, the skill keeps it in Extra["name"]. A file that does not
// parse goes to set.Errors. The skills are in name order.
func (s fsSource) readSkills(ctx context.Context, set *Set) error {
	var skills []Skill
	first := map[string]string{}
	walk := func(folder string, e fs.DirEntry, err error) error {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		isMissingRoot := folder == skillsDir && errors.Is(err, fs.ErrNotExist)
		if isMissingRoot {
			return fs.SkipAll
		}
		if s.linkError(set, folder, err) {
			return fs.SkipDir
		}
		if err != nil {
			return fmt.Errorf("def: read %s: %w", s.path(folder), err)
		}
		if s.badLink(set, folder, e) || !e.IsDir() || folder == skillsDir {
			return nil
		}

		name := path.Join(folder, SkillFile)
		data, err := fs.ReadFile(s.fsys, name)
		if errors.Is(err, fs.ErrNotExist) {
			if strings.Count(folder, "/") >= maxSkillDepth {
				return fs.SkipDir
			}
			return nil
		}
		if s.linkError(set, name, err) {
			return fs.SkipDir
		}
		if err != nil {
			return fmt.Errorf("def: read %s: %w", s.path(name), err)
		}

		skill, err := parseSkill(e.Name(), data)
		if err != nil {
			set.Errors = append(set.Errors, &FileError{Path: s.path(name), Err: err})
			return fs.SkipDir
		}
		if other, ok := first[skill.Name]; ok {
			err := fmt.Errorf("the skill %s has the name of the skill %s", s.path(name), s.path(other))
			set.Errors = append(set.Errors, &FileError{Path: s.path(name), Err: err})
			return fs.SkipDir
		}
		first[skill.Name] = name

		files, err := fs.Sub(s.fsys, folder)
		if err != nil {
			return err
		}
		skill.Files = files
		skill.Scope = s.scope
		skill.Path = s.diskPath(name)
		skills = append(skills, skill)
		return fs.SkipDir
	}
	if err := fs.WalkDir(s.fsys, skillsDir, walk); err != nil {
		return err
	}

	slices.SortFunc(skills, func(a, b Skill) int { return strings.Compare(a.Name, b.Name) })
	set.Skills = append(set.Skills, skills...)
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
