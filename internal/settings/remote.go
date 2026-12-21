package settings

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	DefaultRemoteSubmitMode          = "checkbox"
	DefaultRemoteQuietSeconds        = 5
	DefaultRemoteDoingRefreshSeconds = 15
	DefaultRemoteMaxArtifactKB       = 5120
	DefaultRemoteCacheDays           = 7
	DefaultRemotePreviewListen       = "0.0.0.0:9741"
)

// RemotePreview configures an optional read-only HTTP file preview server for
// remote clients (LAN, Tailscale, WireGuard, Cloudflare Tunnel, etc.).
type RemotePreview struct {
	Enabled bool   `json:"enabled,omitempty"`
	Listen  string `json:"listen,omitempty"`
	BaseURL string `json:"base_url,omitempty"`
}

func (p RemotePreview) EffectiveListen() string {
	if addr := strings.TrimSpace(p.Listen); addr != "" {
		return addr
	}
	return DefaultRemotePreviewListen
}

func (p RemotePreview) EffectiveBaseURL() string {
	return strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
}

// Remote configures a pure-Markdown mirror directory synced by any user-chosen
// file sync tool (iCloud Drive, OneDrive, Syncthing, Dropbox, Obsidian Sync, etc.).
type Remote struct {
	Enabled             bool          `json:"enabled,omitempty"`
	Dir                 string        `json:"dir,omitempty"`
	SubmitMode          string        `json:"submit_mode,omitempty"`
	NotifyURL           string        `json:"notify_url,omitempty"`
	QuietSeconds        int           `json:"quiet_seconds,omitempty"`
	DoingRefreshSeconds int           `json:"doing_refresh_seconds,omitempty"`
	MaxArtifactKB       int           `json:"max_artifact_kb,omitempty"`
	CacheDays           int           `json:"cache_days,omitempty"`
	Preview             RemotePreview `json:"preview,omitempty"`
}

func (r Remote) EffectiveSubmitMode() string {
	if mode := strings.ToLower(strings.TrimSpace(r.SubmitMode)); mode != "" {
		return mode
	}
	return DefaultRemoteSubmitMode
}

func (r Remote) EffectiveQuietSeconds() int {
	if r.QuietSeconds > 0 {
		return r.QuietSeconds
	}
	return DefaultRemoteQuietSeconds
}

func (r Remote) EffectiveDoingRefreshSeconds() int {
	if r.DoingRefreshSeconds > 0 {
		return r.DoingRefreshSeconds
	}
	return DefaultRemoteDoingRefreshSeconds
}

func (r Remote) EffectiveMaxArtifactKB() int {
	if r.MaxArtifactKB > 0 {
		return r.MaxArtifactKB
	}
	return DefaultRemoteMaxArtifactKB
}

func (r Remote) EffectiveCacheDays() int {
	if r.CacheDays > 0 {
		return r.CacheDays
	}
	return DefaultRemoteCacheDays
}

// ResolvedDir expands a leading "~/" (or "~\\") to the current user's home directory.
func (r Remote) ResolvedDir() (string, error) {
	raw := strings.TrimSpace(r.Dir)
	if raw == "" {
		return "", nil
	}
	if raw == "~" || strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		if raw == "~" {
			return filepath.Clean(home), nil
		}
		return filepath.Clean(filepath.Join(home, raw[2:])), nil
	}
	return filepath.Clean(raw), nil
}

func validatePhoneAndRemote(c Config) error {
	for _, value := range []string{c.Phone.Account, c.Phone.Folder} {
		if strings.ContainsAny(value, "\r\n\x00") {
			return fmt.Errorf("phone account and folder cannot contain control characters")
		}
	}
	if c.Phone.Enabled && (strings.TrimSpace(c.Phone.Account) == "" || strings.TrimSpace(c.Phone.Folder) == "") {
		return fmt.Errorf("enabled phone sync needs account and folder")
	}
	return validateRemote(c.Remote)
}

func validateRemote(r Remote) error {
	if strings.ContainsAny(r.Dir, "\r\n\x00") || strings.ContainsAny(r.SubmitMode, "\r\n\x00") || strings.ContainsAny(r.NotifyURL, " \t\r\n\x00") {
		return fmt.Errorf("remote config cannot contain control characters")
	}
	if u := strings.TrimSpace(r.NotifyURL); u != "" && !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
		return fmt.Errorf("remote notify_url must start with http:// or https://")
	}
	mode := strings.ToLower(strings.TrimSpace(r.SubmitMode))
	if mode != "" && mode != "checkbox" && mode != "quiet" {
		return fmt.Errorf("remote submit_mode must be checkbox or quiet")
	}
	if r.QuietSeconds < 0 || r.DoingRefreshSeconds < 0 || r.MaxArtifactKB < 0 || r.CacheDays < 0 {
		return fmt.Errorf("remote timing and limit values cannot be negative")
	}
	dir := strings.TrimSpace(r.Dir)
	if dir != "" && !filepath.IsAbs(dir) && !strings.HasPrefix(dir, "~/") && !strings.HasPrefix(dir, `~\`) {
		return fmt.Errorf("remote dir must be an absolute path or start with ~/")
	}
	if r.Enabled && dir == "" {
		return fmt.Errorf("enabled remote sync needs dir")
	}
	if strings.ContainsAny(r.Preview.Listen, " \t\r\n\x00") || strings.ContainsAny(r.Preview.BaseURL, " \t\r\n\x00") {
		return fmt.Errorf("remote preview config cannot contain whitespace or control characters")
	}
	if u := strings.TrimSpace(r.Preview.BaseURL); u != "" && !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		return fmt.Errorf("remote preview base_url must start with http:// or https://")
	}
	return nil
}
