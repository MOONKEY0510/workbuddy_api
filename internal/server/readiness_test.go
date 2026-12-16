// TestReadyAndDraining verifies orchestration can distinguish live requests from shutdown.
package server

import (
	"net/http/httptest"
	"testing"
)

func TestReadyAndDraining(t *testing.T) {
	h := NewHandler(Config{Pool: testPoolWith(), APIKey: "local"})
	probe := func(path string, want int) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != want {
			t.Fatalf("%s: got %d want %d", path, w.Code, want)
		}
	}
	probe("/readyz", 200)
	probe("/healthz", 503)
	h.BeginDrain()
	probe("/readyz", 503)
	probe("/healthz", 503)
}
