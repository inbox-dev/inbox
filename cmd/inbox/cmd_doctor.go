package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/notice"
	"github.com/inbox-dev/inbox/internal/runner"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

var doctorGOOS = runtime.GOOS

func doctor(p workspace.Paths, out io.Writer) error {
	return doctorWithRepo(p, "", out)
}

func doctorWithRepo(p workspace.Paths, repoHint string, out io.Writer) error {
	cfg, err := settings.Load(p)
	if err != nil {
		return err
	}
	lang := cfg.Language
	failures := 0
	if _, err = os.Stat(p.Config()); err != nil {
		fmt.Fprintln(out, i18n.T(lang, "cli.doctor.fail.init"))
		failures++
	}
	e, ok := cfg.Engines[cfg.DefaultExecutor]
	if !ok {
		return errors.New(i18n.T(lang, "cli.doctor.err.default_agent_missing"))
	}
	binary := e.Command
	if binary == "" {
		binary = cfg.DefaultExecutor
	}
	found, err := exec.LookPath(binary)
	if err != nil {
		fmt.Fprintln(out, i18n.Tf(lang, "cli.doctor.fail.harness", cfg.DefaultExecutor))
		failures++
	} else {
		fmt.Fprintln(out, i18n.Tf(lang, "cli.doctor.ok.harness", cfg.DefaultExecutor, found))
	}
	for name, dir := range cfg.Projects {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			fmt.Fprintln(out, i18n.Tf(lang, "cli.doctor.fail.project_dir", name))
			failures++
		}
	}
	if !cfg.Unattended {
		fmt.Fprintln(out, i18n.T(lang, "cli.doctor.info.unattended"))
	}
	if runtime.GOOS == "windows" {
		fmt.Fprintln(out, i18n.T(lang, "cli.doctor.info.windows"))
	}
	if doctorGOOS == "darwin" && cfg.Notifications {
		if cfg.NotificationCommand != "" {
			if _, ok := notice.ResolveMacNotifier(cfg.NotificationCommand); !ok {
				fmt.Fprintln(out, i18n.Tf(lang, "cli.doctor.fail.notification_command", cfg.NotificationCommand))
				failures++
			}
		} else if _, ok := notice.ResolveMacNotifier(""); !ok {
			fmt.Fprintln(out, i18n.T(lang, "cli.doctor.info.mac_notifier"))
		}
	}
	if cfg.CodexImport {
		if _, err := exec.LookPath("sqlite3"); err != nil {
			fmt.Fprintln(out, i18n.T(lang, "cli.doctor.fail.sqlite3"))
			failures++
		}
	}
	if cfg.Phone.Enabled && runtime.GOOS != "darwin" {
		fmt.Fprintln(out, i18n.T(lang, "cli.doctor.fail.notes_macos"))
		failures++
	}
	failures += doctorRemote(p, cfg, out)
	doctorModels(p, cfg, out)
	fmt.Fprintln(out, i18n.Tf(lang, "cli.doctor.platform", runtime.GOOS, runtime.GOARCH, p.Root))
	doctorAlignment(p, cfg, repoHint, out)
	if failures > 0 {
		return errors.New(i18n.Tf(lang, "cli.doctor.summary.failures", failures))
	}
	return nil
}

func doctorRemote(p workspace.Paths, cfg settings.Config, out io.Writer) int {
	if !cfg.Remote.Enabled {
		return 0
	}
	dir, err := cfg.Remote.ResolvedDir()
	if err != nil || dir == "" {
		fmt.Fprintf(out, "FAIL remote sync dir invalid: %v\n", err)
		return 1
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		fmt.Fprintf(out, "FAIL remote sync dir unavailable: %s\n", dir)
		return 1
	}
	if raw, readErr := os.ReadFile(filepath.Join(p.State(), "remote-error.txt")); readErr == nil && strings.TrimSpace(string(raw)) != "" {
		fmt.Fprintf(out, "WARN remote sync last error: %s\n", strings.TrimSpace(string(raw)))
	}
	fmt.Fprintf(out, "OK   remote sync dir: %s (%s)\n", dir, cfg.Remote.EffectiveSubmitMode())
	return 0
}

func doctorModels(p workspace.Paths, cfg settings.Config, out io.Writer) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	report, err := runner.CheckModels(ctx, p, cfg, false)
	if err != nil {
		return
	}
	for _, e := range report.Engines {
		if e.ProbeError != "" {
			continue
		}
		for _, inv := range e.Invalid {
			fmt.Fprintf(out, "WARN model %q (%s · %s) not found in %s; run `inbox models replace %s <new>`\n", inv.Model, inv.Source, inv.Field, e.Engine, inv.Model)
		}
	}
}
