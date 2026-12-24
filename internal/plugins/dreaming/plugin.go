package dreaming

import (
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/plugin"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

//go:embed prompts/*.md
var promptFS embed.FS

// Plugin is the official bundled Inbox Dreaming capability plugin.
type Plugin struct{}

func New() Plugin { return Plugin{} }

var (
	_ plugin.ToolPlugin    = Plugin{}
	_ plugin.AliasProvider = Plugin{}
)

func (Plugin) ID() string        { return ID }
func (Plugin) Aliases() []string { return []string{LegacyAlias} }

func (Plugin) Tools() []string {
	return []string{"status", "collect", "audit-artifacts", "archive-artifacts", "ideas", "pins", "validate", "commit", "prompts"}
}

func (Plugin) Descriptor(language string, config settings.PluginConfig) plugin.Descriptor {
	item := plugin.Descriptor{
		ID:            ID,
		Version:       "1.0.0",
		RequiresInbox: "0.1",
		Source:        "builtin",
		Aliases:       []string{LegacyAlias},
		Contributes:   []string{"task-guidance", "recall", "update", "maintenance-schedule", "tools"},
		Tools:         Plugin{}.Tools(),
		Reads:         []string{".inbox/tasks", "projects/*/artifacts", "projects/*/knowledge"},
		Writes:        []string{"projects/*/knowledge", "projects/*/artifacts/_archive", ".inbox/state/dreaming-state.json"},
		Enabled:       config.Enabled,
		Maintenance:   config.Maintenance,
	}
	item.Name = i18n.T(language, "plugin.dreaming.name")
	item.Description = i18n.T(language, "plugin.dreaming.description")
	return item
}

func (Plugin) ValidateConfig(config settings.PluginConfig) error {
	if config.Maintenance && !config.Enabled {
		return errors.New("dreaming maintenance requires the plugin to be enabled")
	}
	return nil
}

func (Plugin) OnEnable(p workspace.Paths, cfg settings.Config, next settings.PluginConfig) error {
	projectsDir := p.ProjectsDir()
	if err := os.MkdirAll(projectsDir, 0700); err != nil {
		return err
	}
	info, err := os.Stat(projectsDir)
	if err != nil || !info.IsDir() {
		return errors.New(i18n.Tf(cfg.Language, "plugin.dreaming.err.projects_not_dir", projectsDir))
	}
	if next.Maintenance {
		schedPath := filepath.Join(p.Root, "settings", "schedules", MaintenanceSchedule+".md")
		legacyPath := filepath.Join(p.Root, "settings", "schedules", LegacySchedule+".md")
		if _, err := os.Lstat(schedPath); errors.Is(err, os.ErrNotExist) {
			if _, legacyErr := os.Lstat(legacyPath); errors.Is(legacyErr, os.ErrNotExist) {
				return workspace.AtomicWrite(schedPath, []byte(MaintenanceTemplate(cfg.Language)), 0600)
			}
		} else if err != nil {
			return err
		}
	}
	return nil
}

func (Plugin) OnDisable(p workspace.Paths, cfg settings.Config) error {
	tasks, err := workspace.List(p)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, task := range tasks {
		if task.Status != "running" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(task.Path, "request.md"))
		if err != nil {
			continue
		}
		fields, _ := workspace.ReadDocument(string(raw))
		if fields["plugin"] == ID || fields["plugin"] == LegacyAlias {
			return errors.New(i18n.Tf(cfg.Language, "plugin.dreaming.err.running", task.ID))
		}
	}
	return nil
}

func (Plugin) AllowTask(_ settings.Config, _ string) bool { return true }

func (Plugin) PromptFragment(p workspace.Paths, c settings.Config) string {
	return i18n.Tf(c.Language, "plugin.dreaming.prompt_fragment", p.ProjectsDir())
}

func (Plugin) TransformDraft(_ workspace.Paths, _ settings.Config, _, draft string) string {
	return draft
}

func (Plugin) RunAction(p workspace.Paths, c settings.Config, action, query string) (string, string, error) {
	root := p.ProjectsDir()
	switch action {
	case "recall":
		query = strings.TrimSpace(query)
		if query == "" {
			return "", "", errors.New(i18n.T(c.Language, "plugin.dreaming.err.recall_required"))
		}
		return i18n.T(c.Language, "plugin.dreaming.action.recall.title"),
			i18n.Tf(c.Language, "plugin.dreaming.action.recall.body", query, root),
			nil
	case "update":
		return i18n.T(c.Language, "plugin.dreaming.action.update.title"),
			i18n.Tf(c.Language, "plugin.dreaming.action.update.body", p.Root, root),
			nil
	default:
		return "", "", errors.New(i18n.Tf(c.Language, "plugin.dreaming.err.unsupported_action", action))
	}
}

func (Plugin) RunTool(p workspace.Paths, cfg settings.Config, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("dreaming tool required: status|collect|audit-artifacts|archive-artifacts|ideas|pins|validate|commit|prompts")
	}
	opts := DefaultOptions()
	switch args[0] {
	case "status":
		val := Validate(p, opts, false, true)
		col, err := Collect(p, cfg, opts, false)
		if err != nil {
			return err
		}
		payload := map[string]any{
			"plugin":          ID,
			"version":         "1.0.0",
			"workspace":       p.Root,
			"knowledge":       val,
			"collect_preview": col.Summary,
		}
		if err := encodeJSON(out, payload); err != nil {
			return err
		}
		if !val.OK {
			return errors.New("knowledge validation failed")
		}
		return nil

	case "collect":
		fs := flag.NewFlagSet("collect", flag.ContinueOnError)
		outFile := fs.String("out", "", "write collected batch JSON to file")
		bootstrapOnly := fs.Bool("bootstrap-only", false, "seed baseline hashes without queueing old items")
		requireClean := fs.Bool("require-clean", false, "fail if knowledge git repo has uncommitted changes")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *requireClean {
			val := Validate(p, opts, true, false)
			if !val.OK {
				_ = encodeJSON(out, map[string]any{"ok": false, "errors": val.Errors})
				return fmt.Errorf("knowledge repo dirty: %s", strings.Join(val.Errors, "; "))
			}
		}
		batch, err := Collect(p, cfg, opts, *bootstrapOnly)
		if err != nil {
			return err
		}
		if *outFile != "" {
			if err := writeJSONFile(*outFile, batch); err != nil {
				return err
			}
			return encodeJSON(out, map[string]any{"ok": true, "out": *outFile, "summary": batch.Summary})
		}
		return encodeJSON(out, batch)

	case "audit-artifacts":
		fs := flag.NewFlagSet("audit-artifacts", flag.ContinueOnError)
		outJSON := fs.String("out-json", "", "write machine-readable audit JSON")
		outMD := fs.String("out-md", "", "write checkbox checklist Markdown")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		report := AuditArtifacts(p, opts)
		if *outJSON != "" {
			if err := writeJSONFile(*outJSON, report); err != nil {
				return err
			}
		}
		if *outMD != "" {
			if err := workspace.AtomicWrite(*outMD, []byte(RenderChecklistMarkdown(report)), 0600); err != nil {
				return err
			}
		}
		summary := map[string]any{
			"ok":                   true,
			"total_files":          report.TotalFiles,
			"total_mb":             float64(int(float64(report.TotalBytes)/(1024*1024)*100+0.5)) / 100,
			"broken_symlinks":      len(report.BrokenSymlinks),
			"duplicate_dirs":       len(report.DuplicateDirs),
			"build_leaks":          len(report.BuildLeaks),
			"oversized_bundles":    len(report.OversizedBundles),
			"oversized_files":      len(report.OversizedFiles),
			"stale_snapshots":      report.StaleSnapshotsCount,
			"promotion_candidates": len(report.PromotionCandidates),
			"out_json":             *outJSON,
			"out_md":               *outMD,
		}
		return encodeJSON(out, summary)

	case "archive-artifacts":
		fs := flag.NewFlagSet("archive-artifacts", flag.ContinueOnError)
		groupsRaw := fs.String("groups", "", "comma-separated groups to soft-archive (A,D)")
		dryRun := fs.Bool("dry-run", false, "preview without moving files")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		groups := map[string]bool{}
		for _, g := range strings.Split(*groupsRaw, ",") {
			g = strings.ToUpper(strings.TrimSpace(g))
			if g == "" {
				continue
			}
			if g != "A" && g != "D" {
				return fmt.Errorf("unsupported archive group %q (allowed: A, D)", g)
			}
			groups[g] = true
		}
		if len(groups) == 0 {
			return errors.New("--groups is required (e.g. --groups A,D)")
		}
		res, err := SoftArchiveGroups(p, opts, groups, *dryRun)
		if err != nil {
			return err
		}
		return encodeJSON(out, res)

	case "ideas", "pins":
		return runMemoryTool(p, args[0], args[1:], out)

	case "validate":
		fs := flag.NewFlagSet("validate", flag.ContinueOnError)
		requireClean := fs.Bool("require-clean", false, "fail if knowledge git repo has uncommitted edits")
		noLinks := fs.Bool("no-links", false, "skip link existence checks")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		res := Validate(p, opts, *requireClean, !*noLinks)
		if err := encodeJSON(out, res); err != nil {
			return err
		}
		if !res.OK {
			return errors.New("knowledge validation failed")
		}
		return nil

	case "commit":
		fs := flag.NewFlagSet("commit", flag.ContinueOnError)
		batchJSON := fs.String("batch-json", "", "batch JSON produced by collect")
		message := fs.String("message", "", "git commit message")
		var processed multiFlag
		var files multiFlag
		fs.Var(&processed, "processed-id", "restrict state update to specific task ID (repeatable)")
		fs.Var(&files, "file", "specific relative file in library/knowledge to stage (repeatable)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		res, err := Commit(p, opts, CommitOptions{
			BatchJSON:    *batchJSON,
			Message:      *message,
			Files:        files,
			ProcessedIDs: processed,
		})
		_ = encodeJSON(out, res)
		return err

	case "prompts":
		return runPromptsTool(args[1:], out)

	default:
		return fmt.Errorf("unknown dreaming tool %q", args[0])
	}
}

func runPromptsTool(args []string, out io.Writer) error {
	name := "consolidate-topic"
	if len(args) > 0 && args[0] != "" {
		name = args[0]
	}
	raw, err := promptFS.ReadFile("prompts/" + name + ".md")
	if err != nil {
		return fmt.Errorf("unknown prompt %q (available: consolidate-topic, compact-topic, maintain-ideas)", name)
	}
	_, err = out.Write(raw)
	return err
}

// MaintenanceTemplate returns the default nightly schedule document for Dreaming.
func MaintenanceTemplate(language string) string {
	body := i18n.Template(language, "dreaming-maintenance.md")
	return workspace.Document(map[string]string{"schedule": "0 23 * * *", "plugin": ID}, body)
}

func encodeJSON(out io.Writer, value any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(value)
}

type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }
func (m *multiFlag) Set(value string) error {
	*m = append(*m, value)
	return nil
}
