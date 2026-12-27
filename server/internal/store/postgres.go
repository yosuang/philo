package store

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/yosuang/philo/server/internal/config"
	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/idempotency"
	"github.com/yosuang/philo/server/internal/store/pgdb"
)

type pgStore struct {
	pool *pgxpool.Pool
	q    *pgdb.Queries
}

var _ Store = (*pgStore)(nil)

func openPostgres(ctx context.Context, cfg config.DatabaseConfig) (Store, error) {
	if strings.TrimSpace(cfg.DSN) == "" {
		return nil, fmt.Errorf("%w: empty postgres databaseURL", domain.ErrInvalidInput)
	}
	pool, err := pgxpool.New(ctx, cfg.DSN)
	if err != nil {
		return nil, err
	}
	pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	err = pool.Ping(pingCtx)
	cancel()
	if err != nil {
		pool.Close()
		return nil, err
	}
	st := &pgStore{pool: pool, q: pgdb.New(pool)}
	if cfg.AutoMigrate {
		if mErr := st.Migrate(ctx); mErr != nil {
			pool.Close()
			return nil, mErr
		}
	}
	return st, nil
}

func newPostgresFromPool(pool *pgxpool.Pool) (*pgStore, error) {
	if pool == nil {
		return nil, fmt.Errorf("%w: pool is required", domain.ErrInvalidInput)
	}
	return &pgStore{pool: pool, q: pgdb.New(pool)}, nil
}

func (s *pgStore) Driver() string { return config.DriverPostgres }

func (s *pgStore) Migrate(ctx context.Context) error {
	sqlDB := stdlib.OpenDBFromPool(s.pool)
	defer sqlDB.Close()
	return runMigrations(ctx, goose.DialectPostgres, sqlDB, "postgres")
}

func (s *pgStore) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

func (s *pgStore) Close() error {
	if s.pool != nil {
		s.pool.Close()
	}
	return nil
}

func (s *pgStore) UpsertEncryptedSecret(ctx context.Context, sec EncryptedSecret) error {
	if sec.OwnerID == "" || sec.SecretID == "" {
		return fmt.Errorf("%w: ownerID and secretID are required", domain.ErrInvalidInput)
	}
	now := nowUTC()
	return s.q.UpsertEncryptedSecret(ctx, pgdb.UpsertEncryptedSecretParams{
		OwnerID:    string(sec.OwnerID),
		SecretID:   string(sec.SecretID),
		Nonce:      sec.Nonce,
		Ciphertext: sec.Ciphertext,
		CreatedAt:  pgTimestamp(now),
	})
}

func (s *pgStore) GetEncryptedSecret(ctx context.Context, ownerID domain.OwnerID, secretID domain.SecretID) (EncryptedSecret, error) {
	row, err := s.q.GetEncryptedSecret(ctx, pgdb.GetEncryptedSecretParams{
		OwnerID:  string(ownerID),
		SecretID: string(secretID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return EncryptedSecret{}, domain.ErrNotFound
	}
	if err != nil {
		return EncryptedSecret{}, err
	}
	return EncryptedSecret{
		OwnerID:    domain.OwnerID(row.OwnerID),
		SecretID:   domain.SecretID(row.SecretID),
		Nonce:      append([]byte(nil), row.Nonce...),
		Ciphertext: append([]byte(nil), row.Ciphertext...),
		CreatedAt:  row.CreatedAt.Time.UTC(),
		UpdatedAt:  row.UpdatedAt.Time.UTC(),
	}, nil
}

func (s *pgStore) DeleteSecret(ctx context.Context, ownerID domain.OwnerID, secretID domain.SecretID) error {
	n, err := s.q.DeleteSecret(ctx, pgdb.DeleteSecretParams{
		OwnerID:  string(ownerID),
		SecretID: string(secretID),
	})
	if err != nil {
		return err
	}
	return requireRowsCount(n)
}

func (s *pgStore) UpsertModelEndpoint(ctx context.Context, ep domain.ModelEndpoint) (domain.ModelEndpoint, error) {
	if ep.OwnerID == "" || ep.Dialect == "" || ep.BaseURL == "" {
		return domain.ModelEndpoint{}, fmt.Errorf("%w: ownerID, dialect, and baseURL are required", domain.ErrInvalidInput)
	}
	if ep.ID == "" {
		ep.ID = domain.EndpointID(uuid.NewString())
	}
	headersJSON, err := marshalStringMap(ep.StaticHeaders)
	if err != nil {
		return domain.ModelEndpoint{}, err
	}
	now := nowUTC()
	row, err := s.q.UpsertModelEndpoint(ctx, pgdb.UpsertModelEndpointParams{
		OwnerID:           string(ep.OwnerID),
		ID:                string(ep.ID),
		Label:             ep.Label,
		Dialect:           string(ep.Dialect),
		BaseUrl:           ep.BaseURL,
		ApiKeySecretID:    string(ep.APIKeySecretID),
		StaticHeadersJson: []byte(headersJSON),
		SessionHeaderName: ep.SessionHeaderName,
		AllowPlainHttp:    ep.AllowPlainHTTP,
		CreatedAt:         pgTimestamp(now),
	})
	if err != nil {
		return domain.ModelEndpoint{}, err
	}
	ep.CreatedAt = row.CreatedAt.Time.UTC()
	ep.UpdatedAt = row.UpdatedAt.Time.UTC()
	return ep, nil
}

func (s *pgStore) GetModelEndpoint(ctx context.Context, ownerID domain.OwnerID, endpointID domain.EndpointID) (domain.ModelEndpoint, error) {
	row, err := s.q.GetModelEndpoint(ctx, pgdb.GetModelEndpointParams{
		OwnerID: string(ownerID),
		ID:      string(endpointID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ModelEndpoint{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.ModelEndpoint{}, err
	}
	return pgModelEndpointToDomain(row)
}

func (s *pgStore) ListModelEndpoints(ctx context.Context, ownerID domain.OwnerID) ([]domain.ModelEndpoint, error) {
	rows, err := s.q.ListModelEndpoints(ctx, string(ownerID))
	if err != nil {
		return nil, err
	}
	out := make([]domain.ModelEndpoint, 0, len(rows))
	for _, r := range rows {
		ep, err := pgModelEndpointToDomain(r)
		if err != nil {
			return nil, err
		}
		out = append(out, ep)
	}
	return out, nil
}

func (s *pgStore) DeleteModelEndpoint(ctx context.Context, ownerID domain.OwnerID, endpointID domain.EndpointID) error {
	n, err := s.q.DeleteModelEndpoint(ctx, pgdb.DeleteModelEndpointParams{
		OwnerID: string(ownerID),
		ID:      string(endpointID),
	})
	if err != nil {
		return err
	}
	return requireRowsCount(n)
}

func (s *pgStore) SetRoleBinding(ctx context.Context, binding domain.RoleBinding) (domain.RoleBinding, error) {
	if binding.OwnerID == "" || binding.Role == "" || binding.EndpointID == "" || binding.ModelID == "" {
		return domain.RoleBinding{}, fmt.Errorf("%w: ownerID, role, endpointID, and modelID are required", domain.ErrInvalidInput)
	}
	now := nowUTC()
	err := s.q.UpsertRoleBinding(ctx, pgdb.UpsertRoleBindingParams{
		OwnerID:    string(binding.OwnerID),
		Role:       string(binding.Role),
		EndpointID: string(binding.EndpointID),
		ModelID:    binding.ModelID,
		UpdatedAt:  pgTimestamp(now),
	})
	if err != nil {
		if isPGForeignKey(err) {
			return domain.RoleBinding{}, domain.ErrNotFound
		}
		return domain.RoleBinding{}, err
	}
	binding.UpdatedAt = now
	return binding, nil
}

func (s *pgStore) GetRoleBindings(ctx context.Context, ownerID domain.OwnerID) ([]domain.RoleBinding, error) {
	rows, err := s.q.ListRoleBindings(ctx, string(ownerID))
	if err != nil {
		return nil, err
	}
	out := make([]domain.RoleBinding, 0, len(rows))
	for _, r := range rows {
		out = append(out, domain.RoleBinding{
			OwnerID:    domain.OwnerID(r.OwnerID),
			Role:       domain.ModelRole(r.Role),
			EndpointID: domain.EndpointID(r.EndpointID),
			ModelID:    r.ModelID,
			UpdatedAt:  r.UpdatedAt.Time.UTC(),
		})
	}
	return out, nil
}

func (s *pgStore) CreateAgent(ctx context.Context, agent domain.Agent) (domain.Agent, error) {
	if agent.OwnerID == "" || strings.TrimSpace(agent.Name) == "" {
		return domain.Agent{}, fmt.Errorf("%w: ownerID and name are required", domain.ErrInvalidInput)
	}
	if agent.ID == "" {
		agent.ID = domain.AgentID(uuid.NewString())
	}
	now := nowUTC()
	agent.CreatedAt = now
	agent.UpdatedAt = now
	err := s.q.CreateAgent(ctx, pgdb.CreateAgentParams{
		ID:             string(agent.ID),
		OwnerID:        string(agent.OwnerID),
		Name:           agent.Name,
		Instructions:   agent.Instructions,
		DefaultModelID: agent.DefaultModelID,
		SandboxDriver:  agent.SandboxDriver,
		CodingDriver:   agent.CodingDriver,
		CreatedAt:      pgTimestamp(now),
	})
	if err != nil {
		if isPGUnique(err) {
			return domain.Agent{}, domain.ErrConflict
		}
		return domain.Agent{}, err
	}
	return agent, nil
}

func (s *pgStore) UpdateAgent(ctx context.Context, agent domain.Agent) (domain.Agent, error) {
	if agent.ID == "" || agent.OwnerID == "" || strings.TrimSpace(agent.Name) == "" {
		return domain.Agent{}, fmt.Errorf("%w: id, ownerID, and name are required", domain.ErrInvalidInput)
	}
	now := nowUTC()
	createdAt, err := s.q.UpdateAgent(ctx, pgdb.UpdateAgentParams{
		Name:           agent.Name,
		Instructions:   agent.Instructions,
		DefaultModelID: agent.DefaultModelID,
		SandboxDriver:  agent.SandboxDriver,
		CodingDriver:   agent.CodingDriver,
		UpdatedAt:      pgTimestamp(now),
		ID:             string(agent.ID),
		OwnerID:        string(agent.OwnerID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Agent{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Agent{}, err
	}
	agent.CreatedAt = createdAt.Time.UTC()
	agent.UpdatedAt = now
	return agent, nil
}

func (s *pgStore) GetAgent(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID) (domain.Agent, error) {
	row, err := s.q.GetAgent(ctx, pgdb.GetAgentParams{
		ID:      string(agentID),
		OwnerID: string(ownerID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Agent{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Agent{}, err
	}
	return pgAgentToDomain(row), nil
}

func (s *pgStore) ListAgents(ctx context.Context, ownerID domain.OwnerID) ([]domain.Agent, error) {
	rows, err := s.q.ListAgents(ctx, string(ownerID))
	if err != nil {
		return nil, err
	}
	out := make([]domain.Agent, 0, len(rows))
	for _, r := range rows {
		out = append(out, pgAgentToDomain(r))
	}
	return out, nil
}

func (s *pgStore) OpenDefaultSession(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID) (domain.Session, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Session{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := pgdb.New(tx)

	if err := ensurePGAgentOwned(ctx, qtx, ownerID, agentID); err != nil {
		return domain.Session{}, err
	}
	now := nowUTC()
	if err := qtx.InsertDefaultSessionIgnore(ctx, pgdb.InsertDefaultSessionIgnoreParams{
		ID:        uuid.NewString(),
		OwnerID:   string(ownerID),
		AgentID:   string(agentID),
		CreatedAt: pgTimestamp(now),
	}); err != nil {
		return domain.Session{}, err
	}
	row, err := qtx.GetDefaultSession(ctx, pgdb.GetDefaultSessionParams{
		OwnerID: string(ownerID),
		AgentID: string(agentID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Session{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Session{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Session{}, err
	}
	return pgSessionToDomain(row), nil
}

func (s *pgStore) CreateSession(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID) (domain.Session, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Session{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := pgdb.New(tx)

	if err := ensurePGAgentOwned(ctx, qtx, ownerID, agentID); err != nil {
		return domain.Session{}, err
	}
	now := nowUTC()
	sess := domain.Session{
		ID:        domain.SessionID(uuid.NewString()),
		OwnerID:   ownerID,
		AgentID:   agentID,
		IsDefault: false,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := qtx.CreateSession(ctx, pgdb.CreateSessionParams{
		ID:        string(sess.ID),
		OwnerID:   string(ownerID),
		AgentID:   string(agentID),
		CreatedAt: pgTimestamp(now),
	}); err != nil {
		return domain.Session{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Session{}, err
	}
	return sess, nil
}

func (s *pgStore) GetSession(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) (domain.Session, error) {
	row, err := s.q.GetSession(ctx, pgdb.GetSessionParams{
		ID:      string(sessionID),
		OwnerID: string(ownerID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Session{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Session{}, err
	}
	return pgSessionToDomain(row), nil
}

func (s *pgStore) UpdateSessionTaints(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, flags ...domain.TaintFlag) (domain.Session, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Session{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := pgdb.New(tx)

	row, err := qtx.GetSessionForUpdate(ctx, pgdb.GetSessionForUpdateParams{
		ID:      string(sessionID),
		OwnerID: string(ownerID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Session{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Session{}, err
	}
	sess := pgSessionToDomain(row)
	next := sess.Taints.With(flags...)
	now := nowUTC()
	if err := qtx.UpdateSessionTaints(ctx, pgdb.UpdateSessionTaintsParams{
		Taints:    next.String(),
		UpdatedAt: pgTimestamp(now),
		ID:        string(sessionID),
		OwnerID:   string(ownerID),
	}); err != nil {
		return domain.Session{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Session{}, err
	}
	sess.Taints = next
	sess.UpdatedAt = now
	return sess, nil
}

func (s *pgStore) AcceptUserMessage(ctx context.Context, params AcceptMessageParams) (AcceptMessageResult, error) {
	if params.OwnerID == "" || params.SessionID == "" || strings.TrimSpace(params.IdempotencyKey) == "" || len(params.Parts) == 0 {
		return AcceptMessageResult{}, fmt.Errorf("%w: ownerID, sessionID, idempotencyKey, and parts are required", domain.ErrInvalidInput)
	}
	payloadHash := params.PayloadHash
	if payloadHash == "" {
		partsRaw, err := json.Marshal(params.Parts)
		if err != nil {
			return AcceptMessageResult{}, err
		}
		var generic any
		if err := json.Unmarshal(partsRaw, &generic); err != nil {
			return AcceptMessageResult{}, err
		}
		payloadHash, err = idempotency.Hash(generic)
		if err != nil {
			return AcceptMessageResult{}, err
		}
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return AcceptMessageResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := pgdb.New(tx)

	wm, err := qtx.GetSessionWatermarksForUpdate(ctx, pgdb.GetSessionWatermarksForUpdateParams{
		ID:      string(params.SessionID),
		OwnerID: string(params.OwnerID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return AcceptMessageResult{}, domain.ErrNotFound
	}
	if err != nil {
		return AcceptMessageResult{}, err
	}

	ik, err := qtx.GetIdempotencyKey(ctx, pgdb.GetIdempotencyKeyParams{
		OwnerID:        string(params.OwnerID),
		SessionID:      string(params.SessionID),
		IdempotencyKey: params.IdempotencyKey,
	})
	if err == nil {
		if ik.PayloadHash != payloadHash {
			return AcceptMessageResult{}, domain.ErrIdempotencyConflict
		}
		msgRow, err := qtx.GetMessage(ctx, pgdb.GetMessageParams{
			ID:        ik.MessageID,
			SessionID: string(params.SessionID),
			OwnerID:   string(params.OwnerID),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return AcceptMessageResult{}, domain.ErrNotFound
		}
		if err != nil {
			return AcceptMessageResult{}, err
		}
		msg, err := pgMessageToDomain(msgRow)
		if err != nil {
			return AcceptMessageResult{}, err
		}
		var evt domain.BusinessEvent
		if evtRow, eErr := qtx.GetBusinessEvent(ctx, pgdb.GetBusinessEventParams{
			SessionID: string(params.SessionID),
			Cursor:    ik.EventCursor,
		}); eErr == nil {
			evt = pgBusinessEventToDomain(evtRow)
		}
		var inboxEvt domain.InboxEvent
		if ibRow, iErr := qtx.GetInboxEventByID(ctx, ik.InboxEventID); iErr == nil {
			inboxEvt = pgInboxEventToDomain(ibRow)
		}
		if err := tx.Commit(ctx); err != nil {
			return AcceptMessageResult{}, err
		}
		return AcceptMessageResult{
			TurnID:     domain.TurnID(ik.TurnID),
			Message:    msg,
			Event:      evt,
			InboxEvent: inboxEvt,
			Replayed:   true,
		}, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return AcceptMessageResult{}, err
	}

	now := nowUTC()
	nextSeq := wm.LastMessageSeq + 1
	nextCursor := wm.HighWater + 1

	newTurnID := domain.TurnID(uuid.NewString())
	newMsg := domain.Message{
		ID:        domain.MessageID(uuid.NewString()),
		SessionID: params.SessionID,
		OwnerID:   params.OwnerID,
		TurnID:    newTurnID,
		Seq:       nextSeq,
		Role:      domain.MessageRoleUser,
		Status:    domain.MessageStatusComplete,
		Parts:     params.Parts,
		Metadata:  params.Metadata,
		CreatedAt: now,
		UpdatedAt: now,
	}
	partsJSON, err := json.Marshal(newMsg.Parts)
	if err != nil {
		return AcceptMessageResult{}, err
	}
	metaJSON, err := marshalStringMap(newMsg.Metadata)
	if err != nil {
		return AcceptMessageResult{}, err
	}

	if err := qtx.InsertMessage(ctx, pgdb.InsertMessageParams{
		ID:            string(newMsg.ID),
		SessionID:     string(newMsg.SessionID),
		OwnerID:       string(newMsg.OwnerID),
		TurnID:        string(newMsg.TurnID),
		Seq:           newMsg.Seq,
		Role:          string(newMsg.Role),
		Status:        string(newMsg.Status),
		PartsJson:     partsJSON,
		UpstreamModel: "",
		ErrorJson:     nil,
		MetadataJson:  []byte(metaJSON),
		CreatedAt:     pgTimestamp(now),
	}); err != nil {
		return AcceptMessageResult{}, err
	}

	evtPayload, err := json.Marshal(newMsg)
	if err != nil {
		return AcceptMessageResult{}, err
	}
	newEvt := domain.BusinessEvent{
		Cursor:      nextCursor,
		SessionID:   params.SessionID,
		OwnerID:     params.OwnerID,
		EventType:   "message.created",
		PayloadJSON: evtPayload,
		CreatedAt:   now,
	}
	if err := qtx.InsertBusinessEvent(ctx, pgdb.InsertBusinessEventParams{
		SessionID:   string(params.SessionID),
		Cursor:      nextCursor,
		OwnerID:     string(params.OwnerID),
		EventType:   newEvt.EventType,
		PayloadJson: evtPayload,
		CreatedAt:   pgTimestamp(now),
	}); err != nil {
		return AcceptMessageResult{}, err
	}

	inboxPayload, err := json.Marshal(map[string]string{
		"turnId":    string(newTurnID),
		"messageId": string(newMsg.ID),
	})
	if err != nil {
		return AcceptMessageResult{}, err
	}
	newInbox := domain.InboxEvent{
		ID:          domain.InboxEventID(uuid.NewString()),
		OwnerID:     params.OwnerID,
		SessionID:   params.SessionID,
		Kind:        "user_message",
		DedupKey:    "turn:" + string(newTurnID),
		PayloadJSON: inboxPayload,
		Status:      domain.InboxPending,
		AvailableAt: now,
		CreatedAt:   now,
	}
	if err := qtx.InsertInboxEvent(ctx, pgdb.InsertInboxEventParams{
		ID:          string(newInbox.ID),
		OwnerID:     string(newInbox.OwnerID),
		SessionID:   string(newInbox.SessionID),
		Kind:        newInbox.Kind,
		DedupKey:    newInbox.DedupKey,
		PayloadJson: newInbox.PayloadJSON,
		Status:      string(newInbox.Status),
		AvailableAt: pgTimestamp(now),
		CreatedAt:   pgTimestamp(now),
	}); err != nil {
		return AcceptMessageResult{}, err
	}

	if err := qtx.CreateIdempotencyKey(ctx, pgdb.CreateIdempotencyKeyParams{
		OwnerID:        string(params.OwnerID),
		SessionID:      string(params.SessionID),
		IdempotencyKey: params.IdempotencyKey,
		PayloadHash:    payloadHash,
		TurnID:         string(newTurnID),
		MessageID:      string(newMsg.ID),
		EventCursor:    nextCursor,
		InboxEventID:   string(newInbox.ID),
		CreatedAt:      pgTimestamp(now),
	}); err != nil {
		return AcceptMessageResult{}, err
	}

	if err := qtx.UpdateSessionWatermarks(ctx, pgdb.UpdateSessionWatermarksParams{
		HighWater:      nextCursor,
		LastMessageSeq: nextSeq,
		UpdatedAt:      pgTimestamp(now),
		ID:             string(params.SessionID),
		OwnerID:        string(params.OwnerID),
	}); err != nil {
		return AcceptMessageResult{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return AcceptMessageResult{}, err
	}
	return AcceptMessageResult{
		TurnID:     newTurnID,
		Message:    newMsg,
		Event:      newEvt,
		InboxEvent: newInbox,
		Replayed:   false,
	}, nil
}

func (s *pgStore) AppendMessage(ctx context.Context, msg domain.Message) (domain.Message, error) {
	if msg.OwnerID == "" || msg.SessionID == "" || !validMessageRole(msg.Role) {
		return domain.Message{}, fmt.Errorf("%w: ownerID, sessionID, and valid role are required", domain.ErrInvalidInput)
	}
	if msg.ID == "" {
		msg.ID = domain.MessageID(uuid.NewString())
	}
	if msg.Status == "" {
		msg.Status = domain.MessageStatusComplete
	}
	if !validMessageStatus(msg.Status) {
		return domain.Message{}, fmt.Errorf("%w: invalid message status %q", domain.ErrInvalidInput, msg.Status)
	}
	if msg.Parts == nil {
		msg.Parts = []domain.ContentPart{}
	}
	partsJSON, err := json.Marshal(msg.Parts)
	if err != nil {
		return domain.Message{}, err
	}
	metaJSON, err := marshalStringMap(msg.Metadata)
	if err != nil {
		return domain.Message{}, err
	}
	var errJSON []byte
	if msg.Error != nil {
		errJSON, err = json.Marshal(msg.Error)
		if err != nil {
			return domain.Message{}, err
		}
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Message{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := pgdb.New(tx)

	lastSeq, err := qtx.GetSessionLastMessageSeqForUpdate(ctx, pgdb.GetSessionLastMessageSeqForUpdateParams{
		ID:      string(msg.SessionID),
		OwnerID: string(msg.OwnerID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Message{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Message{}, err
	}

	now := nowUTC()
	msg.Seq = lastSeq + 1
	msg.CreatedAt = now
	msg.UpdatedAt = now

	if err := qtx.InsertMessage(ctx, pgdb.InsertMessageParams{
		ID:            string(msg.ID),
		SessionID:     string(msg.SessionID),
		OwnerID:       string(msg.OwnerID),
		TurnID:        string(msg.TurnID),
		Seq:           msg.Seq,
		Role:          string(msg.Role),
		Status:        string(msg.Status),
		PartsJson:     partsJSON,
		UpstreamModel: msg.UpstreamModel,
		ErrorJson:     errJSON,
		MetadataJson:  []byte(metaJSON),
		CreatedAt:     pgTimestamp(now),
	}); err != nil {
		return domain.Message{}, err
	}
	if err := qtx.UpdateSessionLastMessageSeq(ctx, pgdb.UpdateSessionLastMessageSeqParams{
		LastMessageSeq: msg.Seq,
		UpdatedAt:      pgTimestamp(now),
		ID:             string(msg.SessionID),
		OwnerID:        string(msg.OwnerID),
	}); err != nil {
		return domain.Message{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Message{}, err
	}
	return msg, nil
}

func (s *pgStore) CreateAssistantMessage(ctx context.Context, msg domain.Message) (domain.Message, error) {
	msg.Role = domain.MessageRoleAssistant
	if msg.Status == "" {
		msg.Status = domain.MessageStatusStreaming
	}
	return s.AppendMessage(ctx, msg)
}

func (s *pgStore) CompleteAssistantMessage(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, messageID domain.MessageID, parts []domain.ContentPart, upstreamModel string, metadata map[string]string) (domain.Message, error) {
	if parts == nil {
		parts = []domain.ContentPart{}
	}
	partsJSON, err := json.Marshal(parts)
	if err != nil {
		return domain.Message{}, err
	}
	metaJSON, err := marshalStringMap(metadata)
	if err != nil {
		return domain.Message{}, err
	}
	now := nowUTC()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Message{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := pgdb.New(tx)

	n, err := qtx.CompleteAssistantMessage(ctx, pgdb.CompleteAssistantMessageParams{
		Status:        string(domain.MessageStatusComplete),
		PartsJson:     partsJSON,
		UpstreamModel: upstreamModel,
		MetadataJson:  []byte(metaJSON),
		UpdatedAt:     pgTimestamp(now),
		ID:            string(messageID),
		SessionID:     string(sessionID),
		OwnerID:       string(ownerID),
	})
	if err != nil {
		return domain.Message{}, err
	}
	if err := requireRowsCount(n); err != nil {
		return domain.Message{}, err
	}
	row, err := qtx.GetMessage(ctx, pgdb.GetMessageParams{
		ID:        string(messageID),
		SessionID: string(sessionID),
		OwnerID:   string(ownerID),
	})
	if err != nil {
		return domain.Message{}, err
	}
	msg, err := pgMessageToDomain(row)
	if err != nil {
		return domain.Message{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Message{}, err
	}
	return msg, nil
}

func (s *pgStore) FailAssistantMessage(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, messageID domain.MessageID, status domain.MessageStatus, partialParts []domain.ContentPart, errDetail domain.ErrorDetail) (domain.Message, error) {
	if status == "" {
		status = domain.MessageStatusError
	}
	if status != domain.MessageStatusError && status != domain.MessageStatusCanceled {
		return domain.Message{}, fmt.Errorf("%w: invalid terminal failure status %q", domain.ErrInvalidInput, status)
	}
	errBytes, err := json.Marshal(errDetail)
	if err != nil {
		return domain.Message{}, err
	}
	now := nowUTC()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Message{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := pgdb.New(tx)

	var n int64
	if partialParts != nil {
		partsJSON, err := json.Marshal(partialParts)
		if err != nil {
			return domain.Message{}, err
		}
		n, err = qtx.FailAssistantMessageWithParts(ctx, pgdb.FailAssistantMessageWithPartsParams{
			Status:    string(status),
			PartsJson: partsJSON,
			ErrorJson: errBytes,
			UpdatedAt: pgTimestamp(now),
			ID:        string(messageID),
			SessionID: string(sessionID),
			OwnerID:   string(ownerID),
		})
		if err != nil {
			return domain.Message{}, err
		}
	} else {
		n, err = qtx.FailAssistantMessageKeepParts(ctx, pgdb.FailAssistantMessageKeepPartsParams{
			Status:    string(status),
			ErrorJson: errBytes,
			UpdatedAt: pgTimestamp(now),
			ID:        string(messageID),
			SessionID: string(sessionID),
			OwnerID:   string(ownerID),
		})
		if err != nil {
			return domain.Message{}, err
		}
	}
	if err := requireRowsCount(n); err != nil {
		return domain.Message{}, err
	}
	row, err := qtx.GetMessage(ctx, pgdb.GetMessageParams{
		ID:        string(messageID),
		SessionID: string(sessionID),
		OwnerID:   string(ownerID),
	})
	if err != nil {
		return domain.Message{}, err
	}
	msg, err := pgMessageToDomain(row)
	if err != nil {
		return domain.Message{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Message{}, err
	}
	return msg, nil
}

func (s *pgStore) ListMessages(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, afterSeq int64, limit int) ([]domain.Message, error) {
	if limit <= 0 {
		limit = 500
	}
	if err := ensurePGSessionOwned(ctx, s.q, ownerID, sessionID); err != nil {
		return nil, err
	}
	rows, err := s.q.ListMessagesAfterSeq(ctx, pgdb.ListMessagesAfterSeqParams{
		SessionID: string(sessionID),
		OwnerID:   string(ownerID),
		Seq:       afterSeq,
		Limit:     int32(limit),
	})
	if err != nil {
		return nil, err
	}
	out := make([]domain.Message, 0, len(rows))
	for _, r := range rows {
		m, err := pgMessageToDomain(r)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

func (s *pgStore) SaveCompactionCheckpoint(ctx context.Context, cp domain.CompactionCheckpoint) (domain.CompactionCheckpoint, error) {
	if cp.OwnerID == "" || cp.SessionID == "" || cp.CoveredThroughSeq < 0 {
		return domain.CompactionCheckpoint{}, fmt.Errorf("%w: ownerID, sessionID, and non-negative coveredThroughSeq required", domain.ErrInvalidInput)
	}
	if cp.ID == "" {
		cp.ID = uuid.NewString()
	}
	now := nowUTC()
	cp.CreatedAt = now

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.CompactionCheckpoint{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := pgdb.New(tx)

	n, err := qtx.UpdateSessionActiveCheckpointSeq(ctx, pgdb.UpdateSessionActiveCheckpointSeqParams{
		CheckpointSeq: cp.CoveredThroughSeq,
		UpdatedAt:     pgTimestamp(now),
		ID:            string(cp.SessionID),
		OwnerID:       string(cp.OwnerID),
	})
	if err != nil {
		return domain.CompactionCheckpoint{}, err
	}
	if err := requireRowsCount(n); err != nil {
		return domain.CompactionCheckpoint{}, err
	}
	if err := qtx.InsertCompactionCheckpoint(ctx, pgdb.InsertCompactionCheckpointParams{
		ID:                cp.ID,
		SessionID:         string(cp.SessionID),
		OwnerID:           string(cp.OwnerID),
		CoveredThroughSeq: cp.CoveredThroughSeq,
		SummaryMarkdown:   cp.SummaryMarkdown,
		ActiveFactsJson:   cp.ActiveFactsJSON,
		CreatedAt:         pgTimestamp(now),
	}); err != nil {
		return domain.CompactionCheckpoint{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.CompactionCheckpoint{}, err
	}
	return cp, nil
}

func (s *pgStore) GetLatestCompactionCheckpoint(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) (domain.CompactionCheckpoint, error) {
	row, err := s.q.GetLatestCompactionCheckpoint(ctx, pgdb.GetLatestCompactionCheckpointParams{
		SessionID: string(sessionID),
		OwnerID:   string(ownerID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.CompactionCheckpoint{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.CompactionCheckpoint{}, err
	}
	return domain.CompactionCheckpoint{
		ID:                row.ID,
		SessionID:         domain.SessionID(row.SessionID),
		OwnerID:           domain.OwnerID(row.OwnerID),
		CoveredThroughSeq: row.CoveredThroughSeq,
		SummaryMarkdown:   row.SummaryMarkdown,
		ActiveFactsJSON:   row.ActiveFactsJson,
		CreatedAt:         row.CreatedAt.Time.UTC(),
	}, nil
}

func (s *pgStore) AppendBusinessEvent(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, eventType string, payloadJSON []byte) (domain.BusinessEvent, error) {
	if ownerID == "" || sessionID == "" || strings.TrimSpace(eventType) == "" {
		return domain.BusinessEvent{}, fmt.Errorf("%w: ownerID, sessionID, and eventType are required", domain.ErrInvalidInput)
	}
	if len(payloadJSON) == 0 {
		payloadJSON = []byte("{}")
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.BusinessEvent{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := pgdb.New(tx)

	highWater, err := qtx.GetSessionHighWaterForUpdate(ctx, pgdb.GetSessionHighWaterForUpdateParams{
		ID:      string(sessionID),
		OwnerID: string(ownerID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.BusinessEvent{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.BusinessEvent{}, err
	}

	now := nowUTC()
	cursor := highWater + 1
	if err := qtx.InsertBusinessEvent(ctx, pgdb.InsertBusinessEventParams{
		SessionID:   string(sessionID),
		Cursor:      cursor,
		OwnerID:     string(ownerID),
		EventType:   eventType,
		PayloadJson: payloadJSON,
		CreatedAt:   pgTimestamp(now),
	}); err != nil {
		return domain.BusinessEvent{}, err
	}
	if err := qtx.UpdateSessionHighWater(ctx, pgdb.UpdateSessionHighWaterParams{
		HighWater: cursor,
		UpdatedAt: pgTimestamp(now),
		ID:        string(sessionID),
		OwnerID:   string(ownerID),
	}); err != nil {
		return domain.BusinessEvent{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.BusinessEvent{}, err
	}
	return domain.BusinessEvent{
		Cursor:      cursor,
		SessionID:   sessionID,
		OwnerID:     ownerID,
		EventType:   eventType,
		PayloadJSON: append([]byte(nil), payloadJSON...),
		CreatedAt:   now,
	}, nil
}

func (s *pgStore) ListBusinessEventsAfter(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, afterCursor int64, limit int) ([]domain.BusinessEvent, error) {
	if limit <= 0 {
		limit = 500
	}
	minRetained, err := s.q.GetSessionMinRetainedCursor(ctx, pgdb.GetSessionMinRetainedCursorParams{
		ID:      string(sessionID),
		OwnerID: string(ownerID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if afterCursor > 0 && afterCursor < minRetained {
		return nil, domain.ErrCursorExpired
	}
	rows, err := s.q.ListBusinessEventsAfter(ctx, pgdb.ListBusinessEventsAfterParams{
		SessionID: string(sessionID),
		OwnerID:   string(ownerID),
		Cursor:    afterCursor,
		Limit:     int32(limit),
	})
	if err != nil {
		return nil, err
	}
	out := make([]domain.BusinessEvent, 0, len(rows))
	for _, r := range rows {
		out = append(out, pgBusinessEventToDomain(r))
	}
	return out, nil
}

func (s *pgStore) PruneBusinessEventsBefore(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, keepFromCursor int64) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := pgdb.New(tx)

	n, err := qtx.UpdateSessionMinRetainedCursor(ctx, pgdb.UpdateSessionMinRetainedCursorParams{
		KeepFromCursor: keepFromCursor,
		UpdatedAt:      pgTimestamp(nowUTC()),
		ID:             string(sessionID),
		OwnerID:        string(ownerID),
	})
	if err != nil {
		return err
	}
	if err := requireRowsCount(n); err != nil {
		return err
	}
	if err := qtx.DeleteBusinessEventsBefore(ctx, pgdb.DeleteBusinessEventsBeforeParams{
		SessionID: string(sessionID),
		OwnerID:   string(ownerID),
		Cursor:    keepFromCursor,
	}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *pgStore) ClaimSessionLease(ctx context.Context, sessionID domain.SessionID, holderID string, runID domain.RunID, ttl time.Duration, now time.Time) (domain.SessionLease, error) {
	if sessionID == "" || strings.TrimSpace(holderID) == "" || ttl <= 0 {
		return domain.SessionLease{}, fmt.Errorf("%w: sessionID, holderID, and positive ttl are required", domain.ErrInvalidInput)
	}
	nowVal := normTime(now)
	expVal := normTime(nowVal.Add(ttl))

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.SessionLease{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := pgdb.New(tx)

	if _, err := qtx.EnsureSessionExists(ctx, string(sessionID)); errors.Is(err, pgx.ErrNoRows) {
		return domain.SessionLease{}, domain.ErrNotFound
	} else if err != nil {
		return domain.SessionLease{}, err
	}

	row, err := qtx.ClaimSessionLease(ctx, pgdb.ClaimSessionLeaseParams{
		SessionID:   string(sessionID),
		HolderID:    holderID,
		RunID:       string(runID),
		ExpiresAt:   pgTimestamp(expVal),
		ExpiresAt_2: pgTimestamp(nowVal),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.SessionLease{}, domain.ErrLeaseHeld
	}
	if err != nil {
		return domain.SessionLease{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.SessionLease{}, err
	}
	return pgLeaseToDomain(row), nil
}

func (s *pgStore) RenewSessionLease(ctx context.Context, sessionID domain.SessionID, holderID string, epoch int64, ttl time.Duration, now time.Time) (domain.SessionLease, error) {
	if sessionID == "" || strings.TrimSpace(holderID) == "" || ttl <= 0 {
		return domain.SessionLease{}, fmt.Errorf("%w: sessionID, holderID, and positive ttl are required", domain.ErrInvalidInput)
	}
	nowVal := normTime(now)
	expVal := normTime(nowVal.Add(ttl))

	row, err := s.q.RenewSessionLease(ctx, pgdb.RenewSessionLeaseParams{
		ExpiresAt:   pgTimestamp(expVal),
		SessionID:   string(sessionID),
		HolderID:    holderID,
		Epoch:       epoch,
		ExpiresAt_2: pgTimestamp(nowVal),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.SessionLease{}, domain.ErrLeaseHeld
	}
	if err != nil {
		return domain.SessionLease{}, err
	}
	return pgLeaseToDomain(row), nil
}

func (s *pgStore) ReleaseSessionLease(ctx context.Context, sessionID domain.SessionID, holderID string, epoch int64) error {
	n, err := s.q.ReleaseSessionLease(ctx, pgdb.ReleaseSessionLeaseParams{
		SessionID: string(sessionID),
		HolderID:  holderID,
		Epoch:     epoch,
	})
	if err != nil {
		return err
	}
	if n == 0 {
		return domain.ErrLeaseHeld
	}
	return nil
}

func (s *pgStore) CreateRun(ctx context.Context, run domain.Run) (domain.Run, error) {
	if run.OwnerID == "" || run.SessionID == "" {
		return domain.Run{}, fmt.Errorf("%w: ownerID and sessionID are required", domain.ErrInvalidInput)
	}
	if run.ID == "" {
		run.ID = domain.RunID(uuid.NewString())
	}
	if run.State == "" {
		run.State = domain.RunQueued
	}
	if run.State != domain.RunQueued {
		return domain.Run{}, fmt.Errorf("%w: initial run state must be queued", domain.ErrInvalidTransition)
	}
	now := nowUTC()
	if !run.StartedAt.IsZero() {
		now = normTime(run.StartedAt)
	}
	run.StartedAt = now
	run.UpdatedAt = now
	run.CompletedAt = nil

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Run{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := pgdb.New(tx)

	if err := ensurePGSessionOwned(ctx, qtx, run.OwnerID, run.SessionID); err != nil {
		return domain.Run{}, err
	}
	if err := qtx.InsertRun(ctx, pgdb.InsertRunParams{
		ID:             string(run.ID),
		OwnerID:        string(run.OwnerID),
		SessionID:      string(run.SessionID),
		TriggerEventID: string(run.TriggerEventID),
		State:          string(run.State),
		StartedAt:      pgTimestamp(now),
	}); err != nil {
		if isPGUnique(err) {
			return domain.Run{}, domain.ErrConflict
		}
		return domain.Run{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Run{}, err
	}
	return run, nil
}

func (s *pgStore) TransitionRunState(ctx context.Context, ownerID domain.OwnerID, runID domain.RunID, to domain.RunState, errDetail *domain.ErrorDetail, now time.Time) (domain.Run, error) {
	nowVal := normTime(now)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Run{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := pgdb.New(tx)

	row, err := qtx.GetRunForUpdate(ctx, pgdb.GetRunForUpdateParams{
		ID:      string(runID),
		OwnerID: string(ownerID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Run{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Run{}, err
	}
	run, err := pgRunToDomain(row)
	if err != nil {
		return domain.Run{}, err
	}
	if !domain.CanTransitionRun(run.State, to) {
		return domain.Run{}, domain.ErrInvalidTransition
	}

	var errJSON []byte
	if errDetail != nil {
		errJSON, err = json.Marshal(errDetail)
		if err != nil {
			return domain.Run{}, err
		}
		cp := *errDetail
		run.Error = &cp
	} else {
		run.Error = nil
	}

	var compTS pgtype.Timestamptz
	if to.IsTerminal() {
		compTS = pgTimestamp(nowVal)
		cp := nowVal
		run.CompletedAt = &cp
	}

	if err := qtx.UpdateRunState(ctx, pgdb.UpdateRunStateParams{
		State:       string(to),
		ErrorJson:   errJSON,
		UpdatedAt:   pgTimestamp(nowVal),
		CompletedAt: compTS,
		ID:          string(runID),
		OwnerID:     string(ownerID),
	}); err != nil {
		return domain.Run{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Run{}, err
	}
	run.State = to
	run.UpdatedAt = nowVal
	return run, nil
}

func (s *pgStore) GetRun(ctx context.Context, ownerID domain.OwnerID, runID domain.RunID) (domain.Run, error) {
	row, err := s.q.GetRun(ctx, pgdb.GetRunParams{
		ID:      string(runID),
		OwnerID: string(ownerID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Run{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Run{}, err
	}
	return pgRunToDomain(row)
}

func (s *pgStore) EnqueueInboxEvent(ctx context.Context, evt domain.InboxEvent) (domain.InboxEvent, error) {
	if evt.OwnerID == "" || evt.SessionID == "" || strings.TrimSpace(evt.Kind) == "" {
		return domain.InboxEvent{}, fmt.Errorf("%w: ownerID, sessionID, and kind are required", domain.ErrInvalidInput)
	}
	if evt.ID == "" {
		evt.ID = domain.InboxEventID(uuid.NewString())
	}
	now := nowUTC()
	if evt.AvailableAt.IsZero() {
		evt.AvailableAt = now
	} else {
		evt.AvailableAt = normTime(evt.AvailableAt)
	}
	evt.CreatedAt = now
	evt.Status = domain.InboxPending
	if len(evt.PayloadJSON) == 0 {
		evt.PayloadJSON = []byte("{}")
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.InboxEvent{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := pgdb.New(tx)

	if err := ensurePGSessionOwned(ctx, qtx, evt.OwnerID, evt.SessionID); err != nil {
		return domain.InboxEvent{}, err
	}

	if evt.DedupKey != "" {
		n, err := qtx.InsertInboxEventDedup(ctx, pgdb.InsertInboxEventDedupParams{
			ID:          string(evt.ID),
			OwnerID:     string(evt.OwnerID),
			SessionID:   string(evt.SessionID),
			Kind:        evt.Kind,
			DedupKey:    evt.DedupKey,
			PayloadJson: evt.PayloadJSON,
			Status:      string(evt.Status),
			AvailableAt: pgTimestamp(evt.AvailableAt),
			CreatedAt:   pgTimestamp(evt.CreatedAt),
		})
		if err != nil {
			return domain.InboxEvent{}, err
		}
		if n == 0 {
			existingRow, err := qtx.GetInboxEventByDedupKey(ctx, pgdb.GetInboxEventByDedupKeyParams{
				SessionID: string(evt.SessionID),
				DedupKey:  evt.DedupKey,
			})
			if err != nil {
				return domain.InboxEvent{}, err
			}
			if err := tx.Commit(ctx); err != nil {
				return domain.InboxEvent{}, err
			}
			return pgInboxEventToDomain(existingRow), nil
		}
	} else {
		if err := qtx.InsertInboxEvent(ctx, pgdb.InsertInboxEventParams{
			ID:          string(evt.ID),
			OwnerID:     string(evt.OwnerID),
			SessionID:   string(evt.SessionID),
			Kind:        evt.Kind,
			DedupKey:    "",
			PayloadJson: evt.PayloadJSON,
			Status:      string(evt.Status),
			AvailableAt: pgTimestamp(evt.AvailableAt),
			CreatedAt:   pgTimestamp(evt.CreatedAt),
		}); err != nil {
			return domain.InboxEvent{}, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.InboxEvent{}, err
	}
	return evt, nil
}

func (s *pgStore) ClaimDueInboxEvents(ctx context.Context, workerID string, limit int, claimTTL time.Duration, now time.Time) ([]domain.InboxEvent, error) {
	if strings.TrimSpace(workerID) == "" || claimTTL <= 0 {
		return nil, fmt.Errorf("%w: workerID and positive claimTTL are required", domain.ErrInvalidInput)
	}
	if limit <= 0 {
		limit = 32
	}
	nowVal := normTime(now)
	expVal := normTime(nowVal.Add(claimTTL))

	rows, err := s.q.ClaimDueInboxEvents(ctx, pgdb.ClaimDueInboxEventsParams{
		AvailableAt:    pgTimestamp(nowVal),
		Limit:          int32(limit),
		ClaimedBy:      workerID,
		ClaimExpiresAt: pgTimestamp(expVal),
	})
	if err != nil {
		return nil, err
	}
	out := make([]domain.InboxEvent, 0, len(rows))
	for _, r := range rows {
		out = append(out, pgInboxEventToDomain(r))
	}
	slices.SortFunc(out, func(a, b domain.InboxEvent) int {
		if c := a.AvailableAt.Compare(b.AvailableAt); c != 0 {
			return c
		}
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out, nil
}

func (s *pgStore) ReleaseInboxEvent(ctx context.Context, eventID domain.InboxEventID, workerID string, availableAt time.Time) error {
	n, err := s.q.ReleaseInboxEvent(ctx, pgdb.ReleaseInboxEventParams{
		AvailableAt: pgTimestamp(normTime(availableAt)),
		ID:          string(eventID),
		WorkerID:    workerID,
	})
	if err != nil {
		return err
	}
	return requireRowsCount(n)
}

func (s *pgStore) CompleteInboxEvent(ctx context.Context, eventID domain.InboxEventID, workerID string) error {
	n, err := s.q.CompleteInboxEvent(ctx, pgdb.CompleteInboxEventParams{
		ID:       string(eventID),
		WorkerID: workerID,
	})
	if err != nil {
		return err
	}
	return requireRowsCount(n)
}

func (s *pgStore) UpsertTimer(ctx context.Context, timer domain.Timer) (domain.Timer, error) {
	if timer.OwnerID == "" || timer.SessionID == "" || strings.TrimSpace(timer.Name) == "" || timer.NextFireAt.IsZero() {
		return domain.Timer{}, fmt.Errorf("%w: ownerID, sessionID, name, and nextFireAt are required", domain.ErrInvalidInput)
	}
	if timer.ID == "" {
		timer.ID = domain.TimerID(uuid.NewString())
	}
	timer.NextFireAt = normTime(timer.NextFireAt)
	now := nowUTC()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Timer{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := pgdb.New(tx)

	if err := ensurePGSessionOwned(ctx, qtx, timer.OwnerID, timer.SessionID); err != nil {
		return domain.Timer{}, err
	}

	row, err := qtx.UpsertTimer(ctx, pgdb.UpsertTimerParams{
		ID:         string(timer.ID),
		OwnerID:    string(timer.OwnerID),
		SessionID:  string(timer.SessionID),
		Name:       timer.Name,
		CronExpr:   timer.CronExpr,
		NextFireAt: pgTimestamp(timer.NextFireAt),
		Prompt:     timer.Prompt,
		Enabled:    timer.Enabled,
		CreatedAt:  pgTimestamp(now),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Timer{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Timer{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Timer{}, err
	}
	if row.LastFiredAt.Valid {
		utc := row.LastFiredAt.Time.UTC()
		timer.LastFiredAt = &utc
	}
	timer.CreatedAt = row.CreatedAt.Time.UTC()
	timer.UpdatedAt = row.UpdatedAt.Time.UTC()
	return timer, nil
}

func (s *pgStore) GetTimer(ctx context.Context, ownerID domain.OwnerID, timerID domain.TimerID) (domain.Timer, error) {
	row, err := s.q.GetTimer(ctx, pgdb.GetTimerParams{
		ID:      string(timerID),
		OwnerID: string(ownerID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Timer{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Timer{}, err
	}
	return pgTimerToDomain(row), nil
}

func (s *pgStore) DeleteTimer(ctx context.Context, ownerID domain.OwnerID, timerID domain.TimerID) error {
	n, err := s.q.DeleteTimer(ctx, pgdb.DeleteTimerParams{
		ID:      string(timerID),
		OwnerID: string(ownerID),
	})
	if err != nil {
		return err
	}
	return requireRowsCount(n)
}

func (s *pgStore) ListTimers(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) ([]domain.Timer, error) {
	var (
		rows []pgdb.Timer
		err  error
	)
	if sessionID != "" {
		rows, err = s.q.ListTimersBySession(ctx, pgdb.ListTimersBySessionParams{
			OwnerID:   string(ownerID),
			SessionID: string(sessionID),
		})
	} else {
		rows, err = s.q.ListTimersByOwner(ctx, string(ownerID))
	}
	if err != nil {
		return nil, err
	}
	out := make([]domain.Timer, 0, len(rows))
	for _, r := range rows {
		out = append(out, pgTimerToDomain(r))
	}
	return out, nil
}

func (s *pgStore) ClaimDueTimers(ctx context.Context, workerID string, limit int, claimTTL time.Duration, now time.Time) ([]domain.Timer, error) {
	if strings.TrimSpace(workerID) == "" || claimTTL <= 0 {
		return nil, fmt.Errorf("%w: workerID and positive claimTTL are required", domain.ErrInvalidInput)
	}
	if limit <= 0 {
		limit = 32
	}
	nowVal := normTime(now)
	expVal := normTime(nowVal.Add(claimTTL))

	rows, err := s.q.ClaimDueTimers(ctx, pgdb.ClaimDueTimersParams{
		NextFireAt:     pgTimestamp(nowVal),
		Limit:          int32(limit),
		ClaimedBy:      workerID,
		ClaimExpiresAt: pgTimestamp(expVal),
	})
	if err != nil {
		return nil, err
	}
	out := make([]domain.Timer, 0, len(rows))
	for _, r := range rows {
		out = append(out, pgTimerToDomain(r))
	}
	slices.SortFunc(out, func(a, b domain.Timer) int {
		if c := a.NextFireAt.Compare(b.NextFireAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out, nil
}

func (s *pgStore) CompleteTimerFire(ctx context.Context, timerID domain.TimerID, workerID string, firedAt, nextFireAt time.Time, enabled bool) error {
	n, err := s.q.CompleteTimerFire(ctx, pgdb.CompleteTimerFireParams{
		LastFiredAt: pgTimestamp(normTime(firedAt)),
		NextFireAt:  pgTimestamp(normTime(nextFireAt)),
		Enabled:     enabled,
		ID:          string(timerID),
		WorkerID:    workerID,
	})
	if err != nil {
		return err
	}
	return requireRowsCount(n)
}

func (s *pgStore) RecoverOrphans(ctx context.Context, now time.Time) (OrphanRecoveryResult, error) {
	nowVal := normTime(now)
	nowTS := pgTimestamp(nowVal)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return OrphanRecoveryResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := pgdb.New(tx)

	if err := qtx.ClearExpiredSessionLeases(ctx, nowTS); err != nil {
		return OrphanRecoveryResult{}, err
	}

	errDetail := domain.ErrorDetail{
		Code:    "interrupted",
		Message: "interrupted by expired session lease",
	}
	errBytes, err := json.Marshal(errDetail)
	if err != nil {
		return OrphanRecoveryResult{}, err
	}

	msgRows, err := qtx.ListOrphanStreamingMessagesForUpdate(ctx, nowTS)
	if err != nil {
		return OrphanRecoveryResult{}, err
	}
	var out OrphanRecoveryResult
	for _, mr := range msgRows {
		m, err := pgMessageToDomain(mr)
		if err != nil {
			return OrphanRecoveryResult{}, err
		}
		if err := qtx.MarkMessageInterrupted(ctx, pgdb.MarkMessageInterruptedParams{
			Status:    string(domain.MessageStatusError),
			ErrorJson: errBytes,
			UpdatedAt: nowTS,
			ID:        string(m.ID),
			SessionID: string(m.SessionID),
			OwnerID:   string(m.OwnerID),
		}); err != nil {
			return OrphanRecoveryResult{}, err
		}
		m.Status = domain.MessageStatusError
		cpErr := errDetail
		m.Error = &cpErr
		m.UpdatedAt = nowVal

		highWater, err := qtx.GetSessionHighWaterForUpdate(ctx, pgdb.GetSessionHighWaterForUpdateParams{
			ID:      string(m.SessionID),
			OwnerID: string(m.OwnerID),
		})
		if err != nil {
			return OrphanRecoveryResult{}, err
		}
		cursor := highWater + 1
		payload, err := json.Marshal(m)
		if err != nil {
			return OrphanRecoveryResult{}, err
		}
		if err := qtx.InsertBusinessEvent(ctx, pgdb.InsertBusinessEventParams{
			SessionID:   string(m.SessionID),
			Cursor:      cursor,
			OwnerID:     string(m.OwnerID),
			EventType:   "message.error",
			PayloadJson: payload,
			CreatedAt:   nowTS,
		}); err != nil {
			return OrphanRecoveryResult{}, err
		}
		if err := qtx.UpdateSessionHighWater(ctx, pgdb.UpdateSessionHighWaterParams{
			HighWater: cursor,
			UpdatedAt: nowTS,
			ID:        string(m.SessionID),
			OwnerID:   string(m.OwnerID),
		}); err != nil {
			return OrphanRecoveryResult{}, err
		}
		out.Messages = append(out.Messages, RecoveredMessage{
			Message: m,
			Event: domain.BusinessEvent{
				Cursor:      cursor,
				SessionID:   m.SessionID,
				OwnerID:     m.OwnerID,
				EventType:   "message.error",
				PayloadJSON: payload,
				CreatedAt:   nowVal,
			},
		})
	}

	runRows, err := qtx.ListOrphanActiveRunsForUpdate(ctx, nowTS)
	if err != nil {
		return OrphanRecoveryResult{}, err
	}
	for _, rr := range runRows {
		r, err := pgRunToDomain(rr)
		if err != nil {
			return OrphanRecoveryResult{}, err
		}
		if err := qtx.MarkRunInterrupted(ctx, pgdb.MarkRunInterruptedParams{
			State:     string(domain.RunFailed),
			ErrorJson: errBytes,
			UpdatedAt: nowTS,
			ID:        string(r.ID),
			OwnerID:   string(r.OwnerID),
		}); err != nil {
			return OrphanRecoveryResult{}, err
		}
		r.State = domain.RunFailed
		cpErr := errDetail
		r.Error = &cpErr
		r.UpdatedAt = nowVal
		comp := nowVal
		r.CompletedAt = &comp
		out.Runs = append(out.Runs, r)
	}

	reclaimedInbox, err := qtx.ReclaimExpiredInboxEvents(ctx, nowTS)
	if err != nil {
		return OrphanRecoveryResult{}, err
	}
	out.ReclaimedInboxEvents = int(reclaimedInbox)

	reclaimedTimers, err := qtx.ReclaimExpiredTimers(ctx, nowTS)
	if err != nil {
		return OrphanRecoveryResult{}, err
	}
	out.ReclaimedTimers = int(reclaimedTimers)

	if err := tx.Commit(ctx); err != nil {
		return OrphanRecoveryResult{}, err
	}
	return out, nil
}

func (s *pgStore) CreateApproval(ctx context.Context, approval domain.Approval) (domain.Approval, error) {
	if approval.OwnerID == "" || approval.SessionID == "" || strings.TrimSpace(approval.ToolName) == "" {
		return domain.Approval{}, fmt.Errorf("%w: ownerID, sessionID, and toolName are required", domain.ErrInvalidInput)
	}
	if approval.ID == "" {
		approval.ID = domain.ApprovalID(uuid.NewString())
	}
	if approval.Status == "" {
		approval.Status = domain.ApprovalPending
	}
	if approval.Status != domain.ApprovalPending {
		return domain.Approval{}, fmt.Errorf("%w: new approval must start pending", domain.ErrInvalidTransition)
	}
	now := nowUTC()
	approval.CreatedAt = now
	approval.UpdatedAt = now
	approval.ReplacedBy = nil
	approval.DecidedBy = ""
	approval.DecidedAt = nil

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Approval{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := pgdb.New(tx)

	if err := ensurePGSessionOwned(ctx, qtx, approval.OwnerID, approval.SessionID); err != nil {
		return domain.Approval{}, err
	}
	if err := qtx.InsertApproval(ctx, pgdb.InsertApprovalParams{
		ID:             string(approval.ID),
		OwnerID:        string(approval.OwnerID),
		SessionID:      string(approval.SessionID),
		RunID:          string(approval.RunID),
		MessageID:      string(approval.MessageID),
		ToolCallID:     approval.ToolCallID,
		ToolName:       approval.ToolName,
		ActionSummary:  approval.ActionSummary,
		ArgumentsJson:  approval.ArgumentsJSON,
		ArgumentsHash:  approval.ArgumentsHash,
		RequesterActor: string(approval.RequesterActor),
		Status:         string(approval.Status),
		CreatedAt:      pgTimestamp(now),
	}); err != nil {
		return domain.Approval{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Approval{}, err
	}
	return approval, nil
}

func (s *pgStore) GetApproval(ctx context.Context, ownerID domain.OwnerID, approvalID domain.ApprovalID) (domain.Approval, error) {
	row, err := s.q.GetApproval(ctx, pgdb.GetApprovalParams{
		ID:      string(approvalID),
		OwnerID: string(ownerID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Approval{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Approval{}, err
	}
	return pgApprovalToDomain(row), nil
}

func (s *pgStore) ListApprovals(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) ([]domain.Approval, error) {
	var (
		rows []pgdb.Approval
		err  error
	)
	if sessionID != "" {
		rows, err = s.q.ListApprovalsBySession(ctx, pgdb.ListApprovalsBySessionParams{
			OwnerID:   string(ownerID),
			SessionID: string(sessionID),
		})
	} else {
		rows, err = s.q.ListApprovalsByOwner(ctx, string(ownerID))
	}
	if err != nil {
		return nil, err
	}
	out := make([]domain.Approval, 0, len(rows))
	for _, r := range rows {
		out = append(out, pgApprovalToDomain(r))
	}
	return out, nil
}

func (s *pgStore) DecideApproval(ctx context.Context, ownerID domain.OwnerID, approvalID domain.ApprovalID, status domain.ApprovalStatus, decidedBy domain.ActorID, now time.Time) (domain.Approval, error) {
	if status == domain.ApprovalInvalidated {
		return domain.Approval{}, domain.ErrInvalidTransition
	}
	nowVal := normTime(now)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Approval{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := pgdb.New(tx)

	row, err := qtx.GetApprovalForUpdate(ctx, pgdb.GetApprovalForUpdateParams{
		ID:      string(approvalID),
		OwnerID: string(ownerID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Approval{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Approval{}, err
	}
	cur := pgApprovalToDomain(row)
	if !domain.CanTransitionApproval(cur.Status, status) {
		return domain.Approval{}, domain.ErrInvalidTransition
	}
	if cur.Status == domain.ApprovalPending {
		cur.DecidedBy = decidedBy
		cp := nowVal
		cur.DecidedAt = &cp
	}

	var decidedTS pgtype.Timestamptz
	if cur.DecidedAt != nil {
		decidedTS = pgTimestamp(*cur.DecidedAt)
	}
	if err := qtx.UpdateApprovalDecision(ctx, pgdb.UpdateApprovalDecisionParams{
		Status:    string(status),
		DecidedBy: string(cur.DecidedBy),
		DecidedAt: decidedTS,
		UpdatedAt: pgTimestamp(nowVal),
		ID:        string(approvalID),
		OwnerID:   string(ownerID),
	}); err != nil {
		return domain.Approval{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Approval{}, err
	}
	cur.Status = status
	cur.UpdatedAt = nowVal
	return cur, nil
}

func (s *pgStore) InvalidateAndReplaceApproval(ctx context.Context, ownerID domain.OwnerID, oldApprovalID domain.ApprovalID, replacement domain.Approval, now time.Time) (domain.Approval, domain.Approval, error) {
	nowVal := normTime(now)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Approval{}, domain.Approval{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := pgdb.New(tx)

	row, err := qtx.GetApprovalForUpdate(ctx, pgdb.GetApprovalForUpdateParams{
		ID:      string(oldApprovalID),
		OwnerID: string(ownerID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Approval{}, domain.Approval{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Approval{}, domain.Approval{}, err
	}
	oldCard := pgApprovalToDomain(row)
	if !domain.CanTransitionApproval(oldCard.Status, domain.ApprovalInvalidated) {
		return domain.Approval{}, domain.Approval{}, domain.ErrInvalidTransition
	}

	if replacement.ID == "" {
		replacement.ID = domain.ApprovalID(uuid.NewString())
	}
	replacement.OwnerID = ownerID
	replacement.SessionID = oldCard.SessionID
	if replacement.RunID == "" {
		replacement.RunID = oldCard.RunID
	}
	if replacement.MessageID == "" {
		replacement.MessageID = oldCard.MessageID
	}
	if replacement.ToolName == "" {
		replacement.ToolName = oldCard.ToolName
	}
	if replacement.RequesterActor == "" {
		replacement.RequesterActor = oldCard.RequesterActor
	}
	replacement.Status = domain.ApprovalPending
	replacement.ReplacedBy = nil
	replacement.DecidedBy = ""
	replacement.DecidedAt = nil
	replacement.CreatedAt = nowVal
	replacement.UpdatedAt = nowVal

	if err := qtx.InsertApproval(ctx, pgdb.InsertApprovalParams{
		ID:             string(replacement.ID),
		OwnerID:        string(replacement.OwnerID),
		SessionID:      string(replacement.SessionID),
		RunID:          string(replacement.RunID),
		MessageID:      string(replacement.MessageID),
		ToolCallID:     replacement.ToolCallID,
		ToolName:       replacement.ToolName,
		ActionSummary:  replacement.ActionSummary,
		ArgumentsJson:  replacement.ArgumentsJSON,
		ArgumentsHash:  replacement.ArgumentsHash,
		RequesterActor: string(replacement.RequesterActor),
		Status:         string(replacement.Status),
		CreatedAt:      pgTimestamp(nowVal),
	}); err != nil {
		return domain.Approval{}, domain.Approval{}, err
	}
	if err := qtx.InvalidateApproval(ctx, pgdb.InvalidateApprovalParams{
		Status:     string(domain.ApprovalInvalidated),
		ReplacedBy: pgtype.Text{String: string(replacement.ID), Valid: true},
		UpdatedAt:  pgTimestamp(nowVal),
		ID:         string(oldApprovalID),
		OwnerID:    string(ownerID),
	}); err != nil {
		return domain.Approval{}, domain.Approval{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Approval{}, domain.Approval{}, err
	}
	replID := replacement.ID
	oldCard.Status = domain.ApprovalInvalidated
	oldCard.ReplacedBy = &replID
	oldCard.UpdatedAt = nowVal
	return oldCard, replacement, nil
}

func (s *pgStore) UpsertHandTask(ctx context.Context, task domain.HandTask) (domain.HandTask, error) {
	if task.OwnerID == "" || task.SessionID == "" || strings.TrimSpace(task.Driver) == "" {
		return domain.HandTask{}, fmt.Errorf("%w: ownerID, sessionID, and driver are required", domain.ErrInvalidInput)
	}
	if task.ID == "" {
		task.ID = domain.HandTaskID(uuid.NewString())
	}
	if task.Status == "" {
		task.Status = domain.HandTaskQueued
	}
	now := nowUTC()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.HandTask{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := pgdb.New(tx)

	if err := ensurePGSessionOwned(ctx, qtx, task.OwnerID, task.SessionID); err != nil {
		return domain.HandTask{}, err
	}
	row, err := qtx.UpsertHandTask(ctx, pgdb.UpsertHandTaskParams{
		ID:             string(task.ID),
		OwnerID:        string(task.OwnerID),
		SessionID:      string(task.SessionID),
		RunID:          string(task.RunID),
		Slot:           task.Slot,
		Driver:         task.Driver,
		ExternalTaskID: task.ExternalTaskID,
		LastCursor:     task.LastCursor,
		Status:         string(task.Status),
		Summary:        task.Summary,
		ResultJson:     task.ResultJSON,
		CreatedAt:      pgTimestamp(now),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.HandTask{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.HandTask{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.HandTask{}, err
	}
	task.CreatedAt = row.CreatedAt.Time.UTC()
	task.UpdatedAt = row.UpdatedAt.Time.UTC()
	return task, nil
}

func (s *pgStore) GetHandTask(ctx context.Context, ownerID domain.OwnerID, taskID domain.HandTaskID) (domain.HandTask, error) {
	row, err := s.q.GetHandTask(ctx, pgdb.GetHandTaskParams{
		ID:      string(taskID),
		OwnerID: string(ownerID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.HandTask{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.HandTask{}, err
	}
	return pgHandTaskToDomain(row), nil
}

func (s *pgStore) ListHandTasks(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) ([]domain.HandTask, error) {
	var (
		rows []pgdb.HandTask
		err  error
	)
	if sessionID != "" {
		rows, err = s.q.ListHandTasksBySession(ctx, pgdb.ListHandTasksBySessionParams{
			OwnerID:   string(ownerID),
			SessionID: string(sessionID),
		})
	} else {
		rows, err = s.q.ListHandTasksByOwner(ctx, string(ownerID))
	}
	if err != nil {
		return nil, err
	}
	out := make([]domain.HandTask, 0, len(rows))
	for _, r := range rows {
		out = append(out, pgHandTaskToDomain(r))
	}
	return out, nil
}

func pgTimestamp(t time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: normTime(t), Valid: true}
}

func isPGForeignKey(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

func isPGUnique(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func ensurePGAgentOwned(ctx context.Context, q *pgdb.Queries, ownerID domain.OwnerID, agentID domain.AgentID) error {
	if _, err := q.EnsureAgentOwned(ctx, pgdb.EnsureAgentOwnedParams{
		ID:      string(agentID),
		OwnerID: string(ownerID),
	}); errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrNotFound
	} else {
		return err
	}
}

func ensurePGSessionOwned(ctx context.Context, q *pgdb.Queries, ownerID domain.OwnerID, sessionID domain.SessionID) error {
	if _, err := q.EnsureSessionOwned(ctx, pgdb.EnsureSessionOwnedParams{
		ID:      string(sessionID),
		OwnerID: string(ownerID),
	}); errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrNotFound
	} else {
		return err
	}
}

func pgModelEndpointToDomain(r pgdb.ModelEndpoint) (domain.ModelEndpoint, error) {
	headers, err := unmarshalStringMap(string(r.StaticHeadersJson))
	if err != nil {
		return domain.ModelEndpoint{}, err
	}
	return domain.ModelEndpoint{
		ID:                domain.EndpointID(r.ID),
		OwnerID:           domain.OwnerID(r.OwnerID),
		Label:             r.Label,
		Dialect:           domain.DialectKind(r.Dialect),
		BaseURL:           r.BaseUrl,
		APIKeySecretID:    domain.SecretID(r.ApiKeySecretID),
		StaticHeaders:     headers,
		SessionHeaderName: r.SessionHeaderName,
		AllowPlainHTTP:    r.AllowPlainHttp,
		CreatedAt:         r.CreatedAt.Time.UTC(),
		UpdatedAt:         r.UpdatedAt.Time.UTC(),
	}, nil
}

func pgAgentToDomain(r pgdb.Agent) domain.Agent {
	return domain.Agent{
		ID:             domain.AgentID(r.ID),
		OwnerID:        domain.OwnerID(r.OwnerID),
		Name:           r.Name,
		Instructions:   r.Instructions,
		DefaultModelID: r.DefaultModelID,
		SandboxDriver:  r.SandboxDriver,
		CodingDriver:   r.CodingDriver,
		CreatedAt:      r.CreatedAt.Time.UTC(),
		UpdatedAt:      r.UpdatedAt.Time.UTC(),
	}
}

func pgSessionToDomain(r pgdb.Session) domain.Session {
	return domain.Session{
		ID:                  domain.SessionID(r.ID),
		OwnerID:             domain.OwnerID(r.OwnerID),
		AgentID:             domain.AgentID(r.AgentID),
		IsDefault:           r.IsDefault,
		Taints:              domain.ParseTaintSet(r.Taints),
		ActiveCheckpointSeq: r.ActiveCheckpointSeq,
		HighWater:           r.HighWater,
		CreatedAt:           r.CreatedAt.Time.UTC(),
		UpdatedAt:           r.UpdatedAt.Time.UTC(),
	}
}

func pgMessageToDomain(r pgdb.Message) (domain.Message, error) {
	var parts []domain.ContentPart
	if err := json.Unmarshal(r.PartsJson, &parts); err != nil {
		return domain.Message{}, err
	}
	var errDetail *domain.ErrorDetail
	if len(r.ErrorJson) > 0 && string(r.ErrorJson) != "null" {
		var ed domain.ErrorDetail
		if err := json.Unmarshal(r.ErrorJson, &ed); err != nil {
			return domain.Message{}, err
		}
		errDetail = &ed
	}
	meta, err := unmarshalStringMap(string(r.MetadataJson))
	if err != nil {
		return domain.Message{}, err
	}
	return domain.Message{
		ID:            domain.MessageID(r.ID),
		SessionID:     domain.SessionID(r.SessionID),
		OwnerID:       domain.OwnerID(r.OwnerID),
		TurnID:        domain.TurnID(r.TurnID),
		Seq:           r.Seq,
		Role:          domain.MessageRole(r.Role),
		Status:        domain.MessageStatus(r.Status),
		Parts:         parts,
		UpstreamModel: r.UpstreamModel,
		Error:         errDetail,
		Metadata:      meta,
		CreatedAt:     r.CreatedAt.Time.UTC(),
		UpdatedAt:     r.UpdatedAt.Time.UTC(),
	}, nil
}

func pgBusinessEventToDomain(r pgdb.BusinessEvent) domain.BusinessEvent {
	return domain.BusinessEvent{
		Cursor:      r.Cursor,
		SessionID:   domain.SessionID(r.SessionID),
		OwnerID:     domain.OwnerID(r.OwnerID),
		EventType:   r.EventType,
		PayloadJSON: append([]byte(nil), r.PayloadJson...),
		CreatedAt:   r.CreatedAt.Time.UTC(),
	}
}

func pgInboxEventToDomain(r pgdb.InboxEvent) domain.InboxEvent {
	out := domain.InboxEvent{
		ID:          domain.InboxEventID(r.ID),
		OwnerID:     domain.OwnerID(r.OwnerID),
		SessionID:   domain.SessionID(r.SessionID),
		Kind:        r.Kind,
		DedupKey:    r.DedupKey,
		PayloadJSON: append([]byte(nil), r.PayloadJson...),
		Status:      domain.InboxEventStatus(r.Status),
		AvailableAt: r.AvailableAt.Time.UTC(),
		ClaimedBy:   r.ClaimedBy,
		CreatedAt:   r.CreatedAt.Time.UTC(),
	}
	if r.ClaimExpiresAt.Valid {
		utc := r.ClaimExpiresAt.Time.UTC()
		out.ClaimExpiresAt = &utc
	}
	return out
}

func pgLeaseToDomain(r pgdb.SessionLease) domain.SessionLease {
	return domain.SessionLease{
		SessionID: domain.SessionID(r.SessionID),
		HolderID:  r.HolderID,
		RunID:     domain.RunID(r.RunID),
		ExpiresAt: r.ExpiresAt.Time.UTC(),
		Epoch:     r.Epoch,
	}
}

func pgRunToDomain(r pgdb.Run) (domain.Run, error) {
	out := domain.Run{
		ID:             domain.RunID(r.ID),
		OwnerID:        domain.OwnerID(r.OwnerID),
		SessionID:      domain.SessionID(r.SessionID),
		TriggerEventID: domain.InboxEventID(r.TriggerEventID),
		State:          domain.RunState(r.State),
		StartedAt:      r.StartedAt.Time.UTC(),
		UpdatedAt:      r.UpdatedAt.Time.UTC(),
	}
	if len(r.ErrorJson) > 0 && string(r.ErrorJson) != "null" {
		var ed domain.ErrorDetail
		if err := json.Unmarshal(r.ErrorJson, &ed); err != nil {
			return domain.Run{}, err
		}
		out.Error = &ed
	}
	if r.CompletedAt.Valid {
		utc := r.CompletedAt.Time.UTC()
		out.CompletedAt = &utc
	}
	return out, nil
}

func pgTimerToDomain(r pgdb.Timer) domain.Timer {
	out := domain.Timer{
		ID:         domain.TimerID(r.ID),
		OwnerID:    domain.OwnerID(r.OwnerID),
		SessionID:  domain.SessionID(r.SessionID),
		Name:       r.Name,
		CronExpr:   r.CronExpr,
		NextFireAt: r.NextFireAt.Time.UTC(),
		Prompt:     r.Prompt,
		Enabled:    r.Enabled,
		CreatedAt:  r.CreatedAt.Time.UTC(),
		UpdatedAt:  r.UpdatedAt.Time.UTC(),
	}
	if r.LastFiredAt.Valid {
		utc := r.LastFiredAt.Time.UTC()
		out.LastFiredAt = &utc
	}
	return out
}

func pgApprovalToDomain(r pgdb.Approval) domain.Approval {
	out := domain.Approval{
		ID:             domain.ApprovalID(r.ID),
		OwnerID:        domain.OwnerID(r.OwnerID),
		SessionID:      domain.SessionID(r.SessionID),
		RunID:          domain.RunID(r.RunID),
		MessageID:      domain.MessageID(r.MessageID),
		ToolCallID:     r.ToolCallID,
		ToolName:       r.ToolName,
		ActionSummary:  r.ActionSummary,
		ArgumentsJSON:  r.ArgumentsJson,
		ArgumentsHash:  r.ArgumentsHash,
		RequesterActor: domain.ActorID(r.RequesterActor),
		Status:         domain.ApprovalStatus(r.Status),
		DecidedBy:      domain.ActorID(r.DecidedBy),
		CreatedAt:      r.CreatedAt.Time.UTC(),
		UpdatedAt:      r.UpdatedAt.Time.UTC(),
	}
	if r.ReplacedBy.Valid && r.ReplacedBy.String != "" {
		id := domain.ApprovalID(r.ReplacedBy.String)
		out.ReplacedBy = &id
	}
	if r.DecidedAt.Valid {
		utc := r.DecidedAt.Time.UTC()
		out.DecidedAt = &utc
	}
	return out
}

func pgHandTaskToDomain(r pgdb.HandTask) domain.HandTask {
	return domain.HandTask{
		ID:             domain.HandTaskID(r.ID),
		OwnerID:        domain.OwnerID(r.OwnerID),
		SessionID:      domain.SessionID(r.SessionID),
		RunID:          domain.RunID(r.RunID),
		Slot:           r.Slot,
		Driver:         r.Driver,
		ExternalTaskID: r.ExternalTaskID,
		LastCursor:     r.LastCursor,
		Status:         domain.HandTaskStatus(r.Status),
		Summary:        r.Summary,
		ResultJSON:     r.ResultJson,
		CreatedAt:      r.CreatedAt.Time.UTC(),
		UpdatedAt:      r.UpdatedAt.Time.UTC(),
	}
}
