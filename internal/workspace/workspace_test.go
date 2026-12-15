package workspace

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDocumentsAndReplies(t *testing.T) {
	text := Document(map[string]string{"status": "needs-you", "project": "C:\\work\\a:b"}, "## 结论\nhello\n\n## 你的答复\n<!-- hint -->\n\n&nbsp;\n继续\n")
	f, body := ReadDocument(text)
	if f["project"] != "C:\\work\\a:b" || !strings.HasPrefix(body, "## 结论") {
		t.Fatal(f, body)
	}
	_, answer := SplitAnswer(text)
	if answer != "继续" {
		t.Fatal(answer)
	}
	_, answer = SplitAnswer(Receipt("review", "en", "done") + "go\n")
	if answer != "go" {
		t.Fatal(answer)
	}
	bad := "---\nnot closed\nhello"
	_, body = ReadDocument(bad)
	if body != bad {
		t.Fatal("lost user text")
	}
	_, answer = SplitAnswer("```md\n## Your reply\nexample\n```\n## Your reply\nactual")
	if answer != "actual" {
		t.Fatal(answer)
	}
	// Windows CRLF line endings must keep exact head/answer boundaries without byte drift.
	crlf := "---\r\nstatus: needs-you\r\n---\r\n## Conclusion\r\nLine 1\r\nLine 2\r\n\r\n## Your reply\r\nproceed now\r\n"
	head, answer := SplitAnswer(crlf)
	wantHead := "---\r\nstatus: needs-you\r\n---\r\n## Conclusion\r\nLine 1\r\nLine 2\r\n\r\n"
	if head != wantHead || answer != "proceed now" {
		t.Fatalf("CRLF SplitAnswer mismatch:\nhead=%q\nwant=%q\nanswer=%q", head, wantHead, answer)
	}
	crlfNoReply := "---\r\nstatus: needs-you\r\n---\r\n## Conclusion\r\nNo reply section\r\n"
	if h, a := SplitAnswer(crlfNoReply); h != crlfNoReply || a != "" {
		t.Fatalf("CRLF without reply heading altered text: h=%q a=%q", h, a)
	}
	// Lines exceeding bufio.Scanner's 64 KiB token limit must still split cleanly.
	longLine := strings.Repeat("x", 80*1024)
	if h, a := SplitAnswer("## Conclusion\n" + longLine + "\n\n## Your reply\nok\n"); !strings.Contains(h, longLine) || a != "ok" {
		t.Fatalf("long line SplitAnswer failed: len(h)=%d a=%q", len(h), a)
	}
}
func TestStablePathsAndWrites(t *testing.T) {
	p := New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	id := NewID("Write a report!")
	if !SafeID(id) || SafeID("../oops") || SafeID("con") {
		t.Fatal(id)
	}
	file := filepath.Join(p.Task(id), "receipt.md")
	if err := AtomicWrite(file, []byte(Receipt("review", "zh", "完成")), 0600); err != nil {
		t.Fatal(err)
	}
	if err := WriteMeta(p.Task(id), Meta{Engine: "codex", SessionID: "one"}); err != nil {
		t.Fatal(err)
	}
	tasks, err := List(p)
	if err != nil || len(tasks) != 1 || tasks[0].Meta.SessionID != "one" {
		t.Fatal(tasks, err)
	}
	before, _ := os.ReadFile(file)
	if err := AtomicWrite(file, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(file)
	if string(before) == string(after) {
		t.Fatal("not replaced")
	}
	if got := FileLink(filepath.Join(p.Root, "a (1).md")); !strings.Contains(got, "%28") || !strings.Contains(got, "file:///") {
		t.Fatal(got)
	}
	if got := FileLink(filepath.Join(p.Root, "a (1).md"), p.Root); !strings.Contains(got, "a%20%281%29.md") || strings.Contains(got, "file://") {
		t.Fatal(got)
	}
	if got := FileLink(filepath.Join(t.TempDir(), "outside.md"), p.Root); !strings.Contains(got, "file:///") {
		t.Fatal(got)
	}
}

func TestReplyMailboxAndBrokenTaskIsolation(t *testing.T) {
	p := New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	receipt := Receipt("needs-you", "en", "Original result")
	if err := AtomicWrite(filepath.Join(p.Task("healthy"), "receipt.md"), []byte(receipt), 0600); err != nil {
		t.Fatal(err)
	}
	if err := QueueReply(p.Task("healthy"), "Continue"); err != nil {
		t.Fatal(err)
	}
	if err := QueueReply(p.Task("healthy"), "Continue"); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(p.Task("healthy"), ".run", "reply-inbox"))
	if err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
	current, _ := os.ReadFile(filepath.Join(p.Task("healthy"), "receipt.md"))
	if string(current) != receipt {
		t.Fatal("queue overwrote receipt")
	}
	if err := os.MkdirAll(p.Task("broken"), 0700); err != nil {
		t.Fatal(err)
	}
	tasks, err := List(p)
	if err != nil || len(tasks) != 2 {
		t.Fatal(tasks, err)
	}
	if tasks[0].ID != "broken" || tasks[0].Meta.Fault == "" {
		t.Fatal("broken task not exposed", tasks)
	}
}

func TestSearchMatchesNormalizedGeneralProject(t *testing.T) {
	p := New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWrite(filepath.Join(p.Task("unassigned"), "request.md"), []byte("Find unique needle keyword\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWrite(filepath.Join(p.Task("unassigned"), "receipt.md"), []byte(Receipt("review", "en", "Needle handled")), 0600); err != nil {
		t.Fatal(err)
	}
	if err := WriteMeta(p.Task("unassigned"), Meta{Title: "unassigned"}); err != nil {
		t.Fatal(err)
	}
	matches, err := Search(p, "needle", DefaultProjectDir)
	if err != nil || len(matches) != 1 || matches[0].ID != "unassigned" {
		t.Fatalf("expected Search to match _general project, got %+v err=%v", matches, err)
	}
}

func TestReceiptTimestampFormatAndParsing(t *testing.T) {
	receipt := Receipt("running", "zh", "正在执行")
	fm, _ := ReadDocument(receipt)
	updated := fm["updated"]
	if updated == "" {
		t.Fatal("expected updated frontmatter field")
	}
	if strings.ContainsAny(updated, "T+Z") {
		t.Fatalf("receipt updated must not use RFC3339 T/+offset/Z format: %q", updated)
	}
	if _, err := time.ParseInLocation(TimestampLayout, updated, time.Local); err != nil {
		t.Fatalf("receipt updated %q does not match %q: %v", updated, TimestampLayout, err)
	}

	base := time.Date(2026, 11, 26, 16, 57, 3, 0, time.Local)
	later := base.Add(8 * time.Minute)
	isoOlder := base.Format(time.RFC3339)
	plainNewer := FormatTimestamp(later)
	if plainNewer != "2026-11-26 17:05:03" {
		t.Fatalf("unexpected FormatTimestamp output: %q", plainNewer)
	}

	for _, sample := range []string{
		plainNewer,
		"2026-11-26 16:57",
		isoOlder,
		base.UTC().Format(time.RFC3339Nano),
	} {
		if got, ok := ParseTimestamp(sample); !ok || got.IsZero() {
			t.Fatalf("ParseTimestamp failed for %q", sample)
		}
	}
	if _, ok := ParseTimestamp(""); ok {
		t.Fatal("empty timestamp should not parse")
	}
	if _, ok := ParseTimestamp("not-a-date"); ok {
		t.Fatal("invalid timestamp should not parse")
	}

	// Same-day mixed format comparison must order chronologically instead of lexicographically ('T' > ' ').
	if cmp := CompareTimestamps(plainNewer, isoOlder); cmp <= 0 {
		t.Fatalf("expected %q > %q, got cmp=%d", plainNewer, isoOlder, cmp)
	}
	if cmp := CompareTimestamps(isoOlder, plainNewer); cmp >= 0 {
		t.Fatalf("expected %q < %q, got cmp=%d", isoOlder, plainNewer, cmp)
	}
	if cmp := CompareTimestamps(plainNewer, ""); cmp <= 0 {
		t.Fatalf("expected valid timestamp > empty string, got cmp=%d", cmp)
	}
}

func TestRecordSubtaskConcurrentAppendAndSelfParentGuard(t *testing.T) {
	p := New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	parentDir := p.Task("parent-concurrent")
	if err := os.MkdirAll(filepath.Join(parentDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := RecordSubtask(parentDir, "parent-concurrent"); err == nil {
		t.Fatal("expected self-parent RecordSubtask to fail")
	}

	const workers = 20
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		childID := "child-" + strconv.Itoa(i)
		go func() {
			defer wg.Done()
			if err := RecordSubtask(parentDir, childID); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent RecordSubtask error: %v", err)
	}
	refs, err := ReadSubtasks(parentDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != workers {
		t.Fatalf("expected %d recorded subtasks after concurrent appends, got %d", workers, len(refs))
	}
}

func TestMarkSubtasksCollectedPreservesOrderAndDeduplicates(t *testing.T) {
	p := New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	parentDir := p.Task("parent-collect")
	if err := os.MkdirAll(filepath.Join(parentDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"sub-a", "sub-b", "sub-c"} {
		if err := RecordSubtask(parentDir, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := MarkSubtasksCollected(parentDir, []string{"sub-b", "sub-a", "sub-b", "parent-collect", "../bad"}); err != nil {
		t.Fatal(err)
	}
	// Repeating collection is a no-op.
	if err := MarkSubtasksCollected(parentDir, []string{"sub-a"}); err != nil {
		t.Fatal(err)
	}
	refs, err := ReadSubtasks(parentDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 3 || refs[0].ID != "sub-a" || refs[1].ID != "sub-b" || refs[2].ID != "sub-c" {
		t.Fatalf("order or deduplication broken: %+v", refs)
	}
	if refs[0].CreatedAt == "" || refs[0].CollectedAt == "" || refs[1].CollectedAt == "" || refs[2].CollectedAt != "" {
		t.Fatalf("unexpected collected timestamps: %+v", refs)
	}
}
