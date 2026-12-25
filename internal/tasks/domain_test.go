package tasks

import "testing"

func TestTransitions(t *testing.T) {
	ok := [][2]string{
		{StatusPending, StatusBacklog}, {StatusBacklog, StatusReady}, {StatusReady, StatusInProgress},
		{StatusInProgress, StatusAIReview}, {StatusInProgress, StatusHumanReview}, // Fallback: skip AI review
		{StatusAIReview, StatusHumanReview}, {StatusHumanReview, StatusDone}, {StatusHumanReview, StatusInProgress},
		{StatusInProgress, StatusWaitingForUser}, {StatusWaitingForUser, StatusInProgress},
		{StatusReady, StatusCancelled}, {StatusInProgress, StatusBlocked},
	}
	for _, c := range ok {
		if !CanTransition(c[0], c[1], "") {
			t.Errorf("expected allowed %s -> %s", c[0], c[1])
		}
	}
	bad := [][2]string{
		{StatusPending, StatusDone}, {StatusBacklog, StatusInProgress}, {StatusDone, StatusInProgress},
		{StatusCancelled, StatusBacklog}, {StatusReady, StatusDone}, {StatusPending, StatusPending},
		{StatusBlocked, StatusDone},
	}
	for _, c := range bad {
		if CanTransition(c[0], c[1], "") {
			t.Errorf("expected rejected %s -> %s", c[0], c[1])
		}
	}
}

func TestBlockedReturnsToPreviousStatus(t *testing.T) {
	if !CanTransition(StatusBlocked, StatusInProgress, StatusInProgress) {
		t.Fatal("BLOCKED must return to status_before_block")
	}
	if CanTransition(StatusBlocked, StatusReady, StatusInProgress) {
		t.Fatal("BLOCKED must not jump to arbitrary status")
	}
}

func TestSpecGate(t *testing.T) {
	required := []string{"BUG", "FEATURE", "IMPROVEMENT"}
	cases := []struct {
		typ, to        string
		approved, emer bool
		want           bool
		reason         string
	}{
		{"FEATURE", StatusReady, false, false, false, "spec_not_approved"},
		{"FEATURE", StatusReady, true, false, true, ""},
		{"BUG", StatusInProgress, false, false, false, "spec_not_approved"},
		{"BUG", StatusInProgress, false, true, true, "emergency"},
		{"BUG", StatusDone, false, true, false, "emergency_requires_post_incident_spec"},
		{"BUG", StatusBacklog, false, false, true, ""},
		{"DOCUMENTATION", StatusReady, false, false, true, ""},
		{"DEVOPS", StatusDone, false, false, true, ""},
	}
	for _, c := range cases {
		got, reason := GateDecision(c.typ, c.to, required, c.approved, c.emer)
		if got != c.want || reason != c.reason {
			t.Errorf("%s->%s approved=%v emergency=%v: got %v %q, want %v %q", c.typ, c.to, c.approved, c.emer, got, reason, c.want, c.reason)
		}
	}
}
