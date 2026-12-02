package dreaming

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

var (
	deliverablesSectionRE = regexp.MustCompile(`(?s)## (?:` + joinRegexAlts(i18n.AllValues("receipt.heading.artifacts")) + `)\s*\n(.*?)(?:\n## |\z)`)
	trivialTaskPrefixes   = []string{"casual-greeting", "hello-greeting", "notification-test"}
	deliverableExts       = map[string]bool{
		".md": true, ".html": true, ".sh": true, ".py": true, ".sql": true,
		".json": true, ".yaml": true, ".yml": true, ".pptx": true, ".pdf": true,
	}
)

type TaskBundle struct {
	ID               string   `json:"id"`
	Status           string   `json:"status"`
	Updated          string   `json:"updated"`
	Plugin           string   `json:"plugin"`
	Project          string   `json:"project"`
	TargetTopic      string   `json:"target_topic"`
	SHA256           string   `json:"sha256"`
	HasReplies       bool     `json:"has_replies"`
	RequestExcerpt   string   `json:"request_excerpt"`
	RepliesExcerpt   string   `json:"replies_excerpt"`
	ReceiptExcerpt   string   `json:"receipt_excerpt"`
	CardExcerpt      string   `json:"card_excerpt"`
	DeliverableLinks []string `json:"deliverable_links"`
	CharCount        int      `json:"char_count"`
	ReceiptPath      string   `json:"receipt_path"`
}

type AutoSkipItem struct {
	ID     string `json:"id"`
	SHA256 string `json:"sha256"`
	Reason string `json:"reason"`
}

type BootstrapSeed struct {
	SHA256  string `json:"sha256"`
	Updated string `json:"updated"`
	Origin  string `json:"origin"`
}

type PromotionCandidate struct {
	TaskID    string `json:"task_id"`
	Project   string `json:"project,omitempty"`
	Path      string `json:"path"`
	SizeBytes int64  `json:"size_bytes"`
	Reason    string `json:"reason"`
}

type CollectSummary struct {
	Unchanged           int            `json:"unchanged"`
	BootstrapSeeded     int            `json:"bootstrap_seeded"`
	RunningSkipped      int            `json:"running_skipped"`
	AutoSkip            int            `json:"auto_skip"`
	SelectedCandidates  int            `json:"selected_candidates"`
	SelectedChars       int            `json:"selected_chars"`
	Deferred            int            `json:"deferred"`
	PromotionCandidates int            `json:"promotion_candidates"`
	ByProject           map[string]int `json:"by_project"`
}

type CollectBatch struct {
	GeneratedAt         string                   `json:"generated_at"`
	Workspace           string                   `json:"workspace"`
	Summary             CollectSummary           `json:"summary"`
	RunningSkipped      []string                 `json:"running_skipped"`
	BootstrapSeeded     map[string]BootstrapSeed `json:"bootstrap_seeded"`
	AutoSkip            []AutoSkipItem           `json:"auto_skip"`
	Deferred            []string                 `json:"deferred"`
	PromotionCandidates []PromotionCandidate     `json:"promotion_candidates"`
	ByProject           map[string][]TaskBundle  `json:"by_project"`
}

// LoadOrBootstrapState reads .inbox/state/dreaming-state.json or migrates an older
// .inbox/state/knowledge-nightly.json state file if present.
func LoadOrBootstrapState(p workspace.Paths, opts Options) (State, error) {
	statePath := filepath.Join(p.Root, opts.StateRel)
	if raw, err := os.ReadFile(statePath); err == nil {
		var st State
		if err := json.Unmarshal(raw, &st); err != nil {
			return State{}, err
		}
		if st.Sources == nil {
			st.Sources = map[string]SourceState{}
		}
		return st, nil
	}
	sources := map[string]SourceState{}
	knowledgeCommit := ""
	baselineCutoff := ""
	legacyPath := filepath.Join(p.Root, opts.LegacyStateRel)
	if raw, err := os.ReadFile(legacyPath); err == nil {
		var legacy struct {
			KnowledgeCommit string                     `json:"knowledge_commit"`
			BaselineCutoff  string                     `json:"baseline_cutoff"`
			Sources         map[string]json.RawMessage `json:"sources"`
		}
		if json.Unmarshal(raw, &legacy) == nil {
			knowledgeCommit = legacy.KnowledgeCommit
			baselineCutoff = legacy.BaselineCutoff
			for tid, entryRaw := range legacy.Sources {
				var obj struct {
					SHA256      string `json:"sha256"`
					ProcessedAt string `json:"processed_at"`
				}
				if json.Unmarshal(entryRaw, &obj) == nil && obj.SHA256 != "" {
					sources[tid] = SourceState{
						LegacySHA256: obj.SHA256,
						ProcessedAt:  obj.ProcessedAt,
						Origin:       "legacy-knowledge-nightly",
					}
					continue
				}
				var str string
				if json.Unmarshal(entryRaw, &str) == nil && str != "" {
					sources[tid] = SourceState{
						LegacySHA256: str,
						Origin:       "legacy-knowledge-nightly",
					}
				}
			}
		}
	}
	return State{
		Version:         1,
		Plugin:          ID,
		UpdatedAt:       nowISO(),
		BaselineCutoff:  baselineCutoff,
		KnowledgeCommit: knowledgeCommit,
		Sources:         sources,
	}, nil
}

func computeTaskBundle(taskDir string) *TaskBundle {
	receiptPath := filepath.Join(taskDir, "receipt.md")
	requestPath := filepath.Join(taskDir, "request.md")
	repliesPath := filepath.Join(taskDir, "replies.md")
	cardPath := filepath.Join(taskDir, ".run", "card.md")

	_, recErr := os.Stat(receiptPath)
	_, reqErr := os.Stat(requestPath)
	if recErr != nil && reqErr != nil {
		return nil
	}

	receiptRaw := readTextSafe(receiptPath)
	requestRaw := readTextSafe(requestPath)
	repliesRaw := readTextSafe(repliesPath)
	cardRaw := readTextSafe(cardPath)

	recFM, _ := workspace.ReadDocument(receiptRaw)
	reqFM, reqBody := workspace.ReadDocument(requestRaw)

	status := strings.ToLower(strings.TrimSpace(recFM["status"]))
	updated := strings.TrimSpace(recFM["updated"])
	pluginName := strings.ToLower(strings.TrimSpace(reqFM["plugin"]))
	project := strings.ToLower(strings.TrimSpace(reqFM["project"]))

	normReceipt := normalizeReceipt(receiptRaw)
	hashMaterial := strings.Join([]string{
		"card:" + strings.TrimSpace(cardRaw),
		"request:" + strings.TrimSpace(reqBody),
		"replies:" + strings.TrimSpace(repliesRaw),
		"receipt:" + normReceipt,
	}, "\n===\n")

	var deliverableLinks []string
	if m := deliverablesSectionRE.FindStringSubmatch(normReceipt); m != nil {
		deliverableLinks = extractLocalPaths(m[1], taskDir)
	}
	if deliverableLinks == nil {
		deliverableLinks = []string{}
	}

	reqTrim := strings.TrimSpace(reqBody)
	repTrim := strings.TrimSpace(repliesRaw)
	cardTrim := strings.TrimSpace(cardRaw)

	return &TaskBundle{
		ID:               filepath.Base(taskDir),
		Status:           status,
		Updated:          updated,
		Plugin:           pluginName,
		Project:          project,
		SHA256:           sha256Text(hashMaterial),
		HasReplies:       repTrim != "",
		RequestExcerpt:   runeTruncate(reqTrim, 1200),
		RepliesExcerpt:   runeTruncate(repTrim, 2500),
		ReceiptExcerpt:   runeTruncate(normReceipt, 3500),
		CardExcerpt:      runeTruncate(cardTrim, 1200),
		DeliverableLinks: deliverableLinks,
		CharCount:        utf8.RuneCountInString(normReceipt) + utf8.RuneCountInString(reqTrim) + utf8.RuneCountInString(repTrim),
		ReceiptPath:      receiptPath,
	}
}

// routeProject maps a task bundle to a project topic using the workspace's
// configured projects (never hardcoding private project names).
func routeProject(bundle TaskBundle, cfg settings.Config) string {
	known := make([]string, 0, len(cfg.Projects))
	knownSet := map[string]bool{}
	for name := range cfg.Projects {
		lower := strings.ToLower(name)
		known = append(known, lower)
		knownSet[lower] = true
	}
	sort.Strings(known)

	if bundle.Project != "" && bundle.Project != "auto" {
		if knownSet[bundle.Project] {
			return bundle.Project
		}
		return bundle.Project
	}
	haystack := strings.ToLower(bundle.ID + " " + runeTruncate(bundle.RequestExcerpt, 300) + " " + runeTruncate(bundle.ReceiptExcerpt, 400))
	bestProj := ""
	bestLen := 0
	for _, proj := range known {
		if len(proj) < 2 {
			continue
		}
		if strings.Contains(haystack, proj) && len(proj) > bestLen {
			bestProj = proj
			bestLen = len(proj)
		}
	}
	if bestProj != "" {
		return bestProj
	}
	if cfg.DefaultProject != "" {
		return strings.ToLower(cfg.DefaultProject)
	}
	return "general"
}

func classifyNoise(bundle TaskBundle) string {
	for _, prefix := range trivialTaskPrefixes {
		if strings.HasPrefix(bundle.ID, prefix) {
			return "trivial-greeting-or-test"
		}
	}
	if bundle.ReceiptExcerpt == "" && bundle.RepliesExcerpt == "" {
		return "empty-receipt"
	}
	return ""
}

func detectPromotionCandidates(p workspace.Paths, opts Options, bundle TaskBundle, topic string) []PromotionCandidate {
	artifactsRoot := filepath.Join(p.Root, opts.ArtifactsRel)
	var out []PromotionCandidate
	for _, rawPath := range bundle.DeliverableLinks {
		info, err := os.Stat(rawPath)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if strings.HasPrefix(rawPath, artifactsRoot+string(filepath.Separator)) || rawPath == artifactsRoot {
			continue
		}
		slash := filepath.ToSlash(rawPath)
		if !strings.Contains(slash, "/scratch/") && !strings.Contains(slash, "/files/") {
			continue
		}
		if !deliverableExts[strings.ToLower(filepath.Ext(rawPath))] {
			continue
		}
		if info.Size() > int64(opts.Budgets.ArtifactMaxBytes) {
			continue
		}
		out = append(out, PromotionCandidate{
			TaskID:    bundle.ID,
			Project:   topic,
			Path:      rawPath,
			SizeBytes: info.Size(),
			Reason:    "linked-in-deliverables-but-in-temp-dir",
		})
	}
	return out
}

// Collect scans tasks incrementally and returns a budgeted consolidation batch.
func Collect(p workspace.Paths, cfg settings.Config, opts Options, bootstrapOnly bool) (CollectBatch, error) {
	state, err := LoadOrBootstrapState(p, opts)
	if err != nil {
		return CollectBatch{}, err
	}
	tasksDir := filepath.Join(p.Root, opts.TasksRel)
	excludedPlugins := map[string]bool{}
	for _, name := range opts.ExcludedPlugins {
		excludedPlugins[name] = true
	}

	var cutoffTime time.Time
	if state.BaselineCutoff != "" {
		cutoffTime, _ = time.Parse(time.RFC3339, state.BaselineCutoff)
	}

	runningSkipped := []string{}
	unchanged := 0
	bootstrapSeeded := map[string]BootstrapSeed{}
	autoSkip := []AutoSkipItem{}
	rawCandidates := []TaskBundle{}
	promotions := []PromotionCandidate{}

	entries, err := os.ReadDir(tasksDir)
	if err != nil && !os.IsNotExist(err) {
		return CollectBatch{}, err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		tid := entry.Name()
		if strings.HasPrefix(tid, ".") || hasAnyPrefix(tid, opts.ExcludedTaskPrefixes) {
			continue
		}
		taskDir := filepath.Join(tasksDir, tid)
		if meta, err := workspace.ReadMeta(taskDir); err == nil && meta.IsSubtask() {
			continue
		}
		bundle := computeTaskBundle(taskDir)
		if bundle == nil {
			continue
		}
		if excludedPlugins[bundle.Plugin] {
			continue
		}
		if bundle.Status == "running" || (strings.HasPrefix(tid, "pending-") && (bundle.Status == "" || bundle.Status == "running")) {
			runningSkipped = append(runningSkipped, tid)
			continue
		}

		prev, hasPrev := state.Sources[tid]
		if hasPrev && prev.SHA256 == bundle.SHA256 {
			unchanged++
			continue
		}

		if hasPrev && prev.SHA256 == "" && prev.Origin == "legacy-knowledge-nightly" && bootstrapOnly {
			bootstrapSeeded[tid] = BootstrapSeed{
				SHA256:  bundle.SHA256,
				Updated: bundle.Updated,
				Origin:  "migrated-legacy-baseline",
			}
			continue
		}
		if bootstrapOnly && !cutoffTime.IsZero() {
			if info, statErr := os.Stat(bundle.ReceiptPath); statErr == nil && !info.ModTime().After(cutoffTime) {
				bootstrapSeeded[tid] = BootstrapSeed{
					SHA256:  bundle.SHA256,
					Updated: bundle.Updated,
					Origin:  "pre-cutoff-baseline",
				}
				continue
			}
		}

		if reason := classifyNoise(*bundle); reason != "" {
			autoSkip = append(autoSkip, AutoSkipItem{ID: tid, SHA256: bundle.SHA256, Reason: reason})
			continue
		}

		bundle.TargetTopic = routeProject(*bundle, cfg)
		promotions = append(promotions, detectPromotionCandidates(p, opts, *bundle, bundle.TargetTopic)...)
		rawCandidates = append(rawCandidates, *bundle)
	}

	sort.Slice(rawCandidates, func(i, j int) bool {
		if cmp := workspace.CompareTimestamps(rawCandidates[i].Updated, rawCandidates[j].Updated); cmp != 0 {
			return cmp > 0
		}
		return rawCandidates[i].ID > rawCandidates[j].ID
	})

	selected := []TaskBundle{}
	deferred := []string{}
	usedChars := 0
	for _, b := range rawCandidates {
		cLen := b.CharCount
		if cLen > 7200 {
			cLen = 7200
		}
		if len(selected) < opts.Budgets.NightlyMaxItems && (usedChars+cLen <= opts.Budgets.NightlyMaxChars || len(selected) == 0) {
			selected = append(selected, b)
			usedChars += cLen
		} else {
			deferred = append(deferred, b.ID)
		}
	}

	byProject := map[string][]TaskBundle{}
	byProjectCount := map[string]int{}
	for _, b := range selected {
		byProject[b.TargetTopic] = append(byProject[b.TargetTopic], b)
		byProjectCount[b.TargetTopic]++
	}

	return CollectBatch{
		GeneratedAt: nowISO(),
		Workspace:   p.Root,
		Summary: CollectSummary{
			Unchanged:           unchanged,
			BootstrapSeeded:     len(bootstrapSeeded),
			RunningSkipped:      len(runningSkipped),
			AutoSkip:            len(autoSkip),
			SelectedCandidates:  len(selected),
			SelectedChars:       usedChars,
			Deferred:            len(deferred),
			PromotionCandidates: len(promotions),
			ByProject:           byProjectCount,
		},
		RunningSkipped:      runningSkipped,
		BootstrapSeeded:     bootstrapSeeded,
		AutoSkip:            autoSkip,
		Deferred:            deferred,
		PromotionCandidates: promotions,
		ByProject:           byProject,
	}, nil
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if p != "" && strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}
