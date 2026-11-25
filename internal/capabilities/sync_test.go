package capabilities

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func fixture(t *testing.T) (workspace.Paths, settings.Config, string) {
	t.Helper()
	root := workspace.New(t.TempDir())
	if err := root.Ensure(); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))
	skill := filepath.Join(root.Root, "settings", "skills", "alpha")
	if err := os.MkdirAll(skill, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("alpha"), 0600); err != nil {
		t.Fatal(err)
	}
	registry := `{"docs":{"url":"https://example.com/mcp","bearer_token_env_var":"DOCS_TOKEN"},"tool":{"command":"tool","env_vars":["API_KEY"]}}`
	if err := os.WriteFile(filepath.Join(root.Root, "settings", "mcp.json"), []byte(registry), 0600); err != nil {
		t.Fatal(err)
	}
	c := settings.Defaults()
	c.NativeConfigMode = "managed"
	e := c.Engines["codex"]
	e.Skills = []string{"alpha"}
	e.MCP = []string{"docs"}
	c.Engines["codex"] = e
	return root, c, home
}
func TestCodexSyncPreservesUnownedConfigAndBacksUp(t *testing.T) {
	p, c, home := fixture(t)
	path := filepath.Join(home, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	secret := "SENTINEL_PRIVATE_TOKEN_123"
	old := "model = \"custom\"\n[mcp_servers.personal]\ncommand = \"private\"\nhttp_headers = { Authorization = \"" + secret + "\" }\n\n[[skills.config]]\npath = \"another/SKILL.md\"\nenabled = false\n"
	if err := os.WriteFile(path, []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Sync(p, c, "codex"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, old) || !strings.Contains(text, "[mcp_servers.docs]") || !strings.Contains(text, `bearer_token_env_var = "DOCS_TOKEN"`) {
		t.Fatalf("native config lost unmanaged fields: %s", text)
	}
	link := filepath.Join(home, ".codex", "skills", "alpha")
	if _, err := os.Readlink(link); err != nil {
		t.Fatalf("missing skill link: %v", err)
	}
	before := text
	if err := Sync(p, c, "codex"); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(path)
	if string(data) != before {
		t.Fatal("repeat sync changed config")
	}
	backups, err := filepath.Glob(filepath.Join(home, ".codex", ".inbox-backups", "config.toml.*.bak"))
	if err != nil || len(backups) != 1 {
		t.Fatalf("backup missing: %v %v", backups, err)
	}
	restored, _ := os.ReadFile(backups[0])
	if string(restored) != old {
		t.Fatal("backup lost original")
	}
	if info, err := os.Stat(backups[0]); err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatalf("backup permissions: %v %v", info, err)
	}
	if info, err := os.Stat(filepath.Dir(backups[0])); err != nil || info.Mode().Perm()&0077 != 0 {
		t.Fatalf("backup directory permissions: %v %v", info, err)
	}
	err = filepath.WalkDir(p.Root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(data), secret) {
			return fmt.Errorf("credential copied into workspace: %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	state, err := os.ReadFile(filepath.Join(p.Root, ".state", "native-codex.json"))
	if err != nil || !strings.Contains(string(state), filepath.ToSlash(".inbox-backups")) {
		t.Fatalf("native backup location missing from credential-free state: %v", err)
	}
}
func TestJSONSyncPreservesAuthAndDisablesPi(t *testing.T) {
	p, c, home := fixture(t)
	for _, engine := range []string{"pi", "agy"} {
		e := c.Engines[engine]
		e.Skills = []string{"alpha"}
		e.MCP = []string{"docs"}
		c.Engines[engine] = e
		if err := Sync(p, c, engine); err != nil {
			t.Fatalf("%s: %v", engine, err)
		}
	}
	pi := filepath.Join(home, ".pi", "agent", "mcp.json")
	raw, _ := os.ReadFile(pi)
	if !strings.Contains(string(raw), `"tool"`) || !strings.Contains(string(raw), `"enabled": false`) {
		t.Fatalf("Pi disabled registry lost: %s", raw)
	}
	if !strings.Contains(string(raw), `Bearer ${DOCS_TOKEN}`) {
		t.Fatal("bearer environment reference lost")
	}
	agy := filepath.Join(home, ".gemini", "config", "mcp_config.json")
	raw, _ = os.ReadFile(agy)
	if strings.Contains(string(raw), `"tool"`) {
		t.Fatalf("agy should only register selected servers: %s", raw)
	}
	e := c.Engines["pi"]
	e.MCP = nil
	e.Skills = nil
	c.Engines["pi"] = e
	if err := Sync(p, c, "pi"); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(pi)
	if !strings.Contains(string(raw), `"enabled": false`) {
		t.Fatal("deselected Pi server not disabled")
	}
}
func TestConflictsAndPathEscapeLeaveNativeUntouched(t *testing.T) {
	p, c, home := fixture(t)
	native := filepath.Join(home, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(native), 0700); err != nil {
		t.Fatal(err)
	}
	original := "[mcp_servers.docs]\ncommand = \"other\"\n"
	if err := os.WriteFile(native, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Sync(p, c, "codex"); err == nil {
		t.Fatal("MCP name conflict accepted")
	}
	raw, _ := os.ReadFile(native)
	if string(raw) != original {
		t.Fatal("conflicting native config modified")
	}
	if err := os.Remove(native); err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(p.Root, "settings", "skills", "alpha")
	if err := os.RemoveAll(skill); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(home, skill); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := Sync(p, c, "codex"); err == nil {
		t.Fatal("escaping skill link accepted")
	}
	if _, err := os.Stat(native); !os.IsNotExist(err) {
		t.Fatal("native config created after skill validation failed")
	}
}

func TestCodexAdoptsLegacyManagedMCPAndRetainsCustomAuth(t *testing.T) {
	p, c, home := fixture(t)
	path := filepath.Join(home, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	legacy := "model = \"own\"\n\n" + legacyBegin + "[mcp_servers.docs]\nurl = \"https://example.com/mcp\"\nhttp_headers = { X_Custom = \"keep\" }\n\n" + legacyEnd
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Sync(p, c, "codex"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	result := string(data)
	if strings.Contains(result, legacyBegin) || !strings.Contains(result, begin) || !strings.Contains(result, `http_headers = { X_Custom = "keep" }`) || !strings.Contains(result, `model = "own"`) {
		t.Fatalf("legacy adoption discarded unmanaged values: %s", result)
	}
}

func TestNoSelectionsLeaveNativeConfigAlone(t *testing.T) {
	p, c, home := fixture(t)
	e := c.Engines["codex"]
	e.Skills = nil
	e.MCP = nil
	c.Engines["codex"] = e
	path := filepath.Join(home, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	original := legacyBegin + "[mcp_servers.old]\ncommand = \"old\"\n" + legacyEnd
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Sync(p, c, "codex"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != original {
		t.Fatal("empty selection altered native config")
	}
	for _, name := range []string{".inbox-config.lock", ".inbox-owner.json"} {
		if _, err := os.Lstat(filepath.Join(home, ".codex", name)); !os.IsNotExist(err) {
			t.Fatalf("empty selection created %s: %v", name, err)
		}
	}
}

func TestCodexAdoptsEquivalentLegacySkillLink(t *testing.T) {
	p, c, home := fixture(t)
	oldSkill := filepath.Join(home, "box", "config", "skills", "alpha")
	if err := os.MkdirAll(oldSkill, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldSkill, "SKILL.md"), []byte("alpha"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, ".codex", "skills", "alpha")
	if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(oldSkill, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := Sync(p, c, "codex"); err != nil {
		t.Fatal(err)
	}
	target, err := filepath.EvalSymlinks(link)
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(filepath.Join(p.Root, "settings", "skills", "alpha"))
	if err != nil {
		t.Fatal(err)
	}
	if target != want {
		t.Fatalf("adoption retained old path: %q", target)
	}
}

func TestWindowsSkillCopyGuardsUserEdits(t *testing.T) {
	p, _, home := fixture(t)
	root := filepath.Join(p.Root, "settings", "skills")
	base := filepath.Join(home, ".codex", "skills")
	selected := []string{"alpha"}
	if err := checkWindowsSkills(base, root, selected, nil); err != nil {
		t.Fatal(err)
	}
	if err := publishWindowsSkills(base, root, selected, nil); err != nil {
		t.Fatal(err)
	}
	native := filepath.Join(base, "alpha")
	if info, err := os.Lstat(native); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("native skill is not a directory copy: %v %v", info, err)
	}
	sum, err := skillDigest(native)
	if err != nil {
		t.Fatal(err)
	}
	previous := map[string]string{"alpha": fmt.Sprintf("%x", sum)}
	if err := checkWindowsSkills(base, root, selected, previous); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "alpha", "SKILL.md"), []byte("new version"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publishWindowsSkills(base, root, selected, previous); err != nil {
		t.Fatal(err)
	}
	backups, err := filepath.Glob(filepath.Join(home, ".codex", ".inbox-backups", "skills", "alpha.*.bak"))
	if err != nil || len(backups) != 1 {
		t.Fatalf("native skill backup missing: %v %v", backups, err)
	}
	newHash, err := skillDigest(native)
	if err != nil {
		t.Fatal(err)
	}
	previous["alpha"] = fmt.Sprintf("%x", newHash)
	if err := os.WriteFile(filepath.Join(native, "SKILL.md"), []byte("user changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkWindowsSkills(base, root, selected, previous); err == nil {
		t.Fatal("user edit would be overwritten")
	}
	if err := publishWindowsSkills(base, root, nil, previous); err == nil {
		t.Fatal("user edit would be deleted")
	}
	content, _ := os.ReadFile(filepath.Join(native, "SKILL.md"))
	if string(content) != "user changed" {
		t.Fatal("user edit was lost")
	}
}

func TestNativeConfigHasOneWorkspaceOwner(t *testing.T) {
	first, c, home := fixture(t)
	if err := Sync(first, c, "codex"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".codex", "config.toml")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	second := workspace.New(t.TempDir())
	if err := second.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(second.Root, "settings", "skills", "alpha"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(second.Root, "settings", "skills", "alpha", "SKILL.md"), []byte("alpha"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(second.Root, "settings", "mcp.json"), []byte(`{"docs":{"url":"https://example.com/mcp"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Sync(second, c, "codex"); err == nil || !strings.Contains(err.Error(), "another Inbox workspace") {
		t.Fatalf("second workspace took native config: %v", err)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("rejected workspace changed native config")
	}
}
