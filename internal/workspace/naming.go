package workspace

import (
	"encoding/json"
	"time"
)

// PendingNaming tracks background slug naming, pre-start project routing,
// and pre-start trigger-idea/pin matching.
type PendingNaming struct {
	Slug          bool   `json:"slug"`
	Project       bool   `json:"project"`
	MatchIdeas    bool   `json:"match_ideas,omitempty"`
	RouteReleased bool   `json:"route_released,omitempty"`
	StartedAt     string `json:"started_at,omitempty"`
}

// BlocksStart reports whether task dispatch should wait for pre-start project
// classification or trigger-idea/pin matching.
func (n *PendingNaming) BlocksStart() bool {
	return n != nil && (n.Project || n.MatchIdeas) && !n.RouteReleased
}

// AgyStartRetry schedules automatic re-dispatch after a zero-step transient startup failure.
type AgyStartRetry struct {
	Attempt   int       `json:"attempt"`
	RetryAt   time.Time `json:"retry_at"`
	Reason    string    `json:"reason,omitempty"`
	Answer    string    `json:"answer,omitempty"`
	Resume    bool      `json:"resume,omitempty"`
	Connected bool      `json:"connected,omitempty"`
}

// ExecutionRun records one execution round's identity and confirmation evidence.
type ExecutionRun struct {
	RoundID             string          `json:"round_id"`
	Engine              string          `json:"engine,omitempty"`
	Started             string          `json:"started,omitempty"`
	SessionID           string          `json:"session_id,omitempty"`
	SessionConfirmed    bool            `json:"session_confirmed,omitempty"`
	ExecutionStartedAt  string          `json:"execution_started_at,omitempty"`
	ExecutionStartEvent string          `json:"execution_start_event,omitempty"`
	AgyQuota            json.RawMessage `json:"agy_quota,omitempty"`
	QuotaAt             string          `json:"quota_at,omitempty"`
}
