package main

import (
	"fmt"
	"log"
	"time"
)

// Desktop notifications: the active account got nearly full with nowhere to
// switch to, an account has room again, an account got signed out, and
// Auto-switch moved Claude to another account. They are on unless turned off
// in the menu.

// notice is one desktop notification.
type notice struct{ title, body string }

// watch is what the last look at the accounts saw, to notice changes.
type watch struct {
	seeded bool
	full   map[string]bool
	out    map[string]bool
}

// notices compares the accounts with the last look and says what changed.
// target is the account an auto switch goes to next, nil when none does. The
// first look only records. Callers hold s.mu.
func (s *switcher) notices(target *Account, now time.Time) []notice {
	w := &s.watch
	first := !w.seeded
	if first {
		w.seeded, w.full, w.out = true, map[string]bool{}, map[string]bool{}
	}
	isFull := func(a *Account) bool {
		return a.Usage != nil && a.Usage.current(now).load(s.st.ModelLimit) >= s.st.Threshold
	}
	cur := s.account(s.active)
	activeFull := cur != nil && isFull(cur)

	var out []notice
	for _, a := range s.st.Accounts {
		full, signedOff := isFull(a), a.Problem == signedOut
		wasFull, wasOut := w.full[a.UUID], w.out[a.UUID]
		w.full[a.UUID], w.out[a.UUID] = full, signedOff
		if first {
			continue
		}
		switch {
		case signedOff && !wasOut:
			out = append(out, notice{
				fmt.Sprintf(tr("%s is signed out", "%s 的登录已失效"), a.label()),
				tr("Sign in again with Add account in the switcher's menu.", "请在切换器菜单中使用“添加账号”重新登录。"),
			})
		case a == cur && full && !wasFull && target == nil:
			out = append(out, s.fullNotice(a, now))
		case wasFull && !full && a.Usage != nil && (a == cur || activeFull):
			out = append(out, notice{
				fmt.Sprintf(tr("%s has room again", "%s 又有额度了"), a.label()),
				usageText(*a, s.st.Threshold, now),
			})
		}
	}
	return out
}

// fullNotice says the active account a is nearly full and where to go
// instead. Callers hold s.mu.
func (s *switcher) fullNotice(a *Account, now time.Time) notice {
	title := fmt.Sprintf(tr("%s is nearly full", "%s 的额度快用完了"), a.label())
	var best *Account
	for _, o := range s.st.Accounts {
		if s.usable(o, a, now) && (best == nil || o.Usage.current(now).load(s.st.ModelLimit) < best.Usage.current(now).load(s.st.ModelLimit)) {
			best = o
		}
	}
	body := usageText(*a, s.st.Threshold, now)
	if best != nil {
		body += "\n" + fmt.Sprintf(tr("%s has the most room left.", "%s 剩余额度最多。"), best.label())
	} else if len(s.st.Accounts) > 1 {
		body += "\n" + tr("No other account has room left.", "其他账号也没有剩余额度了。")
	}
	return notice{title, body}
}

// switchNotice says that Auto-switch moved Claude to target. Callers hold s.mu.
func (s *switcher) switchNotice(target *Account, cause switchCause, from string, now time.Time) notice {
	title := fmt.Sprintf(tr("Switched to %s", "已切换到 %s"), target.label())
	if cause == spendWeekly {
		return notice{title, fmt.Sprintf(tr("To use up its week before it resets %s.", "在 %s 重置前用掉它的周额度。"), resetText(s.st.SpendUntil, now))}
	}
	name := tr("The last account", "上一个账号")
	if a := s.account(from); a != nil {
		name = a.label()
	}
	return notice{title, fmt.Sprintf(tr("%s was nearly full.", "%s 的额度快用完了。"), name)}
}

// send shows the notices unless they are turned off or nothing shows them,
// as in -status.
func (s *switcher) send(ns []notice) {
	s.mu.Lock()
	show, off := s.notify, s.st.NoNotifications
	s.mu.Unlock()
	if show == nil || off {
		return
	}
	for _, n := range ns {
		show(n)
	}
}

// showNotice shows n on the desktop and logs a failure.
func showNotice(n notice) {
	if err := showNotification(appName(), n.title, n.body); err != nil {
		log.Printf("notification: %v", err)
	}
}

func (s *switcher) setNotifications(on bool) {
	s.mu.Lock()
	s.st.NoNotifications = !on
	s.saveState()
	s.mu.Unlock()
	s.onChange()
}
