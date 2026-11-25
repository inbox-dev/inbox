package api

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// Broker fans out watcher lifecycle events to SSE/NDJSON subscribers without
// ever blocking the watcher loop.
type Broker struct {
	mu   sync.RWMutex
	subs map[uint64]chan Event
	next atomic.Uint64
	seq  atomic.Uint64
}

func NewBroker() *Broker {
	return &Broker{subs: make(map[uint64]chan Event)}
}

// Emit publishes an event to all active subscribers.
func (b *Broker) Emit(eventType, taskID, status, message string, data map[string]any) {
	if b == nil {
		return
	}
	ev := Event{
		ID:        b.seq.Add(1),
		Type:      eventType,
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		TaskID:    taskID,
		Status:    status,
		Message:   message,
		Data:      data,
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, ch := range b.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

// Subscribe registers a subscriber channel that closes when ctx is canceled.
func (b *Broker) Subscribe(ctx context.Context) <-chan Event {
	ch := make(chan Event, 64)
	if b == nil {
		close(ch)
		return ch
	}
	id := b.next.Add(1)
	b.mu.Lock()
	b.subs[id] = ch
	b.mu.Unlock()
	go func() {
		<-ctx.Done()
		b.mu.Lock()
		delete(b.subs, id)
		close(ch)
		b.mu.Unlock()
	}()
	return ch
}
