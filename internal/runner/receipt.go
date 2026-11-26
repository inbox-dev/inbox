package runner

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

var generatedSession = regexp.MustCompile(`(?s)<!-- inbox-session:start -->.*?<!-- inbox-session:end -->\n?`)

func sessionReceipt(text, task string, cfg settings.Config, meta workspace.Meta) string {
	fm, body := workspace.ReadDocument(text)
	head, reply := workspace.SplitAnswer(body)
	// Replace only our own block; same-named user sections are ordinary content.
	head = generatedSession.ReplaceAllString(head, "")
	if fmEngine, fmModel, fmEffort := receiptModelFields(cfg, meta); fmEngine != "" {
		fm["engine"] = fmEngine
		if fmModel != "" {
			fm["model"] = fmModel
		}
		fm["effort"] = fmEffort
	}
	model, effort := meta.ActiveModel, meta.ActiveEffort
	if model == "" {
		model = meta.Model
	}
	if effort == "" {
		effort = meta.Effort
	}
	clean := func(v string) string {
		return strings.Map(func(r rune) rune {
			if r < ' ' || r == '`' {
				return -1
			}
			return r
		}, v)
	}
	isRunning := fm["status"] == "running"
	section := "<!-- inbox-session:start -->\n## " + i18n.T(cfg.Language, "receipt.heading.session") + "\n\n"
	section += fmt.Sprintf("- %s: `%s` · `%s`", i18n.T(cfg.Language, "receipt.session.agent_model"), clean(meta.Engine), clean(model))
	if effort != "" {
		section += " · " + i18n.Tf(cfg.Language, "receipt.session.reasoning", clean(effort))
	}
	if meta.ServiceTier != "" {
		section += " · " + i18n.Tf(cfg.Language, "receipt.session.service", clean(meta.ServiceTier))
	}
	section += "\n"
	if quota := formatQuotaText(meta.Engine, meta.Quota, model, cfg.Language); quota != "" {
		section += "- " + i18n.Tf(cfg.Language, "receipt.session.quota", quota) + "\n"
	}
	if usage := usageText(meta.Usage); usage != "" {
		section += "- " + i18n.Tf(cfg.Language, "receipt.session.usage", usage) + "\n"
	}
	section += "\n" + i18n.Tf(cfg.Language, "receipt.session.progress", workspace.ReceiptFileLink(filepath.Join(task, ".run", "progress.log"), task)) +
		" · " + i18n.Tf(cfg.Language, "receipt.session.conversation", workspace.ReceiptFileLink(filepath.Join(task, ".run", "chat.md"), task)) + "\n"
	if !isRunning && meta.SessionID != "" {
		section += "\n" + i18n.Tf(cfg.Language, "receipt.session.id", "`"+clean(meta.SessionID)+"`") + "\n"
		command := cfg.Engines[meta.Engine].Command
		if command == "" {
			command = meta.Engine
		}
		flag := map[string]string{"codex": "resume", "agy": "--conversation", "grok": "--session-id", "pi": "--session-id"}[meta.Engine]
		if project := cfg.Projects[meta.Project]; flag != "" && project != "" {
			quote := func(value string) string { return "'" + strings.ReplaceAll(clean(value), "'", "'\"'\"'") + "'" }
			section += "\n" + i18n.T(cfg.Language, "receipt.session.terminal_resume") + "\n\n```sh\ncd " + quote(project) + " && " + quote(command) + " " + flag + " " + quote(meta.SessionID) + "\n```\n"
		}
	}
	section += "<!-- inbox-session:end -->\n"
	body = strings.TrimRight(head, "\n") + "\n\n" + section + "\n## " + i18n.T(cfg.Language, "receipt.heading.reply") + "\n"
	if reply != "" {
		body += reply + "\n"
	}
	return workspace.Document(fm, body)
}

// A handoff may precede final usage/quota events. Refresh only the generated
// session block after shutdown, retaining the user's current reply verbatim.
func refreshSessionReceipt(task string, cfg settings.Config, meta workspace.Meta) error {
	path := filepath.Join(task, "receipt.md")
	for attempt := 0; attempt < 4; attempt++ {
		before, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		next := sessionReceipt(string(before), task, cfg, meta)
		if next == string(before) {
			return nil
		}
		latest, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Equal(before, latest) {
			continue
		}
		return workspace.AtomicWrite(path, []byte(next), 0644)
	}
	return fmt.Errorf("receipt changed while refreshing session metadata")
}

func usageText(raw json.RawMessage) string {
	var values map[string]json.RawMessage
	if json.Unmarshal(raw, &values) != nil {
		return ""
	}
	var parts []string
	for _, k := range []string{"input_tokens", "output_tokens", "total_tokens"} {
		var v float64
		if value, ok := values[k]; ok && json.Unmarshal(value, &v) == nil && v >= 0 {
			parts = append(parts, fmt.Sprintf("%s %.0f", k, v))
		}
	}
	return strings.Join(parts, " · ")
}

func formatQuotaText(engine string, raw json.RawMessage, model, lang string) string {
	if len(raw) == 0 {
		return ""
	}
	if engine == "agy" {
		if text := agyQuotaText(raw, model, lang); text != "" {
			return text
		}
	}
	return quotaText(raw, lang)
}

func quotaText(raw json.RawMessage, lang string) string {
	var snapshot struct {
		Primary   *quotaWindow `json:"primary"`
		Secondary *quotaWindow `json:"secondary"`
		Credits   struct {
			Unlimited bool            `json:"unlimited"`
			Balance   json.RawMessage `json:"balance"`
		} `json:"credits"`
	}
	if json.Unmarshal(raw, &snapshot) != nil {
		return ""
	}
	var parts []string
	for _, w := range []*quotaWindow{snapshot.Primary, snapshot.Secondary} {
		if w == nil || w.Used == nil || w.Minutes <= 0 {
			continue
		}
		label := fmt.Sprintf("%gmin", w.Minutes)
		if math.Mod(w.Minutes, 1440) == 0 {
			label = fmt.Sprintf("%gd", w.Minutes/1440)
		} else if math.Mod(w.Minutes, 60) == 0 {
			label = fmt.Sprintf("%gh", w.Minutes/60)
		}
		part := i18n.Tf(lang, "quota.remaining", label, fmt.Sprintf("%.0f%%", math.Max(0, math.Min(100, 100-*w.Used))))
		if w.Resets > 0 {
			part += " " + i18n.Tf(lang, "quota.reset", time.Unix(w.Resets, 0).Local().Format("01-02 15:04"))
		}
		parts = append(parts, part)
	}
	if snapshot.Credits.Unlimited {
		parts = append(parts, "credits ∞")
	} else if len(snapshot.Credits.Balance) > 0 {
		value := strings.Trim(string(snapshot.Credits.Balance), `"`)
		if n, err := strconv.ParseFloat(value, 64); err == nil && !math.IsNaN(n) && !math.IsInf(n, 0) {
			parts = append(parts, fmt.Sprintf("credits %g", n))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, " · ")
}

type quotaWindow struct {
	Used    *float64 `json:"used_percent"`
	Minutes float64  `json:"window_minutes"`
	Resets  int64    `json:"resets_at"`
}

// Native snapshots are accepted only from this session and this round.
func readRoundQuota(home string, meta workspace.Meta) (json.RawMessage, string, error) {
	start, err := time.Parse(time.RFC3339, meta.Started)
	if err != nil || meta.SessionID == "" {
		return nil, "", nil
	}
	var raw json.RawMessage
	var stamp string
	latest := start.Add(-time.Nanosecond)
	err = filepath.WalkDir(filepath.Join(home, "sessions"), func(path string, d fs.DirEntry, walkErr error) error {
		if errors.Is(walkErr, os.ErrNotExist) {
			return nil
		}
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || d.Type()&os.ModeSymlink != 0 || !strings.HasSuffix(d.Name(), meta.SessionID+".jsonl") {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		scan := bufio.NewScanner(f)
		scan.Buffer(make([]byte, 4096), 8*1024*1024)
		for scan.Scan() {
			if !bytes.Contains(scan.Bytes(), []byte(`"rate_limits"`)) {
				continue
			}
			var event struct {
				Timestamp string `json:"timestamp"`
				Payload   struct {
					Type   string          `json:"type"`
					Limits json.RawMessage `json:"rate_limits"`
				} `json:"payload"`
			}
			if json.Unmarshal(scan.Bytes(), &event) != nil || event.Payload.Type != "token_count" || len(event.Payload.Limits) == 0 || string(event.Payload.Limits) == "null" {
				continue
			}
			t, err := time.Parse(time.RFC3339Nano, event.Timestamp)
			if err == nil && !t.Before(start) && !t.Before(latest) {
				raw = append(json.RawMessage(nil), event.Payload.Limits...)
				stamp = event.Timestamp
				latest = t
			}
		}
		return scan.Err()
	})
	return raw, stamp, err
}
