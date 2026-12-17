package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// A switch on the fake Claude quits it once, swaps the sign-in and the
// cookie store, keeps the account it leaves and starts Claude once.
func TestSwitchOnFakeClaude(t *testing.T) {
	f := fakeApp(t)
	s := twoAccounts(t, f)
	if err := s.switchTo("b", byHand); err != nil {
		t.Fatal(err)
	}
	if id, _ := f.d.activeAccount(); id != "b" {
		t.Fatalf("signed in as %q, want b", id)
	}
	if got := read(t, f.d.cookieFiles()[0]); got != "cookies-b" {
		t.Fatalf("cookie store = %q, want b's", got)
	}
	if cache, err := tokenCacheOf(filepath.Join(s.profileDir("a"), "config.json")); err != nil || cache != "djEwA" {
		t.Fatalf("a's saved token cache = %q, %v", cache, err)
	}
	if quits, launches := f.count(); quits != 1 || launches != 1 {
		t.Fatalf("Claude quit %d and started %d times, want once each", quits, launches)
	}
	if !appRunning() {
		t.Fatal("the fake Claude does not run after it was started again")
	}
}

// A switch holds the computer awake from before Claude quits until a while
// after it starts again, and starts it with the options it was started
// with. When Claude does not quit, the hold ends at once and Claude is not
// started.
func TestRestartKeepsAwakeAndLaunchOptions(t *testing.T) {
	f := fakeApp(t)
	s := twoAccounts(t, f)
	f.restartExe, f.restartArgs = "/opt/Claude/claude", []string{"--ozone-platform=wayland"}
	if err := s.restart(func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if f.atQuit != [2]int{1, 0} {
		t.Fatalf("when Claude quit, %d holds were taken and %d freed; want one held", f.atQuit[0], f.atQuit[1])
	}
	if f.atLaunch != [2]int{1, 0} {
		t.Fatalf("when Claude started, %d holds were taken and %d freed; want one still held", f.atLaunch[0], f.atLaunch[1])
	}
	if len(f.launched) != 1 || strings.Join(f.launched[0], " ") != "/opt/Claude/claude --ozone-platform=wayland" {
		t.Fatalf("started %q, want the program and options Claude ran with", f.launched)
	}
	timers := f.timers()
	if len(timers) != 1 || timers[0].wait != awakeAfterStart {
		t.Fatalf("timers %+v, want one that frees the hold after %v", timers, awakeAfterStart)
	}
	if _, frees := f.awake(); frees != 0 {
		t.Fatal("let the computer sleep before Claude had time to take its own keep-awake back")
	}
	timers[0].run()
	if holds, frees := f.awake(); holds != 1 || frees != 1 {
		t.Fatalf("after the timer, %d held and %d freed; want the hold freed", holds, frees)
	}

	f.quitErr = errors.New("Claude did not quit")
	if err := s.restart(func(string) error { return nil }); err == nil {
		t.Fatal("restart went on although Claude did not quit")
	}
	if holds, frees := f.awake(); holds != 2 || frees != 2 {
		t.Fatalf("held %d and freed %d, want the second hold freed when Claude did not quit", holds, frees)
	}
	if len(f.timers()) != 1 {
		t.Fatal("started a timer although Claude was not started")
	}
	if _, launches := f.count(); launches != 1 {
		t.Fatalf("Claude started %d times, want only after the first restart", launches)
	}
}

// A change that fails puts config.json and the cookie store back from the
// backup, and Claude starts again on them.
func TestFailedChangePutsBackupBack(t *testing.T) {
	f := fakeApp(t)
	s := twoAccounts(t, f)
	before := read(t, f.d.configPath())
	err := s.restart(func(string) error {
		if err := restoreProfile(s.app(), s.profileDir("b")); err != nil {
			t.Fatal(err)
		}
		return errors.New("something later failed")
	})
	if err == nil {
		t.Fatal("restart did not report the failed change")
	}
	if read(t, f.d.configPath()) != before || read(t, f.d.cookieFiles()[0]) != "cookies-a" {
		t.Fatal("the backup was not put back")
	}
	if _, launches := f.count(); launches != 1 {
		t.Fatalf("Claude started %d times, want once", launches)
	}
}
