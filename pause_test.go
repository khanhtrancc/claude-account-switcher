package main

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// An automatic switch that fails for any reason pauses Auto-switch, before
// Claude is touched or after. A switch by hand never does.
func TestFailedAutoSwitchPauses(t *testing.T) {
	f := fakeApp(t)
	s := twoAccounts(t, f)
	saved := s.profileDir("b")
	hidden := saved + "-hidden"
	if err := os.Rename(saved, hidden); err != nil {
		t.Fatal(err)
	}

	// b has no saved sign-in: the switch fails before Claude is touched.
	if err := s.switchTo("b", nearlyFull); err == nil {
		t.Fatal("switched without a saved sign-in")
	}
	if !s.autoPause.After(time.Now()) {
		t.Fatal("no pause after an auto switch failed before restarting Claude")
	}

	s.autoPause = time.Time{}
	if err := os.Rename(hidden, saved); err != nil {
		t.Fatal(err)
	}
	f.quitErr = errors.New("Claude did not quit")
	if err := s.switchTo("b", spendWeekly); !errors.Is(err, f.quitErr) {
		t.Fatalf("switch = %v, want it called off because Claude did not quit", err)
	}
	if !s.autoPause.After(time.Now()) {
		t.Fatal("no pause after Claude would not quit for an auto switch")
	}

	s.autoPause = time.Time{}
	if err := s.switchTo("b", byHand); err == nil {
		t.Fatal("hand switch went on although Claude did not quit")
	}
	if !s.autoPause.IsZero() {
		t.Fatal("a failed switch by hand paused auto-switch")
	}

	// A switch that works leaves Auto-switch alone.
	f.quitErr = nil
	if err := s.switchTo("b", nearlyFull); err != nil {
		t.Fatal(err)
	}
	if !s.autoPause.IsZero() {
		t.Fatal("a switch that worked paused auto-switch")
	}
}

// nearlyFullOnA is a switcher on the fake Claude whose active account a is
// nearly full, with room on b, so an automatic switch to b is due.
func nearlyFullOnA(t *testing.T) (*fakeClaudeApp, *switcher) {
	t.Helper()
	f := fakeApp(t)
	s := twoAccounts(t, f)
	now := time.Now()
	s.st.AutoSwitch = true
	s.account("a").Usage = &Usage{Session: 97, CheckedAt: now}
	s.account("b").Usage = &Usage{Session: 20, CheckedAt: now}
	f.running = true
	return f, s
}

// Two looks in a row can both find the same automatic switch due before
// either runs. When the first fails, the second must not try again: it
// waits out the pause like any other, and the menu keeps saying why the
// first failed.
func TestQueuedAutoSwitchAfterFailedOneWaits(t *testing.T) {
	f, s := nearlyFullOnA(t)
	f.quitErr = errors.New("Claude did not quit")
	job := func() error { return s.autoSwitch("b", nearlyFull) }

	s.run(tr("Auto switch", "自动切换"), job)
	failed := s.snapshot().Status
	if !strings.Contains(failed, "Claude did not quit") {
		t.Fatalf("menu says %q after the first try", failed)
	}
	s.run(tr("Auto switch", "自动切换"), job)
	if quits, _ := f.count(); quits != 1 {
		t.Fatalf("asked Claude to quit %d times, want once", quits)
	}
	if got := s.snapshot().Status; got != failed {
		t.Fatalf("menu says %q, want it to keep %q", got, failed)
	}
}

// An automatic switch that is still due when its turn comes is made.
func TestDueAutoSwitchIsMade(t *testing.T) {
	f, s := nearlyFullOnA(t)
	if err := s.autoSwitch("b", nearlyFull); err != nil {
		t.Fatal(err)
	}
	if id, _ := f.d.activeAccount(); id != "b" {
		t.Fatalf("signed in as %q, want b", id)
	}
	if err := s.autoSwitch("a", nearlyFull); !errors.Is(err, errNotDue) {
		t.Fatalf("switch back = %v, want it not due", err)
	}
}
