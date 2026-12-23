package remote

import (
	"context"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

// SyncDirChannel exposes the pure-Markdown remote sync directory as a standard
// InboundChannel for the daemon loop.
type SyncDirChannel struct{}

func (SyncDirChannel) ID() string { return "remote" }

func (SyncDirChannel) Sync(ctx context.Context, p workspace.Paths, cfg settings.Config) error {
	defaultPreviewManager.Reconcile(ctx, p, cfg)
	return Sync(ctx, p, cfg)
}

func (SyncDirChannel) SyncWithTasks(ctx context.Context, p workspace.Paths, cfg settings.Config, tasks []workspace.Task) error {
	defaultPreviewManager.Reconcile(ctx, p, cfg)
	return SyncWithTasks(ctx, p, cfg, tasks)
}
