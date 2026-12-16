package panel

import (
	"crypto/rand"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestLoginRequestHasDesktopTraceAndRealmIdentity(t *testing.T) {
	var trace [32]byte
	_, _ = rand.Read(trace[:])
	for _, realm := range []string{"cn", "global"} {
		ep, _, _, _ := loginEndpoints(realm)
		req, err := loginRequestWithTrace(http.MethodPost, ep, realm, trace)
		if err != nil {
			t.Fatal(err)
		}
		if got := req.Header.Get("User-Agent"); !strings.Contains(got, "CLI/2.") {
			t.Errorf("%s UA=%q", realm, got)
		}
		if got := req.Header.Get("X-Product"); got != "SaaS" {
			t.Errorf("%s X-Product=%q", realm, got)
		}
		if got := req.Header.Get("traceparent"); !strings.HasPrefix(got, "00-"+strings.TrimSpace(strings.ReplaceAll(req.Header.Get("X-B3-TraceId"), "-", ""))+"-") {
			t.Errorf("%s traceparent=%q", realm, got)
		}
		if realm == "global" && req.Header.Get("X-Client-Product") != "workbuddy-ai" {
			t.Errorf("global product=%q", req.Header.Get("X-Client-Product"))
		}
	}
	if got := url.PathEscape("MacBook Pro"); got != "MacBook%20Pro" {
		t.Errorf("device name encoding=%q", got)
	}
}
