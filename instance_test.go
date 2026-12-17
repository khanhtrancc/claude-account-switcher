package main

import (
	"net"
	"testing"
	"time"
)

func TestInstanceHello(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	quit := make(chan struct{})
	go serveInstance(l, func() { close(quit) })
	addr := l.Addr().String()

	for _, v := range []string{version, "0.0.1", "nightly"} {
		if got := hello("tcp", addr, v); got != "stay" {
			t.Fatalf("hello from %s = %q, want stay", v, got)
		}
	}
	if got := hello("tcp", addr, "99.0.0"); got != "quit" {
		t.Fatalf("hello from a newer version = %q, want quit", got)
	}
	select {
	case <-quit:
	case <-time.After(time.Second):
		t.Fatal("did not quit for a newer version")
	}
}

func TestInstanceHelloUnanswered(t *testing.T) {
	// Versions before 0.3.3 hold the port and never answer.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if got := hello("tcp", l.Addr().String(), version); got != "" {
		t.Fatalf("hello = %q from a switcher that does not answer", got)
	}
}

// blockedPort is a loopback address that cannot be listened on although
// nothing listens there, like a port WSL keeps in mirrored networking (issue
// #102): the local end of a connection holds it.
func blockedPort(t *testing.T) string {
	t.Helper()
	srv, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	go func() {
		for {
			if _, err := srv.Accept(); err != nil {
				return
			}
		}
	}()
	d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}}
	c, err := d.Dial("tcp", srv.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	addr := c.LocalAddr().String()
	if l, err := net.Listen("tcp", addr); err == nil {
		l.Close()
		t.Skip("this system lets a listener share a connection's port")
	}
	return addr
}

// A port that cannot be taken while no switcher holds it is not taken for
// an old switcher that is running.
func TestLockInstanceBlockedPort(t *testing.T) {
	addr := blockedPort(t)
	if trayRunning("tcp", addr) {
		t.Fatal("test setup: something listens on the blocked port")
	}
	if _, ok := lockInstance("tcp", addr); ok {
		t.Fatal("took a port that cannot be listened on")
	}
}
