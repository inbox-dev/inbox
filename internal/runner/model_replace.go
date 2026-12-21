package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

type ModelReplaceChange struct {
	Path  string `json:"path"`
	Count int    `json:"count"`
}

type ModelReplaceReport struct {
	OldModel string               `json:"old_model"`
	NewModel string               `json:"new_model"`
	Engine   string               `json:"engine,omitempty"`
	Changes  []ModelReplaceChange `json:"changes"`
	Total    int                  `json:"total"`
}

// ReplaceModel replaces oldModel with newModel across settings/config.json and
// settings/schedules/*.md (both frontmatter and prompt text references).
func ReplaceModel(p workspace.Paths, oldModel, newModel, engineFilter string) (ModelReplaceReport, error) {
	oldModel = strings.TrimSpace(oldModel)
	newModel = strings.TrimSpace(newModel)
	engineFilter = strings.TrimSpace(engineFilter)
	if oldModel == "" || newModel == "" {
		return ModelReplaceReport{}, fmt.Errorf("old and new model names are required")
	}
	if oldModel == newModel {
		return ModelReplaceReport{}, fmt.Errorf("old and new model names are identical: %q", oldModel)
	}
	cfg, err := settings.Load(p)
	if err != nil {
		return ModelReplaceReport{}, err
	}
	report := ModelReplaceReport{OldModel: oldModel, NewModel: newModel, Engine: engineFilter}

	if n := replaceInConfig(&cfg, oldModel, newModel, engineFilter); n > 0 {
		if err := settings.Save(p, cfg); err != nil {
			return report, err
		}
		report.Changes = append(report.Changes, ModelReplaceChange{Path: "settings/config.json", Count: n})
		report.Total += n
	}

	scheduleChanges, err := replaceInSchedules(p, cfg, oldModel, newModel, engineFilter)
	if err != nil {
		return report, err
	}
	for _, ch := range scheduleChanges {
		report.Changes = append(report.Changes, ch)
		report.Total += ch.Count
	}
	return report, nil
}

func replaceInConfig(cfg *settings.Config, oldModel, newModel, engineFilter string) int {
	count := 0
	for name, eng := range cfg.Engines {
		if engineFilter != "" && name != engineFilter {
			continue
		}
		if eng.Model == oldModel {
			eng.Model = newModel
			cfg.Engines[name] = eng
			count++
		}
	}
	if (engineFilter == "" || cfg.DefaultExecutor == engineFilter) && cfg.Classifier.Model == oldModel {
		cfg.Classifier.Model = newModel
		count++
	}
	subEngine := strings.TrimSpace(cfg.Subtask.Engine)
	if subEngine == "" {
		subEngine = cfg.DefaultExecutor
	}
	if (engineFilter == "" || subEngine == engineFilter) && cfg.Subtask.Model == oldModel {
		cfg.Subtask.Model = newModel
		count++
	}
	return count
}

func replaceInSchedules(p workspace.Paths, cfg settings.Config, oldModel, newModel, engineFilter string) ([]ModelReplaceChange, error) {
	dir := filepath.Join(p.Settings(), "schedules")
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".md") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)

	tokenRE := buildModelTokenRegexp(oldModel, engineFilter)
	var changes []ModelReplaceChange
	for _, name := range names {
		fullPath := filepath.Join(dir, name)
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			return changes, err
		}
		content := string(raw)
		if engineFilter != "" {
			fields, _ := workspace.ReadDocument(content)
			eng, _ := splitEngineModel(strings.TrimSpace(fields["model"]), cfg.DefaultExecutor)
			if eng != engineFilter && !strings.Contains(content, engineFilter+"/"+oldModel) {
				continue
			}
		}
		updated, n := replaceModelTokens(content, tokenRE, newModel)
		if n == 0 {
			continue
		}
		if err := workspace.AtomicWrite(fullPath, []byte(updated), 0644); err != nil {
			return changes, err
		}
		changes = append(changes, ModelReplaceChange{
			Path:  filepath.ToSlash(filepath.Join("settings", "schedules", name)),
			Count: n,
		})
	}
	return changes, nil
}

func buildModelTokenRegexp(oldModel, engineFilter string) *regexp.Regexp {
	escaped := regexp.QuoteMeta(oldModel)
	if engineFilter != "" {
		prefix := regexp.QuoteMeta(engineFilter)
		return regexp.MustCompile(`(^|[^A-Za-z0-9._/-])(` + prefix + `/|)()` + escaped + `($|[^A-Za-z0-9._-])`)
	}
	return regexp.MustCompile(`(^|[^A-Za-z0-9._-])()()` + escaped + `($|[^A-Za-z0-9._-])`)
}

func replaceModelTokens(content string, re *regexp.Regexp, newModel string) (string, int) {
	count := 0
	// Iterate because adjacent matches may share boundary characters.
	for {
		matched := false
		content = re.ReplaceAllStringFunc(content, func(m string) string {
			sub := re.FindStringSubmatch(m)
			if len(sub) < 5 {
				return m
			}
			matched = true
			count++
			return sub[1] + sub[2] + newModel + sub[4]
		})
		if !matched {
			break
		}
	}
	return content, count
}
