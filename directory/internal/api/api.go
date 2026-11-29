package api

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5/pgxpool"

	"haystack/directory/internal/photos"
)

const maxUpload = 32 << 20 // 32 MB

type API struct {
	up   *photos.Uploader
	look *photos.Lookup
	pool *pgxpool.Pool
}

func New(up *photos.Uploader, look *photos.Lookup, pool *pgxpool.Pool) *API {
	return &API{up: up, look: look, pool: pool}
}

func (a *API) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /internal/photos", a.upload)
	mux.HandleFunc("GET /internal/photos/{id}", a.lookup)
	mux.HandleFunc("DELETE /internal/photos/{id}", a.remove)
	mux.HandleFunc("GET /healthz", a.healthz)
	return mux
}

func (a *API) upload(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxUpload))
	if err != nil {
		http.Error(w, "read body: "+err.Error(), http.StatusBadRequest)
		return
	}
	id, err := a.up.Upload(r.Context(), data)
	if err != nil {
		log.Printf("upload: %v", err)
		http.Error(w, "upload failed", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": strconv.FormatInt(id, 10)})
}

func (a *API) lookup(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	loc, err := a.look.Get(r.Context(), id)
	if errors.Is(err, photos.ErrNotFound) || (err == nil && loc.Deleted) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		log.Printf("lookup %d: %v", id, err)
		http.Error(w, "lookup failed", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, loc)
}

func (a *API) remove(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	err := a.look.Delete(r.Context(), id)
	if errors.Is(err, photos.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		log.Printf("delete %d: %v", id, err)
		http.Error(w, "delete failed", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) healthz(w http.ResponseWriter, r *http.Request) {
	if err := a.pool.Ping(r.Context()); err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("ok"))
}

func parseID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return 0, false
	}
	return id, true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
