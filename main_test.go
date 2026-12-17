package main

import (
	"bytes"
	"encoding/json"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"
)

// logRotationLimit mirrors the condition in startLogOver: an existing log is
// started over once it grows past 1 << 20 bytes.
const logRotationLimit = 1 << 20

func preserveLogger(t *testing.T) {
	t.Helper()
	writer, flags, prefix := log.Writer(), log.Flags(), log.Prefix()
	t.Cleanup(func() {
		log.SetOutput(writer)
		log.SetFlags(flags)
		log.SetPrefix(prefix)
	})
}

// setupTestLog calls setupLog and closes the log file before TempDir cleanup,
// which would otherwise fail on Windows while the handle is still open. The
// crash output holds its own copy of the handle, so it is reset as well.
func setupTestLog(t *testing.T, path string) {
	t.Helper()
	before := log.Writer()
	setupLog(path, false)
	t.Cleanup(func() { debug.SetCrashOutput(nil, debug.CrashOptions{}) })
	if f, ok := log.Writer().(*os.File); ok && f != before {
		t.Cleanup(func() { f.Close() })
	}
}

// TestSetupLogKeepsCrashes runs itself again in a child process that panics
// after setupLog, then checks that the panic and its stack are in the log.
func TestSetupLogKeepsCrashes(t *testing.T) {
	if path := os.Getenv("SWITCHER_CRASH_LOG"); path != "" {
		setupLog(path, false)
		panic("test crash")
	}

	path := filepath.Join(t.TempDir(), "switcher.log")
	cmd := exec.Command(os.Args[0], "-test.run=^TestSetupLogKeepsCrashes$")
	cmd.Env = append(os.Environ(), "SWITCHER_CRASH_LOG="+path)
	if err := cmd.Run(); err == nil {
		t.Fatal("child process did not crash")
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"panic: test crash", "goroutine ", "TestSetupLogKeepsCrashes"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("log does not contain %q:\n%s", want, got)
		}
	}
}

// The tray starts a long log over once it holds the lock, and the log it
// already opened goes on at the start of the emptied file.
func TestStartLogOverAfterLimit(t *testing.T) {
	preserveLogger(t)

	path := filepath.Join(t.TempDir(), "switcher.log")
	old := bytes.Repeat([]byte("old log line\n"), logRotationLimit/len("old log line\n")+1)
	if len(old) <= logRotationLimit {
		t.Fatalf("test log is %d bytes, want more than %d", len(old), logRotationLimit)
	}
	if err := os.WriteFile(path, old, 0o600); err != nil {
		t.Fatal(err)
	}

	setupTestLog(t, path)
	startLogOver(path)
	log.Print("entry after rotation")

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(got, []byte("old log line")) {
		t.Errorf("log still contains the old entries after rotation (size %d)", len(got))
	}
	if !strings.Contains(string(got), "entry after rotation") {
		t.Errorf("log does not contain the entry written after rotation: %q", got)
	}
}

// Every run opens the log before it knows whether a tray is running: -status,
// which also prints it, -json, and a second tray start that will find the
// first one holding the lock. None of them may start a long log over, or it
// would wipe the running tray's lines. Each runs as a child process, the way
// it would for real.
func TestSetupLogKeepsLongLog(t *testing.T) {
	if path := os.Getenv("SWITCHER_LONG_LOG"); path != "" {
		setupLog(path, os.Getenv("SWITCHER_LOG_CONSOLE") == "yes")
		log.Print("entry from a run without the lock")
		os.Exit(0)
	}

	for _, console := range []string{"yes", "no"} {
		path := filepath.Join(t.TempDir(), "switcher.log")
		old := bytes.Repeat([]byte("tray log line\n"), logRotationLimit/len("tray log line\n")+1)
		if err := os.WriteFile(path, old, 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(os.Args[0], "-test.run=^TestSetupLogKeepsLongLog$")
		cmd.Env = append(os.Environ(), "SWITCHER_LONG_LOG="+path, "SWITCHER_LOG_CONSOLE="+console)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("child process: %v\n%s", err, out)
		}

		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasPrefix(got, old) {
			t.Errorf("console %s: the log was started over (size %d)", console, len(got))
		}
		if !strings.Contains(string(got), "entry from a run without the lock") {
			t.Errorf("console %s: the run's entry is missing from the log", console)
		}
	}
}

// longLog writes a log past the size at which it is started over.
func longLog(t *testing.T, path string) {
	t.Helper()
	write(t, path, strings.Repeat("x", logRotationLimit+1))
}

func logSize(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

// The tray starts a long log over only once it holds the lock. A second
// start that finds a tray running leaves that tray's log alone.
func TestTrayStartsLogOverOnlyWithLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "switcher.log")
	longLog(t, path)

	tray := listenOn(t, "127.0.0.1:0")
	defer tray.Close()
	go serveInstance(tray, func() {}) // a running tray of this version stays
	if _, ok := lockTray("tcp", tray.Addr().String(), path); ok {
		t.Fatal("took the lock from a running tray")
	}
	if logSize(t, path) <= logRotationLimit {
		t.Fatal("a second start emptied the running tray's log")
	}

	lock, ok := lockTray("tcp", freeAddr(t), path)
	if !ok {
		t.Fatal("did not take a free lock")
	}
	lock.Close()
	if logSize(t, path) != 0 {
		t.Fatal("the tray holding the lock did not start the long log over")
	}
}

// -status starts a long log over when it finds no tray, which would
// otherwise never happen while only -status runs. With a tray running, the
// log is the tray's.
func TestStatusStartsLogOverWithoutTray(t *testing.T) {
	tray := listenOn(t, "127.0.0.1:0")
	defer tray.Close()
	s := newSwitcher(t.TempDir())
	longLog(t, logFile(s.dir))
	startStatus(s, "tcp", tray.Addr().String())
	if logSize(t, logFile(s.dir)) <= logRotationLimit {
		t.Fatal("-status emptied the running tray's log")
	}

	s = newSwitcher(t.TempDir())
	longLog(t, logFile(s.dir))
	startStatus(s, "tcp", freeAddr(t))
	if logSize(t, logFile(s.dir)) != 0 {
		t.Fatal("-status without a tray did not start the long log over")
	}
}

func TestStatusJSONShape(t *testing.T) {
	sessionReset := time.Date(2026, 11, 14, 22, 30, 0, 0, time.UTC)
	weeklyReset := time.Date(2026, 11, 20, 9, 15, 0, 0, time.UTC)
	snap := snapshot{
		Active: "uuid-a",
		Accounts: []Account{
			{
				UUID: "uuid-a", Name: "Ada", Email: "ada@example.com", Plan: "Max",
				Usage: &Usage{Session: 42, SessionReset: sessionReset, Weekly: 12, WeeklyReset: weeklyReset,
					CheckedAt: time.Date(2026, 11, 14, 21, 0, 0, 0, time.UTC)},
			},
			{UUID: "uuid-b", Name: "Bob", Email: "bob@example.com", Plan: "Pro", Problem: signedOut},
		},
	}

	data, err := statusJSON(snap, time.Date(2026, 11, 14, 21, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(data) {
		t.Fatalf("not valid JSON: %s", data)
	}

	var got struct {
		Active   string `json:"active"`
		Accounts []struct {
			Name  string `json:"name"`
			Email string `json:"email"`
			Plan  string `json:"plan"`
			Usage *struct {
				Session      float64 `json:"session"`
				SessionReset string  `json:"sessionReset"`
				Weekly       float64 `json:"weekly"`
				WeeklyReset  string  `json:"weeklyReset"`
			} `json:"usage"`
			Problem string `json:"problem"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("not one JSON object: %v\n%s", err, data)
	}
	if got.Active != snap.Active {
		t.Errorf("active = %q, want %q", got.Active, snap.Active)
	}
	if len(got.Accounts) != 2 {
		t.Fatalf("got %d accounts, want 2\n%s", len(got.Accounts), data)
	}

	a := got.Accounts[0]
	if a.Name != "Ada" || a.Email != "ada@example.com" || a.Plan != "Max" {
		t.Errorf("first account = %+v, want Ada, ada@example.com, Max", a)
	}
	if a.Usage == nil {
		t.Fatalf("first account has no usage\n%s", data)
	}
	if a.Usage.Session != 42 || a.Usage.Weekly != 12 {
		t.Errorf("usage = %v / %v, want 42 / 12", a.Usage.Session, a.Usage.Weekly)
	}
	for _, tc := range []struct {
		name string
		got  string
		want time.Time
	}{
		{"session reset", a.Usage.SessionReset, sessionReset},
		{"weekly reset", a.Usage.WeeklyReset, weeklyReset},
	} {
		at, err := time.Parse(time.RFC3339, tc.got)
		if err != nil {
			t.Errorf("%s %q is not RFC 3339: %v", tc.name, tc.got, err)
			continue
		}
		if !at.Equal(tc.want) {
			t.Errorf("%s = %s, want %s", tc.name, at, tc.want)
		}
	}

	b := got.Accounts[1]
	if b.Problem != signedOut || b.Usage != nil {
		t.Errorf("second account = %+v, want problem %q and no usage", b, signedOut)
	}
	if strings.Contains(strings.ToLower(string(data)), "token") {
		t.Errorf("output mentions tokens: %s", data)
	}
}

func TestStatusJSONEmptyAccounts(t *testing.T) {
	data, err := statusJSON(snapshot{}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Accounts []Account `json:"accounts"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Accounts == nil {
		t.Errorf("accounts is null, want an empty list: %s", data)
	}
}

func TestStatusJSONZeroesAWindowWhoseResetHasPassed(t *testing.T) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	snap := snapshot{
		Active: "u",
		Accounts: []Account{{
			UUID: "u", Name: "Ada", Email: "ada@example.com", Plan: "Max",
			Usage: &Usage{
				Session: 97, SessionReset: now.Add(-time.Hour),
				Weekly: 40, WeeklyReset: now.Add(48 * time.Hour),
			},
		}},
	}

	data, err := statusJSON(snap, now)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Accounts []struct {
			Usage *struct {
				Session float64 `json:"session"`
				Weekly  float64 `json:"weekly"`
			} `json:"usage"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("not valid JSON: %v\n%s", err, data)
	}
	if len(got.Accounts) != 1 || got.Accounts[0].Usage == nil {
		t.Fatalf("missing usage in %s", data)
	}
	if got.Accounts[0].Usage.Session != 0 {
		t.Errorf("session = %v, want 0: the reset time has passed", got.Accounts[0].Usage.Session)
	}
	if got.Accounts[0].Usage.Weekly != 40 {
		t.Errorf("weekly = %v, want 40: its reset is still in the future", got.Accounts[0].Usage.Weekly)
	}
	if snap.Accounts[0].Usage.Session != 97 {
		t.Errorf("the snapshot was modified: session = %v, want 97 untouched", snap.Accounts[0].Usage.Session)
	}
}

// An account that has not used its 5-hour window has no reset time. The JSON
// leaves it out instead of printing the year 1 for scripts to trip over.
func TestStatusJSONLeavesOutUnsetResetTimes(t *testing.T) {
	snap := snapshot{Accounts: []Account{{
		UUID: "u", Name: "Ada", Plan: "Pro",
		Usage: &Usage{
			Weekly: 6, WeeklyReset: time.Date(2026, 11, 21, 7, 0, 0, 0, time.UTC),
			CheckedAt: time.Date(2026, 11, 15, 11, 59, 0, 0, time.UTC),
		},
	}}}

	data, err := statusJSON(snap, time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "0001-01-01") {
		t.Errorf("an unset reset time is printed as the year 1:\n%s", data)
	}
	for _, key := range []string{`"sessionReset"`, `"modelReset"`} {
		if strings.Contains(string(data), key) {
			t.Errorf("%s is present although it was never set:\n%s", key, data)
		}
	}
	if !strings.Contains(string(data), `"weeklyReset": "2026-11-21T07:00:00Z"`) {
		t.Errorf("the weekly reset time is missing:\n%s", data)
	}
}

// listenOn holds the single-instance lock at addr, as a running tray does.
func listenOn(t *testing.T, addr string) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// freeAddr is a loopback address that nothing holds.
func freeAddr(t *testing.T) string {
	l := listenOn(t, "127.0.0.1:0")
	defer l.Close()
	return l.Addr().String()
}

const (
	// statusRead is state.json as a -status run reads it at its start.
	statusRead = `{"accounts":[{"uuid":"a","usage":{"session":5,"weekly":10,"checkedAt":"2026-12-01T10:00:00Z"}}],"threshold":96}`
	// traySaved is state.json after a tray turned Auto-switch on and added
	// an account while -status was fetching usage.
	traySaved = `{"accounts":[{"uuid":"a","usage":{"session":5,"weekly":10,"checkedAt":"2026-12-01T10:00:00Z"}},{"uuid":"b"}],"autoSwitch":true,"threshold":96}`
)

// statusRun is a -status run in a temp folder with the lock at addr. It read
// statusRead at its start and then fetched newer usage for account a.
func statusRun(t *testing.T, addr string) *switcher {
	t.Helper()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "state.json"), statusRead)
	s := newSwitcher(dir)
	startStatus(s, "tcp", addr)
	s.account("a").Usage = &Usage{Session: 20, Weekly: 40, CheckedAt: time.Date(2026, 12, 1, 10, 5, 0, 0, time.UTC)}
	return s
}

// saveStatus saves state.json as check does at its end and returns the file.
func saveStatus(t *testing.T, s *switcher) string {
	t.Helper()
	s.mu.Lock()
	s.saveState()
	s.mu.Unlock()
	return read(t, s.statePath())
}

func parseState(t *testing.T, data string) State {
	t.Helper()
	var st State
	if err := json.Unmarshal([]byte(data), &st); err != nil {
		t.Fatal(err)
	}
	return st
}

// -status may run while the tray is running, and the tray owns state.json
// then. Without a tray, -status adds the usage it fetched.
func TestStatusSavesStateOnlyWithoutTray(t *testing.T) {
	// A tray holds the lock when -status starts: -status leaves the file
	// alone, even after the tray quit, which may have saved it last.
	tray := listenOn(t, "127.0.0.1:0")
	s := statusRun(t, tray.Addr().String())
	write(t, s.statePath(), traySaved)
	if got := saveStatus(t, s); got != traySaved {
		t.Fatalf("-status saved state.json while the tray ran:\n%s", got)
	}
	tray.Close()
	if got := saveStatus(t, s); got != traySaved {
		t.Fatalf("-status saved state.json after the tray quit:\n%s", got)
	}

	// No tray: -status adds the usage it fetched.
	addr := freeAddr(t)
	s = statusRun(t, addr)
	if st := parseState(t, saveStatus(t, s)); st.Accounts[0].Usage.Weekly != 40 {
		t.Fatalf("-status without a tray did not save its usage: %+v", st.Accounts[0].Usage)
	}

	// A tray that starts meanwhile owns the file from then on.
	tray = listenOn(t, addr)
	defer tray.Close()
	write(t, s.statePath(), traySaved)
	if got := saveStatus(t, s); got != traySaved {
		t.Fatalf("-status saved state.json over a tray that started meanwhile:\n%s", got)
	}
}

// A tray can start, save a setting and quit while -status fetches usage, so
// -status finds no tray either time it looks. It then adds only its usage to
// state.json as the tray left it, and writes back nothing else it read.
func TestStatusAddsOnlyItsUsage(t *testing.T) {
	addr := freeAddr(t)
	s := statusRun(t, addr) // no tray as -status starts
	tray := listenOn(t, addr)
	write(t, s.statePath(), traySaved)
	tray.Close() // the tray quit before -status saves
	st := parseState(t, saveStatus(t, s))
	if !st.AutoSwitch || len(st.Accounts) != 2 {
		t.Fatalf("-status wrote back the state it read at its start: %+v", st)
	}
	if u := st.Accounts[0].Usage; u == nil || u.Weekly != 40 {
		t.Fatalf("-status did not add the usage it fetched: %+v", u)
	}

	// Usage saved after -status fetched its own stays.
	newer := `{"accounts":[{"uuid":"a","usage":{"weekly":70,"checkedAt":"2026-12-01T10:09:00Z"}}],"threshold":96}`
	write(t, s.statePath(), newer)
	if st := parseState(t, saveStatus(t, s)); st.Accounts[0].Usage.Weekly != 70 {
		t.Fatalf("-status replaced newer usage with its own: %+v", st.Accounts[0].Usage)
	}

	// A state.json that cannot be read is left alone.
	write(t, s.statePath(), "{broken")
	if got := saveStatus(t, s); got != "{broken" {
		t.Fatalf("-status wrote over a state.json it could not read:\n%s", got)
	}

	// Without a state.json yet, nothing can be lost: -status saves what it has.
	if err := os.Remove(s.statePath()); err != nil {
		t.Fatal(err)
	}
	if st := parseState(t, saveStatus(t, s)); len(st.Accounts) != 1 || st.Accounts[0].Usage.Weekly != 40 {
		t.Fatalf("-status did not start state.json: %+v", st)
	}
}

func TestSetupLogKeepsFileBelowLimit(t *testing.T) {
	preserveLogger(t)

	path := filepath.Join(t.TempDir(), "switcher.log")
	kept := bytes.Repeat([]byte("k"), logRotationLimit-1)
	if err := os.WriteFile(path, kept, 0o600); err != nil {
		t.Fatal(err)
	}

	setupTestLog(t, path)
	startLogOver(path)
	log.Print("entry appended below limit")

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(got, kept) {
		t.Errorf("log below the limit was truncated or rewritten (size %d)", len(got))
	}
	if !strings.Contains(string(got), "entry appended below limit") {
		t.Errorf("log does not contain the entry written below the limit: %q", got[len(kept):])
	}
}
