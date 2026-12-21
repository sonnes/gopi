// Package memory is the memory of an agent: plain folders of files
// that the agent reads in each session and writes with its own file
// tools, so each driver works with it. The caller decides where each
// [Folder] is, such as the facts of a team, of a project, or of one
// person.
//
// [Plugin] gives a session its folders. The entry file of each folder
// of the session loads into the system prompt with [Section]. The entry
// file of a person loads as an entry before their input with
// [UserEntry], only when the model does not have its current text.
//
// The package keeps no state, and it reads only the entry file of each
// folder. It parses no file, keeps no history, and repairs nothing: a
// caller that wants a history or an index puts it in the folder, such
// as a git repository.
//
// The reasons are in docs/concepts/memory/memory.md.
package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/sonnes/gopi/pkg/ai"
	"github.com/sonnes/gopi/pkg/session"
)

const (
	// EntryActorID is the ID of the system actor of the entries of
	// [UserEntry].
	EntryActorID = "memory"
	// DefaultEntryFile is the entry file of a [Folder] with no
	// EntryFile. It is the name of the index of Claude Code auto memory.
	DefaultEntryFile = "MEMORY.md"
	// DefaultMaxLines is the line cap of a [Folder] with no MaxLines.
	DefaultMaxLines = 200
	// DefaultMaxBytes is the byte cap of a [Folder] with no MaxBytes.
	DefaultMaxBytes = 25 * 1024
	// SectionName is the name of the section of [Section].
	SectionName = "memory"
)

// userKeyPrefix starts the key of the tag of the entry of a person.
const userKeyPrefix = "memory:user:"

// Folder is one memory folder.
type Folder struct {
	// Name names the folder in the prompt, such as "global", "project",
	// or "user".
	Name string
	// Path is the folder on disk.
	Path string
	// EntryFile is the file of the folder that loads into the prompt.
	// The default is [DefaultEntryFile].
	EntryFile string
	// MaxLines caps the lines of the entry file that load. Zero or less
	// is [DefaultMaxLines].
	MaxLines int
	// MaxBytes caps the bytes of the entry file that load. The cut never
	// splits a character. Zero or less is [DefaultMaxBytes].
	MaxBytes int
	// ReadOnly marks a folder that the agent only reads. [Plugin] denies
	// each edit in it.
	ReadOnly bool
}

// entryFile returns the name of the entry file of f.
func (f Folder) entryFile() string {
	if f.EntryFile == "" {
		return DefaultEntryFile
	}
	return f.EntryFile
}

// maxLines returns the line cap of f.
func (f Folder) maxLines() int {
	if f.MaxLines <= 0 {
		return DefaultMaxLines
	}
	return f.MaxLines
}

// maxBytes returns the byte cap of f.
func (f Folder) maxBytes() int {
	if f.MaxBytes <= 0 {
		return DefaultMaxBytes
	}
	return f.MaxBytes
}

// Read returns the start of the entry file of f, as valid UTF-8, with
// at most MaxLines lines and MaxBytes bytes. Past the byte cap, it cuts
// after the last whole line, or before the last whole character if the
// first line is too long. cut reports if the file is longer than the
// text. A missing entry file or folder reads as "".
func (f Folder) Read() (text string, cut bool, err error) {
	data, err := os.ReadFile(filepath.Join(f.Path, f.entryFile()))
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("memory: read %s: %w", f.Name, err)
	}
	full := strings.ToValidUTF8(string(data), string(utf8.RuneError))
	text = firstLines(full, f.maxLines())
	if len(text) > f.maxBytes() {
		text = text[:f.maxBytes()]
		if i := strings.LastIndexByte(text, '\n'); i >= 0 {
			text = text[:i+1]
		} else {
			text = text[:lastRuneStart(text)]
		}
	}
	return text, len(text) < len(full), nil
}

// firstLines returns the first n lines of text.
func firstLines(text string, n int) string {
	end := 0
	for range n {
		i := strings.IndexByte(text[end:], '\n')
		if i < 0 {
			return text
		}
		end += i + 1
	}
	return text[:end]
}

// lastRuneStart returns the length of text without a character that
// the end of text splits.
func lastRuneStart(text string) int {
	r, size := utf8.DecodeLastRuneInString(text)
	if r != utf8.RuneError || size > 1 {
		return len(text)
	}
	for i := len(text) - 1; i >= 0 && i >= len(text)-utf8.UTFMax; i-- {
		if utf8.RuneStart(text[i]) {
			return i
		}
	}
	return len(text)
}

// rules tells the model how to keep its memory.
const rules = `Your memory is in the folders below. Save a fact that a later session
needs, and skip a fact that the code or the instructions already give.
Write with your file tools. Keep the entry file of each folder short:
one line for each fact or each other file of the folder. Read another
file of a folder when its line is relevant. Put a fact in the most
specific folder. If two folders disagree, the later folder wins. Do not
write a folder marked readonly. If a memory is wrong, change or delete
it.`

// overNote tells the model to shorten a cut entry file. The values are
// the entry file, its line cap, and its byte cap.
const overNote = "%s is over %d lines or %d bytes, so its end does not load. Merge or drop lines now."

// emptyNote is the text of an empty entry file. The value is its name.
const emptyNote = "%s is empty."

// Section returns the memory rules and the entry file of each folder,
// in order, as one section named [SectionName]. The text changes only
// when an entry file changes, so the cached prefix of the prompt stays.
func Section(_ context.Context, folders ...Folder) (ai.Section, error) {
	var b strings.Builder
	b.WriteString("<memory>\n")
	b.WriteString(rules)
	b.WriteString("\n")
	for _, f := range folders {
		attrs := fmt.Sprintf(`name="%s" path="%s"`, attr(f.Name), attr(f.Path))
		block, err := render("folder", attrs, f, "")
		if err != nil {
			return ai.Section{}, err
		}
		b.WriteString(block)
	}
	b.WriteString("</memory>")
	return ai.Section{
		Name: SectionName,
		Text: b.String(),
	}, nil
}

// UserEntry returns the entry with the memory of the person u in f: a
// <user-memory> block by the system actor [EntryActorID]. The tag of
// the entry has the key "memory:user:" and the ID of u, and the SHA-256
// of the text as its hash, so [agent.Seen.Needs] tells if the model
// has the text. The name and the ID of u are escaped, so they cannot
// close the block.
func UserEntry(_ context.Context, u session.Actor, f Folder) (session.Entry, error) {
	name := u.Name
	if name == "" {
		name = u.ID
	}
	attrs := fmt.Sprintf(
		`person="%s" id="%s" path="%s"`,
		attr(name),
		attr(u.ID),
		attr(f.Path),
	)
	note := fmt.Sprintf("Save a fact about %s in this folder.", attr(name))
	text, err := render("user-memory", attrs, f, note)
	if err != nil {
		return session.Entry{}, err
	}
	sum := sha256.Sum256([]byte(text))
	e := session.Text(
		text,
		session.By(session.SystemActor(EntryActorID)),
		session.WithTag(userKeyPrefix+u.ID, hex.EncodeToString(sum[:])),
	)
	return e, nil
}

// render returns one block of tag with attrs: the entry file of f,
// then note, if it is not empty.
func render(tag, attrs string, f Folder, note string) (string, error) {
	text, cut, err := f.Read()
	if err != nil {
		return "", err
	}
	entry := f.entryFile()
	text = strings.TrimSpace(text)
	if text == "" {
		text = fmt.Sprintf(emptyNote, entry)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "<%s %s entry=\"%s\"", tag, attrs, attr(entry))
	if f.ReadOnly {
		b.WriteString(" readonly")
	}
	b.WriteString(">\n")
	b.WriteString(text)
	b.WriteString("\n")
	if cut {
		fmt.Fprintf(&b, overNote, entry, f.maxLines(), f.maxBytes())
		b.WriteString("\n")
	}
	if note != "" {
		b.WriteString(note)
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "</%s>\n", tag)
	return b.String(), nil
}

// attr escapes s for the value of an attribute.
func attr(s string) string {
	return html.EscapeString(s)
}
