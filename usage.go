package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const apiBase = "https://api.anthropic.com"

// Usage is an account's plan usage in percent, as the app shows it.
// NoSession and NoWeekly mean the server reported no such limit for the
// account, as for a plan without a 5-hour limit. Usage saved before these
// fields existed reads as having both limits.
type Usage struct {
	Session      float64   `json:"session"`
	SessionReset time.Time `json:"sessionReset,omitzero"`
	NoSession    bool      `json:"noSession,omitempty"`
	Weekly       float64   `json:"weekly"`
	WeeklyReset  time.Time `json:"weeklyReset,omitzero"`
	NoWeekly     bool      `json:"noWeekly,omitempty"`
	// The weekly limit of one model, the fullest when there are several.
	// ModelName is empty on a plan without one.
	Model      float64   `json:"model,omitempty"`
	ModelName  string    `json:"modelName,omitempty"`
	ModelReset time.Time `json:"modelReset,omitzero"`
	CheckedAt  time.Time `json:"checkedAt"`
}

// peak is the fuller of the two limits.
func (u Usage) peak() float64 { return max(u.Session, u.Weekly) }

// load is peak, with the model's weekly limit counted when model is set.
func (u Usage) load(model bool) float64 {
	if model {
		return max(u.peak(), u.Model)
	}
	return u.peak()
}

// measured says whether the server reports a limit that load counts: the
// 5-hour or weekly one, or the model's when model is set. Without one, a
// load of 0 means nothing was measured, not that there is room.
func (u Usage) measured(model bool) bool {
	return !u.NoSession || !u.NoWeekly || (model && u.ModelName != "")
}

// current returns usage with windows that have reset since the last check set to zero.
func (u Usage) current(now time.Time) Usage {
	c := u
	if !c.SessionReset.IsZero() && now.After(c.SessionReset) {
		c.Session = 0
	}
	if !c.WeeklyReset.IsZero() && now.After(c.WeeklyReset) {
		c.Weekly = 0
	}
	if !c.ModelReset.IsZero() && now.After(c.ModelReset) {
		c.Model = 0
	}
	return c
}

type profile struct {
	Account struct {
		UUID        string `json:"uuid"`
		DisplayName string `json:"display_name"`
		Email       string `json:"email"`
		HasMax      bool   `json:"has_claude_max"`
		HasPro      bool   `json:"has_claude_pro"`
	} `json:"account"`
	Organization struct {
		UUID string `json:"uuid"`
		Type string `json:"organization_type"`
	} `json:"organization"`
}

// plan names the subscription. The organization type is current; the
// account flags are only a fallback.
func (p profile) plan() string {
	switch t := strings.TrimPrefix(p.Organization.Type, "claude_"); {
	case t == "max" || t == "pro" || t == "team" || t == "enterprise":
		return strings.ToUpper(t[:1]) + t[1:]
	case p.Account.HasMax:
		return "Max"
	case p.Account.HasPro:
		return "Pro"
	}
	return ""
}

var client = &http.Client{Timeout: 15 * time.Second}

func apiGet(ctx context.Context, token, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("User-Agent", "claude-account-switcher/"+version)
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
		return json.NewDecoder(res.Body).Decode(out)
	case http.StatusUnauthorized:
		return fmt.Errorf("%w: %s answered %s", errSignedOut, path, res.Status)
	case http.StatusTooManyRequests:
		wait, _ := strconv.Atoi(res.Header.Get("Retry-After"))
		return &rateLimited{after: time.Duration(wait) * time.Second}
	}
	return fmt.Errorf("%s: %s", path, res.Status)
}

var errSignedOut = errors.New("signed out")

// tokenExpired is a saved sign-in whose tokens have all run out, the newest at
// at. Claude renews them when it runs as that account, so the account is not
// signed out: it was only not used for a while.
type tokenExpired struct{ at time.Time }

func (e *tokenExpired) Error() string {
	return "the saved sign-in ran out " + e.at.Format(time.DateTime)
}

// rateLimited is a 429. after is the server's Retry-After, zero when it gave none.
type rateLimited struct{ after time.Duration }

func (e *rateLimited) Error() string { return "rate limited" }

func fetchProfile(ctx context.Context, token string) (profile, error) {
	var p profile
	err := apiGet(ctx, token, "/api/oauth/profile", &p)
	return p, err
}

// usageBody is the answer of /api/oauth/usage, as far as the switcher reads
// it. A limit the account does not have is missing or null, or has a null
// utilization; the Claude app then leaves it out, and so does the switcher.
type usageBody struct {
	FiveHour *usageWindow `json:"five_hour"`
	SevenDay *usageWindow `json:"seven_day"`
	// Limits lists every limit the app's usage card shows. Kind
	// "weekly_scoped" is the weekly limit of one model; one without a
	// percent is not reported.
	Limits []struct {
		Kind     string          `json:"kind"`
		Percent  *float64        `json:"percent"`
		ResetsAt json.RawMessage `json:"resets_at"`
		Scope    *struct {
			Model *struct {
				DisplayName string `json:"display_name"`
			} `json:"model"`
		} `json:"scope"`
	} `json:"limits"`
}

type usageWindow struct {
	Utilization *float64        `json:"utilization"`
	ResetsAt    json.RawMessage `json:"resets_at"`
}

// read returns the window's usage and reset, and false when the account has no such limit.
func (w *usageWindow) read() (float64, time.Time, bool) {
	if w == nil || w.Utilization == nil {
		return 0, time.Time{}, false
	}
	return *w.Utilization, resetTime(w.ResetsAt), true
}

// resetTime reads resets_at the way the Claude app does: a date, or seconds
// since 1970. Anything else is no known reset. Seconds from 1e11 on, past
// the year 5000, are no known reset either: that is a time sent in
// milliseconds by mistake.
func resetTime(raw json.RawMessage) time.Time {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		t, _ := time.Parse(time.RFC3339Nano, strings.TrimSpace(s))
		return t
	}
	var secs float64
	if json.Unmarshal(raw, &secs) == nil && secs > 0 && secs < 1e11 {
		whole := math.Floor(secs)
		return time.Unix(int64(whole), int64((secs-whole)*1e9))
	}
	return time.Time{}
}

func (b usageBody) usage(now time.Time) *Usage {
	u := &Usage{CheckedAt: now}
	var ok bool
	u.Session, u.SessionReset, ok = b.FiveHour.read()
	u.NoSession = !ok
	u.Weekly, u.WeeklyReset, ok = b.SevenDay.read()
	u.NoWeekly = !ok
	for _, l := range b.Limits {
		if l.Kind != "weekly_scoped" || l.Percent == nil || l.Scope == nil || l.Scope.Model == nil || l.Scope.Model.DisplayName == "" {
			continue
		}
		if u.ModelName == "" || *l.Percent > u.Model {
			u.Model, u.ModelName = *l.Percent, l.Scope.Model.DisplayName
			u.ModelReset = resetTime(l.ResetsAt)
		}
	}
	return u
}

func fetchUsage(ctx context.Context, token string) (*Usage, error) {
	var body usageBody
	if err := apiGet(ctx, token, "/api/oauth/usage", &body); err != nil {
		return nil, err
	}
	return body.usage(time.Now()), nil
}

// accessToken decrypts a saved oauth:tokenCacheV2 value and returns an
// unexpired token of the account that may read its profile and usage.
// Cache keys look like "acct:<account>|<client>:<org>:<audience>:<scopes>".
func accessToken(cacheValue, account string) (string, error) {
	data, err := base64.StdEncoding.DecodeString(cacheValue)
	if err != nil {
		return "", err
	}
	plain, err := decryptValue(data)
	if err != nil {
		return "", err
	}
	return pickToken(plain, account, time.Now())
}

// pickToken returns the account's newest token in the decrypted cache plain,
// when it has not run out at now.
func pickToken(plain []byte, account string, now time.Time) (string, error) {
	var cache map[string]struct {
		Token     string `json:"token"`
		ExpiresAt int64  `json:"expiresAt"`
	}
	if err := json.Unmarshal(plain, &cache); err != nil {
		return "", err
	}
	best, bestExp := "", int64(0)
	for k, v := range cache {
		if !strings.HasPrefix(k, "acct:"+account+"|") || !strings.Contains(k, "user:profile") || v.Token == "" {
			continue
		}
		if v.ExpiresAt > bestExp {
			best, bestExp = v.Token, v.ExpiresAt
		}
	}
	switch {
	case best == "":
		return "", fmt.Errorf("%w: the saved sign-in holds no token of this account", errSignedOut)
	case bestExp <= now.UnixMilli():
		return "", &tokenExpired{at: time.UnixMilli(bestExp)}
	}
	return best, nil
}
