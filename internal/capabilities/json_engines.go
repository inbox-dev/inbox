package capabilities

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

func agySkills(path, root string, selected, previous []string) (*fileChange, error) {
	old, err := readRegular(path)
	if err != nil {
		return nil, err
	}
	data := map[string]any{}
	if err := decodeObject(old, &data); err != nil {
		return nil, err
	}
	entries, err := getArray(data, "entries")
	if err != nil {
		return nil, err
	}
	kept := []any{}
	for _, v := range entries {
		item, ok := v.(map[string]any)
		if !ok || item["path"] != root {
			kept = append(kept, v)
		} else if len(previous) == 0 && len(selected) > 0 && item["include_only"] != nil {
			return nil, fmt.Errorf("agy skill path conflict")
		}
	}
	if len(selected) > 0 {
		kept = append(kept, map[string]any{"path": root, "include_only": selected})
	}
	data["entries"] = kept
	next, _ := json.MarshalIndent(data, "", "  ")
	next = append(next, '\n')
	if bytes.Equal(old, next) {
		return nil, nil
	}
	return &fileChange{path, old, next}, nil
}

func piSkills(path, root string, selected, previous []string) (*fileChange, error) {
	old, err := readRegular(path)
	if err != nil {
		return nil, err
	}
	data := map[string]any{}
	if err := decodeObject(old, &data); err != nil {
		return nil, err
	}
	entries, err := getArray(data, "skills")
	if err != nil {
		return nil, err
	}
	managed := map[string]bool{}
	for _, n := range previous {
		managed[filepath.Join(root, n)] = true
	}
	kept := []any{}
	for _, v := range entries {
		if s, ok := v.(string); !ok || !managed[s] {
			kept = append(kept, v)
		}
	}
	for _, n := range selected {
		p := filepath.Join(root, n)
		found := false
		for _, v := range kept {
			if v == p {
				found = true
			}
		}
		if !found {
			kept = append(kept, p)
		}
	}
	data["skills"] = kept
	next, _ := json.MarshalIndent(data, "", "  ")
	next = append(next, '\n')
	if bytes.Equal(old, next) {
		return nil, nil
	}
	return &fileChange{path, old, next}, nil
}

func decodeObject(raw []byte, out *map[string]any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return err
	}
	if *out == nil {
		return errors.New("native config must be object")
	}
	return nil
}

func getArray(m map[string]any, key string) ([]any, error) {
	v, ok := m[key]
	if !ok {
		return []any{}, nil
	}
	a, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%s must be an array", key)
	}
	return a, nil
}

func jsonMCP(path, engine string, registry map[string]registryEntry, selected []string, previous map[string]map[string]any) (*fileChange, map[string]map[string]any, error) {
	old, err := readRegular(path)
	if err != nil {
		return nil, nil, err
	}
	data := map[string]any{}
	if err := decodeObject(old, &data); err != nil {
		return nil, nil, err
	}
	raw, ok := data["mcpServers"]
	servers := map[string]any{}
	if ok {
		var yes bool
		servers, yes = raw.(map[string]any)
		if !yes {
			return nil, nil, errors.New("mcpServers must be an object")
		}
	}
	enabled := map[string]bool{}
	for _, name := range selected {
		enabled[name] = true
	}
	generated := map[string]map[string]any{}
	names := map[string]bool{}
	for name := range registry {
		names[name] = true
	}
	for name := range previous {
		names[name] = true
	}
	for name := range names {
		entry, registered := registry[name]
		if engine == "agy" && !enabled[name] {
			if _, owned := previous[name]; owned {
				delete(servers, name)
			}
			continue
		}
		if !registered {
			if _, owned := previous[name]; owned {
				delete(servers, name)
			}
			continue
		}
		nativeObj, err := native(entry, engine, enabled[name])
		if err != nil {
			return nil, nil, err
		}
		existing, exists := servers[name]
		object := map[string]any{}
		if exists {
			var valid bool
			object, valid = existing.(map[string]any)
			if !valid {
				return nil, nil, fmt.Errorf("MCP %q native registration is not object", name)
			}
		}
		prev, owned := previous[name]
		if exists && !owned && !sameManaged(object, nativeObj) {
			return nil, nil, fmt.Errorf("MCP %q conflicts with an existing native registration", name)
		}
		if owned {
			if err := removeManaged(object, prev); err != nil {
				return nil, nil, fmt.Errorf("MCP %q: %w", name, err)
			}
		}
		merge(object, nativeObj)
		servers[name] = object
		generated[name] = nativeObj
	}
	if engine == "pi" {
		normalized := map[string]string{}
		for name := range servers {
			key := strings.ReplaceAll(name, "-", "_")
			if prev, ok := normalized[key]; ok && prev != name {
				return nil, nil, fmt.Errorf("Pi MCP names %q and %q collide", prev, name)
			}
			normalized[key] = name
		}
	}
	data["mcpServers"] = servers
	next, _ := json.MarshalIndent(data, "", "  ")
	next = append(next, '\n')
	if bytes.Equal(old, next) {
		return nil, generated, nil
	}
	return &fileChange{path, old, next}, generated, nil
}

func sameManaged(existing, native map[string]any) bool {
	for key, v := range native {
		if !equalJSON(existing[key], v) {
			return false
		}
	}
	return true
}

func equalJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

func removeManaged(existing, previous map[string]any) error {
	for key, old := range previous {
		current, ok := existing[key]
		if !ok {
			continue
		}
		if children, ok := old.(map[string]any); ok {
			object, yes := current.(map[string]any)
			if !yes {
				return fmt.Errorf("managed %q changed", key)
			}
			if err := removeManaged(object, children); err != nil {
				return err
			}
			if len(object) == 0 {
				delete(existing, key)
			}
		} else {
			if !equalJSON(current, old) {
				return fmt.Errorf("managed %q changed", key)
			}
			delete(existing, key)
		}
	}
	return nil
}

func merge(dst, src map[string]any) {
	for key, v := range src {
		if nested, ok := v.(map[string]any); ok {
			existing, yes := dst[key].(map[string]any)
			if !yes {
				existing = map[string]any{}
			}
			merge(existing, nested)
			dst[key] = existing
		} else {
			dst[key] = v
		}
	}
}
