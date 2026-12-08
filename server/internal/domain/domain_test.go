package domain

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestRunStateTransitions(t *testing.T) {
	valid := [][2]RunState{
		{RunQueued, RunStreaming},
		{RunQueued, RunFailed},
		{RunQueued, RunCanceled},
		{RunStreaming, RunExecutingTools},
		{RunStreaming, RunWaitingApproval},
		{RunStreaming, RunCompleted},
		{RunStreaming, RunFailed},
		{RunStreaming, RunCanceled},
		{RunExecutingTools, RunStreaming},
		{RunExecutingTools, RunWaitingApproval},
		{RunExecutingTools, RunCompleted},
		{RunExecutingTools, RunFailed},
		{RunExecutingTools, RunCanceled},
		{RunWaitingApproval, RunExecutingTools},
		{RunWaitingApproval, RunStreaming},
		{RunWaitingApproval, RunFailed},
		{RunWaitingApproval, RunCanceled},
	}
	for _, pair := range valid {
		if !CanTransitionRun(pair[0], pair[1]) {
			t.Fatalf("expected CanTransitionRun(%q, %q) = true", pair[0], pair[1])
		}
	}

	invalid := [][2]RunState{
		{RunQueued, RunQueued},
		{RunQueued, RunCompleted},
		{RunQueued, RunExecutingTools},
		{RunCompleted, RunStreaming},
		{RunFailed, RunStreaming},
		{RunCanceled, RunQueued},
		{RunWaitingApproval, RunCompleted},
		{"unknown", RunStreaming},
	}
	for _, pair := range invalid {
		if CanTransitionRun(pair[0], pair[1]) {
			t.Fatalf("expected CanTransitionRun(%q, %q) = false", pair[0], pair[1])
		}
	}
}

func TestApprovalStateTransitions(t *testing.T) {
	if !CanTransitionApproval(ApprovalPending, ApprovalApproved) ||
		!CanTransitionApproval(ApprovalPending, ApprovalRejected) ||
		!CanTransitionApproval(ApprovalPending, ApprovalInvalidated) ||
		!CanTransitionApproval(ApprovalApproved, ApprovalExecuted) {
		t.Fatal("valid approval transition rejected")
	}
	for _, bad := range [][2]ApprovalStatus{
		{ApprovalPending, ApprovalExecuted},
		{ApprovalApproved, ApprovalRejected},
		{ApprovalRejected, ApprovalApproved},
		{ApprovalInvalidated, ApprovalApproved},
		{ApprovalExecuted, ApprovalPending},
	} {
		if CanTransitionApproval(bad[0], bad[1]) {
			t.Fatalf("expected CanTransitionApproval(%q, %q) = false", bad[0], bad[1])
		}
	}
}

func TestTaintSetMonotonicAndSerialization(t *testing.T) {
	var zero TaintSet
	if zero.IsTainted() || zero.Has(TaintExternalWeb) {
		t.Fatal("zero TaintSet should be untainted")
	}
	rawZero, err := json.Marshal(zero)
	if err != nil || string(rawZero) != "[]" {
		t.Fatalf("zero JSON = %s, err = %v", rawZero, err)
	}

	a := zero.With(TaintThirdPartyMessage, TaintExternalWeb)
	b := zero.With(TaintExternalWeb).With(TaintThirdPartyMessage, TaintExternalWeb)
	if a != b {
		t.Fatalf("canonical sets differ: %q vs %q", a.String(), b.String())
	}
	if !a.IsTainted() || !a.Has(TaintExternalWeb) || !a.Has(TaintThirdPartyMessage) || a.Has(TaintExternalFile) {
		t.Fatalf("unexpected taint membership: %v", a.Flags())
	}

	encoded, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	var decoded TaintSet
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded != a {
		t.Fatalf("decoded = %q, want %q", decoded, a)
	}
	if ParseTaintSet(a.String()) != a {
		t.Fatalf("ParseTaintSet(%q) mismatch", a.String())
	}
}

func TestNormalizeMemoryPath(t *testing.T) {
	good := map[string]string{
		"/memories/facts/user.md":   "/memories/facts/user.md",
		"/memories//facts//user.md": "/memories/facts/user.md",
		"/memories/working.md":      "/memories/working.md",
	}
	for in, want := range good {
		got, err := NormalizeMemoryPath(in)
		if err != nil || got != want {
			t.Fatalf("NormalizeMemoryPath(%q) = (%q, %v), want (%q, nil)", in, got, err, want)
		}
	}

	bad := []string{
		"",
		"memories/facts/user.md",
		"/memories",
		"/memories/",
		"/memories/facts/",
		"/memories-evil/user.md",
		"/memories/../etc/passwd",
		"/memories/facts/../user.md",
		"/memories/./user.md",
		`/memories\facts\user.md`,
		"/memories/facts/user\x00.md",
		"/memories/facts/user\n.md",
	}
	for _, in := range bad {
		if got, err := NormalizeMemoryPath(in); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("NormalizeMemoryPath(%q) = (%q, %v), want ErrInvalidInput", in, got, err)
		}
	}
}
