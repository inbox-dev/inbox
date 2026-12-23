package workspace

import (
	"strings"
	"testing"
)

func TestStripAndHasSessionSection(t *testing.T) {
	t.Run("strips marker-free zh generated session while keeping user section", func(t *testing.T) {
		doc := "## 结论\n\n已完成。\n\n## 会话\n\n这是用户自己写的会话说明。\n\n## 会话\n\n- 执行器 / 模型: `agy` · `gemini-4-neon`\n\n运行进度: [progress.log](.run/progress.log) · 对话记录: [chat.md](.run/chat.md)\n"
		if !HasSessionSection(doc) {
			t.Fatalf("expected HasSessionSection=true")
		}
		got := StripSessionSection(doc)
		if !strings.Contains(got, "这是用户自己写的会话说明。") {
			t.Fatalf("user-authored section was stripped:\n%s", got)
		}
		if strings.Contains(got, "执行器 / 模型") || strings.Contains(got, "[progress.log]") {
			t.Fatalf("generated session section remained:\n%s", got)
		}
	})

	t.Run("strips marker-free en generated session before reply", func(t *testing.T) {
		doc := "## Conclusion\n\nAll good.\n\n## Session\n\n- Agent / Model: `codex` · `gpt-5`\n\nProgress: [progress.log](.run/progress.log) · Conversation: [chat.md](.run/chat.md)\n\n## Your reply\n\nThanks\n"
		if !HasSessionSection(doc) {
			t.Fatalf("expected HasSessionSection=true")
		}
		got := StripSessionSection(doc)
		if strings.Contains(got, "Agent / Model") {
			t.Fatalf("generated en session remained:\n%s", got)
		}
		if !strings.Contains(got, "## Your reply\n\nThanks") {
			t.Fatalf("reply section after session was damaged:\n%s", got)
		}
	})

	t.Run("strips legacy HTML comment session markers", func(t *testing.T) {
		doc := "## 结论\n\nOK\n\n<!-- inbox-session:start -->\n## 会话\nOLD\n<!-- inbox-session:end -->\n"
		if !HasSessionSection(doc) {
			t.Fatalf("expected HasSessionSection=true for legacy markers")
		}
		got := StripSessionSection(doc)
		if strings.Contains(got, "inbox-session") || strings.Contains(got, "OLD") {
			t.Fatalf("legacy session block remained:\n%s", got)
		}
	})

	t.Run("preserves fenced code examples", func(t *testing.T) {
		doc := "## 结论\n\n```md\n## 会话\n\n- 执行器 / 模型: `agy` · `demo`\n```\n"
		if HasSessionSection(doc) {
			t.Fatalf("fenced code example should not be detected as generated session")
		}
		if got := StripSessionSection(doc); got != doc {
			t.Fatalf("fenced code example was modified:\ngot:\n%s\nwant:\n%s", got, doc)
		}
	})

	t.Run("does not match plain user session section", func(t *testing.T) {
		doc := "## Summary\n\nDone\n\n## Session\n\nNotes about our design session.\n"
		if HasSessionSection(doc) {
			t.Fatalf("user-authored Session heading should not be treated as generated")
		}
		if got := StripSessionSection(doc); got != doc {
			t.Fatalf("user-authored Session section was modified:\n%s", got)
		}
	})

	t.Run("strips standalone generated command tables while keeping user tables and code fences", func(t *testing.T) {
		doc := "## 摘要\n\n正文。\n\n```md\n| 下方回复 | 说明 |\n|---|---|\n| `close` | 关闭并归档 |\n```\n\n| 下方回复 | 说明 |\n|---|---|\n| `custom` | 用户自定义表格 |\n\n| 下方回复 | 说明 |\n|---|---|\n| `later` | 移入暂缓区 |\n| `close` | 关闭并归档 |\n"
		got := StripSessionSection(doc)
		if !strings.Contains(got, "```md\n| 下方回复 | 说明 |\n|---|---|\n| `close` | 关闭并归档 |\n```") {
			t.Fatalf("fenced command table example was stripped:\n%s", got)
		}
		if !strings.Contains(got, "用户自定义表格") {
			t.Fatalf("user-authored table was stripped:\n%s", got)
		}
		if strings.Contains(got, "移入暂缓区") {
			t.Fatalf("standalone generated command table remained:\n%s", got)
		}
	})
}
