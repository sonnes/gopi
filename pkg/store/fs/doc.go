// Package fs is the store of gopi on the file system. It keeps each
// session in one JSONL file.
//
// [Sessions] returns the [SessionStore], a [session.Storer].
//
// The package name hides io/fs. A caller imports it as storefs:
//
//	import storefs "github.com/sonnes/gopi/pkg/store/fs"
package fs
