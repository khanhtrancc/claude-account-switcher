package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// withUnknownKey adds a token cache entry a newer Claude might write to a
// config.json.
func withUnknownKey(t *testing.T, path string) string {
	t.Helper()
	cfg := strings.Replace(read(t, path), "{", "{\n\t\"oauth:tokenCacheV3\": \"djEwA3\",", 1)
	write(t, path, cfg)
	return cfg
}

// A sign-in entry a newer Claude might add calls a switch and an added
// account off before Claude is even quit.
func TestUnknownSignInKeyStopsSwitch(t *testing.T) {
	for name, act := range map[string]func(*switcher) error{
		"switch":      func(s *switcher) error { return s.switchTo("b", byHand) },
		"add account": func(s *switcher) error { return s.addAccount() },
	} {
		t.Run(name, func(t *testing.T) {
			f := fakeApp(t)
			s := twoAccounts(t, f)
			cfg := withUnknownKey(t, f.d.configPath())
			err := act(s)
			if err == nil || !strings.Contains(err.Error(), "oauth:tokenCacheV3") {
				t.Fatalf("err = %v, want the switch called off naming the key", err)
			}
			if read(t, f.d.configPath()) != cfg {
				t.Fatal("config.json was changed")
			}
			if quits, launches := f.count(); quits != 0 || launches != 0 {
				t.Fatalf("Claude quit %d and started %d times, want neither", quits, launches)
			}
		})
	}
}

// A token cache that only appears as Claude quits still stops the switch,
// and Claude starts again unchanged.
func TestSignInKeyWrittenAtQuitStopsSwitch(t *testing.T) {
	for name, act := range map[string]func(*switcher) error{
		"switch":      func(s *switcher) error { return s.switchTo("b", byHand) },
		"add account": func(s *switcher) error { return s.addAccount() },
	} {
		t.Run(name, func(t *testing.T) {
			f := fakeApp(t)
			s := twoAccounts(t, f)
			quitApp = func() error {
				withUnknownKey(t, f.d.configPath())
				return nil
			}
			if err := act(s); err == nil || !strings.Contains(err.Error(), "oauth:tokenCacheV3") {
				t.Fatalf("err = %v, want the switch called off naming the key", err)
			}
			if id, _ := f.d.activeAccount(); id != "a" {
				t.Fatalf("signed in as %q, want a", id)
			}
			if read(t, f.d.cookieFiles()[0]) != "cookies-a" {
				t.Fatal("the cookie store was changed")
			}
			if _, launches := f.count(); launches != 1 {
				t.Fatalf("Claude started %d times, want once", launches)
			}
		})
	}
}

// The sign-in entries the switcher knows and the other "oauth:" state Claude
// keeps do not stop a switch, and that state stays as it was.
func TestKnownSignInKeysSwitch(t *testing.T) {
	f := fakeApp(t)
	s := twoAccounts(t, f)
	other := map[string]string{
		"oauth:everydayRevokeOwed":           "djEwRevoke",
		"oauth:everydayRevokeOwedUnreadable": "[]",
		"oauth:staleSessionLatch":            "djEwLatch",
	}
	cfg := "{\n\t\"oauth:tokenCache\": \"djEwOld\","
	for k, v := range other {
		cfg += "\n\t\"" + k + "\": \"" + strings.ReplaceAll(v, `"`, `\"`) + "\","
	}
	write(t, f.d.configPath(), strings.Replace(read(t, f.d.configPath()), "{", cfg, 1))
	if err := s.switchTo("b", byHand); err != nil {
		t.Fatal(err)
	}
	if id, _ := f.d.activeAccount(); id != "b" {
		t.Fatalf("signed in as %q, want b", id)
	}
	cfgAfter, err := readObject(f.d.configPath())
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range other {
		var got string
		raw, _ := cfgAfter.get(k)
		if json.Unmarshal(raw, &got) != nil || got != v {
			t.Errorf("%s = %s after the switch, want %q", k, raw, v)
		}
	}
}

// The import after a new sign-in saves that sign-in, but not one Claude
// keeps under an entry the switcher does not know: the saved copy would
// hold only part of it. The import itself goes on, it changes no sign-in.
func TestImportSavesNoSignInWithUnknownKey(t *testing.T) {
	f := fakeApp(t)
	s := twoAccounts(t, f)
	write(t, filepath.Join(f.d.sessionsDir(), "b", "ob", "local_one.json"), `{"cliSessionId":"c1","lastActivityAt":300}`)
	withUnknownKey(t, f.d.configPath())
	if err := s.importInto("a"); err != nil {
		t.Fatal(err)
	}
	if _, err := tokenCacheOf(filepath.Join(s.profileDir("a"), "config.json")); err == nil {
		t.Fatal("saved a sign-in that misses an entry")
	}
	if _, err := readObject(filepath.Join(f.d.sessionsDir(), "a", "oa", "local_one.json")); err != nil {
		t.Fatalf("the chats were not imported: %v", err)
	}
}

// The menu names the entry in its own language.
func TestUnknownSignInKeyInChinese(t *testing.T) {
	inChinese(t)
	d := desktop{dir: t.TempDir()}
	signInAs(t, d.configPath(), "a", "djEwA")
	withUnknownKey(t, d.configPath())
	if err := checkSignInKeys(d); err == nil || !strings.Contains(err.Error(), "切换已取消") || !strings.Contains(err.Error(), "oauth:tokenCacheV3") {
		t.Fatalf("err = %v", err)
	}
}

// pendingSave leaves a save of Claude in config.json.journal the way Claude
// writes one, over the config.json that is there: the switcher has not seen
// it in config.json yet, and Claude applies it on its next start.
func pendingSave(t *testing.T, d desktop, data string) {
	t.Helper()
	cur, err := os.ReadFile(d.configPath())
	if err != nil {
		t.Fatal(err)
	}
	write(t, d.configPath()+".journal", fmt.Sprintf("%x %x .\n%s", sha256.Sum256([]byte(data)), sha256.Sum256(cur), data))
}

// An unknown token cache only in the save Claude left in its journal stops
// a switch too, before Claude quits or once it has.
func TestUnknownSignInKeyInJournalStopsSwitch(t *testing.T) {
	saved := "{\n\t\"oauth:tokenCacheV3\": \"djEwA3\",\n\t\"lastKnownAccountUuid\": \"a\"\n}"
	t.Run("before the quit", func(t *testing.T) {
		f := fakeApp(t)
		s := twoAccounts(t, f)
		pendingSave(t, f.d, saved)
		if err := s.switchTo("b", byHand); err == nil || !strings.Contains(err.Error(), "oauth:tokenCacheV3") {
			t.Fatalf("err = %v, want the switch called off naming the key", err)
		}
		if quits, _ := f.count(); quits != 0 {
			t.Fatal("quit Claude for a switch that could not go on")
		}
	})
	t.Run("written as Claude quits", func(t *testing.T) {
		f := fakeApp(t)
		s := twoAccounts(t, f)
		quitApp = func() error {
			pendingSave(t, f.d, saved)
			return nil
		}
		if err := s.switchTo("b", byHand); err == nil || !strings.Contains(err.Error(), "oauth:tokenCacheV3") {
			t.Fatalf("err = %v, want the switch called off naming the key", err)
		}
		if read(t, f.d.cookieFiles()[0]) != "cookies-a" {
			t.Fatal("the cookie store was changed")
		}
		if _, launches := f.count(); launches != 1 {
			t.Fatalf("Claude started %d times, want once", launches)
		}
	})
}

// A config.json that does not read while Claude still runs, as when Claude
// is writing it, does not stop the switch before the quit. The check once
// Claude has quit decides.
func TestUnreadableConfigBeforeQuitIsCheckedAfter(t *testing.T) {
	f := fakeApp(t)
	s := twoAccounts(t, f)
	whole := read(t, f.d.configPath())
	write(t, f.d.configPath(), whole[:len(whole)/2])
	quitApp = func() error {
		write(t, f.d.configPath(), whole) // Claude finishes writing as it quits
		return nil
	}
	if err := s.switchTo("b", byHand); err != nil {
		t.Fatalf("switch = %v, want it to go on", err)
	}
	if id, _ := f.d.activeAccount(); id != "b" {
		t.Fatalf("signed in as %q, want b", id)
	}
	if err := signInKeysBeforeQuit(desktop{dir: t.TempDir()}); err != nil {
		t.Fatalf("no config.json at all stopped the switch: %v", err)
	}
	var u unknownSignIn
	if err := signInKeysBeforeQuit(f.d); errors.As(err, &u) {
		t.Fatalf("known entries stopped the switch: %v", err)
	}
}

func TestJournalKeys(t *testing.T) {
	d := desktop{dir: t.TempDir()}
	if keys, err := journalKeys(d); keys != nil || err != nil {
		t.Fatalf("no journal: %q, %v", keys, err)
	}
	for j, want := range map[string][]string{
		"h1 h2 .\n{\"b\": 1, \"a\": 2}":   {"a", "b"},
		"h1 h2 .\n\xef\xbb\xbf{\"a\": 1}": {"a"},
		"h1 h2 .\n{\"a\": ":               nil,
		"h1 h2 .":                         nil,
		"":                                nil,
	} {
		write(t, d.configPath()+".journal", j)
		if got, err := journalKeys(d); err != nil || !slices.Equal(got, want) {
			t.Errorf("journal %q: keys %q, want %q", j, got, want)
		}
	}
}

// A journal that is there but cannot be read once Claude has quit, as when
// another program holds it open on Windows, calls the switch off: it could
// hold an entry the switcher does not know. While Claude still runs, the
// early check leaves it to that later check.
func TestUnreadableJournalStopsSwitch(t *testing.T) {
	f := fakeApp(t)
	s := twoAccounts(t, f)
	// A folder in its place makes reading it fail, much like a sharing
	// violation would.
	if err := os.MkdirAll(f.d.configPath()+".journal", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := signInKeysBeforeQuit(f.d); err != nil {
		t.Fatalf("the early check stopped at an unreadable journal: %v", err)
	}
	if err := checkSignInKeys(f.d); err == nil {
		t.Fatal("the check after the quit took an unreadable journal for none")
	}
	if err := s.switchTo("b", byHand); err == nil {
		t.Fatal("switched although the journal could not be read")
	}
	if id, _ := f.d.activeAccount(); id != "a" || read(t, f.d.cookieFiles()[0]) != "cookies-a" {
		t.Fatalf("changed the sign-in: signed in as %q", id)
	}
	if quits, launches := f.count(); quits != 1 || launches != 1 {
		t.Fatalf("Claude quit %d and started %d times, want once each", quits, launches)
	}
}
