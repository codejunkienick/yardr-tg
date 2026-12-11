package httpapi_test

import (
	"net/http"
	"testing"
)

// The loopback API dispatches the configured [mini] base_path to the Mini
// App and leaves the old prefix to the bearer gate.
func TestMiniBaseDispatch(t *testing.T) {
	b := startWith(t, `read = "✍"`, func(f *fakes) {
		f.miniSettings = "[mini]\nbase_path = '/example'\n"
	})
	get := func(path string) (int, http.Header) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, b.api.URL+path, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode, resp.Header
	}
	if code, hdr := get("/example"); code != http.StatusNotFound || hdr.Get("Content-Security-Policy") == "" {
		t.Fatalf("/example: %d, want the Mini App's 404", code)
	}
	if code, _ := get("/mini"); code != http.StatusForbidden {
		t.Fatalf("/mini: %d, want 403", code)
	}
}
