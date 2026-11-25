package channel

import (
	"context"
	"testing"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

type inboundStub struct{ id string }

func (s inboundStub) ID() string                                                   { return s.id }
func (s inboundStub) Sync(context.Context, workspace.Paths, settings.Config) error { return nil }

type notifierStub struct{ id string }

func (s notifierStub) ID() string                                                  { return s.id }
func (s notifierStub) Notify(context.Context, settings.Config, Notification) error { return nil }

func TestRegistryRequiresExplicitUniqueEntries(t *testing.T) {
	r := NewRegistry()
	if _, ok := r.Inbound("phone"); ok {
		t.Fatal("channel registered implicitly")
	}
	if err := r.RegisterInbound(inboundStub{"phone"}); err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterInbound(inboundStub{"phone"}); err == nil {
		t.Fatal("duplicate channel accepted")
	}
	if _, ok := r.Inbound("phone"); !ok {
		t.Fatal("registered channel missing")
	}
	if list := r.InboundChannels(); len(list) != 1 || list[0].ID() != "phone" {
		t.Fatalf("unexpected inbound channels: %+v", list)
	}
	if err := r.RegisterNotifier(notifierStub{"desktop"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Notifier("desktop"); !ok {
		t.Fatal("registered notifier missing")
	}
}
