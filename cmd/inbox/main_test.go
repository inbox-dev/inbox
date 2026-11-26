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
	if !strings.Contains(out.String(), "下一轮前同步") || !strings.Contains(out.String(), "监视进程未运行") {
		t.Fatalf("configuration effect missing: %s", out.String())
	}
	cfg, err := settings.Load(workspace.New(root))
	if err != nil || len(cfg.Engines["codex"].Skills) != 1 || !cfg.Plugins["dreaming"].Enabled {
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
	if err := call("config", "set", "language", "en"); err != nil {
		t.Fatal(err)
	}
	contract, _ := os.ReadFile(filepath.Join(root, "settings", "contract.md"))
	if !strings.Contains(string(contract), "# Inbox task contract") {
		t.Fatal("language not applied")
	}
	os.WriteFile(filepath.Join(root, "settings", "contract.md"), []byte("my local contract"), 0600)
	if err := call("config", "set", "language", "zh"); err == nil {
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
	p := workspace.New(t.TempDir())
	cfg := settings.Defaults()
	cfg.Language = "en"
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	out := new(bytes.Buffer)
	if err := run([]string{"--workspace", p.Root, "--help"}, strings.NewReader(""), out, out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "submit") || strings.Contains(out.String(), "初始化") {
		t.Fatalf("wrong help: %s", out)
	}
	if !strings.Contains(out.String(), "+---------+") || !strings.Contains(out.String(), "|/") {
		t.Fatalf("missing ASCII logo banner in help: %s", out)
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
}
