package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
	"github.com/linguo2625469/workbuddy2api-panel/internal/logfmt"
)

type refreshFlight struct {
	done chan struct{}
	err  error
}

type refresh401Failure struct {
	refreshToken string
	until        time.Time
	err          error
}

func refreshKey(a *auth.Auth) string {
	if a.UID != "" {
		return a.UID
	}
	return fmt.Sprintf("%p", a)
}

func bearerToken(req *http.Request) string {
	const prefix = "Bearer "
	if v := req.Header.Get("Authorization"); strings.HasPrefix(v, prefix) {
		return strings.TrimSpace(v[len(prefix):])
	}
	return ""
}

// IsSafeRefreshRetry only allows errors known to precede upstream dispatch, plus throttling.
func IsSafeRefreshRetry(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	var oe *net.OpError
	if errors.As(err, &oe) {
		return oe.Op == "dial"
	}
	var ue *Error
	return errors.As(err, &ue) && ue.Kind == ErrSoftRate
}
func IsRefreshable401(status int, body string) bool {
	return status == http.StatusUnauthorized && Classify(status, body) != ErrSessionDead
}

func (c *Client) RefreshTokenIfNeeded(a *auth.Auth, within time.Duration) (bool, error) {
	if a == nil {
		return false, nil
	}
	return c.refreshTokenSingleFlight(a, func() bool { return a.NeedsRefresh(within) })
}

func (c *Client) refreshTokenSingleFlight(a *auth.Auth, shouldRun func() bool) (bool, error) {
	c.refreshMu.Lock()
	if c.refreshInFlight == nil {
		c.refreshInFlight = map[string]*refreshFlight{}
	}
	key := refreshKey(a)
	if f, ok := c.refreshInFlight[key]; ok {
		c.refreshMu.Unlock()
		<-f.done
		if shouldRun != nil && f.err == nil {
			cur := strings.TrimSpace(a.AccessTokenValue())
			return cur != "", nil
		}
		return true, f.err
	}
	if shouldRun != nil && !shouldRun() {
		c.refreshMu.Unlock()
		return false, nil
	}
	f := &refreshFlight{done: make(chan struct{})}
	c.refreshInFlight[key] = f
	c.refreshMu.Unlock()
	err := c.refreshTokenOnce(a)
	if err != nil && isSessionDead(err) && adoptNewerTokensFromDisk(a) {
		err = c.refreshTokenOnce(a)
	}
	c.refreshMu.Lock()
	delete(c.refreshInFlight, key)
	f.err = err
	if err == nil {
		delete(c.refresh401Fail, key)
	}
	close(f.done)
	c.refreshMu.Unlock()
	return true, err
}

func (c *Client) RefreshToken(a *auth.Auth) error {
	if a == nil {
		return nil
	}
	_, err := c.refreshTokenSingleFlight(a, nil)
	return err
}

// RefreshAfter401 refreshes only when the access token that received the 401
// is still current. Concurrent callers wait for the same flight and reuse its
// result, so a single-use refresh token is never submitted twice in-process.
func (c *Client) RefreshAfter401(a *auth.Auth, usedToken string) (bool, error) {
	if a == nil || strings.TrimSpace(a.RefreshTokenValue()) == "" {
		return false, nil
	}
	rtBefore := strings.TrimSpace(a.RefreshTokenValue())
	used := strings.TrimSpace(usedToken)
	if cur := strings.TrimSpace(a.AccessTokenValue()); cur != "" && used != "" && cur != used {
		return true, nil
	}
	key := refreshKey(a)
	now := time.Now()
	c.refreshMu.Lock()
	if fail, ok := c.refresh401Fail[key]; ok {
		if fail.refreshToken == rtBefore && now.Before(fail.until) {
			c.refreshMu.Unlock()
			return false, fail.err
		}
		delete(c.refresh401Fail, key)
	}
	c.refreshMu.Unlock()
	ran, err := c.refreshTokenSingleFlight(a, func() bool {
		cur := strings.TrimSpace(a.AccessTokenValue())
		return cur == "" || used == "" || cur == used
	})
	if err != nil {
		c.refreshMu.Lock()
		if c.refresh401Fail == nil {
			c.refresh401Fail = map[string]refresh401Failure{}
		}
		if strings.TrimSpace(a.RefreshTokenValue()) == rtBefore {
			c.refresh401Fail[key] = refresh401Failure{refreshToken: rtBefore, until: time.Now().Add(30 * time.Second), err: err}
		}
		c.refreshMu.Unlock()
		return false, err
	}
	if !ran {
		return strings.TrimSpace(a.AccessTokenValue()) != "", nil
	}
	return true, nil
}
func isSessionDead(err error) bool {
	var ue *Error
	return errors.As(err, &ue) && ue.Kind == ErrSessionDead
}
func adoptNewerTokensFromDisk(a *auth.Auth) bool {
	if a.FilePath == "" {
		return false
	}
	raw, err := os.ReadFile(a.FilePath)
	if err != nil {
		return false
	}
	disk, err := auth.Parse(raw)
	if err != nil || strings.TrimSpace(disk.RefreshToken) == "" {
		return false
	}
	a.Lock()
	defer a.Unlock()
	if disk.RefreshToken == a.RefreshToken || a.ExpiresAt > 0 && disk.ExpiresAt > 0 && disk.ExpiresAt < a.ExpiresAt {
		return false
	}
	a.AccessToken = disk.AccessToken
	a.RefreshToken = disk.RefreshToken
	if disk.ExpiresAt > 0 {
		a.ExpiresAt = disk.ExpiresAt
	}
	return true
}
func (c *Client) refreshTokenOnce(a *auth.Auth) error {
	a.Lock()
	rtSnapshot, atBefore := a.RefreshToken, a.AccessToken
	a.Unlock()
	if strings.TrimSpace(rtSnapshot) == "" {
		return errors.New("no refreshToken")
	}
	global := a.IsGlobal()
	timeout := refreshIOTimeout
	if !global {
		timeout = 15 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.chatBase(a)+"/v2/plugin/auth/token/refresh", bytes.NewReader([]byte("{}")))
	if err != nil {
		return err
	}
	// Freeze the header inputs so concurrent saves cannot change a request halfway through signing.
	hdr := snapshotAuth(a)
	hdr.AccessToken, hdr.RefreshToken = atBefore, rtSnapshot
	c.RefreshHeaders(req, hdr)
	raw, err := c.doJSON(req)
	if err != nil {
		return err
	}
	var tok struct {
		AccessToken, RefreshToken string
		ExpiresIn                 json.RawMessage `json:"expiresIn"`
		Domain                    *string
		TokenType                 *string
	}
	if err = json.Unmarshal(raw, &tok); err != nil || tok.AccessToken == "" {
		if tok.RefreshToken != "" && tok.RefreshToken != rtSnapshot {
			c.saveRotated(a, atBefore, rtSnapshot, tok.RefreshToken)
		}
		return errors.New("refresh_failed: no accessToken in response — re-login required")
	}
	expires := int64(0)
	if len(tok.ExpiresIn) > 0 && tok.ExpiresIn[0] != '"' {
		_ = json.Unmarshal(tok.ExpiresIn, &expires)
	} else {
		var str string
		if json.Unmarshal(tok.ExpiresIn, &str) == nil {
			fmt.Sscanf(str, "%d", &expires)
		}
	}
	now := time.Now()
	shouldSave := false
	a.Lock()
	if a.RefreshToken == rtSnapshot {
		a.AccessToken = tok.AccessToken
		if tok.RefreshToken != "" {
			a.RefreshToken = tok.RefreshToken
		}
		if expires > 0 && time.Duration(expires)*time.Second < refreshTokenExpiresInMax {
			a.ExpiresAt = now.Add(time.Duration(expires) * time.Second).Unix()
		}
		if a.FilePath != "" {
			shouldSave = true
		}
	}
	a.Unlock()
	if shouldSave {
		// SaveAtomic takes a.mu itself. Never call it while holding that lock.
		if err := a.SaveAtomic(); err != nil {
			return fmt.Errorf("save refreshed tokens: %w", err)
		}
	}
	// The first refresh step has already rotated a single-use refresh token.
	// If the read-only account sync below fails, keep the new credentials.
	checkAuth := snapshotAuth(a)
	checkAuth.AccessToken = tok.AccessToken
	if tok.RefreshToken != "" {
		checkAuth.RefreshToken = tok.RefreshToken
	}
	if tok.Domain != nil && *tok.Domain != "" {
		checkAuth.Domain = *tok.Domain
	}
	if c.globalOn(a) {
		_, _ = auth.BackfillRealmFor(checkAuth, "global")
	}
	if accounts, aerr := c.refreshAccountCheck(a, c.chatBase(a), checkAuth); aerr != nil {
		log.Printf("WARN: [upstream] refresh acct=%s: tokens saved; account sync failed: %v",
			logfmt.Label(a.UID, a.Nickname), aerr)
	} else {
		merged := mergeRefreshedAccount(hdr, matchRefreshedAccount(accounts, hdr))
		diffs := refreshIdentityDiff(hdr, merged, tok.TokenType, tok.Domain)
		if len(diffs) > 0 {
			log.Printf("WARN: [upstream] refresh acct=%s: identity fields changed (%s); new tokens retained",
				logfmt.Label(a.UID, a.Nickname), strings.Join(diffs, ", "))
		}
		a.Lock()
		if a.AccessToken == tok.AccessToken {
			merged.applyTo(a)
			if tok.Domain != nil && *tok.Domain != "" {
				a.Domain = *tok.Domain
			}
			if tok.TokenType != nil {
				cp := *tok.TokenType
				a.TokenType = &cp
			}
		}
		a.Unlock()
	}
	return nil
}

func snapshotAuth(a *auth.Auth) *auth.Auth {
	a.Lock()
	defer a.Unlock()
	return &auth.Auth{
		AccessToken: a.AccessToken, RefreshToken: a.RefreshToken, ExpiresAt: a.ExpiresAt,
		Domain: a.Domain, UID: a.UID, EnterpriseID: a.EnterpriseID, Nickname: a.Nickname,
		DeviceToken: a.DeviceToken, DepartmentFullName: a.DepartmentFullName,
		DepartmentSet: a.DepartmentSet, AccountType: a.AccountType,
		OneIDAccountID: a.OneIDAccountID, IDP: a.IDP, TokenType: a.TokenType,
	}
}

func (c *Client) refreshAccountCheck(a *auth.Auth, base string, hdr *auth.Auth) ([]refreshAccountJSON, error) {
	path := "/v2/plugin/account"
	if c.globalOn(a) {
		path = "/v2/plugin/accounts"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return nil, err
	}
	c.frameworkHeaders(req, hdr)
	if c.globalOn(a) {
		req.Header.Set("X-Domain", "www.workbuddy.ai")
	} else if hdr.Domain != "" {
		req.Header.Set("X-Domain", hdr.Domain)
	} else {
		req.Header.Set("X-Domain", "www.workbuddy.cn")
	}
	data, err := c.doJSON(req)
	if err != nil {
		return nil, err
	}
	if c.globalOn(a) {
		var list struct {
			Accounts []refreshAccountJSON `json:"accounts"`
		}
		if err := json.Unmarshal(data, &list); err != nil {
			return nil, err
		}
		if len(list.Accounts) == 0 {
			return nil, errors.New("account list is empty after refresh")
		}
		return list.Accounts, nil
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, errors.New("no account after refresh")
	}
	var one refreshAccountJSON
	if err := json.Unmarshal(data, &one); err != nil {
		return nil, err
	}
	return []refreshAccountJSON{one}, nil
}
func (c *Client) saveRotated(a *auth.Auth, oldAT, oldRT, newRT string) {
	if strings.TrimSpace(newRT) == "" {
		return
	}
	a.Lock()
	if a.RefreshToken != oldRT {
		a.Unlock()
		return
	}
	a.RefreshToken = newRT
	shouldSave := a.FilePath != ""
	a.Unlock()
	if shouldSave {
		if err := a.SaveAtomic(); err != nil {
			log.Printf("WARN: [upstream] refresh acct=%s: save rotated refresh token failed: %v",
				logfmt.Label(a.UID, a.Nickname), err)
		}
	}
}
