// routes.go
package api

import "net/http"

// Handler connects each URL and method to its handler.
// The "PUT /needles/{id}" form means: only this method, only this path shape.
func (sv *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /needles/{id}", sv.handlePut)
	mux.HandleFunc("GET /needles/{id}", sv.handleGet)
	mux.HandleFunc("DELETE /needles/{id}", sv.handleDelete)
	mux.HandleFunc("GET /healthz", sv.handleHealth)
	return mux
}
