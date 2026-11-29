// handlers_test.go
package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"haystack/store/internal/store"
)

// The full flow: save, read, check a missing size, delete, then read again.
func TestHTTPRoundTrip(t *testing.T) {
	st, err := store.New(filepath.Join(t.TempDir(), "vol.dat"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer st.Close()
	h := NewServer(st).Handler()

	// do sends one request through the router and returns what came back.
	do := func(method, url string, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, url, bytes.NewReader(body))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	data := []byte("fake thumb bytes")

	if rec := do("PUT", "/needles/5001?size=thumb", data); rec.Code != http.StatusCreated {
		t.Fatalf("PUT: got %d", rec.Code)
	}

	rec := do("GET", "/needles/5001?size=thumb", nil)
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), data) {
		t.Fatalf("GET thumb: got %d, body %q", rec.Code, rec.Body.Bytes())
	}

	// The full size was never saved, so it should be 404.
	if rec := do("GET", "/needles/5001?size=full", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("GET full before save: got %d, want 404", rec.Code)
	}

	// A bad ID is rejected with 400.
	if rec := do("GET", "/needles/abc?size=thumb", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("GET bad id: got %d, want 400", rec.Code)
	}

	if rec := do("DELETE", "/needles/5001", nil); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE: got %d", rec.Code)
	}
	if rec := do("GET", "/needles/5001?size=thumb", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("GET after delete: got %d, want 404", rec.Code)
	}

	if rec := do("GET", "/healthz", nil); rec.Code != http.StatusOK {
		t.Fatalf("healthz: got %d", rec.Code)
	}
}
