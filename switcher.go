package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

// Account is a Claude account the switcher has seen signed in.
type Account struct {
	UUID    string `json:"uuid"`
	Org     string `json:"org"`
	Name    string `json:"name"`
	Email   string `json:"email"`
	Plan    string `json:"plan"`
	Usage   *Usage `json:"usage,omitempty"`
	Problem string `json:"problem,omitempty"`
}

func (a *Account) label() string {
	name := a.Name
	if name == "" {
		name = a.Email
	}
	if a.Plan != "" {
		name += " (" + a.Plan + ")"
	}
	return name
}

// State is what the switcher remembers between runs.
type State struct {
	Accounts   []*Account `json:"accounts"`
	AutoSwitch bool       `json:"autoSwitch"`
	Threshold  float64    `json:"threshold"`
	// SpendWeekly moves to an account whose week is about to reset mostly unused.
	SpendWeekly bool      `json:"spendWeekly"`
	LastSwitch  time.Time `json:"lastSwitch"`
	HandSwitch  time.Time `json:"handSwitch"`
	// ModelLimit counts the weekly limit of one model as a limit of its own:
	// nearly full switches away, and only to an account with room in it.
	ModelLimit bool `json:"modelLimit,omitempty"`
	// Why the last switch happened, and the account it left.
	LastCause switchCause `json:"lastCause,omitempty"`
	LastFrom  string      `json:"lastFrom,omitempty"`
	// Spend weekly moved to this account and keeps coming back to it until
	// its week resets, even once more than half of it is used.
	Spending   string    `json:"spending,omitempty"`
	SpendUntil time.Time `json:"spendUntil,omitempty"`
	AppExe     string    `json:"appExe,omitempty"`
	// The daily check for a new release is on unless this is set by hand.
	NoUpdateCheck bool      `json:"noUpdateCheck,omitempty"`
	UpdateChecked time.Time `json:"updateChecked,omitempty"`
	LatestVersion string    `json:"latestVersion,omitempty"`
	// Language is set by hand, "en" or "zh-CN", to override the system's.
	Language string `json:"language,omitempty"`
	// CLIFollow moves Claude Code in the terminal along on every switch.
	CLIFollow bool `json:"cliFollow,omitempty"`
	// NoNotifications turns the desktop notifications off.
	NoNotifications bool `json:"noNotifications,omitempty"`
	// Taskbar shows usage on the Windows taskbar: "active" for the active
	// account, "all" for every account, empty for none.
	Taskbar string `json:"taskbar,omitempty"`
}

// switchCause says why a switch happened.
type switchCause int

const (
	byHand switchCause = iota
	nearlyFull
	spendWeekly
)

const (
	// signedOut is kept in state.json as an account's problem and translated for the menu.
	signedOut = "signed out, add it again"
	// staleSignIn is kept like signedOut, for a saved sign-in that only ran out.
	staleSignIn      = "not used for a while, switch to it to update"
	defaultThreshold = 96
	// An auto switch only goes to an account with this much room below the threshold.
	autoHeadroom = 10
	// No second auto switch this soon after the last switch.
	autoCooldown = 10 * time.Minute
	// Spend weekly: an account whose week resets this soon with at most this
	// much of it used is worth moving to before the rest is lost.
	expiringWithin    = 24 * time.Hour
	expiringMaxWeekly = 50
	// A switch made by hand pauses spend weekly this long.
	handPause = 5 * time.Hour
	// Spend weekly is never urgent, so it waits until no chat has been
	// active this long instead of cutting off a reply.
	idleFor = 15 * time.Minute
	// The menu says why the last auto switch happened for this long.
	noteFor = 12 * time.Hour
	// Claude stays closed this long while it asks which stopped chats go on.
	resumeWait = 30 * time.Second
	// Chromium keeps cookie changes in memory and writes them to the cookie
	// store in one batch, at the latest this long after the first unsaved
	// change (kCommitInterval in sqlite_persistent_cookie_store.cc). Claude
	// does not write the batch when it quits, so a quit sooner loses a new
	// sign-in's web session (#58).
	cookieCommitEvery = 30 * time.Second
	// cookieSlack allows for a busy computer running that write late.
	cookieSlack = 5 * time.Second
	// The switcher keeps the computer awake this long after it starts Claude
	// again, time for Claude to take its own keep awake back.
	awakeAfterStart = 2 * time.Minute

	// The usage endpoint rate-limits per account, and Claude polls it too.
	// The active account is checked more often once it gets close.
	activeEvery = 2 * time.Minute
	hotEvery    = time.Minute
	hotAt       = 85
	idleEvery   = 10 * time.Minute
	// Auto switch only trusts numbers this fresh.
	activeFresh = 5 * time.Minute
	idleFresh   = idleEvery + 5*time.Minute
	maxBackoff  = 30 * time.Minute
)

type switcher struct {
	dir      string
	mu       sync.Mutex
	st       State
	active   string
	busy     atomic.Bool
	status   string
	addingAt time.Time
	// signedInAt is when the switcher saw Claude signed in with another
	// account than at its last look, and looked says it has looked before.
	signedInAt time.Time
	looked     bool
	// appDir pins the data folder in tests.
	appDir   string
	onChange func()
	// After a 429, an account is not asked again before its backoff ends.
	backoff map[string]time.Time
	strikes map[string]int
	// After an auto switch fails, for example because Claude would not quit,
	// none is tried again before this. Each try restarts Claude.
	autoPause time.Time
	cli       cliState
	// notify shows a desktop notification; nil, as in -status, shows none.
	notify func(notice)
	watch  watch
	// ownsState is nil in the tray, which owns state.json. -status sets it to
	// say whether it may add the usage it fetched to the file: only while no
	// tray runs.
	ownsState func() bool
}

func newSwitcher(dir string) *switcher {
	s := &switcher{dir: dir, st: State{Threshold: defaultThreshold}, onChange: func() {},
		backoff: map[string]time.Time{}, strikes: map[string]int{}}
	if data, err := os.ReadFile(s.statePath()); err == nil {
		_ = json.Unmarshal(data, &s.st)
	}
	if s.st.Threshold <= 0 {
		s.st.Threshold = defaultThreshold
	}
	return s
}

func (s *switcher) statePath() string             { return filepath.Join(s.dir, "state.json") }
func (s *switcher) profileDir(uuid string) string { return filepath.Join(s.dir, "accounts", uuid) }
func (s *switcher) backupsDir() string            { return filepath.Join(s.dir, "backups") }

// app looks the data folder up on every use, because Claude can move it in an
// update while the switcher keeps running.
func (s *switcher) app() desktop {
	if s.appDir != "" {
		return desktop{dir: s.appDir}
	}
	return appData()
}

// saveState writes state.json. Callers hold s.mu.
//
// -status saves only while no tray runs, and even then only adds the usage
// it fetched to the file as it is now. A tray may have started, saved a
// setting and quit again since -status read the file, and -status must not
// write that setting back.
func (s *switcher) saveState() {
	st := s.st
	if s.ownsState != nil {
		var ok bool
		if !s.ownsState() {
			return
		}
		if st, ok = s.withFetchedUsage(); !ok {
			return
		}
	}
	data, _ := json.MarshalIndent(st, "", "  ")
	if err := writeFileAtomic(s.statePath(), data); err != nil {
		log.Printf("save state: %v", err)
	}
}

// withFetchedUsage returns state.json as it is now, with this run's usage
// in place of older usage of the same account. Accounts and settings stay
// as the file has them. Without a state.json yet it is this run's state, as
// nothing can be lost then. ok is false when the file cannot be read.
// Callers hold s.mu.
func (s *switcher) withFetchedUsage() (State, bool) {
	data, err := os.ReadFile(s.statePath())
	if errors.Is(err, os.ErrNotExist) {
		return s.st, true
	}
	var st State
	if err != nil || json.Unmarshal(data, &st) != nil {
		return State{}, false
	}
	for _, a := range st.Accounts {
		mine := s.account(a.UUID)
		if mine != nil && mine.Usage != nil && (a.Usage == nil || mine.Usage.CheckedAt.After(a.Usage.CheckedAt)) {
			a.Usage = mine.Usage
		}
	}
	return st, true
}

func (s *switcher) setStatus(msg string) {
	s.mu.Lock()
	s.status = msg
	s.mu.Unlock()
	if msg != "" {
		log.Print(msg)
	}
	s.onChange()
}

func (s *switcher) account(uuid string) *Account {
	for _, a := range s.st.Accounts {
		if a.UUID == uuid {
			return a
		}
	}
	return nil
}

// tokenFor returns an access token for an account: from the app's live config
// when it is signed in, otherwise from its saved profile.
func (s *switcher) tokenFor(uuid, active string) (string, error) {
	path := filepath.Join(s.profileDir(uuid), "config.json")
	if uuid == active {
		path = s.app().configPath()
	}
	cache, err := tokenCacheOf(path)
	if err != nil {
		return "", err
	}
	return readToken(cache, uuid)
}

// refresh notices sign-ins, keeps usage current and runs the auto switch.
func (s *switcher) refresh(ctx context.Context) {
	if what, do := s.check(ctx); do != nil {
		s.run(what, do)
	}
}

// check fetches the usage that is due and saves it. It never restarts Claude,
// so -status can use it; the switch or import it finds due is returned instead.
func (s *switcher) check(ctx context.Context) (string, func() error) {
	if s.busy.Load() {
		return "", nil
	}
	active, err := s.app().activeAccount()
	if err != nil {
		log.Printf("read app config: %v", err)
	}
	_, exe := desktopProcesses()

	s.mu.Lock()
	s.noticeSignIn(active, time.Now())
	s.active = active
	if exe != "" {
		s.st.AppExe = exe
	}
	type job struct {
		uuid string
		new  bool
	}
	now := time.Now()
	var jobs []job
	if active != "" && s.account(active) == nil && now.After(s.backoff[active]) {
		jobs = append(jobs, job{active, true})
	}
	for _, a := range s.st.Accounts {
		every := idleEvery
		if a.UUID == active {
			every = activeEvery
			if a.Usage != nil && a.Usage.current(now).load(s.st.ModelLimit) >= hotAt {
				every = hotEvery
			}
		}
		due := a.Usage == nil || now.Sub(a.Usage.CheckedAt) >= every-5*time.Second
		if due && now.After(s.backoff[a.UUID]) {
			jobs = append(jobs, job{a.UUID, false})
		}
	}
	s.mu.Unlock()

	added := false
	for _, j := range jobs {
		token, err := s.tokenFor(j.uuid, active)
		var p profile
		var u *Usage
		if err == nil && j.new {
			p, err = fetchProfile(ctx, token)
		}
		if err == nil {
			u, err = fetchUsage(ctx, token)
		}

		s.mu.Lock()
		var limited *rateLimited
		var stale *tokenExpired
		if errors.As(err, &limited) {
			s.strikes[j.uuid]++
			wait := limited.after
			if wait <= 0 {
				wait = min(activeEvery<<(s.strikes[j.uuid]-1), maxBackoff)
			}
			s.backoff[j.uuid] = time.Now().Add(wait)
			log.Printf("usage %s: rate limited, next try in %s", j.uuid[:8], wait)
		} else if err == nil {
			delete(s.strikes, j.uuid)
		}
		a := s.account(j.uuid)
		if j.new && err == nil {
			a = &Account{UUID: j.uuid, Org: p.Organization.UUID, Name: p.Account.DisplayName, Email: p.Account.Email, Plan: p.plan()}
			s.st.Accounts = append(s.st.Accounts, a)
			added = true
			log.Printf("added account %s", a.label())
		}
		if a != nil {
			switch {
			case err == nil:
				a.Usage, a.Problem = u, ""
			case errors.As(err, &stale):
				// Said once, not at every check.
				if a.Problem != staleSignIn {
					log.Printf("usage %s: %v, Claude renews it when it runs as this account", a.label(), err)
				}
				a.Problem = staleSignIn
			case errors.Is(err, errSignedOut):
				if a.Problem != signedOut {
					log.Printf("usage %s: %v", a.label(), err)
				}
				a.Problem = signedOut
			case limited != nil:
				// Logged above; the last numbers stay until the next try.
			default:
				log.Printf("usage %s: %v", a.label(), err)
			}
		}
		s.mu.Unlock()
	}

	lastChat := lastChatWrite(s.app().sessionsDir())
	s.mu.Lock()
	adding := !s.addingAt.IsZero()
	if added && adding {
		s.addingAt = time.Time{}
	} else if adding && time.Since(s.addingAt) > 15*time.Minute {
		s.addingAt, s.status = time.Time{}, ""
	}
	s.saveState()
	target, cause := s.autoTarget(appRunning(), lastChat, time.Now())
	notes := s.notices(target, time.Now())
	s.mu.Unlock()
	s.onChange()
	s.send(notes)

	switch {
	case added && adding:
		// A fresh sign-in: restart once so the chats of the other accounts show up.
		return tr("Importing chats", "导入聊天"), s.importChats
	case target != nil:
		return tr("Auto switch", "自动切换"), func() error { return s.autoSwitch(target.UUID, cause) }
	}
	return "", nil
}

// noticeSignIn records when Claude came up signed in with an account it did
// not have at the switcher's last look. active was read before now. Callers
// hold s.mu.
func (s *switcher) noticeSignIn(active string, now time.Time) {
	if s.looked && active != "" && active != s.active {
		s.signedInAt = now
	}
	s.looked = true
}

// cookiesSaved reports whether every cookie change Claude made up to since is
// in its cookie store on disk: the store itself was written after since, and
// each write takes all unsaved changes along, or more time has passed than
// Chromium keeps a change unsaved. The journal is left out, it is written
// before the store and says nothing about the store being done.
func cookiesSaved(d desktop, since, now time.Time) bool {
	if now.Sub(since) >= cookieCommitEvery+cookieSlack {
		return true
	}
	info, err := os.Stat(d.cookieFiles()[0])
	return err == nil && info.ModTime().After(since)
}

// settleSignIn waits until Claude has written a sign-in the switcher just saw
// to its cookie store, so the quit that follows keeps its web session (#58).
// That takes at most cookieCommitEvery and cookieSlack.
func (s *switcher) settleSignIn() {
	s.mu.Lock()
	since := s.signedInAt
	s.mu.Unlock()
	if since.IsZero() || !appRunning() {
		return
	}
	d := s.app()
	if cookiesSaved(d, since, time.Now()) {
		return
	}
	log.Printf("waiting for Claude to save the sign-in it made %s ago", time.Since(since).Round(time.Second))
	// Once Claude is closed nothing more reaches the disk, waiting cannot help.
	for appRunning() && !cookiesSaved(d, since, time.Now()) {
		time.Sleep(500 * time.Millisecond)
	}
}

// autoTarget picks the account to switch to and says why: the active one is
// nearly full, or another one's week is about to reset mostly unused.
// lastChat is when a chat was last active. Callers hold s.mu.
func (s *switcher) autoTarget(running bool, lastChat, now time.Time) (*Account, switchCause) {
	cur := s.account(s.active)
	if !running || cur == nil || cur.Usage == nil || now.Sub(cur.Usage.CheckedAt) > activeFresh || now.Sub(s.st.LastSwitch) < autoCooldown || now.Before(s.autoPause) {
		return nil, byHand
	}
	model := s.st.ModelLimit
	if s.st.AutoSwitch && cur.Usage.current(now).load(model) >= s.st.Threshold {
		var best *Account
		for _, a := range s.st.Accounts {
			if s.usable(a, cur, now) && (best == nil || a.Usage.current(now).load(model) < best.Usage.current(now).load(model)) {
				best = a
			}
		}
		if best != nil {
			return best, nearlyFull
		}
	}
	// The active account keeps going while its own week is the one running out.
	if s.st.SpendWeekly && now.Sub(s.st.HandSwitch) >= handPause && now.Sub(lastChat) >= idleFor && !s.spendable(cur, now) {
		var best *Account
		for _, a := range s.st.Accounts {
			if s.usable(a, cur, now) && s.spendable(a, now) && (best == nil || a.Usage.WeeklyReset.Before(best.Usage.WeeklyReset)) {
				best = a
			}
		}
		if best != nil {
			return best, spendWeekly
		}
	}
	return nil, byHand
}

// usable says whether an auto switch may go to a: fresh numbers, a limit
// the server reports, and room well below the threshold. Callers hold s.mu.
func (s *switcher) usable(a, cur *Account, now time.Time) bool {
	return a != cur && a.Usage != nil && a.Problem == "" && now.Sub(a.Usage.CheckedAt) <= idleFresh &&
		a.Usage.measured(s.st.ModelLimit) && a.Usage.current(now).load(s.st.ModelLimit) < s.st.Threshold-autoHeadroom
}

// spendable says whether a's week should be used up first: it resets soon
// with much of it unused, or spend weekly already moved there and that week
// has not reset yet. a has usage. Callers hold s.mu.
func (s *switcher) spendable(a *Account, now time.Time) bool {
	if a.UUID == s.st.Spending && now.Before(s.st.SpendUntil) {
		return true
	}
	u := a.Usage.current(now)
	left := u.WeeklyReset.Sub(now)
	return !u.WeeklyReset.IsZero() && left > 0 && left <= expiringWithin && u.Weekly <= expiringMaxWeekly
}

// run does one app restart at a time and reports the outcome in the menu.
func (s *switcher) run(what string, f func() error) {
	if !s.busy.CompareAndSwap(false, true) {
		return
	}
	err := f()
	s.busy.Store(false)
	if errors.Is(err, errNotDue) {
		return // nothing was tried, the menu stays as it is
	}
	if err != nil {
		msg := fmt.Sprintf(tr("%s failed: %v", "%s失败：%v"), what, err)
		if onlyStartFailed(err) {
			msg = fmt.Sprintf(tr("%s done, but %v", "%s已完成，但 %v"), what, err)
		}
		s.setStatus(msg)
		return
	}
	s.mu.Lock()
	if s.addingAt.IsZero() {
		s.status = ""
	}
	s.mu.Unlock()
	s.onChange()
	s.refresh(context.Background())
}

// startFailed is a restart that did what it was asked, but could not start
// Claude again afterwards.
type startFailed struct{ err error }

func (e startFailed) Error() string {
	return fmt.Sprintf(tr("Claude did not start again (%v). Start it yourself", "Claude 没有重新启动（%v），请自己启动它"), e.err)
}

func (e startFailed) Unwrap() error { return e.err }

// onlyStartFailed reports whether a restart did its change and only the
// start of Claude afterwards failed.
func onlyStartFailed(err error) bool {
	_, ok := err.(startFailed)
	return ok
}

// notStarted adds a failed start of Claude to what restart returns.
func notStarted(err, start error) error {
	if err == nil {
		return startFailed{start}
	}
	return fmt.Errorf(tr("%w. %w", "%w。%w"), err, startFailed{start})
}

// restart closes the app, runs change on its files and starts it again. If
// change fails, the app files are put back as they were. Claude not starting
// again is an error too, startFailed when the change itself went through.
func (s *switcher) restart(change func(active string) error) (result error) {
	// Claude's keep awake ends when it quits, and a computer that has been
	// idle long enough would then sleep in the middle of the switch.
	free := stayAwake()
	s.settleSignIn()
	restartExe, restartArgs := restartLaunch()
	quitAt := time.Now()
	running, ends := chatsAtWork(projectsDir(), quitAt)
	if err := quitApp(); err != nil {
		free()
		return err
	}
	// Claude can take a while to quit, up to a minute on macOS while it asks
	// whether to stop running chats. A chat whose reply ended meanwhile was
	// not cut off, so it is not continued.
	for id := range finishedSince(ends) {
		delete(running, id)
	}
	s.mu.Lock()
	// With Claude closed its files are final, nothing is left to wait for.
	s.signedInAt = time.Time{}
	exe := s.st.AppExe
	s.mu.Unlock()
	if restartExe != "" {
		exe = restartExe
	}
	launch := true
	defer func() {
		if !launch {
			// Claude stays closed, and nothing is left to keep awake for.
			free()
			return
		}
		if err := launchApp(exe, restartArgs...); err != nil {
			result = notStarted(result, err)
			free()
			return
		}
		freeLater(awakeAfterStart, free)
	}()
	bk, err := backup(s.app(), s.backupsDir())
	if err != nil {
		return fmt.Errorf(tr("backup: %w", "备份：%w"), err)
	}
	applied, err := settleJournal(s.app(), func() bool { return !appRunning() })
	if applied {
		log.Print("applied the settings Claude saved last before it quit")
	}
	var active string
	if err == nil {
		active, err = s.app().activeAccount()
	}
	// The change writes Claude's live files, so Claude must still be closed,
	// also when there was no journal to look at.
	if err == nil && appRunning() {
		err = errSettingsChanged
	}
	// Putting the backup back after a journal called the switch off before it
	// applied anything, or after Claude was found running again, could only
	// write over what that Claude saved meanwhile.
	putBack := err == nil || (applied && !errors.Is(err, errSettingsChanged))
	if err == nil {
		err = change(active)
	}
	if err != nil && putBack {
		if rerr := restoreBackup(s.app(), bk); rerr != nil {
			// Claude's sign-in may now be half one account's and half the
			// other's. Starting Claude on it could lose more, so it stays
			// closed until someone looks.
			launch = false
			log.Printf("restore backup %s: %v", bk, rerr)
			return fmt.Errorf(tr("%w. Putting Claude's files back failed too (%v), so Claude was not started again. Its files from before the switch are in %s",
				"%w。放回 Claude 的文件也失败了（%v），因此没有重新启动 Claude。切换前的文件保存在 %s"), err, rerr, bk)
		}
	}
	s.askResume(quitAt, running)
	return err
}

// stayAwake keeps the computer awake until the returned func is called. If
// that fails, the switch goes on anyway.
func stayAwake() func() {
	free, err := keepAwake("Switching Claude accounts")
	if err != nil {
		log.Printf("keep the computer awake: %v", err)
		return func() {}
	}
	var once sync.Once
	return func() { once.Do(free) }
}

// askResume lets the user pick which of the chats the quit stopped mid-turn
// the app continues on its start. Nobody answering means all of them, the
// same as a restart without the switcher.
func (s *switcher) askResume(quitAt time.Time, running map[string]bool) {
	uuid, err := s.app().activeAccount()
	s.mu.Lock()
	a := s.account(uuid)
	s.mu.Unlock()
	if err != nil || a == nil {
		return
	}
	cut := takeCutChats(s.app().sessionsDir(), a.UUID, a.Org, quitAt, running)
	if len(cut) == 0 {
		return
	}
	keep := chooseChats(a.label(), cut, resumeWait)
	n := 0
	for i, c := range cut {
		if keep[i] {
			n++
			continue
		}
		if err := clearCutMark(c.path); err != nil {
			log.Printf("clear quit mark of %s: %v", c.path, err)
		}
	}
	log.Printf("%d of %d stopped chats continue in %s", n, len(cut), a.label())
}

// saveActive keeps the signed-in account's latest login before it is replaced.
func (s *switcher) saveActive(active string) error {
	if active == "" {
		return nil
	}
	return saveProfile(s.app(), s.profileDir(active))
}

// errNotDue is an automatic switch that was no longer due when its turn came.
var errNotDue = errors.New("auto switch no longer due")

// autoSwitch makes an automatic switch that check found due, once it has
// its turn to run. Another switch may have run in between: one that failed
// and paused Auto-switch, or one that made this one pointless. So it looks
// again first, and does nothing unless the same switch is still due.
func (s *switcher) autoSwitch(uuid string, cause switchCause) error {
	lastChat := lastChatWrite(s.app().sessionsDir())
	running := appRunning()
	s.mu.Lock()
	target, now := s.autoTarget(running, lastChat, time.Now())
	s.mu.Unlock()
	if target == nil || target.UUID != uuid || now != cause {
		log.Print("auto switch no longer due, not tried")
		return errNotDue
	}
	return s.switchTo(uuid, cause)
}

// switchTo signs the app in as uuid, for the reason in cause.
func (s *switcher) switchTo(uuid string, cause switchCause) (err error) {
	// An automatic switch that fails for any reason is not tried again for a
	// while: each try can restart Claude.
	defer func() {
		if err != nil && cause != byHand {
			s.mu.Lock()
			s.autoPause = time.Now().Add(autoCooldown)
			s.mu.Unlock()
		}
	}()
	s.mu.Lock()
	target := s.account(uuid)
	from := s.active
	s.mu.Unlock()
	if target == nil {
		return errors.New(tr("unknown account", "未知账号"))
	}
	switch cause {
	case nearlyFull:
		log.Printf("auto switch to %s: the active account is nearly full", target.label())
	case spendWeekly:
		log.Printf("auto switch to %s: its weekly usage resets soon", target.label())
	}
	if _, err := os.Stat(filepath.Join(s.profileDir(uuid), "config.json")); err != nil && uuid != s.snapshot().Active {
		return fmt.Errorf(tr("no saved sign-in for %s, use Add account", "没有 %s 的已保存登录，请使用“添加账号”"), target.label())
	}
	// Checked before Claude quits too, so a switch that cannot go on does
	// not restart Claude for nothing.
	if err := signInKeysBeforeQuit(s.app()); err != nil {
		return err
	}
	s.setStatus(fmt.Sprintf(tr("Switching to %s…", "正在切换到 %s…"), target.label()))
	err = s.restart(func(active string) error {
		if active == uuid {
			return nil
		}
		// Claude may add an entry as it quits.
		if err := checkSignInKeys(s.app()); err != nil {
			return err
		}
		if err := s.saveActive(active); err != nil {
			return fmt.Errorf(tr("save current sign-in: %w", "保存当前登录：%w"), err)
		}
		if err := restoreProfile(s.app(), s.profileDir(uuid)); err != nil {
			return fmt.Errorf(tr("restore sign-in: %w", "恢复登录：%w"), err)
		}
		n, err := syncSessions(s.app().sessionsDir(), target.UUID, target.Org)
		log.Printf("switched to %s, %d chats imported", target.label(), n)
		s.importProjects(target)
		s.importTasks(active, target)
		return err
	})
	// Claude not starting again does not undo the switch: it is signed in
	// to the target when it starts.
	if err == nil || onlyStartFailed(err) {
		s.mu.Lock()
		s.st.LastSwitch = time.Now()
		s.st.LastCause, s.st.LastFrom = cause, from
		switch cause {
		case byHand:
			// The user's pick ends spending another account's week.
			s.st.HandSwitch = s.st.LastSwitch
			s.st.Spending, s.st.SpendUntil = "", time.Time{}
		case spendWeekly:
			if target.Usage != nil {
				s.st.Spending, s.st.SpendUntil = uuid, target.Usage.WeeklyReset
			}
		}
		s.active = uuid
		s.saveState()
		var notes []notice
		if cause != byHand {
			notes = append(notes, s.switchNotice(target, cause, from, s.st.LastSwitch))
		}
		s.mu.Unlock()
		s.send(notes)
		s.followInCLI(*target)
	}
	return err
}

// addAccount keeps the current sign-in and opens the app on its login screen.
func (s *switcher) addAccount() error {
	if err := signInKeysBeforeQuit(s.app()); err != nil {
		return err
	}
	s.setStatus(tr("Sign in with the other account in Claude", "请在 Claude 中登录另一个账号"))
	err := s.restart(func(active string) error {
		if err := checkSignInKeys(s.app()); err != nil {
			return err
		}
		if err := s.saveActive(active); err != nil {
			return err
		}
		return clearSignIn(s.app())
	})
	if err == nil || onlyStartFailed(err) {
		s.mu.Lock()
		s.addingAt = time.Now()
		s.mu.Unlock()
	}
	return err
}

// importChats makes the chats of all accounts visible in the signed-in one.
func (s *switcher) importChats() error {
	s.setStatus(tr("Importing chats…", "正在导入聊天…"))
	return s.restart(s.importInto)
}

// importInto saves the sign-in of the account Claude is closed with, so an
// account added a moment ago has one to switch back to (#58), and copies the
// chats and projects of all accounts into it.
func (s *switcher) importInto(active string) error {
	s.mu.Lock()
	a := s.account(active)
	s.mu.Unlock()
	if a == nil {
		return errors.New(tr("no signed-in account", "没有已登录的账号"))
	}
	// A sign-in kept in a way the switcher does not know is not saved: the
	// copy would hold only part of it. The import itself changes no sign-in.
	if err := checkSignInKeys(s.app()); err != nil {
		log.Printf("sign-in of %s not saved: %v", a.label(), err)
	} else if err := s.saveActive(active); err != nil {
		return fmt.Errorf(tr("save current sign-in: %w", "保存当前登录：%w"), err)
	}
	n, err := syncSessions(s.app().sessionsDir(), a.UUID, a.Org)
	log.Printf("%d chats imported into %s", n, a.label())
	s.importProjects(a)
	s.importTasks(active, a)
	return err
}

// importTasks gives a the scheduled tasks of all accounts, so each runs once
// in whichever account is signed in. from is the account Claude ran with
// until now. A failure is logged and the switch goes on: the tasks then run
// per account as before.
func (s *switcher) importTasks(from string, a *Account) {
	s.mu.Lock()
	f := s.account(from)
	s.mu.Unlock()
	fromAccount, fromOrg := "", ""
	if f != nil {
		fromAccount, fromOrg = f.UUID, f.Org
	}
	n, err := syncTasks(s.app().sessionsDir(), fromAccount, fromOrg, a.UUID, a.Org, filepath.Join(s.dir, "tasks-seen.json"))
	if err != nil {
		log.Printf("scheduled tasks not shared with %s: %v", a.label(), err)
		return
	}
	log.Printf("%d scheduled tasks updated in %s", n, a.label())
}

// importProjects copies the projects of all accounts into a. A failure only
// costs the project grouping, so it is logged and the switch goes on.
func (s *switcher) importProjects(a *Account) {
	n, err := syncSpaces(s.app().spacesDir(), a.UUID, a.Org, filepath.Join(s.dir, "spaces-seen.json"))
	if err != nil {
		log.Printf("projects not imported into %s: %v", a.label(), err)
		return
	}
	log.Printf("%d projects imported into %s", n, a.label())
}

func (s *switcher) setAuto(on bool) {
	s.mu.Lock()
	s.st.AutoSwitch = on
	s.saveState()
	s.mu.Unlock()
	s.onChange()
}

func (s *switcher) setSpendWeekly(on bool) {
	s.mu.Lock()
	s.st.SpendWeekly = on
	s.saveState()
	s.mu.Unlock()
	s.onChange()
}

func (s *switcher) setModelLimit(on bool) {
	s.mu.Lock()
	s.st.ModelLimit = on
	s.saveState()
	s.mu.Unlock()
	s.onChange()
}

func (s *switcher) setTaskbar(mode string) {
	s.mu.Lock()
	s.st.Taskbar = mode
	s.saveState()
	s.mu.Unlock()
	s.onChange()
}

func (s *switcher) setThreshold(t float64) {
	s.mu.Lock()
	s.st.Threshold = t
	s.saveState()
	s.mu.Unlock()
	s.onChange()
}

// snapshot is a copy of what the menu shows.
type snapshot struct {
	Accounts    []Account
	Active      string
	AutoSwitch  bool
	SpendWeekly bool
	ModelLimit  bool
	Threshold   float64
	Status      string
	Note        string
	Busy        bool
	// Update is a version newer than this one, empty while there is none.
	Update    string
	CLIFollow bool
	CLINote   string
	Notify    bool
	Taskbar   string
}

func (s *switcher) snapshot() snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap := snapshot{Active: s.active, AutoSwitch: s.st.AutoSwitch, SpendWeekly: s.st.SpendWeekly, ModelLimit: s.st.ModelLimit, Threshold: s.st.Threshold,
		Status: s.status, Note: s.autoNote(time.Now()), Busy: s.busy.Load(), CLIFollow: s.st.CLIFollow, CLINote: s.cli.note,
		Notify: !s.st.NoNotifications, Taskbar: s.st.Taskbar}
	if !s.st.NoUpdateCheck && newerVersion(s.st.LatestVersion, version) {
		snap.Update = s.st.LatestVersion
	}
	for _, a := range s.st.Accounts {
		snap.Accounts = append(snap.Accounts, *a)
	}
	return snap
}

// autoNote says why the last switch happened when the switcher made it on
// its own, for a while afterwards. Callers hold s.mu.
func (s *switcher) autoNote(now time.Time) string {
	if now.Sub(s.st.LastSwitch) > noteFor {
		return ""
	}
	at := resetText(s.st.LastSwitch, now)
	switch s.st.LastCause {
	case nearlyFull:
		from := tr("the last account", "上一个账号")
		if a := s.account(s.st.LastFrom); a != nil {
			from = a.label()
		}
		return fmt.Sprintf(tr("Auto-switched at %s, %s was nearly full", "已于 %s 自动切换，%s 的额度快用完了"), at, from)
	case spendWeekly:
		return fmt.Sprintf(tr("Auto-switched at %s to use up this account's week before it resets %s", "已于 %s 自动切换，在 %s 重置前用掉此账号的周额度"), at, resetText(s.st.SpendUntil, now))
	}
	return ""
}

func (s *switcher) adding() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.addingAt.IsZero()
}
