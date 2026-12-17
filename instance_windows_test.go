package main

import (
	"bufio"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// instanceSocket is a socket path of the test's own, short enough for a unix
// socket.
func instanceSocket(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "cas")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "instance.sock")
}

func TestInstanceMutexKeepsSecondOut(t *testing.T) {
	addr := instanceSocket(t)
	l, ok := takeInstanceWith("unix", addr, "")
	if !ok {
		t.Fatal("lock not taken")
	}
	go serveInstance(l, func() {})
	if _, ok := takeInstanceWith("unix", addr, ""); ok {
		t.Fatal("a second switcher of the same version took the lock")
	}
	if got := hello("unix", addr, version); got != "stay" {
		t.Errorf("hello = %q, want stay", got)
	}
	l.Close()
	l, ok = takeInstanceWith("unix", addr, "")
	if !ok {
		t.Fatal("lock not taken after the first switcher let go")
	}
	l.Close()
}

// A socket file left by a switcher that ended without closing it is no lock.
func TestInstanceLeftSocket(t *testing.T) {
	addr := instanceSocket(t)
	if err := os.WriteFile(addr, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	l, ok := takeInstanceWith("unix", addr, "")
	if !ok {
		t.Fatal("a left socket file kept the lock")
	}
	l.Close()
}

// fakeOldSwitcher answers the first hello on l with quit, then lets go of l
// and the mutex m, as a running switcher does when a newer one starts. A
// connection that says nothing gets stay.
func fakeOldSwitcher(l net.Listener, m windows.Handle) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		line, _ := bufio.NewReader(c).ReadString('\n')
		if !strings.HasPrefix(line, helloPrefix) {
			c.Write([]byte("stay\n"))
			c.Close()
			continue
		}
		c.Write([]byte("quit\n"))
		c.Close()
		break
	}
	time.Sleep(300 * time.Millisecond)
	l.Close()
	if m != 0 {
		windows.CloseHandle(m)
	}
}

func TestInstanceNewerTakesOver(t *testing.T) {
	addr := instanceSocket(t)
	m, err := createMutex(mutexName("unix", addr))
	if err != nil {
		t.Fatal(err)
	}
	old, err := net.Listen("unix", addr)
	if err != nil {
		t.Fatal(err)
	}
	go fakeOldSwitcher(old, m)
	l, ok := takeInstanceWith("unix", addr, "")
	if !ok {
		t.Fatal("did not take over from a switcher that quit")
	}
	l.Close()
}

// A switcher up to 0.7.0 on the old port is told to quit, and the new one
// then answers there too, so an old one started later stays out.
func TestInstanceTakesOldPort(t *testing.T) {
	addr, legacy := instanceSocket(t), freeAddr(t)
	old, err := net.Listen("tcp", legacy)
	if err != nil {
		t.Fatal(err)
	}
	go fakeOldSwitcher(old, 0)
	l, ok := takeInstanceWith("unix", addr, legacy)
	if !ok {
		t.Fatal("did not take the old port over")
	}
	defer l.Close()
	go serveInstance(l, func() {})
	if got := hello("tcp", legacy, "0.7.0"); got != "stay" {
		t.Errorf("old port: hello = %q, want stay", got)
	}
	if got := hello("unix", addr, version); got != "stay" {
		t.Errorf("socket: hello = %q, want stay", got)
	}
}

// Issue #102: a port that cannot be taken while nothing holds it no longer
// stops the switcher.
func TestInstanceBlockedOldPort(t *testing.T) {
	addr, legacy := instanceSocket(t), blockedPort(t)
	l, ok := takeInstanceWith("unix", addr, legacy)
	if !ok {
		t.Fatal("a blocked old port stopped the switcher")
	}
	l.Close()
}

func TestInstanceAddressIsSocket(t *testing.T) {
	network, addr := instanceAddress()
	dir, err := dataDir()
	if err != nil {
		t.Fatal(err)
	}
	if network != "unix" || addr != filepath.Join(dir, "instance.sock") {
		t.Fatalf("instanceAddress = %q %q", network, addr)
	}
}
