//go:build !windows

package main

import "net"

// takeInstance takes the single-instance lock at addr.
func takeInstance(network, addr string) (net.Listener, bool) {
	return lockInstance(network, addr)
}

// trayHolds reports whether a tray holds the lock at addr.
func trayHolds(network, addr string) bool { return trayRunning(network, addr) }
