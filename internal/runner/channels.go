package runner

import (
	"github.com/inbox-dev/inbox/internal/channel"
	"github.com/inbox-dev/inbox/internal/importer"
	"github.com/inbox-dev/inbox/internal/notice"
	"github.com/inbox-dev/inbox/internal/phone"
	"github.com/inbox-dev/inbox/internal/remote"
)

var channels = newChannelRegistry()

func newChannelRegistry() *channel.Registry {
	registry := channel.NewRegistry()
	for _, source := range []channel.InboundChannel{
		importer.CodexChannel{},
		phone.AppleNotesChannel{},
		remote.SyncDirChannel{},
	} {
		if err := registry.RegisterInbound(source); err != nil {
			panic(err)
		}
	}
	if err := registry.RegisterNotifier(notice.DesktopNotifier{}); err != nil {
		panic(err)
	}
	return registry
}
