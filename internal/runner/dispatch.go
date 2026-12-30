package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/inbox-dev/inbox/internal/capabilities"
	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

type eventState struct {
	mu                  sync.RWMutex
	completed           bool
	failed              string
	final               string
	session             string
	usage               json.RawMessage
	contextTokens       int64
	contextWindow       int64
	steps               int
	roundID             string
	expectedSession     string
	executionSession    string
	executionStartedAt  string
	executionStartEvent string
	agyRawStatus        string
	agyTurnComplete     bool
	agyDenied           []string
	writtenPaths        []string
	expandedCommands    []string
	answer              string
	resume              bool
	startupRetry        bool
}

func (state *eventState) updateTurn(turn executor.TurnState) {
	state.session = turn.SessionID
	if turn.ExecutionStartedAt != "" && state.executionStartedAt == "" {
		state.executionStartedAt, state.executionStartEvent = turn.ExecutionStartedAt, turn.ExecutionStartEvent
		state.executionSession = turn.SessionID
	}
	state.completed, state.failed, state.final = turn.Completed, turn.FailedReason, turn.FinalMessage
	state.usage = turn.Usage
	if turn.ContextTokens > 0 {
		state.contextTokens = turn.ContextTokens
	}
	if turn.ContextWindow > 0 {
		state.contextWindow = turn.ContextWindow
	}
	if turn.Steps > state.steps {
		state.steps = turn.Steps
	}
	state.agyRawStatus, state.agyTurnComplete, state.agyDenied = turn.AgyRawStatus, turn.AgyTurnComplete, turn.AgyDenied
	if len(turn.WrittenPaths) > 0 {
		state.writtenPaths = append([]string(nil), turn.WrittenPaths...)
	}
	if len(turn.ExpandedCommands) > 0 {
		state.expandedCommands = append([]string(nil), turn.ExpandedCommands...)
	}
}

type dispatchTarget struct {
	meta            workspace.Meta
	selection       string
	model           string
	effort          string
	engine          settings.Engine
	adapter         executor.Executor
	caps            executor.Capabilities
	project         string
	binary          string
	resume          bool
	projectSwitched bool
	activeSlash     string
}

func (s *Service) start(parent context.Context, cfg settings.Config, task, answer string, resume bool) error {
	return s.startWithOptions(parent, cfg, task, answer, resume, nil)
}

func (s *Service) resolveDispatchTarget(cfg settings.Config, task, answer string, resume bool) (*dispatchTarget, error) {
	meta, err := workspace.ReadMeta(task)
	if err != nil {
		return nil, err
	}
	selection, model, err := resolveExecutorModel(cfg, meta.Engine, meta.Model)
	if err != nil {
		return nil, err
	}
	engine := cfg.Engines[selection]
	adapter, supported := executors.Get(selection)
	if !supported {
		return nil, fmt.Errorf("unknown engine %q", selection)
	}
	project, err := resolveProjectDir(s.paths.Root, cfg, meta.Project)
	if err != nil {
		return nil, err
	}
	caps := executor.CapabilitiesOf(adapter)
	projectSwitched := false
	if resume && meta.ActiveProject != "" && meta.ActiveProject != activeProjectKey(meta.Project) {
		meta.ResetSession()
		resume = false
		projectSwitched = true
	}
	if resume && meta.Engine != "" && (meta.Engine != selection || caps.ResetSessionOnModelChange && meta.ActiveModel != "" && meta.ActiveModel != model) {
		meta.ResetSession()
		resume = false
	}
	if resume && meta.SessionID == "" {
		resume = false
	}
	if !cfg.Unattended {
		if answer != "" {
			meta.Pending = answer
			_ = workspace.WriteMeta(task, meta)
		}
		return nil, fmt.Errorf("unattended execution is disabled; set unattended=true in settings/config.json")
	}
	if cfg.NativeConfigMode != "inherit" {
		if err := capabilities.Sync(s.paths, cfg, selection); err != nil {
			return nil, fmt.Errorf("capability sync: %w", err)
		}
	} else {
		slog.Info("using existing native capabilities", "engine", selection)
	}
	command := engine.Command
	if command == "" {
		command = selection
	}
	binary, err := exec.LookPath(command)
	if err != nil {
		return nil, fmt.Errorf("%s command: %w", selection, err)
	}
	effort := meta.Effort
	if effort == "" {
		effort = engine.ReasoningEffort
	}
	return &dispatchTarget{
		meta: meta, selection: selection, model: model, effort: effort,
		engine: engine, adapter: adapter, caps: caps, project: project, binary: binary, resume: resume, projectSwitched: projectSwitched,
	}, nil
}

func (s *Service) buildLaunchCommand(parent context.Context, cfg settings.Config, task, id, answer, roundID string, t *dispatchTarget, request []byte) (executor.Command, error) {
	requestFields, _ := workspace.ReadDocument(string(request))
	computerUse := strings.EqualFold(requestFields["computer_use"], "true")
	goal := strings.TrimSpace(t.meta.Goal)
	if goal == "" {
		goal = strings.TrimSpace(requestFields["goal"])
	}
	resumeSession := ""
	if t.resume {
		resumeSession = t.meta.SessionID
	}
	taskEnv := s.buildTaskEnv(task, id, goal, t.meta.Parent, roundID, resumeSession, cfg.Language)
	nativeProtocol, devInstructions := s.resolveProtocol(cfg, task, goal, t.meta.Parent, t.resume, t.caps)
	if err := os.MkdirAll(filepath.Join(task, "scratch"), 0755); err != nil {
		return executor.Command{}, err
	}
	rawUserText := answer
	if rawUserText == "" {
		rawUserText = cleanRequestForPrompt(request)
	}
	routedUserText, activeSlash, allowNativeSwarm, err := routePromptSlashCommand(s.paths.Root, rawUserText, t.caps, cfg.Language)
	if err != nil {
		return executor.Command{}, err
	}
	t.activeSlash = activeSlash
	if allowNativeSwarm {
		taskEnv = append(taskEnv, "INBOX_ALLOW_NATIVE_SWARM=1")
	}
	effectiveAnswer := answer
	effectiveRequest := request
	if routedUserText != rawUserText {
		if answer != "" {
			effectiveAnswer = routedUserText
		} else {
			effectiveRequest = []byte(routedUserText)
		}
	}
	prompt := s.buildPrompt(task, effectiveRequest, effectiveAnswer, t.resume, nativeProtocol, cfg)
	if t.projectSwitched {
		chatPath := filepath.Join(task, ".run", "chat.md")
		notice := fmt.Sprintf("[Project switched to %s; fresh session started in %s. Read %s for prior conversation context.]", activeProjectKey(t.meta.Project), t.project, chatPath)
		prompt = injectProjectSwitchedNotice(prompt, notice)
	}
	runDir := filepath.Join(task, ".run")
	draft := filepath.Join(runDir, "next-receipt.md")
	if _, err := os.Stat(draft); err == nil {
		_ = os.Rename(draft, filepath.Join(runDir, "stale-receipt.md"))
	}
	_ = os.Remove(filepath.Join(runDir, "last-message.md"))
	_ = os.Remove(filepath.Join(runDir, hookOwnerFile))
	spec := executor.RunSpec{
		WorkspaceRoot: s.paths.Root, TaskDir: task, RunDir: runDir, ProjectDir: t.project,
		Prompt: prompt, DeveloperInstructions: devInstructions, ContractPath: filepath.Join(s.paths.Root, "settings", "contract.md"),
		Model: t.model, Effort: t.effort, Resume: t.resume, Unattended: cfg.Unattended, ComputerUse: computerUse,
		Env: taskEnv,
	}
	if t.caps.NativeSandboxConfig {
		spec.SandboxMode = cfg.CodexSandbox
	}
	if t.resume {
		spec.SessionID = t.meta.SessionID
	}
	launch, err := t.adapter.BuildCommand(parent, t.engine.ExecutorConfig(cfg.Language), spec)
	if err != nil {
		return executor.Command{}, fmt.Errorf("build %s command: %w", t.selection, err)
	}
	return launch, nil
}

func applyRoundStartMeta(meta *workspace.Meta, t *dispatchTarget, pid int, started, answer string, request []byte, retry *workspace.AgyStartRetry) {
	meta.Engine, meta.Model, meta.Effort = t.selection, t.model, t.effort
	meta.ActiveModel, meta.ActiveEffort, meta.ServiceTier = t.model, t.effort, "default"
	meta.ActiveProject = activeProjectKey(meta.Project)
	meta.PID = pid
	meta.ProcessIdentity = processIdentity(pid)
	meta.Queued = false
	if retry == nil {
		meta.Round++
		meta.AgyStartRetry = nil
	} else {
		meta.AgyStartRetry = &workspace.AgyStartRetry{Attempt: retry.Attempt, Reason: retry.Reason, Answer: answer, Resume: t.resume}
	}
	meta.Started, meta.RoundID, meta.RoundStarted = started, started, started
	meta.ExecutionSessionID, meta.ExecutionStartedAt, meta.ExecutionStartEvent = "", "", ""
	if retry != nil && len(meta.Runs) > 0 && meta.Runs[len(meta.Runs)-1].ExecutionStartedAt == "" {
		meta.Runs = meta.Runs[:len(meta.Runs)-1]
	}
	run := workspace.ExecutionRun{RoundID: meta.RoundID, Engine: t.selection, Started: meta.Started}
	if t.resume {
		run.SessionID = meta.SessionID
	}
	meta.Runs = append(meta.Runs, run)
	meta.Quota, meta.QuotaAt, meta.Usage, meta.Pending = nil, "", nil, ""
	meta.RoundObjective = summarizeObjective(request, answer)
	meta.ActiveSlash = t.activeSlash
	meta.ExpandedCommands = nil
	meta.Fault, meta.HandedBack, meta.HandoffStatus = "", false, ""
}

func (s *Service) startWithOptions(parent context.Context, cfg settings.Config, task, answer string, resume bool, retry *workspace.AgyStartRetry) error {
	if err := parent.Err(); err != nil {
		return err
	}
	id := filepath.Base(task)
	s.mu.Lock()
	if s.active[id] != nil {
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()
	t, err := s.resolveDispatchTarget(cfg, task, answer, resume)
	if err != nil {
		return err
	}
	request, err := os.ReadFile(filepath.Join(task, "request.md"))
	if err != nil {
		return err
	}
	started := time.Now().Format(time.RFC3339Nano)
	launch, err := s.buildLaunchCommand(parent, cfg, task, id, answer, started, t, request)
	if err != nil {
		return err
	}
	t.meta.SessionID = launch.SessionID
	runDir := filepath.Join(task, ".run")
	rio, err := openRoundIO(task, runDir, t.meta.Round)
	if err != nil {
		return err
	}
	// This private context gives owned process groups time to exit before the
	// fallback leader kill; the service context is handled by Run.
	ctx, cancel := context.WithCancel(context.Background())
	cmd, err := startChildProcess(ctx, t.binary, t.project, runDir, t.selection, launch, rio)
	if err != nil {
		cancel()
		rio.closeAll()
		return err
	}
	quotaCtx, cancelQuota := context.WithCancel(context.Background())
	state := &eventState{session: t.meta.SessionID, roundID: started, answer: answer, resume: t.resume, startupRetry: retry != nil}
	if t.resume {
		state.expectedSession = t.meta.SessionID
	}
	job := &process{
		cmd: cmd, state: state, isSubtask: t.meta.IsSubtask(),
		detachCh: make(chan struct{}), done: make(chan struct{}),
		cancel: func() {
			cancelQuota()
			stopCommand(cmd)
			time.AfterFunc(1250*time.Millisecond, func() { _ = rio.read.Close() })
			time.AfterFunc(1500*time.Millisecond, cancel)
		},
	}
	abortStarted := func(err error) error {
		job.cancel()
		_ = rio.read.Close()
		_ = cmd.Wait()
		rio.closeAll()
		cancel()
		close(job.done)
		s.untrackActive(id, nil)
		return err
	}
	s.trackActive(id, job)
	applyRoundStartMeta(&t.meta, t, cmd.Process.Pid, started, answer, request, retry)
	if err := workspace.WriteMeta(task, t.meta); err != nil {
		return abortStarted(err)
	}
	runningNotice := buildInitialRunningConclusion(cfg.Language, t.meta.RoundObjective, t.meta.QueuedReplies, retry)
	if err := s.setStatus(task, cfg, "running", runningNotice, true); err != nil {
		return abortStarted(err)
	}
	s.onRoundDispatched(cfg, task, id, t, cmd.Process.Pid, retry, quotaCtx, cancelQuota)
	s.watchRoundProcess(parent, cfg, task, id, t.selection, cmd, cancel, cancelQuota, rio, state, job)
	return nil
}

func (s *Service) onRoundDispatched(cfg settings.Config, task, id string, t *dispatchTarget, pid int, retry *workspace.AgyStartRetry, quotaCtx context.Context, cancelQuota context.CancelFunc) {
	slog.Info("round dispatched", "task", id, "engine", t.selection, "model", t.model, "effort", t.effort, "resume", t.resume, "pid", pid, "parent", t.meta.Parent)
	if retry == nil && t.meta.Schedule == "" && !t.meta.IsSubtask() {
		notify(cfg, s.paths.Root, id, "running")
	}
	roundLabel := fmt.Sprintf("round %d started · %s", t.meta.Round, t.selection)
	if t.model != "" {
		roundLabel += "/" + t.model
	}
	_ = writeProgressLog(task, []string{roundLabel})
	if t.caps.AsyncQuotaProbe && !t.meta.IsSubtask() {
		go s.collectAgyQuota(task, t.meta.RoundID, startAgyQuotaProbe(quotaCtx, cfg, t.selection, t.model))
	} else {
		cancelQuota()
	}
}
