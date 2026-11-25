package templates

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

// Hashes of the shipped 0.1.0 contracts that required a Knowledge read in
// every task. Only these exact stock files may be upgraded automatically.
var legacyContracts = map[string]bool{
	"1d4f8168865c98c709fcbdf9ddca9ebb8bbf7b4e0872b52bac910c7f09a88e68": true,
	"58006bea38ea530b31910053b48b5e8c2031ab49e46850b889c955acff07ee8f": true,
}

func legacyContract(body []byte) bool {
	sum := sha256.Sum256(body)
	return legacyContracts[fmt.Sprintf("%x", sum)]
}

// A language toggle must not overwrite a user-maintained contract.
func CheckLanguageChange(p workspace.Paths) error {
	current, err := os.ReadFile(filepath.Join(p.Root, "settings", "contract.md"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, lang := range []string{"zh", "en"} {
		body, _ := contracts.ReadFile("contract." + lang + ".md")
		if bytes.Equal(current, body) {
			return nil
		}
	}
	if legacyContract(current) {
		return nil
	}
	return fmt.Errorf("contract.md contains local edits; move preferences to policy.md before changing its language")
}

//go:embed contract.*.md
var contracts embed.FS

func formatFrontmatterLine(key, value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return key + ":\n"
	}
	if strings.ContainsAny(value, " \t\r\n:\"'#{}[]") {
		encoded, _ := json.Marshal(value)
		return key + ": " + string(encoded) + "\n"
	}
	return key + ": " + value + "\n"
}

func composeDefaults(cfg settings.Config) (project, engine, model, effort string) {
	project = "auto"
	if !cfg.AutoClassify && cfg.DefaultProject != "" {
		project = cfg.DefaultProject
	} else if len(cfg.Projects) == 1 && cfg.DefaultProject != "" {
		project = cfg.DefaultProject
	} else if cfg.Projects["auto"] != "" {
		project = ""
	}
	engine = strings.TrimSpace(cfg.DefaultExecutor)
	if selected, ok := cfg.Engines[engine]; ok {
		model = strings.TrimSpace(selected.Model)
		effort = strings.ToLower(strings.TrimSpace(selected.ReasoningEffort))
	}
	return project, engine, model, effort
}

func composeFrontmatter(cfg settings.Config) string {
	project, engine, model, effort := composeDefaults(cfg)
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString(formatFrontmatterLine("project", project))
	b.WriteString(formatFrontmatterLine("engine", engine))
	b.WriteString(formatFrontmatterLine("model", model))
	b.WriteString(formatFrontmatterLine("effort", effort))
	b.WriteString("---\n")
	return b.String()
}

// Compose returns the same empty input used at setup and after each accepted task.
func Compose(language string) []byte {
	cfg := settings.Defaults()
	cfg.Language = language
	return ComposeForConfig(cfg)
}

// ComposeBox renders the familiar Box new.md entry for workspaces that chose
// Box navigation. Defaults and options come from the current configuration,
// not a stale text snapshot of the old workspace.
func ComposeBox(cfg settings.Config) []byte {
	names := make([]string, 0, len(cfg.Projects))
	for name := range cfg.Projects {
		names = append(names, name)
	}
	sort.Strings(names)
	projectList := strings.Join(names, "、")

	engines := make([]string, 0, len(cfg.Engines))
	for name := range cfg.Engines {
		engines = append(engines, name)
	}
	sort.Strings(engines)
	engineList := strings.Join(engines, "、")

	header := composeFrontmatter(cfg)
	if cfg.Language == "en" {
		projectHint := "project defaults to auto (automatic classification)"
		if projectList != "" {
			projectHint += "; available: " + strings.Join(names, ", ")
		}
		engineHint := "engine, model, and effort default from config.json; changing engine switches to that engine's default model and effort"
		if engineList != "" {
			engineHint += " (available: " + strings.Join(engines, ", ") + ")"
		}
		engineHint += ", or edit model and effort directly"
		return []byte(header + "<!-- Write one request below and save. It is accepted after edits settle, starts immediately, and naming runs in the background. " + projectHint + ". " + engineHint + ". Paste screenshots with Cmd+V or drop files in attach/ to send them with this request. -->\n\n")
	}
	projectHint := "project 默认 auto 自动判断"
	if projectList != "" {
		projectHint += "，可选：" + projectList
	}
	engineHint := "engine / model / effort 默认来自 config.json，改 engine 会自动切换该引擎默认 model / effort"
	if engineList != "" {
		engineHint += "（可选：" + engineList + "）"
	}
	engineHint += "，也可直接修改 model / effort"
	return []byte(header + "<!-- 在下面写一条新委托，Cmd+S 后保存稳定就收下并清空，立即启动任务，同时在后台命名。" + projectHint + "。" + engineHint + "。截图复制到剪贴板后直接 Cmd+V 粘贴进来；文件拖进 attach/，都会跟这条一起走。 -->\n\n")
}

func ComposeForConfig(cfg settings.Config) []byte {
	if cfg.BoxMode() {
		return ComposeBox(cfg)
	}
	body := "\n<!-- 在此写委托并保存，保存稳定后派发。project 默认 auto 自动判断；engine / model / effort 默认来自 config.json，可直接修改。 -->\n"
	if cfg.Language == "en" {
		body = "\n<!-- Write your request here and save to dispatch. project defaults to auto for automatic classification; engine, model, and effort default from config.json and can be edited per task. -->\n"
	}
	return []byte(composeFrontmatter(cfg) + body)
}

func Install(p workspace.Paths, language string, configs ...settings.Config) error {
	for _, lang := range []string{"zh", "en"} {
		body, err := contracts.ReadFile("contract." + lang + ".md")
		if err != nil {
			return err
		}
		name := filepath.Join(p.Root, "settings", "contract."+lang+".md")
		if current, readErr := os.ReadFile(name); os.IsNotExist(readErr) {
			if err = workspace.AtomicWrite(name, body, 0600); err != nil {
				return err
			}
		} else if readErr != nil {
			return readErr
		} else if legacyContract(current) {
			if err = workspace.AtomicWrite(name, body, 0600); err != nil {
				return err
			}
		}
	}
	selected, err := contracts.ReadFile("contract." + language + ".md")
	if err != nil {
		return err
	}
	contract := filepath.Join(p.Root, "settings", "contract.md")
	if current, readErr := os.ReadFile(contract); os.IsNotExist(readErr) {
		if err = workspace.AtomicWrite(contract, selected, 0600); err != nil {
			return err
		}
	} else if readErr != nil {
		return readErr
	} else if legacyContract(current) {
		if err = workspace.AtomicWrite(contract, selected, 0600); err != nil {
			return err
		}
	}
	// An existing compose.md remains the sole active public input for older
	// workspaces; fresh workspaces receive new.md.
	compose := filepath.Join(p.Root, "compose.md")
	newInput := filepath.Join(p.Root, "new.md")
	_, composeErr := os.Lstat(compose)
	_, newErr := os.Lstat(newInput)
	if composeErr != nil && !os.IsNotExist(composeErr) {
		return composeErr
	}
	if newErr != nil && !os.IsNotExist(newErr) {
		return newErr
	}
	if os.IsNotExist(composeErr) && os.IsNotExist(newErr) {
		initial := Compose(language)
		if len(configs) > 0 {
			cfg := configs[0]
			if cfg.Language == "" {
				cfg.Language = language
			}
			initial = ComposeForConfig(cfg)
		}
		if err = workspace.AtomicWrite(newInput, initial, 0600); err != nil {
			return err
		}
	}
	mcp := filepath.Join(p.Root, "settings", "mcp.json")
	if _, err = os.Lstat(mcp); os.IsNotExist(err) {
		return workspace.AtomicWrite(mcp, []byte("{}\n"), 0600)
	} else if err != nil {
		return err
	}
	return nil
}

func Language(p workspace.Paths, language string) error {
	body, err := contracts.ReadFile("contract." + language + ".md")
	if err != nil {
		return fmt.Errorf("unsupported language: %s", language)
	}
	return workspace.AtomicWrite(filepath.Join(p.Root, "settings", "contract.md"), body, 0600)
}
