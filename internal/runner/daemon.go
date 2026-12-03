package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/inbox-dev/inbox/internal/channel"
	"github.com/inbox-dev/inbox/internal/executor/builtin"
	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/importer"
	"github.com/inbox-dev/inbox/internal/lock"
	"github.com/inbox-dev/inbox/internal/notice"
	"github.com/inbox-dev/inbox/internal/phone"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/templates"
	"github.com/inbox-dev/inbox/internal/workspace"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// EventSink receives real-time task and workspace lifecycle notifications
// without coupling the runner to any specific transport or client.
type EventSink interface {
	Emit(eventType, taskID, status, message string, data map[string]any)
}

type RunOptions struct {
	Once     bool
	Events   EventSink
	OnLocked func() func()
}

// Service owns only the commands it starts. A workspace lock prevents two
// service instances from dispatching the same task.
type Service struct {
	paths            workspace.Paths
	mu               sync.Mutex
	ioMu             sync.Mutex // serialize task metadata and receipt transitions across tick and completion
	intakeMu         sync.Mutex // fast intake and periodic scan share one input slot
	active           map[string]*process
	wake             chan struct{}
	lastSchedule     map[string]string
	config           settings.Config
	hasConfig        bool
	configError      string
	configSourceHash string
	events           EventSink
}

func (s *Service) emit(eventType, taskID, status, message string, data map[string]any) {
	if s != nil && s.events != nil {
		s.events.Emit(eventType, taskID, status, message, data)
	}
}

type process struct {
	cmd         *exec.Cmd
	cancel      context.CancelFunc
	interrupted bool
	state       *eventState
	adopted     bool
	isSubtask   bool
	detachOnce  sync.Once
	detachCh    chan struct{}
	done        chan struct{}
}

func (s *Service) signalWake() {
	if s == nil || s.wake == nil {
		return
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Service) activeSubtaskCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, job := range s.active {
		if job != nil && job.isSubtask {
			count++
		}
	}
	return count
}

func (s *Service) canStartSubtask(cfg settings.Config) bool {
	return s.activeSubtaskCount() < cfg.EffectiveSubtaskMaxConcurrent()
}

func (p *process) detach() {
	if p == nil || p.detachCh == nil {
		return
	}
	p.detachOnce.Do(func() { close(p.detachCh) })
}

func serviceStopRequested(root string) bool {
	_, err := os.Stat(filepath.Join(workspace.New(root).State(), "service-stop"))
	return err == nil
}

func acquireWatcherLock(ctx context.Context, path string, wait time.Duration) (*lock.Lock, error) {
	deadline := time.Now().Add(wait)
	for {
		guard, err := lock.Acquire(path)
		if err == nil {
			return guard, nil
		}
		if wait <= 0 || !time.Now().Before(deadline) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

var executors = builtin.NewRegistry()

var channels = newChannelRegistry()

func newChannelRegistry() *channel.Registry {
	registry := channel.NewRegistry()
	for _, source := range []channel.InboundChannel{importer.CodexChannel{}, phone.AppleNotesChannel{}} {
		if err := registry.RegisterInbound(source); err != nil {
			panic(err)
		}
	}
	if err := registry.RegisterNotifier(notice.DesktopNotifier{}); err != nil {
		panic(err)
	}
	return registry
}

var services sync.Map // keyed by canonical root for a CLI Run/Tick in one process

func instance(p workspace.Paths) *Service {
	root, _ := filepath.Abs(p.Root)
	value, _ := services.LoadOrStore(root, &Service{paths: p, active: map[string]*process{}, lastSchedule: map[string]string{}, wake: make(chan struct{}, 1)})
	return value.(*Service)
}

func Run(ctx context.Context, p workspace.Paths, once bool) error {
	return RunWithOptions(ctx, p, RunOptions{Once: once})
}

func RunWithOptions(ctx context.Context, p workspace.Paths, opts RunOptions) error {
	once := opts.Once
	if err := p.Ensure(); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(p.State(), "service-stop")); err == nil {
		return fmt.Errorf("workspace is stopping for service removal")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	lockWait := time.Duration(0)
	if !once {
		lockWait = 5 * time.Second
	}
	guard, err := acquireWatcherLock(ctx, filepath.Join(p.State(), "watcher.lock"), lockWait)
	if err != nil {
		return fmt.Errorf("workspace already has a watcher: %w", err)
	}
	defer func() { _ = guard.Close() }()
	if opts.OnLocked != nil {
		if cleanup := opts.OnLocked(); cleanup != nil {
			defer cleanup()
		}
	}
	if err := os.Remove(filepath.Join(p.State(), "reload-handoff")); err == nil {
		slog.Info("watcher started after hot handoff", "workspace", p.Root)
	}
	s := instance(p)
	s.events = opts.Events
	ctx, cancel := context.WithCancel(ctx)
	shutdown := func() {
		if !once && runtime.GOOS != "windows" && !serviceStopRequested(p.Root) {
			s.detachAndDrain()
			return
		}
		s.stopAndDrain()
	}
	defer func() {
		cancel()
		shutdown()
	}()
	if err := s.tick(ctx); err != nil {
		return err
	}
	if once {
		// A one-shot invocation must wait for the rounds it dispatched to finish.
		for {
			s.mu.Lock()
			pending := len(s.active) + classificationsPending(s.paths.Root)
			s.mu.Unlock()
			if pending == 0 {
				if err := s.tick(ctx); err != nil {
					return err
				}
				s.mu.Lock()
				pending = len(s.active) + classificationsPending(s.paths.Root)
				s.mu.Unlock()
				if pending == 0 {
					return nil
				}
			}
			select {
			case <-ctx.Done():
				s.stopAndDrain()
				return ctx.Err()
			case <-s.wake:
				if err := s.tick(ctx); err != nil {
					return err
				}
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	for {
		s.ioMu.Lock()
		cfg, err := s.loadConfig()
		s.ioMu.Unlock()
		if err != nil {
			return err
		}
		delay := time.Duration(cfg.PollSeconds) * time.Second
		if delay < time.Second {
			delay = 2 * time.Second
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		case <-s.wake:
		}
		if _, err := os.Stat(filepath.Join(p.State(), "service-stop")); err == nil {
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := s.tick(ctx); err != nil {
			slog.Error("tick failed", "error", err)
		}
	}
}

func (s *Service) detachAndDrain() {
	// Wait for any in-flight tick/finish critical section so metadata and
	// receipts are never torn across a hot reload, then detach live executors
	// without signaling or modifying their running state.
	s.ioMu.Lock()
	s.mu.Lock()
	jobs := make([]*process, 0, len(s.active))
	for _, job := range s.active {
		job.detach()
		jobs = append(jobs, job)
	}
	s.mu.Unlock()
	s.ioMu.Unlock()
	for _, job := range jobs {
		if job.done != nil {
			<-job.done
		}
	}
	deadline := time.Now().Add(2500 * time.Millisecond)
	for classificationsPending(s.paths.Root) > 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	s.ioMu.Lock()
	s.ioMu.Unlock() //nolint:staticcheck // barrier: wait for any in-flight ioMu holder to finish
	slog.Info("watcher detached for reload", "detached_jobs", len(jobs))
}

func (s *Service) stopAndDrain() {
	// Wait for a transition that may still be inserting a continuation before
	// inspecting the active set. The canceled parent prevents another start.
	s.ioMu.Lock()
	s.mu.Lock()
	for _, job := range s.active {
		job.interrupted = true
		job.cancel()
	}
	s.mu.Unlock()
	s.ioMu.Unlock()
	for {
		s.mu.Lock()
		n := len(s.active)
		s.mu.Unlock()
		if n == 0 && classificationsPending(s.paths.Root) == 0 {
			s.ioMu.Lock()
			s.ioMu.Unlock() //nolint:staticcheck // barrier: wait for any in-flight ioMu holder to finish
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func Tick(ctx context.Context, p workspace.Paths) error { return instance(p).tick(ctx) }

func (s *Service) currentViewStyle() string {
	if cfg, err := settings.Load(s.paths); err == nil {
		return cfg.ViewStyle
	}
	return ""
}

func (s *Service) tick(ctx context.Context) error {
	preloaded := s.prefetchReadyCodexMetrics()
	s.ioMu.Lock()
	defer s.ioMu.Unlock()
	defer func() {
		if err := workspace.SyncViews(s.paths, s.currentViewStyle()); err != nil {
			slog.Warn("navigation sync failed", "error", err)
		}
	}()
	return s.tickLocked(ctx, preloaded)
}
func (s *Service) tickLocked(ctx context.Context, preloaded map[string]codexRoundMetrics) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cfg, err := s.loadConfig()
	if err != nil {
		return fmt.Errorf("configuration: %w", err)
	}
	intakeErr := s.intake(ctx, cfg)
	syncBoundary("intake", s.paths, intakeErr)
	if intakeErr != nil {
		slog.Error("intake failed", "error", intakeErr)
	}
	scheduleErr := s.schedules(ctx, cfg)
	syncBoundary("schedule", s.paths, scheduleErr)
	if scheduleErr != nil {
		slog.Error("schedule failed", "error", scheduleErr)
	}
	for _, source := range channels.InboundChannels() {
		name := source.ID()
		if name == "apple-notes" {
			name = "phone"
		} // Keep the existing status path.
		syncBoundary(name, s.paths, source.Sync(ctx, s.paths, cfg))
	}
	tasks, err := workspace.List(s.paths)
	if err != nil {
		return err
	}
	s.reconcileStaleViewFiles(cfg, tasks)
	for _, task := range tasks {
		if err := s.nameTask(ctx, cfg, task); err != nil {
			slog.Warn("background naming deferred", "task", task.ID, "error", err)
		}
		if err := s.publishReadyReceiptWithMetrics(cfg, task, preloaded); err != nil {
			slog.Warn("receipt handoff deferred", "task", task.ID, "error", err)
		}
		if err := s.task(ctx, cfg, task); err != nil {
			slog.Error("task tick failed", "task", task.ID, "error", err)
			_ = s.fail(task.Path, cfg, err.Error())
		}
	}
	peerErr := s.peer(ctx, cfg, tasks)
	syncBoundary("peer", s.paths, peerErr)
	if peerErr != nil {
		slog.Error("peer scan failed", "error", peerErr)
	}
	return nil
}

func notify(cfg settings.Config, root, id, status string) {
	if !workspace.IsValidStatus(status) {
		return
	}
	desktop, ok := channels.Notifier("desktop")
	if !ok {
		return
	}
	if err := desktop.Notify(context.Background(), cfg, channel.Notification{WorkspaceRoot: root, TaskID: id, Status: status}); err != nil {
		slog.Warn("notification failed", "task", id, "status", status, "error", err)
	}
}

func syncBoundary(name string, p workspace.Paths, err error) {
	file := filepath.Join(p.State(), name+"-error.txt")
	if err != nil {
		slog.Error(name+" failed", "error", err)
		_ = workspace.AtomicWrite(file, []byte(err.Error()+"\n"), 0600)
	} else {
		_ = os.Remove(file)
	}
}

func (s *Service) loadConfig() (settings.Config, error) {
	cfg, sourceHash, err := settings.LoadSnapshot(s.paths)
	if err == nil && s.hasConfig && cfg.Language != s.config.Language {
		if err = templates.CheckLanguageChange(s.paths); err == nil {
			err = templates.Language(s.paths, cfg.Language)
		}
	}
	if err != nil {
		reason := err.Error()
		if reason != s.configError || sourceHash != s.configSourceHash {
			slog.Error("configuration rejected; using last valid settings", "error", err)
			_ = workspace.AtomicWrite(filepath.Join(s.paths.State(), "config-error.txt"), []byte(reason+"\n"), 0600)
			s.configError = reason
			s.configSourceHash = sourceHash
			message := i18n.T(s.config.Language, "runner.config.rejected_keep")
			if !s.hasConfig {
				message = i18n.T(s.config.Language, "runner.config.rejected_start")
			}
			s.configFeedback(settings.ConfigStatus{State: "rejected", Message: message, SourceHash: sourceHash})
		}
		if !s.hasConfig {
			return settings.Config{}, err
		}
		return s.config, nil
	}
	keys := settings.ChangedKeys(s.config, cfg)
	recovered := s.configError != ""
	if s.configError != "" {
		slog.Info("configuration recovered")
		_ = os.Remove(filepath.Join(s.paths.State(), "config-error.txt"))
		s.configError = ""
	}
	if !s.hasConfig || len(keys) > 0 || recovered || sourceHash != s.configSourceHash {
		if !s.hasConfig {
			keys = []string{}
		}
		message := i18n.T(cfg.Language, "runner.config.loaded")
		if len(keys) > 0 {
			message = i18n.Tf(cfg.Language, "runner.config.accepted", strings.Join(keys, ", "), settings.ChangeSummary(cfg.Language, keys))
		} else if recovered {
			message = i18n.T(cfg.Language, "runner.config.recovered")
		}
		s.configFeedback(settings.ConfigStatus{State: "applied", Keys: keys, Message: message, Digest: settings.ConfigDigest(cfg), SourceHash: sourceHash})
		slog.Info("configuration accepted", "changed_keys", keys, "recovered", recovered)
	}
	s.config = cfg
	s.configSourceHash = sourceHash
	s.hasConfig = true
	return cfg, nil
}

func (s *Service) configFeedback(status settings.ConfigStatus) {
	status.Updated = time.Now().Format(time.RFC3339Nano)
	if status.Keys == nil {
		status.Keys = []string{}
	}
	raw, err := json.Marshal(status)
	if err == nil {
		err = workspace.AtomicWrite(filepath.Join(s.paths.State(), "config-status.json"), append(raw, '\n'), 0600)
	}
	if err != nil {
		slog.Warn("configuration feedback failed", "error", err)
	}
	s.emit("config.changed", "", status.State, status.Message, nil)
}
