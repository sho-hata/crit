package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"html"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/sho-hata/crit/internal/pathsafe"
	"github.com/sho-hata/crit/internal/session"
)

// previewContentCSP isolates the previewed document from the Crit origin.
// The sandbox directive without allow-same-origin gives the document an
// opaque origin, so its requests to /api/* carry `Origin: null` and
// `Sec-Fetch-Site: cross-site` and the CSRF gate rejects every state-changing
// call (trusting project hooks, finishing the review, invoking agent_cmd).
// Scripts still run so the preview renders and the injected agent can talk
// to the chrome over postMessage. Never add allow-same-origin here: a
// same-origin sandboxed document can lift its own sandbox.
const previewContentCSP = "sandbox allow-scripts allow-forms allow-popups allow-modals allow-downloads"

// repoFileCSP sandboxes documents served from /files/ (an .html, .svg or
// .xml file in the reviewed tree opened directly) with no script at all.
// The Crit UI only embeds those files as images, where CSP does not apply.
const repoFileCSP = "sandbox"

// setUntrustedContentHeaders marks a response whose bytes come from the
// tree under review: a document rendered from it must never share the
// Crit API's origin.
func setUntrustedContentHeaders(w http.ResponseWriter, csp string) {
	w.Header().Set("Content-Security-Policy", csp)
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

// allowOpaqueOriginSubresource lets the sandboxed preview load the CORS-mode
// sub-resources a page needs to render (module scripts, web fonts). They are
// requested from the preview's opaque origin (`Origin: null`) and would fail
// without an ACAO header. fetch()/XHR (Sec-Fetch-Dest: empty) stay excluded:
// granting them would let any opaque-origin page read files next to the
// previewed one. A script or font load exposes nothing a classic <script> or
// <link> could not already pull in. Vary is sent on every response, granted
// or not: otherwise a page could prime the HTTP cache with a font-mode load
// and replay the ACAO response to fetch(..., {cache: 'force-cache'}).
// Script grants are limited to JavaScript files: JSON modules
// (import(..., {with: {type: 'json'}})) also load with the script destination
// and would hand the page the parsed file.
func allowOpaqueOriginSubresource(w http.ResponseWriter, r *http.Request, path string) {
	w.Header().Add("Vary", "Origin, Sec-Fetch-Dest")
	if r.Header.Get("Origin") != "null" {
		return
	}
	switch r.Header.Get("Sec-Fetch-Dest") {
	case "script":
		if isJavaScriptPath(path) {
			w.Header().Set("Access-Control-Allow-Origin", "*")
		}
	case "font":
		w.Header().Set("Access-Control-Allow-Origin", "*")
	}
}

func isJavaScriptPath(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".js", ".mjs", ".cjs":
		return true
	}
	return false
}

// handlePreviewContent serves the previewed HTML file and its sibling assets.
func (s *Server) handlePreviewContent(w http.ResponseWriter, r *http.Request) {
	setUntrustedContentHeaders(w, previewContentCSP)
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sess := s.session.Load()
	if sess == nil {
		http.Error(w, "not ready", http.StatusServiceUnavailable)
		return
	}
	if sess.Origin == "" {
		http.Error(w, "no preview file configured", http.StatusNotFound)
		return
	}

	reqPath := strings.TrimPrefix(r.URL.Path, "/preview-content")
	baseDir := filepath.Dir(sess.Origin)

	if reqPath == "" || reqPath == "/" {
		if session.IsExcalidrawScene(sess.Origin) {
			s.servePreviewExcalidraw(w, r, sess.Origin)
			return
		}
		s.servePreviewHTML(w, sess.Origin)
		return
	}

	// Hidden files and folders (.env, .git/) are never served, and symlinks
	// resolve before the containment check: a lexical prefix check would let
	// a symlink in the preview directory serve files outside it.
	if hasHiddenSegment(filepath.Clean("/" + reqPath)) {
		http.NotFound(w, r)
		return
	}
	resolved, err := pathsafe.ResolveUnder(filepath.Join(baseDir, filepath.Clean(reqPath)), baseDir)
	if err != nil {
		if errors.Is(err, pathsafe.ErrNotFound) {
			http.NotFound(w, r)
		} else {
			http.Error(w, "forbidden", http.StatusForbidden)
		}
		return
	}
	// Check again after links resolve: a link such as cfg -> .git, or a
	// Windows 8.3 short name (GIT~1), reaches a hidden file under a plain name.
	if realBase, err := filepath.EvalSymlinks(baseDir); err != nil {
		http.NotFound(w, r)
		return
	} else if rel, err := filepath.Rel(realBase, resolved); err != nil || hasHiddenSegment(rel) {
		http.NotFound(w, r)
		return
	}

	info, err := os.Stat(resolved)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if info.IsDir() {
		http.NotFound(w, r)
		return
	}

	if isPreviewHTMLPath(resolved) {
		s.servePreviewHTML(w, resolved)
		return
	}

	allowOpaqueOriginSubresource(w, r, resolved)
	http.ServeFile(w, r, resolved)
}

// hasHiddenSegment reports whether any segment of p starts with a dot.
func hasHiddenSegment(p string) bool {
	for _, part := range strings.Split(filepath.ToSlash(p), "/") {
		if strings.HasPrefix(part, ".") && part != "." && part != ".." {
			return true
		}
	}
	return false
}

func isPreviewHTMLPath(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".html" || ext == ".htm"
}

func (s *Server) servePreviewHTML(w http.ResponseWriter, filePath string) {
	body, err := os.ReadFile(filePath)
	if err != nil {
		http.Error(w, "failed to read preview file", http.StatusInternalServerError)
		return
	}
	writePreviewPage(w, body)
}

// servePreviewExcalidraw serves an Excalidraw scene as a canvas page: the
// embedded excalidraw-canvas.html with the scene inlined, which
// crit-renderer-excalidraw.js draws element by element, so the agent's hover
// box and pins work on the drawing like on any previewed page.
func (s *Server) servePreviewExcalidraw(w http.ResponseWriter, r *http.Request, filePath string) {
	scene, err := os.ReadFile(filePath)
	if err != nil {
		http.Error(w, "failed to read preview file", http.StatusInternalServerError)
		return
	}
	page, err := fs.ReadFile(s.assets, "excalidraw-canvas.html")
	if err != nil {
		http.Error(w, "missing excalidraw-canvas.html", http.StatusInternalServerError)
		return
	}
	// The scene goes in as a JSON string. json.Marshal escapes <, > and &, so
	// the file cannot close the <script> element it sits in. Marshalling a
	// string never fails (invalid UTF-8 becomes U+FFFD).
	sceneJSON, _ := json.Marshal(string(scene))
	body := strings.NewReplacer(
		"{{TITLE}}", html.EscapeString(filepath.Base(filePath)),
		"{{THEME}}", reviewThemeFromCookie(r),
		"{{SCENE}}", string(sceneJSON),
	).Replace(string(page))
	writePreviewPage(w, []byte(body))
}

// reviewThemeFromCookie returns "light" or "dark" when the reviewer picked
// one in the crit-settings cookie, else "" (follow the system). The sandboxed
// canvas cannot read the cookie itself, but the browser still sends it.
func reviewThemeFromCookie(r *http.Request) string {
	c, err := r.Cookie("crit-settings")
	if err != nil {
		return ""
	}
	raw, err := url.QueryUnescape(c.Value)
	if err != nil {
		return ""
	}
	var settings struct {
		Theme string `json:"theme"`
	}
	if json.Unmarshal([]byte(raw), &settings) != nil {
		return ""
	}
	if settings.Theme == "light" || settings.Theme == "dark" {
		return settings.Theme
	}
	return ""
}

// writePreviewPage writes a preview page with the agent scripts injected.
func writePreviewPage(w http.ResponseWriter, body []byte) {
	var sb strings.Builder
	for _, f := range AgentScriptFiles {
		sb.WriteString(`<script src="/`)
		sb.WriteString(f)
		sb.WriteString(`"></script>`)
	}
	agentScripts := sb.String()

	// Insert before the last </body>, or append when the file is a fragment
	// with no closing body tag (matches crit-web raw_controller).
	idx := bytes.LastIndex(bytes.ToLower(body), []byte("</body>"))
	if idx >= 0 {
		var out []byte
		out = append(out, body[:idx]...)
		out = append(out, []byte(agentScripts)...)
		out = append(out, body[idx:]...)
		body = out
	} else {
		body = append(body, []byte(agentScripts)...)
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(body)
}
