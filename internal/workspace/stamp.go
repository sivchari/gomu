package workspace

import "io/fs"

// stamp is the metadata of a file that tells whether it was written: its mode,
// size and modification time, and the time of its last change of metadata and
// which file it is where the system says.
type stamp struct {
	mode     fs.FileMode
	size     int64
	modified int64
	changed  int64
	inode    uint64
}

func stampOf(info fs.FileInfo) stamp {
	s := stamp{mode: info.Mode(), size: info.Size(), modified: info.ModTime().UnixNano()}
	s.changed, s.inode = changeOf(info)

	// The size of a directory says nothing about what it holds everywhere.
	if info.IsDir() {
		s.size = 0
	}

	return s
}
