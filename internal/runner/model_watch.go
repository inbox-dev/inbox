package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

const (
	modelWatchInterval    = 24 * time.Hour
	modelProbeTimeout     = 15 * time.Second
	modelSnapshotFileName = "models-snapshot.json"
)

type ModelRef struct {
	Engine string `json:"engine"`
	Model  string `json:"model"`
	Source string `json:"source"`
	Field  string `json:"field"`
}

type EngineModelReport struct {
	Engine     string     `json:"engine"`
	Available  []string   `json:"available,omitempty"`
	Added      []string   `json:"added,omitempty"`
	Removed    []string   `json:"removed,omitempty"`
	Invalid    []ModelRef `json:"invalid,omitempty"`
	ProbeError string     `json:"probe_error,omitempty"`
}

type ModelCheckReport struct {
	Engines       []EngineModelReport `json:"engines"`
	Digest        string              `json:"digest,omitempty"`
	InvalidDigest string              `json:"invalid_digest,omitempty"`
	HasChanges    bool                `json:"has_changes"`
}

type modelSnapshot struct {
	CheckedAt            string                       `json:"checked_at,omitempty"`
	AlertedDigest        string                       `json:"alerted_digest,omitempty"`
	AlertedInvalidDigest string                       `json:"alerted_invalid_digest,omitempty"`
	Engines              map[string]engineModelRecord `json:"engines,omitempty"`
}

type engineModelRecord struct {
	Models    []string `json:"models,omitempty"`
	CheckedAt string   `json:"checked_at,omitempty"`
}

var modelEffortSuffixes = []string{"-xhigh", "-medium", "-high", "-low", "-max"}

func normalizeModelToken(id string) string {
	id = strings.TrimSpace(id)
	lower := strings.ToLower(id)
	for _, suffix := range modelEffortSuffixes {
		if strings.HasSuffix(lower, suffix) && len(id) > len(suffix) {
			return id[:len(id)-len(suffix)]
		}
	}
	return id
}

func loadModelSnapshot(p workspace.Paths) (modelSnapshot, error) {
	path := filepath.Join(p.State(), modelSnapshotFileName)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return modelSnapshot{Engines: map[string]engineModelRecord{}}, nil
	}
	if err != nil {
		return modelSnapshot{}, err
	}
	var snap modelSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return modelSnapshot{Engines: map[string]engineModelRecord{}}, nil
	}
	if snap.Engines == nil {
		snap.Engines = map[string]engineModelRecord{}
	}
	return snap, nil
}

func saveModelSnapshot(p workspace.Paths, snap modelSnapshot) error {
	if snap.Engines == nil {
		snap.Engines = map[string]engineModelRecord{}
	}
	raw, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	return workspace.AtomicWrite(filepath.Join(p.State(), modelSnapshotFileName), append(raw, '\n'), 0600)
}

func collectConfiguredModelRefs(p workspace.Paths, cfg settings.Config) []ModelRef {
	var refs []ModelRef
	names := make([]string, 0, len(cfg.Engines))
	for name := range cfg.Engines {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if m := strings.TrimSpace(cfg.Engines[name].Model); m != "" {
			refs = append(refs, ModelRef{Engine: name, Model: m, Source: "settings/config.json", Field: "engines." + name + ".model"})
		}
	}
	if m := strings.TrimSpace(cfg.Classifier.Model); m != "" {
		refs = append(refs, ModelRef{Engine: cfg.DefaultExecutor, Model: m, Source: "settings/config.json", Field: "classifier.model"})
	}
	if m := strings.TrimSpace(cfg.Subtask.Model); m != "" {
		eng := strings.TrimSpace(cfg.Subtask.Engine)
		if eng == "" {
			eng = cfg.DefaultExecutor
		}
		refs = append(refs, ModelRef{Engine: eng, Model: m, Source: "settings/config.json", Field: "subtask.model"})
	}
	refs = append(refs, collectScheduleModelRefs(p, cfg)...)
	return refs
}

func collectScheduleModelRefs(p workspace.Paths, cfg settings.Config) []ModelRef {
	dir := filepath.Join(p.Settings(), "schedules")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var refs []ModelRef
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		fields, _ := workspace.ReadDocument(string(raw))
		spec := strings.TrimSpace(fields["model"])
		if spec == "" {
			continue
		}
		eng, model := splitEngineModel(spec, cfg.DefaultExecutor)
		if model == "" {
			continue
		}
		refs = append(refs, ModelRef{
			Engine: eng,
			Model:  model,
			Source: filepath.ToSlash(filepath.Join("settings", "schedules", entry.Name())),
			Field:  "model",
		})
	}
	return refs
}

func splitEngineModel(spec, defaultEngine string) (string, string) {
	if idx := strings.Index(spec, "/"); idx > 0 {
		return strings.TrimSpace(spec[:idx]), strings.TrimSpace(spec[idx+1:])
	}
	return defaultEngine, strings.TrimSpace(spec)
}

func diffStringSets(prev, curr []string) (added, removed []string) {
	prevSet := make(map[string]bool, len(prev))
	for _, m := range prev {
		prevSet[m] = true
	}
	currSet := make(map[string]bool, len(curr))
	for _, m := range curr {
		currSet[m] = true
		if !prevSet[m] {
			added = append(added, m)
		}
	}
	for _, m := range prev {
		if !currSet[m] {
			removed = append(removed, m)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	return added, removed
}

func findInvalidRefs(engine string, refs []ModelRef, available []string) []ModelRef {
	availSet := make(map[string]bool, len(available))
	for _, m := range available {
		availSet[m] = true
		availSet[normalizeModelToken(m)] = true
	}
	var invalid []ModelRef
	for _, ref := range refs {
		if ref.Engine != engine {
			continue
		}
		if availSet[ref.Model] || availSet[normalizeModelToken(ref.Model)] {
			continue
		}
		invalid = append(invalid, ref)
	}
	return invalid
}

func computeModelReportDigest(engines []EngineModelReport) string {
	var b strings.Builder
	for _, e := range engines {
		if len(e.Added) == 0 && len(e.Removed) == 0 && len(e.Invalid) == 0 {
			continue
		}
		b.WriteString(e.Engine)
		b.WriteString("|+")
		b.WriteString(strings.Join(e.Added, ","))
		b.WriteString("|-")
		b.WriteString(strings.Join(e.Removed, ","))
		b.WriteString("|!")
		for _, inv := range e.Invalid {
			b.WriteString(inv.Source + ":" + inv.Field + "=" + inv.Model + ";")
		}
		b.WriteString("\n")
	}
	if b.Len() == 0 {
		return ""
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:8])
}

func computeInvalidDigest(engines []EngineModelReport) string {
	var b strings.Builder
	for _, e := range engines {
		if len(e.Invalid) == 0 {
			continue
		}
		b.WriteString(e.Engine + "|")
		for _, inv := range e.Invalid {
			b.WriteString(inv.Source + ":" + inv.Field + "=" + inv.Model + ";")
		}
		b.WriteString("\n")
	}
	if b.Len() == 0 {
		return ""
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:8])
}

func (r ModelCheckReport) hasListDiff() bool {
	for _, e := range r.Engines {
		if len(e.Added) > 0 || len(e.Removed) > 0 {
			return true
		}
	}
	return false
}

// CheckModels probes all configured engines that implement executor.ModelLister,
// compares available models against the saved snapshot, and detects invalid configured refs.
func CheckModels(ctx context.Context, p workspace.Paths, cfg settings.Config, updateSnapshot bool) (ModelCheckReport, error) {
	snap, err := loadModelSnapshot(p)
	if err != nil {
		return ModelCheckReport{}, err
	}
	refs := collectConfiguredModelRefs(p, cfg)
	names := make([]string, 0, len(cfg.Engines))
	for name := range cfg.Engines {
		names = append(names, name)
	}
	sort.Strings(names)

	now := time.Now().UTC().Format(time.RFC3339)
	report := ModelCheckReport{}
	probedAny := false
	for _, name := range names {
		execImpl, ok := executors.Get(name)
		if !ok {
			continue
		}
		lister, ok := execImpl.(executor.ModelLister)
		if !ok {
			continue
		}
		probedAny = true
		probeCtx, cancel := context.WithTimeout(ctx, modelProbeTimeout)
		avail, probeErr := lister.ListModels(probeCtx, cfg.Engines[name].Command)
		cancel()
		er := EngineModelReport{Engine: name}
		if probeErr != nil {
			er.ProbeError = probeErr.Error()
			report.Engines = append(report.Engines, er)
			continue
		}
		er.Available = avail
		if prev := snap.Engines[name].Models; len(prev) > 0 {
			er.Added, er.Removed = diffStringSets(prev, avail)
		}
		er.Invalid = findInvalidRefs(name, refs, avail)
		report.Engines = append(report.Engines, er)
		if updateSnapshot {
			snap.Engines[name] = engineModelRecord{Models: avail, CheckedAt: now}
		}
	}
	report.Digest = computeModelReportDigest(report.Engines)
	report.InvalidDigest = computeInvalidDigest(report.Engines)
	report.HasChanges = report.Digest != ""
	if updateSnapshot && probedAny {
		snap.CheckedAt = now
		if err := saveModelSnapshot(p, snap); err != nil {
			return report, err
		}
	}
	return report, nil
}
