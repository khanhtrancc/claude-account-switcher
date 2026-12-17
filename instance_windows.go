package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

// On Windows the single-instance lock is a named mutex. A port can be kept
// from the switcher although nothing listens there, for example by WSL in
// mirrored networking, which reserves a range of ports for Linux (issue
// #102); a mutex cannot. Hellos go to a socket in the switcher's folder.
//
// Switchers up to 0.7.0 only know instancePort. A newer one tells such a
// switcher to quit there as before, and holds the port itself when it can,
// so an old one started later finds it taken and stays out.

// instanceAddress is the socket a running switcher answers hellos on.
func instanceAddress() (string, string) {
	dir, err := dataDir()
	if err != nil {
		return "tcp", instancePort
	}
	return "unix", filepath.Join(dir, "instance.sock")
}

// takeInstance takes the single-instance lock for addr, taking it over from
// an older switcher that is running.
func takeInstance(network, addr string) (net.Listener, bool) {
	legacy := ""
	if network == "unix" {
		legacy = instancePort
	}
	return takeInstanceWith(network, addr, legacy)
}

// trayHolds reports whether a tray holds the lock at addr. A tray up to 0.7.0
// only listens on the old port, and owns state.json just the same.
func trayHolds(network, addr string) bool {
	return trayRunning(network, addr) || network == "unix" && trayRunning("tcp", instancePort)
}

// helloTries is how often a start asks a switcher that holds the mutex but
// does not answer yet: it takes the mutex a moment before it listens.
const helloTries = 15

// takeInstanceWith holds the mutex named after addr and listens on addr. With
// legacy set it also takes that port over from a switcher up to 0.7.0.
func takeInstanceWith(network, addr, legacy string) (net.Listener, bool) {
	name := mutexName(network, addr)
	m, err := createMutex(name)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		answer := ""
		for i := 0; i < helloTries && answer == ""; i++ {
			if i > 0 {
				time.Sleep(200 * time.Millisecond)
			}
			answer = hello(network, addr, version)
		}
		switch answer {
		case "quit":
			log.Print("an older switcher is running, it is quitting")
		case "stay":
			log.Print("already running")
			return nil, false
		default:
			log.Printf("a switcher is running but does not answer at %s", addr)
			return nil, false
		}
		// The old switcher finishes a running switch before it quits.
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(200 * time.Millisecond) {
			if m, err = createMutex(name); !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
				break
			}
			if time.Now().After(deadline) {
				log.Print("the running switcher did not quit")
				return nil, false
			}
		}
	}
	if err != nil {
		// Without the mutex the socket alone keeps a second switcher out.
		log.Printf("single-instance mutex: %v", err)
		m = 0
	}
	release := func() {
		if m != 0 {
			windows.CloseHandle(m)
		}
	}

	if network == "unix" && m != 0 {
		// Left behind by a switcher that ended without closing it. No switcher
		// listens there while this one holds the mutex.
		if err := os.Remove(addr); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("remove the old instance socket: %v", err)
		}
	}
	l, ok := lockInstance(network, addr)
	if !ok {
		release()
		return nil, false
	}
	listeners := []net.Listener{l}
	if legacy != "" {
		old, ok := takeLegacy(legacy)
		if !ok {
			l.Close()
			release()
			return nil, false
		}
		if old != nil {
			listeners = append(listeners, old)
		}
	}
	return newInstanceLock(listeners, m), true
}

// takeLegacy takes the port that switchers up to 0.7.0 hold, telling one of
// them to quit. A port that cannot be taken while nothing holds it is only
// logged: the mutex is the lock now. It returns no listener then.
func takeLegacy(addr string) (net.Listener, bool) {
	l, err := net.Listen("tcp", addr)
	if err == nil {
		return l, true
	}
	if !trayRunning("tcp", addr) {
		log.Printf("port %s is not free, which only matters to switchers up to 0.7.0: %v", addr, err)
		return nil, true
	}
	return lockInstance("tcp", addr)
}

// mutexName is the mutex of the lock at addr, in this logon session. Tests
// use addresses of their own and so mutexes of their own.
func mutexName(network, addr string) string {
	sum := sha256.Sum256([]byte(network + " " + addr))
	return `Local\claude-account-switcher-` + hex.EncodeToString(sum[:8])
}

// createMutex opens the named mutex. Its error is ERROR_ALREADY_EXISTS when
// another process has it; the handle is closed then, so it ends with them.
func createMutex(name string) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	h, err := windows.CreateMutex(nil, false, p)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		windows.CloseHandle(h)
		return 0, err
	}
	return h, err
}

// instanceLock is the held mutex and the listeners hellos come in on, as one
// listener. Closing it lets go of all of them.
type instanceLock struct {
	listeners []net.Listener
	mutex     windows.Handle
	conns     chan net.Conn
	done      chan struct{}
	once      sync.Once
}

func newInstanceLock(listeners []net.Listener, mutex windows.Handle) *instanceLock {
	k := &instanceLock{listeners: listeners, mutex: mutex, conns: make(chan net.Conn), done: make(chan struct{})}
	for _, l := range listeners {
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				select {
				case k.conns <- c:
				case <-k.done:
					c.Close()
					return
				}
			}
		}()
	}
	return k
}

func (k *instanceLock) Accept() (net.Conn, error) {
	select {
	case c := <-k.conns:
		return c, nil
	case <-k.done:
		return nil, net.ErrClosed
	}
}

func (k *instanceLock) Close() error {
	k.once.Do(func() {
		close(k.done)
		for _, l := range k.listeners {
			l.Close()
		}
		if k.mutex != 0 {
			windows.CloseHandle(k.mutex)
		}
	})
	return nil
}

func (k *instanceLock) Addr() net.Addr { return k.listeners[0].Addr() }
