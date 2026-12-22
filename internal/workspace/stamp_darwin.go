package workspace

import (
	"io/fs"
	"syscall"
)

// changeOf returns the change time and the file number of info.
func changeOf(info fs.FileInfo) (int64, uint64) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0
	}

	return st.Ctimespec.Nano(), st.Ino
}
