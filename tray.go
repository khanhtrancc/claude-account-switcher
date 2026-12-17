package main

import (
	"context"
	"fmt"
	"log"
	"runtime"
	"slices"
	"strings"
	"time"

	"fyne.io/systray"
)

const maxAccounts = 8

var thresholds = []float64{90, 94, 96, 98}

type tray struct {
	s          *switcher
	status     *systray.MenuItem
	update     *systray.MenuItem
	accounts   [maxAccounts]*systray.MenuItem
	auto       *systray.MenuItem
	spend      *systray.MenuItem
	model      *systray.MenuItem
	cli        *systray.MenuItem
	notify     *systray.MenuItem
	thresholds []*systray.MenuItem
	custom     *systray.MenuItem
	add        *systray.MenuItem
	importNow  *systray.MenuItem
	autostart  *systray.MenuItem
	taskbar    []*systray.MenuItem
	lastIcon   string
	updates    chan struct{}
}

func (t *tray) onReady() {
	systray.SetTooltip(appName())
	t.setIcon(-1, defaultThreshold)

	t.status = systray.AddMenuItem("", "")
	t.status.Disable()
	t.status.Hide()
	t.update = systray.AddMenuItem("", tr("Download the new version and restart on it", "下载新版本并以新版本重启"))
	t.update.Hide()
	for i := range t.accounts {
		t.accounts[i] = systray.AddMenuItemCheckbox("", tr("Switch the Claude app to this account", "将 Claude 切换到此账号"), false)
		t.accounts[i].Hide()
	}
	systray.AddSeparator()
	t.auto = systray.AddMenuItemCheckbox(tr("Auto-switch when nearly full", "额度快用完时自动切换"),
		tr("Switch to the account with the most room left", "切换到剩余额度最多的账号"), false)
	limit := systray.AddMenuItem(tr("Auto-switch at", "自动切换阈值"), "")
	for _, v := range thresholds {
		t.thresholds = append(t.thresholds, limit.AddSubMenuItemCheckbox(fmt.Sprintf("%.0f%%", v), "", false))
	}
	t.custom = limit.AddSubMenuItemCheckbox(customLabel(defaultThreshold), tr("Type in your own percentage", "输入自定义百分比"), false)
	t.spend = systray.AddMenuItemCheckbox(tr("Auto-switch to use up expiring weekly", "自动用掉即将重置的周额度"),
		tr("Switch to an account whose weekly limit resets within a day with half or more of it unused",
			"切换到周额度将在一天内重置、且至少一半尚未使用的账号"), false)
	t.model = systray.AddMenuItemCheckbox(tr("Auto-switch on a model's weekly limit too", "单个模型的周额度快用完时也自动切换"),
		tr("Count the weekly limit of one model, like Fable, as nearly full too, and only switch to an account with room in it",
			"把单个模型（如 Fable）的周额度也计入阈值，并且只切换到该额度仍有余量的账号"), false)
	t.cli = systray.AddMenuItemCheckbox(tr("Switch Claude Code in the terminal too", "终端中的 Claude Code 也一起切换"),
		tr("Every switch also moves the claude command to that account. Sign in there once per account with /login",
			"每次切换时，claude 命令也会切换到该账号。每个账号需在终端中用 /login 登录一次"), false)
	if !cliSupported {
		t.cli.Hide()
	}
	t.add = systray.AddMenuItem(tr("Add account…", "添加账号…"),
		tr("Restart Claude on its sign-in screen, your current account is kept", "重启 Claude 并打开登录页面，当前账号会保留"))
	t.importNow = systray.AddMenuItem(tr("Import chats from all accounts", "导入所有账号的聊天"),
		tr("Restart Claude so every chat shows up in this account", "重启 Claude，让所有聊天都显示在当前账号中"))
	systray.AddSeparator()
	// Rewriting an enabled entry keeps its path current and adds the Task
	// Manager record that entries from before v0.1.2 are missing.
	if autostartEnabled() {
		if err := setAutostart(true); err != nil {
			log.Printf("refresh start at login: %v", err)
		}
	}
	if taskbarSupported {
		show := systray.AddMenuItem(tr("Show on taskbar", "在任务栏显示"),
			tr("Rings for the 5-hour and weekly limits with their percentages, next to the clock", "在时钟旁显示 5 小时和每周额度的圆环及百分比"))
		for _, label := range taskbarLabels() {
			t.taskbar = append(t.taskbar, show.AddSubMenuItemCheckbox(label, "", false))
		}
	}
	t.notify = systray.AddMenuItemCheckbox(tr("Notifications", "通知"),
		tr("Say when an account is nearly full or has room again, and when Auto-switch moved Claude",
			"账号额度快用完或恢复时，以及自动切换后发出通知"), false)
	t.autostart = systray.AddMenuItemCheckbox(tr("Start at login", "开机时启动"), "", autostartEnabled())
	folder := systray.AddMenuItem(tr("Open data folder", "打开数据文件夹"), "")
	quit := systray.AddMenuItem(tr("Quit", "退出"), "")

	for i, item := range t.accounts {
		go func() {
			for range item.ClickedCh {
				snap := t.s.snapshot()
				if i < len(snap.Accounts) && snap.Accounts[i].UUID != snap.Active {
					go t.s.run(tr("Switch", "切换"), func() error { return t.s.switchTo(snap.Accounts[i].UUID, byHand) })
				}
				t.s.onChange()
			}
		}()
	}
	for i, item := range t.taskbar {
		go func() {
			for range item.ClickedCh {
				t.s.setTaskbar(taskbarModes[i])
			}
		}()
	}
	for i, item := range t.thresholds {
		go func() {
			for range item.ClickedCh {
				t.s.setThreshold(thresholds[i])
			}
		}()
	}
	go func() {
		for range t.custom.ClickedCh {
			t.askThreshold()
		}
	}()
	go func() {
		for {
			select {
			case <-t.auto.ClickedCh:
				t.s.setAuto(!t.auto.Checked())
			case <-t.spend.ClickedCh:
				t.s.setSpendWeekly(!t.spend.Checked())
			case <-t.model.ClickedCh:
				t.s.setModelLimit(!t.model.Checked())
			case <-t.cli.ClickedCh:
				t.s.setCLIFollow(!t.cli.Checked())
			case <-t.notify.ClickedCh:
				t.s.setNotifications(!t.notify.Checked())
			case <-t.add.ClickedCh:
				go t.s.run(tr("Add account", "添加账号"), t.s.addAccount)
			case <-t.importNow.ClickedCh:
				go t.s.run(tr("Import", "导入"), t.s.importChats)
			case <-t.autostart.ClickedCh:
				if err := setAutostart(!t.autostart.Checked()); err != nil {
					t.s.setStatus(tr("Start at login: ", "开机时启动：") + err.Error())
				}
				setChecked(t.autostart, autostartEnabled())
			case <-t.update.ClickedCh:
				if v := t.s.snapshot().Update; v != "" {
					go t.s.installUpdate(context.Background(), v)
				}
			case <-folder.ClickedCh:
				shellOpen(t.s.dir)
			case <-quit.ClickedCh:
				systray.Quit()
			}
		}
	}()

	// Menu updates arrive from worker goroutines; one goroutine applies them.
	t.s.onChange = func() {
		select {
		case t.updates <- struct{}{}:
		default:
		}
	}
	go func() {
		for range t.updates {
			t.render()
		}
	}()
	t.s.mu.Lock()
	t.s.notify = func(n notice) { go showNotice(n) }
	t.s.mu.Unlock()
	t.s.onChange()
	go t.loop()
	go t.updateLoop()
}

// loop runs refresh every few seconds while a new sign-in is expected,
// otherwise every minute; refresh decides which accounts are due.
func (t *tray) loop() {
	var last time.Time
	for ; ; time.Sleep(5 * time.Second) {
		if !t.s.adding() && time.Since(last) < hotEvery {
			continue
		}
		last = time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		t.s.refresh(ctx)
		cancel()
		t.s.keepCLI()
	}
}

// updateLoop looks for a new release a minute after start, then every hour;
// checkUpdate decides whether a day has passed since the last answer.
func (t *tray) updateLoop() {
	time.Sleep(time.Minute)
	for {
		t.s.checkUpdate(context.Background())
		time.Sleep(time.Hour)
	}
}

func (t *tray) render() {
	snap := t.s.snapshot()
	now := time.Now()

	switch {
	case snap.Status != "":
		t.status.SetTitle(snap.Status)
		t.status.Show()
	case snap.CLINote != "":
		t.status.SetTitle(snap.CLINote)
		t.status.Show()
	case snap.Note != "":
		t.status.SetTitle(snap.Note)
		t.status.Show()
	default:
		t.status.Hide()
	}
	if snap.Update != "" {
		t.update.SetTitle(fmt.Sprintf(tr("Version %s is out, click to update", "新版本 %s 已发布，点击更新"), snap.Update))
		t.update.Show()
	} else {
		t.update.Hide()
	}
	if len(snap.Accounts) == 0 && snap.Status == "" {
		t.status.SetTitle(tr("Open Claude and sign in", "请打开 Claude 并登录"))
		t.status.Show()
	}

	for i, item := range t.accounts {
		if i >= len(snap.Accounts) {
			item.Hide()
			continue
		}
		a := snap.Accounts[i]
		detail := usageText(a, snap.Threshold, now)
		item.SetTitle(a.label() + menuTab + detail)
		setChecked(item, a.UUID == snap.Active)
		if snap.Busy {
			item.Disable()
		} else {
			item.Enable()
		}
		item.Show()
	}
	tip, activePct := trayTip(snap, now)
	systray.SetTooltip(tip)
	t.setIcon(activePct, snap.Threshold)

	setChecked(t.auto, snap.AutoSwitch)
	setChecked(t.spend, snap.SpendWeekly)
	setChecked(t.model, snap.ModelLimit)
	setChecked(t.cli, snap.CLIFollow)
	for i, item := range t.taskbar {
		setChecked(item, taskbarModes[i] == snap.Taskbar)
	}
	showTaskbar(barItems(snap, snap.Taskbar, now))
	setChecked(t.notify, snap.Notify)
	for i, item := range t.thresholds {
		setChecked(item, thresholds[i] == snap.Threshold)
	}
	t.custom.SetTitle(customLabel(snap.Threshold))
	setChecked(t.custom, !slices.Contains(thresholds, snap.Threshold))
	for _, item := range []*systray.MenuItem{t.add, t.importNow} {
		if snap.Busy {
			item.Disable()
		} else {
			item.Enable()
		}
	}
}

// trayTip returns the tray's tooltip and how full its ring is: the active
// account's 5-hour usage, or its weekly usage when the server reports no
// 5-hour limit for it, and -1 while its usage is unknown. As in the menu,
// only the accounts that have a menu item count.
func trayTip(snap snapshot, now time.Time) (string, float64) {
	for _, a := range snap.Accounts[:min(len(snap.Accounts), maxAccounts)] {
		if a.UUID != snap.Active {
			continue
		}
		tip := a.label() + "\n" + usageText(a, snap.Threshold, now)
		if a.Usage == nil {
			return tip, -1
		}
		u := a.Usage.current(now)
		if u.NoSession {
			return tip, u.Weekly
		}
		return tip, u.Session
	}
	return appName(), -1
}

// askThreshold asks for a threshold of one's own.
func (t *tray) askThreshold() {
	if v, ok := chooseThreshold(t.s.snapshot().Threshold); ok {
		t.s.setThreshold(v)
		return
	}
	// The click may have toggled the checkmark.
	t.s.onChange()
}

// customLabel names the menu item for a threshold of one's own, with the
// current one when no preset matches it.
func customLabel(threshold float64) string {
	if slices.Contains(thresholds, threshold) {
		return tr("Custom…", "自定义…")
	}
	return fmt.Sprintf(tr("Custom (%.0f%%)…", "自定义（%.0f%%）…"), threshold)
}

// taskbarModes are the choices of the Show on taskbar menu, in its order.
var taskbarModes = []string{taskbarOff, taskbarActive, taskbarAll}

func taskbarLabels() []string {
	return []string{tr("Off", "关闭"), tr("Current account", "当前账号"), tr("All accounts", "所有账号")}
}

func appName() string { return tr("Claude Account Switcher", "Claude 账号切换器") }

// menuTab right-aligns the usage on Windows, where a tab in a menu title
// starts a right-aligned column.
var menuTab = map[bool]string{true: "\t", false: "    "}[runtime.GOOS == "windows"]

func usageText(a Account, threshold float64, now time.Time) string {
	switch a.Problem {
	case signedOut:
		return tr(signedOut, "登录已失效，请重新添加")
	case staleSignIn:
		return tr(staleSignIn, "一段时间未使用，切换到该账号即可更新")
	}
	if a.Problem != "" {
		return a.Problem
	}
	if a.Usage == nil {
		return tr("usage unknown", "用量未知")
	}
	u := a.Usage.current(now)
	// A limit the server does not report for the account is left out.
	var parts []string
	if !u.NoSession {
		parts = append(parts, fmt.Sprintf(tr("5h %.0f%%", "5小时 %.0f%%"), u.Session)+resetPart(u.Session, u.SessionReset, threshold, now))
	}
	if !u.NoWeekly {
		// The weekly reset is always shown: it decides how much of the week is left to use.
		parts = append(parts, fmt.Sprintf(tr("week %.0f%%", "本周 %.0f%%"), u.Weekly)+resetPart(u.Weekly, u.WeeklyReset, threshold, now))
	}
	if u.ModelName != "" {
		// It resets with the week, so the time is only said once it blocks.
		part := fmt.Sprintf("%s %.0f%%", u.ModelName, u.Model)
		if u.Model >= threshold {
			part += resetPart(u.Model, u.ModelReset, threshold, now)
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return tr("no limits reported", "未报告任何额度")
	}
	return strings.Join(parts, " · ")
}

// resetPart says when a limit resets: "until" once it is at the threshold,
// so it reads as blocked until then.
func resetPart(pct float64, at time.Time, threshold float64, now time.Time) string {
	switch {
	case at.IsZero() || !at.After(now):
		return ""
	case pct >= threshold:
		return fmt.Sprintf(tr(" until %s", "，%s 才重置"), resetText(at, now))
	}
	return fmt.Sprintf(tr(", resets %s", "，%s 重置"), resetText(at, now))
}

var weekdays = [...]string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}

func resetText(at, now time.Time) string {
	at, now = at.Local(), now.Local()
	switch {
	case at.YearDay() == now.YearDay() && at.Year() == now.Year():
		return at.Format("15:04")
	case at.Sub(now) < 6*24*time.Hour:
		return tr(at.Format("Mon 15:04"), weekdays[at.Weekday()]+" "+at.Format("15:04"))
	}
	// A weekday alone would read as today for a reset a week out.
	return tr(at.Format("Mon 2 Jan 15:04"), at.Format("1月2日 ")+weekdays[at.Weekday()]+" "+at.Format("15:04"))
}

func (t *tray) setIcon(pct, threshold float64) {
	key := fmt.Sprintf("%.0f/%.0f", pct, threshold)
	if key == t.lastIcon {
		return
	}
	t.lastIcon = key
	systray.SetIcon(trayIcon(pct, threshold))
}

func setChecked(item *systray.MenuItem, on bool) {
	if on != item.Checked() {
		if on {
			item.Check()
		} else {
			item.Uncheck()
		}
	}
}
