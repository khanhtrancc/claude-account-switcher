package main

import (
	"bufio"
	"log"
	"net"
	"strings"
	"time"
)

// Only one switcher may run. It holds instancePort (on Linux and, from 0.7.1,
// on Windows a socket of its own user, see instanceAddress); a second start
// says hello with its version there. The running one quits when the newcomer
// is newer, so starting a new version replaces the old one, and otherwise
// stays. Switchers up to 0.7.0 on Windows only know the port.
const instancePort = "127.0.0.1:47823"

const helloPrefix = "claude-account-switcher "

// lockInstance takes the single-instance port, taking it over from an older
// switcher that is running. It fails when a switcher of this version or a
// newer one is running.
func lockInstance(network, addr string) (net.Listener, bool) {
	l, err := net.Listen(network, addr)
	if err == nil {
		return l, true
	}
	// A port Windows keeps for something else, such as WSL in mirrored
	// networking, cannot be taken although no switcher holds it.
	if !trayRunning(network, addr) {
		log.Printf("cannot take the single-instance lock %s, and no switcher holds it: %v", addr, err)
		return nil, false
	}
	switch hello(network, addr, version) {
	case "quit":
		log.Print("an older switcher is running, it is quitting")
	case "stay":
		log.Print("already running")
		return nil, false
	default:
		// Versions before 0.3.3 hold the port without answering. Ending another
		// process looks like malware to Windows Defender, so the user quits it.
		log.Print("a switcher from before 0.3.3 is running")
		askToQuitOld()
		return nil, false
	}
	// The old switcher finishes a running switch before it quits.
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if l, err := net.Listen(network, addr); err == nil {
			return l, true
		}
	}
	log.Print("the running switcher did not quit")
	return nil, false
}

// hello tells the switcher holding addr this version and returns its answer,
// "quit" or "stay", or "" when it does not answer.
func hello(network, addr, v string) string {
	conn, err := net.DialTimeout(network, addr, 2*time.Second)
	if err != nil {
		return ""
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := conn.Write([]byte(helloPrefix + v + "\n")); err != nil {
		return ""
	}
	answer, _ := bufio.NewReader(conn).ReadString('\n')
	return strings.TrimSpace(answer)
}

// trayRunning reports whether a switcher holds addr. It only connects and
// says nothing, so the switcher there stays. Unlike taking the lock to look,
// it never makes a tray that is just starting find the lock taken.
func trayRunning(network, addr string) bool {
	conn, err := net.DialTimeout(network, addr, time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// serveInstance answers hellos on the lock and calls quit, once, when a newer
// version says hello.
func serveInstance(l net.Listener, quit func()) {
	for {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		conn.SetDeadline(time.Now().Add(3 * time.Second))
		line, _ := bufio.NewReader(conn).ReadString('\n')
		v, ok := strings.CutPrefix(line, helloPrefix)
		if ok && sameUser(conn) && newerVersion(strings.TrimSpace(v), version) {
			conn.Write([]byte("quit\n"))
			conn.Close()
			log.Printf("version %s started, quitting", strings.TrimSpace(v))
			quit()
			return
		}
		conn.Write([]byte("stay\n"))
		conn.Close()
	}
}
