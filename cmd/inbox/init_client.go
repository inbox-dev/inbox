package main

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/workspace"
)

const vscodeWorkspaceExtensions = `{
  "recommendations": [
    "inbox-dev.inbox"
  ]
}
`

const (
	clientInstallTimeout = 30 * time.Second
	maxClientAssetBytes  = 32 << 20 // 32 MiB
)

func clientCommand(p workspace.Paths, args []string, out io.Writer) error {
	lang := language(p)
	if len(args) != 2 || args[0] != "install" {
		return errors.New(i18n.T(lang, "cli.client.usage"))
	}
	parsed, ok := parseInitClient(args[1])
	if !ok || parsed == "none" {
		return errors.New(i18n.T(lang, "cli.client.usage"))
	}
	installInitClient(p, parsed, lang, out)
	return nil
}

func resolveInitClient(scanner *bufio.Scanner, out io.Writer, lang string, interactive, explicit bool, raw string) (string, error) {
	answer := raw
	if interactive {
		defaultClient := "none"
		if explicit {
			defaultClient = raw
		}
		var err error
		answer, err = ask(scanner, out, i18n.T(lang, "cli.init.prompt.client"), defaultClient)
		if err != nil {
			return "", err
		}
	}
	parsed, ok := parseInitClient(answer)
	if !ok {
		return "", errors.New(i18n.T(lang, "cli.init.err.client"))
	}
	return parsed, nil
}

func parseInitClient(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "none", "no", "n", "skip", "don't need", "dont need", "3":
		return "none", true
	case "vscode", "code", "cursor", "1":
		return "vscode", true
	case "obsidian", "2":
		return "obsidian", true
	default:
		return "", false
	}
}

func clientReleaseAssetURLForTag(tag, asset string) string {
	if base := strings.TrimSpace(os.Getenv("INBOX_RELEASE_URL")); base != "" {
		return strings.TrimRight(base, "/") + "/" + asset
	}
	v := strings.TrimPrefix(strings.TrimSpace(tag), "v")
	if v != "" && !strings.Contains(v, "dev") {
		return fmt.Sprintf("https://github.com/inbox-dev/inbox/releases/download/v%s/%s", v, asset)
	}
	return "https://github.com/inbox-dev/inbox/releases/latest/download/" + asset
}

var detectVSCodeCLIs = defaultDetectVSCodeCLIs

func defaultDetectVSCodeCLIs() []detectedCLI {
	type candidate struct {
		id       string
		fallback string
	}
	candidates := []candidate{
		{id: "code", fallback: "/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code"},
		{id: "cursor", fallback: "/Applications/Cursor.app/Contents/Resources/app/bin/cursor"},
	}
	var found []detectedCLI
	for _, c := range candidates {
		if bin, err := lookPath(c.id); err == nil && bin != "" {
			found = append(found, detectedCLI{ID: c.id, Path: bin})
			continue
		}
		if runtime.GOOS == "darwin" {
			if info, err := os.Stat(c.fallback); err == nil && !info.IsDir() {
				found = append(found, detectedCLI{ID: c.id, Path: c.fallback})
			}
		}
	}
	return found
}

func downloadReleaseAssetForTag(ctx context.Context, tag, asset, dst string) error {
	url := clientReleaseAssetURLForTag(tag, asset)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: clientInstallTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(f, io.LimitReader(resp.Body, maxClientAssetBytes))
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func installInitClient(p workspace.Paths, client, lang string, out io.Writer) {
	switch client {
	case "vscode":
		installVSCodeClient(p, lang, out)
	case "obsidian":
		installObsidianClient(p, lang, out)
	}
}

func installVSCodeClient(p workspace.Paths, lang string, out io.Writer) {
	installVSCodeClientForTag(p, version, lang, out)
}

func installVSCodeClientForTag(p workspace.Paths, tag, lang string, out io.Writer) {
	extFile := filepath.Join(p.Root, ".vscode", "extensions.json")
	if _, err := os.Lstat(extFile); os.IsNotExist(err) {
		_ = workspace.AtomicWrite(extFile, []byte(vscodeWorkspaceExtensions), 0644)
	}
	clis := detectVSCodeCLIs()
	if len(clis) == 0 {
		fmt.Fprintln(out, i18n.T(lang, "cli.init.client.vscode_missing_cli"))
		return
	}
	tmpDir, err := os.MkdirTemp("", "inbox-vscode-*")
	if err != nil {
		fmt.Fprintln(out, i18n.Tf(lang, "cli.init.client.install_failed", "vscode", err))
		return
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	vsixPath := filepath.Join(tmpDir, "inbox-vscode.vsix")
	ctx, cancel := context.WithTimeout(context.Background(), clientInstallTimeout)
	defer cancel()
	if err := downloadReleaseAssetForTag(ctx, tag, "inbox-vscode.vsix", vsixPath); err != nil {
		fmt.Fprintln(out, i18n.Tf(lang, "cli.init.client.install_failed", "vscode", err))
		return
	}
	for _, cli := range clis {
		cmdCtx, cmdCancel := context.WithTimeout(context.Background(), clientInstallTimeout)
		cmd := exec.CommandContext(cmdCtx, cli.Path, "--install-extension", vsixPath, "--force")
		output, runErr := cmd.CombinedOutput()
		cmdCancel()
		if runErr != nil {
			detail := strings.TrimSpace(string(output))
			if detail == "" {
				detail = runErr.Error()
			}
			fmt.Fprintln(out, i18n.Tf(lang, "cli.init.client.install_failed", cli.ID, detail))
			continue
		}
		fmt.Fprintln(out, i18n.Tf(lang, "cli.init.client.vscode_installed", cli.ID))
	}
}

func installObsidianClient(p workspace.Paths, lang string, out io.Writer) {
	installObsidianClientForTag(p, version, lang, out)
}

func installObsidianClientForTag(p workspace.Paths, tag, lang string, out io.Writer) {
	tmpDir, err := os.MkdirTemp("", "inbox-obsidian-*")
	if err != nil {
		fmt.Fprintln(out, i18n.Tf(lang, "cli.init.client.install_failed", "obsidian", err))
		return
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	zipPath := filepath.Join(tmpDir, "inbox-obsidian.zip")
	ctx, cancel := context.WithTimeout(context.Background(), clientInstallTimeout)
	defer cancel()
	if err := downloadReleaseAssetForTag(ctx, tag, "inbox-obsidian.zip", zipPath); err != nil {
		fmt.Fprintln(out, i18n.Tf(lang, "cli.init.client.install_failed", "obsidian", err))
		return
	}
	pluginDir := filepath.Join(p.Root, ".obsidian", "plugins", "inbox-agents")
	if err := extractObsidianPluginZip(zipPath, pluginDir); err != nil {
		fmt.Fprintln(out, i18n.Tf(lang, "cli.init.client.install_failed", "obsidian", err))
		return
	}
	if err := enableObsidianCommunityPlugin(filepath.Join(p.Root, ".obsidian", "community-plugins.json"), "inbox-agents"); err != nil {
		fmt.Fprintln(out, i18n.Tf(lang, "cli.init.client.install_failed", "obsidian", err))
		return
	}
	fmt.Fprintln(out, i18n.Tf(lang, "cli.init.client.obsidian_installed", pluginDir))
}

func extractObsidianPluginZip(zipPath, pluginDir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer func() { _ = zr.Close() }()
	if err := os.MkdirAll(pluginDir, 0755); err != nil {
		return err
	}
	allowed := map[string]bool{"main.js": true, "manifest.json": true, "styles.css": true}
	extracted := 0
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		base := filepath.Base(f.Name)
		if !allowed[base] || strings.Contains(f.Name, "..") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		data, readErr := io.ReadAll(io.LimitReader(rc, maxClientAssetBytes))
		_ = rc.Close()
		if readErr != nil {
			return readErr
		}
		if err := workspace.AtomicWrite(filepath.Join(pluginDir, base), data, 0644); err != nil {
			return err
		}
		extracted++
	}
	if extracted == 0 {
		return fmt.Errorf("no Obsidian plugin files found in %s", filepath.Base(zipPath))
	}
	return nil
}

func enableObsidianCommunityPlugin(path, pluginID string) error {
	var enabled []string
	if raw, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
		_ = json.Unmarshal(raw, &enabled)
	}
	if !slices.Contains(enabled, pluginID) {
		enabled = append(enabled, pluginID)
	}
	out, err := json.MarshalIndent(enabled, "", "  ")
	if err != nil {
		return err
	}
	return workspace.AtomicWrite(path, append(out, '\n'), 0644)
}
