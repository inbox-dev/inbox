package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

type ProbeResult struct {
	ID           string
	DisplayName  string
	Installed    bool
	BinaryPath   string
	Version      string
	AuthState    string
	AuthHint     string
	LoginCommand string
	InstallHint  string
}

type Config struct {
	Command  string
	Model    string
	Effort   string
	Language string
}

type RunSpec struct {
	WorkspaceRoot         string
	TaskDir               string
	RunDir                string
	ProjectDir            string
	Prompt                string
	DeveloperInstructions string
	ContractPath          string
	Model                 string
	Effort                string
	SessionID             string
	Resume                bool
	Unattended            bool
	SandboxMode           string
	ComputerUse           bool
	ExtraOptions          []string
	Env                   []string
}

type Command struct {
	Args      []string
	Stdin     string
	SessionID string
	Env       []string
}

type StepUsageTotals struct {
	InputTokens     int64
	OutputTokens    int64
	ThinkingTokens  int64
	CacheReadTokens int64
	TotalTokens     int64
	LLMCalls        int
	SeenSteps       map[int]bool
}

type TurnState struct {
	SessionID           string
	SessionConfirmed    bool
	Language            string
	ExecutionStartedAt  string
	ExecutionStartEvent string
	Completed           bool
	FailedReason        string
	FinalMessage        string
	Usage               json.RawMessage
	ContextTokens       int64
	ContextWindow       int64
	Steps               int
	StepUsage           StepUsageTotals
	ProgressLines       []string
	AgyTurnComplete     bool
	AgyRawStatus        string
	AgyDenied           []string
	AgyResponseStep     string
	AgyResponseBuf      string
	WrittenPaths        []string
	ExpandedCommands    []string
}

type Executor interface {
	ID() string
	DisplayName() string
	Detect(context.Context, string) ProbeResult
	ValidateConfig(Config) error
	BuildCommand(context.Context, Config, RunSpec) (Command, error)
	ParseStreamLine([]byte, *TurnState) error
	ResumeHint(command, projectDir, sessionID string) string
}

type RetryClassifier interface{ IsTransient(error) bool }

// Capabilities declares engine-specific lifecycle and protocol behaviors so
// runner stays engine-agnostic.
type Capabilities struct {
	ResetSessionOnModelChange       bool
	RequireCompletionEvent          bool
	RequireCompletedForEarlyHandoff bool
	ToleratePostHandoffError        bool
	KeepDraftUntilExit              bool
	HandoffQuietWindow              time.Duration
	LogFailureToProgress            bool
	WorkspaceHooksProtocol          bool
	InlineDeveloperInstructions     bool
	NativeSandboxConfig             bool
	AsyncQuotaProbe                 bool
	ExternalSessionMetrics          bool
	NativeSlashCommands             bool
}

type Compactor interface {
	BuildCompactCommand(sessionID string) ([]string, bool)
}

type SwarmWorker struct {
	Name   string
	Task   string
	Status string
}

type SwarmSnapshot struct {
	Title          string
	Goal           string
	Workers        []SwarmWorker
	PlanPath       string
	TranscriptPath string
}

type SwarmStateReader interface {
	ReadSwarmState(sessionID string) *SwarmSnapshot
}

type CapabilitiesProvider interface {
	Capabilities() Capabilities
}

func CapabilitiesOf(e Executor) Capabilities {
	var caps Capabilities
	if p, ok := e.(CapabilitiesProvider); ok {
		caps = p.Capabilities()
	}
	if caps.HandoffQuietWindow <= 0 {
		caps.HandoffQuietWindow = 250 * time.Millisecond
	}
	return caps
}

// QuotaFormatter formats an engine's raw quota JSON snapshot for human display.
type QuotaFormatter interface {
	FormatQuota(raw json.RawMessage, model, lang string) string
}

// ModelLister is implemented by engines that can list available model IDs.
type ModelLister interface {
	ListModels(ctx context.Context, command string) ([]string, error)
}

// ClassificationCommand describes how to invoke an engine for lightweight task
// naming and project routing.
type ClassificationCommand struct {
	Args         []string
	Stdin        string
	OutputPath   string
	UnwrapOutput func([]byte) []byte
}

// Classifier is implemented by engines that support one-shot task classification.
type Classifier interface {
	BuildClassificationCommand(cfg Config, prompt, tempDir string) (ClassificationCommand, error)
}

// ProgressEvent represents a single parsed progress log entry or assistant chat
// message extracted from one raw JSON stream line.
type ProgressEvent struct {
	Entry         string
	AssistantText string
	CheckSuffix   bool // when true, skip if already emitted as a suffix
}

// ProgressState holds per-turn parser state shared across stream lines.
type ProgressState struct {
	AgySaid   map[string]string
	AgyTools  map[string]string
	CodexCmds map[string]bool
	GrokText  strings.Builder
	Emitted   []string
	LastText  string
	LastUsage json.RawMessage
	Redact    func(string) string
}

func NewProgressState(redact func(string) string) *ProgressState {
	return &ProgressState{
		AgySaid:   map[string]string{},
		AgyTools:  map[string]string{},
		CodexCmds: map[string]bool{},
		Redact:    redact,
	}
}

// ProgressParser extracts human-readable progress log entries from one decoded
// JSON stream event.
type ProgressParser interface {
	ParseProgressLine(event map[string]json.RawMessage, turn TurnState, state *ProgressState) []ProgressEvent
}

type Registry struct{ executors map[string]Executor }

func NewRegistry() *Registry { return &Registry{executors: make(map[string]Executor)} }

func (r *Registry) Register(e Executor) error {
	if e == nil || e.ID() == "" {
		return fmt.Errorf("executor requires an ID")
	}
	if _, exists := r.executors[e.ID()]; exists {
		return fmt.Errorf("executor %q already registered", e.ID())
	}
	r.executors[e.ID()] = e
	return nil
}

func (r *Registry) Get(id string) (Executor, bool) { e, ok := r.executors[id]; return e, ok }
func (r *Registry) IDs() []string {
	ids := make([]string, 0, len(r.executors))
	for id := range r.executors {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
