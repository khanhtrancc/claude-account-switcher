package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeClaude replaces the process check and the quit request for one test.
func fakeClaude(t *testing.T, quits bool) (asked *atomic.Int32) {
	t.Helper()
	asked = &atomic.Int32{}
	var running atomic.Bool
	running.Store(true)
	oldRunning, oldAsk, oldWait, oldGrace := claudeRunning, askQuit, quitWait, quitGrace
	t.Cleanup(func() { claudeRunning, askQuit, quitWait, quitGrace = oldRunning, oldAsk, oldWait, oldGrace })
	claudeRunning = running.Load
	askQuit = func() {
		asked.Add(1)
		if quits {
			running.Store(false)
		}
	}
	quitWait, quitGrace = time.Second, 10*time.Millisecond
	t.Cleanup(func() { startFrom = "" })
	fakePrograms(t, nil) // the look for where Claude is installed
	return asked
}

func TestQuitDesktopWaitsForClaude(t *testing.T) {
	asked := fakeClaude(t, true)
	if err := quitDesktop(); err != nil {
		t.Fatalf("quit = %v, want nil", err)
	}
	if asked.Load() != 1 {
		t.Fatalf("asked %d times, want once", asked.Load())
	}
}

// Claude asking whether to stop running chats, with nobody answering, must
// call the switch off rather than end Claude. The real quit request runs
// against fake programs: nothing runs but lookups and the request to quit.
func TestQuitDesktopNeverForcesClaude(t *testing.T) {
	realAsk := askQuit
	fakeClaude(t, false)
	askQuit = realAsk
	ran := fakePrograms(t, nil)
	err := quitDesktop()
	if !errors.Is(err, errStillRunning) {
		t.Fatalf("quit = %v, want errStillRunning", err)
	}
	quits := 0
	for _, cmd := range ran() {
		switch {
		case strings.HasPrefix(cmd, "osascript -e ") && strings.HasSuffix(cmd, " to quit"):
			quits++
		case strings.HasPrefix(cmd, "lsappinfo info "):
		default:
			t.Fatalf("ran %q, want only lookups and the request to quit", cmd)
		}
	}
	if quits != 1 {
		t.Fatalf("asked Claude to quit %d times, want once", quits)
	}
	if !desktopRunning() {
		t.Fatal("Claude was ended")
	}
}

// Claude started again during the grace period is not gone.
func TestWaitGoneRechecksAfterGrace(t *testing.T) {
	fakeClaude(t, false)
	var calls atomic.Int32
	claudeRunning = func() bool { return calls.Add(1) != 1 } // gone once, then back
	if waitGone(300 * time.Millisecond) {
		t.Fatal("reported Claude gone although it came back")
	}
}

// A switch called off while Claude still asks whether to stop running chats
// says what to do when the user answers Quit later: nobody starts Claude
// again then.
func TestStillRunningSaysToStartClaude(t *testing.T) {
	if got := errStillRunning.Error(); !strings.Contains(got, "start Claude again yourself") {
		t.Fatalf("error = %q", got)
	}
}

// The menu says why the switch was called off in its own language.
func TestStillRunningInChinese(t *testing.T) {
	inChinese(t)
	if got := errStillRunning.Error(); !strings.HasPrefix(got, "Claude 在一分钟内没有退出") || !strings.Contains(got, "请自己重新启动 Claude") {
		t.Fatalf("error = %q", got)
	}
}

func TestFindClaude(t *testing.T) {
	for _, c := range []struct {
		name          string
		pgrep, lsinfo fakeProgram
		want          bool
	}{
		{"process found", fakeProgram{code: 0}, fakeProgram{}, true},
		{"process renamed, app ID found", fakeProgram{code: 1}, fakeProgram{out: "\"pid\"=4242\n"}, true},
		{"not running", fakeProgram{code: 1}, fakeProgram{}, false},
		{"pgrep failed", fakeProgram{code: 2}, fakeProgram{}, true},
		{"lsappinfo failed", fakeProgram{code: 1}, fakeProgram{code: 1}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			fakePrograms(t, map[string]fakeProgram{"pgrep": c.pgrep, "lsappinfo": c.lsinfo})
			if got := findClaude(); got != c.want {
				t.Fatalf("running = %v, want %v", got, c.want)
			}
		})
	}
}

func TestQuitAndStartByAppID(t *testing.T) {
	byID := `osascript -e tell application id "com.anthropic.claudefordesktop" to quit`
	byName := `osascript -e tell application "Claude" to quit`
	for _, c := range []struct {
		name   string
		answer fakeProgram
		want   []string
	}{
		{"quit by ID", fakeProgram{}, []string{byID}},
		{"no app with that ID", fakeProgram{"execution error: Can’t get application id. (-1728)", 1}, []string{byID, byName}},
		{"quit canceled", fakeProgram{"execution error: User canceled. (-128)", 1}, []string{byID}},
	} {
		ran := fakePrograms(t, map[string]fakeProgram{"osascript": c.answer})
		askQuit()
		if got := ran(); !slices.Equal(got, c.want) {
			t.Errorf("%s: ran %q, want %q", c.name, got, c.want)
		}
	}

	t.Cleanup(func() { startFrom = "" })
	startFrom = fakeBundle(t, "Claude.app")
	ran := fakePrograms(t, nil)
	if err := startDesktop(""); err != nil {
		t.Fatal(err)
	}
	if got := ran(); len(got) != 1 || got[0] != "open "+startFrom {
		t.Fatalf("started with %q, want the copy that was running", got)
	}

	// The copy that ran cannot be started: no other copy is opened instead.
	ran = fakePrograms(t, map[string]fakeProgram{"open": {code: 1}})
	if err := startDesktop(""); err == nil || !strings.Contains(err.Error(), startFrom) {
		t.Fatalf("start = %v, want an error naming the copy", err)
	}
	if got := ran(); len(got) != 1 || got[0] != "open "+startFrom {
		t.Fatalf("started with %q, want only the copy that was running", got)
	}

	// Where Claude runs is not known: started by its name, as before.
	startFrom = ""
	ran = fakePrograms(t, nil)
	if err := startDesktop(""); err != nil {
		t.Fatal(err)
	}
	if got := ran(); len(got) != 1 || got[0] != "open -a Claude" {
		t.Fatalf("started with %q, want Claude by its name", got)
	}
}

// fakeBundle is an empty folder named like an app, in a temp dir.
func fakeBundle(t *testing.T, name string) string {
	t.Helper()
	app := filepath.Join(t.TempDir(), name)
	if err := os.Mkdir(app, 0o700); err != nil {
		t.Fatal(err)
	}
	return app
}

// A switch starts the copy of Claude that was running when it quit, looked
// up right before the quit, not a path remembered from an earlier look,
// which can be an old copy that still exists. When the lookup fails, or
// Claude was not running, it starts Claude by its name, as before.
func TestStartUsesTheCopyFoundAtQuit(t *testing.T) {
	stale, now := fakeBundle(t, "Claude.app"), fakeBundle(t, "Claude.app")
	for _, c := range []struct {
		name    string
		running bool
		lookup  fakeProgram
		want    string
	}{
		{"found at the quit", true, fakeProgram{out: `"LSBundlePath"="` + now + `"` + "\n"}, "open " + now},
		{"lookup failed", true, fakeProgram{code: 1}, "open -a Claude"},
		{"lookup said nothing useful", true, fakeProgram{out: `"LSBundlePath"=[ NULL ]` + "\n"}, "open -a Claude"},
		{"Claude was not running", false, fakeProgram{out: `"LSBundlePath"="` + now + `"` + "\n"}, "open -a Claude"},
	} {
		t.Run(c.name, func(t *testing.T) {
			fakeClaude(t, true)
			if !c.running {
				claudeRunning = func() bool { return false }
			}
			fakePrograms(t, map[string]fakeProgram{"lsappinfo": c.lookup})
			if err := quitDesktop(); err != nil {
				t.Fatal(err)
			}
			ran := fakePrograms(t, nil)
			if err := startDesktop(stale); err != nil {
				t.Fatal(err)
			}
			if got := ran(); len(got) != 1 || got[0] != c.want {
				t.Fatalf("started with %q, want %q", got, c.want)
			}
		})
	}
}

// lsappinfo's answers, as macOS 14.5 prints them.
func TestLsappinfoAnswers(t *testing.T) {
	for _, c := range []struct {
		out  string
		pid  int
		path string
	}{
		{"\"pid\"=813\n", 813, ""},
		{"\"LSBundlePath\"=\"/Applications/Claude.app\"\n", 0, "/Applications/Claude.app"},
		{"\"LSBundlePath\"=\"/Users/ada/Applications/Claude Beta.app\"\n", 0, "/Users/ada/Applications/Claude Beta.app"},
		{"", 0, ""}, // an app that does not run: nothing, exit code 0
		{"\"pid\"=\n", 0, ""},
		{"something else\n", 0, ""},
	} {
		if got := appPID([]byte(c.out)); got != c.pid {
			t.Errorf("appPID(%q) = %d, want %d", c.out, got, c.pid)
		}
		if got := lsappinfoValue([]byte(c.out), "LSBundlePath"); got != c.path {
			t.Errorf("bundle path in %q = %q, want %q", c.out, got, c.path)
		}
	}
}

// The real lsappinfo still answers in that format. It only asks about
// Finder, never about Claude, and only runs when
// CLAUDE_ACCOUNT_SWITCHER_HOST_TESTS=1.
func TestLsappinfoOnThisMac(t *testing.T) {
	if os.Getenv("CLAUDE_ACCOUNT_SWITCHER_HOST_TESTS") != "1" {
		t.Skip("set CLAUDE_ACCOUNT_SWITCHER_HOST_TESTS=1 to ask this Mac's lsappinfo about Finder")
	}
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "lsappinfo", "info", "-only", "pid", "-app", "com.apple.finder").Output()
	if err != nil || len(out) == 0 {
		t.Skip("no Finder here")
	}
	if appPID(out) <= 0 {
		t.Fatalf("could not read a pid from %q", out)
	}
}
