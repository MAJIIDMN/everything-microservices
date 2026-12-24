// Package web serves the frontend, a directory of static files, next to the API.
package web

import (
	"io/fs"
	"net/http"
	"strings"
)

// The browser runs, loads and calls only what comes from this address. Nothing inline is allowed,
// so a script that gets into the text of a course does not run.
const securityPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; " +
	"img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// Handler sends the paths of the API to api and answers all others from the files.
func Handler(files fs.FS, api http.Handler) http.Handler {
	mux := http.NewServeMux()
	for _, path := range []string{"/v1", "/v1/", "/healthz", "/readyz", "/openapi.yaml"} {
		mux.Handle(path, api)
	}
	mux.Handle("/", pages(files))
	return mux
}

// pages answers with a file, or with index.html for a path that only the frontend knows, such as
// /courses/go-basics.
func pages(files fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Security-Policy", securityPolicy)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")

		name := strings.TrimPrefix(r.URL.Path, "/")
		info, err := fs.Stat(files, name)
		isFile := err == nil && !info.IsDir()
		isAsset := name == "assets" || strings.HasPrefix(name, "assets/")
		switch {
		case isAsset && !isFile:
			http.NotFound(w, r)
			return
		case isAsset: // the name holds a hash of the content
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		default:
			w.Header().Set("Cache-Control", "no-cache") // ask each time whether it changed
		}
		if !isFile {
			name = "index.html"
		}
		http.ServeFileFS(w, r, files, name)
	})
}
