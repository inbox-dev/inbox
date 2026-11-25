package notice

import (
	"context"

	"github.com/inbox-dev/inbox/internal/channel"
	"github.com/inbox-dev/inbox/internal/settings"
)

type DesktopNotifier struct{}

func (DesktopNotifier) ID() string { return "desktop" }
func (DesktopNotifier) Notify(ctx context.Context, cfg settings.Config, n channel.Notification) error {
	return Send(ctx, cfg, n.WorkspaceRoot, n.TaskID, n.Status)
}

var _ channel.Notifier = DesktopNotifier{}
