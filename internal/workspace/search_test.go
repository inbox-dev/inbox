package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSearchFindsArchivedEvidenceWithoutDraftsOrLogs(t *testing.T) {
	p := New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	seed := func(id, status, project, request string) {
		t.Helper()
		if err := AtomicWrite(filepath.Join(p.Task(id), "request.md"), []byte(request), 0600); err != nil {
			t.Fatal(err)
		}
		if err := AtomicWrite(filepath.Join(p.Task(id), "receipt.md"), []byte(Receipt(status, "zh", "检查过插件焦点；仍须复现。")+"UNSENT_DRAFT\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := WriteMeta(p.Task(id), Meta{Project: project, SessionID: "original-session", Engine: "codex"}); err != nil {
			t.Fatal(err)
		}
	}
	seed("focus-history", "closed", "editor", "插件导致失去焦点\n")
	seed("other-project", "review", "other", "焦点\n")
	if err := AtomicWrite(filepath.Join(p.Task("focus-history"), "replies.md"), []byte("上午没有问题，下午复发\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWrite(filepath.Join(p.Task("focus-history"), ".run", "progress.log"), []byte("RAW_LOG_ONLY"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := AtomicWrite(filepath.Join(p.Task("focus-history"), ".run", "rounds", "001-receipt.md"), []byte(Receipt("review", "zh", "上轮根因 UNIQUE_OLD_FINDING")), 0600); err != nil {
		t.Fatal(err)
	}
	seed("damaged-neighbor", "closed", "editor", "Unrelated\n")
	if err := os.Mkdir(filepath.Join(p.Task("damaged-neighbor"), "replies.md"), 0700); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(p.Task("focus-history"), "receipt.md"))
	matches, err := Search(p, "焦点 复发", "editor")
	if err != nil || len(matches) != 1 || matches[0].ID != "focus-history" || matches[0].Status != "closed" || !strings.Contains(matches[0].Excerpt, "焦点") {
		t.Fatalf("matches: %+v, %v", matches, err)
	}
	for _, word := range []string{"UNSENT_DRAFT", "RAW_LOG_ONLY"} {
		matches, err := Search(p, word, "")
		if err != nil || len(matches) != 0 {
			t.Fatalf("private content searched: %s %+v %v", word, matches, err)
		}
	}
	old, err := Search(p, "UNIQUE_OLD_FINDING", "")
	if err != nil || len(old) != 1 || old[0].ID != "focus-history" {
		t.Fatalf("previous outcome lost: %+v %v", old, err)
	}
	after, _ := os.ReadFile(filepath.Join(p.Task("focus-history"), "receipt.md"))
	meta, _ := ReadMeta(p.Task("focus-history"))
	if string(before) != string(after) || meta.SessionID != "original-session" {
		t.Fatal("search changed task history or session")
	}
}
