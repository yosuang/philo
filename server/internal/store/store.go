package store

import (
	"context"
	"time"

	"github.com/yosuang/philo/server/internal/domain"
)

type AcceptMessageParams struct {
	OwnerID        domain.OwnerID
	SessionID      domain.SessionID
	IdempotencyKey string
	PayloadHash    string
	Parts          []domain.ContentPart
	Metadata       map[string]string
}

type AcceptMessageResult struct {
	TurnID     domain.TurnID
	Message    domain.Message
	Event      domain.BusinessEvent
	InboxEvent domain.InboxEvent
	Replayed   bool
}

type RecoveredMessage struct {
	Message domain.Message
	Event   domain.BusinessEvent
}

type OrphanRecoveryResult struct {
	Messages             []RecoveredMessage
	Runs                 []domain.Run
	ReclaimedInboxEvents int
	ReclaimedTimers      int
}

type Store interface {
	Migrate(ctx context.Context) error
	Ping(ctx context.Context) error
	Close() error

	PutSecret(ctx context.Context, ownerID domain.OwnerID, secretID domain.SecretID, plaintext []byte) error
	GetSecret(ctx context.Context, ownerID domain.OwnerID, secretID domain.SecretID) ([]byte, error)
	DeleteSecret(ctx context.Context, ownerID domain.OwnerID, secretID domain.SecretID) error

	UpsertModelEndpoint(ctx context.Context, ep domain.ModelEndpoint) (domain.ModelEndpoint, error)
	GetModelEndpoint(ctx context.Context, ownerID domain.OwnerID, endpointID domain.EndpointID) (domain.ModelEndpoint, error)
	ListModelEndpoints(ctx context.Context, ownerID domain.OwnerID) ([]domain.ModelEndpoint, error)
	DeleteModelEndpoint(ctx context.Context, ownerID domain.OwnerID, endpointID domain.EndpointID) error
	SetRoleBinding(ctx context.Context, binding domain.RoleBinding) (domain.RoleBinding, error)
	GetRoleBindings(ctx context.Context, ownerID domain.OwnerID) ([]domain.RoleBinding, error)

	CreateAgent(ctx context.Context, agent domain.Agent) (domain.Agent, error)
	UpdateAgent(ctx context.Context, agent domain.Agent) (domain.Agent, error)
	GetAgent(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID) (domain.Agent, error)
	ListAgents(ctx context.Context, ownerID domain.OwnerID) ([]domain.Agent, error)

	OpenDefaultSession(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID) (domain.Session, error)
	CreateSession(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID) (domain.Session, error)
	GetSession(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) (domain.Session, error)
	UpdateSessionTaints(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, flags ...domain.TaintFlag) (domain.Session, error)

	AcceptUserMessage(ctx context.Context, params AcceptMessageParams) (AcceptMessageResult, error)
	AppendMessage(ctx context.Context, msg domain.Message) (domain.Message, error)
	CreateAssistantMessage(ctx context.Context, msg domain.Message) (domain.Message, error)
	CompleteAssistantMessage(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, messageID domain.MessageID, parts []domain.ContentPart, upstreamModel string, metadata map[string]string) (domain.Message, error)
	FailAssistantMessage(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, messageID domain.MessageID, status domain.MessageStatus, partialParts []domain.ContentPart, errDetail domain.ErrorDetail) (domain.Message, error)
	ListMessages(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, afterSeq int64, limit int) ([]domain.Message, error)

	SaveCompactionCheckpoint(ctx context.Context, cp domain.CompactionCheckpoint) (domain.CompactionCheckpoint, error)
	GetLatestCompactionCheckpoint(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) (domain.CompactionCheckpoint, error)

	AppendBusinessEvent(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, eventType string, payloadJSON []byte) (domain.BusinessEvent, error)
	ListBusinessEventsAfter(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, afterCursor int64, limit int) ([]domain.BusinessEvent, error)
	PruneBusinessEventsBefore(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, keepFromCursor int64) error

	ClaimSessionLease(ctx context.Context, sessionID domain.SessionID, holderID string, runID domain.RunID, ttl time.Duration, now time.Time) (domain.SessionLease, error)
	RenewSessionLease(ctx context.Context, sessionID domain.SessionID, holderID string, epoch int64, ttl time.Duration, now time.Time) (domain.SessionLease, error)
	ReleaseSessionLease(ctx context.Context, sessionID domain.SessionID, holderID string, epoch int64) error

	CreateRun(ctx context.Context, run domain.Run) (domain.Run, error)
	TransitionRunState(ctx context.Context, ownerID domain.OwnerID, runID domain.RunID, to domain.RunState, errDetail *domain.ErrorDetail, now time.Time) (domain.Run, error)
	GetRun(ctx context.Context, ownerID domain.OwnerID, runID domain.RunID) (domain.Run, error)

	EnqueueInboxEvent(ctx context.Context, evt domain.InboxEvent) (domain.InboxEvent, error)
	ClaimDueInboxEvents(ctx context.Context, workerID string, limit int, claimTTL time.Duration, now time.Time) ([]domain.InboxEvent, error)
	ReleaseInboxEvent(ctx context.Context, eventID domain.InboxEventID, workerID string, availableAt time.Time) error
	CompleteInboxEvent(ctx context.Context, eventID domain.InboxEventID, workerID string) error

	UpsertTimer(ctx context.Context, timer domain.Timer) (domain.Timer, error)
	GetTimer(ctx context.Context, ownerID domain.OwnerID, timerID domain.TimerID) (domain.Timer, error)
	DeleteTimer(ctx context.Context, ownerID domain.OwnerID, timerID domain.TimerID) error
	ListTimers(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) ([]domain.Timer, error)
	ClaimDueTimers(ctx context.Context, workerID string, limit int, claimTTL time.Duration, now time.Time) ([]domain.Timer, error)
	CompleteTimerFire(ctx context.Context, timerID domain.TimerID, workerID string, firedAt, nextFireAt time.Time, enabled bool) error

	RecoverOrphans(ctx context.Context, now time.Time) (OrphanRecoveryResult, error)

	CreateApproval(ctx context.Context, approval domain.Approval) (domain.Approval, error)
	GetApproval(ctx context.Context, ownerID domain.OwnerID, approvalID domain.ApprovalID) (domain.Approval, error)
	ListApprovals(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) ([]domain.Approval, error)
	DecideApproval(ctx context.Context, ownerID domain.OwnerID, approvalID domain.ApprovalID, status domain.ApprovalStatus, decidedBy domain.ActorID, now time.Time) (domain.Approval, error)
	InvalidateAndReplaceApproval(ctx context.Context, ownerID domain.OwnerID, oldApprovalID domain.ApprovalID, replacement domain.Approval, now time.Time) (domain.Approval, domain.Approval, error)

	UpsertHandTask(ctx context.Context, task domain.HandTask) (domain.HandTask, error)
	GetHandTask(ctx context.Context, ownerID domain.OwnerID, taskID domain.HandTaskID) (domain.HandTask, error)
	ListHandTasks(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) ([]domain.HandTask, error)

	PutMemoryFile(ctx context.Context, file domain.MemoryFile) (domain.MemoryFile, error)
	GetMemoryFile(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, filePath string) (domain.MemoryFile, error)
	ListMemoryFiles(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, layer domain.MemoryLayer) ([]domain.MemoryFile, error)
	DeleteMemoryFile(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, filePath string) error
	ReplaceMemoryChunksForFile(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, filePath string, layer domain.MemoryLayer, chunks []domain.MemoryChunk) error
	SearchMemoryChunks(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, queryText string, queryEmbedding []float32, limit int) ([]domain.ScoredMemoryChunk, error)
}
