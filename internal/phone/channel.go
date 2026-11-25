package phone

import (
	"context"

	"github.com/inbox-dev/inbox/internal/channel"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

type AppleNotesChannel struct{}

func (AppleNotesChannel) ID() string { return "apple-notes" }
func (AppleNotesChannel) Sync(ctx context.Context, paths workspace.Paths, cfg settings.Config) error {
	return Sync(ctx, paths, cfg)
}

var _ channel.InboundChannel = AppleNotesChannel{}
