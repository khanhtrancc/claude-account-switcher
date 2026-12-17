package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeProgramEnv makes the test binary act as a faked program: it prints the
// value and exits with the code in fakeCodeEnv. See fakePrograms.
const (
	fakeProgramEnv = "CLAUDE_ACCOUNT_SWITCHER_FAKE_PROGRAM_OUT"
	fakeCodeEnv    = "CLAUDE_ACCOUNT_SWITCHER_FAKE_PROGRAM_CODE"
)

// TestMain makes every test whose switch reaches the real Claude app, its
// data, the Claude Code transcripts, a sign-in token, a dialog, the
// computer's sleep, a timer or a program started through runProgram crash
// instead, so running the tests on a computer where Claude is open cannot
// disturb it. The token read guards the usage check too: it cannot ask
// anything without a token.
func TestMain(m *testing.M) {
	if out, ok := os.LookupEnv(fakeProgramEnv); ok {
		fmt.Print(out)
		code, _ := strconv.Atoi(os.Getenv(fakeCodeEnv))
		os.Exit(code)
	}
	appData = func() desktop { panic("a test used the real Claude data folder; set the switcher's appDir") }
	appRunning = func() bool { panic("a test asked whether the real Claude runs; call fakeApp") }
	quitApp = func() error { panic("a test tried to quit the real Claude; call fakeApp") }
	launchApp = func(string, ...string) error { panic("a test tried to start the real Claude; call fakeApp") }
	restartLaunch = func() (string, []string) { panic("a test looked at how the real Claude was started; call fakeApp") }
	keepAwake = func(string) (func(), error) { panic("a test kept the computer awake; call fakeApp") }
	freeLater = func(time.Duration, func()) { panic("a test started a real timer; call fakeApp") }
	projectsDir = func() string { panic("a test read the real Claude Code transcripts; call fakeApp") }
	chooseChats = func(string, []cutChat, time.Duration) []bool { panic("a test opened the resume dialog; call fakeApp") }
	readToken = func(string, string) (string, error) {
		panic("a test read a sign-in token, the way the usage check does; no test may reach it")
	}
	runProgram = func(context.Context, string, ...string) *exec.Cmd {
		panic("a test ran a program; call fakePrograms")
	}
	os.Exit(m.Run())
}

// fakeClaudeApp is a Claude data folder and a Claude Code transcripts folder
// in temp dirs, and a record of what a test asked of the app.
type fakeClaudeApp struct {
	d        desktop
	projects string
	mu       sync.Mutex
	// running is what the fake reports when asked whether Claude runs. A
	// quit that works ends it, a start that works sets it.
	running   bool
	quits     int
	launches  int
	quitErr   error
	launchErr error
	keep      func(chats []cutChat) []bool
	asked     []cutChat
	// restartExe and restartArgs are how the running Claude was started, as
	// the platform reports it; launched is each start's program and options.
	restartExe  string
	restartArgs []string
	launched    [][]string
	// holds counts keep-awake holds taken, frees the ones given back.
	// atQuit and atLaunch are both counts at the last quit and start.
	holds, frees     int
	atQuit, atLaunch [2]int
	// later holds what freeLater was asked to run, and after how long.
	later []delayed
}

// delayed is a call freeLater was asked to make.
type delayed struct {
	wait time.Duration
	run  func()
}

// timers returns the calls freeLater was asked to make so far.
func (f *fakeClaudeApp) timers() []delayed {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]delayed(nil), f.later...)
}

func (f *fakeClaudeApp) count() (quits, launches int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.quits, f.launches
}

// awake reports how many keep-awake holds were taken and given back.
func (f *fakeClaudeApp) awake() (holds, frees int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.holds, f.frees
}

// newSwitcher is a switcher with its own state folder that works on the fake
// Claude's data folder.
func (f *fakeClaudeApp) newSwitcher(t *testing.T) *switcher {
	t.Helper()
	s := newSwitcher(t.TempDir())
	s.appDir = f.d.dir
	return s
}

// fakeApp replaces the real Claude with a fake one for the rest of the test.
// Nobody answering the resume dialog keeps every chat, as in the real one.
func fakeApp(t *testing.T) *fakeClaudeApp {
	t.Helper()
	f := &fakeClaudeApp{d: desktop{dir: t.TempDir()}, projects: t.TempDir()}
	oldRunning, oldQuit, oldLaunch, oldRestart, oldAwake, oldLater := appRunning, quitApp, launchApp, restartLaunch, keepAwake, freeLater
	oldProjects, oldChoose := projectsDir, chooseChats
	t.Cleanup(func() {
		appRunning, quitApp, launchApp, restartLaunch, keepAwake, freeLater = oldRunning, oldQuit, oldLaunch, oldRestart, oldAwake, oldLater
		projectsDir, chooseChats = oldProjects, oldChoose
	})
	projectsDir = func() string { return f.projects }
	appRunning = func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.running
	}
	quitApp = func() error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.quits++
		f.atQuit = [2]int{f.holds, f.frees}
		if f.quitErr == nil {
			f.running = false
		}
		return f.quitErr
	}
	launchApp = func(exe string, args ...string) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.launches++
		f.atLaunch = [2]int{f.holds, f.frees}
		f.launched = append(f.launched, append([]string{exe}, args...))
		if f.launchErr == nil {
			f.running = true
		}
		return f.launchErr
	}
	freeLater = func(wait time.Duration, free func()) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.later = append(f.later, delayed{wait, free})
	}
	restartLaunch = func() (string, []string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.restartExe, f.restartArgs
	}
	keepAwake = func(string) (func(), error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.holds++
		return func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.frees++
		}, nil
	}
	chooseChats = func(_ string, chats []cutChat, _ time.Duration) []bool {
		f.mu.Lock()
		f.asked = append(f.asked, chats...)
		keep := f.keep
		f.mu.Unlock()
		if keep != nil {
			return keep(chats)
		}
		all := make([]bool, len(chats))
		for i := range all {
			all[i] = true
		}
		return all
	}
	return f
}

// fakeProgram is what a faked program prints and its exit code.
type fakeProgram struct {
	out  string
	code int
}

// fakePrograms answers programs run through runProgram from answers, keyed
// by program name, and returns the command lines run so far. Programs
// without an answer print nothing and exit 0. What runs instead is this test
// binary, which TestMain turns into the faked program, so it works on every
// platform.
func fakePrograms(t *testing.T, answers map[string]fakeProgram) func() []string {
	t.Helper()
	var mu sync.Mutex
	var ran []string
	old := runProgram
	t.Cleanup(func() { runProgram = old })
	runProgram = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		mu.Lock()
		ran = append(ran, strings.Join(append([]string{name}, args...), " "))
		mu.Unlock()
		a := answers[name]
		cmd := exec.CommandContext(ctx, os.Args[0])
		cmd.Env = append(os.Environ(), fakeProgramEnv+"="+a.out, fakeCodeEnv+"="+strconv.Itoa(a.code))
		return cmd
	}
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), ran...)
	}
}

// signInAs writes a config.json signed in as account, the way Claude does.
func signInAs(t *testing.T, path, account, token string) {
	t.Helper()
	write(t, path, "{\n\t\"locale\": \"en-US\",\n\t\"oauth:tokenCacheV2\": \""+token+"\",\n\t\"lastKnownAccountUuid\": \""+account+"\"\n}")
}

// twoAccounts is a switcher on the fake Claude, signed in as a, with a saved
// sign-in for b.
func twoAccounts(t *testing.T, f *fakeClaudeApp) *switcher {
	t.Helper()
	signInAs(t, f.d.configPath(), "a", "djEwA")
	write(t, f.d.cookieFiles()[0], "cookies-a")
	s := f.newSwitcher(t)
	s.st.Accounts = []*Account{{UUID: "a", Org: "oa", Name: "Ada"}, {UUID: "b", Org: "ob", Name: "Bea"}}
	s.active = "a"
	signInAs(t, filepath.Join(s.profileDir("b"), "config.json"), "b", "djEwB")
	write(t, filepath.Join(s.profileDir("b"), "Cookies"), "cookies-b")
	return s
}

// A faked program prints its answer and exits with its code, on every
// platform.
func TestFakePrograms(t *testing.T) {
	ran := fakePrograms(t, map[string]fakeProgram{"lookup": {out: "\"pid\"=42\n", code: 3}})
	out, err := runProgram(context.Background(), "lookup", "-x", "Claude").Output()
	var exit *exec.ExitError
	if string(out) != "\"pid\"=42\n" || !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Fatalf("got %q, %v; want the answer and exit code 3", out, err)
	}
	if err := runProgram(context.Background(), "other").Run(); err != nil {
		t.Fatalf("a program without an answer failed: %v", err)
	}
	if got := ran(); len(got) != 2 || got[0] != "lookup -x Claude" || got[1] != "other" {
		t.Fatalf("ran %q", got)
	}
}

// A test that would reach the usage check, for example through a switch
// that worked and refreshes afterwards, stops at the token read.
func TestTokenReadIsGuarded(t *testing.T) {
	f := fakeApp(t)
	s := twoAccounts(t, f)
	defer func() {
		if recover() == nil {
			t.Fatal("read a sign-in token")
		}
	}()
	_, _ = s.tokenFor("a", "a")
}
