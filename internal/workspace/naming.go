package workspace

// PendingNaming tracks background slug naming and pre-start project routing.
type PendingNaming struct {
	Slug          bool   `json:"slug"`
	Project       bool   `json:"project"`
	RouteReleased bool   `json:"route_released,omitempty"`
	StartedAt     string `json:"started_at,omitempty"`
}

// BlocksStart reports whether task dispatch should wait for pre-start project classification.
func (n *PendingNaming) BlocksStart() bool {
	return n != nil && n.Project && !n.RouteReleased
}
