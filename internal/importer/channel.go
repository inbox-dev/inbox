package importer

import (
	"context"

	"github.com/inbox-dev/inbox/internal/channel"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

type CodexChannel struct{}

func (CodexChannel) ID() string { return "codex-import" }
func (CodexChannel) Sync(ctx context.Context, paths workspace.Paths, cfg settings.Config) error {
	return Sync(ctx, paths, cfg)
}

var _ channel.InboundChannel = CodexChannel{}
