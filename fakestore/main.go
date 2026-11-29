package main

import (
	"io"
	"log"
	"net/http"
	"os"
	"sync"
)

func main() {
	// Read store ID from environment variable
	storeID := os.Getenv("STORE_ID")
	if storeID == "" {
		log.Fatal("STORE_ID environment variable is not set")
	}

	var mu sync.RWMutex // Mutex to protect concurrent access to the store
	// Initialize an in-memory store to hold the needles
	needles := map[string][]byte{} // key: needle ID, value: needle data

	mux := http.NewServeMux() // dispatch requests to different handlers based on the URL path

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("OK"))
	})

	// Upload a needle to the store PUT /needles/{id}?size=full
	mux.HandleFunc("PUT /needles/{id}", func(w http.ResponseWriter, r *http.Request) {
		// Extract the needle ID and size from the request path and query parameters
		id := r.PathValue("id")
		data, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "Failed to read request body", http.StatusBadRequest)
			return
		}

		mu.Lock()           // Lock the mutex to protect concurrent access to the store
		needles[id] = data // Store the needle data in the in-memory store
		mu.Unlock()         // Unlock the mutex

		log.Printf("Stored needle with key: %s, size: %d bytes", id, len(data)) // Log the stored needle information
		w.WriteHeader(http.StatusCreated)                                        // Return status code 201 Created
	})

	// Read a needle from the store GET /needles/{id}?size=full
	mux.HandleFunc("GET /needles/{id}", func(w http.ResponseWriter, r *http.Request) {
		// Extract the needle ID and size from the request path and query parameters
		id := r.PathValue("id")
		mu.RLock()                   // Lock the mutex for reading
		data, exists := needles[id] // Check if the needle exists in the store
		mu.RUnlock()                 // Unlock the mutex

		if !exists {
			http.Error(w, "Needle not found", http.StatusNotFound) // Return 404 if needle does not exist
			return
		}
		log.Printf("Retrieved needle with key: %s, size: %d bytes", id, len(data)) // Log the retrieved needle information
		w.Header().Set("Content-Type", "image/png")
		w.Write(data)
	})

	mux.HandleFunc("DELETE /needles/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		mu.Lock()
		delete(needles, id) // FAKE: real store appends a tombstone to disk
		mu.Unlock()
		log.Printf("[%s] deleted %s", storeID, id)
		w.WriteHeader(http.StatusNoContent)
	})

	log.Printf("Starting store service with ID: %s", storeID) // Log the store service startup
	log.Fatal(http.ListenAndServe(":8080", mux))              // Start the HTTP server on port 8080
}
