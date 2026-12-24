package runner

import (
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestSessionReceiptRendersStateAwareCommandsWithoutDuplication(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	task := p.Task("cmd-demo")
	meta := workspace.Meta{Engine: "codex", Model: "gpt-5.4"}

	cases := []struct {
		status string
		lang   string
		engine string
		marker string
		want   []string
		absent []string
	}{
		{"running", "en", "codex", "| Reply | Action |", []string{"command: \"\"", "| Frontmatter `command` | Action |", "|---|---|", "| `stop` |", "| `next: <text>` |", "| `swarm` |", "| `plan` |", "| `compact` |", "## Reply"}, []string{"| `goal` |", "`/goal`", "`/model", "## Command\n", "## Commands\n", "<details>", "<table>", "<thead>"}},
		{"review", "en", "agy", "| Reply | Action |", []string{"command: \"\"", "| Frontmatter `command` | Action |", "|---|---|", "| `goal` |", "| `swarm` |", "| `plan` |", "| `compact` |", "| `later` |", "| `idea` |", "| `pin` |", "| `close` |", "## Reply"}, []string{"`/goal`", "`/model", "## Command\n", "## Commands\n", "<details>", "<table>", "<thead>"}},
		{"later", "zh", "agy", "| 下方回复 | 说明 |", []string{"command: \"\"", "| 顶部 `command` | 说明 |", "|---|---|", "| `goal` |", "| `now` |", "| `idea` |", "| `pin` |", "| `close` |", "## 回复"}, []string{"`/goal`", "`/model", "## 命令\n", "## 可用命令\n", "<details>", "<table>", "<thead>"}},
		{"closed", "zh", "agy", "| 下方回复 | 说明 |", []string{"command: \"\"", "|---|---|", "| `restore` |", "## 回复"}, []string{"| 顶部 `command` |", "| `goal` |", "| `swarm` |", "`/model", "## 命令\n", "## 可用命令\n", "<details>", "<table>", "<thead>"}},
	}

	for _, tc := range cases {
		cfg := settings.Defaults()
		cfg.Language = tc.lang
		m := meta
		m.Engine = tc.engine
		doc := "---\nstatus: " + tc.status + "\n---\n## Summary\n\nBody.\n\n## Reply\n"
		rendered := sessionReceipt(doc, task, cfg, m)
		if !strings.Contains(rendered, tc.marker) {
			t.Fatalf("status=%s lang=%s missing marker %q in:\n%s", tc.status, tc.lang, tc.marker, rendered)
		}
		for _, sub := range tc.want {
			if !strings.Contains(rendered, sub) {
				t.Fatalf("status=%s lang=%s missing %q in:\n%s", tc.status, tc.lang, sub, rendered)
			}
		}
		for _, sub := range tc.absent {
			if strings.Contains(rendered, sub) {
				t.Fatalf("status=%s lang=%s unexpectedly contained %q in:\n%s", tc.status, tc.lang, sub, rendered)
			}
		}
		// Refreshing twice must not duplicate the Markdown command tables.
		again := sessionReceipt(rendered, task, cfg, m)
		if strings.Count(again, tc.marker) != 1 {
			t.Fatalf("status=%s lang=%s duplicated %q in:\n%s", tc.status, tc.lang, tc.marker, again)
		}
	}

	// User-authored ## Commands section, custom <details>, and custom Markdown tables
	// (even sharing the same header) must survive StripSessionSection.
	userDoc := "## Summary\n\nIntro.\n\n## Commands\n\nRun `make build`.\n\n| Reply | Action |\n|---|---|\n| `yes` | Custom user action |\n\n<details>\n<summary>可用命令</summary>\n\nCustom notes.\n\n</details>\n\n<details>\n<summary>可用命令</summary>\n<table>\n<thead><tr><th>下方回复</th><th>说明</th></tr></thead>\n<tbody>\n<tr><td><code>close</code></td><td>归档</td></tr>\n</tbody>\n</table>\n<table>\n<thead><tr><th>Custom</th><th>Notes</th></tr></thead>\n<tbody><tr><td>a</td><td>b</td></tr></tbody>\n</table>\n</details>\n\n## Reply\n"
	stripped := workspace.StripSessionSection(userDoc)
	if !strings.Contains(stripped, "Run `make build`.") || !strings.Contains(stripped, "Custom user action") || !strings.Contains(stripped, "Custom notes.") || !strings.Contains(stripped, "<th>Custom</th>") {
		t.Fatalf("user-authored sections were stripped:\n%s", stripped)
	}

	// Legacy PR #54/#56/#58/#62/#64 receipts must upgrade cleanly without duplication.
	legacy := "---\nstatus: \"needs-you\"\n---\n## 摘要\n\n完成。\n\n## 可用命令\n\n- 执行指令（填顶部 `command:`）：`goal` 彻底完成 · `swarm` 多代理\n- 任务操作（填下方 `## 回复`）：`later` 暂缓 · `keep` 留存 · `close` 归档\n\n## 回复\n"
	cfg := settings.Defaults()
	cfg.Language = "zh"
	upgraded := sessionReceipt(legacy, task, cfg, workspace.Meta{Engine: "agy", Model: "gemini-4-neon"})
	if strings.Contains(upgraded, "## 可用命令") || strings.Contains(upgraded, "<details>") || strings.Count(upgraded, "| 下方回复 | 说明 |") != 1 {
		t.Fatalf("legacy receipt did not upgrade cleanly:\n%s", upgraded)
	}
	legacyBlankHTML := "---\nstatus: \"needs-you\"\n---\n## 摘要\n\n完成。\n\n<details>\n<summary>可用命令</summary>\n\n<table>\n<thead><tr><th>下方回复</th><th>说明</th></tr></thead>\n<tbody>\n<tr><td><code>close</code></td><td>归档关闭</td></tr>\n</tbody>\n</table>\n\n</details>\n\n## 回复\n"
	upgradedHTML := sessionReceipt(legacyBlankHTML, task, cfg, workspace.Meta{Engine: "agy", Model: "gemini-4-neon"})
	if strings.Contains(upgradedHTML, "<details>") || strings.Contains(upgradedHTML, "<table>") || strings.Count(upgradedHTML, "| 下方回复 | 说明 |") != 1 {
		t.Fatalf("legacy blank-line HTML receipt did not upgrade cleanly:\n%s", upgradedHTML)
	}
	legacyContiguousHTML := "---\nstatus: \"needs-you\"\n---\n## 摘要\n\n完成。\n\n<details>\n<summary>可用命令</summary>\n<table>\n<thead><tr><th>顶部 <code>command</code></th><th>说明</th></tr></thead>\n<tbody>\n<tr><td><code>goal</code></td><td>彻底完成目标，适合复杂或长跑任务</td></tr>\n</tbody>\n</table>\n<table>\n<thead><tr><th>下方回复</th><th>说明</th></tr></thead>\n<tbody>\n<tr><td><code>close</code></td><td>关闭并归档</td></tr>\n</tbody>\n</table>\n</details>\n\n## 回复\n"
	upgradedContiguous := sessionReceipt(legacyContiguousHTML, task, cfg, workspace.Meta{Engine: "agy", Model: "gemini-4-neon"})
	if strings.Contains(upgradedContiguous, "<details>") || strings.Contains(upgradedContiguous, "<table>") || strings.Count(upgradedContiguous, "| 下方回复 | 说明 |") != 1 {
		t.Fatalf("legacy contiguous HTML receipt did not upgrade cleanly:\n%s", upgradedContiguous)
	}
	legacyKeepTable := "---\nstatus: \"needs-you\"\n---\n## 摘要\n\n完成。\n\n| 下方回复 | 说明 |\n|---|---|\n| `later` | 移入暂缓区 |\n| `keep` | 提炼留存为触发记忆 |\n| `close` | 关闭并归档 |\n\n## 回复\n"
	upgradedKeep := sessionReceipt(legacyKeepTable, task, cfg, workspace.Meta{Engine: "agy", Model: "gemini-4-neon"})
	if strings.Contains(upgradedKeep, "| `keep` |") || !strings.Contains(upgradedKeep, "| `idea` |") || !strings.Contains(upgradedKeep, "| `pin` |") || strings.Count(upgradedKeep, "| 下方回复 | 说明 |") != 1 {
		t.Fatalf("legacy keep Markdown table did not upgrade cleanly:\n%s", upgradedKeep)
	}
}

func TestComposeFormIntakeAndCommandNormalization(t *testing.T) {
	fm := map[string]string{"project": "auto", "command": "goal"}
	raw := "\n<!-- comment -->\n\n## 可用命令\n\n| 命令（填入顶部 `command:`，可留空） | 说明 |\n|---|---|\n| `/goal` | 彻底完成目标 |\n\n## 任务\n\n完成模块重构\n"
	body, titleSource := extractIntakeBody(fm, raw, true)
	if body != "/goal 完成模块重构" {
		t.Fatalf("extractIntakeBody body = %q, want %q", body, "/goal 完成模块重构")
	}
	if titleSource != "完成模块重构" {
		t.Fatalf("extractIntakeBody titleSource = %q, want %q", titleSource, "完成模块重构")
	}
	if _, stillHas := fm["command"]; stillHas {
		t.Fatalf("expected command key removed from request frontmatter")
	}

	emptyFM := map[string]string{"project": "auto", "command": ""}
	empty := "\n<!-- comment -->\n\n## 可用命令\n\n| 命令（填入顶部 `command:`，可留空） | 说明 |\n|---|---|\n| `/goal` | 彻底完成目标 |\n\n## 任务\n\n> 2026-12-21 09:00 已收到 [old](.inbox/tasks/old/receipt.md)\n"
	if !isEmptyComposeBody(emptyFM, empty) {
		t.Fatalf("expected empty compose form with accepted notice to be treated as empty")
	}
	if b, _ := extractIntakeBody(emptyFM, empty, true); strings.TrimSpace(b) != "" {
		t.Fatalf("empty compose form should produce empty intake body, got %q", b)
	}
}

func TestPreserveReceiptDraftHandlesFrontmatterCommand(t *testing.T) {
	current := "---\ncommand: \"goal\"\nstatus: \"running\"\n---\n## 摘要\n\n执行中。\n\n## 回复\n\n补跑回归\n"
	next := "---\ncommand: \"\"\nstatus: \"needs-you\"\n---\n## 摘要\n\n已完成。\n\n## 回复\n\n"

	preserved := preserveReceiptDraft(current, next, "", "zh")
	fm, _ := workspace.ReadDocument(preserved)
	if fm["command"] != "goal" || !strings.Contains(preserved, "补跑回归") {
		t.Fatalf("expected unconsumed frontmatter command and reply preserved, got:\n%s", preserved)
	}

	cleared := preserveReceiptDraft(current, next, "/goal 补跑回归", "zh")
	fmCleared, _ := workspace.ReadDocument(cleared)
	if fmCleared["command"] != "" || strings.Contains(cleared, "补跑回归") {
		t.Fatalf("expected consumed frontmatter command cleared, got:\n%s", cleared)
	}
}
