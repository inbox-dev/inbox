package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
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
	AgyResultUsage      bool
	ProgressLines       []string
	AgyTurnComplete     bool
	AgyRawStatus        string
	AgyDenied           []string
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

type QuotaReader interface {
	ReadQuota(context.Context, string, string) (json.RawMessage, error)
}
type CapabilityPublisher interface {
	PublishCapabilities(context.Context, string) error
}
type RetryClassifier interface{ IsTransient(error) bool }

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
