// main.go starts the store server.
package main

import (
	"log"
	"net/http"
	"os"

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

	log.Printf("store listening on %s, volume %s", addr, path)
	log.Fatal(http.ListenAndServe(addr, api.NewServer(st).Handler()))
}
