//go:build !linux

package yard

import "net"

// checkPeer has no peer credentials to read off Linux; the socket's owner
// check in dial stands alone.
func checkPeer(net.Conn) error { return nil }
