package runner

import (
	"context"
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

func TestMatchDeterministicProjectAndTemporaryPath(t *testing.T) {
	ws := t.TempDir()
	parentDir := filepath.Join(t.TempDir(), "acme")
	childDir := filepath.Join(parentDir, "billing-api")
	inboxDir := filepath.Join(t.TempDir(), "inbox-repo")
	tempDir := t.TempDir()
	for _, d := range []string{parentDir, childDir, inboxDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := settings.Defaults()
	cfg.Projects = map[string]string{
		"acme":        parentDir,
		"billing-api": childDir,
		"inbox":       inboxDir,
	}

	// Path mention with nested projects picks deepest.
	if got := matchDeterministicProject(ws, cfg, "Inspect "+filepath.Join(childDir, "README.md")); got != "billing-api" {
		t.Fatalf("nested path match: got %q, want billing-api", got)
	}
	// Unique token match.
	if got := matchDeterministicProject(ws, cfg, "Fix bug in billing-api email flow"); got != "billing-api" {
		t.Fatalf("token match: got %q, want billing-api", got)
	}
	// CJK-adjacent and hyphen-stripped compact token match.
	cfg.Projects["j-ai"] = filepath.Join(parentDir, "j-ai")
	cfg.Projects["j-ai-feedback"] = filepath.Join(parentDir, "j-ai-feedback")
	if got := matchDeterministicProject(ws, cfg, "最近j-ai的CI变严格了"); got != "j-ai" {
		t.Fatalf("CJK-adjacent match: got %q, want j-ai", got)
	}
	if got := matchDeterministicProject(ws, cfg, "最近JAI的CI变严格了"); got != "j-ai" {
		t.Fatalf("compact hyphenless match: got %q, want j-ai", got)
	}
	if got := matchDeterministicProject(ws, cfg, "排查j-ai-feedback工单同步"); got != "j-ai-feedback" {
		t.Fatalf("hyphenated sibling match: got %q, want j-ai-feedback", got)
	}
	if got := matchDeterministicProject(ws, cfg, "Inspect ajai metrics"); got != "" {
		t.Fatalf("partial ASCII substring must not match, got %q", got)
	}
	// Ambiguous token match returns empty to defer to L2 classifier.
	if got := matchDeterministicProject(ws, cfg, "Compare billing-api and inbox routing"); got != "" {
		t.Fatalf("ambiguous match should return empty, got %q", got)
	}

	// resolveProjectDir: empty -> workspace root, absolute path -> temp dir.
	if dir, err := resolveProjectDir(ws, cfg, ""); err != nil || dir != ws {
		t.Fatalf("empty project should resolve to workspace root, got %q err=%v", dir, err)
	}
	if dir, err := resolveProjectDir(ws, cfg, tempDir); err != nil || dir != tempDir {
		t.Fatalf("temp abs path should resolve directly, got %q err=%v", dir, err)
	}
	if workspace.NormalizeProject(tempDir) != workspace.DefaultProjectDir {
		t.Fatalf("temp abs path should archive to _general")
	}
}

func TestMatchDeterministicProjectIgnoresHomeDirAndUsernameTokens(t *testing.T) {
	fakeHome := filepath.Join(t.TempDir(), "alice")
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)

	downloadsFile := filepath.Join(fakeHome, "Downloads", "vietnam-emails", "thread.eml")
	jaiDir := filepath.Join(fakeHome, "pro", "j-ai")
	aliasDir := filepath.Join(fakeHome, "pro", "alice")
	usersDir := filepath.Join(fakeHome, "pro", "users")
	for _, d := range []string{filepath.Dir(downloadsFile), jaiDir, aliasDir, usersDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}

	cfg := settings.Defaults()
	cfg.Projects = map[string]string{
		"home":  fakeHome,
		"mac":   fakeHome,
		"j-ai":  jaiDir,
		"alice": aliasDir,
		"users": usersDir,
	}

	// Pasting a local path under $HOME (e.g. Downloads) must never L1-match
	// a project pointing at $HOME or sharing the OS username / "users" segment.
	body := "[" + downloadsFile + "](vscode://file" + filepath.ToSlash(downloadsFile) + ")\nTranslate these Vietnam emails to bilingual HTML"
	if got := matchDeterministicProject("", cfg, body); got != "" {
		t.Fatalf("Downloads path under $HOME should defer to L2, got %q", got)
	}

	// Explicit mention of a real project token still matches unambiguously.
	if got := matchDeterministicProject("", cfg, "Review "+downloadsFile+" for j-ai"); got != "j-ai" {
		t.Fatalf("explicit project token alongside Downloads path: got %q, want j-ai", got)
	}

	// Explicit mention of a real project path still matches unambiguously.
	if got := matchDeterministicProject("", cfg, "Inspect "+filepath.Join(jaiDir, "README.md")); got != "j-ai" {
		t.Fatalf("explicit project path under $HOME: got %q, want j-ai", got)
	}
}

func TestMatchDeterministicProjectIgnoresWorkspaceAndAttachmentPaths(t *testing.T) {
	fakeHome := filepath.Join(t.TempDir(), "alice")
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)

	wsRoot := filepath.Join(fakeHome, "inbox")
	inboxRepo := filepath.Join(fakeHome, "pro", "inbox")
	jaiRepo := filepath.Join(fakeHome, "pro", "j-ai")
	kbRepo := filepath.Join(fakeHome, "pro", "kb-portal")
	for _, d := range []string{wsRoot, inboxRepo, jaiRepo, kbRepo} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}

	cfg := settings.Defaults()
	cfg.Projects = map[string]string{
		"inbox":     inboxRepo,
		"j-ai":      jaiRepo,
		"kb-portal": kbRepo,
	}

	// Pasted long text / image links in new.md (.inbox/queue/.attachments/...) must not hijack to "inbox".
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{
			name: "pasted text attachment defers to L2",
			body: "[pasted-text.txt](.inbox/queue/.attachments/4e2b1a57-pasted-text.txt)\n看下这个报错是什么原因呢",
			want: "",
		},
		{
			name: "pasted screenshot defers to L2",
			body: "![image.png](.inbox/queue/.attachments/d93b23fc-image.png)\ndev的kb portal报错了",
			want: "",
		},
		{
			name: "cross-task link under workspace root defers to L2",
			body: "[" + filepath.Join(wsRoot, "doing", "daily-review-20261222.md") + "](vscode://file" + filepath.ToSlash(filepath.Join(wsRoot, "doing", "daily-review-20261222.md")) + ")\n帮我修一下里面的问题",
			want: "",
		},
		{
			name: "tilde workspace link defers to L2",
			body: "~/inbox/done/vietnam-emails.md 看下这个邮件",
			want: "",
		},
		{
			name: "workspace root in terminal resume snippet defers to L2",
			body: "cd '" + wsRoot + "' && 'agy' --conversation 'abc-123'\n帮我排查一下",
			want: "",
		},
		{
			name: "pasted attachment with explicit other project token matches that project",
			body: "[pasted-text.txt](.inbox/queue/.attachments/4e2b1a57-pasted-text.txt)\n排查 j-ai 回调冲突",
			want: "j-ai",
		},
		{
			name: "real inbox repo path still matches inbox",
			body: "修复 " + filepath.Join(inboxRepo, "internal", "runner", "routing.go"),
			want: "inbox",
		},
		{
			name: "explicit prose mention of inbox still matches inbox",
			body: "把 inbox 的插件快捷键优化一下",
			want: "inbox",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := matchDeterministicProject(wsRoot, cfg, tc.body); got != tc.want {
				t.Fatalf("got %q, want %q for body %q", got, tc.want, tc.body)
			}
		})
	}
}

func TestPreStartRoutingWaitsAndDispatchesInTargetCWD(t *testing.T) {
	p, _ := setup(t)
	cfg, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	targetDir := t.TempDir()
	cfg.Projects = map[string]string{
		"alpha": t.TempDir(),
		"beta":  targetDir,
	}
	// Build a fast classifier that routes to "beta" once released.
	src := filepath.Join(p.Root, "router.go")
	bin := filepath.Join(p.Root, "router")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	const program = `package main
import("fmt";"os";"path/filepath";"time")
func main(){
  for { if _, e := os.Stat(filepath.Join(os.Getenv("INBOX_ROUTE_GATE"), "go")); e == nil { break }; time.Sleep(10*time.Millisecond) }
  fmt.Print("{\"response\":\"{\\\"slug\\\":\\\"fix-beta-flow\\\",\\\"project\\\":\\\"beta\\\"}\"}")
}`
	if err := os.WriteFile(src, []byte(program), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("go", "build", "-o", bin, src).CombinedOutput(); err != nil {
		t.Fatalf("build router: %v %s", err, out)
	}
	t.Setenv("INBOX_ROUTE_GATE", p.Root)
	cfg.DefaultExecutor = "agy"
	cfg.Engines["agy"] = settings.Engine{Command: bin}
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}

	input := filepath.Join(p.Root, "new.md")
	if err := os.WriteFile(input, []byte("---\nproject: auto\nengine: codex\n---\nInvestigate the customer webhook failure\n"), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-3 * time.Second)
	_ = os.Chtimes(input, old, old)

	ctx, cancel := context.WithCancel(context.Background())
	s := instance(p)
	defer func() { cancel(); s.stopAndDrain() }()

	if err := s.tick(ctx); err != nil {
		t.Fatal(err)
	}
	tasks, err := workspace.List(p)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("expected 1 task, got %d err=%v", len(tasks), err)
	}
	// Must stay queued and NOT dispatch Round 1 before routing completes.
	meta, _ := workspace.ReadMeta(tasks[0].Path)
	if meta.Round != 0 || !meta.Queued || meta.Naming == nil || !meta.Naming.Project {
		t.Fatalf("task should wait for pre-start routing before round 1: %+v", meta)
	}

	// Release router -> next tick applies "beta" and dispatches Round 1 in targetDir.
	if err := os.WriteFile(filepath.Join(p.Root, "go"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for {
		if err := s.tick(ctx); err != nil {
			t.Fatal(err)
		}
		meta, _ = workspace.ReadMeta(tasks[0].Path)
		if meta.Round >= 1 && meta.Project == "beta" && meta.ActiveProject == "beta" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for routed round 1: %+v", meta)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestActiveProjectSwitchResetsSessionOnResume(t *testing.T) {
	p, _ := setup(t)
	cfg, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	otherDir := t.TempDir()
	cfg.Projects["other"] = otherDir
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	taskDir := p.Task("switch-proj")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	meta := workspace.Meta{
		Project:       "other",
		ActiveProject: "demo",
		Engine:        "codex",
		SessionID:     "old-session-123",
		Round:         1,
	}
	if err := workspace.WriteMeta(taskDir, meta); err != nil {
		t.Fatal(err)
	}
	s := instance(p)
	target, err := s.resolveDispatchTarget(cfg, taskDir, "follow up", true)
	if err != nil {
		t.Fatal(err)
	}
	if target.resume || target.meta.SessionID != "" || !target.projectSwitched {
		t.Fatalf("expected session reset on project switch, got resume=%v session=%q switched=%v", target.resume, target.meta.SessionID, target.projectSwitched)
	}
	if target.project != otherDir {
		t.Fatalf("expected target dir %q, got %q", otherDir, target.project)
	}
}

func TestPreRouteTimeoutFallsBackToWorkspaceRoot(t *testing.T) {
	prev := preRouteTimeout
	preRouteTimeout = 50 * time.Millisecond
	t.Cleanup(func() { preRouteTimeout = prev })

	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	taskDir := p.Task("timeout-task")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	meta := workspace.Meta{
		Queued: true,
		Naming: &workspace.PendingNaming{
			Project:   true,
			StartedAt: time.Now().Add(-200 * time.Millisecond).Format(time.RFC3339Nano),
		},
	}
	if err := workspace.WriteMeta(taskDir, meta); err != nil {
		t.Fatal(err)
	}
	s := instance(p)
	if err := s.handlePreRouteTimeout(workspace.Task{ID: "timeout-task", Path: taskDir}, &meta, filepath.Join(taskDir, "request.md"), ""); err != nil {
		t.Fatal(err)
	}
	updated, err := workspace.ReadMeta(taskDir)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Naming == nil || updated.Naming.BlocksStart() || !updated.Naming.Project || updated.Project != "" {
		t.Fatalf("expected timeout fallback to release start while keeping late project backfill, got %+v", updated)
	}
	_ = strings.TrimSpace("")
}

func TestPlanIntakeNamingUsesLLMByDefaultAndFallsBackWithoutClassifier(t *testing.T) {
	cfg := settings.Defaults()
	cfg.Projects = map[string]string{"inbox": "/tmp/inbox"}

	cases := []struct {
		name         string
		cfg          settings.Config
		body         string
		source       string
		title        string
		explicitSlug string
		compose      bool
		wantNeedSlug bool
		wantTitle    string
	}{
		{
			name:         "compose short CJK with single ASCII word uses LLM slug",
			cfg:          cfg,
			body:         "inbox的命名是出问题了吗？怎么现在命名都一个单词了",
			source:       "/ws/new.md",
			title:        "inbox的命名是出问题了吗？怎么现在命名都一个单词了",
			compose:      true,
			wantNeedSlug: true,
		},
		{
			name:         "compose short English sentence uses LLM slug",
			cfg:          cfg,
			body:         "Fix login bug",
			source:       "/ws/new.md",
			title:        "Fix login bug",
			compose:      true,
			wantNeedSlug: true,
		},
		{
			name:         "API anonymous queue file uses LLM slug",
			cfg:          cfg,
			body:         "Review app design",
			source:       "/ws/.inbox/queue/request-0123456789ab.md",
			title:        "request-0123456789ab",
			compose:      false,
			wantNeedSlug: true,
		},
		{
			name:         "explicit slug skips LLM slug",
			cfg:          cfg,
			body:         "inbox的命名是出问题了吗",
			source:       "/ws/new.md",
			title:        "fix-inbox-naming",
			explicitSlug: "fix-inbox-naming",
			compose:      true,
			wantNeedSlug: false,
			wantTitle:    "fix-inbox-naming",
		},
		{
			name:         "named queue file preserves filename",
			cfg:          cfg,
			body:         "An independent request",
			source:       "/ws/.inbox/queue/good-request.md",
			title:        "good-request",
			compose:      false,
			wantNeedSlug: false,
			wantTitle:    "good-request",
		},
		{
			name: "unsupported classifier falls back to direct title",
			cfg: func() settings.Config {
				c := settings.Defaults()
				c.DefaultExecutor = "unsupported-engine"
				return c
			}(),
			body:         "Fix login bug",
			source:       "/ws/new.md",
			title:        "Fix login bug",
			compose:      true,
			wantNeedSlug: false,
			wantTitle:    "Fix login bug",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fm := map[string]string{"project": "inbox"}
			gotTitle, _, naming := planIntakeNaming("/ws", tc.cfg, fm, tc.body, tc.source, tc.title, tc.explicitSlug, "", tc.compose, false)
			if tc.wantNeedSlug {
				if naming == nil || !naming.Slug {
					t.Fatalf("expected PendingNaming.Slug=true, got %+v", naming)
				}
				if !strings.HasPrefix(gotTitle, "pending-") {
					t.Fatalf("expected pending-* placeholder title, got %q", gotTitle)
				}
				return
			}
			if naming != nil && naming.Slug {
				t.Fatalf("expected no LLM slug naming, got %+v", naming)
			}
			if gotTitle != tc.wantTitle {
				t.Fatalf("title = %q, want %q", gotTitle, tc.wantTitle)
			}
		})
	}
}
