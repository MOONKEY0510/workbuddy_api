package upstream

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/linguo2625469/workbuddy2api-panel/internal/session"
)

func TestOfficialBodyAddsFieldsWithoutOverwritingCaller(t *testing.T) {
	body := []byte(`{"model":"glm-5.2","messages":[{"role":"system","content":"s"},{"role":"user","content":"hi"}],"extra_vars":{"keep":1},"cache_retention":"short","reasoning_effort":"high"}`)
	out := InjectOfficialBodyFieldsWithOpts(body, OfficialBodyOpts{
		CliVersion: "2.185.0", CacheRetention: "long",
		HarnessStep: &session.HarnessStep{Index: 2, PreviousMessageID: "prev"},
	})
	var got map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if got["cache_retention"] != "short" {
		t.Fatalf("caller cache_retention overwritten: %v", got["cache_retention"])
	}
	if got["reasoning_summary"] != "auto" {
		t.Fatalf("reasoning_summary=%v", got["reasoning_summary"])
	}
	extra := got["extra_vars"].(map[string]any)
	if extra["initiator"] != "user" || extra["keep"] != float64(1) {
		t.Fatalf("extra_vars=%v", extra)
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(extra["harnessMetadata"].(string)), &meta); err != nil {
		t.Fatal(err)
	}
	if meta["stepIndex"] != float64(2) || meta["harnessVersion"] != "2.185.0" {
		t.Fatalf("harnessMetadata=%v", meta)
	}
	prev, _ := meta["previous"].(map[string]any)
	if prev["conversationMessageId"] != "prev" {
		t.Fatalf("previous=%v", prev)
	}
}

func TestOfficialBodyCacheOffOmitsDefault(t *testing.T) {
	out := string(InjectOfficialBodyFieldsWithOpts([]byte(`{"messages":[{"role":"tool","content":"x"}]}`), OfficialBodyOpts{CacheRetention: "off"}))
	if strings.Contains(out, "cache_retention") || strings.Contains(out, "initiator") {
		t.Fatalf("unexpected default fields: %s", out)
	}
}

func TestOfficialBodyPreservesExplicitHarnessAndInitiator(t *testing.T) {
	body := []byte(`{"messages":[{"role":"user","content":"x"}],"extra_vars":{"harnessMetadata":"caller","initiator":"system"}}`)
	out := string(InjectOfficialBodyFields(body))
	if !strings.Contains(out, `"harnessMetadata":"caller"`) || !strings.Contains(out, `"initiator":"system"`) {
		t.Fatalf("explicit fields changed: %s", out)
	}
}
