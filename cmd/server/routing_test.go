package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/linguo2625469/workbuddy2api-panel/internal/livecfg"
	"github.com/linguo2625469/workbuddy2api-panel/internal/pool"
	"github.com/linguo2625469/workbuddy2api-panel/internal/scheduler"
	"github.com/linguo2625469/workbuddy2api-panel/internal/upstream"
)

func TestRoutingHotUpdate(t *testing.T) {
	t.Setenv("WB2A_API_KEY", "env-admin")
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"extra":{"custom":123},"api_key":"file-admin","models":{"future":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	p := pool.New("")
	defer p.Close()
	live := livecfg.New(livecfg.Snapshot{APIKey: "env-admin"})
	up, sch := upstream.New(), scheduler.New(scheduler.Config{})
	save := func(raw string) error { _, err := saveConfig([]byte(raw), path, live, p, up, sch); return err }
	if err := save(`{"model_routes":[{"match":"alias","target":"cn:a"}],"models":{"hidden":["b"]}}`); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"custom", "file-admin", "future"} {
		if !bytes.Contains(before, []byte(key)) {
			t.Errorf("missing field: %s", key)
		}
	}
	if strings.Contains(string(before), "env-admin") {
		t.Fatal("environment value persisted")
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, policy := range []*Config{loaded, {APIKey: live.Load().APIKey, Policy: live.Load().Routing}} {
		got := policy.Policy.Resolve("alias", func(string) bool { return false })
		if policy.APIKey != "env-admin" || policy.Policy.Visible("cn:b") || len(got) != 1 || got[0] != "cn:a" {
			t.Fatal("policy was not applied")
		}
	}
	old := live.Load().Routing
	if err := save(`{"models":{"blocked":["no-prefix"]}}`); err == nil {
		t.Fatal("bad prefix accepted")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) || old != live.Load().Routing {
		t.Fatal("failed save modified file or live config")
	}
	if err := save(`{"model_routes":[],"models":{"hidden":[],"blocked":[]}}`); err != nil || !live.Load().Routing.Visible("cn:b") || len(live.Load().Routing.Config().Routes) != 0 {
		t.Fatal("cannot clear rules", err)
	}
}
