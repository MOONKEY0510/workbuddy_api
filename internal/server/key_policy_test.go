package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
	"github.com/linguo2625469/workbuddy2api-panel/internal/keys"
)

func newKeyPolicyHandler(t *testing.T) (*Handler, *keys.Store, *keyPolicyCapture) {
	t.Helper()
	store := keys.New(filepath.Join(t.TempDir(), "api_keys.json"))
	capture := &keyPolicyCapture{}
	up := newFakeUpstream(t, func(authz string) (int, string, bool) {
		capture.authz = append(capture.authz, authz)
		if capture.calls == 0 {
			capture.calls++
			return 200, sseOK, true
		}
		capture.calls++
		return 200, sseOK, true
	})
	p := testPoolWith(
		&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999},
		&auth.Auth{UID: "u2", AccessToken: "at2", ExpiresAt: 9999999999},
	)
	h := NewHandler(Config{Pool: p, Upstream: up, APIKey: "master", Keys: store})
	return h, store, capture
}

type keyPolicyCapture struct {
	calls int
	authz []string
}

func TestKeyModelAndTargetPolicyEnforced(t *testing.T) {
	h, store, _ := newKeyPolicyHandler(t)
	key, err := store.CreateInput(keys.Input{
		Name: "limited", Enabled: true, Models: []string{"glm-*"},
		AllowedTargets: []string{"workbuddy:cn"},
	})
	if err != nil {
		t.Fatal(err)
	}
	body := `{"model":"glm-5.2","messages":[{"role":"user","content":"hi"}]}`
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+key.Value)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("allowed request code=%d body=%s", rec.Code, rec.Body)
	}
	for _, model := range []string{"kimi-k2.7", "global:glm-5.2"} {
		req = httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(
			`{"model":"`+model+`","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Authorization", "Bearer "+key.Value)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("model %s code=%d body=%s", model, rec.Code, rec.Body)
		}
	}
}

func TestKeyQuotaAdmissionAndAccounting(t *testing.T) {
	h, store, _ := newKeyPolicyHandler(t)
	key, err := store.CreateInput(keys.Input{
		Name: "one-request", Enabled: true, DailyLimit: keys.Limits{Requests: 1},
	})
	if err != nil {
		t.Fatal(err)
	}
	call := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/v1/chat/completions",
			strings.NewReader(`{"model":"glm-5.2","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("Authorization", "Bearer "+key.Value)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := call(); rec.Code != http.StatusOK {
		t.Fatalf("first request code=%d body=%s", rec.Code, rec.Body)
	}
	rec := call()
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("X-Should-Retry") != "false" {
		t.Fatalf("second request code=%d retry=%q body=%s", rec.Code, rec.Header().Get("X-Should-Retry"), rec.Body)
	}
	var payload map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &payload)
	errObj, _ := payload["error"].(map[string]any)
	if errObj["code"] != "key_quota_exceeded" {
		t.Errorf("quota error=%v", payload)
	}
	loaded, _ := store.Get(key.ID)
	if loaded.Used.Requests != 1 || loaded.Today.Requests != 1 {
		t.Errorf("usage=%+v today=%+v", loaded.Used, loaded.Today)
	}
}

func TestKeyGroupScopeExcludesOtherAccounts(t *testing.T) {
	h, store, capture := newKeyPolicyHandler(t)
	group, err := h.cfg.Pool.CreateGroup("only-u1", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.cfg.Pool.SetAccountGroups("u1", []string{group.ID}); err != nil {
		t.Fatal(err)
	}
	key, err := store.CreateInput(keys.Input{Name: "grouped", Enabled: true, Groups: []string{group.ID}})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/v1/chat/completions",
		strings.NewReader(`{"model":"glm-5.2","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer "+key.Value)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || len(capture.authz) == 0 || capture.authz[len(capture.authz)-1] != "Bearer at1" {
		t.Fatalf("group scope code=%d authz=%v body=%s", rec.Code, capture.authz, rec.Body)
	}
}

func TestKeyExpiryAndRegenerate(t *testing.T) {
	store := keys.New(filepath.Join(t.TempDir(), "api_keys.json"))
	key, err := store.CreateInput(keys.Input{
		Name: "expiring", Enabled: true, ExpiresAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := store.Verify(key.Value); !ok {
		t.Fatal("valid key rejected")
	}
	if _, err := store.UpdateInput(key.ID, keys.Input{Name: key.Name, Enabled: true,
		ExpiresAt: time.Now().Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if _, ok := store.Verify(key.Value); ok {
		t.Fatal("expired key accepted")
	}
	regenerated, err := store.Regenerate(key.ID)
	if err != nil || regenerated.Value == key.Value {
		t.Fatalf("regenerate=%+v err=%v", regenerated, err)
	}
}
