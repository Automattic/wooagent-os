// Package uiassets serves the WooAgent OS React UI as static files baked
// into the daemon binary. The contract: ui/ is built with `npm run build`,
// the resulting ui/dist/ is copied into daemon/internal/uiassets/dist/
// (via scripts/build-ui-into-daemon.sh) before `go build`, and the embed
// below picks up whatever's there.
//
// Why embed instead of host-the-UI-separately:
//   - Single-binary install promise (CLAUDE.md). `wooagent run` is the
//     only process the operator needs; no separate Vite dev server, no
//     hosted CDN dependency.
//   - Same architecture for local-laptop installs and remote-VM
//     deployments — the daemon answers HTTP from `:7777` either way.
//   - SPA + API on the same origin = no CORS for the embedded path
//     (CORS middleware stays for the Vite dev workflow on `:5173`).
//
// The dist/ directory always contains at least a placeholder index.html
// so the embed compiles on a fresh clone. Production builds overwrite
// it via the copy script above.
package uiassets

import (
	"bytes"
	"embed"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed dist
var embedded embed.FS

// Handler returns an http.Handler that serves the embedded UI:
//   - exact-file matches (assets/index-abc123.js, etc.) come from the
//     embed verbatim with proper MIME types from http.FileServer
//   - any other path returns index.html so React Router resolves it
//     client-side (operators can deep-link to /onboard/store, /settings,
//     etc. without the daemon needing to know about routes)
//   - /v1/* is explicitly rejected as a defense-in-depth measure
//
// index.html is served with a marker script that tells the React app it is
// running from the daemon. The page carries no credentials: the UI signs in
// through POST /v1/session.
//
// Caller mounts this last on the chi router (typically as the NotFound
// handler) so registered API routes win.
func Handler() http.Handler {
	subFS, err := fs.Sub(embedded, "dist")
	if err != nil {
		panic("uiassets: dist/ not embedded — did the build copy ui/dist into the embed dir?")
	}
	indexHTML, err := fs.ReadFile(subFS, "index.html")
	if err != nil {
		panic("uiassets: dist/index.html missing — placeholder or built UI required")
	}
	fileServer := http.FileServer(http.FS(subFS))
	page := markEmbedded(indexHTML)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The UI is not meant to be embedded in a frame on any page.
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")

		if strings.HasPrefix(r.URL.Path, "/v1/") {
			http.NotFound(w, r)
			return
		}

		if r.URL.Path == "/" || r.URL.Path == "" {
			serveIndex(w, page)
			return
		}

		clean := strings.TrimPrefix(r.URL.Path, "/")
		info, err := fs.Stat(subFS, clean)
		if err != nil || info.IsDir() {
			serveIndex(w, page)
			return
		}
		fileServer.ServeHTTP(w, r)
	})
}

func serveIndex(w http.ResponseWriter, indexHTML []byte) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// SPA shell — no caching so a deploy with a new index.html (which
	// references new hashed asset filenames) is picked up immediately.
	// The hashed assets themselves are cache-friendly via fingerprint.
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(indexHTML)
}

// markEmbedded returns a copy of indexHTML with a script before </head> that
// sets `window.__WOOAGENT_EMBEDDED__`. A page without </head> is returned
// unchanged.
func markEmbedded(indexHTML []byte) []byte {
	headClose := []byte("</head>")
	marker := []byte("<script>window.__WOOAGENT_EMBEDDED__=true;</script></head>")
	return bytes.Replace(indexHTML, headClose, marker, 1)
}
