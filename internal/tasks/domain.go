package tasks

import "slices"

// Statuses (spec §10.2).
const (
	StatusPending        = "PENDING"
	StatusBacklog        = "BACKLOG"
	StatusReady          = "READY"
	StatusInProgress     = "IN_PROGRESS"
	StatusWaitingForUser = "WAITING_FOR_USER"
	StatusAIReview       = "AI_REVIEW"
	StatusHumanReview    = "HUMAN_REVIEW"
	StatusBlocked        = "BLOCKED"
	StatusDone           = "DONE"
	StatusCancelled      = "CANCELLED"
)

var Statuses = []string{StatusPending, StatusBacklog, StatusReady, StatusInProgress, StatusWaitingForUser,
	StatusAIReview, StatusHumanReview, StatusBlocked, StatusDone, StatusCancelled}

var Types = []string{"BUG", "FEATURE", "IMPROVEMENT", "TECHNICAL_DEBT", "REFACTOR", "DEVOPS", "INVESTIGATION", "DOCUMENTATION", "MAINTENANCE"}

var Priorities = []string{"P1", "P2", "P3", "P4"}

// ReporterTypes: REPORTER may create BUG, FEATURE and GENERAL (mapped to MAINTENANCE, OQ-7).
var ReporterTypes = []string{"BUG", "FEATURE", "MAINTENANCE"}

var transitions = map[string][]string{
	StatusPending:        {StatusBacklog, StatusReady, StatusBlocked, StatusCancelled},
	StatusBacklog:        {StatusPending, StatusReady, StatusBlocked, StatusCancelled},
	StatusReady:          {StatusBacklog, StatusInProgress, StatusBlocked, StatusCancelled},
	StatusInProgress:     {StatusReady, StatusWaitingForUser, StatusAIReview, StatusHumanReview, StatusBlocked, StatusCancelled},
	StatusWaitingForUser: {StatusInProgress, StatusBlocked, StatusCancelled},
	StatusAIReview:       {StatusInProgress, StatusHumanReview, StatusBlocked, StatusCancelled},
	StatusHumanReview:    {StatusInProgress, StatusDone, StatusBlocked, StatusCancelled},
	StatusBlocked:        {StatusCancelled}, // + return to status_before_block
	StatusDone:           {},
	StatusCancelled:      {},
}

// CanTransition reports whether from→to is allowed by the task state machine.
func CanTransition(from, to, statusBeforeBlock string) bool {
	if from == to {
		return false
	}
	if from == StatusBlocked && to == statusBeforeBlock && statusBeforeBlock != "" {
		return true
	}
	return slices.Contains(transitions[from], to)
}

// AllowedTargets lists the statuses reachable from `from`.
func AllowedTargets(from, statusBeforeBlock string) []string {
	out := append([]string{}, transitions[from]...)
	if from == StatusBlocked && statusBeforeBlock != "" {
		out = append([]string{statusBeforeBlock}, out...)
	}
	return out
}

// developmentStatuses require an approved specification for spec-gated task types (spec §1.2, §32 p.15).
var developmentStatuses = []string{StatusReady, StatusInProgress, StatusWaitingForUser, StatusAIReview, StatusHumanReview, StatusDone}

// RequiresApprovedSpec reports whether moving a task of taskType into `to` needs an APPROVED spec.
func RequiresApprovedSpec(taskType, to string, specRequiredTypes []string) bool {
	return slices.Contains(specRequiredTypes, taskType) && slices.Contains(developmentStatuses, to)
}

// GateDecision evaluates the Customer-Approved Specification gate.
//   - approved spec → allowed
//   - active emergency authorization → allowed for work statuses, but never DONE (post-incident spec must be approved first)
func GateDecision(taskType, to string, specRequiredTypes []string, hasApprovedSpec, hasActiveEmergency bool) (bool, string) {
	if !RequiresApprovedSpec(taskType, to, specRequiredTypes) || hasApprovedSpec {
		return true, ""
	}
	if hasActiveEmergency && to != StatusDone && to != StatusReady {
		return true, "emergency"
	}
	if hasActiveEmergency && to == StatusDone {
		return false, "emergency_requires_post_incident_spec"
	}
	return false, "spec_not_approved"
}

func IsTerminal(s string) bool { return s == StatusDone || s == StatusCancelled }
