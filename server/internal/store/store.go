package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"github.com/yosuang/philo/server/internal/config"
	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/migrations"
)

type EncryptedSecret struct {
	OwnerID    domain.OwnerID
	SecretID   domain.SecretID
	Nonce      []byte
	Ciphertext []byte
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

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
	Driver() string
	Migrate(ctx context.Context) error
	Ping(ctx context.Context) error
	Close() error

	UpsertEncryptedSecret(ctx context.Context, sec EncryptedSecret) error
	GetEncryptedSecret(ctx context.Context, ownerID domain.OwnerID, secretID domain.SecretID) (EncryptedSecret, error)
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

func Open(ctx context.Context, cfg config.DatabaseConfig) (Store, error) {
	switch strings.TrimSpace(cfg.Driver) {
	case config.DriverSQLite:
		return openSQLite(ctx, cfg)
	case config.DriverPostgres:
		return openPostgres(ctx, cfg)
	default:
		return nil, fmt.Errorf("%w: unsupported store driver %q", domain.ErrInvalidInput, cfg.Driver)
	}
}

func OpenWithRetry(ctx context.Context, cfg config.DatabaseConfig, maxAttempts int, interval time.Duration, logger *slog.Logger) (Store, error) {
	if cfg.Driver != config.DriverPostgres || maxAttempts <= 1 {
		return Open(ctx, cfg)
	}
	if interval <= 0 {
		interval = time.Second
	}
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		st, err := openPostgres(ctx, cfg)
		if err == nil {
			return st, nil
		}
		lastErr = err
		if logger != nil {
			logger.WarnContext(ctx, "store.postgres_not_ready",
				slog.Int("attempt", attempt),
				slog.String("error.message", err.Error()),
			)
		}
		if attempt == maxAttempts {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(interval):
		}
	}
	return nil, lastErr
}

func OpenPostgresFromPool(pool *pgxpool.Pool) (Store, error) {
	return newPostgresFromPool(pool)
}

func runMigrations(ctx context.Context, dialect goose.Dialect, db *sql.DB, subDir string) error {
	subFS, err := fs.Sub(migrations.FS, subDir)
	if err != nil {
		return fmt.Errorf("sub migrations fs %s: %w", subDir, err)
	}
	provider, err := goose.NewProvider(dialect, db, subFS, goose.WithLogger(goose.NopLogger()))
	if err != nil {
		return fmt.Errorf("init goose provider %s: %w", subDir, err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("run goose migrations %s: %w", subDir, err)
	}
	return nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func nowUTC() time.Time {
	return time.Now().UTC().Truncate(time.Microsecond)
}

func normTime(t time.Time) time.Time {
	if t.IsZero() {
		return nowUTC()
	}
	return t.UTC().Truncate(time.Microsecond)
}

func toNanos(t time.Time) int64 {
	return normTime(t).UnixNano()
}

func fromNanos(ns int64) time.Time {
	return time.Unix(0, ns).UTC()
}

func boolToInt64(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func int64ToBool(v int64) bool {
	return v != 0
}

func marshalStringMap(m map[string]string) (string, error) {
	if len(m) == 0 {
		return "{}", nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func unmarshalStringMap(raw string) (map[string]string, error) {
	if raw == "" || raw == "{}" {
		return nil, nil
	}
	var out map[string]string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func requireRowsCount(n int64) error {
	if n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func validMessageRole(r domain.MessageRole) bool {
	switch r {
	case domain.MessageRoleUser, domain.MessageRoleAssistant, domain.MessageRoleSystem, domain.MessageRoleTool:
		return true
	default:
		return false
	}
}

func validMessageStatus(st domain.MessageStatus) bool {
	switch st {
	case domain.MessageStatusStreaming, domain.MessageStatusComplete, domain.MessageStatusError, domain.MessageStatusCanceled:
		return true
	default:
		return false
	}
}

func isNoRows(err error) bool {
	return errors.Is(err, sql.ErrNoRows)
}
