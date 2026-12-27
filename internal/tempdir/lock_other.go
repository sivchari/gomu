//go:build !(darwin || dragonfly || freebsd || linux || netbsd || openbsd || windows)

package tempdir

import (
	"errors"
	"io/fs"
	"os"
)

// Where no lock is implemented, Sweep removes nothing.

func mine(fs.FileInfo) bool { return false }

func hold(string) (*os.File, error) { return nil, errors.ErrUnsupported }

func grab(string) (*os.File, error) { return nil, errors.ErrUnsupported }

func alive(int) bool { return true }
