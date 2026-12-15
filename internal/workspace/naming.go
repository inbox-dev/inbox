package workspace

// PendingNaming tracks background slug naming, pre-start project routing,
// and pre-start trigger-idea matching.
type PendingNaming struct {
	Slug          bool   `json:"slug"`
	Project       bool   `json:"project"`
	MatchIdeas    bool   `json:"match_ideas,omitempty"`
	RouteReleased bool   `json:"route_released,omitempty"`
	StartedAt     string `json:"started_at,omitempty"`
}

// BlocksStart reports whether task dispatch should wait for pre-start project
// classification or trigger-idea matching.
func (n *PendingNaming) BlocksStart() bool {
	return n != nil && (n.Project || n.MatchIdeas) && !n.RouteReleased
}
