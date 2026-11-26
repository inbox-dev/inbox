// Package i18n provides Inbox's zero-dependency message catalogs and localized
// Markdown/text templates embedded directly in the binary.
//
// English ("en") is the canonical default fallback. Adding a new locale only
// requires adding a new directory under locales/<lang>/ containing messages.json
// and the matching template files.
package i18n

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
	"text/template"
)

// DefaultLocale is the canonical fallback locale across CLI, watcher, and templates.
const DefaultLocale = "en"

//go:embed locales
var localeFS embed.FS

var (
	supportedList []string
	supportedSet  map[string]bool
	catalogs      map[string]map[string]string
	templateNames []string
)

func init() {
	entries, err := fs.ReadDir(localeFS, "locales")
	if err != nil {
		panic(fmt.Sprintf("i18n: read locales dir: %v", err))
	}
	supportedSet = map[string]bool{}
	catalogs = map[string]map[string]string{}
	others := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		loc := entry.Name()
		raw, err := localeFS.ReadFile(path.Join("locales", loc, "messages.json"))
		if err != nil {
			panic(fmt.Sprintf("i18n: read %s messages.json: %v", loc, err))
		}
		var table map[string]string
		if err := json.Unmarshal(raw, &table); err != nil {
			panic(fmt.Sprintf("i18n: parse %s messages.json: %v", loc, err))
		}
		supportedSet[loc] = true
		catalogs[loc] = table
		if loc != DefaultLocale {
			others = append(others, loc)
		}
	}
	if !supportedSet[DefaultLocale] {
		panic(fmt.Sprintf("i18n: missing default locale %q", DefaultLocale))
	}
	sort.Strings(others)
	supportedList = append([]string{DefaultLocale}, others...)

	tplEntries, err := fs.ReadDir(localeFS, path.Join("locales", DefaultLocale))
	if err != nil {
		panic(fmt.Sprintf("i18n: read default locale templates: %v", err))
	}
	for _, entry := range tplEntries {
		if entry.IsDir() || entry.Name() == "messages.json" {
			continue
		}
		templateNames = append(templateNames, entry.Name())
	}
	sort.Strings(templateNames)
}

// Supported returns all bundled locale codes with DefaultLocale first.
func Supported() []string {
	out := make([]string, len(supportedList))
	copy(out, supportedList)
	return out
}

// IsSupported reports whether lang is an exact bundled locale code (e.g. "en", "zh").
func IsSupported(lang string) bool {
	return supportedSet[lang]
}

// Normalize maps a locale string (including region variants like "zh-CN" or
// "en_US") to a bundled locale code, falling back to DefaultLocale ("en").
func Normalize(lang string) string {
	clean := strings.ToLower(strings.TrimSpace(lang))
	if supportedSet[clean] {
		return clean
	}
	if idx := strings.IndexAny(clean, "-_"); idx > 0 {
		base := clean[:idx]
		if supportedSet[base] {
			return base
		}
	}
	return DefaultLocale
}

// T looks up a message by key for lang, falling back to DefaultLocale and then
// to the key itself if absent.
func T(lang, key string) string {
	loc := Normalize(lang)
	if v, ok := catalogs[loc][key]; ok && v != "" {
		return v
	}
	if v, ok := catalogs[DefaultLocale][key]; ok && v != "" {
		return v
	}
	return key
}

// Tf formats the localized message for key using fmt.Sprintf.
func Tf(lang, key string, args ...any) string {
	return fmt.Sprintf(T(lang, key), args...)
}

// AllValues returns deduplicated non-empty translations for key across all
// bundled locales in Supported() order. Useful for parsing multi-locale files.
func AllValues(key string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(supportedList))
	for _, loc := range supportedList {
		if v := catalogs[loc][key]; v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// TemplateNames returns the sorted list of template filenames bundled under
// locales/en/ (excluding messages.json).
func TemplateNames() []string {
	out := make([]string, len(templateNames))
	copy(out, templateNames)
	return out
}

// RawTemplate reads a template strictly for an exact supported locale without
// falling back to DefaultLocale.
func RawTemplate(lang, name string) ([]byte, error) {
	if !IsSupported(lang) {
		return nil, fmt.Errorf("unsupported language: %s", lang)
	}
	return localeFS.ReadFile(path.Join("locales", lang, name))
}

// Template reads a localized template file, falling back to DefaultLocale.
func Template(lang, name string) string {
	loc := Normalize(lang)
	if raw, err := localeFS.ReadFile(path.Join("locales", loc, name)); err == nil {
		return string(raw)
	}
	if raw, err := localeFS.ReadFile(path.Join("locales", DefaultLocale, name)); err == nil {
		return string(raw)
	}
	return ""
}

// RenderTemplate renders a localized text/template file with data.
func RenderTemplate(lang, name string, data any) (string, error) {
	raw := Template(lang, name)
	if raw == "" {
		return "", fmt.Errorf("i18n: template %q not found", name)
	}
	tpl, err := template.New(name).Option("missingkey=error").Parse(raw)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := tpl.Execute(&buf, data); err != nil {
		return "", err
	}
	return buf.String(), nil
}
