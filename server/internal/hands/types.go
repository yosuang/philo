package hands

import (
	"context"
	"time"

	"github.com/yosuang/philo/server/internal/domain"
)

const (
	SlotSandbox = "sandbox"
	SlotCoding  = "coding"

	DriverSandboxNone    = "none"
	DriverSandboxLocalOS = "local-os-sandbox"
	DriverSandboxRemote  = "remote-sandbox"

	DriverCodingDisabled   = "disabled"
	DriverCodingRemoteTask = "remote-coding-task"

	DefaultMaxOutputBytes = 256 * 1024
	DefaultMaxFileBytes   = 4 * 1024 * 1024
	DefaultHTTPMaxBytes   = 8 * 1024 * 1024
	DefaultExecTimeout    = 30 * time.Second
)

type ExecRequest struct {
	WorkDir        string        `json:"workDir"`
	Program        string        `json:"program"`
	Args           []string      `json:"args,omitempty"`
	Timeout        time.Duration `json:"timeout,omitempty"`
	MaxOutputBytes int           `json:"maxOutputBytes,omitempty"`
	AllowNetwork   bool          `json:"allowNetwork,omitempty"`
}

type ExecResult struct {
	ExitCode  int           `json:"exitCode"`
	Stdout    string        `json:"stdout"`
	Stderr    string        `json:"stderr"`
	Truncated bool          `json:"truncated"`
	Duration  time.Duration `json:"duration"`
}

type SandboxHand interface {
	Driver() string
	Exec(ctx context.Context, req ExecRequest) (ExecResult, error)
	ReadFile(ctx context.Context, workDir, relPath string, maxBytes int) ([]byte, error)
	WriteFile(ctx context.Context, workDir, relPath string, content []byte) error
}

type CodingTaskRequest struct {
	IdempotencyKey string            `json:"idempotencyKey,omitempty"`
	RepoRef        string            `json:"repoRef"`
	Prompt         string            `json:"prompt"`
	Metadata       map[string]string `json:"metadata,omitempty"`
}

type CodingTaskSnapshot struct {
	ExternalTaskID string                `json:"externalTaskId"`
	Status         domain.HandTaskStatus `json:"status"`
	Summary        string                `json:"summary,omitempty"`
	ResultJSON     string                `json:"resultJson,omitempty"`
	LastCursor     string                `json:"lastCursor,omitempty"`
	UpdatedAt      time.Time             `json:"updatedAt,omitempty"`
}

type CodingTaskEvent struct {
	Cursor         string                `json:"cursor"`
	ExternalTaskID string                `json:"externalTaskId,omitempty"`
	Type           string                `json:"type"`
	Status         domain.HandTaskStatus `json:"status,omitempty"`
	Summary        string                `json:"summary,omitempty"`
	PayloadJSON    string                `json:"payloadJson,omitempty"`
	CreatedAt      time.Time             `json:"createdAt,omitempty"`
}

type CodingHand interface {
	Driver() string
	SubmitTask(ctx context.Context, req CodingTaskRequest) (CodingTaskSnapshot, error)
	GetTask(ctx context.Context, externalTaskID string) (CodingTaskSnapshot, error)
	StreamTaskEvents(ctx context.Context, externalTaskID, afterCursor string, onEvent func(CodingTaskEvent) error) error
	CancelTask(ctx context.Context, externalTaskID string) error
}
