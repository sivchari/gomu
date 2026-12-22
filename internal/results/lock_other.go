//go:build !(darwin || dragonfly || freebsd || linux || netbsd || openbsd || windows)

package results

// lockFile does nothing where no lock is implemented: there, two processes
// that write the results of one module at the same time may lose verdicts.
func lockFile(string) (func(), error) {
	return func() {}, nil
}
