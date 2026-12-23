package remote

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/inbox-dev/inbox/internal/workspace"
)

const obsidianPluginID = "inbox-agents"

var (
	obsidianPluginAssets = []string{"main.js", "manifest.json", "styles.css"}
	pluginAssetStamps    sync.Map // srcPath -> cachedPluginAsset
)

type cachedPluginAsset struct {
	info   os.FileInfo
	stable bool
	hash   string
}

func cachedPluginHash(srcPath string) (string, []byte, error) {
	info, err := os.Stat(srcPath)
	if err != nil {
		return "", nil, err
	}
	if v, ok := pluginAssetStamps.Load(srcPath); ok {
		prev := v.(cachedPluginAsset)
		if prev.stable && prev.info.Size() == info.Size() && prev.info.ModTime().Equal(info.ModTime()) && os.SameFile(prev.info, info) {
			return prev.hash, nil, nil
		}
	}
	readAt := time.Now()
	data, err := os.ReadFile(srcPath)
	if err != nil {
		return "", nil, err
	}
	h := hashBytes(data)
	pluginAssetStamps.Store(srcPath, cachedPluginAsset{
		info:   info,
		stable: readAt.Sub(info.ModTime()) >= 2*time.Second,
		hash:   h,
	})
	return h, data, nil
}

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
		srcPath := filepath.Join(srcDir, asset)
		h, data, err := cachedPluginHash(srcPath)
		if err != nil {
			continue
		}
		dstPath := filepath.Join(dstDir, asset)
		if st.PluginHashes[asset] == h {
			if _, statErr := os.Stat(dstPath); statErr == nil {
				continue
			}
		}
		if data == nil {
			data, err = os.ReadFile(srcPath)
			if err != nil {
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
