package remote

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ProviderCandidate describes an auto-detected local cloud sync folder.
type ProviderCandidate struct {
	ID           string `json:"id"`
	Label        string `json:"label"`
	SuggestedDir string `json:"suggested_dir"`
}

const checkFileName = "_remote-check.md"

// DetectProviders scans common local cloud-sync folders for the given OS.
func DetectProviders(home, goos string) []ProviderCandidate {
	switch goos {
	case "darwin":
		return detectDarwinProviders(home)
	case "windows":
		return detectWindowsProviders(home)
	default:
		return detectLinuxProviders(home)
	}
}

func detectDarwinProviders(home string) []ProviderCandidate {
	var out []ProviderCandidate
	addIfDir := func(id, label, base string) {
		if info, err := os.Stat(base); err == nil && info.IsDir() {
			out = append(out, ProviderCandidate{ID: id, Label: label, SuggestedDir: filepath.Join(base, "InboxRemote")})
		}
	}
	addIfDir("obsidian-icloud", "iCloud Drive (Obsidian Vault)", filepath.Join(home, "Library", "Mobile Documents", "iCloud~md~obsidian", "Documents"))
	addIfDir("icloud", "iCloud Drive", filepath.Join(home, "Library", "Mobile Documents", "com~apple~CloudDocs"))
	cloudStorage := filepath.Join(home, "Library", "CloudStorage")
	if entries, err := os.ReadDir(cloudStorage); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			base := filepath.Join(cloudStorage, e.Name())
			switch {
			case strings.HasPrefix(e.Name(), "OneDrive"):
				out = append(out, ProviderCandidate{ID: "onedrive", Label: "OneDrive (" + e.Name() + ")", SuggestedDir: filepath.Join(base, "InboxRemote")})
			case strings.HasPrefix(e.Name(), "GoogleDrive"):
				out = append(out, ProviderCandidate{ID: "gdrive", Label: "Google Drive (" + e.Name() + ")", SuggestedDir: filepath.Join(base, "My Drive", "InboxRemote")})
			case e.Name() == "Dropbox":
				out = append(out, ProviderCandidate{ID: "dropbox", Label: "Dropbox", SuggestedDir: filepath.Join(base, "InboxRemote")})
			}
		}
	}
	addIfDir("dropbox", "Dropbox", filepath.Join(home, "Dropbox"))
	addIfDir("syncthing", "Syncthing (~/Sync)", filepath.Join(home, "Sync"))
	return dedupeProviders(out)
}

func detectWindowsProviders(home string) []ProviderCandidate {
	var out []ProviderCandidate
	addIfDir := func(id, label, base string) {
		if base == "" {
			return
		}
		if info, err := os.Stat(base); err == nil && info.IsDir() {
			out = append(out, ProviderCandidate{ID: id, Label: label, SuggestedDir: filepath.Join(base, "InboxRemote")})
		}
	}
	addIfDir("onedrive", "OneDrive", os.Getenv("OneDrive"))
	addIfDir("onedrive", "OneDrive", filepath.Join(home, "OneDrive"))
	addIfDir("dropbox", "Dropbox", filepath.Join(home, "Dropbox"))
	addIfDir("gdrive", "Google Drive", filepath.Join(home, "Google Drive"))
	addIfDir("syncthing", "Syncthing", filepath.Join(home, "Sync"))
	return dedupeProviders(out)
}

func detectLinuxProviders(home string) []ProviderCandidate {
	var out []ProviderCandidate
	for _, spec := range []struct{ id, label, rel string }{
		{"syncthing", "Syncthing (~/Sync)", "Sync"},
		{"dropbox", "Dropbox (~/Dropbox)", "Dropbox"},
		{"onedrive", "OneDrive (~/OneDrive)", "OneDrive"},
		{"nextcloud", "Nextcloud (~/Nextcloud)", "Nextcloud"},
	} {
		base := filepath.Join(home, spec.rel)
		if info, err := os.Stat(base); err == nil && info.IsDir() {
			out = append(out, ProviderCandidate{ID: spec.id, Label: spec.label, SuggestedDir: filepath.Join(base, "InboxRemote")})
		}
	}
	return out
}

func dedupeProviders(in []ProviderCandidate) []ProviderCandidate {
	seen := map[string]bool{}
	var out []ProviderCandidate
	for _, item := range in {
		key := filepath.Clean(item.SuggestedDir)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, item)
	}
	return out
}

// MobileGuide returns concise, provider-specific phone setup steps.
func MobileGuide(providerID, dir, lang string) string {
	folder := filepath.Base(dir)
	if strings.HasPrefix(strings.ToLower(lang), "zh") {
		return mobileGuideZH(providerID, folder, dir)
	}
	return mobileGuideEN(providerID, folder, dir)
}

func mobileGuideZH(providerID, folder, dir string) string {
	switch providerID {
	case "obsidian-icloud":
		return fmt.Sprintf("手机端 3 步上手（Obsidian + iCloud）：\n  1. 在 iPhone 打开 Obsidian，新建/打开 iCloud 里的轻库 \"%s\"\n  2. 打开 action/%s，点一下 [ ] confirm 复选框\n  3. 后续在任意回执末尾勾选 [x] send / close / later 即可直接操控电脑任务", folder, checkFileName)
	case "icloud":
		return fmt.Sprintf("手机端 3 步上手（iCloud Drive）：\n  1. 在 iPhone 用支持编辑 Markdown 的 App（推荐 Obsidian / iA Writer / Taio）打开 iCloud 云盘中的 \"%s\"（注：系统自带「文件」App 对 .md 为只读）\n  2. 打开 action/%s，点一下 [ ] confirm 复选框\n  3. 后续写完回复勾选 [x] send，或直接勾选 [x] close 归档", folder, checkFileName)
	case "onedrive", "gdrive", "dropbox":
		return fmt.Sprintf("手机端 3 步上手（%s）：\n  1. 在手机用支持直连该网盘的 Markdown App（如 iA Writer / Taio / Obsidian + Remotely Save，或 Android 用 FolderSync 同步到本地配 Obsidian/Markor）打开目录 \"%s\"\n  2. 打开 action/%s，点一下 [ ] confirm 复选框\n  3. 后续勾选 [x] send / close / later 即可遥控电脑上的同一份文件", providerID, folder, checkFileName)
	case "syncthing":
		return fmt.Sprintf("手机端 3 步上手（Syncthing，iOS / Android 通用）：\n  1. 在 Syncthing 里把 \"%s\" 共享同步到手机本地目录\n  2. 用 Obsidian Mobile 或 Markor 直接打开该目录\n  3. 打开 action/%s，点一下 [ ] confirm 复选框完成联通测试", dir, checkFileName)
	default:
		return fmt.Sprintf("手机端 3 步上手：\n  1. 用你偏好的网盘/同步工具把 \"%s\" 同步到手机\n  2. 用任意 Markdown 编辑器（如 Obsidian / iA Writer / Taio / Markor）打开该目录\n  3. 打开 action/%s，点一下 [ ] confirm 复选框完成联通测试", dir, checkFileName)
	}
}

func mobileGuideEN(providerID, folder, dir string) string {
	switch providerID {
	case "obsidian-icloud":
		return fmt.Sprintf("Phone setup (Obsidian + iCloud):\n  1. Open Obsidian on iPhone and open the iCloud vault \"%s\"\n  2. Open action/%s and tap the [ ] confirm checkbox\n  3. On any task receipt, tap [x] send, close, or later to control your computer", folder, checkFileName)
	case "icloud":
		return fmt.Sprintf("Phone setup (iCloud Drive):\n  1. Open \"%s\" in a Markdown editor (Obsidian / iA Writer / Taio; iOS Files app is read-only for .md)\n  2. Open action/%s and tap [ ] confirm\n  3. Use [x] send / close / later on any receipt to sync back to your computer", folder, checkFileName)
	case "onedrive", "gdrive", "dropbox":
		return fmt.Sprintf("Phone setup (%s):\n  1. Open \"%s\" in a Markdown app that supports this drive (iA Writer / Taio / Obsidian + Remotely Save, or Android FolderSync + Obsidian/Markor)\n  2. Open action/%s and tap [ ] confirm\n  3. Use [x] send / close / later on any receipt", providerID, folder, checkFileName)
	case "syncthing":
		return fmt.Sprintf("Phone setup (Syncthing, Android / iOS):\n  1. Share \"%s\" to your phone via Syncthing\n  2. Open the synced folder in Obsidian Mobile or Markor\n  3. Open action/%s and tap [ ] confirm", dir, checkFileName)
	default:
		return fmt.Sprintf("Phone setup:\n  1. Sync \"%s\" to your phone with your preferred sync tool\n  2. Open it in any Markdown editor (Obsidian / iA Writer / Taio / Markor)\n  3. Open action/%s and tap [ ] confirm", dir, checkFileName)
	}
}

// WriteCheckFile creates a temporary remote-only test card without polluting local tasks.
func WriteCheckFile(remoteDir, viewStyle, lang string) (string, error) {
	actionDir := workspaceActionDir(remoteDir, viewStyle)
	if err := os.MkdirAll(actionDir, 0700); err != nil {
		return "", err
	}
	path := filepath.Join(actionDir, checkFileName)
	body := "# Inbox Remote Connection Check\n\nTap the checkbox below on your phone to verify bidirectional sync:\n\n- [ ] confirm\n"
	if strings.HasPrefix(strings.ToLower(lang), "zh") {
		body = "# Inbox 远程同步联通测试\n\n在手机上点一下下面的复选框，验证手机与电脑的双向文件同步：\n\n- [ ] confirm\n"
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		return "", err
	}
	return path, nil
}

// CheckConfirmed reports whether the user checked [x] confirm on the test card.
func CheckConfirmed(path string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return checkedControls(string(raw))["confirm"]
}

// RemoveCheckFile cleans up the temporary remote-only test card.
func RemoveCheckFile(path string) {
	_ = os.Remove(path)
}

func workspaceActionDir(remoteDir, viewStyle string) string {
	if viewStyle == "numbered" {
		return filepath.Join(remoteDir, "0-action")
	}
	return filepath.Join(remoteDir, "action")
}
