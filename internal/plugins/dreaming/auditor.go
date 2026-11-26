package dreaming

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/workspace"
)

var (
	buildDirNames = map[string]bool{
		"node_modules": true, "__pycache__": true, ".next": true, "dist": true, "build": true,
	}
	packageBundleSuffixes = []string{".app", ".framework", ".vst3", ".component"}
	buildExts             = map[string]bool{".pyc": true, ".pyo": true, ".o": true, ".map": true}
	dupDirSuffixRE        = regexp.MustCompile(`^(.*)\s+2$`)
	processNameHints      = []string{"prompt-preview", "ledger", "evidence", "audit", "diff-raw", "source-scan"}
)

type ProjectArtifactStat struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

type BuildLeak struct {
	Path       string `json:"path"`
	Rel        string `json:"rel"`
	Kind       string `json:"kind"`
	Files      int    `json:"files"`
	Bytes      int64  `json:"bytes"`
	Referenced bool   `json:"referenced"`
}

type DuplicateDir struct {
	Path       string `json:"path"`
	Rel        string `json:"rel"`
	Original   string `json:"original"`
	Files      int    `json:"files"`
	Bytes      int64  `json:"bytes"`
	Referenced bool   `json:"referenced"`
}

type ZipExtracted struct {
	Path         string `json:"path"`
	Rel          string `json:"rel"`
	ExtractedDir string `json:"extracted_dir"`
	Bytes        int64  `json:"bytes"`
	Referenced   bool   `json:"referenced"`
}

type OversizedBundle struct {
	Path       string `json:"path"`
	Rel        string `json:"rel"`
	Files      int    `json:"files"`
	JSFiles    int    `json:"js_files"`
	Bytes      int64  `json:"bytes"`
	Referenced bool   `json:"referenced"`
}

type OversizedFile struct {
	Path       string `json:"path"`
	Rel        string `json:"rel"`
	Ext        string `json:"ext"`
	Bytes      int64  `json:"bytes"`
	Referenced bool   `json:"referenced"`
}

type ExactDuplicateFile struct {
	Path       string `json:"path"`
	Rel        string `json:"rel"`
	Bytes      int64  `json:"bytes"`
	Referenced bool   `json:"referenced"`
}

type ExactDuplicateGroup struct {
	SHA256 string               `json:"sha256"`
	Bytes  int64                `json:"bytes"`
	Files  []ExactDuplicateFile `json:"files"`
}

type StaleSnapshot struct {
	Path    string `json:"path"`
	Rel     string `json:"rel"`
	Project string `json:"project"`
	AgeDays int    `json:"age_days"`
	Bytes   int64  `json:"bytes"`
}

type ArtifactAuditReport struct {
	GeneratedAt         string                         `json:"generated_at"`
	Workspace           string                         `json:"workspace"`
	TotalFiles          int                            `json:"total_files"`
	TotalBytes          int64                          `json:"total_bytes"`
	ByProject           map[string]ProjectArtifactStat `json:"by_project"`
	BrokenSymlinks      []string                       `json:"broken_symlinks"`
	BuildLeaks          []BuildLeak                    `json:"build_leaks"`
	OversizedBundles    []OversizedBundle              `json:"oversized_bundles"`
	DuplicateDirs       []DuplicateDir                 `json:"duplicate_dirs"`
	ZipWithExtracted    []ZipExtracted                 `json:"zip_with_extracted"`
	ExactDuplicates     []ExactDuplicateGroup          `json:"exact_duplicates"`
	OversizedFiles      []OversizedFile                `json:"oversized_files"`
	StaleSnapshotsCount int                            `json:"stale_snapshots_count"`
	StaleSnapshots      []StaleSnapshot                `json:"stale_snapshots"`
	PromotionCandidates []PromotionCandidate           `json:"promotion_candidates"`
}

func collectReferencedPaths(p workspace.Paths, opts Options) map[string]bool {
	refs := map[string]bool{}
	knowDir := filepath.Join(p.Root, opts.KnowledgeRel)
	_ = filepath.WalkDir(knowDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if !d.IsDir() && strings.EqualFold(filepath.Ext(d.Name()), ".md") {
			for _, ref := range extractLocalPaths(readTextSafe(path), filepath.Dir(path)) {
				refs[ref] = true
			}
		}
		return nil
	})
	tasksDir := filepath.Join(p.Root, opts.TasksRel)
	entries, _ := os.ReadDir(tasksDir)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		rec := filepath.Join(tasksDir, entry.Name(), "receipt.md")
		raw := readTextSafe(rec)
		if raw == "" {
			continue
		}
		fm, _ := workspace.ReadDocument(raw)
		if strings.EqualFold(strings.TrimSpace(fm["status"]), "closed") {
			continue
		}
		for _, ref := range extractLocalPaths(raw, filepath.Dir(rec)) {
			refs[ref] = true
		}
	}
	return refs
}

func hasPrefixRef(refs map[string]bool, prefix string) bool {
	for r := range refs {
		if r == prefix || strings.HasPrefix(r, prefix+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func dirStatsRecursive(dir string) (int, int64) {
	var files int
	var bytes int64
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, statErr := os.Stat(path); statErr == nil && info.Mode().IsRegular() {
			files++
			bytes += info.Size()
		}
		return nil
	})
	return files, bytes
}

func scanRecentPromotions(p workspace.Paths, opts Options, days int) []PromotionCandidate {
	tasksDir := filepath.Join(p.Root, opts.TasksRel)
	artifactsRoot := filepath.Join(p.Root, opts.ArtifactsRel)
	cutoff := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	entries, err := os.ReadDir(tasksDir)
	if err != nil {
		return []PromotionCandidate{}
	}
	seen := map[string]bool{}
	found := []PromotionCandidate{}
	for _, entry := range entries {
		if !entry.IsDir() || hasAnyPrefix(entry.Name(), opts.ExcludedTaskPrefixes) {
			continue
		}
		taskDir := filepath.Join(tasksDir, entry.Name())
		rec := filepath.Join(taskDir, "receipt.md")
		recInfo, err := os.Stat(rec)
		if err != nil || recInfo.ModTime().Before(cutoff) {
			continue
		}
		raw := readTextSafe(rec)
		m := deliverablesSectionRE.FindStringSubmatch(raw)
		if m == nil {
			continue
		}
		for _, pStr := range extractLocalPaths(m[1], taskDir) {
			if seen[pStr] || strings.HasPrefix(pStr, artifactsRoot+string(filepath.Separator)) || pStr == artifactsRoot {
				continue
			}
			info, err := os.Stat(pStr)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			slash := filepath.ToSlash(pStr)
			if !strings.Contains(slash, "/scratch/") && !strings.Contains(slash, "/files/") {
				continue
			}
			if !deliverableExts[strings.ToLower(filepath.Ext(pStr))] {
				continue
			}
			low := strings.ToLower(pStr)
			skip := false
			for _, hint := range processNameHints {
				if strings.Contains(low, hint) {
					skip = true
					break
				}
			}
			if skip || info.Size() > int64(opts.Budgets.ArtifactMaxBytes) {
				continue
			}
			seen[pStr] = true
			found = append(found, PromotionCandidate{
				TaskID:    entry.Name(),
				Path:      pStr,
				SizeBytes: info.Size(),
				Reason:    "linked-in-deliverables-but-in-temp-dir",
			})
		}
	}
	return found
}

// AuditArtifacts performs a deterministic read-only health scan of library/artifacts/.
func AuditArtifacts(p workspace.Paths, opts Options) ArtifactAuditReport {
	artRoot := filepath.Join(p.Root, opts.ArtifactsRel)
	now := time.Now()
	ttlCutoff := now.Add(-time.Duration(opts.Budgets.SnapshotTTLDays) * 24 * time.Hour)
	refs := collectReferencedPaths(p, opts)

	report := ArtifactAuditReport{
		GeneratedAt:         nowISO(),
		Workspace:           p.Root,
		ByProject:           map[string]ProjectArtifactStat{},
		BrokenSymlinks:      []string{},
		BuildLeaks:          []BuildLeak{},
		OversizedBundles:    []OversizedBundle{},
		DuplicateDirs:       []DuplicateDir{},
		ZipWithExtracted:    []ZipExtracted{},
		ExactDuplicates:     []ExactDuplicateGroup{},
		OversizedFiles:      []OversizedFile{},
		StaleSnapshots:      []StaleSnapshot{},
		PromotionCandidates: scanRecentPromotions(p, opts, 14),
	}

	if info, err := os.Stat(artRoot); err != nil || !info.IsDir() {
		return report
	}

	type bundleAgg struct {
		files   int
		jsFiles int
		bytes   int64
	}
	bundles := map[string]*bundleAgg{}
	hashGroups := map[string][]ExactDuplicateFile{}

	projectHubMode := filepath.Clean(opts.ArtifactsRel) == "projects"
	_ = filepath.WalkDir(artRoot, func(current string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if current == artRoot {
			return nil
		}
		rel, err := filepath.Rel(artRoot, current)
		if err != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		parts := strings.Split(relSlash, "/")
		if parts[0] == "_archive" || parts[0] == "_trash" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if projectHubMode {
			if d.IsDir() && len(parts) == 2 && parts[1] != "artifacts" {
				return filepath.SkipDir
			}
			if d.IsDir() && len(parts) >= 3 && (parts[2] == "_archive" || parts[2] == "_trash") {
				return filepath.SkipDir
			}
			if !d.IsDir() && (len(parts) < 3 || parts[1] != "artifacts") {
				return nil
			}
		}

		if d.IsDir() {
			if buildDirNames[d.Name()] {
				cnt, sz := dirStatsRecursive(current)
				report.BuildLeaks = append(report.BuildLeaks, BuildLeak{
					Path:       current,
					Rel:        relSlash,
					Kind:       "build-dir:" + d.Name(),
					Files:      cnt,
					Bytes:      sz,
					Referenced: hasPrefixRef(refs, current),
				})
				return filepath.SkipDir
			}
			if m := dupDirSuffixRE.FindStringSubmatch(d.Name()); m != nil {
				orig := filepath.Join(filepath.Dir(current), m[1])
				if origInfo, err := os.Stat(orig); err == nil && origInfo.IsDir() {
					cnt, sz := dirStatsRecursive(current)
					origRel, _ := filepath.Rel(artRoot, orig)
					report.DuplicateDirs = append(report.DuplicateDirs, DuplicateDir{
						Path:       current,
						Rel:        relSlash,
						Original:   filepath.ToSlash(origRel),
						Files:      cnt,
						Bytes:      sz,
						Referenced: hasPrefixRef(refs, current),
					})
				}
			}
			return nil
		}

		if d.Name() == ".DS_Store" {
			return nil
		}
		proj := "."
		if len(parts) > 1 {
			proj = parts[0]
		}
		report.TotalFiles++
		pStat := report.ByProject[proj]
		pStat.Files++

		isSymlink := d.Type()&os.ModeSymlink != 0
		info, statErr := os.Stat(current)
		if isSymlink && statErr != nil {
			report.BrokenSymlinks = append(report.BrokenSymlinks, current)
			report.ByProject[proj] = pStat
			return nil
		}
		if statErr != nil {
			report.ByProject[proj] = pStat
			return nil
		}

		sz := info.Size()
		report.TotalBytes += sz
		pStat.Bytes += sz
		report.ByProject[proj] = pStat

		ext := strings.ToLower(filepath.Ext(d.Name()))
		if len(parts) >= 3 {
			bdir := filepath.Join(artRoot, parts[0], parts[1])
			agg := bundles[bdir]
			if agg == nil {
				agg = &bundleAgg{}
				bundles[bdir] = agg
			}
			agg.files++
			agg.bytes += sz
			if ext == ".js" {
				agg.jsFiles++
			}
		}

		isRef := refs[current]
		if buildExts[ext] {
			report.BuildLeaks = append(report.BuildLeaks, BuildLeak{
				Path:       current,
				Rel:        relSlash,
				Kind:       "build-file:" + ext,
				Files:      1,
				Bytes:      sz,
				Referenced: isRef,
			})
			return nil
		}
		if ext == ".zip" {
			stemDir := strings.TrimSuffix(current, filepath.Ext(current))
			if sInfo, err := os.Stat(stemDir); err == nil && sInfo.IsDir() {
				sRel, _ := filepath.Rel(artRoot, stemDir)
				report.ZipWithExtracted = append(report.ZipWithExtracted, ZipExtracted{
					Path:         current,
					Rel:          relSlash,
					ExtractedDir: filepath.ToSlash(sRel),
					Bytes:        sz,
					Referenced:   isRef,
				})
			}
		}
		if sz > int64(opts.Budgets.ArtifactMaxBytes) || ext == ".jsonl" || ext == ".ndjson" {
			report.OversizedFiles = append(report.OversizedFiles, OversizedFile{
				Path:       current,
				Rel:        relSlash,
				Ext:        ext,
				Bytes:      sz,
				Referenced: isRef,
			})
		}
		if !isSymlink && sz >= 10240 && sz <= 20*1024*1024 {
			if digest, err := sha256File(current); err == nil {
				hashGroups[digest] = append(hashGroups[digest], ExactDuplicateFile{
					Path:       current,
					Rel:        relSlash,
					Bytes:      sz,
					Referenced: isRef,
				})
			}
		}
		inPkg := false
		for _, part := range parts {
			for _, suffix := range packageBundleSuffixes {
				if strings.HasSuffix(part, suffix) {
					inPkg = true
				}
			}
		}
		if !inPkg && info.ModTime().Before(ttlCutoff) && !isRef &&
			(ext == ".md" || ext == ".html" || ext == ".json" || ext == ".sql" || ext == ".txt") {
			report.StaleSnapshots = append(report.StaleSnapshots, StaleSnapshot{
				Path:    current,
				Rel:     relSlash,
				Project: proj,
				AgeDays: int(now.Sub(info.ModTime()).Hours() / 24),
				Bytes:   sz,
			})
		}
		return nil
	})

	for bdir, agg := range bundles {
		if agg.files > opts.Budgets.ArtifactMaxBundleFiles {
			bRel, _ := filepath.Rel(artRoot, bdir)
			report.OversizedBundles = append(report.OversizedBundles, OversizedBundle{
				Path:       bdir,
				Rel:        filepath.ToSlash(bRel),
				Files:      agg.files,
				JSFiles:    agg.jsFiles,
				Bytes:      agg.bytes,
				Referenced: hasPrefixRef(refs, bdir),
			})
		}
	}
	sort.Slice(report.OversizedBundles, func(i, j int) bool {
		return report.OversizedBundles[i].Files > report.OversizedBundles[j].Files
	})

	for digest, files := range hashGroups {
		if len(files) > 1 {
			report.ExactDuplicates = append(report.ExactDuplicates, ExactDuplicateGroup{
				SHA256: digest[:12],
				Bytes:  files[0].Bytes,
				Files:  files,
			})
		}
	}
	sort.Slice(report.ExactDuplicates, func(i, j int) bool {
		wi := report.ExactDuplicates[i].Bytes * int64(len(report.ExactDuplicates[i].Files)-1)
		wj := report.ExactDuplicates[j].Bytes * int64(len(report.ExactDuplicates[j].Files)-1)
		return wi > wj
	})
	if len(report.ExactDuplicates) > 25 {
		report.ExactDuplicates = report.ExactDuplicates[:25]
	}
	sort.Slice(report.OversizedFiles, func(i, j int) bool {
		return report.OversizedFiles[i].Bytes > report.OversizedFiles[j].Bytes
	})
	if len(report.OversizedFiles) > 30 {
		report.OversizedFiles = report.OversizedFiles[:30]
	}
	sort.Slice(report.StaleSnapshots, func(i, j int) bool {
		if report.StaleSnapshots[i].AgeDays != report.StaleSnapshots[j].AgeDays {
			return report.StaleSnapshots[i].AgeDays > report.StaleSnapshots[j].AgeDays
		}
		return report.StaleSnapshots[i].Rel < report.StaleSnapshots[j].Rel
	})
	report.StaleSnapshotsCount = len(report.StaleSnapshots)
	return report
}

type ArchiveMovedEntry struct {
	Group  string `json:"group"`
	Reason string `json:"reason"`
	From   string `json:"from"`
	To     string `json:"to"`
	Files  int    `json:"files"`
	Bytes  int64  `json:"bytes"`
}

type ArchiveSkippedEntry struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type SoftArchiveResult struct {
	OK           bool                  `json:"ok"`
	DryRun       bool                  `json:"dry_run"`
	Groups       []string              `json:"groups"`
	MovedEntries int                   `json:"moved_entries"`
	MovedFiles   int                   `json:"moved_files"`
	MovedMB      float64               `json:"moved_mb"`
	Skipped      []ArchiveSkippedEntry `json:"skipped"`
	ArchiveDir   string                `json:"archive_dir"`
	ManifestPath string                `json:"manifest_path"`
}

// SoftArchiveGroups safely moves unreferenced items in groups A or D to _archive/YYYY-MM/.
func SoftArchiveGroups(p workspace.Paths, opts Options, groups map[string]bool, dryRun bool) (SoftArchiveResult, error) {
	artRoot := filepath.Join(p.Root, opts.ArtifactsRel)
	report := AuditArtifacts(p, opts)
	monthBucket := time.Now().Format("2006-01")
	archiveBase := filepath.Join(artRoot, "_archive", monthBucket)

	type target struct {
		group, reason, path string
	}
	var targets []target
	if groups["A"] {
		for _, d := range report.DuplicateDirs {
			if !d.Referenced {
				targets = append(targets, target{"A", "duplicate-dir", d.Path})
			}
		}
		for _, b := range report.BuildLeaks {
			if !b.Referenced {
				targets = append(targets, target{"A", b.Kind, b.Path})
			}
		}
		for _, z := range report.ZipWithExtracted {
			if !z.Referenced {
				targets = append(targets, target{"A", "zip-with-extracted", z.Path})
			}
		}
	}
	if groups["D"] {
		for _, s := range report.StaleSnapshots {
			targets = append(targets, target{"D", fmt.Sprintf("stale-%dd", s.AgeDays), s.Path})
		}
	}

	moved := []ArchiveMovedEntry{}
	skipped := []ArchiveSkippedEntry{}
	seen := map[string]bool{}
	var totalBytes int64

	for _, t := range targets {
		if seen[t.path] {
			continue
		}
		info, err := os.Stat(t.path)
		if err != nil {
			continue
		}
		if hasAncestor(seen, t.path) {
			continue
		}
		seen[t.path] = true
		rel, err := filepath.Rel(artRoot, t.path)
		if err != nil {
			continue
		}
		dst := filepath.Join(archiveBase, rel)
		if _, err := os.Stat(dst); err == nil {
			skipped = append(skipped, ArchiveSkippedEntry{Path: t.path, Reason: "archive-target-exists"})
			continue
		}
		var files int
		var sz int64
		if info.IsDir() {
			files, sz = dirStatsRecursive(t.path)
		} else {
			files, sz = 1, info.Size()
		}
		if !dryRun {
			if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
				return SoftArchiveResult{}, err
			}
			if err := os.Rename(t.path, dst); err != nil {
				return SoftArchiveResult{}, err
			}
			cur := filepath.Dir(t.path)
			for cur != artRoot && filepath.Dir(cur) != artRoot {
				if os.Remove(cur) != nil {
					break
				}
				cur = filepath.Dir(cur)
			}
		}
		totalBytes += sz
		moved = append(moved, ArchiveMovedEntry{
			Group: t.group, Reason: t.reason, From: t.path, To: dst, Files: files, Bytes: sz,
		})
	}

	manifestPath := filepath.Join(archiveBase, "archive-manifest.json")
	if !dryRun && len(moved) > 0 {
		var existing struct {
			Entries []ArchiveMovedEntry `json:"entries"`
		}
		if raw, err := os.ReadFile(manifestPath); err == nil {
			_ = json.Unmarshal(raw, &existing)
		}
		payload := map[string]any{
			"updated_at":  nowISO(),
			"archive_dir": archiveBase,
			"entries":     append(existing.Entries, moved...),
		}
		if err := writeJSONFile(manifestPath, payload); err != nil {
			return SoftArchiveResult{}, err
		}
	}

	groupList := make([]string, 0, len(groups))
	for g := range groups {
		groupList = append(groupList, g)
	}
	sort.Strings(groupList)
	movedFiles := 0
	for _, m := range moved {
		movedFiles += m.Files
	}
	res := SoftArchiveResult{
		OK:           true,
		DryRun:       dryRun,
		Groups:       groupList,
		MovedEntries: len(moved),
		MovedFiles:   movedFiles,
		MovedMB:      float64(int(float64(totalBytes)/(1024*1024)*100+0.5)) / 100,
		Skipped:      skipped,
		ArchiveDir:   archiveBase,
	}
	if !dryRun && len(moved) > 0 {
		res.ManifestPath = manifestPath
	}
	return res, nil
}

func hasAncestor(seen map[string]bool, p string) bool {
	cur := filepath.Dir(p)
	for cur != "." && cur != "/" && cur != filepath.Dir(cur) {
		if seen[cur] {
			return true
		}
		cur = filepath.Dir(cur)
	}
	return false
}

// RenderChecklistMarkdown renders a portable Markdown checklist using standard file:// links.
func RenderChecklistMarkdown(report ArtifactAuditReport) string {
	mb := func(b int64) string { return fmt.Sprintf("%.2f MB", float64(b)/(1024*1024)) }
	var b strings.Builder
	b.WriteString("# `library/artifacts/` Audit Checklist (Read-Only)\n\n")
	fmt.Fprintf(&b, "Generated: %s — **no files have been moved or deleted**.\n\n", report.GeneratedAt)
	fmt.Fprintf(&b, "Total: **%d files / %s** (broken symlinks: %d).\n\n", report.TotalFiles, mb(report.TotalBytes), len(report.BrokenSymlinks))

	if len(report.ByProject) > 0 {
		b.WriteString("## By Project\n\n| Project | Files | Size |\n|---|---:|---:|\n")
		projs := make([]string, 0, len(report.ByProject))
		for k := range report.ByProject {
			projs = append(projs, k)
		}
		sort.Strings(projs)
		for _, proj := range projs {
			st := report.ByProject[proj]
			fmt.Fprintf(&b, "| `%s` | %d | %s |\n", proj, st.Files, mb(st.Bytes))
		}
		b.WriteString("\n")
	}

	b.WriteString("## A. Duplicates & Build Leaks\n\n")
	for _, d := range report.DuplicateDirs {
		fmt.Fprintf(&b, "- [ ] Duplicate dir [`%s`](%s) (of `%s`, %d files / %s)\n", d.Rel, workspace.FileLink(d.Path), d.Original, d.Files, mb(d.Bytes))
	}
	for _, leak := range report.BuildLeaks {
		fmt.Fprintf(&b, "- [ ] Build leak [`%s`](%s) (`%s`, %d files / %s)\n", leak.Rel, workspace.FileLink(leak.Path), leak.Kind, leak.Files, mb(leak.Bytes))
	}
	for _, z := range report.ZipWithExtracted {
		fmt.Fprintf(&b, "- [ ] Zip with extracted dir [`%s`](%s) (`%s`, %s)\n", z.Rel, workspace.FileLink(z.Path), z.ExtractedDir, mb(z.Bytes))
	}

	b.WriteString("\n## B. Oversized Files & Bundles\n\n")
	for _, bundle := range report.OversizedBundles {
		fmt.Fprintf(&b, "- [ ] Oversized bundle [`%s`](%s): %d files / %s\n", bundle.Rel, workspace.FileLink(bundle.Path), bundle.Files, mb(bundle.Bytes))
	}
	for _, f := range report.OversizedFiles {
		fmt.Fprintf(&b, "- [ ] Oversized file [`%s`](%s): %s\n", f.Rel, workspace.FileLink(f.Path), mb(f.Bytes))
	}

	fmt.Fprintf(&b, "\n## D. Unreferenced Snapshots (%d files)\n\n", report.StaleSnapshotsCount)
	for i, s := range report.StaleSnapshots {
		if i >= 20 {
			fmt.Fprintf(&b, "- ... and %d more\n", report.StaleSnapshotsCount-20)
			break
		}
		fmt.Fprintf(&b, "- [ ] [`%s`](%s) (%dd old, %s)\n", s.Rel, workspace.FileLink(s.Path), s.AgeDays, mb(s.Bytes))
	}

	fmt.Fprintf(&b, "\n## E. Promotion Candidates in Temporary Directories (%d)\n\n", len(report.PromotionCandidates))
	for _, p := range report.PromotionCandidates {
		fmt.Fprintf(&b, "- [ ] Task `%s`: [`%s`](%s) (%d B)\n", p.TaskID, filepath.Base(p.Path), workspace.FileLink(p.Path), p.SizeBytes)
	}
	return b.String()
}
