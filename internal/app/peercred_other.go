//go:build !linux

package app

import "net"

// peerUID is only available on Linux; elsewhere the local socket refuses
// every connection.
func peerUID(net.Conn) (int, bool) { return 0, false }
