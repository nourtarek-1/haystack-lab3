// handlers.go
// Package api exposes the photo store over HTTP, for the front end and the directory.
package api

import (
	"io"
	"net/http"
	"strconv"
	"strings"

	"haystack/store/internal/store"
)

// Server wraps the store so the HTTP handlers can use it.
type Server struct {
	st *store.Store
}

// NewServer creates a server around an open store.
func NewServer(st *store.Store) *Server {
	return &Server{st: st}
}

// parseSize turns the ?size= value into the variant byte the store uses.
// thumb is 0 and full is 1, the same as in needle.go.
func parseSize(s string) (uint8, bool) {
	switch s {
	case "thumb":
		return 0, true
	case "full":
		return 1, true
	}
	return 0, false
}

// parseID turns the id in the URL path into a number.
func parseID(s string) (uint64, error) {
	return strconv.ParseUint(s, 10, 64)
}

// handlePut saves one size of a photo: PUT /needles/{id}?size=thumb|full
// The body is the image bytes.
func (sv *Server) handlePut(w http.ResponseWriter, r *http.Request) {
	// PathValue reads the {id} part of the URL.
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		http.Error(w, "id must be a number", http.StatusBadRequest)
		return
	}

	variant, ok := parseSize(r.URL.Query().Get("size"))
	if !ok {
		http.Error(w, "size must be thumb or full", http.StatusBadRequest)
		return
	}

	// Read the body, but refuse anything over 32 MB, so one request can't fill memory.
	r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "could not read body", http.StatusBadRequest)
		return
	}
	if len(data) == 0 {
		http.Error(w, "empty body", http.StatusBadRequest)
		return
	}

	// Save the photo. The cookie isn't used anymore, so it's sent as 0.
	if err := sv.st.Save(id, variant, 0, data); err != nil {
		// The store couldn't write. The proxy can try another replica.
		http.Error(w, "store write failed", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusCreated)
}

// handleGet returns one size of a photo: GET /needles/{id}?size=thumb|full
func (sv *Server) handleGet(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		http.Error(w, "id must be a number", http.StatusBadRequest)
		return
	}

	variant, ok := parseSize(r.URL.Query().Get("size"))
	if !ok {
		http.Error(w, "size must be thumb or full", http.StatusBadRequest)
		return
	}

	data, found, err := sv.st.Get(id, variant)
	if err != nil {
		// The store couldn't read the file. The proxy can try another replica.
		http.Error(w, "store read failed", http.StatusServiceUnavailable)
		return
	}
	if !found {
		// Missing or deleted: the proxy should not try another replica for this.
		http.NotFound(w, r)
		return
	}

	// Work out the image type from the bytes. The spec needs an image/* type.
	// Once resizing stores the format, this should come from that instead.
	ct := http.DetectContentType(data)
	if !strings.HasPrefix(ct, "image/") {
		ct = "image/png"
	}
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(http.StatusOK)
	w.Write(data)
}

// handleDelete removes both sizes of a photo: DELETE /needles/{id}
func (sv *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r.PathValue("id"))
	if err != nil {
		http.Error(w, "id must be a number", http.StatusBadRequest)
		return
	}

	// Delete the thumbnail and the full size separately, since they are stored separately.
	gotThumb, err := sv.st.Delete(id, 0)
	if err != nil {
		http.Error(w, "store delete failed", http.StatusServiceUnavailable)
		return
	}
	gotFull, err := sv.st.Delete(id, 1)
	if err != nil {
		http.Error(w, "store delete failed", http.StatusServiceUnavailable)
		return
	}

	// If neither size existed, there was nothing to delete.
	if !gotThumb && !gotFull {
		http.NotFound(w, r)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleHealth reports that the store is running: GET /healthz
func (sv *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("ok"))
}
