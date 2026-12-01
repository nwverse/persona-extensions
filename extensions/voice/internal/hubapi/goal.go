package hubapi

import (
	"time"
)

// GoalInfo is a goal the agent keeps working toward until it holds (docs/integrations/agent-goal.md): Claude Code's /goal, whose
// Stop hook checks the condition each time the agent would stop, or a Codex thread goal.
type GoalInfo struct {
	Objective string `json:"objective"`
	// Status is one of the Goal* values: Claude Code's goals are active until met (complete); Codex has the others too.
	Status string `json:"status"`
	// Reason is Claude Code's latest check of the condition: why it holds, or what is still missing.
	Reason    string    `json:"reason,omitempty"`
	Seconds   int       `json:"seconds,omitempty"` // time spent on it so far
	UpdatedAt time.Time `json:"updated_at,omitempty"`
}

// PlanInfo is an agent's latest task list, counted (docs/integrations/agent-goal.md "Plan"): Done of Total items completed, and
// Current, the item in progress (its activeForm, else its subject) on one line, "" when none is. At is when the
// counts or Current last changed.
type PlanInfo struct {
	Done  int       `json:"done"`
	Total int       `json:"total"`
	At    time.Time `json:"at"`
}
