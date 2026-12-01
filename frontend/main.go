package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"
)

// ---------------------------------------------------------------------------
// Constants & errors
// ---------------------------------------------------------------------------

const (
	listenAddr      = ":8080"
	defaultCacheTTL = 10 * time.Minute
	maxUploadSize   = 10 << 20 // 10 MB
)

var errNotFound = errors.New("photo not found")

// ---------------------------------------------------------------------------
// Prometheus metrics
// ---------------------------------------------------------------------------

var (
	requestsTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "haystack_requests_total",
		Help: "The total number of requests",
	})
	cacheHitsTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "haystack_cache_hits_total",
		Help: "The total number of cache hits",
	})
	cacheMissesTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "haystack_cache_misses_total",
		Help: "The total number of cache misses",
	})
	readLatency = promauto.NewHistogram(prometheus.HistogramOpts{
		Name: "haystack_read_latency_seconds",
		Help: "The latency of read operations in seconds",
		// Cache hits take about a millisecond, so the default buckets (smallest
		// 5 ms) would put almost every read in one bucket and make p50/p99
		// meaningless. These are fine at the low end and still reach the
		// seconds a read takes while the cache is down or a store times out.
		Buckets: []float64{
			.00025, .0005, .001, .002, .003, .005, .0075, .01, .015, .025,
			.05, .1, .25, .5, 1, 2.5, 5,
		},
	})
	writeLatency = promauto.NewHistogram(prometheus.HistogramOpts{
		Name:    "haystack_write_latency_seconds",
		Help:    "The latency of write operations in seconds",
		Buckets: prometheus.DefBuckets,
	})
)

// ---------------------------------------------------------------------------
// HTTP clients (one per call type, each with its own timeout)
// ---------------------------------------------------------------------------

var (
	dirClient    = &http.Client{Timeout: 3 * time.Second}
	storeClient  = &http.Client{Timeout: 500 * time.Millisecond}
	writeClient  = &http.Client{Timeout: 10 * time.Second}
	healthClient = &http.Client{Timeout: 300 * time.Millisecond}
)

// ---------------------------------------------------------------------------
// Configuration
// ---------------------------------------------------------------------------

type config struct {
	cacheAddr string
	cacheTTL  time.Duration
	dirURL    string
	stores    map[string]string // store name (as the directory records it) -> base URL
}

// loadConfig reads all settings from environment variables and exits on error.
func loadConfig() config {
	cfg := config{
		cacheAddr: mustEnv("CACHE_ADDR"),
		cacheTTL:  defaultCacheTTL,
		dirURL:    mustEnv("DIRECTORY_URL"),
		stores:    parseStores(mustEnv("STORES")),
	}

	if v := os.Getenv("CACHE_TTL"); v != "" {
		d, err := time.ParseDuration(v) // accepts "10m", "30s", "1h"
		if err != nil {
			log.Fatalf("invalid CACHE_TTL %q: %v", v, err)
		}
		cfg.cacheTTL = d
	}
	return cfg
}

// parseStores reads STORES, a comma-separated list of name=url pairs, e.g.
// "store1=http://store1:8080,store2=http://192.168.1.20:8080".
// The names must match the ones the directory hands out.
func parseStores(v string) map[string]string {
	m := map[string]string{}
	for _, pair := range strings.Split(v, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		name, url, ok := strings.Cut(pair, "=")
		if !ok || name == "" || url == "" {
			log.Fatalf("bad STORES entry %q, want name=url", pair)
		}
		m[name] = strings.TrimRight(url, "/")
	}
	if len(m) == 0 {
		log.Fatal("STORES lists no stores")
	}
	return m
}

func mustEnv(key string) string {
	v := os.Getenv(key)
	if v == "" {
		log.Fatalf("%s environment variable is not set", key)
	}
	return v
}

// ---------------------------------------------------------------------------
// Server & routes
// ---------------------------------------------------------------------------

type server struct {
	cfg config
	rdb *redis.Client
}

func newServer(cfg config) *server {
	rdb := redis.NewClient(&redis.Options{
		Addr:         cfg.cacheAddr,
		DialTimeout:  200 * time.Millisecond,
		ReadTimeout:  200 * time.Millisecond,
		WriteTimeout: 200 * time.Millisecond,
		MaxRetries:   -1, // fail fast on connection errors, no retries
	})
	return &server{cfg: cfg, rdb: rdb}
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.Handle("GET /metrics", promhttp.Handler())
	mux.HandleFunc("GET /photos", s.handleGetPage)
	mux.HandleFunc("GET /photos/{id}", s.handleGetPhoto)
	mux.HandleFunc("POST /photos", s.handleUploadPhoto)
	mux.HandleFunc("DELETE /photos/{id}", s.handleDeletePhoto)
	return withCORS(mux)
}

// withCORS lets the web page (web/index.html, opened from a file or another
// origin) call the API. Browsers send an OPTIONS "preflight" before a POST with
// Content-Type image/png or a DELETE; it is answered here, before the mux would
// reject it with 405.
func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func main() {
	srv := newServer(loadConfig())

	log.Printf("Starting server on %s", listenAddr)
	log.Fatal(http.ListenAndServe(listenAddr, srv.routes())) // blocks forever
}

// ---------------------------------------------------------------------------
// Handlers
// ---------------------------------------------------------------------------

// handleHealthz reports healthy only if the directory and at least one store respond.
func (s *server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if !isHealthy(r.Context(), s.cfg.dirURL) {
		http.Error(w, "directory unreachable", http.StatusServiceUnavailable)
		return
	}
	if !anyStoreHealthy(r.Context(), s.cfg.stores) {
		http.Error(w, "no store reachable", http.StatusServiceUnavailable)
		return
	}
	w.Write([]byte("ok"))
}

// maxPageIDs caps how many photos one page request may ask about.
const maxPageIDs = 100

// pagePhoto is one photo on a page: its id and the URLs the client fetches it from.
type pagePhoto struct {
	ID    string `json:"id"`
	Full  string `json:"full"`
	Thumb string `json:"thumb"`
}

// handleGetPage is step 1 of the lab's request path: the client asks for a
// page of photos (GET /photos?ids=1,2,3), the web server consults the
// directory for each one and returns a URL for every photo that exists.
// Unknown or deleted ids are listed under "missing". The client then fetches
// each photo from those URLs (step 2), which go through the cache.
func (s *server) handleGetPage(w http.ResponseWriter, r *http.Request) {
	var ids []string
	seen := map[string]bool{}
	for _, id := range strings.Split(r.URL.Query().Get("ids"), ",") {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) > maxPageIDs {
		http.Error(w, fmt.Sprintf("at most %d ids per page", maxPageIDs), http.StatusBadRequest)
		return
	}

	page := struct {
		Photos  []pagePhoto `json:"photos"`
		Missing []string    `json:"missing"`
	}{Photos: []pagePhoto{}, Missing: []string{}}

	for _, id := range ids {
		replicas, err := lookupReplicas(r, s.cfg.dirURL, id)
		if errors.Is(err, errNotFound) {
			page.Missing = append(page.Missing, id)
			continue
		}
		if err != nil {
			http.Error(w, "directory unavailable", http.StatusServiceUnavailable)
			return
		}
		// Like the paper's URLs, these carry the photo's location, so a cache
		// miss reads from these stores without asking the directory again.
		u := "/photos/" + url.PathEscape(id) + "?stores=" + url.QueryEscape(strings.Join(replicas, ","))
		page.Photos = append(page.Photos, pagePhoto{ID: id, Full: u + "&size=full", Thumb: u + "&size=thumb"})
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(page)
}

// handleGetPhoto serves a photo from the cache, falling back to the directory + stores.
func (s *server) handleGetPhoto(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	requestsTotal.Inc()
	defer func() { readLatency.Observe(time.Since(start).Seconds()) }()

	id := r.PathValue("id")
	size := r.URL.Query().Get("size")
	if size == "" {
		size = "full"
	}
	if size != "full" && size != "thumb" {
		http.Error(w, "Invalid size parameter", http.StatusBadRequest)
		return
	}

	key := cacheKey(id, size)

	// Cache HIT
	cached, err := s.rdb.Get(r.Context(), key).Bytes()
	if err == nil {
		cacheHitsTotal.Inc()
		log.Printf("Cache hit for key: %s", key)
		writePhoto(w, cached)
		return
	}

	// Cache MISS
	cacheMissesTotal.Inc()
	if errors.Is(err, redis.Nil) {
		log.Printf("Cache miss for key: %s", key)
	} else {
		log.Printf("Error retrieving from cache: %v", err)
	}

	stores, err := s.replicasFor(r, id)
	if errors.Is(err, errNotFound) {
		http.NotFound(w, r)
		return
	}
	if errors.Is(err, errBadStores) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, "directory unavailable", http.StatusServiceUnavailable)
		return
	}

	data, err := fetchFromStores(r, stores, id, size)
	if errors.Is(err, errNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "stores unavailable", http.StatusServiceUnavailable)
		return
	}

	// Fill the cache for next time; ignore errors (cache may be down).
	if err := s.rdb.Set(r.Context(), key, data, s.cfg.cacheTTL).Err(); err != nil {
		log.Printf("cache set failed (ignored): %v", err)
	}

	writePhoto(w, data)
}

var errBadStores = errors.New("?stores= names no known store")

// replicasFor returns the base URLs of the stores holding a photo. A URL from
// the page endpoint names them in ?stores=, so the directory is not asked
// again; a bare /photos/{id} falls back to asking the directory. Only names
// listed in STORES are used, so a client cannot point reads at other hosts.
func (s *server) replicasFor(r *http.Request, id string) ([]string, error) {
	if v := r.URL.Query().Get("stores"); v != "" {
		urls := s.storeURLs(strings.Split(v, ","))
		if len(urls) == 0 {
			return nil, errBadStores
		}
		return urls, nil
	}
	replicas, err := lookupReplicas(r, s.cfg.dirURL, id)
	if err != nil {
		return nil, err
	}
	return s.storeURLs(replicas), nil
}

// handleUploadPhoto registers a new photo with the directory and writes it to every store.
func (s *server) handleUploadPhoto(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	requestsTotal.Inc()
	defer func() { writeLatency.Observe(time.Since(start).Seconds()) }()

	r.Body = http.MaxBytesReader(w, r.Body, maxUploadSize)
	data, err := io.ReadAll(r.Body)
	if err != nil || len(data) == 0 {
		http.Error(w, "Failed to read request body or empty body", http.StatusBadRequest)
		return
	}

	// Make the WebP thumbnail and full size once, before reserving an id.
	v, err := makeVariants(data)
	if errors.Is(err, errNotImage) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err != nil {
		log.Printf("resize failed: %v", err)
		http.Error(w, "could not process image", http.StatusInternalServerError)
		return
	}

	a, err := assignInDirectory(r, s.cfg.dirURL)
	if err != nil {
		log.Printf("assign failed: %v", err)
		http.Error(w, "directory unavailable", http.StatusServiceUnavailable)
		return
	}

	// Paper: the web server writes to every physical volume; all must succeed.
	// written holds every store that may have bytes for this id, including one
	// that failed after accepting the thumbnail, so a failure can roll them back.
	var written []string
	for _, name := range a.Replicas {
		url, ok := s.cfg.stores[name]
		if !ok {
			log.Printf("directory assigned store %q, which is not in STORES", name)
			s.rollbackUpload(r, a.ID, written)
			http.Error(w, "store write failed", http.StatusServiceUnavailable)
			return
		}
		written = append(written, url)
		if err := writeToStore(r, url, a.ID, v); err != nil {
			log.Printf("write to %s failed: %v", name, err)
			s.rollbackUpload(r, a.ID, written)
			http.Error(w, "store write failed", http.StatusServiceUnavailable)
			return // not committed, so no reference to missing bytes
		}
	}

	if err := commitInDirectory(r, s.cfg.dirURL, a); err != nil {
		log.Printf("commit %s failed: %v", a.ID, err)
		s.rollbackUpload(r, a.ID, written)
		http.Error(w, "directory commit failed", http.StatusServiceUnavailable)
		return
	}
	id := a.ID
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(map[string]string{"id": id})
}

// rollbackUpload is a best-effort cleanup after a failed upload: it tombstones
// the id on every store that may already hold its needles, so compaction can
// reclaim the space. Errors are only logged; the directory never committed the
// id, so leftover bytes are never served. It runs on a detached context so a
// client that has already disconnected doesn't cancel the cleanup.
func (s *server) rollbackUpload(r *http.Request, id string, stores []string) {
	if len(stores) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
	defer cancel()
	rr := r.WithContext(ctx)
	for _, store := range stores {
		if err := deleteFromStore(rr, store, id); err != nil {
			log.Printf("rollback of %s on %s failed (ignored): %v", id, store, err)
		}
	}
}

// handleDeletePhoto marks the photo deleted in the directory, removes it from
// the stores and evicts it from the cache.
func (s *server) handleDeletePhoto(w http.ResponseWriter, r *http.Request) {
	requestsTotal.Inc()
	id := r.PathValue("id")

	// Look up replicas before deleting, so we know which stores to tombstone.
	replicas, _ := lookupReplicas(r, s.cfg.dirURL, id)

	if err := deleteInDirectory(r, s.cfg.dirURL, id); err != nil {
		if errors.Is(err, errNotFound) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, "directory unavailable", http.StatusServiceUnavailable)
		return
	}

	// Evict both sizes from the cache.
	for _, size := range []string{"full", "thumb"} {
		if err := s.rdb.Del(r.Context(), cacheKey(id, size)).Err(); err != nil {
			log.Printf("Failed to evict from cache: %v", err)
		}
	}

	for _, store := range s.storeURLs(replicas) {
		if err := deleteFromStore(r, store, id); err != nil {
			log.Printf("tombstone on %s failed (ignored): %v", store, err)
		}
	}

	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------------------
// Small helpers
// ---------------------------------------------------------------------------

func cacheKey(id, size string) string { return "photo:" + id + ":" + size }

func writePhoto(w http.ResponseWriter, data []byte) {
	w.Header().Set("Content-Type", http.DetectContentType(data))
	w.Write(data)
}

// storeURLs turns store names from the directory ("store1") into base URLs
// using STORES. An unknown name is logged and skipped, so reads still try the
// other replicas.
func (s *server) storeURLs(names []string) []string {
	urls := make([]string, 0, len(names))
	for _, name := range names {
		if url, ok := s.cfg.stores[name]; ok {
			urls = append(urls, url)
		} else {
			log.Printf("store %q is not in STORES, skipping it", name)
		}
	}
	return urls
}

// isHealthy reports whether baseURL/healthz answers 200 OK.
func isHealthy(ctx context.Context, baseURL string) bool {
	req, err := http.NewRequestWithContext(ctx, "GET", baseURL+"/healthz", nil)
	if err != nil {
		return false
	}
	resp, err := healthClient.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func anyStoreHealthy(ctx context.Context, stores map[string]string) bool {
	for _, s := range stores {
		if isHealthy(ctx, s) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Directory client
// ---------------------------------------------------------------------------

// lookupReplicas asks the directory where a photo lives and returns the store names.
func lookupReplicas(r *http.Request, dir, id string) ([]string, error) {
	req, _ := http.NewRequestWithContext(r.Context(), "GET", dir+"/internal/photos/"+id, nil)
	resp, err := dirClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound { // unknown or deleted
		return nil, errNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("directory returned %d", resp.StatusCode)
	}

	var loc struct {
		ReplicaA string `json:"replica_a"`
		ReplicaB string `json:"replica_b"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&loc); err != nil {
		return nil, err
	}
	return []string{loc.ReplicaA, loc.ReplicaB}, nil
}

// assignment is the directory's answer to "where should this photo go?"
type assignment struct {
	ID       string   `json:"id"`
	Replicas []string `json:"replicas"` // store names, e.g. ["store1","store2"]
}

// assignInDirectory asks the directory for a new id and the stores to write to
// (the paper's "request a write-enabled logical volume").
func assignInDirectory(r *http.Request, dir string) (assignment, error) {
	var a assignment
	req, _ := http.NewRequestWithContext(r.Context(), "POST", dir+"/internal/photos/assign", nil)
	resp, err := dirClient.Do(req)
	if err != nil {
		return a, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return a, fmt.Errorf("directory assign returned %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(&a); err != nil {
		return a, err
	}
	if len(a.Replicas) == 0 {
		return a, errors.New("directory assigned no replicas")
	}
	return a, nil
}

// commitInDirectory records the photo once every replica has its bytes.
// Until this succeeds, reads for this id return 404.
func commitInDirectory(r *http.Request, dir string, a assignment) error {
	body, _ := json.Marshal(map[string]string{
		"replica_a": a.Replicas[0],
		"replica_b": a.Replicas[len(a.Replicas)-1],
	})
	req, _ := http.NewRequestWithContext(r.Context(), "POST",
		dir+"/internal/photos/"+a.ID+"/commit", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := dirClient.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("directory commit returned %d", resp.StatusCode)
	}
	return nil
}

// deleteInDirectory marks the photo deleted. 404 means it never existed.
func deleteInDirectory(r *http.Request, dir, id string) error {
	req, _ := http.NewRequestWithContext(r.Context(), "DELETE", dir+"/internal/photos/"+id, nil)
	resp, err := writeClient.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK, http.StatusNoContent:
		return nil
	case http.StatusNotFound:
		return errNotFound
	default:
		return fmt.Errorf("directory returned %d", resp.StatusCode)
	}
}

// ---------------------------------------------------------------------------
// Store client
// ---------------------------------------------------------------------------

// fetchFromStores tries each store in order and returns the bytes from the
// first store that has the photo. If a store is down or slow, it moves on.
func fetchFromStores(r *http.Request, stores []string, id, size string) ([]byte, error) {
	allNotFound := false
	for _, store := range stores {
		url := fmt.Sprintf("%s/needles/%s?size=%s", store, id, size)
		req, _ := http.NewRequestWithContext(r.Context(), "GET", url, nil)

		resp, err := storeClient.Do(req)
		if err != nil { // store dead, unreachable or timed out
			log.Printf("store %s failed: %v, trying next", store, err)
			continue
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()

		if resp.StatusCode == http.StatusOK && err == nil {
			return body, nil
		}
		if resp.StatusCode == http.StatusNotFound {
			allNotFound = true
		}
	}
	if allNotFound {
		return nil, errNotFound
	}
	return nil, errors.New("no store available")
}

// writeToStore sends both sizes of the photo to one store.
func writeToStore(r *http.Request, store, id string, v variants) error {
	if err := writeSize(r, store, id, "thumb", v.thumb); err != nil {
		return err
	}
	return writeSize(r, store, id, "full", v.full)
}

// writeSize sends one size of the photo to one store.
// The store keeps each size as its own needle: PUT /needles/{id}?size=thumb|full
func writeSize(r *http.Request, store, id, size string, data []byte) error {
	url := fmt.Sprintf("%s/needles/%s?size=%s", store, id, size)
	req, err := http.NewRequestWithContext(r.Context(), "PUT", url, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "image/webp")

	resp, err := writeClient.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()

	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("store %s returned %d", store, resp.StatusCode)
	}
	return nil
}

// deleteFromStore tombstones the photo on one store. 404 counts as success.
func deleteFromStore(r *http.Request, store, id string) error {
	url := fmt.Sprintf("%s/needles/%s", store, id)
	req, err := http.NewRequestWithContext(r.Context(), "DELETE", url, nil)
	if err != nil {
		return err
	}

	resp, err := writeClient.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK, http.StatusNoContent, http.StatusNotFound:
		return nil
	default:
		return fmt.Errorf("store %s returned %d", store, resp.StatusCode)
	}
}
