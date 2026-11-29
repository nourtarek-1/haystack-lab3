// fakedirectory is an in-memory stand-in for the real directory (Member 2)
// so the frontend can be tested end to end. It speaks the paper-style API:
//
//	POST   /internal/photos/assign       -> 201 {"id":"1","replicas":["store1","store2"]}
//	POST   /internal/photos/{id}/commit  body {"replica_a":"store1","replica_b":"store2"} -> 201
//	GET    /internal/photos/{id}         -> 200 {"id","replica_a","replica_b","deleted"}, 404 if unknown/uncommitted/deleted
//	DELETE /internal/photos/{id}         -> 204, 404 if unknown
//	GET    /healthz                      -> 200
//
// State lives only in memory, so a restart forgets every photo.
package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
)

type location struct {
	ID       int64  `json:"id"`
	ReplicaA string `json:"replica_a"`
	ReplicaB string `json:"replica_b"`
	Deleted  bool   `json:"deleted"`
}

type directory struct {
	mu     sync.Mutex
	nextID int64
	stores []string
	photos map[int64]*location // only committed photos
}

func main() {
	stores := strings.Split(os.Getenv("STORES"), ",")
	if len(stores) < 2 || stores[0] == "" {
		log.Fatal("STORES must list at least two store names, e.g. store1,store2")
	}
	d := &directory{stores: stores, photos: map[int64]*location{}}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("POST /internal/photos/assign", d.assign)
	mux.HandleFunc("POST /internal/photos/{id}/commit", d.commit)
	mux.HandleFunc("GET /internal/photos/{id}", d.lookup)
	mux.HandleFunc("DELETE /internal/photos/{id}", d.remove)

	log.Printf("fake directory listening on :8081, stores=%v", stores)
	log.Fatal(http.ListenAndServe(":8081", mux))
}

// assign hands out the next id and the replicas to write to. Nothing is
// recorded yet, so reads return 404 until commit.
func (d *directory) assign(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	d.nextID++
	id := d.nextID
	d.mu.Unlock()

	writeJSON(w, http.StatusCreated, map[string]any{
		"id":       strconv.FormatInt(id, 10),
		"replicas": []string{d.stores[0], d.stores[1]},
	})
}

// commit records the photo once the frontend has written every replica.
func (d *directory) commit(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	var body struct {
		ReplicaA string `json:"replica_a"`
		ReplicaB string `json:"replica_b"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ReplicaA == "" || body.ReplicaB == "" {
		http.Error(w, "need replica_a and replica_b", http.StatusBadRequest)
		return
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if id <= 0 || id > d.nextID {
		http.Error(w, "id was never assigned", http.StatusBadRequest)
		return
	}
	d.photos[id] = &location{ID: id, ReplicaA: body.ReplicaA, ReplicaB: body.ReplicaB}
	w.WriteHeader(http.StatusCreated)
}

func (d *directory) lookup(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	d.mu.Lock()
	loc, found := d.photos[id]
	var copy location
	if found {
		copy = *loc
	}
	d.mu.Unlock()

	if !found || copy.Deleted {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, copy)
}

// remove sets the deleted flag. The record stays, like the real directory.
func (d *directory) remove(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	d.mu.Lock()
	loc, found := d.photos[id]
	if found {
		loc.Deleted = true
	}
	d.mu.Unlock()

	if !found {
		http.NotFound(w, r)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// parseID accepts only numeric ids; anything else is an unknown photo.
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
