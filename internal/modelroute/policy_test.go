package modelroute

import (
	"slices"
	"testing"
)

func TestResolveAndVisibility(t *testing.T) {
	p, err := Compile(Config{Routes: []Rule{
		{Match: "client-*", Targets: []string{"cn:*", "global:*", "*"}},
		{Match: "global:test", Target: "cn:other", OverrideCatalog: true},
		{Match: "*", Target: "cn:default"},
	}, Models: Visibility{Hidden: []string{"secret", "global:specific"}, Blocked: []string{"global:blocked*"}}})
	if err != nil {
		t.Fatal(err)
	}
	known := func(id string) bool { return id == "cn:client-existing" || id == "global:test" }
	for id, want := range map[string][]string{
		"client-MixedCase": {"cn:MixedCase", "global:MixedCase"},
		"client-existing":  {"client-existing"}, "global:test": {"cn:other"}, "other": {"cn:default"},
		"cn:other": {"cn:other"}, "client-Blocked1": {"cn:Blocked1"},
		"client-secret": nil, "global:secret": nil, "secret": nil, "cn:secret": nil,
		"global:specific": nil, "cn:specific": {"cn:specific"}, "global:Blocked": nil, "cn:Blocked": {"cn:Blocked"},
	} {
		if got := p.Resolve(id, known); !slices.Equal(got, want) {
			t.Errorf("%s: got %v want %v", id, got, want)
		}
	}
}

func TestCatalogAliases(t *testing.T) {
	p, err := Compile(Config{Routes: []Rule{
		{Match: "alias", Targets: []string{"cn:hidden", "cn:missing", "global:A", "cn:B"}},
		{Match: "unavailable", Target: "cn:hidden"}, {Match: "client-*", Target: "global:A"},
	}, Models: Visibility{Hidden: []string{"hidden"}}})
	if err != nil {
		t.Fatal(err)
	}
	rows := []map[string]any{{"id": "cn:hidden"}, {"id": "global:A", "context_length": 4096}, {"id": "cn:B"}}
	got := p.Catalog(rows)
	if len(got) != 3 || got[2]["id"] != "alias" || got[2]["routed_to"] != "global:A" || got[2]["context_length"] != 4096 || !slices.Equal(got[2]["routed_targets"].([]string), []string{"global:A", "cn:B"}) || rows[1]["id"] != "global:A" {
		t.Fatalf("catalog=%v original=%v", got, rows)
	}
}

func TestRejectBadRules(t *testing.T) {
	for _, r := range []Rule{{Target: "a"}, {Match: "a"}, {Match: "a", Target: "a b"}, {Match: "a", Target: "cn:"}, {Match: "a", Target: "a", Targets: []string{"b"}}, {Match: "*a*", Target: "cn:*"}, {Match: "a", Target: "*"}, {Match: "*", Target: "**"}, {Match: "a", Targets: make([]string, 17)}} {
		if _, err := Compile(Config{Routes: []Rule{r}}); err == nil {
			t.Errorf("accepted %+v", r)
		}
	}
	for _, v := range []Visibility{{Hidden: []string{"test*"}}, {Blocked: []string{"*"}}, {Blocked: []string{"other:test"}}} {
		if _, err := Compile(Config{Models: v}); err == nil {
			t.Errorf("accepted %+v", v)
		}
	}
}
