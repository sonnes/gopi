package def

import "fmt"

// FileError is a definition file that does not parse, such as a
// SKILL.md with no description or an agent file with a bad bool. A
// reader puts it in [Set.Errors] and reads the other files.
type FileError struct {
	// Path is the path of the file, as [Agent.Path] gives it.
	Path string
	// Err is the cause.
	Err error
}

func (e *FileError) Error() string {
	return fmt.Sprintf("def: %s: %v", e.Path, e.Err)
}

func (e *FileError) Unwrap() error {
	return e.Err
}
