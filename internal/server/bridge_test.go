package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
	"github.com/linguo2625469/workbuddy2api-panel/internal/upstream"
)

func TestCodexCustomApplyPatchToolRoundTrip(t *testing.T) {
	var outbound map[string]any
	up := &upstream.Client{
		HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			body, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(body, &outbound)
			sse := `data: {"id":"chatcmpl-1","object":"chat.completion.chunk","model":"glm-5.2","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_patch","type":"function","function":{"name":"apply_patch","arguments":"{\"input\":\"*** Begin Patch\\n*** Add File: a.txt\\n+hello\\n*** End Patch\"}"}}]}}]}

data: {"id":"chatcmpl-1","object":"chat.completion.chunk","model":"glm-5.2","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":3,"completion_tokens":5,"total_tokens":8}}

data: [DONE]

`
			return &http.Response{
				StatusCode: 200,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(sse)),
			}, nil
		})},
		ChatBaseCN:    "https://fake.example",
		BillingBaseCN: "https://fake.example",
	}
	p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999})
	h := NewHandler(Config{Pool: p, Upstream: up})
	reqBody := `{"model":"glm-5.2","stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"修改文件"}]}],"tools":[{"type":"custom","name":"apply_patch","description":"freeform patch","format":{"type":"grammar","syntax":"lark","definition":"start: patch"}}]}`
	req := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(reqBody))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body)
	}
	tools, _ := outbound["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("translated tools=%v", outbound["tools"])
	}
	fn, _ := tools[0].(map[string]any)["function"].(map[string]any)
	if fn["name"] != "apply_patch" {
		t.Fatalf("translated function=%v", fn)
	}
	params, _ := fn["parameters"].(map[string]any)
	props, _ := params["properties"].(map[string]any)
	if props["input"] == nil {
		t.Fatalf("custom tool was not converted to input parameter: %v", params)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"response.output_item.added",
		`"type":"custom_tool_call"`,
		"response.custom_tool_call_input.delta",
		"response.custom_tool_call_input.done",
		"*** Begin Patch",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("response missing %q:\n%s", want, body)
		}
	}
}

func TestBridgeRejectsEmptyInput(t *testing.T) {
	p := testPoolWith(&auth.Auth{UID: "u1", AccessToken: "at1", ExpiresAt: 9999999999})
	h := NewHandler(Config{Pool: p, Upstream: captureUpstream(t, nil, sseOK)})
	for _, path := range []string{"/v1/messages", "/v1/responses"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", path, strings.NewReader(`{"model":"glm-5.2"}`)))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s code=%d body=%s", path, rec.Code, rec.Body)
		}
	}
}
