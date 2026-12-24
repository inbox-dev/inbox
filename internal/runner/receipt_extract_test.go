package runner

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestNormalizeReceiptLinks(t *testing.T) {
	ws := t.TempDir()
	extDir := t.TempDir()
	taskDir := filepath.Join(ws, ".inbox", "tasks", "demo-task")
	wsReport := filepath.Join(ws, "projects", "alpha", "artifacts", "my report (1).md")
	scratchNote := filepath.Join(taskDir, "scratch", "trace.md")
	extDoc := filepath.Join(extDir, "docs", "spec (v2).md")
	for _, f := range []string{wsReport, scratchNote, extDoc} {
		if err := os.MkdirAll(filepath.Dir(f), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("ok\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	input := strings.Join([]string{
		"Workspace file URI: [report](file://" + filepath.ToSlash(wsReport) + ")",
		"Relative link: [rel](../../../projects/alpha/artifacts/my%20report%20%281%29.md)",
		"Task scratch: [trace](scratch/trace.md)",
		"External doc: [spec](file://" + filepath.ToSlash(extDoc) + "#L10-L20)",
		"Web link: [MR](https://example.com/org/repo/-/merge_requests/42)",
		"Inline code untouched: `[keep](file://" + filepath.ToSlash(wsReport) + ")`",
		"```md",
		"[fenced](file://" + filepath.ToSlash(wsReport) + ")",
		"```",
	}, "\n")

	got := normalizeReceiptLinks(input, taskDir, ws, extDir, "editor://file")
	wantLines := []string{
		"Workspace file URI: [report](/projects/alpha/artifacts/my%20report%20%281%29.md)",
		"Relative link: [rel](/projects/alpha/artifacts/my%20report%20%281%29.md)",
		"Task scratch: [trace](/.inbox/tasks/demo-task/scratch/trace.md)",
		"External doc: [spec](editor://file/" + strings.TrimPrefix(encodeMarkdownLinkPath(filepath.ToSlash(extDoc)), "/") + "#L10-L20)",
		"Web link: [MR](https://example.com/org/repo/-/merge_requests/42)",
		"Inline code untouched: `[keep](file://" + filepath.ToSlash(wsReport) + ")`",
		"[fenced](file://" + filepath.ToSlash(wsReport) + ")",
	}
	for _, want := range wantLines {
		if !strings.Contains(got, want) {
			t.Fatalf("missing normalized line %q in:\n%s", want, got)
		}
	}

	// Without external_link_prefix, external file:// links remain portable file:// URIs.
	portable := normalizeReceiptLinks("[spec](file://"+filepath.ToSlash(extDoc)+")", taskDir, ws, extDir, "")
	if !strings.Contains(portable, "file://") {
		t.Fatalf("expected external file:// link preserved when external_link_prefix is empty, got: %s", portable)
	}
}

func TestBuildReceiptFromFinalReplyExtractsDeliverablesAndSanitizes(t *testing.T) {
	ws := t.TempDir()
	extDir := t.TempDir()
	taskDir := filepath.Join(ws, ".inbox", "tasks", "task-1")
	scratchFile := filepath.Join(taskDir, "scratch", "trace.md")
	linkedShellArtifact := filepath.Join(ws, "projects", "alpha", "artifacts", "new-spec.md")
	concurrentArtifact := filepath.Join(ws, "projects", "alpha", "artifacts", "other-task-output.md")
	knowledgeRef := filepath.Join(ws, "projects", "alpha", "knowledge", "README.md")
	attachFile := filepath.Join(taskDir, "attachments", "input.png")
	extSource := filepath.Join(extDir, "src", "main.go")
	extDoc := filepath.Join(extDir, "docs", "guide.md")

	roundStart := time.Now().Add(-10 * time.Second)
	for _, f := range []string{scratchFile, linkedShellArtifact, concurrentArtifact, knowledgeRef, attachFile, extSource, extDoc} {
		if err := os.MkdirAll(filepath.Dir(f), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("content\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	cfg := settings.Defaults()
	cfg.Language = "zh"
	cfg.ExternalLinkPrefix = "editor://file"
	meta := workspace.Meta{Project: "alpha", RoundStarted: roundStart.Format(time.RFC3339Nano)}

	rawReply := strings.Join([]string{
		"## 摘要",
		"",
		"已排查完成，核心改动见 [PR #99](https://github.com/org/repo/pull/99) 和 [main.go](file://" + filepath.ToSlash(extSource) + "#L12)，产物见 [new-spec.md](file://" + filepath.ToSlash(linkedShellArtifact) + ")。",
		"参考了 [README](file://" + filepath.ToSlash(knowledgeRef) + ") 与输入图 [input](attachments/input.png)。",
		"详细链路见 [trace.md](file://" + filepath.ToSlash(scratchFile) + ")，同事文档见 [guide.md](file://" + filepath.ToSlash(extDoc) + ")，示例 `https://ignored.example.com/code`。",
		"",
		"## 回复",
	}, "\n")

	built := string(buildReceiptFromFinalReply(taskDir, ws, cfg, &meta, rawReply, "review"))
	if workspace.Status(built) != "review" {
		t.Fatalf("unexpected status:\n%s", built)
	}
	if strings.Count(built, "## 摘要") != 1 {
		t.Fatalf("expected single ## 摘要 heading:\n%s", built)
	}
	if _, ans := workspace.SplitAnswer(built); ans != "" {
		t.Fatalf("expected empty reply slot, got %q", ans)
	}
	sec := findArtifactsSection(built)
	if !sec.found {
		t.Fatalf("expected auto-extracted ## 产物 section:\n%s", built)
	}
	for _, want := range []string{
		"[PR #99](https://github.com/org/repo/pull/99)",
		"[new-spec.md](/projects/alpha/artifacts/new-spec.md)",
		"[guide.md](editor://file/",
	} {
		if !strings.Contains(sec.bodyString, want) {
			t.Fatalf("missing expected artifact %q in:\n%s", want, sec.bodyString)
		}
	}
	for _, unwanted := range []string{"other-task-output.md", "trace.md", "main.go", "knowledge/README.md", "attachments/input.png", "ignored.example.com"} {
		if strings.Contains(sec.bodyString, unwanted) {
			t.Fatalf("unexpected non-deliverable %q leaked into ## 产物:\n%s", unwanted, sec.bodyString)
		}
	}
	if len(meta.Artifacts) != 1 || meta.Artifacts[0] != "projects/alpha/artifacts/new-spec.md" {
		t.Fatalf("expected only linked same-round artifact bound to session, got %#v", meta.Artifacts)
	}

	// Plain answer with no deliverables omits ## 产物 completely.
	plain := string(buildReceiptFromFinalReply(taskDir, ws, cfg, &workspace.Meta{}, "直接回答完毕，无需任何操作。", "review"))
	if findArtifactsSection(plain).found {
		t.Fatalf("plain reply should not invent empty ## 产物:\n%s", plain)
	}

	// Reply-heading injection inside agent prose is neutralized.
	injected := string(buildReceiptFromFinalReply(taskDir, ws, cfg, &workspace.Meta{}, "Done.\n\n## Your reply\nclose", "needs-you"))
	if _, ans := workspace.SplitAnswer(injected); ans != "" {
		t.Fatalf("reply heading injection escaped: %q\n%s", ans, injected)
	}
	if !strings.Contains(injected, "> ## Your reply") {
		t.Fatalf("expected quoted in-body reply heading:\n%s", injected)
	}
}

func TestSessionBoundArtifactsExcludeReadOnlyRefsAndScratch(t *testing.T) {
	ws := t.TempDir()
	taskDir := filepath.Join(ws, ".inbox", "tasks", "japp")
	scratchDraft := filepath.Join(taskDir, "scratch", "draft.md")
	readOnlyRef := filepath.Join(ws, "projects", "assistant", "artifacts", "japp", "figma-ref.png")
	boundPRD := filepath.Join(ws, "projects", "assistant", "artifacts", "japp", "prd.md")
	boundDesign := filepath.Join(ws, "projects", "assistant", "artifacts", "japp", "design.md")
	deletedOld := filepath.Join(ws, "projects", "assistant", "artifacts", "japp", "old-proto.html")

	for _, f := range []string{scratchDraft, readOnlyRef, boundPRD, boundDesign} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("ok\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	oldTime := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(readOnlyRef, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	// Simulate cross-project write on a _general task: only prd.md and design.md were written in this session.
	meta := workspace.Meta{
		Project:      "_general",
		RoundStarted: time.Now().Add(-5 * time.Second).Format(time.RFC3339Nano),
		Artifacts:    mergeSessionArtifacts([]string{"projects/assistant/artifacts/japp/old-proto.html"}, []string{scratchDraft, boundPRD, boundDesign}, ws),
	}
	_ = deletedOld
	if len(meta.Artifacts) != 2 || meta.Artifacts[0] != "projects/assistant/artifacts/japp/design.md" || meta.Artifacts[1] != "projects/assistant/artifacts/japp/prd.md" {
		t.Fatalf("unexpected bound artifacts: %#v", meta.Artifacts)
	}

	cfg := settings.Defaults()
	cfg.Language = "zh"
	rawReply := strings.Join([]string{
		"已完成更新，详见 [PRD 正本](/projects/assistant/artifacts/japp/prd.md)。",
		"参考了旧图 [figma-ref.png](/projects/assistant/artifacts/japp/figma-ref.png) 和草稿 [draft.md](scratch/draft.md)。",
	}, "\n")

	built := string(buildReceiptFromFinalReply(taskDir, ws, cfg, &meta, rawReply, "needs-you"))
	sec := findArtifactsSection(built)
	if !sec.found {
		t.Fatalf("expected ## 产物 section:\n%s", built)
	}
	for _, want := range []string{
		"[PRD 正本](/projects/assistant/artifacts/japp/prd.md)",
		"[design.md](/projects/assistant/artifacts/japp/design.md)",
	} {
		if !strings.Contains(sec.bodyString, want) {
			t.Fatalf("missing bound artifact %q in:\n%s", want, sec.bodyString)
		}
	}
	for _, unwanted := range []string{"figma-ref.png", "draft.md", "old-proto.html"} {
		if strings.Contains(sec.bodyString, unwanted) {
			t.Fatalf("unexpected non-session artifact %q leaked into ## 产物:\n%s", unwanted, sec.bodyString)
		}
	}
}

func TestBuildReceiptIgnoresConcurrentProjectArtifacts(t *testing.T) {
	ws := t.TempDir()
	taskDir := filepath.Join(ws, ".inbox", "tasks", "task-daypass")
	siblingTop := filepath.Join(ws, "projects", "j-ai", "artifacts", "security-plan.md")
	siblingNested := filepath.Join(ws, "projects", "j-ai", "artifacts", "sim-pdf", "01_report.pdf")
	for _, f := range []string{siblingTop, siblingNested} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("from sibling task\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cfg := settings.Defaults()
	cfg.Language = "zh"
	meta := workspace.Meta{
		Project:      "j-ai",
		RoundStarted: time.Now().Add(-10 * time.Second).Format(time.RFC3339Nano),
	}

	rawReply := "已提交修复 MR [!1047](https://gitlab.example.com/org/j-ai/-/merge_requests/1047)。"
	built := string(buildReceiptFromFinalReply(taskDir, ws, cfg, &meta, rawReply, "your-todo"))
	sec := findArtifactsSection(built)
	if !sec.found {
		t.Fatalf("expected ## 产物 section:\n%s", built)
	}
	if !strings.Contains(sec.bodyString, "[!1047](https://gitlab.example.com/org/j-ai/-/merge_requests/1047)") {
		t.Fatalf("missing task MR in ## 产物:\n%s", sec.bodyString)
	}
	for _, unwanted := range []string{"security-plan.md", "01_report.pdf"} {
		if strings.Contains(sec.bodyString, unwanted) {
			t.Fatalf("concurrent sibling artifact %q leaked into ## 产物:\n%s", unwanted, sec.bodyString)
		}
	}
	if len(meta.Artifacts) != 0 {
		t.Fatalf("concurrent sibling artifacts must not be bound to session meta.Artifacts, got %#v", meta.Artifacts)
	}
}

func TestResolveFinalReplyStatusAndClassifierFallback(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	taskDir := p.Task("status-test")
	if err := os.MkdirAll(taskDir, 0755); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()

	if got := resolveFinalReplyStatus(context.Background(), p, cfg, taskDir, "QUIET"); got != "closed" {
		t.Fatalf("QUIET status = %q, want closed", got)
	}
	if got := resolveFinalReplyStatus(context.Background(), p, cfg, taskDir, "---\nstatus: your-todo\n---\nPlease merge PR #1"); got != "your-todo" {
		t.Fatalf("explicit frontmatter status = %q, want your-todo", got)
	}

	prev := statusClassifierOverride
	t.Cleanup(func() { statusClassifierOverride = prev })

	statusClassifierOverride = func(_ context.Context, _ workspace.Paths, _ settings.Config, _, _ string) (string, error) {
		return "review", nil
	}
	if got := resolveFinalReplyStatus(context.Background(), p, cfg, taskDir, "Fixed and verified."); got != "review" {
		t.Fatalf("classifier review status = %q, want review", got)
	}

	statusClassifierOverride = func(_ context.Context, _ workspace.Paths, _ settings.Config, _, _ string) (string, error) {
		return "", errors.New("timeout")
	}
	if got := resolveFinalReplyStatus(context.Background(), p, cfg, taskDir, "Need your choice."); got != "needs-you" {
		t.Fatalf("classifier error fallback = %q, want needs-you", got)
	}

	if got, err := parseStatusClassification([]byte("Sure:\n{\"status\":\"your-todo\"}\n")); err != nil || got != "your-todo" {
		t.Fatalf("parseStatusClassification = %q, %v", got, err)
	}
	if _, err := parseStatusClassification([]byte(`{"status":"running"}`)); err == nil {
		t.Fatal("expected invalid status rejected")
	}

	// Chronological replies.md extracts the latest reply tail rather than stale head.
	longReplies := "## 2026-12-01\n" + strings.Repeat("old-context ", 80) + "\n## 2026-12-14\nLATEST_USER_REPLY\n"
	if err := os.WriteFile(filepath.Join(taskDir, "replies.md"), []byte(longReplies), 0644); err != nil {
		t.Fatal(err)
	}
	if got := latestUserPromptForTask(taskDir); !strings.Contains(got, "LATEST_USER_REPLY") {
		t.Fatalf("latestUserPromptForTask missed tail of replies.md: %q", got)
	}
}

func TestFinalReplyEndToEndWithoutNextReceipt(t *testing.T) {
	const naturalAgentSource = `package main
import("fmt";"io";"os";"path/filepath";"strings")
func main(){
	args := os.Args[1:]
	b, _ := io.ReadAll(os.Stdin)
	prompt := string(b)
	// Classifier invocation uses --ephemeral + -o <outputPath>.
	for i, a := range args {
		if a == "--ephemeral" {
			for j, oa := range args {
				if oa == "-o" && j+1 < len(args) {
					_ = os.WriteFile(args[j+1], []byte("{\"status\":\"review\"}"), 0600)
					return
				}
			}
		}
		_ = i
	}
	taskDir := os.Getenv("INBOX_TASK_DIR")
	if taskDir == "" {
		os.Exit(2)
	}
	scratchPath := filepath.Join(taskDir, "scratch", "findings.md")
	_ = os.WriteFile(scratchPath, []byte("# Findings\nAll green.\n"), 0600)
	reply := "All checks passed for " + strings.TrimSpace(prompt) + ". See [findings](file://" + filepath.ToSlash(scratchPath) + ") and [PR #7](https://github.com/org/repo/pull/7)."
	// Write -o last-message.md if requested, plus stream JSON without next-receipt.md.
	for i, a := range args {
		if a == "-o" && i+1 < len(args) {
			_ = os.WriteFile(args[i+1], []byte(reply), 0600)
		}
	}
	fmt.Println("{\"type\":\"thread.started\",\"thread_id\":\"nat-thread-1\"}")
	fmt.Println("{\"type\":\"turn.started\"}")
	fmt.Printf("{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":%q}}\n", reply)
	fmt.Println("{\"type\":\"turn.completed\",\"usage\":{\"input_tokens\":10,\"output_tokens\":5}}")
}
`
	root := t.TempDir()
	p := workspace.New(filepath.Join(root, "space"))
	t.Cleanup(func() { instance(p).stopAndDrain() })
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "project")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	binary := buildCachedFakeBinary(t, "fake-natural-codex", naturalAgentSource)
	cfg := settings.Defaults()
	cfg.Language = "en"
	cfg.Projects["demo"] = project
	cfg.QuietSeconds = 1
	cfg.Unattended = true
	cfg.Notifications = false
	engine := cfg.Engines["codex"]
	engine.Command = binary
	cfg.Engines["codex"] = engine
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}

	source := filepath.Join(p.Root, "compose.md")
	if err := os.WriteFile(source, []byte("---\nproject: demo\nslug: natural-reply-e2e\n---\nCheck release readiness\n"), 0600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-2 * time.Second)
	_ = os.Chtimes(source, past, past)

	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}

	taskDir := p.Task("natural-reply-e2e")
	receiptBytes, err := os.ReadFile(filepath.Join(taskDir, "receipt.md"))
	if err != nil {
		t.Fatal(err)
	}
	receipt := string(receiptBytes)
	if workspace.Status(receipt) != "review" {
		t.Fatalf("expected classified status review, got:\n%s", receipt)
	}
	if strings.Contains(receipt, "Harness replied:") {
		t.Fatalf("natural final reply should not be wrapped as fallback quote:\n%s", receipt)
	}
	for _, want := range []string{
		"All checks passed for Check release readiness.",
		"[findings](/.inbox/tasks/natural-reply-e2e/scratch/findings.md)",
		"## Artifacts",
		"[PR #7](https://github.com/org/repo/pull/7)",
	} {
		if !strings.Contains(receipt, want) {
			t.Fatalf("receipt missing %q:\n%s", want, receipt)
		}
	}
	if _, ans := workspace.SplitAnswer(receipt); ans != "" {
		t.Fatalf("expected empty reply section, got %q", ans)
	}

	// chat.md records the round once (agent receipt), without duplicate streaming assistant entry.
	chatBytes, err := os.ReadFile(filepath.Join(taskDir, ".run", "chat.md"))
	if err != nil {
		t.Fatal(err)
	}
	chat := string(chatBytes)
	if strings.Contains(chat, "· assistant") {
		t.Fatalf("chat.md should not duplicate streaming assistant entry:\n%s", chat)
	}
	if !strings.Contains(chat, "· agent · review") {
		t.Fatalf("chat.md missing canonical agent receipt entry:\n%s", chat)
	}

	// progress.log still records verbatim assistant text.
	progBytes, err := os.ReadFile(filepath.Join(taskDir, ".run", "progress.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(progBytes), "assistant: All checks passed") {
		t.Fatalf("progress.log missing verbatim assistant entry:\n%s", string(progBytes))
	}
}

func TestStaticInboxProtocolOmitsReceiptTemplateBoilerplate(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Language = "zh"
	proto := staticInboxProtocol(p, cfg)
	for _, unwanted := range []string{"next-receipt.md", "Receipt headings", "## 摘要"} {
		if strings.Contains(proto, unwanted) {
			t.Fatalf("staticInboxProtocol should not inject %q:\n%s", unwanted, proto)
		}
	}
	binding := taskBindingBlock(p.Root, p.Task("demo"), "", "", "zh")
	if strings.Contains(binding, "HANDOFF=") {
		t.Fatalf("taskBindingBlock should not inject HANDOFF=:\n%s", binding)
	}

	// ensureAgyHarnessFiles registers SessionStart + PreToolUse only (no Stop hook).
	binDir := filepath.Join(p.State(), "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "inbox"), []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	ready, err := ensureAgyHarnessFiles(p, cfg)
	if err != nil || !ready {
		t.Fatalf("ensureAgyHarnessFiles ready=%v err=%v", ready, err)
	}
	rawHooks, err := os.ReadFile(filepath.Join(p.Root, ".agents", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	var hooks map[string]map[string]any
	if err := json.Unmarshal(rawHooks, &hooks); err != nil {
		t.Fatal(err)
	}
	protoHooks := hooks["inbox-protocol"]
	if _, hasStop := protoHooks["Stop"]; hasStop {
		t.Fatalf("inbox-protocol should no longer register Stop hook:\n%s", string(rawHooks))
	}
	if _, hasStart := protoHooks["SessionStart"]; !hasStart {
		t.Fatalf("inbox-protocol missing SessionStart hook:\n%s", string(rawHooks))
	}
	if _, hasPre := protoHooks["PreToolUse"]; !hasPre {
		t.Fatalf("inbox-protocol missing PreToolUse hook:\n%s", string(rawHooks))
	}
}

func TestSubtaskAutoArchivesWithoutStatusClassifier(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	taskDir := p.Task("child-auto-archive")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	svc := &Service{paths: p, active: map[string]*process{}}
	draft := filepath.Join(taskDir, ".run", "next-receipt.md")
	state := &eventState{completed: true, final: "Subtask analysis complete."}

	prev := statusClassifierOverride
	t.Cleanup(func() { statusClassifierOverride = prev })
	calls := 0
	statusClassifierOverride = func(_ context.Context, _ workspace.Paths, _ settings.Config, _, _ string) (string, error) {
		calls++
		return "review", nil
	}

	// Round 1 subtask archives directly to closed without invoking the status classifier.
	got := svc.preclassifyFinalReplyStatus(context.Background(), cfg, taskDir, draft, workspace.Meta{Parent: "parent-1", Round: 1}, state, nil, &process{}, engineCaps("agy"))
	if got != "closed" || calls != 0 {
		t.Fatalf("round-1 subtask status = %q (classifier calls=%d), want closed (0 calls)", got, calls)
	}

	// buildReceiptFromFinalReply enforces closed for round-1 subtasks even if frontmatter says review.
	built := string(buildReceiptFromFinalReply(taskDir, p.Root, cfg, &workspace.Meta{Parent: "parent-1", Round: 1}, "---\nstatus: review\n---\nSubtask done.", ""))
	if workspace.Status(built) != "closed" {
		t.Fatalf("subtask receipt status = %q, want closed:\n%s", workspace.Status(built), built)
	}

	// Round 2+ subtask (after an explicit follow-up reply) classifies normally so the human sees the reply.
	gotRound2 := svc.preclassifyFinalReplyStatus(context.Background(), cfg, taskDir, draft, workspace.Meta{Parent: "parent-1", Round: 2}, state, nil, &process{}, engineCaps("agy"))
	if gotRound2 != "review" || calls != 1 {
		t.Fatalf("round-2 subtask status = %q (classifier calls=%d), want review (1 call)", gotRound2, calls)
	}

	// End-to-end natural-reply subtask archives directly without touching action/ or done/ or invoking classifier.
	const subtaskAgentSource = `package main
import("fmt";"io";"os")
func main(){
	args := os.Args[1:]
	_, _ = io.ReadAll(os.Stdin)
	for _, a := range args {
		if a == "--ephemeral" {
			// Status classifier must never be invoked for round-1 subtasks.
			os.Exit(9)
		}
	}
	reply := "Shard analysis finished with 0 regressions."
	for i, a := range args {
		if a == "-o" && i+1 < len(args) {
			_ = os.WriteFile(args[i+1], []byte(reply), 0600)
		}
	}
	fmt.Println("{\"type\":\"thread.started\",\"thread_id\":\"sub-nat-1\"}")
	fmt.Println("{\"type\":\"turn.started\"}")
	fmt.Printf("{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":%q}}\n", reply)
	fmt.Println("{\"type\":\"turn.completed\",\"usage\":{\"input_tokens\":10,\"output_tokens\":5}}")
}
`
	e2eRoot := t.TempDir()
	e2eP := workspace.New(filepath.Join(e2eRoot, "space"))
	t.Cleanup(func() { instance(e2eP).stopAndDrain() })
	if err := e2eP.Ensure(); err != nil {
		t.Fatal(err)
	}
	projDir := filepath.Join(e2eRoot, "proj")
	if err := os.Mkdir(projDir, 0700); err != nil {
		t.Fatal(err)
	}
	bin := buildCachedFakeBinary(t, "fake-natural-subtask-codex", subtaskAgentSource)
	e2eCfg := settings.Defaults()
	e2eCfg.Language = "en"
	e2eCfg.Projects["demo"] = projDir
	e2eCfg.QuietSeconds = 1
	e2eCfg.Unattended = true
	e2eCfg.Notifications = false
	eng := e2eCfg.Engines["codex"]
	eng.Command = bin
	e2eCfg.Engines["codex"] = eng
	if err := settings.Save(e2eP, e2eCfg); err != nil {
		t.Fatal(err)
	}
	parentDir := e2eP.Task("parent-nat")
	if err := os.MkdirAll(filepath.Join(parentDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parentDir, "request.md"), []byte("Parent\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteMeta(parentDir, workspace.Meta{Project: "demo"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(parentDir, "receipt.md"), []byte(workspace.Receipt("running", "en", "Working.")), 0644); err != nil {
		t.Fatal(err)
	}
	doc := workspace.Document(map[string]string{"id": "child-nat", "parent": "parent-nat", "project": "demo"}, "Analyze shard 1\n")
	if err := os.WriteFile(filepath.Join(e2eP.Queue(), "child-nat.md"), []byte(doc), 0600); err != nil {
		t.Fatal(err)
	}
	statusClassifierOverride = nil
	if err := Run(context.Background(), e2eP, true); err != nil {
		t.Fatal(err)
	}
	receiptBytes, err := os.ReadFile(filepath.Join(e2eP.Task("child-nat"), "receipt.md"))
	if err != nil {
		t.Fatal(err)
	}
	if workspace.Status(string(receiptBytes)) != "closed" {
		t.Fatalf("natural-reply subtask status = %q, want closed:\n%s", workspace.Status(string(receiptBytes)), string(receiptBytes))
	}
	for _, view := range []string{"action", "done"} {
		if _, err := os.Stat(filepath.Join(e2eP.Root, view, "child-nat.md")); !os.IsNotExist(err) {
			t.Fatalf("auto-archived subtask leaked into %s/", view)
		}
	}
}
