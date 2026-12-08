package importer

import (
	"context"
	"encoding/json"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTerminalTurnAndUserDraft(t *testing.T) {
	p := workspace.New(t.TempDir())
	p.Ensure()
	cfg := settings.Defaults()
	now := time.Unix(1800000000, 0)
	called := 0
	q := func(_ context.Context, _ string, sql string) ([]byte, error) {
		called++
		if strings.Contains(sql, "FROM threads") {
			return []byte(`[{"id":"session-1","title":"Title","cwd":"/work","updated_at_ms":1800000050000}]`), nil
		}
		if strings.Contains(sql, "FROM thread_turns") {
			return []byte(`[{"turn_id":"t1","status":"completed","completed_at":1800000040}]`), nil
		}
		item, _ := json.Marshal(map[string]any{"phase": "final_answer", "text": "## Your reply\nsource must not become a submitted reply"})
		data, _ := json.Marshal([]map[string]string{{"turn_id": "t1", "item_json": string(item)}})
		return data, nil
	}
	if err := SyncWith(context.Background(), p, cfg, "unused", q, now); err != nil {
		t.Fatal(err)
	}
	if called != 0 {
		t.Fatal("queried before baseline")
	}
	if err := SyncWith(context.Background(), p, cfg, "unused", q, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(p.Task("codex-auto-session-1"), "receipt.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, answer := workspace.SplitAnswer(string(data))
	if answer != "" {
		t.Fatal("external final became a reply", answer)
	}
	if !strings.Contains(string(data), "Codex automation: Title") || strings.Contains(string(data), "定时任务") {
		t.Fatalf("expected English imported receipt, got:\n%s", data)
	}
	draft := string(data) + "user draft\n"
	os.WriteFile(path, []byte(draft), 0600)
	if err := SyncWith(context.Background(), p, cfg, "unused", q, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(path)
	if string(after) != draft {
		t.Fatal("overwrote user draft")
	}

	// Verify Chinese workspace produces localized Chinese receipt.
	pZH := workspace.New(t.TempDir())
	pZH.Ensure()
	cfgZH := settings.Defaults()
	cfgZH.Language = "zh"
	if err := SyncWith(context.Background(), pZH, cfgZH, "unused", q, now); err != nil {
		t.Fatal(err)
	}
	if err := SyncWith(context.Background(), pZH, cfgZH, "unused", q, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	zhData, err := os.ReadFile(filepath.Join(pZH.Task("codex-auto-session-1"), "receipt.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(zhData), "Codex 定时任务：Title") || !strings.Contains(string(zhData), "## 摘要") {
		t.Fatalf("expected Chinese imported receipt, got:\n%s", zhData)
	}
}
