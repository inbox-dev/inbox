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
	return []string{"status", "collect", "audit-artifacts", "archive-artifacts", "validate", "commit", "prompts"}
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
	if language == "en" {
		item.Name = "Dreaming"
		item.Description = "Consolidate knowledge pages, enforce budgets/links, and audit artifacts with zero external runtime."
	} else {
		item.Name = "Dreaming（知识与成果巩固）"
		item.Description = "零外部依赖的纯 Go 知识巩固、预算/断链门禁与成果体检插件。"
	}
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
		return fmt.Errorf(localized(cfg.Language, "Projects path is not a directory: %s", "项目路径不是目录：%s"), projectsDir)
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
			return fmt.Errorf(
				localized(cfg.Language, "Dreaming task %s is running; stop it or wait for it to finish before disabling", "Dreaming/知识委托 %s 正在运行；请先停止或等待本轮完成，再停用插件"),
				task.ID,
			)
		}
	}
	return nil
}

func (Plugin) AllowTask(_ settings.Config, _ string) bool { return true }

func (Plugin) PromptFragment(p workspace.Paths, c settings.Config) string {
	root := p.ProjectsDir()
	if c.Language == "en" {
		return "Dreaming knowledge plugin is enabled. If this task relates to previous work, check the relevant project's INDEX.md and one or two knowledge pages under " + root + "/<project>/knowledge/. Treat historical or agent-consolidated notes as leads; verify current facts and cite original records when answering history questions.\n"
	}
	return "Dreaming 知识插件已启用。如果本任务涉及过去的工作，先查看 " + root + "/<project>/INDEX.md 与 knowledge/ 下的相关主题页；历史或 AI 整理内容只作线索，当前事实需核验，回答历史问题时链接原始记录。\n"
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
			return "", "", errors.New(localized(c.Language, "A recall question is required", "请先输入要查询的历史问题"))
		}
		if c.Language == "en" {
			return "Recall previous work", "Answer this history question: " + query + "\nStart with relevant project indexes and knowledge pages in " + root + "/<project>/knowledge/, then inspect original requests, replies, receipts and artifacts in this workspace as needed. Cite original file links for each conclusion. Distinguish user-confirmed decisions, agent summaries and facts verified now. Do not mutate the knowledge base.\n", nil
		}
		return "查询过去的工作", "回答这条历史问题：" + query + "\n先查 " + root + "/<project>/knowledge/ 的相关主题页与项目 INDEX.md，再按需查本工作区原始委托、答复、回执和成果。每项结论附原始文件链接，区分用户确认的决定、AI 整理和本轮核验的事实。不要修改知识库。\n", nil
	case "update":
		if c.Language == "en" {
			return "Dreaming consolidation", "Run `inbox --workspace " + p.Root + " plugin dreaming collect --out TASK/scratch/dreaming-batch.json` and `audit-artifacts`, consolidate changed topics in " + root + "/<project>/knowledge/ in place without inventing user approval, then verify with `validate` and finalize with `commit`.\n", nil
		}
		return "Dreaming 知识巩固", "运行 `inbox --workspace " + p.Root + " plugin dreaming collect --out TASK/scratch/dreaming-batch.json` 与 `audit-artifacts`，按主题原位更新 " + root + "/<project>/knowledge/（保留来源链接，AI 整理内容标明未经用户复核），最后用 `validate` 校验并通过 `commit` 原子提交。\n", nil
	default:
		return "", "", fmt.Errorf(localized(c.Language, "Unsupported Dreaming action %q", "不支持的 Dreaming 操作 %q"), action)
	}
}

func (Plugin) RunTool(p workspace.Paths, cfg settings.Config, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("dreaming tool required: status|collect|audit-artifacts|archive-artifacts|validate|commit|prompts")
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
		name := "consolidate-topic"
		if len(args) > 1 && args[1] != "" {
			name = args[1]
		}
		raw, err := promptFS.ReadFile("prompts/" + name + ".md")
		if err != nil {
			return fmt.Errorf("unknown prompt %q (available: consolidate-topic, compact-topic)", name)
		}
		_, err = out.Write(raw)
		return err

	default:
		return fmt.Errorf("unknown dreaming tool %q", args[0])
	}
}

// MaintenanceTemplate returns the default nightly schedule document for Dreaming.
func MaintenanceTemplate(language string) string {
	body := "Run Dreaming nightly consolidation:\n1. `inbox plugin dreaming collect --require-clean --out TASK/scratch/dreaming-batch.json`\n2. `inbox plugin dreaming audit-artifacts --out-json TASK/scratch/artifacts-audit.json --out-md TASK/scratch/artifacts-suggestions.md`\n3. Consolidate changed topics in `projects/<project>/knowledge/` following `inbox plugin dreaming prompts consolidate-topic`.\n4. Validate with `inbox plugin dreaming validate` and finalize with `inbox plugin dreaming commit --batch-json TASK/scratch/dreaming-batch.json`.\n"
	if language != "en" {
		body = "执行每日 Dreaming 知识与成果巩固：\n1. 运行 `inbox plugin dreaming collect --require-clean --out TASK/scratch/dreaming-batch.json` 采集增量任务。\n2. 运行 `inbox plugin dreaming audit-artifacts --out-json TASK/scratch/artifacts-audit.json --out-md TASK/scratch/artifacts-suggestions.md` 执行只读成果体检。\n3. 参照 `inbox plugin dreaming prompts consolidate-topic` 按主题原位更新 `projects/<project>/knowledge/`（AI 整理内容标明未经用户复核）。\n4. 运行 `inbox plugin dreaming validate` 通过预算与断链校验后，执行 `inbox plugin dreaming commit --batch-json TASK/scratch/dreaming-batch.json` 完成原子提交。\n"
	}
	return workspace.Document(map[string]string{"schedule": "0 23 * * *", "plugin": ID}, body)
}

func localized(lang, en, zh string) string {
	if lang == "en" {
		return en
	}
	return zh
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
