package runner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

type classification struct {
	Slug    string `json:"slug"`
	Project string `json:"project"`
}

type classificationRecord struct {
	Source  string          `json:"source,omitempty"`
	Attempt int             `json:"attempt"`
	RetryAt time.Time       `json:"retry_at,omitempty"`
	Error   string          `json:"error,omitempty"`
	Result  *classification `json:"result,omitempty"`
}

type classificationJob struct {
	source string
	raw    string
	cancel context.CancelFunc
	done   chan struct{}
	result classification
	err    error
}

var classificationJobs sync.Map

// nameTask updates presentation and future routing while the active command
// keeps its original directory and task path. Failed naming never blocks work.
func (s *Service) nameTask(ctx context.Context, cfg settings.Config, task workspace.Task) error {
	meta, err := workspace.ReadMeta(task.Path)
	if err != nil || meta.Naming == nil {
		return err
	}
	source := filepath.Join(task.Path, "request.md")
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	fields, body := workspace.ReadDocument(string(data))
	body = commentsRE.ReplaceAllString(body, "")
	raw := workspace.Document(fields, strings.TrimSpace(body)+"\n")
	// Naming is independent of the executor selected for the actual work.
	namingConfig := cfg
	namingConfig.DefaultExecutor = "agy"
	chosen, ready, err := s.classifyIntake(ctx, namingConfig, source, raw, meta.Naming.Slug, meta.Naming.Project)
	if err != nil || !ready {
		return err
	}
	if meta.Naming.Slug {
		meta.Title = chosen.Slug
	}
	if meta.Naming.Project {
		meta.Project = chosen.Project
	}
	meta.Naming = nil
	if err := workspace.WriteMeta(task.Path, meta); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(s.paths.Root, ".state", "intake-classification", classificationKey(source, raw)+".json"))
	slog.Info("background naming applied", "task", task.ID, "title", meta.Title, "project", meta.Project)
	return nil
}

func (s *Service) classifyIntake(ctx context.Context, cfg settings.Config, source, raw string, needSlug, needProject bool) (classification, bool, error) {
	key := classificationKey(source, raw)
	path := filepath.Join(s.paths.Root, ".state", "intake-classification", key+".json")
	classificationJobs.Range(func(jobKey, value any) bool {
		job := value.(*classificationJob)
		if job.source == source && jobKey.(string) != path {
			job.cancel()
			select {
			case <-job.done:
				classificationJobs.Delete(jobKey)
			default:
			}
		}
		return true
	})
	var record classificationRecord
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &record); err != nil {
			return classification{}, false, fmt.Errorf("classification state: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return classification{}, false, err
	}
	if record.Result != nil {
		if err := validateClassification(*record.Result, cfg, needSlug, needProject); err == nil {
			return *record.Result, true, nil
		}
		// Project configuration changed after classification; retry against the new list.
		record = classificationRecord{}
	}
	record.Source = source
	if running, ok := classificationJobs.Load(path); ok {
		job := running.(*classificationJob)
		select {
		case <-job.done:
			classificationJobs.Delete(path)
			if job.err != nil {
				record.Attempt++
				delay := time.Duration(30<<min(record.Attempt-1, 4)) * time.Second
				if delay > 300*time.Second {
					delay = 300 * time.Second
				}
				record.RetryAt = time.Now().Add(delay)
				record.Error = job.err.Error()
				slog.Warn("intake classification retry", "source", filepath.Base(source), "attempt", record.Attempt, "delay_seconds", int(delay.Seconds()), "error", record.Error)
			} else {
				record.Result = &job.result
				record.Error = ""
				record.RetryAt = time.Time{}
				slog.Info("intake classified", "source", filepath.Base(source), "slug", job.result.Slug, "project", job.result.Project)
			}
			if err := writeClassification(path, record); err != nil {
				return classification{}, false, err
			}
			if record.Result != nil {
				return *record.Result, true, nil
			}
		default:
		}
		return classification{}, false, nil
	}
	if time.Now().Before(record.RetryAt) {
		return classification{}, false, nil
	}
	jobCtx, cancel := context.WithCancel(ctx)
	job := &classificationJob{source: source, raw: raw, cancel: cancel, done: make(chan struct{})}
	if err := writeClassification(path, record); err != nil {
		cancel()
		return classification{}, false, err
	}
	if _, loaded := classificationJobs.LoadOrStore(path, job); loaded {
		cancel()
		return classification{}, false, nil
	}
	slog.Info("intake classification started", "source", filepath.Base(source), "attempt", record.Attempt+1)
	go func() {
		job.result, job.err = classifyOnce(jobCtx, s.paths, cfg, namingText(source, raw), needSlug, needProject)
		cancel()
		close(job.done)
	}()
	return classification{}, false, nil
}

func classificationsPending(root string) int {
	prefix := filepath.Join(root, ".state", "intake-classification") + string(os.PathSeparator)
	n := 0
	classificationJobs.Range(func(key, _ any) bool {
		if strings.HasPrefix(key.(string), prefix) {
			job, _ := classificationJobs.Load(key)
			if job == nil {
				return true
			}
			current := job.(*classificationJob)
			if classificationSourceChanged(current) {
				current.cancel()
				select {
				case <-current.done:
					classificationJobs.Delete(key)
				default:
					n++
				}
			} else {
				select {
				case <-current.done:
				default:
					n++
				}
			}
		}
		return true
	})
	return n
}

func (s *Service) syncClassificationStatus(cfg settings.Config) error {
	dir := filepath.Join(s.paths.Root, ".state", "intake-classification")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		err = os.Remove(filepath.Join(s.paths.Root, ".state", "intake-status.txt"))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if err != nil {
		return err
	}
	var pending int
	var problem string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var record classificationRecord
		if err := json.Unmarshal(data, &record); err != nil {
			return err
		}
		if record.Source == "" || classificationSourceKey(record.Source) != strings.TrimSuffix(entry.Name(), ".json") {
			_ = os.Remove(path)
			continue
		}
		if record.Result != nil {
			continue
		}
		pending++
		if problem == "" && record.Error != "" {
			problem = record.Error + "; retry " + record.RetryAt.Format(time.RFC3339)
		}
	}
	status := filepath.Join(s.paths.Root, ".state", "intake-status.txt")
	if pending == 0 {
		if err := os.Remove(status); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	message := fmt.Sprintf("%d %s", pending, local(cfg.Language, "request(s) awaiting AI naming/project routing", "条委托等待 AI 命名或项目识别"))
	if problem != "" {
		message += ": " + problem
	}
	message += "\n"
	if previous, err := os.ReadFile(status); err == nil && string(previous) == message {
		return nil
	}
	return workspace.AtomicWrite(status, []byte(message), 0600)
}

func classificationSourceKey(source string) string {
	data, err := os.ReadFile(source)
	if err != nil {
		return ""
	}
	fm, body := workspace.ReadDocument(string(data))
	body = commentsRE.ReplaceAllString(body, "")
	if filepath.Base(source) == "new.md" || filepath.Base(source) == "compose.md" {
		body = acceptedRE.ReplaceAllString(body, "")
	}
	if strings.TrimSpace(body) == "" {
		return ""
	}
	return classificationKey(source, workspace.Document(fm, strings.TrimSpace(body)+"\n"))
}

func classificationSourceChanged(job *classificationJob) bool {
	data, err := os.ReadFile(job.source)
	if err != nil {
		return true
	}
	fm, body := workspace.ReadDocument(string(data))
	body = commentsRE.ReplaceAllString(body, "")
	if filepath.Base(job.source) == "new.md" || filepath.Base(job.source) == "compose.md" {
		body = acceptedRE.ReplaceAllString(body, "")
	}
	return workspace.Document(fm, strings.TrimSpace(body)+"\n") != job.raw
}

func classificationKey(source, raw string) string {
	sum := sha256.Sum256([]byte(source + "\x00" + raw))
	return hex.EncodeToString(sum[:])
}

func writeClassification(path string, record classificationRecord) error {
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	return workspace.AtomicWrite(path, append(data, '\n'), 0600)
}

func validateClassification(value classification, cfg settings.Config, needSlug, needProject bool) error {
	if needSlug && (!workspace.SafeID(value.Slug) || value.Slug == "task") {
		return errors.New("classification returned no usable name")
	}
	if needProject && cfg.Projects[value.Project] == "" {
		return errors.New("classification returned no configured project")
	}
	return nil
}

func classifyOnce(parent context.Context, paths workspace.Paths, cfg settings.Config, raw string, needSlug, needProject bool) (classification, error) {
	engine, ok := cfg.Engines[cfg.DefaultExecutor]
	if !ok {
		return classification{}, fmt.Errorf("default executor %q is not configured", cfg.DefaultExecutor)
	}
	command := engine.Command
	if command == "" {
		command = cfg.DefaultExecutor
	}
	binary, err := exec.LookPath(command)
	if err != nil {
		return classification{}, fmt.Errorf("classification command: %w", err)
	}
	ctx, cancel := context.WithTimeout(parent, 120*time.Second)
	defer cancel()
	projects := make([]string, 0, len(cfg.Projects))
	for project := range cfg.Projects {
		projects = append(projects, project)
	}
	sort.Strings(projects)
	taskText := cleanRequestForPrompt([]byte(raw))
	prompt := fmt.Sprintf("Name and route this task. Return only one JSON object with keys slug and project. slug must be 2 to 4 lowercase English words separated by hyphens. project must be one of %q; when no project applies, return an empty string so the configured default project can be used. Do not call tools or read files. Need slug: %t. Need project: %t. Task:\n<<<\n%s\n>>>", projects, needSlug, needProject, taskText[:min(len(taskText), 4000)])
	args := []string{}
	var outputPath string
	switch cfg.DefaultExecutor {
	case "codex":
		file, err := os.CreateTemp(filepath.Join(paths.Root, ".state"), "classify-*.json")
		if err != nil {
			return classification{}, err
		}
		outputPath = file.Name()
		file.Close()
		defer os.Remove(outputPath)
		args = []string{"exec", "--ephemeral", "--skip-git-repo-check", "--sandbox", "read-only", "-m", engine.Model, "-o", outputPath,
			"-c", `approval_policy="never"`, "-c", "features.computer_use=false", "-c", "features.browser_use=false"}
		if engine.ReasoningEffort != "" {
			args = append(args, "-c", `model_reasoning_effort="`+engine.ReasoningEffort+`"`)
		}
		args = append(args, "-")
	case "agy":
		args = []string{"-p", prompt, "--output-format", "json", "--mode", "plan", "--sandbox", "--model", engine.Model, "--effort", "high", "--print-timeout", "60s"}
	case "pi":
		args = []string{"--print", "--model", engine.Model, prompt}
	default:
		return classification{}, fmt.Errorf("classification executor %q is not supported", cfg.DefaultExecutor)
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	configureCommand(cmd)
	cmd.Cancel = func() error { stopCommand(cmd); return nil }
	cmd.WaitDelay = 2 * time.Second
	cmd.Dir = paths.Root
	if cfg.DefaultExecutor == "codex" {
		cmd.Stdin = strings.NewReader(prompt)
	}
	output, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return classification{}, ctx.Err()
		}
		return classification{}, fmt.Errorf("classification call: %w", err)
	}
	if outputPath != "" {
		output, err = os.ReadFile(outputPath)
		if err != nil {
			return classification{}, err
		}
	}
	if cfg.DefaultExecutor == "agy" {
		var outer struct {
			Response string `json:"response"`
		}
		if json.Unmarshal(output, &outer) == nil && outer.Response != "" {
			output = []byte(outer.Response)
		}
	}
	value, err := parseClassification(output, cfg, needSlug, needProject)
	if err != nil {
		return classification{}, err
	}
	return value, nil
}

func parseClassification(output []byte, cfg settings.Config, needSlug, needProject bool) (classification, error) {
	var lastError error
	for i, b := range output {
		if b != '{' {
			continue
		}
		var result classification
		if json.NewDecoder(bytes.NewReader(output[i:])).Decode(&result) == nil {
			result.Slug = strings.TrimSpace(strings.ToLower(result.Slug))
			result.Project = strings.TrimSpace(result.Project)
			if needProject && result.Project == "" && cfg.Projects[cfg.DefaultProject] != "" {
				result.Project = cfg.DefaultProject
			}
			if err := validateClassification(result, cfg, needSlug, needProject); err == nil {
				return result, nil
			} else {
				lastError = err
			}
		}
	}
	if lastError != nil {
		return classification{}, lastError
	}
	return classification{}, errors.New("classification response has no JSON object")
}
