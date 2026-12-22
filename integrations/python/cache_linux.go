package python

import (
	"io/fs"
	"syscall"
)

// Reuse only on filesystems exposing inode and change time. A write followed
// by restoring the modification time still changes ctime.
func unchanged(a, b fs.FileInfo) bool {
	if a == nil || b == nil || a.Size() != b.Size() || a.ModTime() != b.ModTime() {
		return false
	}
	x, ok := a.Sys().(*syscall.Stat_t)
	y, valid := b.Sys().(*syscall.Stat_t)
	return ok && valid && x.Dev == y.Dev && x.Ino == y.Ino && x.Ctim == y.Ctim && x.Ctim.Nsec != 0
}
