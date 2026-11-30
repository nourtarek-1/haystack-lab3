// main.go starts the store server.
package main

import (
	"log"
	"net/http"
	"os"
	"time"

	"haystack/store/internal/api"
	"haystack/store/internal/store"
)

func main() {
	// The volume file path and the listen address come from the environment,
	// so Docker can set them. These defaults are for local runs.
	path := os.Getenv("VOLUME_PATH")
	if path == "" {
		path = "data/vol_1.dat"
	}
	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = ":8080"
	}

	// Open the store. This also rebuilds the index from the file.
	st, err := store.New(path)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	defer st.Close()

	// Optional background compaction, for example COMPACT_EVERY=10m.
	// Unset means compaction only runs when POST /internal/compact is called.
	if v := os.Getenv("COMPACT_EVERY"); v != "" {
		every, err := time.ParseDuration(v)
		if err != nil {
			log.Fatalf("invalid COMPACT_EVERY %q: %v", v, err)
		}
		go func() {
			ticker := time.NewTicker(every)
			defer ticker.Stop()
			for range ticker.C {
				if err := st.Compact(path + ".compact"); err != nil {
					log.Printf("background compaction skipped: %v", err)
					continue
				}
				log.Printf("background compaction finished")
			}
		}()
	}

	log.Printf("store listening on %s, volume %s", addr, path)
	log.Fatal(http.ListenAndServe(addr, api.NewServer(st).Handler()))
}
