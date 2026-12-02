package yard

import (
	"errors"
	"net"
	"os"
	"syscall"
)

// checkPeer refuses a socket served by a process of another user.
func checkPeer(conn net.Conn) error {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return errors.New("not a unix connection")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return errors.New("peer unreadable")
	}
	var cred *syscall.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil || credErr != nil {
		return errors.New("peer unreadable")
	}
	if int(cred.Uid) != os.Getuid() {
		return errors.New("served by another user")
	}
	return nil
}
