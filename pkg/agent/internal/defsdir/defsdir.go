// Package defsdir writes the definitions of a CLI agent to a folder that
// the CLI reads. The driver of each CLI gives an [Encoder], and calls
// [Write] at each start of the CLI:
//
//	dir, err := defsdir.Write(plan.Set, enc)
//
// The folder is $TMPDIR/gopi-defs-<uid>/<name>-<hash>, where the hash covers
// the files of the encoder. Sessions with the same definitions share one
// folder, and an edit of a definition gives a new folder at the next
// start. No session creates or removes a folder, so a caller has no
// cleanup to do. A folder that no start used for 7 days goes away.
package defsdir

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sonnes/gopi/pkg/def"
)

// rootPrefix starts the name of the root, the folder in [os.TempDir]
// that holds each folder of definitions.
const rootPrefix = "gopi-defs-"

// rootName returns the name of the root of the user. Each user then has
// a root, so on a shared /tmp another user cannot make the root first.
func rootName() string {
	return rootPrefix + strconv.Itoa(os.Getuid())
}

// The modes of the files and the folders. The written files and
// folders are read only, so a stray write fails. The owner can still
// change them, so [Write] compares a folder with the files before it
// uses the folder again. openPerm is the mode of the root, and of a
// folder while Write fills it or removes it.
const (
	openPerm = 0o700
	dirPerm  = 0o555
	filePerm = 0o444
	execPerm = 0o555
)

const (
	// hashBytes is the length of the hash in the name of a folder.
	hashBytes = 16
	// unusedAfter is how long a folder stays with no use.
	unusedAfter = 7 * 24 * time.Hour
)

// File is one file of a folder of definitions.
type File struct {
	Data []byte
	// Exec makes the file executable, as a script of a skill.
	Exec bool
}

// Encoder gives the files of a set in the layout that one CLI reads.
// [Write] adds the skills with [AddSkills] under SkillsDir, so an
// encoder gives each other file.
type Encoder interface {
	// Name is the name of the CLI, such as "claude". It starts the
	// name of the folder, and the hash covers it.
	Name() string
	// SkillsDir is the slash-separated path of the skills in the
	// folder. The folder of a skill is SkillsDir and the name of the
	// skill, as [SkillFolder] gives it.
	SkillsDir() string
	// Skill returns s with the keys that the CLI reads.
	Skill(s def.Skill) def.Skill
	// Files returns each file other than a skill, by its
	// slash-separated path in the folder.
	Files(set def.Set) (map[string]File, error)
}

// SkillsFolder returns the folder of the skills in dir, a folder of
// [Write] with enc.
func SkillsFolder(dir string, enc Encoder) string {
	return filepath.Join(dir, filepath.FromSlash(enc.SkillsDir()))
}

// SkillFolder returns the folder of the skill name in dir, a folder of
// [Write] with enc.
func SkillFolder(dir string, enc Encoder, name string) string {
	return filepath.Join(SkillsFolder(dir, enc), name)
}

// swept holds each root that this process swept.
var swept sync.Map

// Write writes the files of enc for set, and returns the folder. A set
// with no skill and no agent gives "" and no folder. If the folder
// exists and holds the same files, Write writes nothing. If a file of
// the folder differs, is missing, or is extra, Write makes the folder
// again. Each call touches the folder, and the
// first call of the process in a root removes each folder that no call
// touched for 7 days. A folder that no call touched for 7 days can go
// away while a call uses it again.
//
// Another user can make the root or a folder first, as on a shared
// /tmp, and give the CLI their own definitions. So Write fails with an
// [UnsafeFolderError] if the root or the folder is a symbolic link, is
// not a folder, has another owner, or lets the group or others write it.
//
// Write fails on two agent names or two skill names that differ only in
// case, because they are one file on a disk that ignores case.
func Write(set def.Set, enc Encoder) (string, error) {
	name, files, err := prepare(set, enc)
	if err != nil || name == "" {
		return "", err
	}

	root := filepath.Join(os.TempDir(), rootName())
	if err := os.MkdirAll(root, openPerm); err != nil {
		return "", fmt.Errorf("defsdir: %w", err)
	}
	if _, err := checkFolder(root); err != nil {
		return "", err
	}
	dir := filepath.Join(root, name)
	if err := ensure(dir, files); err != nil {
		if _, ok := errors.AsType[*UnsafeFolderError](err); ok {
			return "", err
		}
		return "", fmt.Errorf("defsdir: %w", err)
	}
	if _, done := swept.LoadOrStore(root, true); !done {
		sweep(root, time.Now().Add(-unusedAfter))
	}
	return dir, nil
}

// Name returns the name of the folder that [Write] gives for set and
// enc: the name of enc and the hash of the files. A set with no skill
// and no agent gives "". Name reads the support files of the skills,
// and does not read or write the folder, so a caller can use the name
// as a key before it writes the folder.
func Name(set def.Set, enc Encoder) (string, error) {
	name, _, err := prepare(set, enc)
	return name, err
}

// prepare checks set and enc, and returns the name of the folder and
// its files. A set with no skill and no agent gives "" and no files.
func prepare(set def.Set, enc Encoder) (string, map[string]File, error) {
	if len(set.Skills) == 0 && len(set.Agents) == 0 {
		return "", nil, nil
	}
	if err := checkCase(set); err != nil {
		return "", nil, err
	}
	cli := enc.Name()
	if err := CheckName(cli); err != nil {
		return "", nil, fmt.Errorf("defsdir: the encoder: %w", err)
	}
	files, err := encode(set, enc)
	if err != nil {
		return "", nil, fmt.Errorf("defsdir: %w", err)
	}
	for path := range files {
		if !filepath.IsLocal(filepath.FromSlash(path)) {
			return "", nil, fmt.Errorf("defsdir: the path %q is not a local path", path)
		}
	}
	return cli + "-" + hash(cli, files), files, nil
}

// encode returns the files of enc for set, with the skills under
// enc.SkillsDir().
func encode(set def.Set, enc Encoder) (map[string]File, error) {
	files, err := enc.Files(set)
	if err != nil {
		return nil, err
	}
	if files == nil {
		files = map[string]File{}
	}
	skills := make([]def.Skill, len(set.Skills))
	for i, s := range set.Skills {
		skills[i] = enc.Skill(s)
	}
	if err := AddSkills(files, enc.SkillsDir(), skills); err != nil {
		return nil, err
	}
	return files, nil
}

// hash returns the hash of name and of each file, sorted by path, with
// its mode and its bytes. Each field has its length first, so two sets
// of files never give the same input.
func hash(name string, files map[string]File) string {
	h := sha256.New()
	field := func(b []byte) {
		h.Write(binary.AppendUvarint(nil, uint64(len(b))))
		h.Write(b)
	}
	field([]byte(name))
	for _, path := range slices.Sorted(maps.Keys(files)) {
		f := files[path]
		field([]byte(path))
		mode := []byte{0}
		if f.Exec {
			mode[0] = 1
		}
		field(mode)
		field(f.Data)
	}
	return hex.EncodeToString(h.Sum(nil)[:hashBytes])
}

// ensure makes dir hold files, and touches it. If dir holds other
// files, ensure moves it away first. It writes a temporary sibling and
// renames it to dir, so a reader never sees a part of the files. If
// another process renames its sibling first, ensure uses the folder of
// that process.
func ensure(dir string, files map[string]File) error {
	exists, err := checkFolder(dir)
	if err != nil {
		return err
	}
	if exists {
		same, err := holds(dir, files)
		if err != nil {
			return err
		}
		if same {
			return touch(dir)
		}
		if err := discard(dir); err != nil {
			return err
		}
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dir), "."+filepath.Base(dir)+"-")
	if err != nil {
		return err
	}
	if err := writeFiles(tmp, files); err != nil {
		return errors.Join(err, remove(tmp))
	}
	if err := os.Rename(tmp, dir); err != nil {
		exists, checkErr := checkFolder(dir)
		if checkErr != nil || !exists {
			return errors.Join(cmp.Or(checkErr, err), remove(tmp))
		}
		if err := remove(tmp); err != nil {
			return err
		}
		same, err := holds(dir, files)
		if err != nil {
			return err
		}
		if !same {
			return fmt.Errorf("the folder %s changed during the write", dir)
		}
	}
	return touch(dir)
}

// discard moves dir into a new temporary sibling, then removes the
// sibling. The move frees the name at once, also if the remove fails.
// A move to another folder writes dir, so discard opens dir first.
func discard(dir string) error {
	old, err := os.MkdirTemp(filepath.Dir(dir), "."+filepath.Base(dir)+"-old-")
	if err != nil {
		return err
	}
	if err := os.Chmod(dir, openPerm); err != nil {
		return errors.Join(err, remove(old))
	}
	if err := os.Rename(dir, filepath.Join(old, filepath.Base(dir))); err != nil {
		return errors.Join(err, remove(old))
	}
	return remove(old)
}

// holds reports whether dir holds files and nothing else, each with its
// data and its mode, and each folder with dirPerm.
func holds(dir string, files map[string]File) (bool, error) {
	seen := 0
	same := true
	walk := func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		if e.IsDir() {
			same = info.Mode().Perm() == dirPerm
			return stopIfNot(same)
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		f, ok := files[filepath.ToSlash(rel)]
		same = ok && info.Mode().IsRegular() && info.Mode().Perm() == filePermOf(f)
		if same {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			same = bytes.Equal(data, f.Data)
		}
		seen++
		return stopIfNot(same)
	}
	if err := filepath.WalkDir(dir, walk); err != nil && err != fs.SkipAll {
		return false, err
	}
	return same && seen == len(files), nil
}

func stopIfNot(same bool) error {
	if same {
		return nil
	}
	return fs.SkipAll
}

func filePermOf(f File) fs.FileMode {
	if f.Exec {
		return execPerm
	}
	return filePerm
}

// checkCase returns an error for two agent names or two skill names of
// set that differ only in case.
func checkCase(set def.Set) error {
	skills := make([]string, len(set.Skills))
	for i, s := range set.Skills {
		skills[i] = s.Name
	}
	agents := make([]string, len(set.Agents))
	for i, a := range set.Agents {
		agents[i] = a.Name
	}
	return errors.Join(
		caseClash("skill", skills),
		caseClash("agent", agents),
	)
}

// caseClash returns an error for the first two names that differ only
// in case. kind names the kind of the names.
func caseClash(kind string, names []string) error {
	seen := map[string]string{}
	for _, name := range names {
		key := strings.ToLower(name)
		other, ok := seen[key]
		if ok && other != name {
			return fmt.Errorf("defsdir: the %s names %q and %q differ only in case", kind, other, name)
		}
		seen[key] = name
	}
	return nil
}

// writeFiles writes files to dir, then makes each folder read only.
func writeFiles(dir string, files map[string]File) error {
	for path, f := range files {
		target := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(target), openPerm); err != nil {
			return err
		}
		if err := os.WriteFile(target, f.Data, filePermOf(f)); err != nil {
			return err
		}
	}
	return chmodDirs(dir, dirPerm)
}

// sweep removes each folder of root that no call touched since cutoff.
// A folder that sweep cannot remove stays for the sweep of the next
// process, so sweep returns no error.
func sweep(root string, cutoff time.Time) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !e.IsDir() || info.ModTime().After(cutoff) {
			continue
		}
		_ = remove(filepath.Join(root, e.Name()))
	}
}

// remove removes dir and its read-only folders.
func remove(dir string) error {
	if err := chmodDirs(dir, openPerm); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.RemoveAll(dir)
}

// chmodDirs sets perm on dir and on each folder in it. It changes the
// deepest folder first, so a walk never needs to enter a folder that is
// already read only.
func chmodDirs(dir string, perm fs.FileMode) error {
	var dirs []string
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			dirs = append(dirs, path)
			// A folder must be open to the walk before the walk enters it.
			return os.Chmod(path, openPerm)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, d := range slices.Backward(dirs) {
		if err := os.Chmod(d, perm); err != nil {
			return err
		}
	}
	return nil
}

// UnsafeFolderError is the error of a root or a folder that another
// user can change. Path is the folder, and Reason says why it is not
// safe.
type UnsafeFolderError struct {
	Path   string
	Reason string
}

func (e *UnsafeFolderError) Error() string {
	return fmt.Sprintf("defsdir: the folder %s is not safe: %s", e.Path, e.Reason)
}

// groupOtherWrite is the bits of a mode that let the group or others
// write.
const groupOtherWrite = 0o022

// checkFolder reports whether path exists. It returns an
// [UnsafeFolderError] if path is a symbolic link, is not a folder, has
// another owner, or lets the group or others write it.
func checkFolder(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	reason := ""
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		reason = "it is a symbolic link"
	case !info.IsDir():
		reason = "it is not a folder"
	case !ownedByUser(info):
		reason = "another user owns it"
	case info.Mode().Perm()&groupOtherWrite != 0:
		reason = "the group or others can write it"
	}
	if reason != "" {
		return true, &UnsafeFolderError{
			Path:   path,
			Reason: reason,
		}
	}
	return true, nil
}

func touch(dir string) error {
	now := time.Now()
	return os.Chtimes(dir, now, now)
}

// CheckName returns an error if name is not one file name. A file with
// the name then stays in its folder. A writer of definitions fails on
// such a name, because a name comes from a file of a folder that a
// person can clone, and a skipped definition would go away with no
// message.
func CheckName(name string) error {
	isOne := filepath.IsLocal(name) &&
		filepath.Base(name) == name &&
		name != "." &&
		!strings.ContainsRune(name, '\\')
	if !isOne {
		return fmt.Errorf("defsdir: the name %q is not a file name", name)
	}
	return nil
}
