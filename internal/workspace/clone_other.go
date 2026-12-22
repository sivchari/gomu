//go:build !darwin && !linux

package workspace

import "errors"

// cloneFile reports that there is no clone here; the file is copied.
func cloneFile(_, _ string) error { return errors.ErrUnsupported }
