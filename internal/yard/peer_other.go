//go:build !linux && !darwin

package yard

import "net"

// checkPeer has no peer credentials to read off Linux and macOS; the socket's
// owner check in dial stands alone.
func checkPeer(net.Conn) error { return nil }
