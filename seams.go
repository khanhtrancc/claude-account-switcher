package main

import (
	"os/exec"
	"time"
)

// Tests replace these, so that a switch in a test never quits, starts or
// looks for the real Claude app, never reads Claude's data folder or the
// Claude Code transcripts, never reads a sign-in token, never opens a
// dialog, never holds the computer awake and never waits on a real timer. Production code calls them in place
// of the functions they hold. A test points a switcher at a fake data folder
// with its appDir. Programs the switcher starts through runProgram are faked
// too; so far that is caffeinate on macOS.
var (
	appData       = claudeDesktop
	appRunning    = desktopRunning
	quitApp       = quitDesktop
	launchApp     = startDesktop
	restartLaunch = desktopRestartLaunch
	keepAwake     = holdAwake
	freeLater     = func(wait time.Duration, free func()) { time.AfterFunc(wait, free) }
	projectsDir   = claudeProjectsDir
	chooseChats   = chooseResume
	readToken     = accessToken
	runProgram    = exec.CommandContext
)
