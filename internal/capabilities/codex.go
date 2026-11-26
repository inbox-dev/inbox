package capabilities

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	begin       = "# BEGIN INBOX MANAGED MCP\n"
	end         = "# END INBOX MANAGED MCP\n"
	legacyBegin = "# BEGIN BOX MANAGED MCP\n"
	legacyEnd   = "# END BOX MANAGED MCP\n"
)

func codexLinks(base, root string, selected, previous []string) ([]skillLink, error) {
	have := map[string]bool{}
	for _, name := range selected {
		have[name] = true
	}
	old := map[string]bool{}
	for _, name := range previous {
		old[name] = true
	}
	names := map[string]bool{}
	for name := range have {
		names[name] = true
	}
	for name := range old {
		names[name] = true
	}
	out := []skillLink{}
	for name := range names {
		path, target := filepath.Join(base, name), filepath.Join(root, name)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			if have[name] {
				out = append(out, skillLink{path: path, target: target})
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return nil, fmt.Errorf("codex skill %q conflicts with existing path", name)
		}
		actual, err := filepath.EvalSymlinks(path)
		want, e2 := filepath.EvalSymlinks(target)
		if err != nil || e2 != nil {
			return nil, fmt.Errorf("codex skill %q link is broken", name)
		}
		if actual != want {
			oldTarget, readErr := os.Readlink(path)
			if !have[name] || readErr != nil || !strings.HasSuffix(filepath.ToSlash(actual), "/box/config/skills/"+name) {
				return nil, fmt.Errorf("codex skill %q conflicts with existing link", name)
			}
			left, e1 := skillDigest(actual)
			right, e2 := skillDigest(want)
			if e1 != nil || e2 != nil || left != right {
				return nil, fmt.Errorf("codex skill %q differs from legacy link", name)
			}
			out = append(out, skillLink{path: path, target: target, oldTarget: oldTarget})
			continue
		}
		if !have[name] {
			out = append(out, skillLink{path: path, remove: true})
		}
	}
	return out, nil
}

func checkLink(l skillLink) error {
	info, err := os.Lstat(l.path)
	if l.oldTarget != "" {
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			return errors.New("legacy skill link changed during sync")
		}
		old, e := os.Readlink(l.path)
		if e != nil || old != l.oldTarget {
			return errors.New("legacy skill target changed during sync")
		}
		return nil
	}
	if l.remove {
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			return fmt.Errorf("skill link changed during sync")
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("skill path changed during sync")
	}
	return nil
}

func skillDigest(root string) ([32]byte, error) {
	h := sha256.New()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, e := filepath.Rel(root, path)
		if e != nil {
			return e
		}
		_, _ = io.WriteString(h, rel+"\x00")
		if d.IsDir() {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			target, e := os.Readlink(path)
			if e != nil {
				return e
			}
			_, _ = io.WriteString(h, "link:"+target)
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("unsupported skill file: %s", rel)
		}
		file, e := os.Open(path)
		if e != nil {
			return e
		}
		_, e = io.Copy(h, file)
		closeErr := file.Close()
		if e != nil {
			return e
		}
		return closeErr
	})
	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum, err
}

func codexMCP(raw string, registry map[string]registryEntry, selected []string, previous map[string]map[string]any) (string, map[string]map[string]any, error) {
	// shortcut: this preserves unrelated TOML byte for byte, but syntax validation
	// is delegated to Codex; add a TOML parser if arbitrary malformed TOML is common.
	extras := map[string][]string{}
	for _, pair := range [][2]string{{begin, end}, {legacyBegin, legacyEnd}} {
		b, e := pair[0], pair[1]
		if strings.Contains(raw, b) || strings.Contains(raw, e) {
			if strings.Count(raw, b) != 1 || strings.Count(raw, e) != 1 {
				return "", nil, errors.New("invalid managed TOML markers")
			}
			start := strings.Index(raw, b)
			finish := strings.Index(raw, e)
			if finish < start {
				return "", nil, errors.New("invalid managed TOML marker order")
			}
			found, err := managedExtras(raw[start+len(b) : finish])
			if err != nil {
				return "", nil, err
			}
			for name, lines := range found {
				extras[name] = append(extras[name], lines...)
			}
			raw = raw[:start] + raw[finish+len(e):]
		}
	}
	selectedSet := map[string]bool{}
	for _, name := range selected {
		selectedSet[name] = true
	}
	registered := map[string]bool{}
	for name := range registry {
		registered[name] = true
	}
	for name := range previous {
		registered[name] = true
	}
	for name, lines := range extras {
		if _, present := registry[name]; len(lines) > 0 && !present {
			return "", nil, fmt.Errorf("MCP %q has custom fields in old managed config; keep it registered or move them explicitly", name)
		}
	}
	for _, line := range strings.Split(raw, "\n") {
		trim := strings.TrimSpace(line)
		if !strings.HasPrefix(trim, "[mcp_servers.") {
			continue
		}
		endIdx := strings.Index(trim, "]")
		if endIdx < 0 {
			continue
		}
		name := strings.Trim(strings.TrimPrefix(trim[1:endIdx], "mcp_servers."), `"'`)
		if registered[name] {
			return "", nil, fmt.Errorf("MCP %q has an unmanaged Codex table", name)
		}
	}
	names := make([]string, 0, len(registry))
	for name := range registry {
		names = append(names, name)
	}
	sort.Strings(names)
	generated := map[string]map[string]any{}
	var out strings.Builder
	for _, name := range names {
		entry := registry[name]
		nativeObj, err := native(entry, "codex", selectedSet[name])
		if err != nil {
			return "", nil, err
		}
		generated[name] = nativeObj
		fmt.Fprintf(&out, "[mcp_servers.%s]\n", name)
		keys := make([]string, 0, len(nativeObj))
		for key := range nativeObj {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			fmt.Fprintf(&out, "%s = %s\n", key, tomlValue(nativeObj[key]))
		}
		for _, line := range extras[name] {
			out.WriteString(line + "\n")
		}
		out.WriteByte('\n')
	}
	result := strings.TrimRight(raw, "\n")
	if out.Len() > 0 {
		if result != "" {
			result += "\n\n"
		}
		result += begin + out.String() + end
	}
	if result != "" && !strings.HasSuffix(result, "\n") {
		result += "\n"
	}
	return result, generated, nil
}

func managedExtras(block string) (map[string][]string, error) {
	extras := map[string][]string{}
	name := ""
	managed := map[string]bool{
		"url": true, "command": true, "args": true, "env_vars": true,
		"bearer_token_env_var": true, "startup_timeout_sec": true, "tool_timeout_sec": true, "enabled": true,
	}
	for _, line := range strings.Split(block, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "[") {
			if !strings.HasPrefix(trimmed, "[mcp_servers.") || !strings.HasSuffix(trimmed, "]") {
				return nil, errors.New("nested or unsupported table in managed MCP block")
			}
			name = strings.Trim(strings.TrimSuffix(strings.TrimPrefix(trimmed, "[mcp_servers."), "]"), `"'`)
			if !nameRE.MatchString(name) {
				return nil, errors.New("unsafe name in managed MCP block")
			}
			continue
		}
		if name == "" {
			return nil, errors.New("managed MCP field without table")
		}
		key, value, ok := strings.Cut(trimmed, "=")
		if !ok || strings.TrimSpace(value) == "" {
			return nil, errors.New("invalid managed MCP field")
		}
		key = strings.TrimSpace(key)
		if !nameRE.MatchString(key) {
			return nil, errors.New("invalid managed MCP field name")
		}
		if !managed[key] {
			extras[name] = append(extras[name], line)
		}
	}
	return extras, nil
}

func tomlValue(v any) string {
	switch value := v.(type) {
	case string:
		b, _ := json.Marshal(value)
		return string(b)
	case bool:
		if value {
			return "true"
		}
		return "false"
	case []string:
		parts := []string{}
		for _, s := range value {
			parts = append(parts, tomlValue(s))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case float64:
		return fmt.Sprintf("%g", value)
	default:
		b, _ := json.Marshal(value)
		return string(b)
	}
}
