package runner

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

const maxKeepAttempts = 5

type ideaExtractionJob struct {
	taskPath string
	isPin    bool
	cancel   context.CancelFunc
	done     chan struct{}
	card     workspace.IdeaCard
	pin      workspace.PinCard
	err      error
}

var (
	ideaJobs    sync.Map
	ideasFileMu sync.Mutex
)

func (s *Service) backgroundJobsPending() int {
	return classificationsPending(s.paths.Root) + ideaExtractionsPending(s.paths.Root)
}

func ideaExtractionsPending(root string) int {
	prefix := filepath.Clean(workspace.New(root).TasksDir()) + string(os.PathSeparator)
	n := 0
	ideaJobs.Range(func(key, val any) bool {
		path, ok := key.(string)
		if !ok || !strings.HasPrefix(filepath.Clean(path), prefix) {
			return true
		}
		job := val.(*ideaExtractionJob)
		select {
		case <-job.done:
		default:
			n++
		}
		return true
	})
	return n
}

func (s *Service) handleKeepOrPinReply(ctx context.Context, cfg settings.Config, t workspace.Task, meta *workspace.Meta, active *process, priorPending string, isPin bool) error {
	var note string
	kind := "idea"
	statusMsg := i18n.T(cfg.Language, "runner.status.kept")
	if isPin {
		note, _ = extractPinReply(meta.LastAnswer)
		kind = "pin"
		statusMsg = i18n.T(cfg.Language, "runner.status.pinned")
	} else {
		note, _ = extractKeepReply(meta.LastAnswer)
	}
	meta.Pending = priorPending
	meta.QueuedReplies = nil
	meta.Keep = &workspace.PendingKeep{
		Kind:      kind,
		Note:      note,
		Requested: time.Now().Format(time.RFC3339),
		Status:    "pending",
	}
	if err := workspace.WriteMeta(t.Path, *meta); err != nil {
		return err
	}
	if active != nil {
		s.interrupt(t.ID)
	}
	s.stopSubtasks(t.Path, cfg, true)
	if err := s.setStatus(t.Path, cfg, "closed", statusMsg); err != nil {
		return err
	}
	fresh, err := workspace.ReadMeta(t.Path)
	if err != nil {
		return err
	}
	return s.processPendingKeep(ctx, cfg, t.Path, fresh)
}

func (s *Service) maintainClosedTask(ctx context.Context, cfg settings.Config, taskPath string, meta workspace.Meta) error {
	if err := s.processPendingKeep(ctx, cfg, taskPath, meta); err != nil {
		return err
	}
	if err := s.sweepScratch(taskPath, cfg, meta); err != nil {
		return err
	}
	return s.sweepClosedStreams(taskPath, cfg, meta)
}

func (s *Service) processPendingKeep(ctx context.Context, cfg settings.Config, taskPath string, meta workspace.Meta) error {
	if meta.Keep == nil || meta.Keep.Status != "pending" {
		return nil
	}
	isPin := meta.Keep.Kind == "pin"
	if !classifierSupported(cfg) {
		if isPin {
			return s.commitExtractedPin(taskPath, meta, buildFallbackPinCard(taskPath, cfg, meta))
		}
		return s.commitExtractedIdea(taskPath, meta, buildFallbackIdeaCard(taskPath, meta))
	}
	if running, ok := ideaJobs.Load(taskPath); ok {
		return s.pollIdeaExtractionJob(taskPath, meta, running.(*ideaExtractionJob))
	}
	if time.Now().Before(meta.Keep.RetryAt) {
		return nil
	}
	jobCtx, cancel := context.WithCancel(ctx)
	job := &ideaExtractionJob{taskPath: taskPath, isPin: isPin, cancel: cancel, done: make(chan struct{})}
	if _, loaded := ideaJobs.LoadOrStore(taskPath, job); loaded {
		cancel()
		return nil
	}
	go func() {
		if isPin {
			job.pin, job.err = extractPinOnce(jobCtx, s.paths, cfg, taskPath, meta)
		} else {
			job.card, job.err = extractIdeaOnce(jobCtx, s.paths, cfg, taskPath, meta)
		}
		cancel()
		close(job.done)
		s.signalWake()
	}()
	return nil
}

func (s *Service) pollIdeaExtractionJob(taskPath string, meta workspace.Meta, job *ideaExtractionJob) error {
	select {
	case <-job.done:
		ideaJobs.Delete(taskPath)
		if job.err != nil {
			return s.recordIdeaExtractionFailure(taskPath, meta, job.err)
		}
		if job.isPin {
			return s.commitExtractedPin(taskPath, meta, job.pin)
		}
		return s.commitExtractedIdea(taskPath, meta, job.card)
	default:
		return nil
	}
}

func (s *Service) recordIdeaExtractionFailure(taskPath string, meta workspace.Meta, extractErr error) error {
	meta.Keep.Attempt++
	meta.Keep.Error = extractErr.Error()
	if meta.Keep.Attempt >= maxKeepAttempts {
		meta.Keep.Status = "failed"
		meta.Keep.RetryAt = time.Time{}
		slog.Warn("idea extraction gave up", "task", filepath.Base(taskPath), "attempts", meta.Keep.Attempt, "error", meta.Keep.Error)
		return workspace.WriteMeta(taskPath, meta)
	}
	delay := time.Duration(30<<min(meta.Keep.Attempt-1, 4)) * time.Second
	if delay > 300*time.Second {
		delay = 300 * time.Second
	}
	meta.Keep.RetryAt = time.Now().Add(delay)
	slog.Warn("idea extraction retry scheduled", "task", filepath.Base(taskPath), "attempt", meta.Keep.Attempt, "delay_seconds", int(delay.Seconds()), "error", meta.Keep.Error)
	return workspace.WriteMeta(taskPath, meta)
}

func (s *Service) commitExtractedIdea(taskPath string, meta workspace.Meta, card workspace.IdeaCard) error {
	ideasFileMu.Lock()
	res, err := workspace.UpsertIdea(s.paths, card, time.Now(), workspace.DefaultMaxActiveIdeas, workspace.DefaultIdeaTTLDays)
	ideasFileMu.Unlock()
	if err != nil {
		return s.recordIdeaExtractionFailure(taskPath, meta, err)
	}
	meta.Keep.Status = "done"
	meta.Keep.CardID = res.Card.ID
	meta.Keep.Error = ""
	meta.Keep.RetryAt = time.Time{}
	if err := workspace.WriteMeta(taskPath, meta); err != nil {
		return err
	}
	slog.Info("trigger idea saved", "task", filepath.Base(taskPath), "card", res.Card.ID, "project", res.Card.Project, "updated", res.Updated, "expired", len(res.Expired), "evicted", len(res.Evicted))
	return nil
}
func (s *Service) commitExtractedPin(taskPath string, meta workspace.Meta, card workspace.PinCard) error {
	pinsFileMu.Lock()
	saved, updated, err := workspace.UpsertPin(s.paths, card, time.Now())
	pinsFileMu.Unlock()
	if err != nil {
		return s.recordIdeaExtractionFailure(taskPath, meta, err)
	}
	meta.Keep.Status = "done"
	meta.Keep.CardID = saved.ID
	meta.Keep.Error = ""
	meta.Keep.RetryAt = time.Time{}
	if err := workspace.WriteMeta(taskPath, meta); err != nil {
		return err
	}
	slog.Info("standing pin saved", "task", filepath.Base(taskPath), "pin", saved.ID, "scope", strings.Join(saved.Scope, ","), "updated", updated)
	return nil
}
