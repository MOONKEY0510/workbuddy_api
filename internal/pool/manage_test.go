package pool

import (
	"path/filepath"
	"testing"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
)

func TestGroupsAndModelBlocksPersist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	p := New(path)
	a := &auth.Auth{UID: "u1", AccessToken: "at", ExpiresAt: 9999999999}
	p.Add(a)
	p.SetCredits("u1", 100, 0)
	g, err := p.CreateGroup("strong", "note", []string{"blocked-*"})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.SetAccountGroups("u1", []string{g.ID}); err != nil {
		t.Fatal(err)
	}
	if !p.SetPriority("u1", 7) || !p.SetPaused("u1", true) {
		t.Fatal("priority/pause failed")
	}
	if !p.AddBlockedModels("u1", []string{"manually-blocked"}) {
		t.Fatal("blocked models failed")
	}
	p.Flush()
	reloaded := New(path)
	reloaded.Add(a)
	status, ok := reloaded.Status("u1")
	if !ok || !status.Paused || status.Priority != 7 || len(status.Groups) != 1 || len(status.BlockedModels) != 1 {
		t.Fatalf("reloaded status = %+v", status)
	}
	groups := reloaded.Groups()
	if len(groups) != 1 || groups[0].Name != "strong" || groups[0].Accounts != 1 {
		t.Fatalf("reloaded groups = %+v", groups)
	}
	if !reloaded.AccountInGroups("u1", []string{g.ID}) {
		t.Fatal("account group membership lost")
	}
	if scope := reloaded.UIDsOutsideGroups([]string{g.ID}); scope["u1"] {
		t.Fatal("grouped account marked outside group")
	}
	if !reloaded.DeleteGroup(g.ID) {
		t.Fatal("delete group failed")
	}
	if status, _ := reloaded.Status("u1"); len(status.Groups) != 0 {
		t.Fatalf("group membership not removed: %+v", status)
	}
}

func TestModelBlockAndPrioritySelection(t *testing.T) {
	p := New("")
	a := &auth.Auth{UID: "a", AccessToken: "a", ExpiresAt: 9999999999}
	b := &auth.Auth{UID: "b", AccessToken: "b", ExpiresAt: 9999999999}
	p.Add(a)
	p.Add(b)
	p.SetCredits("a", 100, 0)
	p.SetCredits("b", 100, 0)
	p.SetPriority("b", 0)
	p.SetPriority("a", 1)
	if got := p.pick(nil, "glm-5.2", "cn"); got == nil || got.UID != "b" {
		t.Fatalf("priority selection = %+v", got)
	}
	p.AddBlockedModels("b", []string{"glm-*"})
	if got := p.PickExcludingForRealm(nil, "glm-5.2", "cn"); got == nil || got.UID != "a" {
		t.Fatalf("blocked model should fall back to a, got %+v", got)
	}
	p.AddAutoBlockedModel("a", "glm-5.3", "11102")
	if got := p.PickExcludingForRealm(nil, "glm-5.3", "cn"); got != nil {
		t.Fatalf("both accounts blocked should return nil, got %+v", got)
	}
	p.ClearAutoBlockedModel("a", "glm-5.3")
	if got := p.PickExcludingForRealm(nil, "glm-5.3", "cn"); got == nil || got.UID != "a" {
		t.Fatalf("auto block clear failed: %+v", got)
	}
}
