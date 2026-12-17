package main

import (
	"strings"
	"testing"
	"time"
)

func titles(ns []notice) []string {
	var out []string
	for _, n := range ns {
		out = append(out, n.title)
	}
	return out
}

func TestNotices(t *testing.T) {
	now := time.Now()
	s := newSwitcher(t.TempDir())
	a := &Account{UUID: "a", Name: "Work", Usage: &Usage{Session: 50, SessionReset: now.Add(2 * time.Hour), CheckedAt: now}}
	b := &Account{UUID: "b", Name: "Home", Usage: &Usage{Session: 20, CheckedAt: now}}
	s.st.Accounts = []*Account{a, b}
	s.active = "a"

	if got := s.notices(nil, now); len(got) != 0 {
		t.Fatalf("first look said %q", titles(got))
	}

	// The active account gets nearly full and Auto-switch has nowhere to go.
	a.Usage.Session = 97
	got := s.notices(nil, now)
	if len(got) != 1 || got[0].title != "Work is nearly full" || !strings.Contains(got[0].body, "Home has the most room left.") {
		t.Fatalf("nearly full: %+v", got)
	}
	if got := s.notices(nil, now); len(got) != 0 {
		t.Fatalf("still full said %q again", titles(got))
	}

	// Its 5 hours reset while it is still active.
	later := now.Add(3 * time.Hour)
	b.Usage.CheckedAt = later
	got = s.notices(nil, later)
	if len(got) != 1 || got[0].title != "Work has room again" {
		t.Fatalf("reset: %+v", got)
	}

	// Signed out says so once.
	b.Problem = signedOut
	got = s.notices(nil, later)
	if len(got) != 1 || got[0].title != "Home is signed out" {
		t.Fatalf("signed out: %+v", got)
	}
	if got := s.notices(nil, later); len(got) != 0 {
		t.Fatalf("still signed out said %q again", titles(got))
	}
}

// An auto switch that is about to happen says so itself, so nearly full
// stays quiet.
func TestNoticesQuietBeforeAutoSwitch(t *testing.T) {
	now := time.Now()
	s := newSwitcher(t.TempDir())
	a := &Account{UUID: "a", Usage: &Usage{Session: 50, CheckedAt: now}}
	b := &Account{UUID: "b", Usage: &Usage{Session: 20, CheckedAt: now}}
	s.st.Accounts = []*Account{a, b}
	s.active = "a"
	s.notices(nil, now)
	a.Usage.Session = 97
	if got := s.notices(b, now); len(got) != 0 {
		t.Fatalf("said %q before the auto switch", titles(got))
	}
}

// An account that is not active and has room again only matters while the
// active one is full.
func TestNoticesRoomAgainOnlyWhenNeeded(t *testing.T) {
	now := time.Now()
	s := newSwitcher(t.TempDir())
	a := &Account{UUID: "a", Usage: &Usage{Session: 20, CheckedAt: now}}
	b := &Account{UUID: "b", Name: "Home", Usage: &Usage{Session: 99, SessionReset: now.Add(time.Hour), CheckedAt: now}}
	s.st.Accounts = []*Account{a, b}
	s.active = "a"
	s.notices(nil, now)
	later := now.Add(2 * time.Hour)
	if got := s.notices(nil, later); len(got) != 0 {
		t.Fatalf("active has room, still said %q", titles(got))
	}

	b.Usage = &Usage{Session: 99, SessionReset: later.Add(time.Hour), CheckedAt: later}
	a.Usage.Session = 98
	s.notices(b, later)
	last := later.Add(2 * time.Hour)
	got := s.notices(nil, last)
	if len(got) != 1 || got[0].title != "Home has room again" {
		t.Fatalf("active full, Home reset: %+v", got)
	}
}

func TestSwitchNotice(t *testing.T) {
	now := time.Now()
	s := newSwitcher(t.TempDir())
	s.st.Accounts = []*Account{{UUID: "a", Name: "Work"}, {UUID: "b", Name: "Home"}}
	n := s.switchNotice(s.st.Accounts[1], nearlyFull, "a", now)
	if n.title != "Switched to Home" || n.body != "Work was nearly full." {
		t.Fatalf("nearly full: %+v", n)
	}
	s.st.SpendUntil = now.Add(time.Hour)
	if n := s.switchNotice(s.st.Accounts[1], spendWeekly, "a", now); !strings.HasPrefix(n.body, "To use up its week") {
		t.Fatalf("spend weekly: %+v", n)
	}
}

func TestSendRespectsToggle(t *testing.T) {
	s := newSwitcher(t.TempDir())
	var shown []notice
	ns := []notice{{"t", "b"}}
	s.send(ns) // -status: nothing to show them
	s.notify = func(n notice) { shown = append(shown, n) }
	s.st.NoNotifications = true
	s.send(ns)
	if len(shown) != 0 {
		t.Fatal("shown while turned off")
	}
	s.st.NoNotifications = false
	s.send(ns)
	if len(shown) != 1 {
		t.Fatalf("shown %d, want 1", len(shown))
	}
}
