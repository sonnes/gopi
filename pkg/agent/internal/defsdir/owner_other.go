//go:build !unix

package defsdir

import "io/fs"

// ownedByUser reports true, because the platform has no owner of a file
// that Go reads.
func ownedByUser(fs.FileInfo) bool { return true }
