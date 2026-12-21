package remote

import (
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestPreviewServerServesWorkspaceAndProjectFilesWithSecurityGuards(t *testing.T) {
	root := t.TempDir()
	p := workspace.New(root)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	projDir := t.TempDir()
	cfg := settings.Defaults()
	cfg.ExternalLinkPrefix = "vscode://file"
	cfg.Projects = map[string]string{"demo": projDir}

	htmlPath := filepath.Join(root, "projects", "demo", "artifacts", "report.html")
	if err := workspace.AtomicWrite(htmlPath, []byte("<!doctype html><h1>Hi</h1>"), 0600); err != nil {
		t.Fatal(err)
	}
	mp3Path := filepath.Join(root, "projects", "demo", "artifacts", "track.mp3")
	if err := workspace.AtomicWrite(mp3Path, []byte("ID3mockmp3data"), 0600); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(root, "settings", "config.json")
	if err := workspace.AtomicWrite(configPath, []byte(`{"secret":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	projFile := filepath.Join(projDir, "docs", "plan.md")
	if err := workspace.AtomicWrite(projFile, []byte("# Plan\n"), 0600); err != nil {
		t.Fatal(err)
	}
	envFile := filepath.Join(projDir, ".env")
	if err := workspace.AtomicWrite(envFile, []byte("API_KEY=secret\n"), 0600); err != nil {
		t.Fatal(err)
	}

	token, err := ensurePreviewToken(p)
	if err != nil || len(token) < 32 {
		t.Fatalf("ensurePreviewToken failed: tok=%q err=%v", token, err)
	}
	// Token persists across calls.
	token2, err := ensurePreviewToken(p)
	if err != nil || token2 != token {
		t.Fatalf("expected stable preview token, got %q vs %q (err=%v)", token2, token, err)
	}

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		servePreviewRequest(w, r, p, cfg, token)
	})

	// 1. Wrong token rejected with 401.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/f/wrongtoken/ws/projects/demo/artifacts/report.html", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad token, got %d", rec.Code)
	}

	// 2. Valid HTML file served with text/html.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/f/"+token+"/ws/projects/demo/artifacts/report.html", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "text/html") || !strings.Contains(rec.Body.String(), "<h1>Hi</h1>") {
		t.Fatalf("unexpected html response: code=%d ct=%q body=%q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}

	// 3. Valid MP3 file served with audio/mpeg.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/f/"+token+"/ws/projects/demo/artifacts/track.mp3", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "audio/mpeg") {
		t.Fatalf("unexpected mp3 response: code=%d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}

	// 4. Valid project file served.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/f/"+token+"/proj/demo/docs/plan.md", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "# Plan") {
		t.Fatalf("unexpected proj response: code=%d body=%q", rec.Code, rec.Body.String())
	}

	// 5. Blocked sensitive files return 404.
	for _, blocked := range []string{
		"/f/" + token + "/ws/settings/config.json",
		"/f/" + token + "/ws/.inbox/state/remote-preview.token",
		"/f/" + token + "/proj/demo/.env",
		"/f/" + token + "/ws/../../etc/passwd",
	} {
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, blocked, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for blocked path %q, got %d", blocked, rec.Code)
		}
	}
	// 6. Gzip compression and ETag 304 conditional cache for large HTML, while MP3 stays uncompressed.
	bigHTML := "<!doctype html><html><body>" + strings.Repeat("<p>Hello Inbox Preview</p>", 100) + "</body></html>"
	if err := workspace.AtomicWrite(htmlPath, []byte(bigHTML), 0600); err != nil {
		t.Fatal(err)
	}
	gzReq := httptest.NewRequest(http.MethodGet, "/f/"+token+"/ws/projects/demo/artifacts/report.html", nil)
	gzReq.Header.Set("Accept-Encoding", "gzip")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, gzReq)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Encoding") != "gzip" || rec.Header().Get("ETag") == "" {
		t.Fatalf("expected gzipped html with ETag: code=%d ce=%q etag=%q", rec.Code, rec.Header().Get("Content-Encoding"), rec.Header().Get("ETag"))
	}
	if rec.Body.Len() >= len(bigHTML)/2 {
		t.Fatalf("expected gzip compression to shrink body: raw=%d gz=%d", len(bigHTML), rec.Body.Len())
	}
	gzr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := io.ReadAll(gzr)
	_ = gzr.Close()
	if err != nil || string(decoded) != bigHTML {
		t.Fatalf("gzipped html body mismatch: err=%v", err)
	}
	etag := rec.Header().Get("ETag")
	condReq := httptest.NewRequest(http.MethodGet, "/f/"+token+"/ws/projects/demo/artifacts/report.html", nil)
	condReq.Header.Set("If-None-Match", etag)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, condReq)
	if rec.Code != http.StatusNotModified {
		t.Fatalf("expected 304 for matching ETag, got %d", rec.Code)
	}
	mp3Req := httptest.NewRequest(http.MethodGet, "/f/"+token+"/ws/projects/demo/artifacts/track.mp3", nil)
	mp3Req.Header.Set("Accept-Encoding", "gzip")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, mp3Req)
	if rec.Header().Get("Content-Encoding") != "" {
		t.Fatalf("mp3 must not be gzip-encoded, got %q", rec.Header().Get("Content-Encoding"))
	}
}

func TestSyncRewritesNonMarkdownAndProjectLinksToPreviewURL(t *testing.T) {
	root := t.TempDir()
	remoteDir := t.TempDir()
	projDir := t.TempDir()
	p := workspace.New(root)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.ExternalLinkPrefix = "vscode://file"
	cfg.Projects = map[string]string{"demo": projDir}
	cfg.Remote = settings.Remote{
		Enabled:    true,
		Dir:        remoteDir,
		SubmitMode: "checkbox",
		Preview: settings.RemotePreview{
			Enabled: true,
			BaseURL: "http://100.64.0.1:9741/",
		},
	}

	if err := workspace.AtomicWrite(filepath.Join(root, "projects", "demo", "artifacts", "brief.md"), []byte("# Brief\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := workspace.AtomicWrite(filepath.Join(root, "projects", "demo", "artifacts", "view.html"), []byte("<h1>3D</h1>"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := workspace.AtomicWrite(filepath.Join(root, "projects", "demo", "artifacts", "song.mp3"), []byte("mp3"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := workspace.AtomicWrite(filepath.Join(root, "projects", "demo", "artifacts", "pic.png"), []byte("png"), 0600); err != nil {
		t.Fatal(err)
	}
	projDoc := filepath.Join(projDir, "docs", "spec.pdf")
	if err := workspace.AtomicWrite(projDoc, []byte("%PDF-1.4"), 0600); err != nil {
		t.Fatal(err)
	}

	receipt := "---\nstatus: review\nproject: demo\n---\n## Summary\n\n" +
		"- [brief.md](/projects/demo/artifacts/brief.md)\n" +
		"- [view.html](/projects/demo/artifacts/view.html)\n" +
		"- [song.mp3](/projects/demo/artifacts/song.mp3)\n" +
		"- ![pic.png](/projects/demo/artifacts/pic.png)\n" +
		"- [spec.pdf](vscode://file" + filepath.ToSlash(projDoc) + ")\n" +
		"- [progress.log](/.inbox/tasks/t-prev/.run/progress.log)\n\n## Reply\n"
	seedTask(t, p, "t-prev", "prev-task", "review", receipt)
	if err := workspace.AtomicWrite(filepath.Join(p.Task("t-prev"), ".run", "progress.log"), []byte("ok\n"), 0600); err != nil {
		t.Fatal(err)
	}

	if err := Sync(context.Background(), p, cfg); err != nil {
		t.Fatal(err)
	}
	token, err := ensurePreviewToken(p)
	if err != nil {
		t.Fatal(err)
	}
	mirrored, err := os.ReadFile(filepath.Join(remoteDir, "done", "prev-task.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(mirrored)
	for _, want := range []string{
		"[brief.md](../projects/demo/artifacts/brief.md)",
		"![pic.png](../projects/demo/artifacts/pic.png)",
		"[view.html](http://100.64.0.1:9741/f/" + token + "/ws/projects/demo/artifacts/view.html)",
		"[song.mp3](http://100.64.0.1:9741/f/" + token + "/ws/projects/demo/artifacts/song.mp3)",
		"[spec.pdf](http://100.64.0.1:9741/f/" + token + "/proj/demo/docs/spec.pdf)",
		"[progress.log](http://100.64.0.1:9741/f/" + token + "/ws/.inbox/tasks/t-prev/.run/progress.log)",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("expected %q in mirrored receipt:\n%s", want, text)
		}
	}
}
