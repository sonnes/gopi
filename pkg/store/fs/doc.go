// Package fs is the store of gopi on the file system. It keeps each
// session in one JSONL file, and it writes the definitions of [def] as
// files.
//
// [Sessions] returns the [SessionStore], a [session.Storer].
// [WriteSkills] and [WriteAgents] write the format that [def.Dir] and
// [def.FS] read.
//
// The package name hides io/fs. A caller imports it as storefs:
//
//	import storefs "github.com/sonnes/gopi/pkg/store/fs"
package fs
