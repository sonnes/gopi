// Package defsdir writes the definitions of a CLI agent to a folder that
// the CLI reads. The driver of each CLI gives an [Encoder], and calls
// [Write] at each start of the CLI:
//
//	dir, err := defsdir.Write(plan.Defs, encoder{})
//
// The folder is $TMPDIR/gopi-defs/<name>-<hash>, where the hash covers
// the files of the encoder. Sessions with the same definitions share one
// folder, and an edit of a definition gives a new folder at the next
// start. No session creates or removes a folder, so a caller has no
// cleanup to do. A folder that no start used for 7 days goes away.
package defsdir

import (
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
	"strings"
	"sync"
	"time"

	"github.com/sonnes/gopi/pkg/def"
)

// rootName is the folder in [os.TempDir] that holds each folder of
// definitions.
const rootName = "gopi-defs"

// The modes of the files and the folders. The written files and
// folders are read only, so an agent cannot change a definition that
// another session shares. openPerm is the mode of the root, and of a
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
type Encoder interface {
	// Name is the name of the CLI, such as "claude". It starts the
	// name of the folder, and the hash covers it.
	Name() string
	// Files returns each file by its slash-separated path in the folder.
	Files(set def.Set) (map[string]File, error)
}

// swept holds each root that this process swept.
var swept sync.Map

// Write writes the files of enc for set, and returns the folder. A set
// with no skill and no agent gives "" and no folder. If the folder
// exists, Write writes nothing. Each call touches the folder, and the
// first call of the process in a root removes each folder that no call
// touched for 7 days. A folder that no call touched for 7 days can go
// away while a call uses it again.
//
// Another user can make the root or a folder first, as on a shared
// /tmp, and give the CLI their own definitions. So Write fails with an
// [UnsafeFolderError] if the root or the folder is a symbolic link, is
// not a folder, has another owner, or lets the group or others write it.
func Write(set def.Set, enc Encoder) (string, error) {
	if len(set.Skills) == 0 && len(set.Agents) == 0 {
		return "", nil
	}
	name := enc.Name()
	if err := CheckName(name); err != nil {
		return "", fmt.Errorf("defsdir: the encoder: %w", err)
	}
	files, err := enc.Files(set)
	if err != nil {
		return "", fmt.Errorf("defsdir: %w", err)
	}
	for path := range files {
		if !filepath.IsLocal(filepath.FromSlash(path)) {
			return "", fmt.Errorf("defsdir: the path %q is not a local path", path)
		}
	}

	root := filepath.Join(os.TempDir(), rootName)
	if err := os.MkdirAll(root, openPerm); err != nil {
		return "", fmt.Errorf("defsdir: %w", err)
	}
	if _, err := checkFolder(root); err != nil {
		return "", err
	}
	dir := filepath.Join(root, name+"-"+hash(name, files))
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

// ensure makes dir hold files, and touches it. It writes a temporary
// sibling and renames it to dir, so a reader never sees a part of the
// files. If another process renames its sibling first, ensure uses the
// folder of that process.
func ensure(dir string, files map[string]File) error {
	exists, err := checkFolder(dir)
	if err != nil {
		return err
	}
	if exists {
		return touch(dir)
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
	}
	return touch(dir)
}

// writeFiles writes files to dir, then makes each folder read only.
func writeFiles(dir string, files map[string]File) error {
	for path, f := range files {
		target := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(target), openPerm); err != nil {
			return err
		}
		perm := fs.FileMode(filePerm)
		if f.Exec {
			perm = execPerm
		}
		if err := os.WriteFile(target, f.Data, perm); err != nil {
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
