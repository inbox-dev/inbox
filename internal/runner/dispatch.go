package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/inbox-dev/inbox/internal/capabilities"
	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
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
	answer              string
	resume              bool
}

func (state *eventState) updateTurn(turn executor.TurnState) {
	state.session = turn.SessionID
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
}

func (s *Service) start(parent context.Context, cfg settings.Config, task, answer string, resume bool) error {
	return s.startWithOptions(parent, cfg, task, answer, resume, nil)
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
	meta, err := workspace.ReadMeta(task)
	if err != nil {
		return err
	}
	selection, model, err := resolveExecutorModel(cfg, meta.Engine, meta.Model)
	if err != nil {
		return err
	}
	engine := cfg.Engines[selection]
	adapter, supported := executors.Get(selection)
	if !supported {
		return fmt.Errorf("unknown engine %q", selection)
	}
	project := cfg.Projects[meta.Project]
	if project == "" {
		return fmt.Errorf("project %q is not configured", meta.Project)
	}
	st, err := os.Stat(project)
	if err != nil {
		return fmt.Errorf("project %q: %w", meta.Project, err)
	}
	if !st.IsDir() {
		return fmt.Errorf("project is not a directory")
	}
	if resume && meta.Engine != "" && (meta.Engine != selection || selection == "agy" && meta.ActiveModel != "" && meta.ActiveModel != model) {
		meta.SessionID = ""
		meta.ContextTokens = 0
		meta.ContextWindow = 0
		meta.Steps = 0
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
		return fmt.Errorf("unattended execution is disabled; set unattended=true in settings/config.json")
	}
	if cfg.NativeConfigMode != "inherit" {
		if err := capabilities.Sync(s.paths, cfg, selection); err != nil {
			return fmt.Errorf("capability sync: %w", err)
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
		return fmt.Errorf("%s command: %w", selection, err)
	}
	request, err := os.ReadFile(filepath.Join(task, "request.md"))
	if err != nil {
		return err
	}
	requestFields, _ := workspace.ReadDocument(string(request))
	computerUse := strings.EqualFold(requestFields["computer_use"], "true")
	goal := strings.TrimSpace(meta.Goal)
	if goal == "" {
		goal = strings.TrimSpace(requestFields["goal"])
	}
	namingProject := meta.Naming != nil && meta.Naming.Project
	namingVal := "0"
	if namingProject {
		namingVal = "1"
	}
	taskEnv := []string{
		"INBOX_WORKSPACE=" + s.paths.Root,
		"INBOX_TASK_DIR=" + task,
		"INBOX_TASK_ID=" + id,
		"INBOX_HANDOFF_PATH=" + filepath.Join(task, ".run", "next-receipt.md"),
		"INBOX_LANGUAGE=" + cfg.Language,
		"INBOX_PROJECT_NAMING=" + namingVal,
	}
	if bin := resolveHookBinary(s.paths.Root); bin != "" {
		taskEnv = append(taskEnv, "INBOX_BIN="+bin)
	}
	if goal != "" {
		taskEnv = append(taskEnv, "INBOX_GOAL="+goal)
	}
	if meta.IsSubtask() {
		taskEnv = append(taskEnv, "INBOX_PARENT_TASK_ID="+meta.Parent)
	}
	nativeProtocol := false
	var devInstructions string
	switch selection {
	case "agy":
		if ready, hookErr := ensureAgyHarnessFiles(s.paths, cfg); hookErr != nil {
			slog.Warn("agy harness protocol sync failed; falling back to inline prompt", "error", hookErr)
		} else if ready {
			nativeProtocol = true
		}
	case "codex":
		nativeProtocol = true
		if !resume {
			devInstructions = staticInboxProtocol(s.paths, cfg) + "\n" + taskBindingBlock(s.paths.Root, task, goal, namingProject, cfg.Language)
		}
	}
	if err := os.MkdirAll(filepath.Join(task, "scratch"), 0755); err != nil {
		return err
	}
	prompt := s.buildPrompt(task, request, answer, resume, nativeProtocol, cfg)
	runDir := filepath.Join(task, ".run")
	draft := filepath.Join(runDir, "next-receipt.md")
	if _, err := os.Stat(draft); err == nil {
		_ = os.Rename(draft, filepath.Join(runDir, "stale-receipt.md"))
	}
	last := filepath.Join(runDir, "last-message.md")
	_ = os.Remove(last)
	effort := meta.Effort
	if effort == "" {
		effort = engine.ReasoningEffort
	}
	baseModel, baseEffort := model, effort
	tier := "default"
	spec := executor.RunSpec{
		WorkspaceRoot: s.paths.Root, TaskDir: task, RunDir: runDir, ProjectDir: project,
		Prompt: prompt, DeveloperInstructions: devInstructions, ContractPath: filepath.Join(s.paths.Root, "settings", "contract.md"),
		Model: model, Effort: effort, Resume: resume, Unattended: cfg.Unattended, ComputerUse: computerUse,
		Env: taskEnv,
	}
	if selection == "codex" {
		spec.SandboxMode = cfg.CodexSandbox
	}
	if resume {
		spec.SessionID = meta.SessionID
	}
	launch, err := adapter.BuildCommand(parent, engine.ExecutorConfig(cfg.Language), spec)
	if err != nil {
		return fmt.Errorf("build %s command: %w", selection, err)
	}
	meta.SessionID = launch.SessionID

	if meta.Round > 0 {
		archive := filepath.Join(runDir, "rounds")
		if err := os.MkdirAll(archive, 0700); err != nil {
			return err
		}
		for _, name := range []string{"stream.jsonl", "stderr.log"} {
			from := filepath.Join(runDir, name)
			to := filepath.Join(archive, strconv.Itoa(meta.Round)+"-"+name)
			if err := os.Rename(from, to); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("archive previous %s: %w", name, err)
			}
		}
	}
	resetTailState(task)
	streamPath := filepath.Join(runDir, "stream.jsonl")
	stream, err := os.OpenFile(streamPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	stderr, err := os.OpenFile(filepath.Join(runDir, "stderr.log"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		stream.Close()
		return err
	}
	read, write, err := os.Pipe()
	if err != nil {
		stream.Close()
		stderr.Close()
		return err
	}
	// This private context gives owned process groups time to exit before the
	// fallback leader kill; the service context is handled by Run.
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, binary, launch.Args...)
	configureCommand(cmd)
	cmd.Dir = project
	if len(launch.Env) > 0 {
		cmd.Env = append(cleanInboxEnv(os.Environ()), launch.Env...)
	}
	var stdinFile *os.File
	if launch.Stdin != "" {
		// Pass a real file descriptor rather than an in-process pipe so a hot
		// reload immediately after launch cannot truncate the child's stdin.
		stdinPath := filepath.Join(runDir, "stdin.txt")
		if err := workspace.AtomicWrite(stdinPath, []byte(launch.Stdin), 0600); err != nil {
			cancel()
			read.Close()
			write.Close()
			stream.Close()
			stderr.Close()
			return err
		}
		stdinFile, err = os.Open(stdinPath)
		if err != nil {
			cancel()
			read.Close()
			write.Close()
			stream.Close()
			stderr.Close()
			return err
		}
		cmd.Stdin = stdinFile
	}
	// The executor always owns a file descriptor to the durable stream so a
	// watcher hot reload or crash never triggers SIGPIPE in a live child.
	cmd.Stdout = stream
	cmd.Stderr = stderr
	// A child inherits only the user environment; credentials remain with its native login.
	if err := cmd.Start(); err != nil {
		cancel()
		if stdinFile != nil {
			_ = stdinFile.Close()
		}
		read.Close()
		write.Close()
		stream.Close()
		stderr.Close()
		return fmt.Errorf("start %s: %w", selection, err)
	}
	if stdinFile != nil {
		_ = stdinFile.Close()
	}
	quotaCtx, cancelQuota := context.WithCancel(context.Background())
	job := &process{
		cmd:       cmd,
		isSubtask: meta.IsSubtask(),
		detachCh:  make(chan struct{}),
		done:      make(chan struct{}),
		cancel: func() {
			cancelQuota()
			stopCommand(cmd)
			time.AfterFunc(1250*time.Millisecond, func() { _ = read.Close() })
			time.AfterFunc(1500*time.Millisecond, cancel)
		},
	}
	s.mu.Lock()
	s.active[id] = job
	s.mu.Unlock()
	meta.Engine = selection
	meta.Model = baseModel
	meta.Effort = baseEffort
	meta.ActiveModel = model
	meta.ActiveEffort = effort
	meta.ServiceTier = tier
	meta.PID = cmd.Process.Pid
	meta.ProcessIdentity = processIdentity(meta.PID)
	meta.Queued = false
	if retry == nil {
		meta.Round++
		meta.AgyStartRetry = nil
	} else {
		meta.AgyStartRetry = &workspace.AgyStartRetry{Attempt: retry.Attempt, Reason: retry.Reason, Answer: answer, Resume: resume}
	}
	meta.Started = time.Now().Format(time.RFC3339Nano)
	meta.RoundID = meta.Started
	meta.RoundStarted = meta.Started
	meta.ExecutionSessionID = ""
	meta.ExecutionStartedAt = ""
	meta.ExecutionStartEvent = ""
	if retry != nil && len(meta.Runs) > 0 && meta.Runs[len(meta.Runs)-1].ExecutionStartedAt == "" {
		meta.Runs = meta.Runs[:len(meta.Runs)-1]
	}
	run := workspace.ExecutionRun{RoundID: meta.RoundID, Engine: selection, Started: meta.Started}
	if resume {
		run.SessionID = meta.SessionID
	}
	meta.Runs = append(meta.Runs, run)
	meta.Quota, meta.QuotaAt = nil, ""
	meta.Usage = nil
	meta.Pending = ""
	meta.Fault = ""
	meta.HandedBack = false
	meta.HandoffStatus = ""
	if err := workspace.WriteMeta(task, meta); err != nil {
		job.cancel()
		_ = read.Close()
		_ = cmd.Wait()
		_ = write.Close()
		_ = stream.Close()
		_ = stderr.Close()
		cancel()
		close(job.done)
		s.mu.Lock()
		delete(s.active, id)
		s.mu.Unlock()
		return err
	}
	runningNotice := i18n.T(cfg.Language, "runner.status.running")
	if retry != nil {
		reason := retry.Reason
		if reason == "" {
			reason = "EOF"
		}
		runningNotice = i18n.Tf(cfg.Language, "runner.status.startup_retry", reason, retry.Attempt, len(agyStartRetryDelays))
	}
	if err := s.setStatus(task, cfg, "running", runningNotice, true); err != nil {
		job.cancel()
		_ = read.Close()
		_ = cmd.Wait()
		_ = write.Close()
		_ = stream.Close()
		_ = stderr.Close()
		cancel()
		close(job.done)
		s.mu.Lock()
		delete(s.active, id)
		s.mu.Unlock()
		return err
	}
	slog.Info("round dispatched", "task", id, "engine", selection, "model", model, "effort", effort, "resume", resume, "pid", cmd.Process.Pid, "parent", meta.Parent)
	if retry == nil && meta.Schedule == "" && !meta.IsSubtask() {
		notify(cfg, s.paths.Root, id, "running")
	}
	roundLabel := fmt.Sprintf("round %d started · %s", meta.Round, selection)
	if model != "" {
		roundLabel += "/" + model
	}
	_ = writeProgressLog(task, []string{roundLabel})
	if selection == "agy" && !meta.IsSubtask() {
		go s.collectAgyQuota(task, meta.RoundID, cfg, startAgyQuotaProbe(quotaCtx, cfg, model))
	} else {
		cancelQuota()
	}
	roundID := meta.RoundID
	state := &eventState{session: meta.SessionID, roundID: roundID, answer: answer, resume: resume}
	if resume {
		state.expectedSession = meta.SessionID
	}
	job.state = state
	drained := make(chan struct{})
	go func() { defer close(drained); s.drain(task, selection, read, state, 0, cfg); _ = read.Close() }()
	exited := make(chan struct{})
	tailErr := make(chan error, 1)
	go func() { tailErr <- tailStreamFile(streamPath, write, exited, job.detachCh) }()
	waitDone := make(chan error, 1)
	go func() { waitDone <- cmd.Wait() }()
	go func() {
		defer close(job.done)
		select {
		case waitErr := <-waitDone:
			close(exited)
			if err := <-tailErr; err != nil {
				waitErr = errors.Join(waitErr, fmt.Errorf("read durable stream: %w", err))
			}
			<-drained
			_ = stream.Close()
			_ = stderr.Close()
			cancelQuota()
			cancel()
			s.finish(parent, cfg, task, selection, state, waitErr, job)
		case <-job.detachCh:
			cancelQuota()
			if err := <-tailErr; err != nil {
				slog.Debug("stream tail ended during detach", "task", id, "error", err)
			}
			<-drained
			_ = stream.Close()
			_ = stderr.Close()
			s.mu.Lock()
			if s.active[id] == job {
				delete(s.active, id)
			}
			s.mu.Unlock()
			slog.Info("process detached for reload", "task", id, "pid", cmd.Process.Pid, "adopted", false)
		}
	}()
	return nil
}

func cleanInboxEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		switch key {
		case "INBOX_WORKSPACE", "INBOX_TASK_DIR", "INBOX_TASK_ID", "INBOX_HANDOFF_PATH",
			"INBOX_LANGUAGE", "INBOX_PROJECT_NAMING", "INBOX_GOAL", "INBOX_PARENT_TASK_ID", "INBOX_BIN":
			continue
		}
		out = append(out, kv)
	}
	return out
}
