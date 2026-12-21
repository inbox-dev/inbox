package remote

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"

	"github.com/inbox-dev/inbox/internal/workspace"
)

const obsidianPluginID = "inbox-agents"

var obsidianPluginAssets = []string{"main.js", "manifest.json", "styles.css"}

// syncObsidianPlugin mirrors the workspace's installed inbox-agents Obsidian
// plugin into <remoteDir>/.obsidian/plugins/inbox-agents/ whenever the remote
// folder is already an Obsidian vault (has .obsidian/) and the local plugin
// assets change, keeping Obsidian Mobile seamlessly in sync via cloud drive.
func syncObsidianPlugin(p workspace.Paths, remoteDir string, st *syncState) {
	srcDir := filepath.Join(p.Root, ".obsidian", "plugins", obsidianPluginID)
	srcInfo, err := os.Stat(srcDir)
	if err != nil || !srcInfo.IsDir() {
		return
	}
	remoteObsidian := filepath.Join(remoteDir, ".obsidian")
	if info, err := os.Stat(remoteObsidian); err != nil || !info.IsDir() {
		return
	}
	dstDir := filepath.Join(remoteObsidian, "plugins", obsidianPluginID)
	syncedAny := false
	for _, asset := range obsidianPluginAssets {
		data, err := os.ReadFile(filepath.Join(srcDir, asset))
		if err != nil {
			continue
		}
		h := hashBytes(data)
		dstPath := filepath.Join(dstDir, asset)
		if st.PluginHashes[asset] == h {
			if _, statErr := os.Stat(dstPath); statErr == nil {
				continue
			}
		}
		if err := workspace.AtomicWrite(dstPath, data, 0600); err == nil {
			st.PluginHashes[asset] = h
			syncedAny = true
		}
	}
	if syncedAny {
		ensureRemoteCommunityPluginEnabled(filepath.Join(remoteObsidian, "community-plugins.json"))
	}
	ensureRemoteShowUnsupportedFiles(filepath.Join(remoteObsidian, "app.json"))
}

func ensureRemoteShowUnsupportedFiles(path string) {
	cfg := map[string]any{}
	if raw, ready, err := readRemoteFile(path); err == nil && ready {
		if len(raw) > 0 && json.Unmarshal(raw, &cfg) != nil {
			return
		}
	} else if err != nil && !os.IsNotExist(err) {
		return
	}
	if enabled, ok := cfg["showUnsupportedFiles"].(bool); ok && enabled {
		return
	}
	cfg["showUnsupportedFiles"] = true
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return
	}
	_ = workspace.AtomicWrite(path, append(raw, '\n'), 0600)
}

func ensureRemoteCommunityPluginEnabled(path string) {
	var plugins []string
	if raw, ready, err := readRemoteFile(path); err == nil && ready {
		if json.Unmarshal(raw, &plugins) != nil {
			return
		}
	} else if err != nil && !os.IsNotExist(err) {
		return
	}
	if slices.Contains(plugins, obsidianPluginID) {
		return
	}
	plugins = append(plugins, obsidianPluginID)
	raw, err := json.MarshalIndent(plugins, "", "  ")
	if err != nil {
		return
	}
	_ = workspace.AtomicWrite(path, append(raw, '\n'), 0600)
}
