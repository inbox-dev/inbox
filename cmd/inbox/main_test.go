package main

import (
	"bytes"
	"encoding/json"
	"github.com/inbox-dev/inbox/internal/lock"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigStatusRequiresAcknowledgedFile(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := settings.Save(p, settings.Defaults()); err != nil {
		t.Fatal(err)
	}
	_, hash, err := settings.LoadSnapshot(p)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(settings.ConfigStatus{State: "applied", SourceHash: hash, Message: "Accepted"})
	if err := workspace.AtomicWrite(filepath.Join(p.State(), "config-status.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	guard, err := lock.Acquire(filepath.Join(p.State(), "watcher.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer guard.Close()
	check := func(want string) {
		t.Helper()
		out := new(bytes.Buffer)
		if err := run([]string{"--workspace", p.Root, "status"}, strings.NewReader(""), out, out); err != nil {
			t.Fatal(err)
		}
		var got map[string]any
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got["config_state"] != want {
			t.Fatalf("expected %s: %s", want, out.String())
		}
	}
	check("applied")
	if err := os.WriteFile(p.Config(), []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	check("pending")
}

func TestInitConfigAndReply(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspace")
	project := t.TempDir()
	out := new(bytes.Buffer)
	call := func(args ...string) error {
		return run(append([]string{"--workspace", root}, args...), strings.NewReader(""), out, out)
	}
	if err := call("init", "--yes", "--knowledge", "--project", project); err != nil {
		t.Fatal(err)
	}
	if err := call("config", "set", "engines.codex.skills", `["test-skill"]`); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "publish before the next round") || !strings.Contains(out.String(), "Inbox is stopped") {
		t.Fatalf("configuration effect missing: %s", out.String())
	}
	cfg, err := settings.Load(workspace.New(root))
	if err != nil || cfg.Language != "en" || len(cfg.Engines["codex"].Skills) != 1 || !cfg.Plugins["dreaming"].Enabled {
		t.Fatal(cfg, err)
	}
	before, _ := os.ReadFile(filepath.Join(root, "settings", "config.json"))
	if err := call("config", "set", "nonsense.path", "value"); err == nil {
		t.Fatal("unknown setting accepted")
	}
	after, _ := os.ReadFile(filepath.Join(root, "settings", "config.json"))
	if string(before) != string(after) {
		t.Fatal("bad setting changed configuration")
	}
	if err := call("config", "set", "language", "zh"); err != nil {
		t.Fatal(err)
	}
	contract, _ := os.ReadFile(filepath.Join(root, "settings", "contract.md"))
	if !strings.Contains(string(contract), "# Inbox task contract") {
		t.Fatal("contract should remain unified English")
	}
	os.WriteFile(filepath.Join(root, "settings", "contract.md"), []byte("my local contract"), 0600)
	if err := call("config", "set", "language", "en"); err != nil {
		t.Fatalf("language toggle failed with custom contract: %v", err)
	}
	if custom, _ := os.ReadFile(filepath.Join(root, "settings", "contract.md")); string(custom) != "my local contract" {
		t.Fatal("overwrote custom contract")
	}
	if err := call("submit", "--id", "hello", "A task"); err != nil {
		t.Fatal(err)
	}
	if err := call("submit", "--id", "hello", "another"); err == nil {
		t.Fatal("duplicate inbox replaced")
	}
	p := workspace.New(root)
	workspace.AtomicWrite(filepath.Join(p.Task("one"), "receipt.md"), []byte(workspace.Receipt("needs-you", "en", "Decide")), 0600)
	if err := call("reply", "one", "continue"); err != nil {
		t.Fatal(err)
	}
	if err := call("reply", "one", "overwrite"); err == nil {
		t.Fatal("unconsumed draft overwritten")
	}
}

func TestConfigCannotDisableRunningKnowledgeTask(t *testing.T) {
	root := t.TempDir()
	out := new(bytes.Buffer)
	call := func(args ...string) error {
		return run(append([]string{"--workspace", root}, args...), strings.NewReader(""), out, out)
	}
	if err := call("init", "--yes", "--project", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := call("plugin", "enable", "knowledge"); err != nil {
		t.Fatal(err)
	}
	p := workspace.New(root)
	task := p.Task("knowledge-work")
	request := workspace.Document(map[string]string{"plugin": "knowledge"}, "Recall a decision\n")
	if err := workspace.AtomicWrite(filepath.Join(task, "request.md"), []byte(request), 0600); err != nil {
		t.Fatal(err)
	}
	if err := workspace.AtomicWrite(filepath.Join(task, "receipt.md"), []byte(workspace.Receipt("running", "en", "Working")), 0600); err != nil {
		t.Fatal(err)
	}
	if err := call("config", "set", "plugins.knowledge.enabled", "false"); err == nil {
		t.Fatal("disabled running plugin through generic config")
	}
	cfg, err := settings.Load(p)
	if err != nil || !cfg.Plugins["dreaming"].Enabled {
		t.Fatalf("plugin changed after rejection: %+v, %v", cfg.Plugins, err)
	}
}

func TestPluginDreamingCLITools(t *testing.T) {
	root := t.TempDir()
	out := new(bytes.Buffer)
	call := func(args ...string) error {
		out.Reset()
		return run(append([]string{"--workspace", root}, args...), strings.NewReader(""), out, out)
	}
	if err := call("init", "--yes", "--dreaming", "--project", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := call("plugin", "list"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"id": "dreaming"`) {
		t.Fatalf("missing dreaming in plugin list: %s", out.String())
	}
	if err := call("plugin", "dreaming", "prompts", "compact-topic"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Compaction") {
		t.Fatalf("unexpected prompt output: %s", out.String())
	}
	if err := call("plugin", "dreaming", "validate"); err != nil {
		t.Fatalf("validate failed: %v %s", err, out.String())
	}
}

func TestGlobalHelpUsesSavedLanguageAndSucceeds(t *testing.T) {
	// Uninitialized workspace defaults to English help.
	out := new(bytes.Buffer)
	if err := run([]string{"--workspace", t.TempDir(), "--help"}, strings.NewReader(""), out, out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Delegate tasks in files") || strings.Contains(out.String(), "检查 Harness") {
		t.Fatalf("expected English default help, got: %s", out)
	}
	if !strings.Contains(out.String(), "+---------+") || !strings.Contains(out.String(), "|/") {
		t.Fatalf("missing ASCII logo banner in help: %s", out)
	}

	// Saved zh workspace switches help to Chinese.
	p := workspace.New(t.TempDir())
	cfg := settings.Defaults()
	cfg.Language = "zh"
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run([]string{"--workspace", p.Root, "--help"}, strings.NewReader(""), out, out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "用文件派任务") || !strings.Contains(out.String(), "检查 Harness") {
		t.Fatalf("expected Chinese help for saved zh workspace: %s", out)
	}
}

func TestVersionRemainsPlainSingleLine(t *testing.T) {
	out := new(bytes.Buffer)
	if err := run([]string{"--workspace", t.TempDir(), "version"}, strings.NewReader(""), out, out); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != version {
		t.Fatalf("unexpected version output: %q", out.String())
	}
}

func TestInitDisablesMarkdownFormatOnSave(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspace")
	out := new(bytes.Buffer)
	if err := run([]string{"--workspace", root, "init", "--yes", "--project", t.TempDir()}, strings.NewReader(""), out, out); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, ".vscode", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("invalid .vscode/settings.json: %v\n%s", err, raw)
	}
	md, ok := got["[markdown]"].(map[string]any)
	if !ok {
		t.Fatalf("missing [markdown] block in .vscode/settings.json: %s", raw)
	}
	if v, ok := md["editor.formatOnSave"].(bool); !ok || v {
		t.Fatalf("expected [markdown].editor.formatOnSave=false, got %#v", md["editor.formatOnSave"])
	}
	if got["markdown.links.openLocation"] != "beside" {
		t.Fatalf("expected markdown.links.openLocation=beside, got %#v", got["markdown.links.openLocation"])
	}
	copyDest, ok := got["markdown.copyFiles.destination"].(map[string]any)
	if !ok {
		t.Fatalf("missing markdown.copyFiles.destination in .vscode/settings.json: %s", raw)
	}
	if copyDest["**/new.md"] != "${documentDirName}/attach/${unixTime}-${fileName}" ||
		copyDest["**/action/*.md"] != "${documentDirName}/../attach/${unixTime}-${fileName}" ||
		copyDest["**/.inbox/tasks/*/receipt.md"] != "${documentDirName}/../../../attach/${unixTime}-${fileName}" {
		t.Fatalf("unexpected markdown.copyFiles.destination: %#v", copyDest)
	}
}

func TestInitAutoDetectsCLIAndInteractiveDefaults(t *testing.T) {
	prevLookPath := lookPath
	t.Cleanup(func() { lookPath = prevLookPath })

	lookPath = func(file string) (string, error) {
		switch file {
		case "agy":
			return "/usr/local/bin/agy", nil
		case "pi":
			return "/usr/local/bin/pi", nil
		default:
			return "", os.ErrNotExist
		}
	}

	root := filepath.Join(t.TempDir(), "ws-detected")
	out := new(bytes.Buffer)
	// Five Enters accept defaults: en, agy (first detected), cwd, blank model, unattended=yes.
	if err := run([]string{"--workspace", root, "init"}, strings.NewReader("\n\n\n\n\n"), out, out); err != nil {
		t.Fatalf("interactive init failed: %v\n%s", err, out.String())
	}
	cfg, err := settings.Load(workspace.New(root))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Language != "en" {
		t.Fatalf("expected default language en, got %q", cfg.Language)
	}
	if cfg.DefaultExecutor != "agy" {
		t.Fatalf("expected auto-detected default executor agy, got %q", cfg.DefaultExecutor)
	}
	if cfg.Engines["agy"].Model != "" {
		t.Fatalf("expected blank default model, got %q", cfg.Engines["agy"].Model)
	}
	if !cfg.Unattended {
		t.Fatalf("expected interactive Enter default unattended=true")
	}
	rendered := out.String()
	if !strings.Contains(rendered, "agy (/usr/local/bin/agy)") || !strings.Contains(rendered, "pi (/usr/local/bin/pi)") {
		t.Fatalf("missing detected CLI summary: %s", rendered)
	}
	if !strings.Contains(rendered, "Model (Enter for default)") || !strings.Contains(rendered, "--workspace "+root+" doctor") {
		t.Fatalf("missing model hint or copyable next steps: %s", rendered)
	}

	// Fallback to codex when no CLI is installed.
	lookPath = func(string) (string, error) { return "", os.ErrNotExist }
	rootNone := filepath.Join(t.TempDir(), "ws-none")
	out.Reset()
	if err := run([]string{"--workspace", rootNone, "init", "--yes", "--language", "en", "--project", t.TempDir()}, strings.NewReader(""), out, out); err != nil {
		t.Fatalf("fallback init failed: %v", err)
	}
	cfgNone, err := settings.Load(workspace.New(rootNone))
	if err != nil || cfgNone.DefaultExecutor != "codex" {
		t.Fatalf("expected fallback codex, got %+v err=%v", cfgNone, err)
	}
	if !strings.Contains(out.String(), "Install and sign in to codex") || !strings.Contains(out.String(), "config set unattended true") {
		t.Fatalf("expected install & unattended hints in summary: %s", out.String())
	}

	// Explicit --engine overrides auto-detection.
	lookPath = func(file string) (string, error) {
		if file == "codex" {
			return "/usr/local/bin/codex", nil
		}
		return "", os.ErrNotExist
	}
	rootExplicit := filepath.Join(t.TempDir(), "ws-explicit")
	out.Reset()
	if err := run([]string{"--workspace", rootExplicit, "init", "--yes", "--unattended", "--engine", "pi", "--project", t.TempDir()}, strings.NewReader(""), out, out); err != nil {
		t.Fatalf("explicit engine init failed: %v", err)
	}
	cfgExplicit, err := settings.Load(workspace.New(rootExplicit))
	if err != nil || cfgExplicit.DefaultExecutor != "pi" || !cfgExplicit.Unattended {
		t.Fatalf("expected pi + unattended=true, got %+v err=%v", cfgExplicit, err)
	}
}

func TestShowCloseAndLongSubmitID(t *testing.T) {
	// Uninitialized workspace list gives friendly guidance instead of raw ENOENT.
	emptyRoot := filepath.Join(t.TempDir(), "uninitialized")
	out := new(bytes.Buffer)
	if err := run([]string{"--workspace", emptyRoot, "list"}, strings.NewReader(""), out, out); err == nil || !strings.Contains(err.Error(), "inbox init") {
		t.Fatalf("expected init hint on uninitialized list, got: %v", err)
	}

	root := filepath.Join(t.TempDir(), "workspace")
	call := func(args ...string) error {
		out.Reset()
		return run(append([]string{"--workspace", root}, args...), strings.NewReader(""), out, out)
	}
	if err := call("init", "--yes", "--language", "en", "--project", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := call("show", "welcome"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Welcome to **Inbox**") {
		t.Fatalf("unexpected show output: %s", out.String())
	}
	if err := call("show", "--path", "welcome"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(strings.TrimSpace(out.String()), ".md") {
		t.Fatalf("unexpected show --path output: %q", out.String())
	}
	if err := call("close", "welcome"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Archive queued") {
		t.Fatalf("unexpected close output: %q", out.String())
	}

	longText := "Please analyze the full architecture of the background watcher and client protocol in detail"
	if err := call("submit", longText); err != nil {
		t.Fatal(err)
	}
	id := strings.TrimSpace(out.String())
	if !workspace.SafeID(id) || len(id) > 55 {
		t.Fatalf("expected safe submit ID <= 55 chars, got %q (len=%d)", id, len(id))
	}
}

func TestChineseWorkspaceInitDoctorAndWelcome(t *testing.T) {
	root := filepath.Join(t.TempDir(), "ws-zh")
	projectDir := t.TempDir()
	out := new(bytes.Buffer)
	call := func(args ...string) error {
		out.Reset()
		return run(append([]string{"--workspace", root}, args...), strings.NewReader(""), out, out)
	}
	if err := call("init", "--yes", "--language", "zh", "--project", projectDir); err != nil {
		t.Fatalf("zh init failed: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "工作区已就绪") || !strings.Contains(out.String(), "下一步：") {
		t.Fatalf("expected Chinese init summary, got:\n%s", out.String())
	}
	if err := call("show", "welcome"); err != nil {
		t.Fatal(err)
	}
	welcome := out.String()
	if !strings.Contains(welcome, "## 摘要") || !strings.Contains(welcome, "## 回复") || !strings.Contains(welcome, "projects/_general/") {
		t.Fatalf("unexpected zh welcome receipt:\n%s", welcome)
	}
	newMD, err := os.ReadFile(filepath.Join(root, "new.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(newMD), "command:") || !strings.Contains(string(newMD), "| 顶部 `command` | 说明 |") || !strings.Contains(string(newMD), "## 任务") || strings.Contains(string(newMD), "## 命令") || strings.Contains(string(newMD), "<details>") {
		t.Fatalf("expected Chinese compose form sections in new.md:\n%s", newMD)
	}
	if err := call("config", "check"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "配置校验通过") {
		t.Fatalf("expected Chinese config check output, got: %q", out.String())
	}
	_ = call("doctor")
	if !strings.Contains(out.String(), "提示：后台自动执行已关闭") || !strings.Contains(out.String(), "平台：") {
		t.Fatalf("expected localized zh doctor output:\n%s", out.String())
	}
}

func TestDoctorChecksMissingNotificationCommandOnDarwin(t *testing.T) {
	prevGOOS := doctorGOOS
	doctorGOOS = "darwin"
	t.Cleanup(func() { doctorGOOS = prevGOOS })
	root := t.TempDir()
	p := workspace.New(root)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Projects = map[string]string{"default": root}
	cfg.NotificationCommand = filepath.Join(root, "does-not-exist")
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := doctor(p, &out)
	if err == nil || !strings.Contains(out.String(), "FAIL: notification_command is unavailable:") {
		t.Fatalf("expected missing notification_command failure, err=%v out=%q", err, out.String())
	}
}
