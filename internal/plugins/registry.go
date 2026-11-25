package plugins

import (
	"os"
	"path/filepath"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

// AllowTask checks the plugin named by a request or schedule.
func AllowTask(c settings.Config, id, task string) bool {
	return DefaultRegistry().AllowTask(c, id, task)
}

// TaskPlugin reads the plugin declared by a task's request frontmatter.
func TaskPlugin(task string) string {
	raw, err := os.ReadFile(filepath.Join(task, "request.md"))
	if err != nil {
		return ""
	}
	fields, _ := workspace.ReadDocument(string(raw))
	return fields["plugin"]
}

func TaskAllowed(c settings.Config, task string) bool {
	return AllowTask(c, TaskPlugin(task), task)
}

func TransformDraft(p workspace.Paths, c settings.Config, task, draft string) string {
	return DefaultRegistry().TransformDraft(p, c, task, draft)
}

func Set(p workspace.Paths, id string, config settings.PluginConfig) error {
	return DefaultRegistry().Set(p, id, config)
}

func RunAction(p workspace.Paths, c settings.Config, id, action, query string) (title, body string, err error) {
	return DefaultRegistry().RunAction(p, c, id, action, query)
}
