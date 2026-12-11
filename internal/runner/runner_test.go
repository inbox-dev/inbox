package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/templates"
	"github.com/inbox-dev/inbox/internal/workspace"
)

var (
	fakeBinMu    sync.Mutex
	fakeBinDir   string
	fakeBinCache = map[string]string{}
)

func TestMain(m *testing.M) {
	code := m.Run()
	fakeBinMu.Lock()
	dir := fakeBinDir
	fakeBinMu.Unlock()
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
	os.Exit(code)
}

func buildCachedFakeBinary(t *testing.T, name, source string) string {
	t.Helper()
	fakeBinMu.Lock()
	defer fakeBinMu.Unlock()
	if bin, ok := fakeBinCache[name]; ok {
		return bin
	}
	if fakeBinDir == "" {
		dir, err := os.MkdirTemp("", "inbox-runner-fakes-*")
		if err != nil {
			t.Fatal(err)
		}
		fakeBinDir = dir
	}
	srcPath := filepath.Join(fakeBinDir, name+".go")
	if err := os.WriteFile(srcPath, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(fakeBinDir, name)
	if runtime.GOOS == "windows" {
		binPath += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", binPath, srcPath).CombinedOutput(); err != nil {
		t.Fatalf("build fake %s: %v %s", name, err, out)
	}
	fakeBinCache[name] = binPath
	return binPath
}

const fakeSource = `package main
import("fmt";"io";"os";"path/filepath";"strings";"time")
func main(){
 args:=os.Args[1:]; b,_:=io.ReadAll(os.Stdin); prompt:=string(b)
 path:=os.Getenv("INBOX_TASK_DIR")
 if path=="" {
  marker:="Task directory: "; idx:=strings.Index(prompt,marker)
  if idx<0 {marker="委托目录：";idx=strings.Index(prompt,marker)}
  if idx<0 {marker="TASK=";idx=strings.Index(prompt,marker)}
  if idx<0 {fmt.Fprintln(os.Stderr,"no task path");os.Exit(2)}
  path=strings.SplitN(prompt[idx+len(marker):],"\n",2)[0]
 }
 resume:=false;for _,a:=range args{if a=="resume"{resume=true}}
 fmt.Println("{\"type\":\"thread.started\",\"thread_id\":\"fake-thread-1\"}")
 fmt.Println("{\"type\":\"turn.started\"}")
 if strings.Contains(prompt,"SLOW_TEST") && !resume {time.Sleep(15*time.Second)}
 if strings.Contains(prompt,"CRASH_CONTINUE_TEST") && !resume {time.Sleep(3*time.Second)}
 if strings.Contains(prompt,"RACE_FINISH_TEST") && !resume {time.Sleep(400*time.Millisecond)}
 if strings.Contains(prompt,"ONCE_QUEUE") && !resume {time.Sleep(300*time.Millisecond)}
 if strings.Contains(prompt,"FAIL_TEST") {os.WriteFile(filepath.Join(path,".run","next-receipt.md"),[]byte("---\nstatus: review\n---\n## 结论\ninvalid draft\n"),0600);fmt.Println("{\"type\":\"turn.failed\",\"error\":{\"message\":\"fake failure\"}}");os.Exit(1)}
 if strings.Contains(prompt,"FINAL_ONLY") {fmt.Println("{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":\"## Your reply\\nclose\"}}");fmt.Println("{\"type\":\"turn.completed\"}");return}
 line:="first";if resume{line="second"}
 os.WriteFile(filepath.Join(path,".run","next-receipt.md"),[]byte("---\nstatus: review\n---\n## Conclusion\n"+line+" round\n\n## Your reply\n"),0600)
 if strings.Contains(prompt,"FILLED_SLOT") {f,_:=os.OpenFile(filepath.Join(path,".run","next-receipt.md"),os.O_APPEND|os.O_WRONLY,0600);fmt.Fprintln(f,"close");f.Close()}
 fmt.Println("{\"type\":\"turn.completed\",\"usage\":{\"input_tokens\":3,\"output_tokens\":2}}")
}`

func setup(t *testing.T) (workspace.Paths, string) {
	t.Helper()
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
	binary := buildCachedFakeBinary(t, "fake-codex", fakeSource)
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
	return p, binary
}

func TestDispatchReplyAndResume(t *testing.T) {
	p, _ := setup(t)
	if err := os.WriteFile(filepath.Join(p.Root, "compose.md"), []byte("---\nproject: demo\n---\nExample request\n"), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	tasks, err := workspace.List(p)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks %d: %v", len(tasks), err)
	}
	if tasks[0].Status != "review" {
		t.Fatalf("first status %q", tasks[0].Status)
	}
	receipt := filepath.Join(tasks[0].Path, "receipt.md")
	f, err := os.OpenFile(receipt, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("Continue please\n")
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(receipt)
	if !strings.Contains(string(data), "second round") {
		t.Fatalf("resume not accepted: %s", data)
	}
	replies, _ := os.ReadFile(filepath.Join(tasks[0].Path, "replies.md"))
	if !strings.Contains(string(replies), "Continue please") {
		t.Fatal("reply audit missing")
	}
	meta, _ := workspace.ReadMeta(tasks[0].Path)
	if meta.SessionID != "fake-thread-1" || meta.Round != 2 {
		t.Fatalf("wrong session continuity: %+v", meta)
	}
}

func TestFailedDraftIsNotPublished(t *testing.T) {
	p, _ := setup(t)
	if err := os.WriteFile(filepath.Join(p.Root, "compose.md"), []byte("---\nproject: demo\n---\nFAIL_TEST\n"), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	tasks, _ := workspace.List(p)
	if len(tasks) != 1 || tasks[0].Status != "needs-you" {
		t.Fatalf("failure status: %+v", tasks)
	}
	content, _ := os.ReadFile(filepath.Join(tasks[0].Path, "receipt.md"))
	if strings.Contains(string(content), "invalid draft") {
		t.Fatal("failed draft published")
	}
	if _, err := os.Stat(filepath.Join(tasks[0].Path, ".run", "failed-receipt.md")); err != nil {
		t.Fatal("failed draft not retained")
	}
}

func TestRunningReplyInterruptsAndContinues(t *testing.T) {
	p, _ := setup(t)
	if err := os.WriteFile(filepath.Join(p.Root, "compose.md"), []byte("---\nproject: demo\n---\nSLOW_TEST\n"), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	if err := Tick(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	tasks, err := workspace.List(p)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("task not created: %v", err)
	}
	receipt := filepath.Join(tasks[0].Path, "receipt.md")
	if err := appendReceipt(receipt, "New direction"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	if err := Tick(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		raw, _ := os.ReadFile(receipt)
		if strings.Contains(string(raw), "second round") {
			meta, _ := workspace.ReadMeta(tasks[0].Path)
			if meta.Round != 2 || meta.SessionID != "fake-thread-1" {
				t.Fatalf("interrupted session lost: %+v", meta)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	raw, _ := os.ReadFile(receipt)
	t.Fatalf("interruption did not resume: %s", raw)
}

func TestDirectPauseStopsRoundAndKeepsDraft(t *testing.T) {
	p, _ := setup(t)
	newRequest := filepath.Join(p.Root, "new.md")
	if err := os.WriteFile(newRequest, []byte("---\nproject: demo\n---\nSLOW_TEST\n"), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Second)
	if err := os.Chtimes(newRequest, old, old); err != nil {
		t.Fatal(err)
	}
	if err := Tick(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	tasks, err := workspace.List(p)
	if err != nil || len(tasks) != 1 || tasks[0].Status != "running" {
		t.Fatalf("round did not start: %+v, %v", tasks, err)
	}
	receipt := filepath.Join(tasks[0].Path, "receipt.md")
	current, err := os.ReadFile(receipt)
	if err != nil {
		t.Fatal(err)
	}
	fields, body := workspace.ReadDocument(string(current))
	fields["status"] = "later"
	if err := workspace.AtomicWrite(receipt, []byte(workspace.Document(fields, body+"Saved draft\n")), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Tick(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		meta, _ := workspace.ReadMeta(tasks[0].Path)
		if meta.PID == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := Tick(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	final, _ := os.ReadFile(receipt)
	meta, _ := workspace.ReadMeta(tasks[0].Path)
	if workspace.Status(string(final)) != "later" || !strings.Contains(string(final), "Saved draft") || meta.Pending != "Saved draft" || meta.PID != 0 || meta.Round != 1 {
		t.Fatalf("pause lost state: status=%q metadata=%+v receipt=%s", workspace.Status(string(final)), meta, final)
	}
	head, _ := workspace.SplitAnswer(string(final))
	if err := workspace.AtomicWrite(receipt, []byte(strings.TrimRight(head, "\n")+"\n\n## Your reply\nnow\n"), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	if err := Tick(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	meta, _ = workspace.ReadMeta(tasks[0].Path)
	final, _ = os.ReadFile(receipt)
	if workspace.Status(string(final)) != "needs-you" || meta.Pending != "Saved draft" || meta.Round != 1 {
		t.Fatalf("restore dispatched or lost saved draft: status=%q meta=%+v", workspace.Status(string(final)), meta)
	}
}

func TestManualRunningStatusDoesNotStartRound(t *testing.T) {
	p, _ := setup(t)
	task := p.Task("manual")
	if err := workspace.AtomicWrite(filepath.Join(task, "request.md"), []byte("---\nproject: demo\n---\nNever dispatched\n"), 0600); err != nil {
		t.Fatal(err)
	}
	receipt := filepath.Join(task, "receipt.md")
	if err := workspace.AtomicWrite(receipt, []byte(workspace.Receipt("needs-you", "en", "Ready")), 0600); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(receipt)
	fields, body := workspace.ReadDocument(string(data))
	fields["status"] = "running"
	if err := workspace.AtomicWrite(receipt, []byte(workspace.Document(fields, body)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Tick(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(receipt)
	meta, _ := workspace.ReadMeta(task)
	if workspace.Status(string(data)) != "needs-you" || meta.Round != 0 || meta.PID != 0 {
		t.Fatalf("manual status started a process: status=%q meta=%+v", workspace.Status(string(data)), meta)
	}
}

func TestCompletionCannotOverwriteDirectPauseBeforeNextTick(t *testing.T) {
	p, _ := setup(t)
	source := filepath.Join(p.Root, "new.md")
	if err := os.WriteFile(source, []byte("---\nproject: demo\n---\nRACE_FINISH_TEST\n"), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Second)
	if err := os.Chtimes(source, old, old); err != nil {
		t.Fatal(err)
	}
	if err := Tick(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	tasks, _ := workspace.List(p)
	if len(tasks) != 1 {
		t.Fatalf("missing task: %+v", tasks)
	}
	receipt := filepath.Join(tasks[0].Path, "receipt.md")
	data, _ := os.ReadFile(receipt)
	fields, body := workspace.ReadDocument(string(data))
	fields["status"] = "later"
	if err := workspace.AtomicWrite(receipt, []byte(workspace.Document(fields, body+"Saved before finish\n")), 0600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		meta, _ := workspace.ReadMeta(tasks[0].Path)
		if meta.PID == 0 && meta.Pending == "Saved before finish" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	data, _ = os.ReadFile(receipt)
	meta, _ := workspace.ReadMeta(tasks[0].Path)
	if workspace.Status(string(data)) != "later" || !strings.Contains(string(data), "Saved before finish") || meta.Pending != "Saved before finish" || meta.PID != 0 {
		t.Fatalf("completion overwrote pause: status=%q meta=%+v receipt=%s", workspace.Status(string(data)), meta, data)
	}
	interrupted := filepath.Join(tasks[0].Path, ".run", "interrupted-receipt.md")
	for time.Now().Before(deadline) {
		if _, err := os.Stat(interrupted); err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(interrupted); err != nil {
		t.Fatalf("agent draft was not retained: %v", err)
	}
}

func TestCompletionRechecksKnowledgeDisableBeforePublishing(t *testing.T) {
	p, _ := setup(t)
	cfg, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Plugins["knowledge"] = settings.PluginConfig{Enabled: true}
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(p.Root, "new.md")
	if err := os.WriteFile(source, []byte("---\nproject: demo\nplugin: knowledge\n---\nRACE_FINISH_TEST\n"), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Second)
	if err := os.Chtimes(source, old, old); err != nil {
		t.Fatal(err)
	}
	if err := Tick(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	tasks, err := workspace.List(p)
	if err != nil || len(tasks) != 1 || tasks[0].Status != "running" {
		t.Fatalf("Knowledge round did not start: %+v %v", tasks, err)
	}
	cfg.Plugins["knowledge"] = settings.PluginConfig{}
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		meta, _ := workspace.ReadMeta(tasks[0].Path)
		data, _ := os.ReadFile(filepath.Join(tasks[0].Path, "receipt.md"))
		if meta.PID == 0 && workspace.Status(string(data)) == "needs-you" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	data, _ := os.ReadFile(filepath.Join(tasks[0].Path, "receipt.md"))
	meta, _ := workspace.ReadMeta(tasks[0].Path)
	if workspace.Status(string(data)) != "needs-you" || meta.PID != 0 {
		t.Fatalf("disabled Knowledge result was published: %q, %+v", workspace.Status(string(data)), meta)
	}
	interrupted := filepath.Join(tasks[0].Path, ".run", "interrupted-receipt.md")
	for time.Now().Before(deadline) {
		if _, err := os.Stat(interrupted); err == nil {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(interrupted); err != nil {
		t.Fatalf("disabled draft missing: %v", err)
	}
}

func TestDisabledKnowledgeHoldsRepliesUntilFreshReply(t *testing.T) {
	p, _ := setup(t)
	task := p.Task("knowledge")
	if err := workspace.AtomicWrite(filepath.Join(task, "request.md"), []byte("---\nproject: demo\nplugin: knowledge\n---\nRecall\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteMeta(task, workspace.Meta{Project: "demo"}); err != nil {
		t.Fatal(err)
	}
	receipt := filepath.Join(task, "receipt.md")
	if err := workspace.AtomicWrite(receipt, []byte(workspace.Receipt("needs-you", "en", "Ready")+"Direct draft\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := workspace.QueueReply(task, "Queued draft"); err != nil {
		t.Fatal(err)
	}
	if err := Tick(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	held, err := os.ReadDir(filepath.Join(task, ".run", "held-replies"))
	if err != nil || len(held) != 1 {
		t.Fatalf("queued reply not held: %+v %v", held, err)
	}
	heldText, _ := os.ReadFile(filepath.Join(task, ".run", "held-replies", held[0].Name()))
	data, _ := os.ReadFile(receipt)
	meta, _ := workspace.ReadMeta(task)
	if string(heldText) != "Queued draft" || !strings.Contains(string(data), "Direct draft") || meta.LastAnswer != "Direct draft" || meta.Round != 0 {
		t.Fatalf("drafts not preserved: held=%q receipt=%s meta=%+v", heldText, data, meta)
	}
	cfg, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Plugins["knowledge"] = settings.PluginConfig{Enabled: true}
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	if err := Tick(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	meta, _ = workspace.ReadMeta(task)
	if meta.Round != 0 || meta.PID != 0 {
		t.Fatalf("re-enable dispatched old reply: %+v", meta)
	}
	head, _ := workspace.SplitAnswer(string(data))
	if err := workspace.AtomicWrite(receipt, []byte(strings.TrimRight(head, "\n")+"\n\n## Your reply\nFresh reply\n"), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	if err := Tick(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	meta, _ = workspace.ReadMeta(task)
	if meta.Round != 1 {
		t.Fatalf("fresh reply did not resume task: %+v", meta)
	}
}

func TestNewAndLegacyComposeWithSameRequestDispatchOnce(t *testing.T) {
	p, _ := setup(t)
	body := []byte("---\nproject: demo\n---\nSame request\n")
	old := time.Now().Add(-2 * time.Second)
	for _, name := range []string{"new.md", "compose.md"} {
		path := filepath.Join(p.Root, name)
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	tasks, err := workspace.List(p)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("duplicate composition created %d tasks: %v", len(tasks), err)
	}
}
func appendReceipt(path, text string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprintln(f, text)
	return err
}

func TestComposeTemplateAndLinkedAttachment(t *testing.T) {
	p, _ := setup(t)
	compose := filepath.Join(p.Root, "compose.md")
	if err := os.WriteFile(compose, []byte("<!-- template hint -->\n"), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	tasks, _ := workspace.List(p)
	if len(tasks) != 0 {
		t.Fatalf("template dispatched a phantom task: %+v", tasks)
	}
	if err := os.WriteFile(filepath.Join(p.Root, "image 1.png"), []byte("png bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	// The accepted line is normally below the frontmatter, like the generated compose receipt.
	text := "---\nproject: demo\n---\n> 2026-10-26 13:00 Accepted / 已收下。\n\nUse ![reference](image%201.png)\n"
	if err := os.WriteFile(compose, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	tasks, _ = workspace.List(p)
	if len(tasks) != 1 {
		t.Fatalf("new text after accepted line ignored: %+v", tasks)
	}
	req, _ := os.ReadFile(filepath.Join(tasks[0].Path, "request.md"))
	if strings.Contains(string(req), "Accepted / 已收下") || !strings.Contains(string(req), "attachments/image 1.png") {
		t.Fatalf("request not normalized: %s", req)
	}
	copied, _ := os.ReadFile(filepath.Join(tasks[0].Path, "attachments", "image 1.png"))
	if string(copied) != "png bytes" {
		t.Fatal("attachment not copied")
	}
}

func TestFailedIntakeKeepsSourceWithoutBlockingNextRequest(t *testing.T) {
	p, _ := setup(t)
	compose := filepath.Join(p.Root, "compose.md")
	badAttachment := filepath.Join(p.Root, "broken.png")
	if err := os.Mkdir(badAttachment, 0700); err != nil {
		t.Fatal(err)
	}
	original := "Repairable request\n\n![image](broken.png)\n"
	if err := os.WriteFile(compose, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(p.Queue(), "good.md")
	if err := os.WriteFile(good, []byte("An independent request\n"), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Second)
	for _, path := range []string{compose, good} {
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(compose)
	if err != nil || string(data) != original {
		t.Fatalf("failed request lost: %q, %v", data, err)
	}
	tasks, err := workspace.List(p)
	if err != nil || len(tasks) != 1 || tasks[0].ID != "good" || tasks[0].Status != "review" {
		t.Fatalf("healthy request blocked: %+v, %v", tasks, err)
	}
	if err := os.Remove(badAttachment); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(badAttachment, []byte("png bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	tasks, err = workspace.List(p)
	if err != nil || len(tasks) != 2 {
		t.Fatalf("retry did not create exactly one task: %+v, %v", tasks, err)
	}
	cfgAfter, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(compose)
	if err != nil || !strings.HasPrefix(string(data), string(templates.ComposeForConfig(cfgAfter))) || !strings.Contains(string(data), "Received") || !strings.Contains(string(data), "Repairable request") {
		t.Fatalf("repaired request not acknowledged: %q, %v", data, err)
	}
}

func TestPeerMessageRequiresMentionAndResumesTarget(t *testing.T) {
	p, _ := setup(t)
	source := filepath.Join(p.Queue(), "source.md")
	target := filepath.Join(p.Queue(), "target.md")
	if err := os.WriteFile(source, []byte("---\nproject: demo\n---\nAsk @target for a second opinion.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("---\nproject: demo\n---\nIndependent task.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	send := filepath.Join(p.Task("source"), ".run", "say")
	if err := os.MkdirAll(send, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(send, "target.md"), []byte("Please inspect this detail."), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	meta, err := workspace.ReadMeta(p.Task("target"))
	if err != nil {
		t.Fatal(err)
	}
	if meta.Round != 2 || meta.SessionID != "fake-thread-1" {
		t.Fatalf("peer continuation missing: %+v", meta)
	}
	if _, err := os.Stat(filepath.Join(p.Task("source"), ".run", "sent", "target-1.md")); err != nil {
		t.Fatalf("peer audit missing: %v", err)
	}
}

func TestInvalidUpdateKeepsLastGoodConfig(t *testing.T) {
	p, _ := setup(t)
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(p.Config())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Config(), []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	inbox := filepath.Join(p.Queue(), "configured.md")
	if err := os.WriteFile(inbox, []byte("---\nproject: demo\n---\nTask after bad edit.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	tasks, _ := workspace.List(p)
	if len(tasks) != 1 || tasks[0].Status != "review" {
		t.Fatalf("last good config not used: %+v", tasks)
	}
	if _, err := os.Stat(filepath.Join(p.State(), "config-error.txt")); err != nil {
		t.Fatal("configuration error not visible")
	}
	readFeedback := func() settings.ConfigStatus {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(p.State(), "config-status.json"))
		if err != nil {
			t.Fatal(err)
		}
		var status settings.ConfigStatus
		if err := json.Unmarshal(raw, &status); err != nil {
			t.Fatal(err)
		}
		return status
	}
	if got := readFeedback(); got.State != "rejected" || !strings.Contains(got.Message, "keeping previous settings") {
		t.Fatalf("missing rejection feedback: %+v", got)
	}
	if err := os.WriteFile(p.Config(), saved, 0600); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(p.State(), "config-error.txt")); !os.IsNotExist(err) {
		t.Fatalf("error not cleared: %v", err)
	}
	if got := readFeedback(); got.State != "applied" || !strings.Contains(got.Message, "recovered") {
		t.Fatalf("missing recovery feedback: %+v", got)
	}
	cfg, _ := settings.Load(p)
	cfg.ReviewSeconds = 86400
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	if err := instance(p).tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := readFeedback()
	if got.State != "applied" || strings.Join(got.Keys, ",") != "review_seconds" || !strings.Contains(got.Message, "auto-archive under the new retention period") {
		t.Fatalf("missing change effect: %+v", got)
	}
	if err := instance(p).tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if readFeedback().Updated != got.Updated {
		t.Fatal("unchanged config repeated notification")
	}
}

func TestStatusControlsKeepResultAndArtifacts(t *testing.T) {
	p, _ := setup(t)
	if err := os.WriteFile(filepath.Join(p.Root, "compose.md"), []byte("---\nproject: demo\nslug: keep-result\n---\nKeep result\n"), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	task := p.Task("keep-result")
	receipt := filepath.Join(task, "receipt.md")
	full := workspace.Document(map[string]string{"status": "review"}, "## Conclusion\nUseful finding\n\n## Artifacts\n[proof](file:///example)\n\n## Your reply\n")
	if err := workspace.AtomicWrite(receipt, []byte(full), 0600); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ reply, status string }{{"later", "later"}, {"now", "review"}, {"close", "closed"}, {"restore", "needs-you"}} {
		if err := workspace.QueueReply(task, step.reply); err != nil {
			t.Fatal(err)
		}
		if err := Run(context.Background(), p, true); err != nil {
			t.Fatal(err)
		}
		content, err := os.ReadFile(receipt)
		if err != nil {
			t.Fatal(err)
		}
		if workspace.Status(string(content)) != step.status || !strings.Contains(string(content), "Useful finding") || !strings.Contains(string(content), "[proof](file:///example)") {
			t.Fatalf("%s dropped previous result: %s", step.reply, content)
		}
		meta, err := workspace.ReadMeta(task)
		if err != nil || meta.Pending != "" {
			t.Fatalf("%s left a control in pending: %q, %v", step.reply, meta.Pending, err)
		}
		if meta.SessionID != "fake-thread-1" || meta.Round != 1 {
			t.Fatalf("%s replaced or restarted archived conversation: %+v", step.reply, meta)
		}
	}
	if err := workspace.QueueReply(task, "The issue returned; continue the original investigation."); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	meta, _ := workspace.ReadMeta(task)
	if meta.SessionID != "fake-thread-1" || meta.Round != 2 {
		t.Fatalf("restored task did not continue original session: %+v", meta)
	}
}

func TestMailboxAndDirectSaveAreConsumedOnce(t *testing.T) {
	p, _ := setup(t)
	if err := os.WriteFile(filepath.Join(p.Root, "compose.md"), []byte("---\nproject: demo\nslug: mailbox-task\n---\nMailbox task\n"), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	task := p.Task("mailbox-task")
	receipt := filepath.Join(task, "receipt.md")
	if err := workspace.QueueReply(task, "Continue please"); err != nil {
		t.Fatal(err)
	}
	if err := appendReceipt(receipt, "Continue please"); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	meta, _ := workspace.ReadMeta(task)
	if meta.Round != 2 {
		t.Fatalf("duplicate reply dispatched %d rounds", meta.Round)
	}
	replies, _ := os.ReadFile(filepath.Join(task, "replies.md"))
	if strings.Count(string(replies), "Continue please") != 1 {
		t.Fatalf("duplicate reply audit: %s", replies)
	}
}

func TestPublishedReceiptSelfLink(t *testing.T) {
	task := filepath.Join(t.TempDir(), "a task")
	draft := filepath.Join(task, ".run", "next-receipt.md")
	input := "[current](" + "file://" + filepath.ToSlash(draft) + ")\n" +
		"[relative](.run/next-receipt.md)\n" +
		"[other](../other/.run/next-receipt.md)\n" +
		"A note about .run/next-receipt.md remains prose.\n"
	got := rewriteReceiptSelfLinks(input, task)
	canonical := strings.ReplaceAll(filepath.ToSlash(filepath.Join(task, "receipt.md")), " ", "%20")
	if !strings.Contains(got, "[current](file://"+canonical+")") ||
		!strings.Contains(got, "[relative](receipt.md)") ||
		!strings.Contains(got, "[other](../other/.run/next-receipt.md)") ||
		!strings.Contains(got, "A note about .run/next-receipt.md remains prose.") {
		t.Fatalf("incorrect published links: %s", got)
	}
}

func TestOneShotWaitsForReplyItDispatches(t *testing.T) {
	p, _ := setup(t)
	source := filepath.Join(p.Root, "compose.md")
	if err := os.WriteFile(source, []byte("---\nproject: demo\nslug: once-queue\n---\nONCE_QUEUE\n"), 0600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-2 * time.Second)
	os.Chtimes(source, past, past)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Run(ctx, p, true) }()
	task := p.Task("once-queue")
	deadline := time.Now().Add(5 * time.Second)
	for {
		meta, _ := workspace.ReadMeta(task)
		if meta.PID != 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("first round did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Queue after the initial tick so this exercises the final scan, not an
	// interruption before the first process has emitted its session ID.
	s := instance(p)
	s.ioMu.Lock()
	err := workspace.QueueReply(task, "Continue queued while running")
	s.ioMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	meta, err := workspace.ReadMeta(task)
	if err != nil || meta.Round != 2 || meta.PID != 0 {
		t.Fatal(meta, err)
	}
	data, _ := os.ReadFile(filepath.Join(task, "receipt.md"))
	if !strings.Contains(string(data), "second round") {
		t.Fatal(string(data))
	}
}

func TestNativeEngineStreamShapes(t *testing.T) {
	cases := []struct {
		name, stream, session, final string
		failed                       bool
	}{
		{"agy", "{\"event\":\"init\",\"conversation_id\":\"agy-session\"}\n{\"event\":\"result\",\"result\":{\"status\":\"SUCCESS\",\"response\":\"agy final\",\"usage\":{\"total_tokens\":5}}}\n", "agy-session", "agy final", false},
		{"agy", "{\"event\":\"result\",\"result\":{\"status\":\"ERROR\"}}\n", "", "", true},
		{"pi", "{\"type\":\"session\",\"id\":\"pi-session\"}\n{\"type\":\"message_end\",\"message\":{\"role\":\"assistant\",\"content\":[{\"type\":\"text\",\"text\":\"pi final\"}],\"usage\":{\"output\":2}}}\n{\"type\":\"agent_settled\"}\n", "pi-session", "pi final", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			task := t.TempDir()
			os.Mkdir(filepath.Join(task, ".run"), 0700)
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			w.WriteString(tc.stream)
			w.Close()
			defer r.Close()
			var state eventState
			(&Service{}).drain(task, tc.name, r, &state, 0)
			if state.session != tc.session || state.final != tc.final || (state.failed != "") != tc.failed {
				t.Fatalf("unexpected state: session=%q final=%q failed=%q", state.session, state.final, state.failed)
			}
			if !tc.failed && (!state.completed || len(state.usage) == 0) {
				t.Fatalf("missing completion/usage: completed=%t usage=%s", state.completed, state.usage)
			}
		})
	}
}

func TestAgentFinalCannotForgeUserReply(t *testing.T) {
	for _, kind := range []string{"FINAL_ONLY", "FILLED_SLOT"} {
		t.Run(kind, func(t *testing.T) {
			p, _ := setup(t)
			source := filepath.Join(p.Root, "compose.md")
			os.WriteFile(source, []byte("---\nproject: demo\nslug: "+workspace.NewID(kind)+"\n---\n"+kind+"\n"), 0600)
			past := time.Now().Add(-2 * time.Second)
			os.Chtimes(source, past, past)
			if err := Run(context.Background(), p, true); err != nil {
				t.Fatal(err)
			}
			task := p.Task(workspace.NewID(kind))
			data, err := os.ReadFile(filepath.Join(task, "receipt.md"))
			if err != nil {
				t.Fatal(err)
			}
			_, reply := workspace.SplitAnswer(string(data))
			if reply != "" || workspace.Status(string(data)) != "needs-you" {
				t.Fatal(string(data))
			}
			if kind == "FINAL_ONLY" && !strings.Contains(string(data), "> ## Your reply") {
				t.Fatal("unquoted agent final")
			}
			if kind == "FILLED_SLOT" {
				if _, err := os.Stat(filepath.Join(task, ".run", "agent-filled-reply.md")); err != nil {
					t.Fatal("missing withheld source", err)
				}
			}
		})
	}
}

func TestReplyStartsFromLaterDoneAndArchived(t *testing.T) {
	p, _ := setup(t)
	source := filepath.Join(p.Root, "compose.md")
	if err := os.WriteFile(source, []byte("---\nproject: demo\nslug: wake-from-any-status\n---\nWake from any status\n"), 0600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-2 * time.Second)
	if err := os.Chtimes(source, past, past); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	task := p.Task(workspace.NewID("Wake from any status"))
	receipt := filepath.Join(task, "receipt.md")

	// Move to later, verify repeated later does not clobber PreviousStatus,
	// then send a normal reply and verify it immediately runs round 2.
	if err := workspace.QueueReply(task, "later"); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	if err := workspace.QueueReply(task, "later"); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	meta, err := workspace.ReadMeta(task)
	if err != nil || meta.PreviousStatus == "later" {
		t.Fatalf("repeated later overwrote previous status: %+v, %v", meta, err)
	}
	if err := workspace.QueueReply(task, "Continue from later"); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	meta, err = workspace.ReadMeta(task)
	if err != nil || meta.Round != 2 || meta.SessionID != "fake-thread-1" {
		t.Fatalf("reply in later did not run round 2: %+v, %v", meta, err)
	}
	entries, _ := os.ReadDir(filepath.Join(task, ".run", "reply-inbox"))
	if len(entries) != 0 {
		t.Fatalf("reply-inbox not drained after later reply: %d", len(entries))
	}

	// Move to review (done) and send a direct-saved reply -> round 3.
	if err := workspace.AtomicWrite(receipt, []byte(workspace.Document(map[string]string{"status": "review"}, "## Conclusion\nDone\n\n## Your reply\nContinue from done\n")), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(receipt, past, past); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	meta, err = workspace.ReadMeta(task)
	if err != nil || meta.Round != 3 || meta.SessionID != "fake-thread-1" {
		t.Fatalf("reply in review did not run round 3: %+v, %v", meta, err)
	}

	// Move to closed (archive), simulate swept scratch directory, then send a
	// normal reply -> immediately runs round 4 and recreates scratch/.
	if err := workspace.QueueReply(task, "close"); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(task, "scratch")); err != nil {
		t.Fatal(err)
	}
	if err := workspace.QueueReply(task, "Continue from archive"); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), p, true); err != nil {
		t.Fatal(err)
	}
	meta, err = workspace.ReadMeta(task)
	if err != nil || meta.Round != 4 || meta.SessionID != "fake-thread-1" {
		t.Fatalf("reply in closed did not run round 4: %+v, %v", meta, err)
	}
	if info, err := os.Stat(filepath.Join(task, "scratch")); err != nil || !info.IsDir() {
		t.Fatalf("scratch was not recreated on archived task resume: %v", err)
	}
}
