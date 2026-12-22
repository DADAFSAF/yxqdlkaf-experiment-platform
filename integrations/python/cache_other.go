//go:build !linux

package python

import "io/fs"

func unchanged(a, b fs.FileInfo) bool { return false }
