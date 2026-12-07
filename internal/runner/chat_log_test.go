package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWriteChatEntryNewestFirstAndDenoising(t *testing.T) {
	task := t.TempDir()
	if err := os.MkdirAll(filepath.Join(task, ".run"), 0700); err != nil {
		t.Fatal(err)
	}

	t1 := time.Date(2026, 12, 1, 15, 0, 10, 0, time.Local)
	t2 := time.Date(2026, 12, 1, 15, 5, 46, 0, time.Local)
	t3 := time.Date(2026, 12, 1, 15, 5, 48, 0, time.Local)
	t4 := time.Date(2026, 12, 1, 15, 6, 2, 0, time.Local)

	userReq := "---\neffort: \"xhigh\"\nengine: \"agy\"\nproject: \"auto\"\n---\n请把 chat.md 改成倒序。\n"
	if err := writeChatEntryAt(task, "user", userReq, t1); err != nil {
		t.Fatal(err)
	}

	agentReceipt := `---
effort: "xhigh"
engine: "agy"
model: "gemini-4-neon"
status: "needs-you"
updated: "2026-12-01 15:05:46"
---
## 结论

赞成改成倒序。

## 产物

- [chat_log.go](vscode://file/tmp/chat_log.go)

<!-- inbox-session:start -->
## 会话

- 执行器 / 模型: ` + "`agy`" + ` · ` + "`gemini-4-neon`" + `

终端续聊：

` + "```sh\ncd '/tmp' && 'agy' --conversation 'abc'\n```" + `
<!-- inbox-session:end -->

## 你的答复

draft text that should not stay in agent entry
`
	if err := writeChatEntryAt(task, "agent", agentReceipt, t2); err != nil {
		t.Fatal(err)
	}

	if err := writeChatEntryAt(task, "assistant", "已完成方案评估并写回执。", t3); err != nil {
		t.Fatal(err)
	}

	enReceipt := "---\nstatus: \"review\"\n---\n## Summary\n\nAll done.\n\n<!-- inbox-session:start -->\n## Session\nnoise\n<!-- inbox-session:end -->\n\n## Your Reply\n"
	if err := writeChatEntryAt(task, "agent", enReceipt, t4); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(filepath.Join(task, ".run", "chat.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)

	if strings.HasPrefix(text, "---") {
		t.Fatalf("chat.md must not start with horizontal rule / frontmatter delimiter:\n%s", text)
	}

	idxEnAgent := strings.Index(text, "# 2026-12-01 15:06:02 · agent · review")
	idxAssistant := strings.Index(text, "# 2026-12-01 15:05:48 · assistant")
	idxZhAgent := strings.Index(text, "# 2026-12-01 15:05:46 · agent · needs-you")
	idxUser := strings.Index(text, "# 2026-12-01 15:00:10 · user")
	if idxEnAgent < 0 || idxAssistant < 0 || idxZhAgent < 0 || idxUser < 0 {
		t.Fatalf("missing expected headers in chat.md:\n%s", text)
	}
	if idxEnAgent >= idxAssistant || idxAssistant >= idxZhAgent || idxZhAgent >= idxUser {
		t.Fatalf("expected newest-first order (enAgent < assistant < zhAgent < user):\n%s", text)
	}

	for _, want := range []string{
		"请把 chat.md 改成倒序。",
		"## 结论\n\n赞成改成倒序。",
		"## 产物\n\n- [chat_log.go](vscode://file/tmp/chat_log.go)",
		"已完成方案评估并写回执。",
		"## Summary\n\nAll done.",
		"\n\n---\n\n",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing expected content %q:\n%s", want, text)
		}
	}

	for _, unwanted := range []string{
		"effort: \"xhigh\"",
		"<!-- inbox-session:start -->",
		"## 会话",
		"终端续聊",
		"## 你的答复",
		"draft text that should not stay",
		"## Session",
		"## Your Reply",
	} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("unexpected boilerplate %q remained in chat.md:\n%s", unwanted, text)
		}
	}
}

func TestWriteChatEntryPreservesSessionMarkersInsideCodeFences(t *testing.T) {
	task := t.TempDir()
	if err := os.MkdirAll(filepath.Join(task, ".run"), 0700); err != nil {
		t.Fatal(err)
	}

	receipt := "---\nstatus: \"review\"\n---\n## 结论\n\n示例代码如下：\n\n```md\n<!-- inbox-session:start -->\n## 示例会话\n<!-- inbox-session:end -->\n```\n\n<!-- inbox-session:start -->\n## 会话\nREAL_BOILERPLATE\n<!-- inbox-session:end -->\n\n## 你的答复\n"
	if err := writeChatEntryAt(task, "agent", receipt, time.Date(2026, 12, 1, 16, 0, 0, 0, time.Local)); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(filepath.Join(task, ".run", "chat.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, "## 示例会话") {
		t.Fatalf("code-fenced example session marker was stripped:\n%s", text)
	}
	if strings.Contains(text, "REAL_BOILERPLATE") {
		t.Fatalf("real generated session block was not stripped:\n%s", text)
	}
}

func TestWriteChatEntryLegacyMigrationAndEdgeCases(t *testing.T) {
	t.Run("multi-entry legacy flips once, strips boilerplate, and keeps fenced fake header", func(t *testing.T) {
		task := t.TempDir()
		chatPath := filepath.Join(task, ".run", "chat.md")
		if err := os.MkdirAll(filepath.Dir(chatPath), 0700); err != nil {
			t.Fatal(err)
		}
		legacy := "## 2026-12-01 15:00 user\n---\nproject: \"inbox\"\n---\n初始提问\n\n" +
			"## 2026-12-01 15:05 agent\n---\nstatus: \"needs-you\"\n---\n## 结论\n\n第一轮结论：\n\n" +
			"```markdown\n## 2026-12-01 15:02 fake\n不应拆分\n```\n\n" +
			"<!-- inbox-session:start -->\n## 会话\nOLD_SESSION_NOISE\n<!-- inbox-session:end -->\n\n## 你的答复\n\n" +
			"## 2026-12-01 15:05 assistant\n第一轮助手摘要\n\n"
		if err := os.WriteFile(chatPath, []byte(legacy), 0600); err != nil {
			t.Fatal(err)
		}
		if err := writeChatEntryAt(task, "user", "第二轮追问", time.Date(2026, 12, 1, 16, 0, 5, 0, time.Local)); err != nil {
			t.Fatal(err)
		}
		if err := writeChatEntryAt(task, "assistant", "第二轮完成", time.Date(2026, 12, 1, 16, 0, 12, 0, time.Local)); err != nil {
			t.Fatal(err)
		}
		raw, _ := os.ReadFile(chatPath)
		text := string(raw)
		prev := -1
		for _, m := range []string{
			"# 2026-12-01 16:00:12 · assistant",
			"# 2026-12-01 16:00:05 · user",
			"# 2026-12-01 15:05 · assistant",
			"# 2026-12-01 15:05 · agent · needs-you",
			"# 2026-12-01 15:00 · user",
		} {
			idx := strings.Index(text, m)
			if idx <= prev {
				t.Fatalf("marker %q out of order (prev=%d idx=%d):\n%s", m, prev, idx, text)
			}
			prev = idx
		}
		if strings.Contains(text, "# 2026-12-01 15:02 · fake") || !strings.Contains(text, "## 2026-12-01 15:02 fake\n不应拆分") {
			t.Fatalf("fenced fake header mishandled:\n%s", text)
		}
		if strings.Contains(text, "OLD_SESSION_NOISE") || strings.Contains(text, `project: "inbox"`) {
			t.Fatalf("legacy boilerplate leaked:\n%s", text)
		}
	})

	cases := []struct {
		name    string
		initial string
		role    string
		entry   string
		at      time.Time
		order   []string
		exact   string
	}{
		{
			name:    "single legacy entry upgrades to H1",
			initial: "## 2026-12-01 15:00 user\n---\nproject: \"inbox\"\n---\nhello\n\n",
			role:    "assistant",
			entry:   "reply",
			at:      time.Date(2026, 12, 1, 15, 1, 2, 0, time.Local),
			exact:   "# 2026-12-01 15:01:02 · assistant\n\nreply\n\n---\n\n# 2026-12-01 15:00 · user\n\nhello\n",
		},
		{
			name:    "custom non-legacy preserved verbatim",
			initial: "# Automation: Daily Report\n\nsummary body\n",
			role:    "user",
			entry:   "follow-up",
			at:      time.Date(2026, 12, 1, 16, 0, 0, 0, time.Local),
			order:   []string{"# 2026-12-01 16:00:00 · user", "follow-up", "# Automation: Daily Report"},
		},
		{
			name:    "already descending legacy not double-reversed",
			initial: "## 2026-12-01 16:00 assistant\nnewer\n\n## 2026-12-01 15:00 user\nolder\n",
			role:    "user",
			entry:   "newest",
			at:      time.Date(2026, 12, 1, 17, 0, 0, 0, time.Local),
			order:   []string{"newest", "newer", "older"},
		},
		{
			name:    "unclosed decorative tilde line does not trap parser",
			initial: "## 2026-12-01 15:00 user\nfirst\n~~~~~~~~~~~~\n\n## 2026-12-01 15:05 assistant\nsecond\n",
			role:    "user",
			entry:   "third",
			at:      time.Date(2026, 12, 1, 15, 10, 0, 0, time.Local),
			order:   []string{"third", "second", "first"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			task := t.TempDir()
			chatPath := filepath.Join(task, ".run", "chat.md")
			_ = os.MkdirAll(filepath.Dir(chatPath), 0700)
			_ = os.WriteFile(chatPath, []byte(tc.initial), 0600)
			if err := writeChatEntryAt(task, tc.role, tc.entry, tc.at); err != nil {
				t.Fatal(err)
			}
			raw, _ := os.ReadFile(chatPath)
			text := string(raw)
			if tc.exact != "" && text != tc.exact {
				t.Fatalf("got:\n%s\nwant:\n%s", text, tc.exact)
			}
			prev := -1
			for _, m := range tc.order {
				idx := strings.Index(text, m)
				if idx <= prev {
					t.Fatalf("marker %q out of order:\n%s", m, text)
				}
				prev = idx
			}
		})
	}

	t.Run("empty text is a no-op", func(t *testing.T) {
		task := t.TempDir()
		if err := writeChatEntryAt(task, "assistant", "   \n\t ", time.Now()); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(task, ".run", "chat.md")); !os.IsNotExist(err) {
			t.Fatalf("expected empty write to skip creating chat.md, err=%v", err)
		}
	})
}

func TestWriteChatEntryConcurrentWritesNoLoss(t *testing.T) {
	task := t.TempDir()
	if err := os.MkdirAll(filepath.Join(task, ".run"), 0700); err != nil {
		t.Fatal(err)
	}

	const workers = 24
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	base := time.Date(2026, 12, 1, 16, 30, 0, 0, time.Local)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			role := []string{"user", "assistant", "agent", "peer helper"}[id%4]
			body := fmt.Sprintf("MARKER_%02d", id)
			if role == "agent" {
				body = fmt.Sprintf("---\nstatus: \"review\"\n---\n## 结论\n\nMARKER_%02d\n\n## 你的答复\n", id)
			}
			if err := writeChatEntryAt(task, role, body, base.Add(time.Duration(id)*time.Second)); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent writeChatEntry failed: %v", err)
	}

	raw, err := os.ReadFile(filepath.Join(task, ".run", "chat.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for i := 0; i < workers; i++ {
		marker := fmt.Sprintf("MARKER_%02d", i)
		if count := strings.Count(text, marker); count != 1 {
			t.Fatalf("expected %s exactly once, got %d:\n%s", marker, count, text)
		}
	}
}
