package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestDisabledKnowledgeScheduleWithCustomNameDropsPending(t *testing.T) {
	p, _ := setup(t)
	cfg, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(p.Root, "settings", "schedules")
	pendingDir := filepath.Join(p.Root, ".state", "schedule-pending")
	if err := os.MkdirAll(pendingDir, 0700); err != nil {
		t.Fatal(err)
	}
	raw := "---\nschedule: * * * * *\nplugin: knowledge\n---\nUpdate pages\n"
	if err := os.WriteFile(filepath.Join(dir, "nightly.md"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	pending, _ := json.Marshal(schedulePending{Stamp: "2026-10-26 02:00", Title: "nightly", Raw: raw})
	if err := os.WriteFile(filepath.Join(pendingDir, "nightly.json"), pending, 0600); err != nil {
		t.Fatal(err)
	}
	s := &Service{paths: p, active: map[string]*process{}}
	if err := s.schedules(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(pendingDir, "nightly.json")); !os.IsNotExist(err) {
		t.Fatalf("disabled Knowledge pending occurrence survived: %v", err)
	}
	if tasks, err := workspace.List(p); err != nil || len(tasks) != 0 {
		t.Fatalf("disabled Knowledge dispatched: %+v %v", tasks, err)
	}
	cfg.Plugins["knowledge"] = settings.PluginConfig{Enabled: true, Maintenance: false}
	if err := s.schedules(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	if tasks, err := workspace.List(p); err != nil || len(tasks) != 0 {
		t.Fatalf("maintenance off still dispatched: %+v %v", tasks, err)
	}
}

func TestSchedulesContinueAfterBadSchedule(t *testing.T) {
	p, _ := setup(t)
	cfg, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(p.Root, "settings", "schedules")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a-bad.md"), []byte("---\nschedule: invalid\n---\nBad\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "knowledge-maintenance.md"), []byte("---\nschedule: * * * * *\n---\nGood\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s := &Service{paths: p, active: map[string]*process{}}
	defer s.stopAndDrain()
	err = s.schedules(context.Background(), cfg)
	if err == nil || !strings.Contains(err.Error(), "a-bad") {
		t.Fatalf("bad schedule error missing: %v", err)
	}
	tasks, err := workspace.List(p)
	if err != nil || len(tasks) != 1 || tasks[0].Meta.Schedule != "knowledge-maintenance" {
		t.Fatalf("good schedule was blocked: tasks=%+v err=%v", tasks, err)
	}
}

func TestSchedulePendingSurvivesRestartWithOriginalContent(t *testing.T) {
	p, _ := setup(t)
	cfg, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(p.Root, "settings", "schedules")
	pendingDir := filepath.Join(p.Root, ".state", "schedule-pending")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "memo.md")
	raw := "---\nschedule: * * * * *\n---\nOriginal request [file](old.txt)\n"
	if err := os.WriteFile(source, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "old.txt"), 0700); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Minute).Truncate(time.Minute)
	s := &Service{paths: p, active: map[string]*process{}}
	defer s.stopAndDrain()
	if err := s.schedule(context.Background(), cfg, dir, pendingDir, "memo", past); err == nil {
		t.Fatal("missing attachment should leave a pending occurrence")
	}
	data, err := os.ReadFile(filepath.Join(pendingDir, "memo.json"))
	if err != nil {
		t.Fatal(err)
	}
	var pending schedulePending
	if err := json.Unmarshal(data, &pending); err != nil || pending.Raw != raw || pending.Stamp != past.Format("2006-01-02 15:04") {
		t.Fatalf("pending did not freeze request: %+v err=%v", pending, err)
	}
	if err := os.WriteFile(source, []byte("---\nschedule: 0 0 1 1 *\n---\nChanged request\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "old.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "old.txt"), []byte("attachment"), 0600); err != nil {
		t.Fatal(err)
	}
	restarted := &Service{paths: p, active: map[string]*process{}}
	defer restarted.stopAndDrain()
	if err := restarted.schedules(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	tasks, err := workspace.List(p)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("pending was not dispatched once: tasks=%+v err=%v", tasks, err)
	}
	request, err := os.ReadFile(filepath.Join(tasks[0].Path, "request.md"))
	if err != nil || !strings.Contains(string(request), "Original request") {
		t.Fatalf("original request lost: %s err=%v", request, err)
	}
	stamp, err := os.ReadFile(filepath.Join(p.Root, ".state", "schedule-memo.txt"))
	if err != nil || string(stamp) != pending.Stamp {
		t.Fatalf("wrong completion stamp: %q err=%v", stamp, err)
	}
	if _, err := os.Stat(filepath.Join(pendingDir, "memo.json")); !os.IsNotExist(err) {
		t.Fatalf("pending was not cleared: %v", err)
	}
	if err := restarted.schedules(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	tasks, err = workspace.List(p)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("pending dispatched again: tasks=%+v err=%v", tasks, err)
	}
}

func TestLongScheduleNameKeepsDistinctOccurrences(t *testing.T) {
	p, _ := setup(t)
	cfg, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(p.Root, "settings", "schedules")
	key := strings.Repeat("a", 60)
	if err := os.WriteFile(filepath.Join(dir, key+".md"), []byte("---\nschedule: * * * * *\n---\nRepeated task\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s := &Service{paths: p, active: map[string]*process{}}
	defer s.stopAndDrain()
	pendingDir := filepath.Join(p.Root, ".state", "schedule-pending")
	now := time.Now().Truncate(time.Minute)
	for _, minute := range []time.Time{now, now.Add(time.Minute)} {
		if err := s.schedule(context.Background(), cfg, dir, pendingDir, key, minute); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			tasks, err := workspace.List(p)
			if err != nil {
				t.Fatal(err)
			}
			running := false
			for _, task := range tasks {
				running = running || task.Status == "running"
			}
			if !running {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("fake scheduled run did not finish")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	tasks, err := workspace.List(p)
	if err != nil || len(tasks) != 2 {
		t.Fatalf("distinct occurrences were deduplicated: %+v, %v", tasks, err)
	}
}

func TestScheduleBackfillsLatestMissedOccurrenceAndExpandsID(t *testing.T) {
	p, _ := setup(t)
	cfg, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(p.Root, "settings", "schedules")
	pendingDir := filepath.Join(p.Root, ".state", "schedule-pending")
	raw := "---\nschedule: 0 * * * *\nid: memo-{YYYYMMDD}-{MMDD}-{HHMM}\n---\nReview [source](missing.txt)\n"
	if err := os.WriteFile(filepath.Join(dir, "memo.md"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "missing.txt"), 0700); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 10, 18, 45, 0, 0, time.Local)
	s := &Service{paths: p, active: map[string]*process{}}
	if err := s.schedule(context.Background(), cfg, dir, pendingDir, "memo", now); err == nil {
		t.Fatal("missing attachment should retain the selected occurrence")
	}
	data, err := os.ReadFile(filepath.Join(pendingDir, "memo.json"))
	if err != nil {
		t.Fatal(err)
	}
	var pending schedulePending
	if err := json.Unmarshal(data, &pending); err != nil {
		t.Fatal(err)
	}
	if pending.Stamp != "2026-11-10 18:00" || pending.Title != "memo-20261110-1110-1800" {
		t.Fatalf("wrong backfill occurrence: %+v", pending)
	}
}

func TestScheduleBackfillRespectsLastOccurrenceAndTwoHourWindow(t *testing.T) {
	now := time.Date(2026, 11, 10, 18, 45, 0, 0, time.Local)
	for _, tc := range []struct {
		name, expr, last, want string
	}{
		{"latest missed", "0 * * * *", "2026-11-10 16:00", "2026-11-10 18:00"},
		{"already fired", "0 * * * *", "2026-11-10 18:00", ""},
		{"outside window", "0 15 * * *", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			due, err := latestScheduleDue(tc.expr, now, tc.last)
			if err != nil {
				t.Fatal(err)
			}
			if got := due.Format("2006-01-02 15:04"); !due.IsZero() && got != tc.want || due.IsZero() && tc.want != "" {
				t.Fatalf("due=%q want=%q", got, tc.want)
			}
		})
	}
}

func TestPausedScheduleSkipsNewAndPendingOccurrences(t *testing.T) {
	for _, tc := range []struct {
		name  string
		field string
	}{
		{"paused true", "paused: true"},
		{"enabled false", "enabled: false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, _ := setup(t)
			cfg, err := settings.Load(p)
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(p.Root, "settings", "schedules")
			pendingDir := filepath.Join(p.Root, ".state", "schedule-pending")
			if err := os.MkdirAll(pendingDir, 0700); err != nil {
				t.Fatal(err)
			}
			raw := "---\nschedule: * * * * *\n" + tc.field + "\n---\nPaused task\n"
			if err := os.WriteFile(filepath.Join(dir, "paused-job.md"), []byte(raw), 0600); err != nil {
				t.Fatal(err)
			}
			pending, _ := json.Marshal(schedulePending{Stamp: "2026-10-26 02:00", Title: "paused-job", Raw: raw})
			pendingPath := filepath.Join(pendingDir, "paused-job.json")
			if err := os.WriteFile(pendingPath, pending, 0600); err != nil {
				t.Fatal(err)
			}
			s := &Service{paths: p, active: map[string]*process{}}
			if err := s.schedules(context.Background(), cfg); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(pendingPath); err != nil {
				t.Fatalf("paused pending occurrence should be preserved: %v", err)
			}
			if tasks, err := workspace.List(p); err != nil || len(tasks) != 0 {
				t.Fatalf("paused schedule dispatched: %+v %v", tasks, err)
			}
		})
	}
}
