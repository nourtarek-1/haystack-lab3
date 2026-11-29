// routes.go
package api

import "net/http"

// Handler connects each URL and method to its handler.
// The "PUT /needles/{id}" form means: only this method, only this path shape.
// The whole mux is wrapped in withCORS, so the browser page can call the API.
func (sv *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /needles/{id}", sv.handlePut)
	mux.HandleFunc("GET /needles/{id}", sv.handleGet)
	mux.HandleFunc("DELETE /needles/{id}", sv.handleDelete)
	mux.HandleFunc("GET /healthz", sv.handleHealth)
	mux.HandleFunc("GET /metrics", sv.handleMetrics)
	mux.HandleFunc("POST /internal/compact", sv.handleCompact)
	return withCORS(mux)
}

// withCORS lets a page from another origin (for example a file opened in the browser)
// read the responses. Browsers send an OPTIONS "preflight" request before some calls,
// and this answers it directly, before the mux would reject it with 405.
func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, PUT, POST, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
