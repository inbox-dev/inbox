package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func setupTestWorkspace(t *testing.T) workspace.Paths {
	t.Helper()
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Language = "en"
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	taskDir := p.Task("demo-task")
	if err := workspace.AtomicWrite(filepath.Join(taskDir, "request.md"), []byte("Fix the login flow\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := workspace.AtomicWrite(filepath.Join(taskDir, "receipt.md"), []byte(workspace.Receipt("needs-you", "en", "Ready for your decision.")), 0644); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteMeta(taskDir, workspace.Meta{Title: "Login fix", Engine: "codex", Model: "gpt-5", Round: 1}); err != nil {
		t.Fatal(err)
	}
	if err := workspace.AtomicWrite(filepath.Join(taskDir, ".run", "progress.log"), []byte("line 1\nline 2\nline 3\n"), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestServiceCoreOperationsAndCASConflict(t *testing.T) {
	p := setupTestWorkspace(t)
	broker := NewBroker()
	svc := NewService(p, broker)

	ws, err := svc.Workspace()
	if err != nil || ws.ProtocolVersion != ProtocolVersion || ws.Language != "en" {
		t.Fatalf("unexpected workspace: %+v err=%v", ws, err)
	}

	tasks, err := svc.ListTasks("")
	if err != nil || len(tasks) != 1 || tasks[0].ID != "demo-task" || tasks[0].Title != "Login fix" {
		t.Fatalf("unexpected tasks: %+v err=%v", tasks, err)
	}

	receipt, err := svc.GetReceipt("demo-task")
	if err != nil || receipt.Status != "needs-you" || receipt.Version == "" || receipt.Answer != "" {
		t.Fatalf("unexpected receipt: %+v err=%v", receipt, err)
	}

	// Valid CAS reply succeeds and deduplicates on repeat.
	replyRes, err := svc.SubmitReply("demo-task", SubmitReplyRequest{Text: "Proceed with option A", ExpectedVersion: receipt.Version})
	if err != nil || replyRes.State != "queued" || replyRes.Duplicate {
		t.Fatalf("unexpected reply result: %+v err=%v", replyRes, err)
	}
	dupRes, err := svc.SubmitReply("demo-task", SubmitReplyRequest{Text: "Proceed with option A", ExpectedVersion: receipt.Version})
	if err != nil || !dupRes.Duplicate {
		t.Fatalf("expected duplicate queued reply, got: %+v err=%v", dupRes, err)
	}

	// Stale expected_version returns ErrConflict.
	if _, err := svc.SubmitReply("demo-task", SubmitReplyRequest{Text: "Stale", ExpectedVersion: "deadbeef"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict for stale version, got: %v", err)
	}

	// Action validation (English-only actions, including keep).
	if _, err := svc.PerformAction("demo-task", ActionRequest{Action: "invalid"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for invalid action, got: %v", err)
	}
	if _, err := svc.PerformAction("demo-task", ActionRequest{Action: "存底"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for Chinese action alias, got: %v", err)
	}
	actRes, err := svc.PerformAction("demo-task", ActionRequest{Action: "later", ExpectedVersion: receipt.Version})
	if err != nil || actRes.State != "queued" {
		t.Fatalf("unexpected action result: %+v err=%v", actRes, err)
	}
	keepRes, err := svc.PerformAction("demo-task", ActionRequest{Action: "keep", ExpectedVersion: receipt.Version})
	if err != nil || keepRes.State != "queued" {
		t.Fatalf("unexpected keep action result: %+v err=%v", keepRes, err)
	}

	// Progress tailing.
	prog, err := svc.GetProgress("demo-task", 2)
	if err != nil || len(prog.Lines) != 2 || prog.Lines[0] != "line 2" || prog.Lines[1] != "line 3" || !prog.Truncated {
		t.Fatalf("unexpected progress: %+v err=%v", prog, err)
	}

	// Attachments emit standard relative links (no vscode://).
	att, err := svc.CreateAttachment("demo-task", AttachmentInput{
		Name:          "shot.png",
		ContentBase64: base64.StdEncoding.EncodeToString([]byte("fake-png")),
	})
	if err != nil || !strings.HasPrefix(att.Markdown, "![shot.png](attachments/") || strings.Contains(att.Markdown, "vscode://") {
		t.Fatalf("unexpected attachment: %+v err=%v", att, err)
	}

	// Link resolution handles relative path with line range, task receipt, and web URL.
	sourceReceipt := filepath.Join(p.Task("demo-task"), "receipt.md")
	resolvedFile, err := svc.ResolveLink(ResolveLinkRequest{Href: att.RelativePath + "#L1-L2", Source: sourceReceipt})
	if err != nil || resolvedFile.Kind != "file" || resolvedFile.Line != 1 || resolvedFile.EndLine != 2 {
		t.Fatalf("unexpected resolved file link: %+v err=%v", resolvedFile, err)
	}
	resolvedTask, err := svc.ResolveLink(ResolveLinkRequest{Href: "receipt.md", Source: sourceReceipt})
	if err != nil || resolvedTask.Kind != "task" || resolvedTask.TaskID != "demo-task" {
		t.Fatalf("unexpected resolved task link: %+v err=%v", resolvedTask, err)
	}
	resolvedWeb, err := svc.ResolveLink(ResolveLinkRequest{Href: "https://example.com/docs"})
	if err != nil || resolvedWeb.Kind != "web" {
		t.Fatalf("unexpected resolved web link: %+v err=%v", resolvedWeb, err)
	}

	// Submit new task with attachment.
	subRes, err := svc.SubmitTask(SubmitTaskRequest{
		Text:    "Build client protocol",
		Project: "inbox",
		Attachments: []AttachmentInput{{
			Name:          "notes.txt",
			ContentBase64: base64.StdEncoding.EncodeToString([]byte("hello")),
		}},
	})
	if err != nil || subRes.State != "written" {
		t.Fatalf("unexpected submit result: %+v err=%v", subRes, err)
	}
	rawSub, err := os.ReadFile(subRes.Path)
	if err != nil || !strings.Contains(string(rawSub), "Build client protocol") || !strings.Contains(string(rawSub), "[notes.txt](") {
		t.Fatalf("unexpected submitted task file: %s err=%v", rawSub, err)
	}
}

func TestHTTPServerAuthRESTAndSSE(t *testing.T) {
	p := setupTestWorkspace(t)
	broker := NewBroker()
	srv, err := Start(p, broker, ServerOptions{ForceTCP: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Close(ctx)
	}()

	info, err := Discover(p)
	if err != nil || info.Transport != "tcp" || info.Token == "" {
		t.Fatalf("unexpected endpoint info: %+v err=%v", info, err)
	}

	// Unauthorized request must fail with 401.
	resp, err := http.Get(info.URL + "/v1/tasks")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", resp.StatusCode)
	}

	// Authorized GET /v1/tasks succeeds.
	req, _ := http.NewRequest(http.MethodGet, info.URL+"/v1/tasks", nil)
	req.Header.Set("Authorization", "Bearer "+info.Token)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	var payload struct {
		Tasks []TaskSummary `json:"tasks"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil || len(payload.Tasks) != 1 {
		t.Fatalf("unexpected tasks payload: %+v err=%v", payload, err)
	}

	// Authorized POST /v1/tasks/demo-task/replies with stale version returns 409.
	body := bytes.NewBufferString(`{"text":"hi","expected_version":"wrong"}`)
	postReq, _ := http.NewRequest(http.MethodPost, info.URL+"/v1/tasks/demo-task/replies", body)
	postReq.Header.Set("Authorization", "Bearer "+info.Token)
	postResp, err := http.DefaultClient.Do(postReq)
	if err != nil {
		t.Fatal(err)
	}
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 conflict, got %d", postResp.StatusCode)
	}

	// SSE stream receives workspace.ready and live broker events.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	evReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, info.URL+"/v1/events", nil)
	evReq.Header.Set("Authorization", "Bearer "+info.Token)
	evResp, err := http.DefaultClient.Do(evReq)
	if err != nil {
		t.Fatal(err)
	}
	defer evResp.Body.Close()
	scanner := bufio.NewScanner(evResp.Body)
	readEvent := func() Event {
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "data:") {
				var ev Event
				if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &ev); err == nil {
					return ev
				}
			}
		}
		t.Fatalf("stream ended early: %v", scanner.Err())
		return Event{}
	}
	first := readEvent()
	if first.Type != "workspace.ready" {
		t.Fatalf("expected workspace.ready, got %+v", first)
	}
	broker.Emit("receipt.published", "demo-task", "review", "done", nil)
	second := readEvent()
	if second.Type != "receipt.published" || second.TaskID != "demo-task" || second.Status != "review" {
		t.Fatalf("unexpected live event: %+v", second)
	}
}

func TestFileURIToPathCrossPlatform(t *testing.T) {
	gotWin, err := fileURIToPathForOS("file:///C:/Users/Alice%20Smith/inbox/receipt.md", "windows")
	if err != nil || gotWin != `C:\Users\Alice Smith\inbox\receipt.md` {
		t.Fatalf("windows file URI = %q, err=%v", gotWin, err)
	}
	gotUnix, err := fileURIToPathForOS("file:///tmp/a%20b/receipt.md", "darwin")
	if err != nil || gotUnix != filepath.Clean("/tmp/a b/receipt.md") {
		t.Fatalf("unix file URI = %q, err=%v", gotUnix, err)
	}
	if _, err := fileURIToPathForOS("file://remote-host/share/a.md", "windows"); err == nil {
		t.Fatal("accepted remote file URI host")
	}
}
