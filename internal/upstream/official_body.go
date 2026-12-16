package upstream

import (
	"bytes"
	"encoding/json"

	"github.com/linguo2625469/workbuddy2api-panel/internal/session"
)

const defaultCacheRetention = "long"

type OfficialBodyOpts struct {
	CliVersion     string
	CacheRetention string
	HarnessStep    *session.HarnessStep
}

type harnessPrevious struct {
	ConversationMessageID string `json:"conversationMessageId"`
}
type harnessAgent struct {
	Depth int `json:"depth"`
}
type harnessMetadataPayload struct {
	SchemaVersion  int              `json:"schemaVersion"`
	HarnessVersion string           `json:"harnessVersion"`
	StepIndex      int              `json:"stepIndex"`
	Previous       *harnessPrevious `json:"previous,omitempty"`
	Agent          harnessAgent     `json:"agent"`
}

func InjectOfficialBodyFields(body []byte) []byte {
	return InjectOfficialBodyFieldsWithOpts(body, OfficialBodyOpts{})
}

// InjectOfficialBodyFieldsWithOpts only fills fields absent from the caller request.
func InjectOfficialBodyFieldsWithOpts(body []byte, opts OfficialBodyOpts) []byte {
	if len(body) == 0 {
		return body
	}
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil || obj == nil {
		return body
	}
	changed := false
	if _, exists := obj["cache_retention"]; !exists {
		retention := opts.CacheRetention
		if retention == "" {
			retention = defaultCacheRetention
		}
		if retention != "off" {
			obj["cache_retention"] = retention
			changed = true
		}
	}
	if _, ok := obj["reasoning_summary"]; !ok && hasReasoningEffort(obj) {
		obj["reasoning_summary"] = "auto"
		changed = true
	}
	if msgs, ok := obj["messages"].([]any); ok {
		extra, _ := obj["extra_vars"].(map[string]any)
		extraChanged := false
		if extra == nil || extra["harnessMetadata"] == nil {
			v := opts.CliVersion
			if v == "" {
				v = defaultCliVersionCN
			}
			var step session.HarnessStep
			if opts.HarnessStep != nil {
				step = *opts.HarnessStep
			}
			meta := harnessMetadataPayload{SchemaVersion: 1, HarnessVersion: v, StepIndex: step.Index, Agent: harnessAgent{Depth: 0}}
			if step.Index > 0 && step.PreviousMessageID != "" {
				meta.Previous = &harnessPrevious{ConversationMessageID: step.PreviousMessageID}
			}
			if raw, err := json.Marshal(meta); err == nil {
				if extra == nil {
					extra = map[string]any{}
				}
				extra["harnessMetadata"] = string(raw)
				extraChanged = true
			}
		}
		if extra == nil || extra["initiator"] == nil {
			if trailingMessageIsUser(msgs) {
				if extra == nil {
					extra = map[string]any{}
				}
				extra["initiator"] = "user"
				extraChanged = true
			}
		}
		if extraChanged {
			obj["extra_vars"] = extra
			changed = true
		}
	}
	if !changed {
		return body
	}
	out, err := marshalJSONNoEscape(obj)
	if err != nil {
		return body
	}
	return out
}

func trailingMessageIsUser(msgs []any) bool {
	if len(msgs) == 0 {
		return false
	}
	m, ok := msgs[len(msgs)-1].(map[string]any)
	if !ok {
		return false
	}
	role, _ := m["role"].(string)
	return role == "user"
}
func marshalJSONNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}
func hasReasoningEffort(obj map[string]any) bool {
	if _, ok := obj["reasoning_effort"].(string); ok {
		return true
	}
	r, _ := obj["reasoning"].(map[string]any)
	_, ok := r["effort"].(string)
	return ok
}
