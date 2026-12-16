package main

import (
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/plugins/dreaming"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func doctorCommand(p workspace.Paths, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(out)
	compat := fs.Bool("compat", false, "run a pure read-only compatibility scan across all workspace tasks")
	repo := fs.String("repo", "", "optional Inbox source checkout path for version alignment checks")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *compat {
		cfg, err := settings.Load(p)
		if err != nil {
			return err
		}
		if err := runDoctorCompat(p, cfg, out); err != nil {
			return err
		}
		if *repo != "" {
			doctorAlignment(p, cfg, *repo, out)
		}
		return nil
	}
	return doctorWithRepo(p, *repo, out)
}

// runDoctorCompat performs a strictly read-only compatibility scan over every
// existing task in the workspace without writing or modifying any workspace file.
func runDoctorCompat(p workspace.Paths, cfg settings.Config, out io.Writer) error {
	start := time.Now()
	entries, err := os.ReadDir(p.TasksDir())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read tasks directory: %w", err)
	}
	var scanned, active, closed int
	var issues []string
	for _, entry := range entries {
		if !entry.IsDir() || !workspace.SafeID(entry.Name()) {
			continue
		}
		scanned++
		status, issue := inspectTaskCompat(p.Task(entry.Name()))
		if issue != "" {
			issues = append(issues, entry.Name()+": "+issue)
			continue
		}
		if status == "closed" {
			closed++
		} else {
			active++
		}
	}
	if _, err := workspace.ListProjects(p); err != nil {
		issues = append(issues, fmt.Sprintf("projects: %v", err))
	}
	if cfg.Plugins["dreaming"].Enabled {
		if _, err := dreaming.Collect(p, cfg, dreaming.DefaultOptions(), false); err != nil {
			issues = append(issues, fmt.Sprintf("dreaming.collect: %v", err))
		}
	}
	elapsed := time.Since(start).Round(time.Millisecond)
	fmt.Fprintf(out, "compat: scanned %d tasks (%d active, %d closed) in %s (read-only)\n", scanned, active, closed, elapsed)
	if len(issues) > 0 {
		for _, item := range issues {
			fmt.Fprintf(out, "  [fail] %s\n", item)
		}
		return fmt.Errorf("compat scan found %d issue(s)", len(issues))
	}
	fmt.Fprintln(out, "  [ok] all tasks, metadata, projects, and read-only collectors parsed cleanly")
	return nil
}

func inspectTaskCompat(taskDir string) (string, string) {
	receiptRaw, err := os.ReadFile(filepath.Join(taskDir, "receipt.md"))
	if err != nil {
		return "", fmt.Sprintf("receipt.md unreadable: %v", err)
	}
	fields, body := workspace.ReadDocument(string(receiptRaw))
	status := fields["status"]
	if !workspace.IsValidStatus(status) {
		return "", fmt.Sprintf("invalid receipt status %q", status)
	}
	if updated := strings.TrimSpace(fields["updated"]); updated != "" {
		if _, ok := workspace.ParseTimestamp(updated); !ok {
			return "", fmt.Sprintf("unparseable receipt updated timestamp %q", updated)
		}
	}
	_, _ = workspace.SplitAnswer(body)
	meta, err := workspace.ReadMeta(taskDir)
	if err != nil {
		return "", fmt.Sprintf("session.json invalid: %v", err)
	}
	if meta.Updated != "" {
		if _, ok := workspace.ParseTimestamp(meta.Updated); !ok {
			return "", fmt.Sprintf("unparseable meta updated timestamp %q", meta.Updated)
		}
	}
	if _, err := os.ReadFile(filepath.Join(taskDir, "request.md")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Sprintf("request.md unreadable: %v", err)
	}
	if _, err := workspace.ReadSubtasks(taskDir); err != nil {
		return "", fmt.Sprintf("subtasks.jsonl unreadable: %v", err)
	}
	return status, ""
}

func doctorAlignment(p workspace.Paths, cfg settings.Config, repoHint string, out io.Writer) {
	binPath := installedBinaryPath(p)
	binRev, binDirty := readBinaryRevision(binPath)
	repoDir := findInboxRepo(cfg, repoHint)
	if binRev == "" && repoDir == "" {
		return
	}
	if binRev != "" {
		dirtyNote := ""
		if binDirty {
			dirtyNote = " (dirty)"
		}
		fmt.Fprintf(out, "alignment: installed binary %s%s\n", shortRev(binRev), dirtyNote)
	}
	if repoDir != "" {
		reportGitAlignment(repoDir, binRev, binDirty, out)
		reportReleaseAlignment(repoDir, out)
		reportVSCodeAlignment(repoDir, out)
	}
}

func installedBinaryPath(p workspace.Paths) string {
	name := "inbox"
	if runtime.GOOS == "windows" {
		name = "inbox.exe"
	}
	return filepath.Join(p.State(), "bin", name)
}

func readBinaryRevision(path string) (string, bool) {
	info, err := buildinfo.ReadFile(path)
	if err != nil {
		return "", false
	}
	var rev string
	var dirty bool
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	return rev, dirty
}

func findInboxRepo(cfg settings.Config, hint string) string {
	isInboxRepo := func(dir string) bool {
		raw, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		return err == nil && strings.Contains(string(raw), "module github.com/inbox-dev/inbox")
	}
	if hint != "" && isInboxRepo(hint) {
		return hint
	}
	keys := make([]string, 0, len(cfg.Projects))
	for k := range cfg.Projects {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if isInboxRepo(cfg.Projects[k]) {
			return cfg.Projects[k]
		}
	}
	return ""
}

func gitRev(repoDir, ref string) string {
	out, err := exec.Command("git", "-C", repoDir, "rev-parse", "--verify", ref).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func shortRev(rev string) string {
	if len(rev) > 7 {
		return rev[:7]
	}
	return rev
}

func reportGitAlignment(repoDir, binRev string, binDirty bool, out io.Writer) {
	localMain := gitRev(repoDir, "refs/heads/main")
	originMain := gitRev(repoDir, "refs/remotes/origin/main")
	if localMain == "" {
		return
	}
	aligned := binRev != "" && !binDirty && binRev == localMain && (originMain == "" || localMain == originMain)
	if aligned {
		fmt.Fprintf(out, "  [ok] running binary == local main == origin/main (%s)\n", shortRev(localMain))
		return
	}
	fmt.Fprintf(out, "  [warn] version drift: binary=%s local-main=%s origin/main=%s\n", shortRev(binRev), shortRev(localMain), shortRev(originMain))
}

func reportReleaseAlignment(repoDir string, out io.Writer) {
	ref := "refs/heads/main"
	if gitRev(repoDir, ref) == "" {
		ref = "HEAD"
	}
	tagOut, err := exec.Command("git", "-C", repoDir, "describe", "--tags", "--abbrev=0", "--match", "v[0-9]*", ref).Output()
	if err != nil {
		return
	}
	tag := strings.TrimSpace(string(tagOut))
	if tag == "" {
		return
	}
	countOut, err := exec.Command("git", "-C", repoDir, "rev-list", "--count", tag+".."+ref).Output()
	if err != nil {
		return
	}
	ahead := strings.TrimSpace(string(countOut))
	if ahead == "0" {
		fmt.Fprintf(out, "  [ok] main matches latest release tag (%s)\n", tag)
		return
	}
	fmt.Fprintf(out, "  [info] pending release: main is %s commit(s) ahead of latest release tag %s (merge Release PR when ready)\n", ahead, tag)
}

func reportVSCodeAlignment(repoDir string, out io.Writer) {
	pkgPath := filepath.Join(repoDir, "clients", "vscode", "package.json")
	raw, err := os.ReadFile(pkgPath)
	if err != nil {
		return
	}
	var pkg struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(raw, &pkg) != nil || pkg.Version == "" {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return
	}
	matches, err := filepath.Glob(filepath.Join(home, ".vscode", "extensions", "inbox-dev.inbox-*"))
	if err != nil || len(matches) == 0 {
		return
	}
	sort.Strings(matches)
	latest := filepath.Base(matches[len(matches)-1])
	installedVer := strings.TrimPrefix(latest, "inbox-dev.inbox-")
	if installedVer == pkg.Version {
		fmt.Fprintf(out, "  [ok] vscode extension matches repo (%s)\n", installedVer)
		return
	}
	fmt.Fprintf(out, "  [warn] vscode extension drift: installed=%s repo=%s\n", installedVer, pkg.Version)
}
