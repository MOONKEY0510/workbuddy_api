package server

import (
	"testing"

	"github.com/linguo2625469/workbuddy2api-panel/internal/upstream"
)

func TestModelCapabilityCompatibilityFields(t *testing.T) {
	entry := applyModelInfoFields(map[string]any{}, upstream.ModelInfo{
		SupportsImages: true,
	})
	modalities, ok := entry["modalities"].(map[string][]string)
	if !ok || len(modalities["input"]) != 2 || modalities["input"][1] != "image" {
		t.Fatalf("modalities=%v", entry["modalities"])
	}
	levels := compatibleReasoningLevels([]string{"off", "low", "high", "none"})
	if len(levels) != 2 || levels[0] != "low" || levels[1] != "high" {
		t.Fatalf("levels=%v", levels)
	}
}
