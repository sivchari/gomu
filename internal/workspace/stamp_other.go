//go:build !darwin && !linux

package workspace

import "io/fs"

// changeOf returns nothing: the system's own records are not looked at here.
func changeOf(_ fs.FileInfo) (int64, uint64) { return 0, 0 }
