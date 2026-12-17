package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestConfigRoundTripAndRejectsBadData(t *testing.T) {
	root := workspace.New(t.TempDir())
	if err := root.Ensure(); err != nil {
		t.Fatal(err)
	}
	c := Defaults()
	c.Language = "en"
	c.Projects["sample"] = root.Root
	c.NotificationSound["review"] = "Glass"
	c.NotificationSound["error"] = "settings/sounds/error.wav"
	c.NotificationSound["running"] = "settings/sounds/started.wav"
	c.NotificationSound["later"] = "settings/sounds/later.wav"
	c.NotificationSound["closed"] = "settings/sounds/closed.wav"
	c.NativeConfigMode = "inherit"
	c.CodexSandbox = "danger-full-access"
	if err := Save(root, c); err != nil {
		t.Fatal(err)
	}
	got, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if got.Language != "en" || got.Projects["sample"] != root.Root || got.NotificationSound["review"] != "Glass" || got.NativeConfigMode != "inherit" || got.CodexSandbox != "danger-full-access" {
		t.Fatalf("round trip lost settings: %#v", got)
	}
	raw, err := os.ReadFile(root.Config())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(root.Config(), append(raw, []byte(`{"extra":1}`)...), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(root); err == nil || !strings.Contains(err.Error(), "trailing") {
		t.Fatalf("expected trailing JSON error, got %v", err)
	}
	if err := os.WriteFile(root.Config(), []byte(`{"version":1,"language":"zh","surprise":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(root); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("expected unknown field error, got %v", err)
	}
	if err := os.WriteFile(root.Config(), []byte(`{"version":1,"language":"zh","default_executor":"codex","projects":{},"engines":{},"poll_seconds":2,"quiet_seconds":5,"review_seconds":3600,"scratch_days":14}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(root); err == nil || !strings.Contains(err.Error(), "engine codex") {
		t.Fatalf("expected missing engine error, got %v", err)
	}
}

func TestValidateParallelExecutionModes(t *testing.T) {
	c := Defaults()
	for _, mode := range []string{"", "managed", "inherit"} {
		c.NativeConfigMode = mode
		if err := Validate(c); err != nil {
			t.Fatalf("native mode %q rejected: %v", mode, err)
		}
	}
	c.NativeConfigMode = "unsupported"
	if err := Validate(c); err == nil {
		t.Fatal("unsupported native mode accepted")
	}
	c.NativeConfigMode = ""
	for _, mode := range []string{"", "workspace-write", "danger-full-access"} {
		c.CodexSandbox = mode
		if err := Validate(c); err != nil {
			t.Fatalf("codex sandbox %q rejected: %v", mode, err)
		}
	}
	c.CodexSandbox = "read-only"
	if err := Validate(c); err == nil {
		t.Fatal("unsupported codex sandbox accepted")
	}
}

func TestValidateProjectAndCapabilityBoundary(t *testing.T) {
	c := Defaults()
	c.Projects["good"] = t.TempDir()
	if err := Validate(c); err != nil {
		t.Fatal(err)
	}
	c.Projects["good"] = filepath.Join(t.TempDir(), "missing")
	if err := Validate(c); err == nil {
		t.Fatal("missing project directory accepted")
	}
	c.Projects["good"] = t.TempDir()
	e := c.Engines["codex"]
	e.MCP = []string{"safe", "../escape"}
	c.Engines["codex"] = e
	if err := Validate(c); err == nil {
		t.Fatal("unsafe capability accepted")
	}
}

func TestValidateAllowsSubsetOfEngines(t *testing.T) {
	c := Defaults()
	c.DefaultExecutor = "agy"
	c.Engines = map[string]Engine{
		"agy":   {Command: "agy"},
		"codex": {Command: "codex"},
	}
	if err := Validate(c); err != nil {
		t.Fatalf("valid subset of engines rejected: %v", err)
	}
	c.Engines["codex"] = Engine{Command: ""}
	if err := Validate(c); err == nil {
		t.Fatal("configured engine with empty command accepted")
	}
}

func TestValidateSubtaskConfig(t *testing.T) {
	c := Defaults()
	c.DefaultExecutor = "agy"
	c.Engines["agy"] = Engine{Command: "agy", Model: "model-pro", ReasoningEffort: "xhigh"}
	c.Engines["codex"] = Engine{Command: "codex", Model: "codex-default", ReasoningEffort: "high"}

	eng, model, effort := c.ResolveSubtaskDefaults()
	if eng != "agy" || model != "model-pro" || effort != DefaultSubtaskEffort {
		t.Fatalf("unexpected subtask defaults: %s/%s/%s", eng, model, effort)
	}
	c.Subtask.Model = "model-light"
	eng, model, effort = c.ResolveSubtaskDefaults()
	if eng != "agy" || model != "model-light" || effort != DefaultSubtaskEffort {
		t.Fatalf("unexpected explicit subtask model default: %s/%s/%s", eng, model, effort)
	}
	// Overriding only engine must switch to that engine's own model and effort.
	eng, model, effort = c.ResolveTaskModel("codex", "", "", true)
	if eng != "codex" || model != "codex-default" || effort != "high" {
		t.Fatalf("unexpected cross-engine subtask resolution: %s/%s/%s", eng, model, effort)
	}
	if c.EffectiveSubtaskMaxConcurrent() != DefaultSubtaskMaxConcurrent || !c.EffectiveSubtaskBlockNative() {
		t.Fatalf("unexpected effective subtask flags")
	}
	if !c.AllowsNativeSubagentType("image-generator") || !c.AllowsNativeSubagentType(" Image-Generator ") || c.AllowsNativeSubagentType("research") {
		t.Fatalf("unexpected default allow_native_types behavior: %v", c.EffectiveSubtaskAllowNativeTypes())
	}
	c.Subtask.AllowNativeTypes = []string{}
	if c.AllowsNativeSubagentType("image-generator") {
		t.Fatalf("explicit empty allow_native_types should disallow image-generator")
	}
	c.Subtask.AllowNativeTypes = []string{" Image-Generator ", "custom-tool", "custom-tool", ""}
	if got := c.EffectiveSubtaskAllowNativeTypes(); len(got) != 2 || got[0] != "image-generator" || got[1] != "custom-tool" {
		t.Fatalf("unexpected normalized allow_native_types: %v", got)
	}
	c.Subtask.AllowNativeTypes = nil

	c.Subtask.MaxConcurrent = -1
	if err := Validate(c); err == nil {
		t.Fatal("negative subtask.max_concurrent accepted")
	}
	c.Subtask.MaxConcurrent = 4
	c.Subtask.Engine = "nonexistent"
	if err := Validate(c); err == nil {
		t.Fatal("unsupported subtask.engine accepted")
	}
	c.Subtask.Engine = "agy"
	c.Subtask.Effort = "invalid-level"
	if err := Validate(c); err == nil {
		t.Fatal("invalid subtask.reasoning_effort accepted")
	}
	c.Subtask.Effort = "medium"
	if err := Validate(c); err != nil {
		t.Fatalf("valid subtask config rejected: %v", err)
	}
}

func TestProjectHintsValidation(t *testing.T) {
	c := Defaults()
	dir := t.TempDir()
	c.Projects = map[string]string{"alpha": dir}
	c.ProjectHints = map[string]string{"alpha": "MobileApp, Assistant"}
	if err := Validate(c); err != nil {
		t.Fatalf("valid project_hints rejected: %v", err)
	}
	c.ProjectHints["unknown"] = "Ghost"
	if err := Validate(c); err == nil {
		t.Fatal("project_hints for unconfigured project accepted")
	}
	c.ProjectHints = map[string]string{"alpha": "line1\nline2"}
	if err := Validate(c); err == nil {
		t.Fatal("project_hints with newline accepted")
	}
}

func TestExternalLinkPrefixValidation(t *testing.T) {
	c := Defaults()
	c.ExternalLinkPrefix = "editor://file"
	if err := Validate(c); err != nil {
		t.Fatalf("valid external_link_prefix rejected: %v", err)
	}
	for _, bad := range []string{"editor", "editor://file with space", "editor://file\nbad"} {
		c.ExternalLinkPrefix = bad
		if err := Validate(c); err == nil {
			t.Fatalf("invalid external_link_prefix %q accepted", bad)
		}
	}
}
