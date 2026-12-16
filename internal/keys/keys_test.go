package keys

import (
	"testing"
	"time"
)

func TestKeyQuotaAndRefund(t *testing.T) {
	store := New("")
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, cst)
	store.now = func() time.Time { return now }
	key, err := store.CreateInput(Input{
		Name: "client", Enabled: true, DailyLimit: Limits{Requests: 1}, TotalLimit: Limits{Tokens: 10},
		Models: []string{"glm-*"}, AllowedTargets: []string{"workbuddy:cn"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, denied := store.Authenticate(key.Value); denied != nil {
		t.Fatalf("initial auth denied: %v", denied)
	}
	if denied := store.Admit(key.ID, now); denied != nil {
		t.Fatalf("first admit denied: %v", denied)
	}
	if denied := store.Admit(key.ID, now); denied == nil || denied.Code != "key_quota_exceeded" {
		t.Fatalf("second admit = %v, want quota denied", denied)
	}
	store.RefundRequest(key.ID, now)
	if denied := store.Admit(key.ID, now); denied != nil {
		t.Fatalf("refunded admit denied: %v", denied)
	}
	store.Record(key.ID, 11, 0, false)
	nextDay := now.Add(24 * time.Hour)
	store.now = func() time.Time { return nextDay }
	if denied := store.Check(key.ID, nextDay); denied == nil || denied.Code != "key_quota_exceeded" {
		t.Fatalf("total token quota should remain denied: %v", denied)
	}
}

func TestKeyPolicyValidationAndPersistence(t *testing.T) {
	path := t.TempDir() + "/api_keys.json"
	store := New(path)
	key, err := store.CreateInput(Input{
		Name: "scoped", Enabled: true, Models: []string{"glm-*", "global:gpt-*"},
		Groups: []string{"g1"}, AllowedTargets: []string{"workbuddy:global"},
		DefaultTarget: "workbuddy:global",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !key.AllowsModel("glm-5.2") || !key.AllowsModel("gpt-5.5") || key.AllowsModel("kimi-k2") {
		t.Fatal("model whitelist mismatch")
	}
	if !key.AllowsTarget("workbuddy:global") || key.AllowsTarget("workbuddy:cn") {
		t.Fatal("target whitelist mismatch")
	}
	reloaded := New(path)
	loaded, ok := reloaded.Get(key.ID)
	if !ok || loaded.DefaultTarget != "workbuddy:global" || len(loaded.Models) != 2 || len(loaded.Groups) != 1 {
		t.Fatalf("reloaded key = %+v", loaded)
	}
	expiredAt := time.Now().Add(-time.Minute)
	key, err = reloaded.UpdateInput(key.ID, InputFromKey(loaded))
	if err != nil {
		t.Fatal(err)
	}
	// Expiry is enforced by Authenticate/Check rather than silently ignored.
	now := time.Now()
	reloaded.mu.Lock()
	reloaded.keys[0].ExpiresAt = expiredAt
	reloaded.mu.Unlock()
	if denied := reloaded.Check(key.ID, now); denied == nil || denied.Code != "key_expired" {
		t.Fatalf("expired key check = %v", denied)
	}
}
