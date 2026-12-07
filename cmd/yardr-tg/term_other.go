//go:build !linux && !darwin && !freebsd && !openbsd && !netbsd && !dragonfly

package main

import (
	"errors"
	"os"
)

// disableEcho allows redirected non-TTY inputs and refuses TTYs where echo
// suppression is unavailable on this platform.
func disableEcho(f *os.File) (func(), bool, error) {
	st, err := f.Stat()
	if err == nil && st.Mode()&os.ModeCharDevice == 0 {
		return func() {}, false, nil
	}
	return func() {}, false, errors.New("init: cannot disable terminal echo on this platform; refusing TTY token input (redirect stdin instead)")
}

func pidAlive(int) bool { return false }
