package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestUsageReadsModelLimit(t *testing.T) {
	const body = `{"five_hour":{"utilization":12.0,"resets_at":"2026-11-14T20:00:00+00:00"},
		"seven_day":{"utilization":50.0,"resets_at":"2026-11-16T22:59:59.580458+00:00"},
		"limits":[{"kind":"session","percent":12,"resets_at":null,"scope":null},
			{"kind":"weekly_all","percent":50,"resets_at":"2026-11-16T22:59:59.580458+00:00","scope":null},
			{"kind":"weekly_scoped","percent":40,"resets_at":"2026-11-16T22:59:59.580601+00:00","scope":{"model":{"id":null,"display_name":"Fable"},"surface":null}},
			{"kind":"weekly_scoped","percent":15,"resets_at":"2026-11-17T10:00:00+00:00","scope":{"model":{"id":null,"display_name":"Opus"},"surface":null}}]}`
	var b usageBody
	if err := json.Unmarshal([]byte(body), &b); err != nil {
		t.Fatal(err)
	}
	u := b.usage(time.Now())
	if u.Session != 12 || u.Weekly != 50 {
		t.Fatalf("session %v, weekly %v, want 12 and 50", u.Session, u.Weekly)
	}
	if u.Model != 40 || u.ModelName != "Fable" || u.ModelReset.UTC().Day() != 16 {
		t.Fatalf("model limit = %v %q %v, want the fuller one, Fable at 40", u.Model, u.ModelName, u.ModelReset)
	}

	b = usageBody{}
	if err := json.Unmarshal([]byte(`{"five_hour":{"utilization":3},"limits":[{"kind":"weekly_all","percent":50}]}`), &b); err != nil {
		t.Fatal(err)
	}
	if u := b.usage(time.Now()); u.Model != 0 || u.ModelName != "" {
		t.Fatalf("model limit = %v %q on a plan without one", u.Model, u.ModelName)
	}
}

// ringFor is how full the tray ring is with an account of usage u signed in,
// as render passes it to the icon.
func ringFor(u *Usage, now time.Time) float64 {
	_, pct := trayTip(snapshot{Active: "a", Threshold: 96, Accounts: []Account{{UUID: "a", Usage: u}}}, now)
	return pct
}

// The ring and the tooltip follow the active account: its 5-hour usage, or
// its weekly usage when the server reports no 5-hour limit for it.
func TestTrayRingFollowsReportedLimits(t *testing.T) {
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.Local)
	snap := snapshot{Active: "a", Threshold: 96, Accounts: []Account{
		{UUID: "b", Name: "Bob", Usage: &Usage{Session: 90, Weekly: 10, CheckedAt: now}},
		{UUID: "a", Name: "Ada", Plan: "Max", Usage: &Usage{NoSession: true, Weekly: 53, CheckedAt: now}},
	}}
	if tip, pct := trayTip(snap, now); pct != 53 || tip != "Ada (Max)\nweek 53%" {
		t.Errorf("no 5-hour limit: ring %.0f%%, tooltip %q", pct, tip)
	}
	snap.Accounts[1].Usage = &Usage{Session: 20, Weekly: 53, CheckedAt: now}
	if tip, pct := trayTip(snap, now); pct != 20 || tip != "Ada (Max)\n5h 20% · week 53%" {
		t.Errorf("both limits: ring %.0f%%, tooltip %q", pct, tip)
	}
	snap.Accounts[1].Usage = nil
	if tip, pct := trayTip(snap, now); pct != -1 || tip != "Ada (Max)\nusage unknown" {
		t.Errorf("usage unknown: ring %.0f%%, tooltip %q", pct, tip)
	}
	snap.Active = ""
	if tip, pct := trayTip(snap, now); pct != -1 || tip != appName() {
		t.Errorf("signed out: ring %.0f%%, tooltip %q", pct, tip)
	}
}

// A model's weekly limit sent without a percent is not reported, while one
// at an explicit 0% is.
func TestModelLimitWithoutPercent(t *testing.T) {
	var b usageBody
	if err := json.Unmarshal([]byte(`{"seven_day":{"utilization":10},"limits":[
		{"kind":"weekly_scoped","percent":null,"resets_at":null,"scope":{"model":{"display_name":"Opus"}}},
		{"kind":"weekly_scoped","percent":0,"resets_at":null,"scope":{"model":{"display_name":"Fable"}}}]}`), &b); err != nil {
		t.Fatal(err)
	}
	if u := b.usage(time.Now()); u.ModelName != "Fable" || u.Model != 0 {
		t.Fatalf("model limit = %q %v, want Fable at 0%%", u.ModelName, u.Model)
	}
	b = usageBody{}
	if err := json.Unmarshal([]byte(`{"seven_day":{"utilization":10},"limits":[
		{"kind":"weekly_scoped","percent":null,"scope":{"model":{"display_name":"Opus"}}}]}`), &b); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if got, want := usageText(Account{Usage: b.usage(now)}, 96, now), "week 10%"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// An account without a 5-hour limit, as the server reports it, shows only
// the weekly one, and the tray ring follows the weekly usage.
func TestAccountWithoutFiveHourLimit(t *testing.T) {
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.Local)
	for _, body := range []string{
		`{"seven_day":{"utilization":53,"resets_at":"2026-11-06T02:00:00Z"}}`,
		`{"five_hour":null,"seven_day":{"utilization":53,"resets_at":"2026-11-06T02:00:00Z"}}`,
		`{"five_hour":{"utilization":null,"resets_at":null},"seven_day":{"utilization":53,"resets_at":"2026-11-06T02:00:00Z"}}`,
	} {
		var b usageBody
		if err := json.Unmarshal([]byte(body), &b); err != nil {
			t.Fatal(err)
		}
		u := b.usage(now)
		if !u.NoSession || u.NoWeekly || u.Weekly != 53 {
			t.Fatalf("%s: read as %+v", body, u)
		}
		got := usageText(Account{Usage: u}, 96, now)
		if strings.Contains(got, "5h") || !strings.HasPrefix(got, "week 53%") {
			t.Errorf("%s: menu shows %q, want only the weekly limit", body, got)
		}
		if p := ringFor(u, now); p != 53 {
			t.Errorf("%s: ring shows %.0f%%, want the weekly 53%%", body, p)
		}
	}

	// A model's weekly limit still shows next to the weekly one.
	var b usageBody
	if err := json.Unmarshal([]byte(`{"seven_day":{"utilization":53,"resets_at":null},
		"limits":[{"kind":"weekly_scoped","percent":30,"resets_at":null,"scope":{"model":{"display_name":"Fable"}}}]}`), &b); err != nil {
		t.Fatal(err)
	}
	if got, want := usageText(Account{Usage: b.usage(now)}, 96, now), "week 53% · Fable 30%"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// A 5-hour limit with nothing used yet still shows, as 0%, and usage saved
// before the switcher knew about missing limits reads as having both.
func TestUnusedFiveHourLimitStillShows(t *testing.T) {
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.Local)
	var b usageBody
	if err := json.Unmarshal([]byte(`{"five_hour":{"utilization":0,"resets_at":null},"seven_day":{"utilization":10,"resets_at":null}}`), &b); err != nil {
		t.Fatal(err)
	}
	u := b.usage(now)
	if got, want := usageText(Account{Usage: u}, 96, now), "5h 0% · week 10%"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if ringFor(u, now) != 0 {
		t.Fatal("the ring left the 5-hour usage")
	}
	for body, want := range map[string]string{
		`{"five_hour":{"utilization":30,"resets_at":null}}`: "5h 30%",
		`{}`: "no limits reported",
	} {
		var b usageBody
		if err := json.Unmarshal([]byte(body), &b); err != nil {
			t.Fatal(err)
		}
		if got := usageText(Account{Usage: b.usage(now)}, 96, now); got != want {
			t.Errorf("%s: got %q, want %q", body, got, want)
		}
	}

	var saved Usage
	if err := json.Unmarshal([]byte(`{"session":20,"weekly":40,"checkedAt":"2026-11-04T12:00:00Z"}`), &saved); err != nil {
		t.Fatal(err)
	}
	if got, want := usageText(Account{Usage: &saved}, 96, now), "5h 20% · week 40%"; got != want {
		t.Fatalf("saved usage: got %q, want %q", got, want)
	}
}

// A reset time sent as seconds since 1970, which the Claude app also reads,
// is read too instead of failing the whole usage answer.
func TestUsageResetAsNumber(t *testing.T) {
	var b usageBody
	if err := json.Unmarshal([]byte(`{"five_hour":{"utilization":20,"resets_at":1793840400},
		"seven_day":{"utilization":40,"resets_at":"2026-11-06T02:00:00Z"},
		"limits":[{"kind":"weekly_scoped","percent":30,"resets_at":1793926800.5,"scope":{"model":{"display_name":"Fable"}}}]}`), &b); err != nil {
		t.Fatalf("usage answer not read: %v", err)
	}
	u := b.usage(time.Now())
	if !u.SessionReset.Equal(time.Unix(1793840400, 0)) || u.Session != 20 || u.Weekly != 40 {
		t.Fatalf("read %+v", u)
	}
	if !u.ModelReset.Equal(time.Unix(1793926800, 5e8)) || u.Model != 30 {
		t.Fatalf("model limit read as %v, reset %v", u.Model, u.ModelReset)
	}
	for raw, want := range map[string]time.Time{
		`"2026-11-06T02:00:00.5Z"`: time.Date(2026, 11, 6, 2, 0, 0, 5e8, time.UTC),
		`1793840400.25`:            time.Unix(1793840400, 25e7),
		`10000000000`:              time.Unix(1e10, 0), // year 2286, past what nanoseconds since 1970 can hold
		`1793840400000`:            {},                 // milliseconds by mistake
		`null`:                     {},
		`"soon"`:                   {},
		`true`:                     {},
		`-5`:                       {},
	} {
		if got := resetTime(json.RawMessage(raw)); !got.Equal(want) {
			t.Errorf("resets_at %s read as %v, want %v", raw, got, want)
		}
	}
}

func TestCurrentResetsModelLimit(t *testing.T) {
	now := time.Now()
	u := Usage{Model: 100, ModelName: "Fable", ModelReset: now.Add(-time.Minute)}
	if got := u.current(now).Model; got != 0 {
		t.Fatalf("model = %v after its reset, want 0", got)
	}
}

func TestAutoTargetModelLimit(t *testing.T) {
	now := time.Now()
	idle := now.Add(-time.Hour)
	later := now.Add(48 * time.Hour)
	s := &switcher{st: State{AutoSwitch: true, Threshold: 96}, active: "a"}
	used := &Account{UUID: "a", Usage: &Usage{Session: 10, Weekly: 60, Model: 100, ModelName: "Fable", ModelReset: later, CheckedAt: now}}
	usedToo := &Account{UUID: "b", Usage: &Usage{Session: 0, Weekly: 50, Model: 95, ModelName: "Fable", ModelReset: later, CheckedAt: now}}
	roomy := &Account{UUID: "c", Usage: &Usage{Session: 30, Weekly: 70, Model: 40, ModelName: "Fable", ModelReset: later, CheckedAt: now}}
	s.st.Accounts = []*Account{used, usedToo, roomy}

	if got, _ := s.autoTarget(true, idle, now); got != nil {
		t.Fatalf("switched to %s on the model limit with the toggle off", got.UUID)
	}
	s.st.ModelLimit = true
	if got, cause := s.autoTarget(true, idle, now); got != roomy || cause != nearlyFull {
		t.Fatalf("picked %v, want c: b has no room left in the model limit", got)
	}
	used.Usage.Model = 50
	if got, _ := s.autoTarget(true, idle, now); got != nil {
		t.Fatalf("switched to %s below the threshold", got.UUID)
	}
}

// An account whose usage answer reports no limit at all reads as 0% used,
// but nothing was measured. Auto-switch does not pick it over an account
// with measured room, nor go there when it is the only other one.
func TestAutoTargetSkipsAccountWithoutLimits(t *testing.T) {
	now := time.Now()
	idle := now.Add(-time.Hour)
	var b usageBody
	if err := json.Unmarshal([]byte(`{}`), &b); err != nil {
		t.Fatal(err)
	}
	s := &switcher{st: State{AutoSwitch: true, Threshold: 96}, active: "a"}
	full := &Account{UUID: "a", Usage: &Usage{Session: 97, Weekly: 50, CheckedAt: now}}
	unmeasured := &Account{UUID: "b", Usage: b.usage(now)}
	roomy := &Account{UUID: "c", Usage: &Usage{Session: 40, Weekly: 60, CheckedAt: now}}

	s.st.Accounts = []*Account{full, unmeasured, roomy}
	if got, _ := s.autoTarget(true, idle, now); got != roomy {
		t.Fatalf("picked %v, want c with measured room", got)
	}
	s.st.Accounts = []*Account{full, unmeasured}
	if got, _ := s.autoTarget(true, idle, now); got != nil {
		t.Fatalf("switched to %s, which reports no limit", got.UUID)
	}
	if n := s.fullNotice(full, now); !strings.Contains(n.body, "No other account has room left.") {
		t.Fatalf("notice names an account without a limit as having room: %q", n.body)
	}

	// A model's weekly limit is measured too, once Auto-switch counts it.
	unmeasured.Usage.Model, unmeasured.Usage.ModelName = 20, "Fable"
	if got, _ := s.autoTarget(true, idle, now); got != nil {
		t.Fatalf("switched to %s on a model limit the toggle does not count", got.UUID)
	}
	s.st.ModelLimit = true
	if got, _ := s.autoTarget(true, idle, now); got != unmeasured {
		t.Fatalf("picked %v, want b with room in its model limit", got)
	}
}

func TestUsageTextShowsModelLimit(t *testing.T) {
	now := time.Date(2026, 10, 6, 12, 0, 0, 0, time.Local)
	reset := now.Add(2 * 24 * time.Hour)
	a := Account{Usage: &Usage{Session: 20, Weekly: 40, WeeklyReset: reset, Model: 35, ModelName: "Fable", ModelReset: reset}}
	if got, want := usageText(a, 96, now), "5h 20% · week 40%, resets Thu 12:00 · Fable 35%"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	a.Usage.Model = 100
	if got, want := usageText(a, 96, now), "5h 20% · week 40%, resets Thu 12:00 · Fable 100% until Thu 12:00"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// A saved sign-in whose tokens have only run out is not signed out: Claude
// renews them when it runs as that account (issue #101).
func TestPickToken(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	ms := func(d time.Duration) int64 { return now.Add(d).UnixMilli() }
	cache := func(entries map[string]int64) []byte {
		m := map[string]any{}
		for k, exp := range entries {
			m[k] = map[string]any{"token": "t" + k[len(k)-1:], "expiresAt": exp}
		}
		data, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	const scopes = ":org:aud:user:inference user:profile"

	got, err := pickToken(cache(map[string]int64{
		"acct:a|c" + scopes + " 1": ms(time.Hour),
		"acct:a|c" + scopes + " 2": ms(2 * time.Hour),
		"acct:a|c:org:aud:other 3": ms(3 * time.Hour),
		"acct:b|c" + scopes + " 4": ms(4 * time.Hour),
	}), "a", now)
	if err != nil || got != "t2" {
		t.Fatalf("got %q, %v; want the newest token of a with the profile scope", got, err)
	}

	_, err = pickToken(cache(map[string]int64{
		"acct:a|c" + scopes + " 1": ms(-48 * time.Hour),
		"acct:a|c" + scopes + " 2": ms(-time.Hour),
	}), "a", now)
	var stale *tokenExpired
	if !errors.As(err, &stale) || errors.Is(err, errSignedOut) {
		t.Fatalf("only run out: %v, want tokenExpired and not signed out", err)
	}
	if !stale.at.Equal(now.Add(-time.Hour)) {
		t.Errorf("ran out at %v, want the newest token's end", stale.at)
	}

	_, err = pickToken(cache(map[string]int64{"acct:b|c" + scopes + " 1": ms(time.Hour)}), "a", now)
	if !errors.Is(err, errSignedOut) || errors.As(err, &stale) {
		t.Fatalf("no token of the account: %v, want signed out", err)
	}
}
