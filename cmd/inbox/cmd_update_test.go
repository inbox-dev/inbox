package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCompareSemverAndDetectInstallMethod(t *testing.T) {
	if compareSemver("0.1.2", "0.1.1") <= 0 || compareSemver("0.1.1", "0.1.1") != 0 || compareSemver("0.1.0", "0.2.0") >= 0 {
		t.Fatal("unexpected semver comparison results")
	}
	if got := detectInstallMethod("/opt/homebrew/Cellar/inbox/0.1.1/bin/inbox", "0.1.1"); got != "homebrew" {
		t.Fatalf("expected homebrew, got %q", got)
	}
	if got := detectInstallMethod("/Users/alice/.local/bin/inbox", "0.1.1"); got != "binary" {
		t.Fatalf("expected binary, got %q", got)
	}
	if got := detectInstallMethod("/Users/alice/.local/bin/inbox", "0.1.0-dev"); got != "dev" {
		t.Fatalf("expected dev, got %q", got)
	}
}

func TestUpdateCheckShowsReleaseNotes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(githubRelease{
			TagName: "v0.1.2",
			Body:    "- Added `inbox update` command",
		})
	}))
	defer srv.Close()
	t.Setenv("INBOX_RELEASE_API_URL", srv.URL)

	origVer := version
	version = "0.1.1"
	t.Cleanup(func() { version = origVer })

	out := &bytes.Buffer{}
	if err := run([]string{"--workspace", t.TempDir(), "update", "--check"}, strings.NewReader(""), out, out); err != nil {
		t.Fatalf("update --check failed: %v\n%s", err, out.String())
	}
	got := out.String()
	if !strings.Contains(got, "0.1.1") || !strings.Contains(got, "0.1.2") || !strings.Contains(got, "Added `inbox update` command") {
		t.Fatalf("unexpected update --check output:\n%s", got)
	}
}

func TestUpdateAlreadyUpToDate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(githubRelease{
			TagName: "v0.1.2",
			Body:    "- Notes",
		})
	}))
	defer srv.Close()
	t.Setenv("INBOX_RELEASE_API_URL", srv.URL)

	origVer := version
	version = "0.1.2"
	t.Cleanup(func() { version = origVer })

	out := &bytes.Buffer{}
	if err := run([]string{"--workspace", t.TempDir(), "update"}, strings.NewReader(""), out, out); err != nil {
		t.Fatalf("update failed: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "0.1.2") {
		t.Fatalf("expected up-to-date message, got:\n%s", out.String())
	}
}

func TestUpdateStandaloneBinaryAndObsidianPlugin(t *testing.T) {
	asset, err := releaseBinaryAssetName(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Skip(err)
	}
	newBinary := []byte("#!/bin/sh\necho 0.1.2\n")
	sum := sha256.Sum256(newBinary)
	checksums := hex.EncodeToString(sum[:]) + "  " + asset + "\n"

	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	for name, body := range map[string]string{
		"manifest.json": `{"id":"inbox-agents","version":"0.1.2"}`,
		"main.js":       `module.exports = { v: 2 };`,
		"styles.css":    `.v2 {}`,
	} {
		w, _ := zw.Create(name)
		_, _ = w.Write([]byte(body))
	}
	_ = zw.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/latest":
			_ = json.NewEncoder(w).Encode(githubRelease{TagName: "v0.1.2", Body: "Upgrade notes"})
		case "/dl/" + asset:
			_, _ = w.Write(newBinary)
		case "/dl/checksums.txt":
			_, _ = w.Write([]byte(checksums))
		case "/dl/inbox-obsidian.zip":
			_, _ = w.Write(zipBuf.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("INBOX_RELEASE_API_URL", srv.URL+"/api/latest")
	t.Setenv("INBOX_RELEASE_URL", srv.URL+"/dl")

	origVer := version
	version = "0.1.1"
	t.Cleanup(func() { version = origVer })

	binDir := t.TempDir()
	fakeExe := filepath.Join(binDir, "inbox")
	if err := os.WriteFile(fakeExe, []byte("old-binary"), 0755); err != nil {
		t.Fatal(err)
	}
	origResolve := resolveExecutable
	resolveExecutable = func() (string, error) { return fakeExe, nil }
	t.Cleanup(func() { resolveExecutable = origResolve })

	ws := t.TempDir()
	obsDir := filepath.Join(ws, ".obsidian", "plugins", "inbox-agents")
	if err := os.MkdirAll(obsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(obsDir, "manifest.json"), []byte(`{"id":"inbox-agents","version":"0.1.0"}`), 0644); err != nil {
		t.Fatal(err)
	}

	out := &bytes.Buffer{}
	if err := run([]string{"--workspace", ws, "update", "--no-restart"}, strings.NewReader(""), out, out); err != nil {
		t.Fatalf("update failed: %v\n%s", err, out.String())
	}
	gotBin, err := os.ReadFile(fakeExe)
	if err != nil || !bytes.Equal(gotBin, newBinary) {
		t.Fatalf("binary was not replaced: %q (%v)", gotBin, err)
	}
	gotManifest, err := os.ReadFile(filepath.Join(obsDir, "manifest.json"))
	if err != nil || !strings.Contains(string(gotManifest), `"0.1.2"`) {
		t.Fatalf("obsidian plugin was not updated: %s (%v)", gotManifest, err)
	}
}
