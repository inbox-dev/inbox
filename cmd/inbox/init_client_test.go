package main

import (
	"archive/zip"
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestParseInitClient(t *testing.T) {
	cases := map[string]string{
		"":           "none",
		"none":       "none",
		"don't need": "none",
		"dont need":  "none",
		"n":          "none",
		"3":          "none",
		"vscode":     "vscode",
		"cursor":     "vscode",
		"1":          "vscode",
		"obsidian":   "obsidian",
		"2":          "obsidian",
	}
	for input, want := range cases {
		got, ok := parseInitClient(input)
		if !ok || got != want {
			t.Fatalf("parseInitClient(%q) = (%q, %v), want (%q, true)", input, got, ok, want)
		}
	}
	if _, ok := parseInitClient("vim"); ok {
		t.Fatal("expected unknown client to fail")
	}
}

func TestInitClientObsidianInstallsPluginAndEnablesIt(t *testing.T) {
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	files := map[string]string{
		"inbox-agents/manifest.json": `{"id":"inbox-agents","version":"0.1.0"}`,
		"inbox-agents/main.js":       `module.exports = {};`,
		"inbox-agents/styles.css":    `.inbox {}`,
	}
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/inbox-obsidian.zip" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(zipBuf.Bytes())
	}))
	defer srv.Close()
	t.Setenv("INBOX_RELEASE_URL", srv.URL)

	root := t.TempDir()
	out := &bytes.Buffer{}
	if err := run([]string{"--workspace", root, "init", "--yes", "--language", "en", "--client", "obsidian"}, strings.NewReader(""), out, out); err != nil {
		t.Fatalf("init --client obsidian failed: %v\n%s", err, out.String())
	}
	for _, f := range []string{"manifest.json", "main.js", "styles.css"} {
		if _, err := os.Stat(filepath.Join(root, ".obsidian", "plugins", "inbox-agents", f)); err != nil {
			t.Fatalf("missing extracted obsidian plugin file %s: %v", f, err)
		}
	}
	cpRaw, err := os.ReadFile(filepath.Join(root, ".obsidian", "community-plugins.json"))
	if err != nil || !strings.Contains(string(cpRaw), `"inbox-agents"`) {
		t.Fatalf("community-plugins.json missing inbox-agents: %s (%v)", cpRaw, err)
	}
}

func TestInitClientVSCodeInstallsExtension(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake code CLI")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/inbox-vscode.vsix" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("fake-vsix-payload"))
	}))
	defer srv.Close()
	t.Setenv("INBOX_RELEASE_URL", srv.URL)

	binDir := t.TempDir()
	logFile := filepath.Join(binDir, "code.log")
	fakeCode := filepath.Join(binDir, "code")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + logFile + "\n"
	if err := os.WriteFile(fakeCode, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	origDetect := detectVSCodeCLIs
	detectVSCodeCLIs = func() []detectedCLI {
		return []detectedCLI{{ID: "code", Path: fakeCode}}
	}
	t.Cleanup(func() { detectVSCodeCLIs = origDetect })

	root := t.TempDir()
	out := &bytes.Buffer{}
	if err := run([]string{"--workspace", root, "init", "--yes", "--language", "en", "--client", "vscode"}, strings.NewReader(""), out, out); err != nil {
		t.Fatalf("init --client vscode failed: %v\n%s", err, out.String())
	}
	extRaw, err := os.ReadFile(filepath.Join(root, ".vscode", "extensions.json"))
	if err != nil || !strings.Contains(string(extRaw), `"inbox-dev.inbox"`) {
		t.Fatalf(".vscode/extensions.json missing recommendation: %s (%v)", extRaw, err)
	}
	invoked, err := os.ReadFile(logFile)
	if err != nil || !strings.Contains(string(invoked), "--install-extension") {
		t.Fatalf("expected fake code CLI to receive --install-extension, got: %s (%v)", invoked, err)
	}
}

func TestClientInstallCommandOnExistingWorkspace(t *testing.T) {
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	for name, body := range map[string]string{
		"manifest.json": `{"id":"inbox-agents","version":"0.1.2"}`,
		"main.js":       `module.exports = {};`,
		"styles.css":    `.inbox {}`,
	} {
		w, _ := zw.Create(name)
		_, _ = w.Write([]byte(body))
	}
	_ = zw.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/inbox-obsidian.zip" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(zipBuf.Bytes())
	}))
	defer srv.Close()
	t.Setenv("INBOX_RELEASE_URL", srv.URL)

	root := t.TempDir()
	out := &bytes.Buffer{}
	if err := run([]string{"--workspace", root, "client", "install", "obsidian"}, strings.NewReader(""), out, out); err != nil {
		t.Fatalf("client install obsidian failed: %v\n%s", err, out.String())
	}
	if _, err := os.Stat(filepath.Join(root, ".obsidian", "plugins", "inbox-agents", "manifest.json")); err != nil {
		t.Fatalf("missing obsidian manifest after client install: %v", err)
	}
	if err := run([]string{"--workspace", root, "client", "install", "none"}, strings.NewReader(""), out, out); err == nil {
		t.Fatal("expected error for 'client install none'")
	}
}
