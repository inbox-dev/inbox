package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestTaskCacheHitAndInvalidationOnWrite(t *testing.T) {
	p := New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	aged := time.Now().Add(-10 * time.Minute)
	const count = 200
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("cached-task-%04d", i)
		dir := p.Task(id)
		runDir := filepath.Join(dir, ".run")
		if err := os.MkdirAll(runDir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(runDir, "session.json"), []byte(`{"title":"`+id+`","project":"inbox","round":2}`+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "receipt.md"), []byte(Receipt("closed", "en", "Done")), 0600); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(filepath.Join(runDir, "session.json"), aged, aged)
		_ = os.Chtimes(filepath.Join(dir, "receipt.md"), aged, aged)
		_ = os.Chtimes(runDir, aged, aged)
		_ = os.Chtimes(dir, aged, aged)
	}
	_ = os.Chtimes(p.TasksDir(), aged, aged)

	// Warm the cache.
	tasks, stamps, err := ListWithStamps(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != count || len(stamps) != count {
		t.Fatalf("got %d tasks / %d stamps, want %d", len(tasks), len(stamps), count)
	}

	// Second listing should serve every unchanged task from cache with zero disk reads.
	before := TaskCacheStats()
	tasks2, _, err := ListWithStamps(p)
	if err != nil {
		t.Fatal(err)
	}
	after := TaskCacheStats()
	if len(tasks2) != count {
		t.Fatalf("second ListWithStamps count = %d, want %d", len(tasks2), count)
	}
	if after.MetaReads != before.MetaReads || after.ReceiptReads != before.ReceiptReads {
		t.Fatalf("expected 0 disk reads on cached ListWithStamps, got meta=%d receipt=%d",
			after.MetaReads-before.MetaReads, after.ReceiptReads-before.ReceiptReads)
	}

	// WriteMeta and WriteReceipt must immediately invalidate cache for the edited task.
	target := p.Task("cached-task-0042")
	if err := WriteMeta(target, Meta{Title: "renamed-task", Project: "inbox", Round: 3}); err != nil {
		t.Fatal(err)
	}
	if err := WriteReceipt(filepath.Join(target, "receipt.md"), []byte(Receipt("needs-you", "en", "Reopened")), 0644); err != nil {
		t.Fatal(err)
	}
	beforeMut := TaskCacheStats()
	tasks3, _, err := ListWithStamps(p)
	if err != nil {
		t.Fatal(err)
	}
	afterMut := TaskCacheStats()
	if got := afterMut.ReceiptReads - beforeMut.ReceiptReads; got != 1 {
		t.Fatalf("expected exactly 1 receipt read after editing 1 task, got %d", got)
	}
	if got := afterMut.MetaReads - beforeMut.MetaReads; got != 1 {
		t.Fatalf("expected exactly 1 meta read after editing 1 task, got %d", got)
	}
	found := false
	for _, item := range tasks3 {
		if item.ID == "cached-task-0042" {
			found = true
			if item.Status != "needs-you" || item.Meta.Title != "renamed-task" || item.Meta.Round != 3 {
				t.Fatalf("unexpected updated task from cache: %+v", item)
			}
		}
	}
	if !found {
		t.Fatal("cached-task-0042 missing after update")
	}
}

func TestTaskCacheRacySameLengthInPlaceOverwrite(t *testing.T) {
	p := New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	dir := p.Task("racy-task")
	if err := os.MkdirAll(filepath.Join(dir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	receipt := filepath.Join(dir, "receipt.md")
	docReview := Document(map[string]string{"status": "review"}, "## Conclusion\n\nBody\n")
	docClosed := Document(map[string]string{"status": "closed"}, "## Conclusion\n\nBody\n")
	if len(docReview) != len(docClosed) {
		t.Fatalf("expected equal-length docs (%d vs %d)", len(docReview), len(docClosed))
	}
	// Freshly written file (mtime within racy margin) must not trust stat alone.
	if err := os.WriteFile(receipt, []byte(docReview), 0644); err != nil {
		t.Fatal(err)
	}
	tasks, err := List(p)
	if err != nil || len(tasks) != 1 || tasks[0].Status != "review" {
		t.Fatalf("initial List = %+v, err=%v", tasks, err)
	}
	// Immediate in-place overwrite (same inode, same length, potentially same coarse mtime).
	if err := os.WriteFile(receipt, []byte(docClosed), 0644); err != nil {
		t.Fatal(err)
	}
	tasks, err = List(p)
	if err != nil || len(tasks) != 1 || tasks[0].Status != "closed" {
		t.Fatalf("stale cache hit after racy same-length overwrite: %+v, err=%v", tasks, err)
	}
}

func TestTaskCacheConcurrentListAndWriteRace(t *testing.T) {
	p := New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	aged := time.Now().Add(-10 * time.Minute)
	for i := 0; i < 20; i++ {
		dir := p.Task(fmt.Sprintf("race-task-%02d", i))
		if err := os.MkdirAll(filepath.Join(dir, ".run"), 0700); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(dir, ".run", "session.json"), []byte(`{"round":1}`+"\n"), 0600)
		_ = os.WriteFile(filepath.Join(dir, "receipt.md"), []byte(Receipt("closed", "en", "ok")), 0600)
		_ = os.Chtimes(filepath.Join(dir, ".run", "session.json"), aged, aged)
		_ = os.Chtimes(filepath.Join(dir, "receipt.md"), aged, aged)
		_ = os.Chtimes(filepath.Join(dir, ".run"), aged, aged)
	}
	_ = os.Chtimes(p.TasksDir(), aged, aged)

	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				if _, _, err := ListWithStamps(p); err != nil {
					t.Errorf("ListWithStamps: %v", err)
				}
				target := p.Task(fmt.Sprintf("race-task-%02d", (worker+i)%20))
				if _, err := ReadMeta(target); err != nil {
					t.Errorf("ReadMeta: %v", err)
				}
				if i%5 == 0 {
					_ = WriteMeta(target, Meta{Round: i + 1, Project: "inbox"})
				}
			}
		}(g)
	}
	wg.Wait()
}
