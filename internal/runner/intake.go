package runner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/plugins"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/templates"
	"github.com/inbox-dev/inbox/internal/workspace"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func (s *Service) intake(ctx context.Context, cfg settings.Config) error {
	s.intakeMu.Lock()
	defer s.intakeMu.Unlock()
	var failures []error
	if err := s.syncComposeTemplate(cfg); err != nil {
		slog.Warn("compose template sync deferred", "error", err)
		failures = append(failures, fmt.Errorf("compose template: %w", err))
	}
	sources := []string{filepath.Join(s.paths.Root, "new.md"), filepath.Join(s.paths.Root, "compose.md")}
	inbox := s.paths.Queue()
	entries, err := os.ReadDir(inbox)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".md") {
			sources = append(sources, filepath.Join(inbox, entry.Name()))
		}
	}
	for _, source := range sources {
		compose := source == filepath.Join(s.paths.Root, "new.md") || source == filepath.Join(s.paths.Root, "compose.md")
		if err := s.intakeSource(ctx, cfg, source, compose); err != nil {
			slog.Warn("intake source deferred", "source", filepath.Base(source), "error", err)
			failures = append(failures, fmt.Errorf("%s: %w", filepath.Base(source), err))
		}
	}
	if err := s.syncClassificationStatus(cfg); err != nil {
		failures = append(failures, err)
	}
	return errors.Join(failures...)
}

func composeTemplateFingerprint(raw []byte) string {
	cleaned := acceptedRE.ReplaceAllString(strings.ReplaceAll(string(raw), "\r\n", "\n"), "")
	cleaned = strings.TrimRight(cleaned, "\n")
	sum := sha256.Sum256([]byte(cleaned))
	return hex.EncodeToString(sum[:])
}

func composeFingerprintPath(root string) string {
	return filepath.Join(workspace.New(root).State(), "compose-template.sha256")
}

func readComposeFingerprint(root string) string {
	data, err := os.ReadFile(composeFingerprintPath(root))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func writeComposeFingerprint(root, fp string) error {
	return workspace.AtomicWrite(composeFingerprintPath(root), []byte(fp+"\n"), 0600)
}

func isLegacyEmptyCompose(fm map[string]string) bool {
	for k, v := range fm {
		if strings.TrimSpace(v) != "" {
			return false
		}
		if k != "project" && k != "goal" && k != "model" {
			return false
		}
	}
	return true
}

func (s *Service) syncComposeTemplate(cfg settings.Config) error {
	desired := templates.ComposeForConfig(cfg)
	desiredFP := composeTemplateFingerprint(desired)
	savedFP := readComposeFingerprint(s.paths.Root)
	for _, name := range []string{"new.md", "compose.md"} {
		source := filepath.Join(s.paths.Root, name)
		raw, err := os.ReadFile(source)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		savedInfo, err := os.Stat(source)
		if err != nil {
			return err
		}
		fm, body := workspace.ReadDocument(string(raw))
		stripped := strings.TrimSpace(acceptedRE.ReplaceAllString(commentsRE.ReplaceAllString(body, ""), ""))
		if stripped != "" {
			continue
		}
		currentFP := composeTemplateFingerprint(raw)
		if currentFP == desiredFP {
			if savedFP != desiredFP {
				_ = writeComposeFingerprint(s.paths.Root, desiredFP)
			}
			continue
		}
		if (savedFP == "" || currentFP != savedFP) && !isLegacyEmptyCompose(fm) {
			continue
		}
		next := append([]byte(nil), desired...)
		if notices := acceptedRE.FindAllString(body, -1); len(notices) > 0 {
			next = append(next, '\n')
			for _, notice := range notices {
				next = append(next, notice...)
			}
			if !bytes.HasSuffix(next, []byte("\n")) {
				next = append(next, '\n')
			}
		}
		latest, err := os.ReadFile(source)
		latestInfo, statErr := os.Stat(source)
		if err != nil || statErr != nil || !bytes.Equal(latest, raw) || !latestInfo.ModTime().Equal(savedInfo.ModTime()) {
			continue
		}
		mode := savedInfo.Mode().Perm()
		if mode == 0 {
			mode = 0644
		}
		if err := workspace.AtomicWrite(source, next, mode); err != nil {
			return err
		}
		_ = writeComposeFingerprint(s.paths.Root, desiredFP)
		savedFP = desiredFP
		slog.Info("compose template synced", "source", name, "engine", cfg.DefaultExecutor)
	}
	return nil
}

func isAutoProject(cfg settings.Config, project string) bool {
	p := strings.TrimSpace(project)
	if p == "" {
		return true
	}
	return strings.EqualFold(p, "auto") && cfg.Projects[p] == ""
}

func resolveIntakeModel(cfg settings.Config, fm map[string]string) (engine, model, effort string) {
	return resolveIntakeModelForTask(cfg, fm, strings.TrimSpace(fm["parent"]) != "")
}

func resolveIntakeModelForTask(cfg settings.Config, fm map[string]string, isSubtask bool) (engine, model, effort string) {
	rawEngine := strings.TrimSpace(fm["engine"])
	rawModel := strings.TrimSpace(fm["model"])
	rawEffort := strings.ToLower(strings.TrimSpace(fm["effort"]))
	if rawEffort == "" {
		rawEffort = strings.ToLower(strings.TrimSpace(fm["reasoning_effort"]))
	}
	defaultEngine := strings.TrimSpace(cfg.DefaultExecutor)
	defaultModel := strings.TrimSpace(cfg.Engines[defaultEngine].Model)
	defaultEffort := strings.ToLower(strings.TrimSpace(cfg.Engines[defaultEngine].ReasoningEffort))
	if isSubtask {
		defaultEngine, defaultModel, defaultEffort = cfg.ResolveSubtaskDefaults()
	}

	targetEngine := rawEngine
	targetModel := rawModel
	targetEffort := rawEffort

	if isSubtask {
		if targetEngine == "" && !strings.Contains(targetModel, "/") {
			targetEngine = defaultEngine
		}
		if targetModel == "" && (rawEngine == "" || rawEngine == defaultEngine) {
			targetModel = defaultModel
		}
		if targetEffort == "" && (rawEngine == "" || rawEngine == defaultEngine) {
			targetEffort = defaultEffort
		}
	}

	if rawEngine != "" && rawEngine != defaultEngine {
		if targetModel == defaultModel {
			targetModel = ""
		}
		if targetEffort == defaultEffort {
			targetEffort = ""
		}
	}
	resolvedEngine, resolvedModel, err := resolveExecutorModel(cfg, targetEngine, targetModel)
	if err != nil {
		return targetEngine, targetModel, targetEffort
	}
	if rawEngine != "" && resolvedEngine != rawEngine && targetEffort == defaultEffort {
		targetEffort = ""
	}
	if targetEffort == "" {
		if isSubtask && resolvedEngine == defaultEngine {
			targetEffort = defaultEffort
		} else {
			targetEffort = strings.ToLower(strings.TrimSpace(cfg.Engines[resolvedEngine].ReasoningEffort))
		}
	}
	return resolvedEngine, resolvedModel, targetEffort
}

func (s *Service) intakeSource(ctx context.Context, cfg settings.Config, source string, compose bool) error {
	data, err := os.ReadFile(source)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	savedInfo, err := os.Stat(source)
	if err != nil {
		return err
	}
	fm, body := workspace.ReadDocument(string(data))
	body = commentsRE.ReplaceAllString(body, "")
	if compose {
		body = acceptedRE.ReplaceAllString(body, "")
	}
	if strings.TrimSpace(body) == "" {
		return nil
	}
	clean := workspace.Document(fm, strings.TrimSpace(body)+"\n")
	// Programmatic submissions in .inbox/queue/ are written atomically by `inbox submit`
	// or `inbox api submit` and should not sit behind editor-save quiet debounce.
	if compose && !quiet(source, cfg.QuietSeconds) {
		return nil
	}
	currentInfo, err := os.Stat(source)
	if err != nil || !currentInfo.ModTime().Equal(savedInfo.ModTime()) {
		return err
	}
	title := strings.TrimSuffix(filepath.Base(source), ".md")
	if compose {
		title = firstLine(body)
	}
	explicitSlug := strings.TrimSpace(fm["slug"])
	if explicitSlug == "" {
		explicitSlug = strings.TrimSpace(fm["id"])
	}
	if explicitSlug != "" {
		if !workspace.SafeID(explicitSlug) {
			return fmt.Errorf("invalid explicit slug %q", explicitSlug)
		}
		title = explicitSlug
	}
	parent := strings.TrimSpace(fm["parent"])
	if parent != "" && !workspace.SafeID(parent) {
		return fmt.Errorf("invalid parent task id %q", parent)
	}
	needSlug := explicitSlug == "" && (compose || workspace.NewID(title) == "task")
	needProject := isAutoProject(cfg, fm["project"]) && len(cfg.Projects) > 1 && parent == ""
	var naming *workspace.PendingNaming
	if cfg.AutoClassify && (needSlug || needProject) {
		naming = &workspace.PendingNaming{Slug: needSlug, Project: needProject}
		if needSlug {
			digest := sha256.Sum256([]byte(source + "\x00" + clean))
			title = "pending-" + hex.EncodeToString(digest[:6])
		}
	}
	current, err := os.ReadFile(source)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !bytes.Equal(current, data) {
		return nil
	}
	currentInfo, err = os.Stat(source)
	if err != nil || !currentInfo.ModTime().Equal(savedInfo.ModTime()) {
		return err
	}
	var accepted string
	if err := s.createNamed(ctx, cfg, title, clean, "", source, "", naming, false, &accepted); err != nil {
		return err
	}
	current, err = os.ReadFile(source)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	currentInfo, statErr := os.Stat(source)
	if statErr != nil || !bytes.Equal(current, data) || !currentInfo.ModTime().Equal(savedInfo.ModTime()) {
		return nil
	}
	if compose {
		baseTemplate := templates.ComposeForConfig(cfg)
		next := append([]byte(nil), baseTemplate...)
		if notice := composeAcceptedNotice(cfg, accepted, body); notice != "" {
			next = append(next, []byte(notice)...)
		}
		if err := workspace.AtomicWrite(source, next, 0644); err != nil {
			return err
		}
		_ = writeComposeFingerprint(s.paths.Root, composeTemplateFingerprint(baseTemplate))
	} else if err := os.Remove(source); err != nil {
		return err
	}
	return nil
}

func composeAcceptedNotice(cfg settings.Config, accepted, body string) string {
	if accepted == "" {
		return ""
	}
	stamp := time.Now().Format("2006-01-02 15:04")
	label := strings.TrimSpace(firstLine(body))
	if chars := []rune(label); len(chars) > 36 {
		label = string(chars[:36]) + "…"
	}
	if label == "" || label == "task" {
		label = filepath.Base(accepted)
	}
	label = strings.NewReplacer("[", "\\[", "]", "\\]", "\n", " ", "\r", " ").Replace(label)
	rel := filepath.ToSlash(filepath.Join(".inbox", "tasks", filepath.Base(accepted), "receipt.md"))
	prefix := i18n.T(cfg.Language, "runner.intake.accepted")
	return fmt.Sprintf("\n> %s %s [%s](%s)\n", stamp, prefix, label, rel)
}

var commentsRE = regexp.MustCompile(`(?s)<!--.*?-->`)
var acceptedRE = regexp.MustCompile(`(?m)^> [0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2} (?:` + joinRegexAlts(i18n.AllValues("runner.intake.accepted"), "Accepted / 已收下。", "这段和刚派发过的一条一字不差，没有再派发。") + `)[^\n]*\n?`)

func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(strings.TrimLeft(line, "#- "))
		if line != "" {
			return line
		}
	}
	return "task"
}
func quiet(path string, seconds int) bool {
	st, err := os.Stat(path)
	if err != nil {
		return false
	}
	if seconds < 0 {
		seconds = 0
	}
	return time.Since(st.ModTime()) >= time.Duration(seconds)*time.Second
}

func (s *Service) create(ctx context.Context, cfg settings.Config, title, raw, schedule, source, occurrence string) error {
	return s.createNamed(ctx, cfg, title, raw, schedule, source, occurrence, nil, false, nil)
}

func (s *Service) createNamed(ctx context.Context, cfg settings.Config, title, raw, schedule, source, occurrence string, naming *workspace.PendingNaming, queueOnly bool, accepted *string) error {
	fm, body := workspace.ReadDocument(raw)
	if strings.TrimSpace(body) == "" {
		return nil
	}
	id := title
	if !workspace.SafeID(id) {
		id = workspace.NewID(title)
	}
	if !workspace.SafeID(id) {
		return fmt.Errorf("unsafe generated id")
	}
	// A deterministic source digest guards the crash window between task creation and intake deletion.
	identitySource := source
	if filepath.Dir(source) == s.paths.Root && (filepath.Base(source) == "new.md" || filepath.Base(source) == "compose.md") {
		identitySource = filepath.Join(s.paths.Root, "new.md")
	}
	identity := identitySource + "\x00" + raw
	if occurrence != "" {
		identity += "\x00" + occurrence
	}
	digest := sha256.Sum256([]byte(identity))
	marker := hex.EncodeToString(digest[:])
	taskPath := s.paths.Task(id)
	for n := 2; ; n++ {
		if _, err := os.Stat(taskPath); errors.Is(err, os.ErrNotExist) {
			break
		}
		if existing, err := os.ReadFile(filepath.Join(taskPath, ".run", "intake.sha256")); err == nil && string(existing) == marker {
			if accepted != nil {
				*accepted = taskPath
			}
			return nil
		}
		taskPath = s.paths.Task(id + "-" + strconv.Itoa(n))
	}
	stage, err := os.MkdirTemp(s.paths.State(), "creating-"+filepath.Base(taskPath)+"-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stage) }()
	for _, part := range []string{"attachments", "scratch", ".run"} {
		if err := os.MkdirAll(filepath.Join(stage, part), 0755); err != nil {
			return err
		}
	}
	withAttachments, copiedSources, err := copyAttachmentsWithCleanup(s.paths.Root, source, stage, raw)
	if err != nil {
		return err
	}

	if err := workspace.AtomicWrite(filepath.Join(stage, "request.md"), []byte(withAttachments), 0644); err != nil {
		return err
	}
	if err := writeChatEntry(stage, "user", withAttachments); err != nil {
		return err
	}
	if err := workspace.AtomicWrite(filepath.Join(stage, ".run", "intake.sha256"), []byte(marker), 0600); err != nil {
		return err
	}
	parent := strings.TrimSpace(fm["parent"])
	if parent != "" && !workspace.SafeID(parent) {
		return fmt.Errorf("invalid parent task id %q", parent)
	}
	project := strings.TrimSpace(fm["project"])
	if isAutoProject(cfg, project) {
		if parent != "" {
			if pmeta, err := workspace.ReadMeta(s.paths.Task(parent)); err == nil && strings.TrimSpace(pmeta.Project) != "" {
				project = strings.TrimSpace(pmeta.Project)
			}
		}
		if isAutoProject(cfg, project) {
			project = cfg.DefaultProject
		}
	}
	engine, model, effort := resolveIntakeModelForTask(cfg, fm, parent != "")
	meta := workspace.Meta{Project: project, Goal: fm["goal"], Engine: engine, Model: model, Effort: effort, Schedule: schedule, Parent: parent, Queued: true, Naming: naming}
	if err := workspace.WriteMeta(stage, meta); err != nil {
		return err
	}
	queuedMsg := i18n.T(cfg.Language, "runner.status.queued")
	if err := workspace.AtomicWrite(filepath.Join(stage, "receipt.md"), []byte(workspace.Receipt("running", cfg.Language, queuedMsg)), 0644); err != nil {
		return err
	}
	if err := os.Rename(stage, taskPath); err != nil {
		return fmt.Errorf("publish task: %w", err)
	}
	cleanupAttachments(copiedSources)
	if accepted != nil {
		*accepted = taskPath
	}
	if parent != "" {
		if err := workspace.RecordSubtask(s.paths.Task(parent), filepath.Base(taskPath)); err != nil {
			slog.Warn("subtask parent link failed", "task", filepath.Base(taskPath), "parent", parent, "error", err)
		}
	}
	slog.Info("intake committed", "task", filepath.Base(taskPath), "source", filepath.Base(source), "schedule", schedule != "", "parent", parent, "engine", engine, "model", model, "effort", effort)
	if !plugins.AllowTask(cfg, fm["plugin"], taskPath) {
		meta.Queued = false
		if err := workspace.WriteMeta(taskPath, meta); err != nil {
			return err
		}
		return s.setStatus(taskPath, cfg, "needs-you", disabledPluginMessage(cfg, fm["plugin"]))
	}
	if queueOnly {
		return nil
	}
	if meta.IsSubtask() && !s.canStartSubtask(cfg) {
		slog.Info("subtask queued for concurrency slot", "task", filepath.Base(taskPath), "parent", parent, "active_subtasks", s.activeSubtaskCount(), "limit", cfg.EffectiveSubtaskMaxConcurrent())
		return nil
	}
	return s.start(ctx, cfg, taskPath, "", false)
}
