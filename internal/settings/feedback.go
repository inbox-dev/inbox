package settings

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"reflect"
	"sort"
	"strings"
)

// ConfigDigest identifies settings without publishing values (or credentials).
func ConfigDigest(c Config) string {
	raw, _ := json.Marshal(c)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ConfigSourceHash lets status distinguish a later edit from an acknowledged one,
// including malformed JSON that cannot be decoded as Config.
func ConfigSourceHash(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return sourceHash(raw)
}

func sourceHash(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ChangedKeys reports leaf paths only, so status and logs never copy config values.
func ChangedKeys(old, next Config) []string {
	object := func(c Config) map[string]any {
		raw, _ := json.Marshal(c)
		var v map[string]any
		_ = json.Unmarshal(raw, &v)
		return v
	}
	keys := []string{}
	var walk func(string, any, any)
	walk = func(prefix string, a, b any) {
		if reflect.DeepEqual(a, b) {
			return
		}
		am, aok := a.(map[string]any)
		bm, bok := b.(map[string]any)
		if aok && bok {
			seen := map[string]bool{}
			for key := range am {
				seen[key] = true
			}
			for key := range bm {
				seen[key] = true
			}
			for key := range seen {
				path := key
				if prefix != "" {
					path = prefix + "." + key
				}
				walk(path, am[key], bm[key])
			}
			return
		}
		keys = append(keys, prefix)
	}
	walk("", object(old), object(next))
	sort.Strings(keys)
	return keys
}

// ChangeMessage describes the actual boundary of a setting, not just a save.
func ChangeMessage(language, key string) string {
	pick := func(en, zh string) string {
		if language == "zh" {
			return zh
		}
		return en
	}
	switch {
	case key == "native_config_mode":
		return pick("Future rounds inherit the agent's native Skills/MCP configuration when set to inherit; Inbox does not publish capabilities in that mode. Managed mode publishes before dispatch.", "设为 inherit 后，后续轮次沿用执行器原生 Skills/MCP 配置，Inbox 不再发布能力；managed 模式在派发前同步。")
	case key == "codex_sandbox":
		return pick("Future Codex rounds use this sandbox setting. Existing rounds keep their launch setting.", "后续 Codex 轮次采用这个沙箱设置；正在跑的轮次保留启动时的设置。")
	case key == "default_executor" || strings.HasPrefix(key, "engines.") && (strings.HasSuffix(key, ".model") || strings.HasSuffix(key, ".reasoning_effort")):
		return pick("New sessions use this default; existing conversations keep their agent and model.", "新会话使用这个默认值；已有会话保留原执行器和模型。")
	case strings.HasPrefix(key, "engines.") && (strings.HasSuffix(key, ".skills") || strings.HasSuffix(key, ".mcp")):
		return pick("In managed mode, selected capabilities publish before the next round and affect the native CLI. In inherit mode, Inbox leaves native capabilities with their existing owner. Current rounds do not reload.", "managed 模式下，所选能力在下一轮前同步并影响原生 CLI；inherit 模式下，Inbox 沿用现有配置。正在跑的轮次不重载。")
	case key == "unattended":
		return pick("When enabled, queued requests can start on the next scan. When disabled, no new rounds start; running rounds continue.", "开启后排队委托可在下次扫描启动；关闭后不再启动新轮次，正在跑的轮次继续。")
	case key == "mode":
		return pick("Controls execution mode.", "用于控制执行模式。")
	case key == "language":
		return pick("Menus and new receipts use this language; existing conversation text is unchanged. Custom contracts are preserved.", "菜单和新回执使用所选语言，历史正文不翻译，自定义约定会保留。")
	case key == "default_project" || key == "auto_classify":
		return pick("Applies to incoming requests; existing tasks keep their project. Explicit request fields take precedence.", "作用于后续收件；已有任务保留项目，委托中明确填写的值优先。")
	case key == "review_seconds":
		return pick("On the next scan, completed tasks without replies may archive according to the new retention period, including existing completed tasks.", "下次扫描按新时长归档无答复的已完成任务，已有完成任务也适用。")
	case key == "scratch_days":
		return pick("On the next scan, archived task scratch files may be removed according to the new retention period.", "下次扫描按新保留天数清理已归档任务的过程文件。")
	case strings.HasPrefix(key, "plugins."):
		return pick("Future dispatch uses the plugin selection. Disabling preserves its data; maintenance controls future scheduled work.", "后续派发采用新插件选择；停用保留数据，自动整理开关控制后续计划任务。")
	case strings.HasPrefix(key, "notification"):
		return pick("Future rounds use the new notification settings; running rounds keep the settings captured at launch.", "后续轮次使用新的通知设置；正在跑的轮次保留启动时的设置。")
	case strings.HasPrefix(key, "projects.") || strings.HasPrefix(key, "engines."):
		return pick("Applies at the next dispatch; running processes keep their current directory and command.", "下次派发采用新配置；运行中的进程保留当前目录和命令。")
	default:
		return pick("The watcher reads this on its next scan; no service restart is needed.", "监视进程在下次扫描读取，不需要重启服务。")
	}
}

func ChangeSummary(language string, keys []string) string {
	parts := []string{}
	seen := map[string]bool{}
	for _, key := range keys {
		message := ChangeMessage(language, key)
		if !seen[message] {
			parts = append(parts, message)
			seen[message] = true
		}
	}
	return strings.Join(parts, "\n")
}

type ConfigStatus struct {
	State      string   `json:"state"`
	Updated    string   `json:"updated"`
	Keys       []string `json:"keys"`
	Message    string   `json:"message"`
	Digest     string   `json:"digest,omitempty"`
	SourceHash string   `json:"source_hash,omitempty"`
}
