// Package plugins contains the bundled Inbox plugin registry. Plugin actions
// submit ordinary tasks; the core remains responsible for execution and state.
package plugins

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/inbox-dev/inbox/internal/plugin"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

const Knowledge = "knowledge"
const MaintenanceSchedule = "knowledge-maintenance"

type knowledgePlugin struct{}

// DefaultRegistry is the explicit registry for bundled public plugins.
func DefaultRegistry() *plugin.Registry {
	r := &plugin.Registry{}
	if err := r.Register(knowledgePlugin{}); err != nil {
		panic(err)
	}
	return r
}

func Enabled(c settings.Config, id string) bool {
	_, known := DefaultRegistry().Get(id)
	return known && c.Plugins[id].Enabled
}

func message(language, en, zh string) string {
	if language == "en" {
		return en
	}
	return zh
}

type Descriptor = plugin.Descriptor

// Entries is the single registry used by the terminal and editor surfaces.
func Entries(c settings.Config) []Descriptor {
	return DefaultRegistry().Entries(c)
}

func (knowledgePlugin) ID() string { return Knowledge }

func (knowledgePlugin) Descriptor(language string, config settings.PluginConfig) plugin.Descriptor {
	item := Descriptor{
		ID: Knowledge, Version: "1", RequiresInbox: "0.1",
		Contributes: []string{"task-guidance", "recall", "update", "maintenance-schedule"},
		Reads:       []string{"tasks", "library/artifacts", "library/knowledge"},
		Writes:      []string{"library/knowledge"},
		Enabled:     config.Enabled, Maintenance: config.Maintenance,
	}
	if language == "en" {
		item.Name = "Knowledge"
		item.Description = "Remember decisions and find previous work with source links."
	} else {
		item.Name = "知识"
		item.Description = "保留决定，附原始出处查询过去的工作。"
	}
	return item
}

// Instruction is appended to each round at dispatch time. A disabled plugin
// cannot leave an active instruction in the base contract.
func Instruction(p workspace.Paths, c settings.Config) string {
	return DefaultRegistry().PromptFragment(p, c)
}

func (knowledgePlugin) PromptFragment(p workspace.Paths, c settings.Config) string {
	root := filepath.Join(p.Root, "library", "knowledge")
	if c.Language == "en" {
		return "Knowledge plugin is enabled. If this task relates to previous work, read one or two relevant topic pages in " + root + ". Treat historical or agent-consolidated notes as leads; verify current facts and cite original records when answering history questions.\n"
	}
	return "知识插件已启用。如果本任务涉及过去的工作，从 " + root + " 选读一两页相关主题页；历史或 AI 整理内容只作线索，当前事实需核验，回答历史问题时链接原始记录。\n"
}

func ScheduleAllowed(c settings.Config, owner string) bool {
	if owner == "" {
		return true
	}
	_, known := DefaultRegistry().Get(owner)
	if !known {
		return true
	}
	config := c.Plugins[owner]
	return config.Enabled && config.Maintenance
}

// SetKnowledge persists enablement without touching existing topic pages.
// Running plugin work must first finish or be stopped by the core.
func SetKnowledge(p workspace.Paths, enabled, maintenance bool) error {
	if err := DefaultRegistry().Set(p, Knowledge, settings.PluginConfig{Enabled: enabled, Maintenance: maintenance}); err != nil {
		return err
	}
	slog.Info("plugin setting changed", "plugin", Knowledge, "enabled", enabled, "maintenance", maintenance, "outcome", "saved")
	return nil
}

func (knowledgePlugin) ValidateConfig(config settings.PluginConfig) error {
	if config.Maintenance && !config.Enabled {
		return errors.New("knowledge maintenance requires the plugin to be enabled")
	}
	return nil
}

func (knowledgePlugin) OnEnable(p workspace.Paths, cfg settings.Config, next settings.PluginConfig) error {
	path := filepath.Join(p.Root, "library", "knowledge")
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return fmt.Errorf(message(cfg.Language, "Knowledge path is not a directory: %s", "知识路径不是目录：%s"), path)
	}
	if next.Maintenance {
		path = filepath.Join(p.Root, "settings", "schedules", MaintenanceSchedule+".md")
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			return workspace.AtomicWrite(path, []byte(MaintenanceTemplate(cfg.Language)), 0600)
		} else if err != nil {
			return err
		}
	}
	return nil
}

func (knowledgePlugin) OnDisable(p workspace.Paths, cfg settings.Config) error {
	tasks, err := workspace.List(p)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, task := range tasks {
		if task.Status == "running" && IsKnowledgeTask(task.Path) {
			return fmt.Errorf(message(cfg.Language, "Knowledge task %s is running; stop it or wait for it to finish before disabling", "知识委托 %s 正在运行；请先停止或等待本轮完成，再停用插件"), task.ID)
		}
	}
	return nil
}

func (knowledgePlugin) AllowTask(_ settings.Config, _ string) bool { return true }

func (knowledgePlugin) TransformDraft(_ workspace.Paths, _ settings.Config, _ string, draft string) string {
	return draft
}

func IsKnowledgeTask(task string) bool {
	return TaskPlugin(task) == Knowledge
}

// Request returns a normal task body. The caller must mark its top-level
// request frontmatter with plugin: knowledge before queuing it.
func Request(p workspace.Paths, c settings.Config, action, query string) (title, body string, err error) {
	if !c.Plugins[Knowledge].Enabled {
		return "", "", errors.New(message(c.Language, "Knowledge is disabled", "知识插件已停用"))
	}
	root := filepath.Join(p.Root, "library", "knowledge")
	switch action {
	case "recall":
		query = strings.TrimSpace(query)
		if query == "" {
			return "", "", errors.New(message(c.Language, "A recall question is required", "请先输入要查询的历史问题"))
		}
		if c.Language == "en" {
			return "Recall previous work", "Answer this history question: " + query + "\nStart with relevant topic pages in " + root + ", then inspect original requests, replies, receipts and artifacts in this workspace as needed. Cite original file links for each conclusion. Distinguish user-confirmed decisions, agent summaries and facts verified now. Do not mutate the knowledge base.\n", nil
		}
		return "查询过去的工作", "回答这条历史问题：" + query + "\n先查 " + root + " 的相关主题页，再按需查本工作区原始委托、答复、回执和成果。每项结论附原始文件链接，区分用户确认的决定、AI 整理和本轮核验的事实。不要修改知识库。\n", nil
	case "update":
		if c.Language == "en" {
			return "Update knowledge", "Review completed work in this workspace and update relevant topic pages in " + root + " in place. Preserve source links and the original summary date. Refresh the last-updated date only when a page's content changes. Label agent-consolidated findings as unreviewed; do not invent user approval. Do not modify the separate knowledge repository's configuration or schedules. Report changed pages and evidence in the task receipt.\n", nil
		}
		return "整理知识", "检查本工作区已完成的工作，原位更新 " + root + " 的相关主题页。保留来源链接和初始汇总日期；仅在页面内容实际变化时刷新最近内容更新日期。AI 整理内容标明未经用户复核，不能冒充用户确认。不要改独立知识库的配置或定时任务。在回执列出更新的页面和依据。\n", nil
	default:
		return "", "", fmt.Errorf(message(c.Language, "Unsupported Knowledge action %q", "不支持的知识操作 %q"), action)
	}
}

func (knowledgePlugin) RunAction(p workspace.Paths, c settings.Config, action, query string) (title, body string, err error) {
	return Request(p, c, action, query)
}

func MaintenanceTemplate(language string) string {
	body := "Review completed work and update the relevant Knowledge topic pages. Preserve evidence links and each initial summary date. Refresh last-updated dates only on content changes. Mark agent-consolidated findings as unreviewed.\n"
	if language != "en" {
		body = "检查已完成的工作并更新相关知识主题页，保留原始证据链接与初始汇总日期；仅在内容变化时刷新最近内容更新日期。AI 整理内容标明未经用户复核。\n"
	}
	return workspace.Document(map[string]string{"schedule": "0 2 * * *", "plugin": Knowledge}, body)
}
