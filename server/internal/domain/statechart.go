package domain

import "slices"

type RunState string

const (
	RunQueued          RunState = "queued"
	RunStreaming       RunState = "streaming"
	RunExecutingTools  RunState = "executing_tools"
	RunWaitingApproval RunState = "waiting_approval"
	RunCompleted       RunState = "completed"
	RunFailed          RunState = "failed"
	RunCanceled        RunState = "canceled"
)

var runTransitions = map[RunState][]RunState{
	RunQueued:          {RunStreaming, RunFailed, RunCanceled},
	RunStreaming:       {RunExecutingTools, RunWaitingApproval, RunCompleted, RunFailed, RunCanceled},
	RunExecutingTools:  {RunStreaming, RunWaitingApproval, RunCompleted, RunFailed, RunCanceled},
	RunWaitingApproval: {RunExecutingTools, RunStreaming, RunFailed, RunCanceled},
	RunCompleted:       {},
	RunFailed:          {},
	RunCanceled:        {},
}

func CanTransitionRun(from, to RunState) bool {
	allowed, ok := runTransitions[from]
	return ok && slices.Contains(allowed, to)
}

func (s RunState) IsTerminal() bool {
	return s == RunCompleted || s == RunFailed || s == RunCanceled
}

type ApprovalStatus string

const (
	ApprovalPending     ApprovalStatus = "pending"
	ApprovalApproved    ApprovalStatus = "approved"
	ApprovalRejected    ApprovalStatus = "rejected"
	ApprovalInvalidated ApprovalStatus = "invalidated"
	ApprovalExecuted    ApprovalStatus = "executed"
)

var approvalTransitions = map[ApprovalStatus][]ApprovalStatus{
	ApprovalPending:     {ApprovalApproved, ApprovalRejected, ApprovalInvalidated},
	ApprovalApproved:    {ApprovalExecuted},
	ApprovalRejected:    {},
	ApprovalInvalidated: {},
	ApprovalExecuted:    {},
}

func CanTransitionApproval(from, to ApprovalStatus) bool {
	allowed, ok := approvalTransitions[from]
	return ok && slices.Contains(allowed, to)
}

type HandTaskStatus string

const (
	HandTaskQueued    HandTaskStatus = "queued"
	HandTaskRunning   HandTaskStatus = "running"
	HandTaskCompleted HandTaskStatus = "completed"
	HandTaskFailed    HandTaskStatus = "failed"
	HandTaskCanceled  HandTaskStatus = "canceled"
)

var handTaskTransitions = map[HandTaskStatus][]HandTaskStatus{
	HandTaskQueued:    {HandTaskRunning, HandTaskCompleted, HandTaskFailed, HandTaskCanceled},
	HandTaskRunning:   {HandTaskCompleted, HandTaskFailed, HandTaskCanceled},
	HandTaskCompleted: {},
	HandTaskFailed:    {},
	HandTaskCanceled:  {},
}

func CanTransitionHandTask(from, to HandTaskStatus) bool {
	allowed, ok := handTaskTransitions[from]
	return ok && slices.Contains(allowed, to)
}
