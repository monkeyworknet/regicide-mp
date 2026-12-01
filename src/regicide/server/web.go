package server

import (
	"embed"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
)

// webFS holds the UI. It is embedded so the binary is self-contained; the
// -web flag swaps in an on-disk directory for development.
//
//go:embed web
var webFS embed.FS

// staticHandler serves index.html for "/" and real files for everything else.
// Unknown paths return 404 (no SPA fallback yet; the UI is a single page but
// deep links are not part of v0).
func (s *Server) staticHandler() http.Handler {
	var files fs.FS
	if s.opts.WebDir != "" {
		files = os.DirFS(s.opts.WebDir)
	} else {
		sub, err := fs.Sub(webFS, "web")
		if err != nil {
			s.log.Printf("embed sub: %v", err)
			return http.NotFoundHandler()
		}
		files = sub
	}
	fileServer := http.FileServer(http.FS(files))
	build := buildStamp(files)
	s.log.Printf("web build %s", build)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			methodNotAllowed(w, "GET, HEAD")
			return
		}
		p := path.Clean(r.URL.Path)
		// A build-scoped request: /v/<build>/app.js is the same file as /app.js. Only the current
		// build answers, so a URL from an older binary cannot be served half-and-half.
		if strings.HasPrefix(p, "/v/") {
			rest := strings.TrimPrefix(p, "/v/")
			if i := strings.Index(rest, "/"); i > 0 {
				if rest[:i] != build {
					writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
					return
				}
				p = "/" + rest[i+1:]
			}
		}
		if p == "/" {
			p = "/index.html"
		}
		// The replay viewer has its own page: a replay is read-only and must not be
		// able to touch a live session, so it does not load the game shell.
		if p == "/replay" {
			p = "/replay.html"
		}
		// The two legal pages are linked from the Google consent screen, so their URLs have to be
		// stable and extensionless: a consent screen pointing at /privacy.html reads as a file dump,
		// and Google's review expects a page. Same shape as /replay above.
		if p == "/privacy" {
			p = "/privacy.html"
		}
		if p == "/terms" {
			p = "/terms.html"
		}
		info, err := fs.Stat(files, strings.TrimPrefix(p, "/"))
		if err != nil || info.IsDir() {
			// Directories are not listings: /img/ and /data/ must not be browsable.
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
			return
		}
		// HTML, JS, CSS and the registry are rebuilt with the binary: always revalidate, so a browser
		// cannot keep running yesterday's client against today's server. This is belt AND braces:
		// the shell also asks for a build-scoped URL, because an edge cache is free to rewrite this
		// header (Cloudflare's Browser Cache TTL rewrites it to max-age=14400 for .js).
		if strings.HasSuffix(p, ".html") || strings.HasSuffix(p, ".js") || strings.HasSuffix(p, ".css") || strings.HasSuffix(p, ".svg") || strings.HasSuffix(p, ".json") {
			w.Header().Set("Cache-Control", "no-cache")
		}
		// The shell is served with the build baked into its asset URLs, so the pair can never mix.
		if p == "/index.html" {
			raw, err := fs.ReadFile(files, "index.html")
			if err == nil {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.Header().Set("Cache-Control", "no-cache")
				_, _ = w.Write([]byte(strings.NewReplacer(
					`href="/style.css"`, `href="/v/`+build+`/style.css"`,
					`src="/app.js"`, `src="/v/`+build+`/app.js"`,
				).Replace(string(raw))))
				return
			}
		}
		// Assets are content-addressed by build, so they may be cached briefly. /sounds/ is the
		// 1.1.2 clip library and /sfx/ the 1.1.1 one: the same kind of static clip file, so it gets
		// the same rule rather than a second one.
		if strings.HasPrefix(p, "/fonts/") || strings.HasPrefix(p, "/sfx/") || strings.HasPrefix(p, "/sounds/") || strings.HasPrefix(p, "/img/") {
			w.Header().Set("Cache-Control", "public, max-age=86400")
		}
		// Serve the path the handler decided on when it had to rewrite one (/replay is
		// a page, not a directory), otherwise the request as it arrived: the file
		// server redirects /index.html back to "/", so rewriting "/" would loop.
		if p != path.Clean(r.URL.Path) && p != "/index.html" {
			out := r.Clone(r.Context())
			out.URL.Path = p
			fileServer.ServeHTTP(w, out)
			return
		}
		fileServer.ServeHTTP(w, r)
	})
}
