package bridge

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed all:dist
var staticFS embed.FS

// placeholderHTML is served when no built UI bundle is embedded — a fresh
// checkout commits only dist/.gitkeep; run `make webui` to generate the real
// bundle. It carries the bootstrap marker so token injection still works.
const placeholderHTML = `<!doctype html>
<html>
  <head><meta charset="utf-8"><title>p2p-hls</title></head>
  <body>
    <div id="app">control plane up — UI bundle not built yet (run make webui)</div>
    <!--__P2P_BOOTSTRAP__-->
  </body>
</html>
`

// SetBootstrap supplies the values injected into index.html for the SPA.
func (b *Bridge) SetBootstrap(nodeID, name string) {
	b.mu.Lock()
	b.selfNodeID, b.selfName = nodeID, name
	b.mu.Unlock()
}

// handleStatic serves the embedded SPA. Real asset files are served as-is; any
// other path falls back to index.html (client-side routing) with the token
// bootstrap injected.
func (b *Bridge) handleStatic(w http.ResponseWriter, r *http.Request) {
	if !b.originOK(r) {
		http.Error(w, "bad origin", http.StatusForbidden)
		return
	}
	sub, _ := fs.Sub(staticFS, "dist")
	clean := strings.TrimPrefix(r.URL.Path, "/")
	// Serve real asset files as-is, but route "" and "index.html" through the
	// injection fallback below so both behave identically (the file server would
	// otherwise 301 /index.html -> ./ and serve it without the bootstrap).
	if clean != "" && clean != "index.html" {
		if f, err := sub.Open(clean); err == nil {
			f.Close()
			http.FileServer(http.FS(sub)).ServeHTTP(w, r)
			return
		}
	}
	// fallback: index.html with bootstrap injected (placeholder if unbuilt)
	data, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		data = []byte(placeholderHTML)
	}
	b.mu.Lock()
	boot := fmt.Sprintf(`<script>window.__P2P__=%s</script>`, b.bootstrapJSON())
	b.mu.Unlock()
	out := injectBootstrap(string(data), boot)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(out))
}

// injectBootstrap places the bootstrap <script> into the SPA HTML. It prefers the
// explicit marker; if absent (the real Nuxt ssr:false build strips HTML comments),
// it injects just before </head>; failing that, it prepends.
func injectBootstrap(html, boot string) string {
	if strings.Contains(html, "<!--__P2P_BOOTSTRAP__-->") {
		return strings.Replace(html, "<!--__P2P_BOOTSTRAP__-->", boot, 1)
	}
	if i := strings.Index(html, "</head>"); i >= 0 {
		return html[:i] + boot + html[i:]
	}
	return boot + html
}

// bootstrapJSON builds the injected window.__P2P__ object. json.Marshal
// HTML-escapes <, >, & by default, neutralizing a </script> breakout in any
// field. Caller holds b.mu.
func (b *Bridge) bootstrapJSON() string {
	out, err := json.Marshal(struct {
		Token  string `json:"token"`
		NodeID string `json:"nodeId"`
		Name   string `json:"name"`
		Setup  bool   `json:"setup,omitempty"`
	}{b.token, b.selfNodeID, b.selfName, b.setup != nil})
	if err != nil {
		return "{}"
	}
	return string(out)
}
