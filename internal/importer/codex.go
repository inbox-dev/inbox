// Package importer mirrors completed external automation turns without modifying Codex databases.
package importer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/notice"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type Query func(context.Context, string, string) ([]byte, error)
type state struct {
	Baseline int64 `json:"baseline_ms"`
	Scanned  int64 `json:"scanned_ms"`
}
type thread struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	CWD     string `json:"cwd"`
	Updated int64  `json:"updated_at_ms"`
}
type turn struct {
	ID        string  `json:"turn_id"`
	Status    string  `json:"status"`
	Completed float64 `json:"completed_at"`
}
type source struct {
	Thread      string `json:"thread_id"`
	Turn        string `json:"turn_id"`
	CWD         string `json:"cwd"`
	Fingerprint string `json:"fingerprint"`
	Head        string `json:"receipt_head_sha256"`
}

func sqlite(ctx context.Context, path, sql string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "sqlite3", "-readonly", "-json", path, sql)
	data, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("sqlite3 read-only query failed: %w", err)
	}
	if len(data) == 0 {
		return []byte("[]"), nil
	}
	return data, nil
}
func digest(s string) string { sum := sha256.Sum256([]byte(s)); return hex.EncodeToString(sum[:]) }
func queryJSON(ctx context.Context, q Query, path, sql string, out any) error {
	raw, err := q(ctx, path, sql)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
func Sync(ctx context.Context, p workspace.Paths, cfg settings.Config) error {
	if !cfg.CodexImport {
		return nil
	}
	home := os.Getenv("CODEX_HOME")
	if home == "" {
		user, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		home = filepath.Join(user, ".codex")
	}
	if err := SyncWith(ctx, p, cfg, home, sqlite, time.Now()); err != nil {
		return err
	}
	return notifyImports(ctx, p, cfg, notice.Send)
}

func notifyImports(ctx context.Context, p workspace.Paths, cfg settings.Config, send func(context.Context, settings.Config, string, string, string) error) error {
	if !cfg.Notifications {
		return nil
	}
	tasks, err := workspace.List(p)
	if err != nil {
		return err
	}
	for _, task := range tasks {
		if task.Status != "review" && task.Status != "needs-you" {
			continue
		}
		raw, e := os.ReadFile(filepath.Join(task.Path, ".run", "source-session.json"))
		if os.IsNotExist(e) {
			continue
		}
		if e != nil {
			return e
		}
		var record source
		if e = json.Unmarshal(raw, &record); e != nil {
			return e
		}
		if record.Thread == "" || record.Fingerprint == "" {
			continue
		}
		stamp := record.Thread + "\x00" + record.Turn + "\x00" + task.Status
		path := filepath.Join(task.Path, ".run", "source-notified.txt")
		old, _ := os.ReadFile(path)
		if string(old) == stamp {
			continue
		}
		if e = workspace.AtomicWrite(path, []byte(stamp), 0600); e != nil {
			return e
		}
		if e = send(ctx, cfg, p.Root, task.ID, task.Status); e != nil {
			slog.Warn("import notification failed", "task", task.ID, "status", task.Status, "error", e)
		}
	}
	return nil
}

// SyncWith accepts a query boundary for isolated tests. Queries must be read-only.
func SyncWith(ctx context.Context, p workspace.Paths, cfg settings.Config, home string, q Query, now time.Time) error {
	statePath := filepath.Join(p.State(), "codex-import.json")
	var st state
	raw, err := os.ReadFile(statePath)
	if errors.Is(err, os.ErrNotExist) {
		st = state{Baseline: now.UnixMilli(), Scanned: now.UnixMilli()}
		data, _ := json.Marshal(st)
		return workspace.AtomicWrite(statePath, data, 0600)
	}
	if err != nil {
		return err
	}
	if err = json.Unmarshal(raw, &st); err != nil {
		return err
	}
	if now.UnixMilli()-st.Scanned < 30000 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var threads []thread
	db := filepath.Join(home, "state_5.sqlite")
	history := filepath.Join(home, "thread_history_1.sqlite")
	if err = queryJSON(ctx, q, db, "SELECT id,title,cwd,updated_at_ms FROM threads WHERE thread_source='automation' ORDER BY created_at_ms", &threads); err != nil {
		return err
	}
	for _, th := range threads {
		if !workspace.SafeID("codex-auto-" + th.ID) {
			return fmt.Errorf("invalid external session id")
		}
		var turns []turn
		if err = queryJSON(ctx, q, history, "SELECT turn_id,status,completed_at FROM thread_turns WHERE thread_id="+quote(th.ID)+" ORDER BY rollout_ordinal", &turns); err != nil {
			return err
		}
		if len(turns) == 0 {
			continue
		}
		last := turns[len(turns)-1]
		if last.Status != "completed" && last.Status != "failed" && last.Status != "interrupted" {
			continue
		}
		if int64(last.Completed*1000) <= st.Baseline {
			continue
		}
		var messages []struct {
			TurnID string `json:"turn_id"`
			Item   string `json:"item_json"`
		}
		if err = queryJSON(ctx, q, history, "SELECT turn_id,item_json FROM thread_items WHERE thread_id="+quote(th.ID)+" AND item_type='agentMessage' ORDER BY rollout_ordinal", &messages); err != nil {
			return err
		}
		final := ""
		for _, msg := range messages {
			if msg.TurnID != last.ID {
				continue
			}
			var item struct {
				Phase string `json:"phase"`
				Text  string `json:"text"`
			}
			if err = json.Unmarshal([]byte(msg.Item), &item); err != nil {
				return err
			}
			if item.Phase == "final_answer" {
				final = item.Text
			}
		}
		dir := p.Task("codex-auto-" + th.ID)
		meta, err := workspace.ReadMeta(dir)
		if err != nil {
			return err
		}
		if meta.Round > 0 {
			continue
		}
		receipt := filepath.Join(dir, "receipt.md")
		existing, readErr := os.ReadFile(receipt)
		if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
			return readErr
		}
		var prior source
		sourcePath := filepath.Join(dir, ".run", "source-session.json")
		sourceRaw, sourceErr := os.ReadFile(sourcePath)
		if sourceErr == nil {
			if err = json.Unmarshal(sourceRaw, &prior); err != nil {
				return err
			}
		} else if !errors.Is(sourceErr, os.ErrNotExist) {
			return sourceErr
		}
		head, answer := workspace.SplitAnswer(string(existing))
		if len(existing) > 0 && (prior.Head == "" || digest(head) != prior.Head || answer != "" || workspace.Status(string(existing)) == "closed" || workspace.Status(string(existing)) == "later") {
			continue
		}
		fp := digest(last.ID + "\x00" + last.Status + "\x00" + final)
		if prior.Fingerprint == fp {
			continue
		}
		status := "needs-you"
		if last.Status == "completed" && strings.TrimSpace(final) != "" {
			status = "review"
		}
		title := th.Title
		if title == "" {
			title = i18n.T(cfg.Language, "importer.codex.default_title")
		}
		conclusion := i18n.Tf(cfg.Language, "importer.codex.conclusion_header", title, last.Status)
		if final != "" {
			for _, line := range strings.Split(final, "\n") {
				conclusion += "> " + line + "\n"
			}
		} else {
			conclusion += i18n.T(cfg.Language, "importer.codex.no_final_answer")
		}
		next := workspace.Receipt(status, cfg.Language, conclusion)
		nextHead, _ := workspace.SplitAnswer(next)
		for _, part := range []string{".run", "scratch", "attachments"} {
			if err = os.MkdirAll(filepath.Join(dir, part), 0700); err != nil {
				return err
			}
		}
		project := ""
		for name, cwd := range cfg.Projects {
			if filepath.Clean(cwd) == filepath.Clean(th.CWD) {
				project = name
				break
			}
		}
		request := workspace.Document(
			map[string]string{"model": "codex", "project": project},
			i18n.Tf(cfg.Language, "importer.codex.request_body", title, th.ID, th.CWD),
		)
		if _, err = os.Stat(filepath.Join(dir, "request.md")); errors.Is(err, os.ErrNotExist) {
			if err = workspace.AtomicWrite(filepath.Join(dir, "request.md"), []byte(request), 0600); err != nil {
				return err
			}
		}
		meta.Engine = "codex"
		meta.Model = cfg.Engines["codex"].Model
		meta.Effort = cfg.Engines["codex"].ReasoningEffort
		meta.SessionID = th.ID
		meta.Project = project
		meta.Updated = now.Format(time.RFC3339)
		if status == "needs-you" {
			meta.Fault = "External automation incomplete or failed"
		}
		if err = workspace.WriteMeta(dir, meta); err != nil {
			return err
		}
		record := source{th.ID, last.ID, th.CWD, fp, digest(nextHead)}
		data, _ := json.MarshalIndent(record, "", "  ")
		if err = workspace.AtomicWrite(sourcePath, data, 0600); err != nil {
			return err
		}
		if err = workspace.AtomicWrite(receipt, []byte(next), 0600); err != nil {
			return err
		}
	}
	st.Scanned = now.UnixMilli()
	data, _ := json.Marshal(st)
	return workspace.AtomicWrite(statePath, data, 0600)
}
