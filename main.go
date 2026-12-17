// Command claude-account-switcher is a tray tool for the Claude desktop app.
// It switches the app between signed-in accounts without signing in again,
// keeps Claude Code chats visible in every account and shows plan usage.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime/debug"
	"time"

	"fyne.io/systray"
)

const version = "0.7.1"

func main() {
	// The dialog processes started by askInDialogProcess.
	if len(os.Args) == 2 && os.Args[1] == resumeFlag {
		os.Exit(runResumeDialog())
	}
	if len(os.Args) == 2 && os.Args[1] == thresholdFlag {
		os.Exit(runThresholdDialog())
	}
	status := flag.Bool("status", false, "print accounts and usage, then exit")
	asJSON := flag.Bool("json", false, "print -status as JSON (implies -status)")
	showVersion := flag.Bool("version", false, "print the version, then exit")
	flag.Parse()

	if *showVersion {
		fmt.Printf("claude-account-switcher %s\n", version)
		return
	}

	dir, err := dataDir()
	if err != nil {
		log.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		log.Fatal(err)
	}
	logPath := logFile(dir)
	setupLog(logPath, *status)
	s := newSwitcher(dir)
	language = chooseLanguage(s.st.Language, systemLanguages())

	if *status || *asJSON {
		printStatus(s, *asJSON)
		return
	}

	if relaunchOutsideDesktop(dir) {
		return
	}

	network, addr := instanceAddress()
	lock, ok := lockTray(network, addr, logPath)
	if !ok {
		return
	}
	defer lock.Close()
	go removeReplaced()

	log.Printf("claude-account-switcher %s, app data in %s, language %s", version, claudeDesktop().dir, language)
	t := &tray{s: s, updates: make(chan struct{}, 1)}
	// When a newer version starts, a running switch finishes first and no new
	// one begins before this one quits.
	go serveInstance(lock, func() {
		for !t.s.busy.CompareAndSwap(false, true) {
			time.Sleep(200 * time.Millisecond)
		}
		systray.Quit()
	})
	systray.Run(t.onReady, func() {})
}

// dataDir is the switcher's folder in the home folder, because the Store app
// redirects AppData for everything it starts but leaves the home folder alone.
func dataDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude-account-switcher"), nil
}

// setupLog adds to switcher.log; only startLogOver starts it over.
// A tray app has no usable stderr on Windows, so only -status also prints there.
// A panic or fatal error goes to the log too, or a crash would leave no trace.
func setupLog(path string, console bool) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	if err := debug.SetCrashOutput(f, debug.CrashOptions{}); err != nil {
		log.Printf("crash output: %v", err)
	}
	if console {
		log.SetOutput(io.MultiWriter(f, os.Stderr))
	} else {
		log.SetOutput(f)
	}
}

// logFile is the path of switcher.log in the data folder dir.
func logFile(dir string) string { return filepath.Join(dir, "switcher.log") }

// lockTray takes the single-instance lock at addr for the tray and, holding
// it, starts an overlong log at logPath over: no other tray writes to the
// log now. A start that finds a tray running leaves the log alone.
func lockTray(network, addr, logPath string) (net.Listener, bool) {
	lock, ok := takeInstance(network, addr)
	if ok {
		startLogOver(logPath)
	}
	return lock, ok
}

// startLogOver empties switcher.log once it has passed 1 MB. Only a run
// that knows no other switcher writes to the log does that: the tray once it
// holds the single-instance lock, and -status when it finds no tray. The
// open log goes on adding at the new end.
func startLogOver(path string) {
	if info, err := os.Stat(path); err == nil && info.Size() > 1<<20 {
		if err := os.Truncate(path, 0); err != nil {
			log.Printf("start the log over: %v", err)
		}
	}
}

// statusReport is the -status -json output: the active account's UUID and
// every saved account with its usage. Account holds no sign-in data.
type statusReport struct {
	Active   string    `json:"active"`
	Accounts []Account `json:"accounts"`
}

func statusJSON(snap snapshot, now time.Time) ([]byte, error) {
	accounts := make([]Account, len(snap.Accounts))
	copy(accounts, snap.Accounts)
	// Match the human output: a window whose reset time has passed reads as
	// zero. Without this, a failed usage refresh leaves stale numbers here
	// while usageText shows the window as free again.
	for i, a := range accounts {
		if a.Usage != nil {
			current := a.Usage.current(now)
			accounts[i].Usage = &current
		}
	}
	report := statusReport{Active: snap.Active, Accounts: accounts}
	if report.Accounts == nil {
		report.Accounts = []Account{}
	}
	return json.MarshalIndent(report, "", "  ")
}

// startStatus readies s for a -status run, with the single-instance lock at
// addr. A running tray owns state.json and the log, so -status then leaves
// the file alone and only adds to the log. Without a tray, -status adds the
// usage it fetched to the file, so the next run does not ask the server
// again too soon. The tray is looked for now and again at each save: one
// that ran now may have changed the file before it quit, and one that
// starts meanwhile owns the file from then on.
func startStatus(s *switcher, network, addr string) {
	trayAtStart := trayHolds(network, addr)
	if !trayAtStart {
		// No tray starts the log over, so -status does, or a status bar
		// that runs it often would grow the log without end.
		startLogOver(logFile(s.dir))
	}
	s.ownsState = func() bool { return !trayAtStart && !trayHolds(network, addr) }
}

// printStatus checks once and prints what the menu would show. It only reports:
// a switch that is due is left to the tray.
func printStatus(s *switcher, asJSON bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	network, addr := instanceAddress()
	startStatus(s, network, addr)
	s.check(ctx)
	snap := s.snapshot()
	if asJSON {
		data, err := statusJSON(snap, time.Now())
		if err != nil {
			log.Printf("print status as JSON: %v", err)
			return
		}
		fmt.Println(string(data))
		return
	}
	if len(snap.Accounts) == 0 {
		fmt.Println(tr("no accounts yet, sign in to Claude", "还没有账号，请先在 Claude 中登录"))
	}
	for _, a := range snap.Accounts {
		mark := " "
		if a.UUID == snap.Active {
			mark = "*"
		}
		fmt.Printf("%s %s  %s\n", mark, a.label(), usageText(a, snap.Threshold, time.Now()))
	}
}
