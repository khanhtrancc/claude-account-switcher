package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// A switch whose change went through, but after which Claude did not start
// again, counts as made, and the menu says that Claude did not start. Before,
// the menu was cleared as if all had worked.
func TestSwitchThatLeavesClaudeClosedSaysSo(t *testing.T) {
	f := fakeApp(t)
	s := twoAccounts(t, f)
	f.launchErr = errors.New("no Claude to open")
	s.run(tr("Switch", "切换"), func() error { return s.switchTo("b", byHand) })

	status := s.snapshot().Status
	if !strings.HasPrefix(status, "Switch done, but Claude did not start again") || !strings.Contains(status, "no Claude to open") {
		t.Fatalf("menu says %q, want that the switch was made but Claude did not start", status)
	}
	if id, _ := f.d.activeAccount(); id != "b" || s.snapshot().Active != "b" || s.st.LastSwitch.IsZero() {
		t.Fatalf("signed in as %q, switcher on %q; want the switch to b recorded", id, s.snapshot().Active)
	}
	if holds, frees := f.awake(); holds != 1 || frees != 1 || len(f.timers()) != 0 {
		t.Fatalf("held %d, freed %d, %d timers; want the hold freed at once", holds, frees, len(f.timers()))
	}
}

// A switch that fails and leaves Claude closed too says both.
func TestFailedSwitchThatLeavesClaudeClosedSaysBoth(t *testing.T) {
	f := fakeApp(t)
	s := twoAccounts(t, f)
	write(t, filepath.Join(s.profileDir("b"), "config.json"), "not JSON")
	f.launchErr = errors.New("no Claude to open")
	s.run(tr("Switch", "切换"), func() error { return s.switchTo("b", byHand) })

	status := s.snapshot().Status
	if !strings.HasPrefix(status, "Switch failed: restore sign-in") || !strings.Contains(status, "Claude did not start again (no Claude to open)") {
		t.Fatalf("menu says %q, want the failed switch and that Claude did not start", status)
	}
	if id, _ := f.d.activeAccount(); id != "a" || s.snapshot().Active != "a" || !s.st.LastSwitch.IsZero() {
		t.Fatalf("signed in as %q, switcher on %q; want nothing switched", id, s.snapshot().Active)
	}
}

// Add account that signed Claude out still waits for the new sign-in when
// Claude did not start again: the user can start it by hand.
func TestAddAccountThatLeavesClaudeClosedStillWaits(t *testing.T) {
	f := fakeApp(t)
	s := twoAccounts(t, f)
	f.launchErr = errors.New("no Claude to open")
	s.run(tr("Add account", "添加账号"), s.addAccount)
	if !s.adding() {
		t.Fatal("stopped waiting for the new sign-in")
	}
	if !strings.HasPrefix(s.snapshot().Status, "Add account done, but Claude did not start again") {
		t.Fatalf("menu says %q", s.snapshot().Status)
	}
}

func TestStartFailedInChinese(t *testing.T) {
	inChinese(t)
	err := notStarted(nil, errors.New("x"))
	if !onlyStartFailed(err) || !strings.Contains(err.Error(), "没有重新启动") {
		t.Fatalf("err = %v", err)
	}
	if both := notStarted(errors.New("y"), errors.New("x")); onlyStartFailed(both) || !strings.HasPrefix(both.Error(), "y。") {
		t.Fatalf("both = %v", both)
	}
}
