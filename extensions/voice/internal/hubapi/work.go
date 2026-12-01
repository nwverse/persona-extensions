package hubapi

import (
	"time"
)

// Work phases (WorkState.Phase) and what a blocked session waits on (WorkState.On), docs/assistant/agent-work.md.
const (
	WorkWorking = "working"
	WorkBlocked = "blocked"
	WorkDone    = "done"

	WaitUser      = "user"      // a decision, an answer, a link to open: the hub makes a card for it
	WaitAgent     = "agent"     // another agent finishing: the hub wakes this one when it stops
	WaitExternal  = "external"  // a deploy, CI, a review, a time: the hub wakes it to check
	WaitTransient = "transient" // the model service failed for a moment: the hub sends "Continue"
)

// WorkState is a session's work state (Session.Work).
type WorkState struct {
	Phase string `json:"phase"`
	On    string `json:"on,omitempty"`
	// Line is one line for the lists: the conclusion when done, what it waits for when blocked.
	Line string `json:"line,omitempty"`
	// Wait / Then: what it waits for and what it will do then (agent, external).
	Wait string `json:"wait,omitempty"`
	// WakeAt is when the hub acts next on its own: sends "Continue" (transient) or wakes it to check (external, agent).
	WakeAt *time.Time `json:"wake_at,omitempty"`
	Agent  *WorkAgent `json:"agent,omitempty"` // the agent it waits for (on agent)
	// Questions are what the user is to decide (on user), as the card asks them.
	Questions []Question `json:"questions,omitempty"`
	// TurnAt is the end of the turn this state is about (the session's updated_at then); At when it was found, By how:
	// "rule" or "model".
	TurnAt time.Time `json:"turn_at,omitzero"`
	At     time.Time `json:"at,omitzero"`
	By     string    `json:"by,omitempty"`
}

// WorkAgent names another agent (WorkState.Agent).
type WorkAgent struct {
	MachineID string `json:"machine_id"`
	SessionID string `json:"session_id"`
	Label     string `json:"label,omitempty"`
}
