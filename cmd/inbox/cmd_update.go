package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/service"
	"github.com/inbox-dev/inbox/internal/workspace"
)

type githubRelease struct {
	TagName string `json:"tag_name"`
	HTMLURL string `json:"html_url"`
	Body    string `json:"body"`
}

var (
	resolveExecutable = defaultResolveExecutable
	runBrewUpgrade    = defaultRunBrewUpgrade
	restartServiceCmd = defaultRestartServiceCmd
)

func updateCommand(p workspace.Paths, args []string, out io.Writer) error {
	lang := language(p)
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	checkOnly := fs.Bool("check", false, i18n.T(lang, "cli.update.flag.check"))
	showNotes := fs.Bool("notes", false, i18n.T(lang, "cli.update.flag.notes"))
	skipClients := fs.Bool("skip-clients", false, i18n.T(lang, "cli.update.flag.skip_clients"))
	noRestart := fs.Bool("no-restart", false, i18n.T(lang, "cli.update.flag.no_restart"))
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), clientInstallTimeout)
	defer cancel()
	rel, err := fetchLatestRelease(ctx)
	if err != nil {
		return fmt.Errorf("%s: %w", i18n.T(lang, "cli.update.err.fetch"), err)
	}
	latest := strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
	current := strings.TrimPrefix(strings.TrimSpace(version), "v")
	isDev := strings.Contains(current, "dev")
	hasUpdate := isDev || compareSemver(latest, current) > 0

	fmt.Fprintln(out, i18n.Tf(lang, "cli.update.version_line", current, latest))
	if body := strings.TrimSpace(rel.Body); body != "" && (hasUpdate || *checkOnly || *showNotes) {
		fmt.Fprintf(out, "\n%s\n%s\n\n", i18n.Tf(lang, "cli.update.notes_heading", rel.TagName), body)
	}
	if !hasUpdate {
		fmt.Fprintln(out, i18n.Tf(lang, "cli.update.up_to_date", current))
		return nil
	}
	if *checkOnly {
		fmt.Fprintln(out, i18n.Tf(lang, "cli.update.available_hint", rel.TagName))
		return nil
	}
	exePath, err := resolveExecutable()
	if err != nil {
		return err
	}
	method := detectInstallMethod(exePath, version)
	switch method {
	case "dev":
		fmt.Fprintln(out, i18n.T(lang, "cli.update.dev_build"))
		return nil
	case "homebrew":
		fmt.Fprintln(out, i18n.T(lang, "cli.update.via_homebrew"))
		if err := runBrewUpgrade(out); err != nil {
			return err
		}
	default:
		fmt.Fprintln(out, i18n.Tf(lang, "cli.update.downloading", rel.TagName))
		if err := replaceBinaryFromRelease(ctx, rel.TagName, exePath); err != nil {
			return err
		}
		fmt.Fprintln(out, i18n.Tf(lang, "cli.update.binary_updated", rel.TagName, exePath))
	}
	if !*skipClients {
		syncInstalledClients(p, rel.TagName, lang, out)
	}
	if !*noRestart {
		maybeRestartService(p, exePath, lang, out)
	}
	return nil
}

func fetchLatestRelease(ctx context.Context) (githubRelease, error) {
	url := strings.TrimSpace(os.Getenv("INBOX_RELEASE_API_URL"))
	if url == "" {
		url = "https://api.github.com/repos/inbox-dev/inbox/releases/latest"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return githubRelease{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "inbox-cli/"+version)
	resp, err := (&http.Client{Timeout: clientInstallTimeout}).Do(req)
	if err != nil {
		return githubRelease{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return githubRelease{}, fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
	}
	var rel githubRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rel); err != nil {
		return githubRelease{}, err
	}
	if strings.TrimSpace(rel.TagName) == "" {
		return githubRelease{}, errors.New("empty release tag")
	}
	return rel, nil
}

func compareSemver(a, b string) int {
	pa := parseSemverParts(a)
	pb := parseSemverParts(b)
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			if pa[i] > pb[i] {
				return 1
			}
			return -1
		}
	}
	return 0
}

func parseSemverParts(v string) [3]int {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if idx := strings.IndexAny(v, "-+"); idx >= 0 {
		v = v[:idx]
	}
	var parts [3]int
	for i, seg := range strings.Split(v, ".") {
		if i >= 3 {
			break
		}
		if n, err := strconv.Atoi(seg); err == nil {
			parts[i] = n
		}
	}
	return parts
}

func defaultResolveExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
		return resolved, nil
	}
	return exe, nil
}

func detectInstallMethod(exePath, ver string) string {
	if strings.Contains(ver, "dev") {
		return "dev"
	}
	slash := filepath.ToSlash(exePath)
	if strings.Contains(slash, "/Cellar/inbox/") || strings.Contains(slash, "/homebrew/") {
		return "homebrew"
	}
	return "binary"
}

func defaultRunBrewUpgrade(out io.Writer) error {
	brewBin, err := lookPath("brew")
	if err != nil {
		return errors.New("brew not found in PATH")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, brewBin, "upgrade", "inbox-dev/tap/inbox")
	cmd.Stdout = out
	cmd.Stderr = out
	return cmd.Run()
}

func releaseBinaryAssetName(goos, goarch string) (string, error) {
	switch goos {
	case "darwin", "linux":
		return fmt.Sprintf("inbox-%s-%s", goos, goarch), nil
	case "windows":
		return fmt.Sprintf("inbox-windows-%s.exe", goarch), nil
	default:
		return "", fmt.Errorf("unsupported platform %s/%s", goos, goarch)
	}
}

func replaceBinaryFromRelease(ctx context.Context, tag, exePath string) error {
	asset, err := releaseBinaryAssetName(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return err
	}
	tmpDir, err := os.MkdirTemp(filepath.Dir(exePath), ".inbox-update-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	binTmp := filepath.Join(tmpDir, asset)
	sumTmp := filepath.Join(tmpDir, "checksums.txt")
	if err := downloadReleaseAssetForTag(ctx, tag, asset, binTmp); err != nil {
		return err
	}
	if err := downloadReleaseAssetForTag(ctx, tag, "checksums.txt", sumTmp); err != nil {
		return err
	}
	if err := verifyFileChecksum(binTmp, sumTmp, asset); err != nil {
		return err
	}
	if err := os.Chmod(binTmp, 0755); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		backup := exePath + ".old"
		_ = os.Remove(backup)
		if err := os.Rename(exePath, backup); err != nil {
			return err
		}
	}
	return os.Rename(binTmp, exePath)
}

func verifyFileChecksum(binPath, checksumsPath, asset string) error {
	sumFile, err := os.Open(checksumsPath)
	if err != nil {
		return err
	}
	defer func() { _ = sumFile.Close() }()
	expected := ""
	scanner := bufio.NewScanner(sumFile)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == asset {
			expected = strings.ToLower(fields[0])
			break
		}
	}
	if expected == "" {
		return fmt.Errorf("missing SHA-256 entry for %s in checksums.txt", asset)
	}
	f, err := os.Open(binPath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	actual := hex.EncodeToString(h.Sum(nil))
	if actual != expected {
		return fmt.Errorf("SHA-256 mismatch for %s: got %s want %s", asset, actual, expected)
	}
	return nil
}

func syncInstalledClients(p workspace.Paths, tag, lang string, out io.Writer) {
	if hasInstalledVSCodeExtension() {
		installVSCodeClientForTag(p, tag, lang, out)
	}
	obsManifest := filepath.Join(p.Root, ".obsidian", "plugins", "inbox-agents", "manifest.json")
	if _, err := os.Stat(obsManifest); err == nil {
		installObsidianClientForTag(p, tag, lang, out)
	}
}

func hasInstalledVSCodeExtension() bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	for _, base := range []string{
		filepath.Join(home, ".vscode", "extensions", "inbox-dev.inbox-*"),
		filepath.Join(home, ".cursor", "extensions", "inbox-dev.inbox-*"),
	} {
		if matches, err := filepath.Glob(base); err == nil && len(matches) > 0 {
			return true
		}
	}
	return false
}

func maybeRestartService(p workspace.Paths, exePath, lang string, out io.Writer) {
	plan, err := service.Current(p)
	if err == nil {
		if _, statErr := os.Stat(plan.Path); statErr == nil {
			if restartErr := restartServiceCmd(exePath, p.Root, out); restartErr != nil {
				fmt.Fprintln(out, i18n.Tf(lang, "cli.update.service_restart_failed", restartErr))
			} else {
				fmt.Fprintln(out, i18n.T(lang, "cli.update.service_restarted"))
			}
			return
		}
	}
	if status, err := watcherStatus(p); err == nil && status == "running" {
		fmt.Fprintln(out, i18n.T(lang, "cli.update.restart_manual_hint"))
	}
}

func defaultRestartServiceCmd(exePath, root string, out io.Writer) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exePath, "--workspace", root, "service", "install")
	cmd.Stdout = out
	cmd.Stderr = out
	return cmd.Run()
}
