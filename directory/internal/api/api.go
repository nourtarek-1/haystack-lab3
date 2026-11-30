package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"haystack/directory/internal/photos"
)

// replicaSet is where every new photo is stored: the logical store names from
// STORES (comma-separated). The directory records names, not addresses, so a
// store can move to another host without rewriting rows; the frontend maps
// each name to an address.
var replicaSet = replicaSetFromEnv()

func replicaSetFromEnv() []string {
	v := os.Getenv("STORES")
	if v == "" {
		return []string{"store1", "store2"} // single-machine Compose default
	}
	var names []string
	for _, name := range strings.Split(v, ",") {
		if name = strings.TrimSpace(name); name != "" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		log.Fatalf("STORES=%q lists no store names", v)
	}
	return names
}

type API struct {
	repo *photos.Repo
	look *photos.Lookup
	pool *pgxpool.Pool
}

func New(repo *photos.Repo, look *photos.Lookup, pool *pgxpool.Pool) *API {
	return &API{repo: repo, look: look, pool: pool}
}

func (a *API) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /internal/photos/assign", a.assign)
	mux.HandleFunc("POST /internal/photos/{id}/commit", a.commit)
	mux.HandleFunc("GET /internal/photos/{id}", a.lookup)
	mux.HandleFunc("DELETE /internal/photos/{id}", a.remove)
	mux.HandleFunc("GET /healthz", a.healthz)
	mux.HandleFunc("GET /metrics", a.metrics)
	return mux
}

// metrics reports the directory cache's hits and misses in Prometheus text
// format. The names differ from the frontend's photo-cache counters
// (haystack_cache_*), so the two caches can be told apart.
func (a *API) metrics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	fmt.Fprintf(w, "# HELP haystack_directory_cache_hits_total Lookups answered by the directory cache.\n")
	fmt.Fprintf(w, "# TYPE haystack_directory_cache_hits_total counter\n")
	fmt.Fprintf(w, "haystack_directory_cache_hits_total %d\n", a.look.Hits.Load())
	fmt.Fprintf(w, "# HELP haystack_directory_cache_misses_total Lookups that went to PostgreSQL.\n")
	fmt.Fprintf(w, "# TYPE haystack_directory_cache_misses_total counter\n")
	fmt.Fprintf(w, "haystack_directory_cache_misses_total %d\n", a.look.Misses.Load())
}

// assign reserves an ID and picks the stores. The ID stays pending until commit.
func (a *API) assign(w http.ResponseWriter, r *http.Request) {
	id, err := a.repo.ReserveID(r.Context())
	if err != nil {
		log.Printf("assign: %v", err)
		http.Error(w, "assign failed", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":       strconv.FormatInt(id, 10),
		"replicas": replicaSet,
	})
}

type commitRequest struct {
	ReplicaA string `json:"replica_a"`
	ReplicaB string `json:"replica_b"`
}

// commit records the photo once the caller has written both copies.
func (a *API) commit(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	var req commitRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ReplicaA == "" || req.ReplicaB == "" {
		http.Error(w, "need replica_a and replica_b", http.StatusBadRequest)
		return
	}

	err := a.repo.Commit(r.Context(), id, req.ReplicaA, req.ReplicaB)
	switch {
	case errors.Is(err, photos.ErrNotAssigned):
		http.Error(w, "id was never assigned", http.StatusBadRequest)
	case errors.Is(err, photos.ErrAlreadyCommitted):
		http.Error(w, "already committed", http.StatusConflict)
	case err != nil:
		log.Printf("commit %d: %v", id, err)
		http.Error(w, "commit failed", http.StatusInternalServerError)
	default:
		w.WriteHeader(http.StatusCreated)
	}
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
