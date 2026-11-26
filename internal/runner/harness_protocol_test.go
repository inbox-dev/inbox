package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestCleanRequestForPromptStripsAllFrontmatter(t *testing.T) {
	req := "---\neffort: \"high\"\nengine: \"agy\"\nmodel: \"gemini-4-neon\"\nproject: \"auto\"\ngoal: \"q4-launch\"\n---\n帮我看下测试环境的成本变化\n"
	got := cleanRequestForPrompt([]byte(req))
	want := "帮我看下测试环境的成本变化"
	if got != want {
		t.Fatalf("cleanRequestForPrompt = %q, want %q", got, want)
	}
}

func TestCleanRequestForPromptPreservesPlainTextAndMalformedFrontmatter(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "plain text",
			in:   "just do it\n",
			want: "just do it",
		},
		{
			name: "markdown horizontal rules",
			in:   "---\nfirst paragraph without colon\n---\nsecond paragraph\n",
			want: "---\nfirst paragraph without colon\n---\nsecond paragraph",
		},
		{
			name: "unclosed separator",
			in:   "---\nproject: auto\nno closing fence\n",
			want: "---\nproject: auto\nno closing fence",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := cleanRequestForPrompt([]byte(tc.in)); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBuildPromptNativeProtocolIsWYSIWYGAndFallbackCarriesGoal(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	taskDir := p.Task("demo-task")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteMeta(taskDir, workspace.Meta{Project: "demo", Goal: "ship-v2"}); err != nil {
		t.Fatal(err)
	}
	s := instance(p)
	cfg := settings.Defaults()
	raw := []byte("---\neffort: \"high\"\nengine: \"agy\"\nmodel: \"gemini-4-neon\"\nproject: \"auto\"\ngoal: \"ship-v2\"\n---\n第一行\n\n第二行\n")

	native := s.buildPrompt(taskDir, raw, "", false, true, cfg)
	if native != "第一行\n\n第二行\n" {
		t.Fatalf("native prompt leaked frontmatter or altered text: %q", native)
	}

	fallback := s.buildPrompt(taskDir, raw, "", false, false, cfg)
	if !strings.Contains(fallback, "GOAL=ship-v2\n") {
		t.Fatalf("fallback prompt missing GOAL binding: %q", fallback)
	}
	if strings.Contains(fallback, "effort:") || strings.Contains(fallback, "engine:") || strings.Contains(fallback, "model:") {
		t.Fatalf("fallback prompt leaked runner frontmatter: %q", fallback)
	}
	if !strings.HasSuffix(fallback, "\n\n第一行\n\n第二行\n") {
		t.Fatalf("fallback prompt did not preserve exact user body: %q", fallback)
	}
}

func TestHandleHookSessionStartIncludesGoalWhenSet(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Root, "AGENTS.md"), []byte("rules\n"), 0644); err != nil {
		t.Fatal(err)
	}
	taskDir := p.Task("hook-task")
	t.Setenv("INBOX_WORKSPACE", p.Root)
	t.Setenv("INBOX_TASK_DIR", taskDir)
	t.Setenv("INBOX_LANGUAGE", "zh")
	t.Setenv("INBOX_GOAL", "ship-v2")

	var out bytes.Buffer
	if err := HandleHook(p, "session-start", strings.NewReader("{}"), &out); err != nil {
		t.Fatal(err)
	}
	var payload struct {
		InjectSteps []struct {
			SystemMessage struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
		} `json:"injectSteps"`
	}
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal hook output: %v (%s)", err, out.String())
	}
	if len(payload.InjectSteps) != 1 {
		t.Fatalf("expected 1 inject step, got %d", len(payload.InjectSteps))
	}
	msg := payload.InjectSteps[0].SystemMessage.SystemMessage
	if !strings.Contains(msg, "GOAL=ship-v2") {
		t.Fatalf("session-start systemMessage missing GOAL: %q", msg)
	}
}

func TestClassifyOnceStripsFrontmatterFromPrompt(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	capturedPath := filepath.Join(p.Root, "captured-prompt.txt")
	fake := filepath.Join(p.Root, "fake-agy-classifier.go")
	const source = `package main
import("fmt";"os")
func main(){
	args := os.Args[1:]
	for i, a := range args {
		if a == "-p" && i+1 < len(args) {
			_ = os.WriteFile(os.Getenv("CAPTURE_PATH"), []byte(args[i+1]), 0600)
		}
	}
	fmt.Print("{\"response\":\"{\\\"slug\\\":\\\"check-cost-spike\\\",\\\"project\\\":\\\"design\\\"}\"}")
}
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
	t.Setenv("CAPTURE_PATH", capturedPath)
	cfg := settings.Defaults()
	cfg.DefaultExecutor = "agy"
	cfg.Projects = map[string]string{"design": p.Root}
	engine := cfg.Engines["agy"]
	engine.Command = binary
	cfg.Engines["agy"] = engine

	raw := "---\neffort: \"high\"\nengine: \"agy\"\nmodel: \"gemini-4-neon\"\nproject: \"auto\"\n---\n查一下测试环境成本\n"
	got, err := classifyOnce(context.Background(), p, cfg, raw, true, true)
	if err != nil || got.Slug != "check-cost-spike" || got.Project != "design" {
		t.Fatalf("classifyOnce: %+v, err=%v", got, err)
	}
	captured, err := os.ReadFile(capturedPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(captured), "effort:") || strings.Contains(string(captured), "gemini-4-neon") {
		t.Fatalf("classifier prompt leaked frontmatter: %q", string(captured))
	}
	if !strings.Contains(string(captured), "<<<\n查一下测试环境成本\n>>>") {
		t.Fatalf("classifier prompt missing clean user body: %q", string(captured))
	}
}

func TestQuoteHookArgCrossPlatform(t *testing.T) {
	if got := quoteHookArg("/Users/alice/my inbox/bin", "darwin"); got != `'/Users/alice/my inbox/bin'` {
		t.Fatalf("unix quote mismatch: %q", got)
	}
	if got := quoteHookArg("it's", "linux"); got != `'it'\''s'` {
		t.Fatalf("unix single-quote escape mismatch: %q", got)
	}
	if got := quoteHookArg(`C:\Program Files\inbox\inbox.exe`, "windows"); got != `"C:\Program Files\inbox\inbox.exe"` {
		t.Fatalf("windows quote mismatch: %q", got)
	}
	if got := quoteHookArg(`C:\inbox\`, "windows"); got != `"C:\inbox\\"` {
		t.Fatalf("windows trailing backslash mismatch: %q", got)
	}
}
