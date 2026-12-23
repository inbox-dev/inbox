package workspace

import (
	"strings"
	"testing"
)

func TestSplitAnswerPartsAndCombine(t *testing.T) {
	doc := "## 摘要\n\n完成。\n\n## 可用命令\n\n| 命令（填入 `## 命令` 或 `## 回复` 并保存） | 说明 |\n|---|---|\n| `/goal` | 彻底完成目标 |\n\n## 命令\n\ngoal\n\n## 回复\n\n把重构收尾\n"
	head, cmd, reply := SplitAnswerParts(doc)
	if strings.Contains(head, "\n## 命令\n") || strings.Contains(head, "\n## 回复\n") {
		t.Fatalf("head should stop before ## 命令:\n%s", head)
	}
	if cmd != "goal" || reply != "把重构收尾" {
		t.Fatalf("SplitAnswerParts = (%q, %q), want (goal, 把重构收尾)", cmd, reply)
	}
	_, combined := SplitAnswer(doc)
	if combined != "/goal 把重构收尾" {
		t.Fatalf("SplitAnswer combined = %q, want %q", combined, "/goal 把重构收尾")
	}

	// Command-only reply (e.g. close / compact) with empty ## 回复.
	cmdOnly := "## Summary\n\nDone.\n\n## Command\n\nclose\n\n## Reply\n\n"
	if _, ans := SplitAnswer(cmdOnly); ans != "close" {
		t.Fatalf("command-only answer = %q, want close", ans)
	}
	compactOnly := "## Summary\n\nDone.\n\n## Command\n\ncompact\n\n## Reply\n\n"
	if _, ans := SplitAnswer(compactOnly); ans != "/compact" {
		t.Fatalf("compact-only answer = %q, want /compact", ans)
	}

	// Frontmatter command combines with ## 回复 and works command-only.
	fmDoc := "---\ncommand: \"goal\"\nstatus: \"needs-you\"\n---\n## 摘要\n\n完成。\n\n## 回复\n\n把重构收尾\n"
	if _, ans := SplitAnswer(fmDoc); ans != "/goal 把重构收尾" {
		t.Fatalf("frontmatter command answer = %q, want /goal 把重构收尾", ans)
	}
	fmOnly := "---\ncommand: \"close\"\nstatus: \"needs-you\"\n---\n## 摘要\n\n完成。\n\n## 回复\n\n"
	if _, ans := SplitAnswer(fmOnly); ans != "close" {
		t.Fatalf("frontmatter command-only answer = %q, want close", ans)
	}

	// User-authored ## Command earlier in the receipt (separated by another ## heading)
	// must NOT be treated as the editable command section.
	userHeading := "## Summary\n\n## Command\n\nrun make test\n\n## Notes\n\nDetails.\n\n## Reply\n\nlgtm\n"
	head, cmd, reply = SplitAnswerParts(userHeading)
	if !strings.Contains(head, "run make test") || cmd != "" || reply != "lgtm" {
		t.Fatalf("user-authored ## Command misparsed: head=%q cmd=%q reply=%q", head, cmd, reply)
	}
}

func TestParseComposeForm(t *testing.T) {
	emptyForm := "\n## 可用命令\n\n| 命令（填入 `## 命令`，可留空） | 说明 |\n|---|---|\n| `/goal` | 彻底完成目标 |\n\n## 命令\n\n## 任务\n"
	cmd, tsk, isForm := ParseComposeForm(emptyForm)
	if !isForm || cmd != "" || tsk != "" {
		t.Fatalf("empty form = (%q, %q, %v), want empty form", cmd, tsk, isForm)
	}

	filled := emptyForm + "\n修复测试并跑通\n"
	filled = strings.Replace(filled, "## 命令\n\n", "## 命令\n\ngoal\n\n", 1)
	cmd, tsk, isForm = ParseComposeForm(filled)
	if !isForm || cmd != "goal" || tsk != "修复测试并跑通" {
		t.Fatalf("filled form = (%q, %q, %v)", cmd, tsk, isForm)
	}
	if got := CombineComposeCommandAndTask(cmd, tsk); got != "/goal 修复测试并跑通" {
		t.Fatalf("CombineComposeCommandAndTask = %q", got)
	}

	// Plain legacy body without form headings stays backward-compatible.
	plainCmd, plainTask, plainForm := ParseComposeForm("/goal legacy prompt\n")
	if plainForm || plainCmd != "" || plainTask != "/goal legacy prompt" {
		t.Fatalf("plain compose = (%q, %q, %v)", plainCmd, plainTask, plainForm)
	}

	// Standalone generated Markdown command table (including aligned/padded columns)
	// is stripped cleanly while user-authored tables survive untouched.
	paddedTableForm := "\n| 顶部 `command` | 说明                             |\n| -------------- | -------------------------------- |\n| `goal`         | 彻底完成目标，适合复杂或长跑任务 |\n| `swarm`        | 多代理并行协作                   |\n| `plan`         | 先出方案，确认后再动手           |\n\n## 任务\n"
	cmd, tsk, isForm = ParseComposeForm(paddedTableForm)
	if !isForm || cmd != "" || tsk != "" {
		t.Fatalf("padded table form = (%q, %q, %v), want empty form", cmd, tsk, isForm)
	}
	withUserTable := paddedTableForm + "\n| Reply | Action |\n|---|---|\n| `yes` | Keep this user table |\n"
	cmd, tsk, isForm = ParseComposeForm(withUserTable)
	if !isForm || cmd != "" || !strings.Contains(tsk, "Keep this user table") {
		t.Fatalf("user table inside compose task was damaged: (%q, %q, %v)", cmd, tsk, isForm)
	}
}
