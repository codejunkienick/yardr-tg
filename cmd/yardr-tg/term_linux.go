//go:build linux

package main

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// disableEcho suppresses terminal echo when f is a TTY and verifies echo is off
// before returning. Redirected non-TTY inputs (pipes, files) return a no-op
// with nil error; any TTY that cannot be confirmed non-echoing returns an error.
func disableEcho(f *os.File) (func(), bool, error) {
	fd := int(f.Fd())
	orig, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		if errors.Is(err, unix.ENOTTY) || errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENODEV) {
			return func() {}, false, nil
		}
		return func() {}, false, errors.New("init: cannot verify terminal echo state; refusing TTY token input (redirect stdin instead)")
	}
	noEcho := *orig
	noEcho.Lflag &^= unix.ECHO
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &noEcho); err != nil {
		return func() {}, false, errors.New("init: cannot disable terminal echo; refusing TTY token input (redirect stdin instead)")
	}
	cur, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil || cur.Lflag&unix.ECHO != 0 {
		_ = unix.IoctlSetTermios(fd, unix.TCSETS, orig)
		return func() {}, false, errors.New("init: terminal echo remained enabled; refusing TTY token input (redirect stdin instead)")
	}
	return func() { _ = unix.IoctlSetTermios(fd, unix.TCSETS, orig) }, true, nil
}

func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := unix.Kill(pid, 0)
	return err == nil || errors.Is(err, unix.EPERM)
}
