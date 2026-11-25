package runner

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

// adoptProcess re-attaches live stream/progress observation to a surviving
// executor across a hot reload or watcher crash. It never replays the request,
// only signals a PID after verifying its start identity, and supports repeated
// hot-reload handoffs without killing the child.
func (s *Service) adoptProcess(ctx context.Context, cfg settings.Config, task workspace.Task, meta workspace.Meta) error {
	roundID := meta.RoundID
	if roundID == "" {
		roundID = meta.Started
	}
	state := &eventState{session: meta.SessionID, roundID: roundID}
	if meta.RoundStarted == meta.RoundID && meta.RoundID != "" {
		state.executionSession = meta.ExecutionSessionID
		state.executionStartedAt = meta.ExecutionStartedAt
		state.executionStartEvent = meta.ExecutionStartEvent
	}
	if n := len(meta.Runs); n > 0 && meta.Runs[n-1].RoundID == meta.RoundID && !meta.Runs[n-1].SessionConfirmed {
		state.expectedSession = meta.Runs[n-1].SessionID
	}

	replayUntil := int64(0)
	if ts, ok := readTailState(task.Path, roundID); ok {
		replayUntil = ts.StreamOffset
	} else if fileSizeOrZero(filepath.Join(task.Path, ".run", "progress.log")) > 0 {
		// Upgrading from a watcher that did not persist tail-state.json: replay
		// existing stream lines silently to reconstruct state without duplicating
		// progress entries already emitted before restart.
		replayUntil = fileSizeOrZero(filepath.Join(task.Path, ".run", "stream.jsonl"))
	}

	read, write, err := os.Pipe()
	if err != nil {
		return err
	}

	job := &process{
		state:    state,
		adopted:  true,
		detachCh: make(chan struct{}),
		done:     make(chan struct{}),
	}
	job.cancel = func() { stopOwnedProcess(meta.PID, meta.ProcessIdentity) }
	s.mu.Lock()
	if s.active[task.ID] != nil {
		s.mu.Unlock()
		_ = read.Close()
		_ = write.Close()
		return nil
	}
	s.active[task.ID] = job
	s.mu.Unlock()

	alive := processMatches(meta.PID, meta.ProcessIdentity)
	slog.Info("process recovery started", "task", task.ID, "pid", meta.PID, "identity_matches", alive, "replay_until", replayUntil)

	watchCtx, cancelWatch := context.WithCancel(context.Background())
	var cliWatchDone chan struct{}
	if cfg.BoxMode() && meta.Engine == "agy" && alive {
		cliWatchDone = make(chan struct{})
		go func() {
			defer close(cliWatchDone)
			watchAgyProgress(watchCtx, task.Path, roundID, state, true)
		}()
	}

	drained := make(chan struct{})
	go func() {
		defer close(drained)
		s.drain(task.Path, meta.Engine, read, state, replayUntil, cfg)
		_ = read.Close()
	}()

	exited := make(chan struct{})
	tailErr := make(chan error, 1)
	go func() {
		tailErr <- tailStreamFile(filepath.Join(task.Path, ".run", "stream.jsonl"), write, exited, job.detachCh)
	}()

	go func() {
		defer close(job.done)
		detached := false
		for processMatches(meta.PID, meta.ProcessIdentity) {
			select {
			case <-job.detachCh:
				detached = true
			case <-time.After(150 * time.Millisecond):
			}
			if detached {
				break
			}
		}
		if detached {
			cancelWatch()
			<-tailErr
			<-drained
			if cliWatchDone != nil {
				<-cliWatchDone
			}
			s.mu.Lock()
			if s.active[task.ID] == job {
				delete(s.active, task.ID)
			}
			s.mu.Unlock()
			slog.Info("process detached for reload", "task", task.ID, "pid", meta.PID, "adopted", true)
			return
		}

		close(exited)
		readErr := <-tailErr
		<-drained
		cancelWatch()
		if cliWatchDone != nil {
			<-cliWatchDone
		}

		latestMeta, err := workspace.ReadMeta(task.Path)
		if err != nil {
			latestMeta = meta
		}
		s.persistExecutionConfirmation(task.Path, meta.Engine, state, cfg, state.executionStartedAt != "")
		draft, draftErr := os.ReadFile(filepath.Join(task.Path, ".run", "next-receipt.md"))
		if draftErr == nil && completeHandoff(string(draft)) && (!cfg.BoxMode() || meta.Engine != "codex") {
			state.mu.Lock()
			state.completed = true
			state.mu.Unlock()
		}
		state.mu.RLock()
		completed := state.completed
		failed := state.failed
		state.mu.RUnlock()
		var outcome error
		if readErr != nil {
			outcome = readErr
		} else if !completed && !latestMeta.HandedBack && failed == "" {
			outcome = errors.New("recovered process ended without a complete receipt or completion event; inspect its prior run")
		}
		s.finish(ctx, cfg, task.Path, meta.Engine, state, outcome, job)
	}()
	return nil
}

// persistedEventState replays complete JSON lines already written to
// stream.jsonl using the engine's native executor adapter so every supported
// engine recovers full turn and execution state.
func persistedEventState(task string, meta workspace.Meta) *eventState {
	engine := meta.Engine
	state := &eventState{session: meta.SessionID, roundID: meta.RoundID}
	if meta.RoundStarted == meta.RoundID && meta.RoundID != "" {
		state.executionSession = meta.ExecutionSessionID
		state.executionStartedAt = meta.ExecutionStartedAt
		state.executionStartEvent = meta.ExecutionStartEvent
	}
	if n := len(meta.Runs); n > 0 && meta.Runs[n-1].RoundID == meta.RoundID && !meta.Runs[n-1].SessionConfirmed {
		state.expectedSession = meta.Runs[n-1].SessionID
	}
	f, err := os.Open(filepath.Join(task, ".run", "stream.jsonl"))
	if err != nil {
		return state
	}
	defer f.Close()
	adapter, ok := executors.Get(engine)
	if !ok {
		return state
	}
	turn := executor.TurnState{SessionID: state.session}
	reader := bufio.NewReaderSize(f, 64*1024)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			if readErr == nil || line[len(line)-1] == '\n' {
				turn.ProgressLines = turn.ProgressLines[:0]
				if adapter.ParseStreamLine(line, &turn) == nil {
					state.updateTurn(turn)
					kind, event := compatibilityEvent(engine, line)
					if kind != "" && event != nil {
						state.observeExecution(engine, kind, event)
					}
				}
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			slog.Warn("recovered stream unreadable", "task", filepath.Base(task), "error", readErr)
			break
		}
	}
	return state
}
