package templates

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

//go:embed contract.md
var defaultContract []byte

//go:embed sounds/*.wav
var defaultSounds embed.FS

// Hashes of previously shipped stock contracts that may be upgraded
// automatically. User-edited contracts are never overwritten.
var legacyContracts = map[string]bool{
	"1d4f8168865c98c709fcbdf9ddca9ebb8bbf7b4e0872b52bac910c7f09a88e68": true,
	"58006bea38ea530b31910053b48b5e8c2031ab49e46850b889c955acff07ee8f": true,
	"26cc19a618747beb61f64739913207d23c51d3d5463b3ea556bf54d9f9092317": true,
	"0f8c13b93c3407527738611bc3af97663cfda8887f1ecb5cff7e165183a05105": true,
	"f31e71c15eb73debaa7d54abcf070ff00e9248f226fd2dd935065da9f2f9237c": true,
	"f3ce04de75b59afe4a11eef15e3cca1835057b5fbc135e83a99cca2151f1978d": true,
	"33a73aec97180efe88db8013077b7d19a73d99589862776c09eebb15343934ce": true,
	"6ed9fb90a2f6470e10e7ae2768598dc6df5f86b29b18a9ca035427a26ebb1abb": true,
	"dbc7143fd34cc198b2917d8ad74cc1cba15b554651d98518598ee8a62d204039": true,
	"475feb0681dbc0dc8efb73c3874b5c39bfef255c8a23b31040075698ae5997ea": true,
}

func legacyContract(body []byte) bool {
	sum := sha256.Sum256(body)
	return legacyContracts[fmt.Sprintf("%x", sum)]
}

// CheckLanguageChange validates a workspace language toggle. Because the LLM
// task contract is language-independent English, language changes never
// conflict with local contract edits.
func CheckLanguageChange(p workspace.Paths) error {
	_, err := os.Stat(filepath.Join(p.Root, "settings", "contract.md"))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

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
	if len(cfg.Projects) > 0 && cfg.Projects["auto"] == "" {
		project = "auto"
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
	b.WriteString(formatFrontmatterLine("command", ""))
	b.WriteString("---\n")
	return b.String()
}

// Compose returns the same empty input used at setup and after each accepted task.
func Compose(language string) []byte {
	cfg := settings.Defaults()
	cfg.Language = language
	return ComposeForConfig(cfg)
}

func ComposeForConfig(cfg settings.Config) []byte {
	lang := cfg.Language
	_, engine, _, _ := composeDefaults(cfg)
	var b strings.Builder
	b.WriteString(composeFrontmatter(cfg))
	b.WriteString("\n" + i18n.T(lang, "template.compose.comment") + "\n\n")
	b.WriteString(i18n.T(lang, "template.compose.commands.header") + "\n")
	if strings.EqualFold(strings.TrimSpace(engine), "agy") {
		b.WriteString(i18n.T(lang, "template.compose.commands.goal") + "\n")
	}
	b.WriteString(i18n.T(lang, "template.compose.commands.swarm") + "\n")
	b.WriteString(i18n.T(lang, "template.compose.commands.plan") + "\n")
	b.WriteString(i18n.T(lang, "template.compose.commands.pin") + "\n")
	b.WriteString(i18n.T(lang, "template.compose.commands.idea") + "\n\n")
	b.WriteString("## " + i18n.T(lang, "template.compose.heading.task") + "\n")
	return []byte(b.String())
}

func Install(p workspace.Paths, language string, configs ...settings.Config) error {
	language = i18n.Normalize(language)
	contract := filepath.Join(p.Root, "settings", "contract.md")
	if current, readErr := os.ReadFile(contract); os.IsNotExist(readErr) {
		if err := workspace.AtomicWrite(contract, defaultContract, 0600); err != nil {
			return err
		}
	} else if readErr != nil {
		return readErr
	} else if legacyContract(current) && !bytes.Equal(current, defaultContract) {
		if err := workspace.AtomicWrite(contract, defaultContract, 0600); err != nil {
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
		if err := workspace.AtomicWrite(newInput, initial, 0600); err != nil {
			return err
		}
	}
	mcp := filepath.Join(p.Root, "settings", "mcp.json")
	if _, err := os.Lstat(mcp); os.IsNotExist(err) {
		if err := workspace.AtomicWrite(mcp, []byte("{}\n"), 0600); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	return installSounds(p)
}

func installSounds(p workspace.Paths) error {
	entries, err := fs.ReadDir(defaultSounds, "sounds")
	if err != nil {
		return err
	}
	soundsDir := filepath.Join(p.Root, "settings", "sounds")
	if err := os.MkdirAll(soundsDir, 0700); err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		target := filepath.Join(soundsDir, entry.Name())
		if _, err := os.Lstat(target); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return err
		}
		data, err := defaultSounds.ReadFile("sounds/" + entry.Name())
		if err != nil {
			return err
		}
		if err := workspace.AtomicWrite(target, data, 0600); err != nil {
			return err
		}
	}
	return nil
}

func Language(p workspace.Paths, language string) error {
	if !i18n.IsSupported(language) {
		return fmt.Errorf("unsupported language: %s", language)
	}
	contract := filepath.Join(p.Root, "settings", "contract.md")
	if current, err := os.ReadFile(contract); os.IsNotExist(err) || (err == nil && legacyContract(current) && !bytes.Equal(current, defaultContract)) {
		return workspace.AtomicWrite(contract, defaultContract, 0600)
	}
	return nil
}
