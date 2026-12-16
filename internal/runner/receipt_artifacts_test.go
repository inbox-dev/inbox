package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestMergePreviousReceiptArtifactsCarriesDedupsAndPrunes(t *testing.T) {
	wsRoot := t.TempDir()
	taskDir := filepath.Join(wsRoot, ".inbox", "tasks", "task-1")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(wsRoot, "projects", "demo", "artifacts"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(taskDir, "scratch"), 0o700); err != nil {
		t.Fatal(err)
	}

	liveLog := filepath.Join(wsRoot, "projects", "demo", "artifacts", "history-push.md")
	liveReport := filepath.Join(wsRoot, "projects", "demo", "artifacts", "incident-report.md")
	scratchNote := filepath.Join(taskDir, "scratch", "temp-notes.md")
	if err := os.WriteFile(liveLog, []byte("ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(liveReport, []byte("# report\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(scratchNote, []byte("temp\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	prev := `---
status: review
---
## 摘要

上一轮已完成。

## 产物

- 实时日志：[history-push.md](/projects/demo/artifacts/history-push.md)（已至 92.5%）
- 事故报告初稿：[incident-report.md](/projects/demo/artifacts/incident-report.md)
- 临时草稿：[temp-notes.md](/.inbox/tasks/task-1/scratch/temp-notes.md)
- 已删临时文件：[deleted.md](/projects/demo/artifacts/deleted.md)
- 早期 MR：[!50 feat: stateless import](https://gitlab.example.com/repo/-/merge_requests/50)
- 无新增文件。

## 回复
`
	if err := os.WriteFile(filepath.Join(taskDir, ".run", "prev-receipt.md"), []byte(prev), 0o600); err != nil {
		t.Fatal(err)
	}

	curBody := `## 摘要

本轮提交了修复 MR。

## 产物

- 修复 MR：[!57 fix: retry disconnects](https://gitlab.example.com/repo/-/merge_requests/57)
- 实时灌库日志：[history-push.md](/projects/demo/artifacts/history-push.md)（已至 93.3%）
`
	merged := mergePreviousReceiptArtifacts(curBody, taskDir, wsRoot, "zh")

	if !strings.Contains(merged, "merge_requests/57") {
		t.Fatalf("missing current MR !57:\n%s", merged)
	}
	if !strings.Contains(merged, "93.3%") || strings.Contains(merged, "92.5%") {
		t.Fatalf("expected updated history-push.md entry only:\n%s", merged)
	}
	if !strings.Contains(merged, "incident-report.md") {
		t.Fatalf("expected live incident-report.md to be carried forward:\n%s", merged)
	}
	if !strings.Contains(merged, "merge_requests/50") {
		t.Fatalf("expected external MR !50 to be carried forward:\n%s", merged)
	}
	if strings.Contains(merged, "temp-notes.md") {
		t.Fatalf("expected scratch file to be pruned on carry-forward:\n%s", merged)
	}
	if strings.Contains(merged, "deleted.md") {
		t.Fatalf("expected deleted local file to be pruned:\n%s", merged)
	}
	if strings.Contains(merged, "无新增文件") {
		t.Fatalf("expected non-linked prose bullet not to be carried forward:\n%s", merged)
	}
	if strings.Index(merged, "merge_requests/57") > strings.Index(merged, "incident-report.md") {
		t.Fatalf("expected current round artifacts before carried-over items:\n%s", merged)
	}
}

func TestMergePreviousReceiptArtifactsCreatesSectionWhenOmitted(t *testing.T) {
	wsRoot := t.TempDir()
	taskDir := filepath.Join(wsRoot, ".inbox", "tasks", "task-2")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0o700); err != nil {
		t.Fatal(err)
	}
	prev := `---
status: review
---
## Summary

Round 1 done.

## Artifacts

- Fix MR: [!57](https://gitlab.example.com/repo/-/merge_requests/57)

## Reply
`
	if err := os.WriteFile(filepath.Join(taskDir, ".run", "prev-receipt.md"), []byte(prev), 0o600); err != nil {
		t.Fatal(err)
	}

	curBody := "## Summary\n\nShort follow-up with no new files.\n"
	merged := mergePreviousReceiptArtifacts(curBody, taskDir, wsRoot, "en")

	if !strings.Contains(merged, "## Artifacts\n\n- Fix MR: [!57](https://gitlab.example.com/repo/-/merge_requests/57)") {
		t.Fatalf("expected Artifacts section to be appended:\n%s", merged)
	}
}

func TestMergePreviousReceiptArtifactsFoldsAndUnwrapsAcrossRounds(t *testing.T) {
	wsRoot := t.TempDir()
	taskDir := filepath.Join(wsRoot, ".inbox", "tasks", "task-3")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0o700); err != nil {
		t.Fatal(err)
	}

	var prevBullets strings.Builder
	for i := 1; i <= 9; i++ {
		fmt.Fprintf(&prevBullets, "- MR !%d: [MR !%d](https://gitlab.example.com/repo/-/merge_requests/%d)\n", i, i, i)
	}
	prev := "---\nstatus: review\n---\n## 摘要\n\n上一轮。\n\n## 产物\n\n" + prevBullets.String() + "\n## 回复\n"
	if err := os.WriteFile(filepath.Join(taskDir, ".run", "prev-receipt.md"), []byte(prev), 0o600); err != nil {
		t.Fatal(err)
	}

	round2Body := "## 摘要\n\n第 2 轮。\n\n## 产物\n\n- MR !10: [MR !10](https://gitlab.example.com/repo/-/merge_requests/10)\n"
	merged2 := mergePreviousReceiptArtifacts(round2Body, taskDir, wsRoot, "zh")

	if !strings.Contains(merged2, "<details>\n<summary>更早产物（4）</summary>\n\n") {
		t.Fatalf("expected 4 earliest artifacts folded in round 2:\n%s", merged2)
	}
	if strings.Count(merged2, "<details>") != 1 {
		t.Fatalf("expected single details block in round 2:\n%s", merged2)
	}

	// Simulate round 3 where round 2 became prev-receipt.md.
	prev2 := "---\nstatus: review\n---\n" + merged2 + "\n## 回复\n"
	if err := os.WriteFile(filepath.Join(taskDir, ".run", "prev-receipt.md"), []byte(prev2), 0o600); err != nil {
		t.Fatal(err)
	}
	round3Body := "## 摘要\n\n第 3 轮。\n\n## 产物\n\n- MR !11: [MR !11](https://gitlab.example.com/repo/-/merge_requests/11)\n"
	merged3 := mergePreviousReceiptArtifacts(round3Body, taskDir, wsRoot, "zh")

	if !strings.Contains(merged3, "<details>\n<summary>更早产物（5）</summary>\n\n") {
		t.Fatalf("expected 5 earliest artifacts folded in round 3 without double-wrapping:\n%s", merged3)
	}
	if strings.Count(merged3, "<details>") != 1 {
		t.Fatalf("expected single details block in round 3:\n%s", merged3)
	}
	for i := 1; i <= 11; i++ {
		want := fmt.Sprintf("merge_requests/%d)", i)
		if !strings.Contains(merged3, want) {
			t.Fatalf("lost MR !%d across folded rounds:\n%s", i, merged3)
		}
	}
}

func TestAcceptReceiptPreservesPreviousArtifactsEndToEnd(t *testing.T) {
	wsRoot := t.TempDir()
	paths := workspace.New(wsRoot)
	cfg := settings.Config{
		Language:  "zh",
		ViewStyle: "numbered",
	}
	svc := &Service{paths: paths}

	taskDir := paths.Task("preserve-artifacts")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0o700); err != nil {
		t.Fatal(err)
	}
	runningReceipt := workspace.Receipt("running", "zh", "正在执行")
	if err := workspace.WriteReceipt(filepath.Join(taskDir, "receipt.md"), []byte(runningReceipt), 0o644); err != nil {
		t.Fatal(err)
	}
	prev := "---\nstatus: review\n---\n## 摘要\n\n第 1 轮。\n\n## 产物\n\n- 修复 MR：[!50](https://gitlab.example.com/repo/-/merge_requests/50)\n\n## 回复\n"
	if err := os.WriteFile(filepath.Join(taskDir, ".run", "prev-receipt.md"), []byte(prev), 0o600); err != nil {
		t.Fatal(err)
	}

	draftPath := filepath.Join(taskDir, ".run", "next-receipt.md")
	next := []byte("---\nstatus: review\n---\n## 摘要\n\n第 2 轮完成。\n\n## 产物\n\n- 修复 MR：[!57](https://gitlab.example.com/repo/-/merge_requests/57)\n\n## 回复\n")
	if err := os.WriteFile(draftPath, next, 0o600); err != nil {
		t.Fatal(err)
	}

	meta := workspace.Meta{Engine: "agy", Round: 2}
	if !svc.acceptReceipt(taskDir, cfg, meta, draftPath, next, "agy") {
		t.Fatal("acceptReceipt returned false")
	}
	published, err := os.ReadFile(filepath.Join(taskDir, "receipt.md"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(published)
	if !strings.Contains(got, "merge_requests/57") || !strings.Contains(got, "merge_requests/50") {
		t.Fatalf("expected both MR !57 and carried MR !50 in published receipt:\n%s", got)
	}
}

func TestMergePreviousReceiptArtifactsSkipsExternalRepoSourceFiles(t *testing.T) {
	wsRoot := t.TempDir()
	repoRoot := t.TempDir()
	taskDir := filepath.Join(wsRoot, ".inbox", "tasks", "task-4")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(taskDir, "scratch"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repoRoot, "internal", "runner"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repoRoot, "docs"), 0o700); err != nil {
		t.Fatal(err)
	}

	goFile := filepath.Join(repoRoot, "internal", "runner", "handoff.go")
	docFile := filepath.Join(repoRoot, "docs", "architecture.md")
	scratchScript := filepath.Join(taskDir, "scratch", "helper.py")
	for _, p := range []string{goFile, docFile, scratchScript} {
		if err := os.WriteFile(p, []byte("ok\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	prev := fmt.Sprintf(`---
status: review
---
## 摘要

上一轮。

## 产物

- 源码：[handoff.go](file://%s)
- 同事文档：[architecture.md](file://%s)
- 任务脚本：[helper.py](/.inbox/tasks/task-4/scratch/helper.py)
- 外部 MR：[!57](https://gitlab.example.com/repo/-/merge_requests/57)

## 回复
`, goFile, docFile)
	if err := os.WriteFile(filepath.Join(taskDir, ".run", "prev-receipt.md"), []byte(prev), 0o600); err != nil {
		t.Fatal(err)
	}

	merged := mergePreviousReceiptArtifacts("## 摘要\n\n本轮完成。\n", taskDir, wsRoot, "zh")
	for _, unwanted := range []string{"handoff.go", "helper.py"} {
		if strings.Contains(merged, unwanted) {
			t.Fatalf("expected non-deliverable %q to be excluded from carried artifacts:\n%s", unwanted, merged)
		}
	}
	for _, want := range []string{"architecture.md", "merge_requests/57"} {
		if !strings.Contains(merged, want) {
			t.Fatalf("expected %q to be carried forward:\n%s", want, merged)
		}
	}
}

func TestSingleRoundArtifactsSortNewestFirstAndFoldBeyondSix(t *testing.T) {
	wsRoot := t.TempDir()
	taskDir := filepath.Join(wsRoot, ".inbox", "tasks", "task-single-round")
	artDir := filepath.Join(wsRoot, "projects", "demo", "artifacts")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(artDir, 0o700); err != nil {
		t.Fatal(err)
	}

	baseTime := time.Now().Add(-10 * time.Minute)
	var bullets strings.Builder
	for i := 1; i <= 8; i++ {
		name := fmt.Sprintf("report-%d.md", i)
		p := filepath.Join(artDir, name)
		if err := os.WriteFile(p, []byte("ok\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		mt := baseTime.Add(time.Duration(i) * time.Minute)
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&bullets, "- [%s](/projects/demo/artifacts/%s)\n", name, name)
	}

	body := "## 摘要\n\n本轮产出 8 份报告。\n\n## 产物\n\n" + bullets.String()
	merged := mergePreviousReceiptArtifacts(body, taskDir, wsRoot, "zh")

	if !strings.Contains(merged, "<details>\n<summary>更早产物（2）</summary>\n\n") {
		t.Fatalf("expected 2 oldest artifacts folded:\n%s", merged)
	}
	detailsIdx := strings.Index(merged, "<details>")
	if detailsIdx < 0 {
		t.Fatalf("missing <details> block:\n%s", merged)
	}
	visiblePart := merged[:detailsIdx]
	foldedPart := merged[detailsIdx:]

	// Visible part should be report-8 down to report-3 in newest-to-oldest order.
	prevIdx := -1
	for i := 8; i >= 3; i-- {
		needle := fmt.Sprintf("report-%d.md", i)
		idx := strings.Index(visiblePart, needle)
		if idx < 0 {
			t.Fatalf("expected %s in visible part:\n%s", needle, visiblePart)
		}
		if idx < prevIdx {
			t.Fatalf("expected %s after newer report in visible part:\n%s", needle, visiblePart)
		}
		prevIdx = idx
	}
	// Folded part should contain report-2 then report-1.
	idx2 := strings.Index(foldedPart, "report-2.md")
	idx1 := strings.Index(foldedPart, "report-1.md")
	if idx2 < 0 || idx1 < 0 || idx2 > idx1 {
		t.Fatalf("expected report-2.md before report-1.md in folded part:\n%s", foldedPart)
	}
}
