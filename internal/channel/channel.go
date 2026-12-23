package channel

import (
	"context"
	"fmt"
	"sort"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

// InboundChannel imports requests from a user-controlled source.
type InboundChannel interface {
	ID() string
	Sync(context.Context, workspace.Paths, settings.Config) error
}

// TaskAwareInboundChannel is an optional InboundChannel capability that reuses
// a pre-loaded task snapshot instead of re-listing the entire workspace.
type TaskAwareInboundChannel interface {
	InboundChannel
	SyncWithTasks(context.Context, workspace.Paths, settings.Config, []workspace.Task) error
}

// TaskSink accepts a request without exposing how tasks are stored.
type TaskSink interface {
	Submit(context.Context, string, string) error
}

type Notification struct {
	WorkspaceRoot string
	TaskID        string
	Status        string
}

type Notifier interface {
	ID() string
	Notify(context.Context, settings.Config, Notification) error
}

// Registry contains only explicitly registered channels and notifiers.
type Registry struct {
	inbound   map[string]InboundChannel
	notifiers map[string]Notifier
}

func NewRegistry() *Registry {
	return &Registry{inbound: make(map[string]InboundChannel), notifiers: make(map[string]Notifier)}
}

func (r *Registry) RegisterInbound(item InboundChannel) error {
	if item == nil || item.ID() == "" {
		return fmt.Errorf("inbound channel needs an ID")
	}
	if _, exists := r.inbound[item.ID()]; exists {
		return fmt.Errorf("inbound channel %q already registered", item.ID())
	}
	r.inbound[item.ID()] = item
	return nil
}

func (r *Registry) RegisterNotifier(item Notifier) error {
	if item == nil || item.ID() == "" {
		return fmt.Errorf("notifier needs an ID")
	}
	if _, exists := r.notifiers[item.ID()]; exists {
		return fmt.Errorf("notifier %q already registered", item.ID())
	}
	r.notifiers[item.ID()] = item
	return nil
}

func (r *Registry) Inbound(id string) (InboundChannel, bool) {
	item, ok := r.inbound[id]
	return item, ok
}

func (r *Registry) Notifier(id string) (Notifier, bool) {
	item, ok := r.notifiers[id]
	return item, ok
}

func (r *Registry) InboundIDs() []string {
	ids := make([]string, 0, len(r.inbound))
	for id := range r.inbound {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (r *Registry) InboundChannels() []InboundChannel {
	ids := r.InboundIDs()
	out := make([]InboundChannel, 0, len(ids))
	for _, id := range ids {
		out = append(out, r.inbound[id])
	}
	return out
}
