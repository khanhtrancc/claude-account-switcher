package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// stillClosed is a Claude that stays closed.
func stillClosed() bool { return true }

// journal builds a journal the way Claude writes one.
func journal(data string, over ...string) string {
	if len(over) == 1 {
		over = append(over, ".")
	}
	return sha256Hex([]byte(data)) + " " + over[0] + " " + over[1] + "\n" + data
}

// claudeWouldApply checks a leftover journal the way Claude does on its start,
// as read from Claude 4.16336.0 and 18.19841.1.
func claudeWouldApply(d desktop) bool {
	j, err := os.ReadFile(d.journalPath())
	if err != nil {
		return false
	}
	head, data, ok := strings.Cut(string(j), "\n")
	fields := strings.Split(head, " ")
	if !ok || len(fields) < 2 || fields[0] != sha256Hex([]byte(data)) {
		return false
	}
	cur := "-"
	if b, err := os.ReadFile(d.configPath()); err == nil {
		cur = sha256Hex(b)
	}
	return slices.Contains(fields[1:], cur)
}

func TestSettleJournal(t *testing.T) {
	const old, last = "{\n\t\"a\": 1\n}", "{\n\t\"a\": 1,\n\t\"cleanExit\": true\n}"
	bom := "\xef\xbb\xbf" + last
	for _, c := range []struct {
		name    string
		config  *string // nil: no config.json
		journal string
		applied *string // the config.json Claude would end up with, nil when it drops the journal
	}{
		{"last save not in config.json yet", ptr(old), journal(last, sha256Hex([]byte(old))), ptr(last)},
		{"written over the second digest", ptr(old), journal(last, sha256Hex([]byte("an older file")), sha256Hex([]byte(old))), ptr(last)},
		{"no config.json before", nil, journal(last, "-"), ptr(last)},
		{"data with a byte order mark", ptr(old), journal(bom, sha256Hex([]byte(old))), ptr(bom)},
		{"already in config.json", ptr(last), journal(last, sha256Hex([]byte(old))), nil},
		{"config.json changed since", ptr("{}"), journal(last, sha256Hex([]byte(old))), nil},
		{"torn journal", ptr(old), strings.TrimSuffix(journal(last, sha256Hex([]byte(old))), "true\n}"), nil},
		{"torn journal, data still JSON", ptr(old), sha256Hex([]byte("{}")) + " " + sha256Hex([]byte(old)) + " .\n" + last, nil},
		// Claude would apply this one and lose its settings; it is removed instead.
		{"not JSON", ptr(old), journal("v10garbage", sha256Hex([]byte(old))), nil},
		{"empty", ptr(old), "", nil},
		{"cut off in the first line", ptr(old), journal(last, sha256Hex([]byte(old)))[:100], nil},
		{"first line only", ptr(old), sha256Hex([]byte(last)) + " " + sha256Hex([]byte(old)) + " .", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := desktop{dir: t.TempDir()}
			if c.config != nil {
				write(t, d.configPath(), *c.config)
			}
			write(t, d.journalPath(), c.journal)
			applied, err := settleJournal(d, stillClosed)
			if err != nil {
				t.Fatal(err)
			}
			if applied != (c.applied != nil) {
				t.Fatalf("applied = %v, want %v", applied, c.applied != nil)
			}
			if _, err := os.Stat(d.journalPath()); !os.IsNotExist(err) {
				t.Fatal("journal left behind; Claude would have applied or dropped it")
			}
			want := c.config
			if c.applied != nil {
				want = c.applied
			}
			if want != nil && read(t, d.configPath()) != *want {
				t.Fatalf("config.json = %q, want %q", read(t, d.configPath()), *want)
			}
		})
	}
}

// A journal not in the form Claude writes today may be one a newer
// Claude would apply. It stays where it is, config.json is not touched, and
// the switch is called off.
func TestUnknownJournalIsLeftAlone(t *testing.T) {
	const old, last = "{\n\t\"a\": 1\n}", "{\n\t\"a\": 2\n}"
	for name, j := range map[string]string{
		"no header line":     last,
		"other digest":       "sha512:" + strings.Repeat("ab", 64) + " " + sha256Hex([]byte(old)) + "\n" + last,
		"versioned header":   "v2 " + journal(last, sha256Hex([]byte(old))),
		"unknown base field": sha256Hex([]byte(last)) + " base:" + sha256Hex([]byte(old)) + "\n" + last,
	} {
		t.Run(name, func(t *testing.T) {
			d := desktop{dir: t.TempDir()}
			write(t, d.configPath(), old)
			write(t, d.journalPath(), j)
			applied, err := settleJournal(d, stillClosed)
			if !errors.Is(err, errUnknownJournal) || applied {
				t.Fatalf("applied = %v, err = %v; want the switch called off", applied, err)
			}
			if read(t, d.journalPath()) != j || read(t, d.configPath()) != old {
				t.Fatal("the journal or config.json was changed")
			}
		})
	}
}

// A switch with an unknown journal changes nothing and starts Claude again.
func TestSwitchStopsAtUnknownJournal(t *testing.T) {
	f := fakeApp(t)
	s := twoAccounts(t, f)
	write(t, f.d.journalPath(), "v2 something new\n{}")
	if err := s.switchTo("b", byHand); !errors.Is(err, errUnknownJournal) {
		t.Fatalf("switch err = %v, want it called off", err)
	}
	if id, _ := f.d.activeAccount(); id != "a" {
		t.Fatalf("signed in as %q, want a", id)
	}
	if read(t, f.d.journalPath()) != "v2 something new\n{}" {
		t.Fatal("the journal was changed")
	}
	if _, launches := f.count(); launches != 1 {
		t.Fatalf("Claude started %d times, want once", launches)
	}
}

// config.json with a byte order mark, as left by a journal Claude applied,
// still reads.
func TestConfigWithByteOrderMark(t *testing.T) {
	d := desktop{dir: t.TempDir()}
	signInAs(t, d.configPath(), "a", "djEwA")
	write(t, d.configPath(), "\xef\xbb\xbf"+read(t, d.configPath()))
	if id, err := d.activeAccount(); err != nil || id != "a" {
		t.Fatalf("active account = %q, %v; want a", id, err)
	}
}

// A journal Claude would drop must not survive the switch: clearing the
// sign-in can recreate the config.json it was written over, and Claude would
// then bring back the sign-in it holds.
func TestRejectedJournalCannotComeBack(t *testing.T) {
	d := desktop{dir: t.TempDir()}
	signedOut := "{\n\t\"locale\": \"en-US\"\n}"
	signInAs(t, d.configPath(), "a", "djEwA")
	write(t, d.journalPath(), journal("{\n\t\"locale\": \"en-US\",\n\t\"lastKnownAccountUuid\": \"b\"\n}", sha256Hex([]byte(signedOut))))
	if applied, err := settleJournal(d, stillClosed); applied || err != nil {
		t.Fatalf("applied = %v, err = %v; the journal does not fit", applied, err)
	}
	if err := clearSignIn(d); err != nil {
		t.Fatal(err)
	}
	if read(t, d.configPath()) != signedOut {
		t.Fatal("test setup: clearing the sign-in did not recreate the signed-out file")
	}
	if claudeWouldApply(d) {
		t.Fatal("Claude would now bring back the other account's sign-in")
	}
}

// A switch keeps the settings Claude saved last, and the account it leaves
// is saved with its newest token.
func TestSwitchKeepsClaudesLastSave(t *testing.T) {
	f := fakeApp(t)
	s := twoAccounts(t, f)
	signInAs(t, f.d.configPath(), "a", "djEwOld")
	saved := "{\n\t\"locale\": \"en-US\",\n\t\"oauth:tokenCacheV2\": \"djEwNew\",\n\t\"lastKnownAccountUuid\": \"a\",\n\t\"cleanExit\": true\n}"
	write(t, f.d.journalPath(), journal(saved, sha256Hex([]byte(read(t, f.d.configPath())))))

	if err := s.switchTo("b", byHand); err != nil {
		t.Fatal(err)
	}
	live := read(t, f.d.configPath())
	if !strings.Contains(live, "cleanExit") || !strings.Contains(live, `"b"`) {
		t.Fatalf("config.json = %s, want Claude's last save with b signed in", live)
	}
	if !strings.Contains(read(t, filepath.Join(s.profileDir("a"), "config.json")), "djEwNew") {
		t.Fatal("a was saved with its older token")
	}
	if _, err := os.Stat(f.d.journalPath()); !os.IsNotExist(err) {
		t.Fatal("the journal is still there")
	}
}

func TestSettleJournalWithoutJournal(t *testing.T) {
	d := desktop{dir: t.TempDir()}
	write(t, d.configPath(), "{}")
	if applied, err := settleJournal(d, stillClosed); applied || err != nil {
		t.Fatalf("applied = %v, err = %v", applied, err)
	}
}

func TestBackupKeepsJournal(t *testing.T) {
	d := desktop{dir: t.TempDir()}
	write(t, d.configPath(), "{}")
	j := journal(`{"x":1}`, sha256Hex([]byte("{}")))
	write(t, d.journalPath(), j)
	bk, err := backup(d, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if applied, _ := settleJournal(d, stillClosed); !applied {
		t.Fatal("journal not applied")
	}
	if err := restoreBackup(d, bk); err != nil {
		t.Fatal(err)
	}
	if read(t, d.configPath()) != "{}" || read(t, d.journalPath()) != j {
		t.Fatal("restore did not bring back config.json and its journal as they were")
	}
	// A backup without a journal removes one written since.
	os.Remove(d.journalPath())
	bk2, _ := backup(d, filepath.Join(t.TempDir(), "b"))
	write(t, d.journalPath(), "later")
	if err := restoreBackup(d, bk2); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(d.journalPath()); !os.IsNotExist(err) {
		t.Fatal("restore left a journal the backup did not have")
	}
}

func ptr(s string) *string { return &s }

// The import after Add account saves the sign-in Claude saved last, even
// when that save is still only in the journal, so the new account has its
// newest token to switch back to.
func TestImportSavesSignInFromJournal(t *testing.T) {
	f := fakeApp(t)
	s := f.newSwitcher(t)
	s.st.Accounts = []*Account{{UUID: "c", Org: "oc", Name: "Cy"}}
	signInAs(t, f.d.configPath(), "c", "djEwFirst")
	refreshed := "{\n\t\"locale\": \"en-US\",\n\t\"oauth:tokenCacheV2\": \"djEwNewer\",\n\t\"lastKnownAccountUuid\": \"c\"\n}"
	write(t, f.d.journalPath(), journal(refreshed, sha256Hex([]byte(read(t, f.d.configPath())))))

	if err := s.importChats(); err != nil {
		t.Fatal(err)
	}
	if cache, err := tokenCacheOf(filepath.Join(s.profileDir("c"), "config.json")); err != nil || cache != "djEwNewer" {
		t.Fatalf("saved token cache = %q, %v; want the one in the journal", cache, err)
	}
}

// The menu says why the switch was called off in its own language.
func TestUnknownJournalInChinese(t *testing.T) {
	inChinese(t)
	if got := errUnknownJournal.Error(); !strings.Contains(got, "切换已取消") {
		t.Fatalf("error = %q", got)
	}
}

// Claude started again, or a save of Claude after the switch read the
// files, calls the switch off before anything is written or removed. The
// check runs again before the journal is removed, after config.json was
// written.
func TestSettleJournalStopsWhenClaudeIsBack(t *testing.T) {
	const old, last, later = "{\n\t\"a\": 1\n}", "{\n\t\"a\": 2\n}", "{\n\t\"a\": 3\n}"
	fits := journal(last, sha256Hex([]byte(old)))
	stale := journal(last, sha256Hex([]byte("an older file")))
	for _, c := range []struct {
		name    string
		journal string
		// meanwhile runs at the nth check and reports whether Claude is closed.
		meanwhile func(d desktop, n int) bool
		config    string // what config.json holds afterwards
		applied   bool
	}{
		{"Claude started again", fits, func(desktop, int) bool { return false }, old, false},
		{"journal saved again", stale, func(d desktop, _ int) bool { write(t, d.journalPath(), fits); return true }, old, false},
		{"config.json saved again", stale, func(d desktop, _ int) bool { write(t, d.configPath(), later); return true }, later, false},
		{"journal saved again after config.json was written", fits, func(d desktop, n int) bool {
			if n == 2 {
				write(t, d.journalPath(), stale)
			}
			return true
		}, last, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := desktop{dir: t.TempDir()}
			write(t, d.configPath(), old)
			write(t, d.journalPath(), c.journal)
			n := 0
			applied, err := settleJournal(d, func() bool { n++; return c.meanwhile(d, n) })
			if !errors.Is(err, errSettingsChanged) || applied != c.applied {
				t.Fatalf("applied = %v, err = %v; want the switch called off", applied, err)
			}
			if _, err := os.Stat(d.journalPath()); err != nil {
				t.Fatal("removed a journal Claude may have written since")
			}
			if got := read(t, d.configPath()); got != c.config {
				t.Fatalf("config.json = %q, want %q", got, c.config)
			}
		})
	}
}

// A switch that finds Claude started again changes nothing, and does not
// put the backup back over what Claude saved since.
func TestSwitchStopsWhenClaudeIsBack(t *testing.T) {
	f := fakeApp(t)
	s := twoAccounts(t, f)
	write(t, f.d.journalPath(), journal("{}", sha256Hex([]byte(read(t, f.d.configPath())))))
	saved := strings.Replace(read(t, f.d.configPath()), "en-US", "de-DE", 1)
	appRunning = func() bool {
		write(t, f.d.configPath(), saved) // Claude, started by hand, saves its settings
		return true
	}
	if err := s.switchTo("b", byHand); !errors.Is(err, errSettingsChanged) {
		t.Fatalf("switch = %v, want it called off", err)
	}
	if read(t, f.d.configPath()) != saved {
		t.Fatal("wrote over what Claude saved after it was started again")
	}
	if _, err := os.Stat(f.d.journalPath()); err != nil {
		t.Fatal("removed the journal")
	}
}

// When putting the files back fails too, every file is still tried, Claude
// stays closed, and the menu names the backup folder.
func TestFailedRollbackKeepsClaudeClosed(t *testing.T) {
	f := fakeApp(t)
	s := twoAccounts(t, f)
	before := read(t, f.d.configPath())
	write(t, f.d.journalPath(), journal("{\n\t\"locale\": \"en-US\"\n}", sha256Hex([]byte(before))))
	// A folder where the journal's temp copy goes blocks putting it back.
	if err := os.MkdirAll(f.d.journalPath()+".switcher-tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	s.run(tr("Switch", "切换"), func() error {
		return s.restart(func(string) error {
			if err := restoreProfile(s.app(), s.profileDir("b")); err != nil {
				t.Fatal(err)
			}
			return errors.New("a later step failed")
		})
	})

	status := s.snapshot().Status
	if !strings.Contains(status, "a later step failed") || !strings.Contains(status, "Claude was not started again") || !strings.Contains(status, s.backupsDir()) {
		t.Fatalf("menu says %q, want the failure, that Claude stays closed, and the backup folder", status)
	}
	if read(t, f.d.cookieFiles()[0]) != "cookies-a" || read(t, f.d.configPath()) != before {
		t.Fatal("the cookie store or config.json was not put back after the journal failed")
	}
	if _, launches := f.count(); launches != 0 {
		t.Fatal("started Claude on files that may mix two accounts")
	}
	if holds, frees := f.awake(); holds != 1 || frees != 1 || len(f.timers()) != 0 {
		t.Fatalf("held %d, freed %d, %d timers; want the hold freed at once", holds, frees, len(f.timers()))
	}
}

// Claude started again by hand after the switch applied the journal, and
// saving a new one, calls the switch off. The backup must not go back then:
// it would write over that new save.
func TestNoPutBackOverClaudeStartedAfterApply(t *testing.T) {
	f := fakeApp(t)
	s := twoAccounts(t, f)
	applied := "{\n\t\"locale\": \"en-US\",\n\t\"oauth:tokenCacheV2\": \"djEwNew\",\n\t\"lastKnownAccountUuid\": \"a\"\n}"
	write(t, f.d.journalPath(), journal(applied, sha256Hex([]byte(read(t, f.d.configPath())))))
	newer := journal("{\n\t\"locale\": \"de-DE\"\n}", sha256Hex([]byte(applied)))
	appRunning = func() bool {
		if read(t, f.d.configPath()) != applied {
			return false
		}
		write(t, f.d.journalPath(), newer) // started by hand, Claude saves again
		return true
	}
	err := s.restart(func(string) error {
		t.Fatal("changed Claude's files although it runs again")
		return nil
	})
	if !errors.Is(err, errSettingsChanged) {
		t.Fatalf("restart = %v, want it called off", err)
	}
	if read(t, f.d.journalPath()) != newer || read(t, f.d.configPath()) != applied {
		t.Fatal("put the backup back over what Claude saved after it was started again")
	}
}

// Without a journal, the switch still checks that Claude is closed before
// it changes Claude's files.
func TestSwitchStopsWhenClaudeIsBackWithoutJournal(t *testing.T) {
	f := fakeApp(t)
	s := twoAccounts(t, f)
	quitApp = func() error {
		f.running = true // Claude quit and was started again by hand at once
		return nil
	}
	if err := s.switchTo("b", byHand); !errors.Is(err, errSettingsChanged) {
		t.Fatalf("switch = %v, want it called off", err)
	}
	if id, _ := f.d.activeAccount(); id != "a" || read(t, f.d.cookieFiles()[0]) != "cookies-a" {
		t.Fatalf("changed the sign-in under a running Claude: signed in as %q", id)
	}
}
