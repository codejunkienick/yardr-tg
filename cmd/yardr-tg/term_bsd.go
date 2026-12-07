//go:build darwin || freebsd || openbsd || netbsd || dragonfly

package main

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// disableEcho suppresses terminal echo when f is a TTY and verifies echo is off
// before returning. Redirected non-TTY inputs return a no-op with nil error.
func disableEcho(f *os.File) (func(), bool, error) {
	fd := int(f.Fd())
	orig, err := unix.IoctlGetTermios(fd, unix.TIOCGETA)
	if err != nil {
		if errors.Is(err, unix.ENOTTY) || errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENODEV) {
			return func() {}, false, nil
		}
		return func() {}, false, errors.New("init: cannot verify terminal echo state; refusing TTY token input (redirect stdin instead)")
	}
	noEcho := *orig
	noEcho.Lflag &^= unix.ECHO
	if err := unix.IoctlSetTermios(fd, unix.TIOCSETA, &noEcho); err != nil {
		return func() {}, false, errors.New("init: cannot disable terminal echo; refusing TTY token input (redirect stdin instead)")
	}
	cur, err := unix.IoctlGetTermios(fd, unix.TIOCGETA)
	if err != nil || cur.Lflag&unix.ECHO != 0 {
		_ = unix.IoctlSetTermios(fd, unix.TIOCSETA, orig)
		return func() {}, false, errors.New("init: terminal echo remained enabled; refusing TTY token input (redirect stdin instead)")
	}
	return func() { _ = unix.IoctlSetTermios(fd, unix.TIOCSETA, orig) }, true, nil
}

func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := unix.Kill(pid, 0)
	return err == nil || errors.Is(err, unix.EPERM)
}
