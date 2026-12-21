package remote

import (
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

const previewTokenFilename = "remote-preview.token"

var defaultPreviewManager = &PreviewManager{}

// PreviewManager owns the optional read-only HTTP file preview server started
// by the daemon when `remote.preview.enabled` is true.
type PreviewManager struct {
	mu      sync.Mutex
	listen  string
	token   string
	paths   workspace.Paths
	cfg     settings.Config
	server  *http.Server
	ln      net.Listener
	serving bool
}

// Reconcile starts, updates, or stops the read-only preview server to match cfg.
func (m *PreviewManager) Reconcile(ctx context.Context, p workspace.Paths, cfg settings.Config) {
	if !cfg.Remote.Enabled || !cfg.Remote.Preview.Enabled {
		m.Stop()
		return
	}
	token, err := ensurePreviewToken(p)
	if err != nil {
		slog.Warn("remote preview token unavailable", "error", err)
		return
	}
	addr := cfg.Remote.Preview.EffectiveListen()

	m.mu.Lock()
	m.paths = p
	m.cfg = cfg
	m.token = token
	if m.serving && m.listen == addr {
		m.mu.Unlock()
		return
	}
	prevServer := m.server
	m.server = nil
	m.ln = nil
	m.serving = false
	m.mu.Unlock()

	if prevServer != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = prevServer.Shutdown(shutdownCtx)
		cancel()
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		slog.Warn("remote preview listen failed", "addr", addr, "error", err)
		return
	}
	srv := &http.Server{
		Handler:           m.handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	m.mu.Lock()
	m.listen = addr
	m.server = srv
	m.ln = ln
	m.serving = true
	m.mu.Unlock()

	slog.Info("remote preview server listening", "addr", ln.Addr().String())
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Warn("remote preview server stopped", "error", err)
		}
	}()
	go func() {
		<-ctx.Done()
		m.Stop()
	}()
}

// Stop shuts down any active preview HTTP server.
func (m *PreviewManager) Stop() {
	m.mu.Lock()
	srv := m.server
	m.server = nil
	m.ln = nil
	m.listen = ""
	m.serving = false
	m.mu.Unlock()
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(ctx)
		cancel()
	}
}

func (m *PreviewManager) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		m.mu.Lock()
		p, cfg, token := m.paths, m.cfg, m.token
		m.mu.Unlock()

		servePreviewRequest(w, r, p, cfg, token)
	})
}

func servePreviewRequest(w http.ResponseWriter, r *http.Request, p workspace.Paths, cfg settings.Config, token string) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/f/")
	if trimmed == r.URL.Path {
		http.NotFound(w, r)
		return
	}
	reqToken, rest, ok := strings.Cut(trimmed, "/")
	if !ok || token == "" || subtle.ConstantTimeCompare([]byte(reqToken), []byte(token)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if rest == "health" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
		return
	}
	scope, sub, ok := strings.Cut(rest, "/")
	if !ok || sub == "" {
		http.NotFound(w, r)
		return
	}
	localPath, ok := resolvePreviewFile(p, cfg, scope, sub)
	if !ok {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(localPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	ext := strings.ToLower(filepath.Ext(localPath))
	etag := fmt.Sprintf(`W/"%x-%x"`, info.Size(), info.ModTime().UnixNano())
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Set("Vary", "Accept-Encoding")
	if ct := previewContentType(ext); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	if ext != ".html" && ext != ".htm" {
		w.Header().Set("X-Content-Type-Options", "nosniff")
	}
	if strings.TrimSpace(r.Header.Get("If-None-Match")) == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if shouldGzipPreview(r, ext, info.Size()) {
		serveGzippedPreview(w, f)
		return
	}
	http.ServeContent(w, r, filepath.Base(localPath), info.ModTime(), f)
}

func shouldGzipPreview(r *http.Request, ext string, size int64) bool {
	if r.Method != http.MethodGet || size < 512 || r.Header.Get("Range") != "" {
		return false
	}
	if !strings.Contains(strings.ToLower(r.Header.Get("Accept-Encoding")), "gzip") {
		return false
	}
	switch ext {
	case ".html", ".htm", ".log", ".txt", ".md", ".json", ".yaml", ".yml", ".toml",
		".css", ".js", ".mjs", ".ts", ".tsx", ".jsx", ".go", ".py", ".sh", ".sql", ".csv", ".xml", ".svg":
		return true
	default:
		return false
	}
}

func serveGzippedPreview(w http.ResponseWriter, f *os.File) {
	w.Header().Set("Content-Encoding", "gzip")
	gz, err := gzip.NewWriterLevel(w, gzip.DefaultCompression)
	if err != nil {
		_, _ = io.Copy(w, f)
		return
	}
	_, _ = io.Copy(gz, f)
	_ = gz.Close()
}

func previewContentType(ext string) string {
	switch ext {
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".log", ".txt", ".md", ".yaml", ".yml", ".toml", ".sh", ".go", ".ts", ".tsx", ".js", ".py", ".sql", ".css":
		return "text/plain; charset=utf-8"
	case ".json":
		return "application/json; charset=utf-8"
	case ".mp3":
		return "audio/mpeg"
	case ".wav":
		return "audio/wav"
	case ".m4a":
		return "audio/mp4"
	case ".mp4":
		return "video/mp4"
	case ".pdf":
		return "application/pdf"
	default:
		return mime.TypeByExtension(ext)
	}
}

func resolvePreviewFile(p workspace.Paths, cfg settings.Config, scope, rawSub string) (string, bool) {
	cleaned := filepath.ToSlash(filepath.Clean(rawSub))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", false
	}
	switch scope {
	case "ws":
		if isBlockedWorkspacePreviewPath(cleaned) {
			return "", false
		}
		return verifyPreviewBounds(p.Root, filepath.Join(p.Root, filepath.FromSlash(cleaned)))
	case "proj":
		projName, rel, ok := strings.Cut(cleaned, "/")
		if !ok || rel == "" || isBlockedProjectPreviewPath(rel) {
			return "", false
		}
		projRoot := strings.TrimSpace(cfg.Projects[projName])
		if projRoot == "" {
			return "", false
		}
		return verifyPreviewBounds(projRoot, filepath.Join(projRoot, filepath.FromSlash(rel)))
	default:
		return "", false
	}
}

func verifyPreviewBounds(root, target string) (string, bool) {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", false
	}
	realTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", false
	}
	if !isSubPath(realRoot, realTarget) {
		return "", false
	}
	return realTarget, true
}

func isBlockedWorkspacePreviewPath(rel string) bool {
	lower := strings.ToLower(rel)
	if strings.HasPrefix(lower, ".inbox/state") ||
		strings.HasPrefix(lower, ".inbox/queue") ||
		strings.HasPrefix(lower, ".obsidian") ||
		strings.HasPrefix(lower, ".git") ||
		lower == "settings/config.json" ||
		lower == "settings/mcp.json" {
		return true
	}
	return isSensitiveFilename(filepath.Base(lower))
}

func isBlockedProjectPreviewPath(rel string) bool {
	lower := strings.ToLower(rel)
	for _, seg := range strings.Split(lower, "/") {
		if seg == ".git" {
			return true
		}
	}
	return isSensitiveFilename(filepath.Base(lower))
}

func isSensitiveFilename(base string) bool {
	if base == ".env" || strings.HasPrefix(base, ".env.") ||
		strings.HasSuffix(base, ".pem") || strings.HasSuffix(base, ".key") ||
		strings.HasPrefix(base, "id_rsa") || strings.HasPrefix(base, "id_ed25519") ||
		strings.Contains(base, "credentials") || strings.Contains(base, "secret") {
		return true
	}
	return false
}

func ensurePreviewToken(p workspace.Paths) (string, error) {
	tokenPath := filepath.Join(p.State(), previewTokenFilename)
	if raw, err := os.ReadFile(tokenPath); err == nil {
		if tok := strings.TrimSpace(string(raw)); len(tok) >= 32 {
			return tok, nil
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	tok := hex.EncodeToString(buf)
	if err := workspace.AtomicWrite(tokenPath, []byte(tok+"\n"), 0600); err != nil {
		return "", err
	}
	return tok, nil
}
