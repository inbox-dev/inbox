package runner

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestClassifyOnceValidatesProjectAndSlug(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(p.Root, "fake-classifier.go")
	const source = `package main
import("os";"strings")
func main(){args:=os.Args[1:]; for i,a:=range args {if a=="-o" && i+1<len(args) {if strings.Contains(os.Getenv("INBOX_FAKE_CLASSIFY"),"bad") {os.WriteFile(args[i+1],[]byte("{\"slug\":\"bad-name\",\"project\":\"unknown\"}"),0600)} else {os.WriteFile(args[i+1],[]byte("{\"slug\":\"review-new-design\",\"project\":\"design\"}"),0600)};return}};os.Exit(2)}
`
	if err := os.WriteFile(fake, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(p.Root, "classifier")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if output, err := exec.Command("go", "build", "-o", binary, fake).CombinedOutput(); err != nil {
		t.Fatalf("build fake: %v %s", err, output)
	}
	cfg := settings.Defaults()
	cfg.Projects = map[string]string{"design": p.Root}
	engine := cfg.Engines["codex"]
	engine.Command = binary
	cfg.Engines["codex"] = engine
	value, err := classifyOnce(context.Background(), p, cfg, "请审查新的设计", true, true, false, "")
	if err != nil || value.Slug != "review-new-design" || value.Project != "design" {
		t.Fatalf("classification: %+v, %v", value, err)
	}
	t.Setenv("INBOX_FAKE_CLASSIFY", "bad")
	if _, err := classifyOnce(context.Background(), p, cfg, "请审查新的设计", true, true, false, ""); err == nil || !strings.Contains(err.Error(), "configured project") {
		t.Fatalf("expected unknown project rejection, got %v", err)
	}
	parsed, err := parseClassification([]byte("example: {}\n{\"slug\":\"review-new-design\",\"project\":\"design\"}"), cfg, true, true, false)
	if err != nil || parsed.Slug != "review-new-design" {
		t.Fatalf("valid JSON after an example was ignored: %+v %v", parsed, err)
	}
}

func TestClassificationFailureKeepsSourceAndSchedulesRetry(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Projects["demo"] = p.Root
	engine := cfg.Engines["codex"]
	engine.Command = filepath.Join(p.Root, "missing-agent")
	cfg.Engines["codex"] = engine
	source := filepath.Join(p.Root, "new.md")
	raw := "请审查新的设计\n"
	clean := workspace.Document(map[string]string{}, raw)
	if err := os.WriteFile(source, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	s := instance(p)
	if _, ready, err := s.classifyIntake(context.Background(), cfg, source, clean, true, false, false, ""); ready || err != nil {
		t.Fatalf("first classification should queue: ready=%v err=%v", ready, err)
	}
	key := classificationKey(source, clean)
	path := filepath.Join(p.State(), "intake-classification", key+".json")
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, _, err := s.classifyIntake(context.Background(), cfg, source, clean, true, false, false, ""); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err == nil {
			var record classificationRecord
			if err := json.Unmarshal(data, &record); err != nil {
				t.Fatal(err)
			}
			if record.Attempt == 1 {
				if delay := time.Until(record.RetryAt); delay < 25*time.Second || delay > 31*time.Second {
					t.Fatalf("retry delay %s", delay)
				}
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("classification retry was not persisted")
		}
		time.Sleep(10 * time.Millisecond)
	}
	data, err := os.ReadFile(source)
	if err != nil || string(data) != raw {
		t.Fatalf("source changed after classification failure: %q %v", data, err)
	}
	if err := s.syncClassificationStatus(cfg); err != nil {
		t.Fatal(err)
	}
	status := filepath.Join(p.State(), "intake-status.txt")
	if data, err := os.ReadFile(status); err != nil || !strings.Contains(string(data), "retry") {
		t.Fatalf("retry is not visible: %q %v", data, err)
	}
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	if err := s.syncClassificationStatus(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(status); !os.IsNotExist(err) {
		t.Fatalf("stale classification warning remains: %v", err)
	}
}

func TestIntakeDispatchesBeforeIndependentNaming(t *testing.T) {
	p, _ := setup(t)
	cfg, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.NativeConfigMode = "inherit"
	cfg.Projects["design"] = p.Root
	// This executable is used only for agy naming; the work stays on fake Codex.
	source := filepath.Join(p.Root, "namer.go")
	binary := filepath.Join(p.Root, "namer")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	const program = `package main
import("fmt";"os";"path/filepath";"time")
func main(){time.AfterFunc(30*time.Second, func(){ os.Exit(2) }); for {if _,e:=os.Stat(filepath.Join(os.Getenv("INBOX_NAMING_ROOT"),"release"));e==nil{break};time.Sleep(10*time.Millisecond)};fmt.Print("{\"response\":\"{\\\"slug\\\":\\\"review-design-request\\\",\\\"project\\\":\\\"design\\\"}\"}")}`
	if err := os.WriteFile(source, []byte(program), 0600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("go", "build", "-o", binary, source).CombinedOutput(); err != nil {
		t.Fatalf("build namer: %v %s", err, output)
	}
	t.Setenv("INBOX_NAMING_ROOT", p.Root)
	cfg.DefaultExecutor = "agy"
	engine := cfg.Engines["agy"]
	engine.Command = binary
	cfg.Engines["agy"] = engine
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(p.Root, "new.md")
	put := func(raw string) {
		t.Helper()
		if err := os.WriteFile(input, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-2 * time.Second)
		if err := os.Chtimes(input, old, old); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := instance(p)
	defer func() { cancel(); s.stopAndDrain() }()
	request := "请审查我们的新设计\n"
	put("---\nproject: design\nengine: codex\n---\n" + request)
	if err := s.tick(ctx); err != nil {
		t.Fatal(err)
	}
	tasks, err := workspace.List(p)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks=%d err=%v", len(tasks), err)
	}
	first := tasks[0]
	deadline := time.Now().Add(3 * time.Second)
	for {
		meta, err := workspace.ReadMeta(first.Path)
		if err == nil && meta.SessionID == "fake-thread-1" && meta.PID == 0 {
			if meta.Naming == nil || meta.Title != "" {
				t.Fatal("naming completed before release")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("work was blocked behind naming")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.HasPrefix(first.ID, "pending-") {
		t.Fatalf("unstable initial ID: %q", first.ID)
	}
	data, err := os.ReadFile(input)
	if err != nil || strings.Contains(string(data), request) {
		t.Fatalf("intake was not reset before naming: %q %v", data, err)
	}
	// A second request can be accepted while the first naming call is blocked.
	put("---\nengine: codex\n---\n用户补充的新委托\n")
	if err := s.tick(ctx); err != nil {
		t.Fatal(err)
	}
	tasks, err = workspace.List(p)
	if err != nil || len(tasks) != 2 {
		t.Fatalf("second request blocked: %d %v", len(tasks), err)
	}
	if err := os.WriteFile(filepath.Join(p.Root, "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for {
		if err := s.tick(ctx); err != nil {
			t.Fatal(err)
		}
		meta, err := workspace.ReadMeta(first.Path)
		if err == nil && meta.Naming == nil {
			if meta.Title != "review-design-request" || meta.Project != "design" || meta.SessionID != "fake-thread-1" {
				t.Fatalf("binding changed or naming lost: %+v", meta)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("background naming was not applied")
		}
		time.Sleep(10 * time.Millisecond)
	}
	data, err = os.ReadFile(filepath.Join(first.Path, "request.md"))
	if err != nil || !strings.Contains(string(data), request) {
		t.Fatalf("original request lost: %q %v", data, err)
	}
}

func TestClassificationEmptyProjectStaysGeneral(t *testing.T) {
	cfg := settings.Defaults()
	cfg.Projects = map[string]string{"demo": "/tmp"}
	got, err := parseClassification([]byte(`{"slug":"say-hello","project":""}`), cfg, true, true, false)
	if err != nil || got.Project != "" {
		t.Fatalf("empty project should stay general: %+v %v", got, err)
	}
	if _, err := parseClassification([]byte(`{"slug":"say-hello","project":"unknown"}`), cfg, true, true, false); err == nil {
		t.Fatal("unknown project accepted")
	}
}

func TestNamingTextExpandsOnlyOwnedPastedProse(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "scratch")
	_ = os.Mkdir(dir, 0700)
	path := filepath.Join(dir, "pasted-text-1234.txt")
	_ = os.WriteFile(path, []byte("请审查JAI的邮件路由"), 0600)
	_ = os.Mkdir(filepath.Join(root, "attachments"), 0700)
	obsidian := filepath.Join(root, "attachments", "12345678-1234-1234-1234-123456789012-pasted-text.txt")
	_ = os.WriteFile(obsidian, []byte("Obsidian long task body"), 0600)
	if got := namingText(filepath.Join(root, "request.md"), "[request](attachments/"+filepath.Base(obsidian)+")"); !strings.Contains(got, "Obsidian long task body") {
		t.Fatal(got)
	}
	outside := filepath.Join(t.TempDir(), "pasted-text-secret.txt")
	_ = os.WriteFile(outside, []byte("PRIVATE"), 0600)
	_ = os.Symlink(outside, filepath.Join(dir, "pasted-text-link.txt"))
	symlinkOwner := t.TempDir()
	_ = os.Symlink(filepath.Dir(outside), filepath.Join(symlinkOwner, "attachments"))
	if got := namingText(filepath.Join(symlinkOwner, "request.md"), "[request](attachments/pasted-text-secret.txt)"); strings.Contains(got, "PRIVATE") {
		t.Fatal(got)
	}
	link := func(p string) string { return "[request](vscode://file" + (&url.URL{Path: p}).EscapedPath() + ")" }
	raw := link(path) + link(outside) + link(filepath.Join(dir, "pasted-text-link.txt"))
	got := namingText(filepath.Join(root, "request.md"), raw)
	if !strings.Contains(got, "请审查JAI") || strings.Contains(got, "PRIVATE") {
		t.Fatal(got)
	}
	_ = os.WriteFile(path, []byte(strings.Repeat("x", 5000)), 0600)
	got = namingText(filepath.Join(root, "request.md"), link(path)+link(path))
	if strings.Count(got, "x") != 4000 {
		t.Fatalf("expected bounded deduplicated contents, got %d", strings.Count(got, "x"))
	}
}

func TestClassifierRunsInIsolatedCWDAndRetriesTransientError(t *testing.T) {
	prevDelay := classifierRetryDelay
	classifierRetryDelay = 5 * time.Millisecond
	t.Cleanup(func() { classifierRetryDelay = prevDelay })

	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Root, "AGENTS.md"), []byte("# Workspace rules\n"), 0600); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(p.State(), "attempt.txt")
	cwdRecord := filepath.Join(p.State(), "cwd.txt")
	src := filepath.Join(p.Root, "flaky-classifier.go")
	const program = `package main
import("fmt";"os";"path/filepath")
func main(){
  wd, _ := os.Getwd()
  _ = os.WriteFile(os.Getenv("INBOX_TEST_CWD_OUT"), []byte(wd), 0600)
  if _, err := os.Stat(filepath.Join(wd, "AGENTS.md")); err == nil {
    fmt.Fprintln(os.Stderr, "unexpected AGENTS.md in classifier cwd")
    os.Exit(3)
  }
  marker := os.Getenv("INBOX_TEST_MARKER")
  if _, err := os.Stat(marker); os.IsNotExist(err) {
    _ = os.WriteFile(marker, []byte("1"), 0600)
    fmt.Fprintln(os.Stderr, "Eligibility check failed: Service Unavailable")
    os.Exit(1)
  }
  fmt.Print("{\"response\":\"{\\\"status\\\":\\\"review\\\"}\"}")
}`
	if err := os.WriteFile(src, []byte(program), 0600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(p.Root, "flaky-classifier")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", bin, src).CombinedOutput(); err != nil {
		t.Fatalf("build flaky classifier: %v %s", err, out)
	}
	t.Setenv("INBOX_TEST_MARKER", marker)
	t.Setenv("INBOX_TEST_CWD_OUT", cwdRecord)

	cfg := settings.Defaults()
	cfg.DefaultExecutor = "agy"
	cfg.Engines["agy"] = settings.Engine{Command: bin}

	status, err := classifyReceiptStatus(context.Background(), p, cfg, "check logs", "All clean, no action needed.")
	if err != nil {
		t.Fatalf("expected transient retry to succeed, got err=%v", err)
	}
	if status != "review" {
		t.Fatalf("got status %q, want review", status)
	}
	gotCWD, err := os.ReadFile(cwdRecord)
	if err != nil {
		t.Fatal(err)
	}
	wantDir := filepath.Join(p.State(), "classifier-cwd")
	gotEval, _ := filepath.EvalSymlinks(strings.TrimSpace(string(gotCWD)))
	wantEval, _ := filepath.EvalSymlinks(wantDir)
	if gotEval != wantEval {
		t.Fatalf("classifier ran in %q, want isolated %q", gotEval, wantEval)
	}
}
