package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/idempotency"
	"github.com/yosuang/philo/server/internal/store"
	"github.com/yosuang/philo/server/internal/vault"
)

type Store struct {
	pool  *pgxpool.Pool
	vault *vault.Vault
}

var _ store.Store = (*Store)(nil)

func Open(ctx context.Context, databaseURL string, v *vault.Vault) (*Store, error) {
	if v == nil {
		return nil, fmt.Errorf("%w: vault is required", domain.ErrInvalidInput)
	}
	if strings.TrimSpace(databaseURL) == "" {
		return nil, fmt.Errorf("%w: empty postgres databaseURL", domain.ErrInvalidInput)
	}
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, err
	}
	return &Store{pool: pool, vault: v}, nil
}

func NewFromPool(pool *pgxpool.Pool, v *vault.Vault) (*Store, error) {
	if pool == nil || v == nil {
		return nil, fmt.Errorf("%w: pool and vault are required", domain.ErrInvalidInput)
	}
	return &Store{pool: pool, vault: v}, nil
}

func (s *Store) Migrate(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, schemaDDL)
	return err
}

func (s *Store) Ping(ctx context.Context) error {
	return s.pool.Ping(ctx)
}

func (s *Store) Close() error {
	s.pool.Close()
	return nil
}

func (s *Store) PutSecret(ctx context.Context, ownerID domain.OwnerID, secretID domain.SecretID, plaintext []byte) error {
	nonce, ciphertext, err := s.vault.Seal(ownerID, secretID, plaintext)
	if err != nil {
		return err
	}
	now := nowUTC()
	_, err = s.pool.Exec(ctx, `
		INSERT INTO secrets (owner_id, secret_id, nonce, ciphertext, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $5)
		ON CONFLICT (owner_id, secret_id) DO UPDATE SET
			nonce = EXCLUDED.nonce,
			ciphertext = EXCLUDED.ciphertext,
			updated_at = EXCLUDED.updated_at
	`, string(ownerID), string(secretID), nonce, ciphertext, now)
	return err
}

func (s *Store) GetSecret(ctx context.Context, ownerID domain.OwnerID, secretID domain.SecretID) ([]byte, error) {
	var nonce, ciphertext []byte
	err := s.pool.QueryRow(ctx,
		`SELECT nonce, ciphertext FROM secrets WHERE owner_id = $1 AND secret_id = $2`,
		string(ownerID), string(secretID),
	).Scan(&nonce, &ciphertext)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.vault.Open(ownerID, secretID, nonce, ciphertext)
}

func (s *Store) DeleteSecret(ctx context.Context, ownerID domain.OwnerID, secretID domain.SecretID) error {
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM secrets WHERE owner_id = $1 AND secret_id = $2`,
		string(ownerID), string(secretID),
	)
	if err != nil {
		return err
	}
	return requireRows(tag)
}

func (s *Store) UpsertModelEndpoint(ctx context.Context, ep domain.ModelEndpoint) (domain.ModelEndpoint, error) {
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
	err = s.pool.QueryRow(ctx, `
		INSERT INTO model_endpoints (
			owner_id, id, label, dialect, base_url, api_key_secret_id,
			static_headers_json, session_header_name, allow_plain_http, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8, $9, $10, $10)
		ON CONFLICT (owner_id, id) DO UPDATE SET
			label = EXCLUDED.label,
			dialect = EXCLUDED.dialect,
			base_url = EXCLUDED.base_url,
			api_key_secret_id = EXCLUDED.api_key_secret_id,
			static_headers_json = EXCLUDED.static_headers_json,
			session_header_name = EXCLUDED.session_header_name,
			allow_plain_http = EXCLUDED.allow_plain_http,
			updated_at = EXCLUDED.updated_at
		RETURNING created_at, updated_at
	`,
		string(ep.OwnerID), string(ep.ID), ep.Label, string(ep.Dialect), ep.BaseURL,
		string(ep.APIKeySecretID), headersJSON, ep.SessionHeaderName, ep.AllowPlainHTTP, now,
	).Scan(&ep.CreatedAt, &ep.UpdatedAt)
	if err != nil {
		return domain.ModelEndpoint{}, err
	}
	ep.CreatedAt = ep.CreatedAt.UTC()
	ep.UpdatedAt = ep.UpdatedAt.UTC()
	return ep, nil
}

func (s *Store) GetModelEndpoint(ctx context.Context, ownerID domain.OwnerID, endpointID domain.EndpointID) (domain.ModelEndpoint, error) {
	return scanModelEndpoint(s.pool.QueryRow(ctx, `
		SELECT owner_id, id, label, dialect, base_url, api_key_secret_id,
		       static_headers_json::text, session_header_name, allow_plain_http, created_at, updated_at
		FROM model_endpoints
		WHERE owner_id = $1 AND id = $2
	`, string(ownerID), string(endpointID)))
}

func (s *Store) ListModelEndpoints(ctx context.Context, ownerID domain.OwnerID) ([]domain.ModelEndpoint, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT owner_id, id, label, dialect, base_url, api_key_secret_id,
		       static_headers_json::text, session_header_name, allow_plain_http, created_at, updated_at
		FROM model_endpoints
		WHERE owner_id = $1
		ORDER BY created_at ASC, id ASC
	`, string(ownerID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.ModelEndpoint
	for rows.Next() {
		ep, err := scanModelEndpoint(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ep)
	}
	return out, rows.Err()
}

func (s *Store) DeleteModelEndpoint(ctx context.Context, ownerID domain.OwnerID, endpointID domain.EndpointID) error {
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM model_endpoints WHERE owner_id = $1 AND id = $2`,
		string(ownerID), string(endpointID),
	)
	if err != nil {
		return err
	}
	return requireRows(tag)
}

func (s *Store) SetRoleBinding(ctx context.Context, binding domain.RoleBinding) (domain.RoleBinding, error) {
	if binding.OwnerID == "" || binding.Role == "" || binding.EndpointID == "" || binding.ModelID == "" {
		return domain.RoleBinding{}, fmt.Errorf("%w: ownerID, role, endpointID, and modelID are required", domain.ErrInvalidInput)
	}
	now := nowUTC()
	_, err := s.pool.Exec(ctx, `
		INSERT INTO role_bindings (owner_id, role, endpoint_id, model_id, updated_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (owner_id, role) DO UPDATE SET
			endpoint_id = EXCLUDED.endpoint_id,
			model_id = EXCLUDED.model_id,
			updated_at = EXCLUDED.updated_at
	`, string(binding.OwnerID), string(binding.Role), string(binding.EndpointID), binding.ModelID, now)
	if err != nil {
		if isPGForeignKey(err) {
			return domain.RoleBinding{}, domain.ErrNotFound
		}
		return domain.RoleBinding{}, err
	}
	binding.UpdatedAt = now
	return binding, nil
}

func (s *Store) GetRoleBindings(ctx context.Context, ownerID domain.OwnerID) ([]domain.RoleBinding, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT owner_id, role, endpoint_id, model_id, updated_at
		FROM role_bindings
		WHERE owner_id = $1
		ORDER BY role ASC
	`, string(ownerID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.RoleBinding
	for rows.Next() {
		var rb domain.RoleBinding
		if err := rows.Scan(&rb.OwnerID, &rb.Role, &rb.EndpointID, &rb.ModelID, &rb.UpdatedAt); err != nil {
			return nil, err
		}
		rb.UpdatedAt = rb.UpdatedAt.UTC()
		out = append(out, rb)
	}
	return out, rows.Err()
}

func (s *Store) CreateAgent(ctx context.Context, agent domain.Agent) (domain.Agent, error) {
	if agent.OwnerID == "" || strings.TrimSpace(agent.Name) == "" {
		return domain.Agent{}, fmt.Errorf("%w: ownerID and name are required", domain.ErrInvalidInput)
	}
	if agent.ID == "" {
		agent.ID = domain.AgentID(uuid.NewString())
	}
	now := nowUTC()
	agent.CreatedAt = now
	agent.UpdatedAt = now
	_, err := s.pool.Exec(ctx, `
		INSERT INTO agents (id, owner_id, name, instructions, default_model_id, sandbox_driver, coding_driver, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8)
	`, string(agent.ID), string(agent.OwnerID), agent.Name, agent.Instructions,
		agent.DefaultModelID, agent.SandboxDriver, agent.CodingDriver, now)
	if err != nil {
		if isPGUnique(err) {
			return domain.Agent{}, domain.ErrConflict
		}
		return domain.Agent{}, err
	}
	return agent, nil
}

func (s *Store) UpdateAgent(ctx context.Context, agent domain.Agent) (domain.Agent, error) {
	if agent.ID == "" || agent.OwnerID == "" || strings.TrimSpace(agent.Name) == "" {
		return domain.Agent{}, fmt.Errorf("%w: id, ownerID, and name are required", domain.ErrInvalidInput)
	}
	now := nowUTC()
	err := s.pool.QueryRow(ctx, `
		UPDATE agents
		SET name = $1, instructions = $2, default_model_id = $3, sandbox_driver = $4, coding_driver = $5, updated_at = $6
		WHERE id = $7 AND owner_id = $8
		RETURNING created_at
	`, agent.Name, agent.Instructions, agent.DefaultModelID, agent.SandboxDriver, agent.CodingDriver,
		now, string(agent.ID), string(agent.OwnerID)).Scan(&agent.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Agent{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Agent{}, err
	}
	agent.CreatedAt = agent.CreatedAt.UTC()
	agent.UpdatedAt = now
	return agent, nil
}

func (s *Store) GetAgent(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID) (domain.Agent, error) {
	return scanAgent(s.pool.QueryRow(ctx, `
		SELECT id, owner_id, name, instructions, default_model_id, sandbox_driver, coding_driver, created_at, updated_at
		FROM agents
		WHERE id = $1 AND owner_id = $2
	`, string(agentID), string(ownerID)))
}

func (s *Store) ListAgents(ctx context.Context, ownerID domain.OwnerID) ([]domain.Agent, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, owner_id, name, instructions, default_model_id, sandbox_driver, coding_driver, created_at, updated_at
		FROM agents
		WHERE owner_id = $1
		ORDER BY created_at ASC, id ASC
	`, string(ownerID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Agent
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) OpenDefaultSession(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID) (domain.Session, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Session{}, err
	}
	defer tx.Rollback(ctx)

	if err := ensureAgentOwnedTx(ctx, tx, ownerID, agentID); err != nil {
		return domain.Session{}, err
	}
	now := nowUTC()
	candidateID := uuid.NewString()
	if _, err := tx.Exec(ctx, `
		INSERT INTO sessions (id, owner_id, agent_id, is_default, taints, active_checkpoint_seq, high_water, min_retained_cursor, last_message_seq, created_at, updated_at)
		VALUES ($1, $2, $3, TRUE, '', 0, 0, 0, 0, $4, $4)
		ON CONFLICT (owner_id, agent_id) WHERE is_default = TRUE DO NOTHING
	`, candidateID, string(ownerID), string(agentID), now); err != nil {
		return domain.Session{}, err
	}
	sess, err := scanSession(tx.QueryRow(ctx, `
		SELECT id, owner_id, agent_id, is_default, taints, active_checkpoint_seq, high_water, created_at, updated_at
		FROM sessions
		WHERE owner_id = $1 AND agent_id = $2 AND is_default = TRUE
	`, string(ownerID), string(agentID)))
	if err != nil {
		return domain.Session{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Session{}, err
	}
	return sess, nil
}

func (s *Store) CreateSession(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID) (domain.Session, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Session{}, err
	}
	defer tx.Rollback(ctx)

	if err := ensureAgentOwnedTx(ctx, tx, ownerID, agentID); err != nil {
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
	if _, err := tx.Exec(ctx, `
		INSERT INTO sessions (id, owner_id, agent_id, is_default, taints, active_checkpoint_seq, high_water, min_retained_cursor, last_message_seq, created_at, updated_at)
		VALUES ($1, $2, $3, FALSE, '', 0, 0, 0, 0, $4, $4)
	`, string(sess.ID), string(ownerID), string(agentID), now); err != nil {
		return domain.Session{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Session{}, err
	}
	return sess, nil
}

func (s *Store) GetSession(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) (domain.Session, error) {
	return scanSession(s.pool.QueryRow(ctx, `
		SELECT id, owner_id, agent_id, is_default, taints, active_checkpoint_seq, high_water, created_at, updated_at
		FROM sessions
		WHERE id = $1 AND owner_id = $2
	`, string(sessionID), string(ownerID)))
}

func (s *Store) UpdateSessionTaints(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, flags ...domain.TaintFlag) (domain.Session, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Session{}, err
	}
	defer tx.Rollback(ctx)

	sess, err := scanSession(tx.QueryRow(ctx, `
		SELECT id, owner_id, agent_id, is_default, taints, active_checkpoint_seq, high_water, created_at, updated_at
		FROM sessions
		WHERE id = $1 AND owner_id = $2
		FOR UPDATE
	`, string(sessionID), string(ownerID)))
	if err != nil {
		return domain.Session{}, err
	}
	next := sess.Taints.With(flags...)
	now := nowUTC()
	if _, err := tx.Exec(ctx,
		`UPDATE sessions SET taints = $1, updated_at = $2 WHERE id = $3 AND owner_id = $4`,
		next.String(), now, string(sessionID), string(ownerID),
	); err != nil {
		return domain.Session{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Session{}, err
	}
	sess.Taints = next
	sess.UpdatedAt = now
	return sess, nil
}

func (s *Store) AcceptUserMessage(ctx context.Context, params store.AcceptMessageParams) (store.AcceptMessageResult, error) {
	if params.OwnerID == "" || params.SessionID == "" || strings.TrimSpace(params.IdempotencyKey) == "" || len(params.Parts) == 0 {
		return store.AcceptMessageResult{}, fmt.Errorf("%w: ownerID, sessionID, idempotencyKey, and parts are required", domain.ErrInvalidInput)
	}
	payloadHash := params.PayloadHash
	if payloadHash == "" {
		partsRaw, err := json.Marshal(params.Parts)
		if err != nil {
			return store.AcceptMessageResult{}, err
		}
		var generic any
		if err := json.Unmarshal(partsRaw, &generic); err != nil {
			return store.AcceptMessageResult{}, err
		}
		payloadHash, err = idempotency.Hash(generic)
		if err != nil {
			return store.AcceptMessageResult{}, err
		}
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return store.AcceptMessageResult{}, err
	}
	defer tx.Rollback(ctx)

	var highWater, lastSeq int64
	err = tx.QueryRow(ctx,
		`SELECT high_water, last_message_seq FROM sessions WHERE id = $1 AND owner_id = $2 FOR UPDATE`,
		string(params.SessionID), string(params.OwnerID),
	).Scan(&highWater, &lastSeq)
	if errors.Is(err, pgx.ErrNoRows) {
		return store.AcceptMessageResult{}, domain.ErrNotFound
	}
	if err != nil {
		return store.AcceptMessageResult{}, err
	}

	var storedHash, turnID, msgID, inboxID string
	var evtCursor int64
	err = tx.QueryRow(ctx, `
		SELECT payload_hash, turn_id, message_id, event_cursor, inbox_event_id
		FROM idempotency_keys
		WHERE owner_id = $1 AND session_id = $2 AND idempotency_key = $3
	`, string(params.OwnerID), string(params.SessionID), params.IdempotencyKey).Scan(
		&storedHash, &turnID, &msgID, &evtCursor, &inboxID,
	)
	if err == nil {
		if storedHash != payloadHash {
			return store.AcceptMessageResult{}, domain.ErrIdempotencyConflict
		}
		msg, err := getMessageTx(ctx, tx, params.OwnerID, params.SessionID, domain.MessageID(msgID))
		if err != nil {
			return store.AcceptMessageResult{}, err
		}
		var evt domain.BusinessEvent
		_ = scanBusinessEventRow(tx.QueryRow(ctx, `
			SELECT cursor, session_id, owner_id, event_type, payload_json, created_at
			FROM business_events WHERE session_id = $1 AND cursor = $2
		`, string(params.SessionID), evtCursor), &evt)
		var inboxEvt domain.InboxEvent
		_ = scanInboxEventRow(tx.QueryRow(ctx, `
			SELECT id, owner_id, session_id, kind, dedup_key, payload_json, status, available_at, claimed_by, claim_expires_at, created_at
			FROM inbox_events WHERE id = $1
		`, inboxID), &inboxEvt)
		if err := tx.Commit(ctx); err != nil {
			return store.AcceptMessageResult{}, err
		}
		return store.AcceptMessageResult{
			TurnID:     domain.TurnID(turnID),
			Message:    msg,
			Event:      evt,
			InboxEvent: inboxEvt,
			Replayed:   true,
		}, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return store.AcceptMessageResult{}, err
	}

	now := nowUTC()
	nextSeq := lastSeq + 1
	nextCursor := highWater + 1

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
		return store.AcceptMessageResult{}, err
	}
	metaJSON, err := marshalStringMap(newMsg.Metadata)
	if err != nil {
		return store.AcceptMessageResult{}, err
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO messages (id, session_id, owner_id, turn_id, seq, role, status, parts_json, upstream_model, error_json, metadata_json, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, '', NULL, $9::jsonb, $10, $10)
	`, string(newMsg.ID), string(newMsg.SessionID), string(newMsg.OwnerID), string(newMsg.TurnID),
		newMsg.Seq, string(newMsg.Role), string(newMsg.Status), string(partsJSON), metaJSON, now); err != nil {
		return store.AcceptMessageResult{}, err
	}

	evtPayload, err := json.Marshal(newMsg)
	if err != nil {
		return store.AcceptMessageResult{}, err
	}
	newEvt := domain.BusinessEvent{
		Cursor:      nextCursor,
		SessionID:   params.SessionID,
		OwnerID:     params.OwnerID,
		EventType:   "message.created",
		PayloadJSON: evtPayload,
		CreatedAt:   now,
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO business_events (session_id, cursor, owner_id, event_type, payload_json, created_at)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, string(params.SessionID), nextCursor, string(params.OwnerID), newEvt.EventType, evtPayload, now); err != nil {
		return store.AcceptMessageResult{}, err
	}

	inboxPayload, err := json.Marshal(map[string]string{
		"turnId":    string(newTurnID),
		"messageId": string(newMsg.ID),
	})
	if err != nil {
		return store.AcceptMessageResult{}, err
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
	if _, err := tx.Exec(ctx, `
		INSERT INTO inbox_events (id, owner_id, session_id, kind, dedup_key, payload_json, status, available_at, claimed_by, claim_expires_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, '', NULL, $8)
	`, string(newInbox.ID), string(newInbox.OwnerID), string(newInbox.SessionID), newInbox.Kind,
		newInbox.DedupKey, newInbox.PayloadJSON, string(newInbox.Status), now); err != nil {
		return store.AcceptMessageResult{}, err
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO idempotency_keys (owner_id, session_id, idempotency_key, payload_hash, turn_id, message_id, event_cursor, inbox_event_id, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`, string(params.OwnerID), string(params.SessionID), params.IdempotencyKey, payloadHash,
		string(newTurnID), string(newMsg.ID), nextCursor, string(newInbox.ID), now); err != nil {
		return store.AcceptMessageResult{}, err
	}

	if _, err := tx.Exec(ctx, `
		UPDATE sessions SET high_water = $1, last_message_seq = $2, updated_at = $3
		WHERE id = $4 AND owner_id = $5
	`, nextCursor, nextSeq, now, string(params.SessionID), string(params.OwnerID)); err != nil {
		return store.AcceptMessageResult{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return store.AcceptMessageResult{}, err
	}
	return store.AcceptMessageResult{
		TurnID:     newTurnID,
		Message:    newMsg,
		Event:      newEvt,
		InboxEvent: newInbox,
		Replayed:   false,
	}, nil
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

func (s *Store) AppendMessage(ctx context.Context, msg domain.Message) (domain.Message, error) {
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
	var errJSON *string
	if msg.Error != nil {
		rawErr, mErr := json.Marshal(msg.Error)
		if mErr != nil {
			return domain.Message{}, mErr
		}
		str := string(rawErr)
		errJSON = &str
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Message{}, err
	}
	defer tx.Rollback(ctx)

	var lastSeq int64
	err = tx.QueryRow(ctx,
		`SELECT last_message_seq FROM sessions WHERE id = $1 AND owner_id = $2 FOR UPDATE`,
		string(msg.SessionID), string(msg.OwnerID),
	).Scan(&lastSeq)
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

	if _, err := tx.Exec(ctx, `
		INSERT INTO messages (id, session_id, owner_id, turn_id, seq, role, status, parts_json, upstream_model, error_json, metadata_json, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9, $10::jsonb, $11::jsonb, $12, $12)
	`, string(msg.ID), string(msg.SessionID), string(msg.OwnerID), string(msg.TurnID),
		msg.Seq, string(msg.Role), string(msg.Status), string(partsJSON), msg.UpstreamModel, errJSON, metaJSON, now); err != nil {
		return domain.Message{}, err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE sessions SET last_message_seq = $1, updated_at = $2 WHERE id = $3 AND owner_id = $4`,
		msg.Seq, now, string(msg.SessionID), string(msg.OwnerID),
	); err != nil {
		return domain.Message{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Message{}, err
	}
	return msg, nil
}

func (s *Store) CreateAssistantMessage(ctx context.Context, msg domain.Message) (domain.Message, error) {
	msg.Role = domain.MessageRoleAssistant
	if msg.Status == "" {
		msg.Status = domain.MessageStatusStreaming
	}
	return s.AppendMessage(ctx, msg)
}

func (s *Store) CompleteAssistantMessage(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, messageID domain.MessageID, parts []domain.ContentPart, upstreamModel string, metadata map[string]string) (domain.Message, error) {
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
	defer tx.Rollback(ctx)

	tag, err := tx.Exec(ctx, `
		UPDATE messages
		SET status = $1, parts_json = $2::jsonb, upstream_model = $3, error_json = NULL, metadata_json = $4::jsonb, updated_at = $5
		WHERE id = $6 AND session_id = $7 AND owner_id = $8
	`, string(domain.MessageStatusComplete), string(partsJSON), upstreamModel, metaJSON, now,
		string(messageID), string(sessionID), string(ownerID))
	if err != nil {
		return domain.Message{}, err
	}
	if err := requireRows(tag); err != nil {
		return domain.Message{}, err
	}
	msg, err := getMessageTx(ctx, tx, ownerID, sessionID, messageID)
	if err != nil {
		return domain.Message{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Message{}, err
	}
	return msg, nil
}

func (s *Store) FailAssistantMessage(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, messageID domain.MessageID, status domain.MessageStatus, partialParts []domain.ContentPart, errDetail domain.ErrorDetail) (domain.Message, error) {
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
	defer tx.Rollback(ctx)

	var tag pgconn.CommandTag
	if partialParts != nil {
		partsJSON, err := json.Marshal(partialParts)
		if err != nil {
			return domain.Message{}, err
		}
		tag, err = tx.Exec(ctx, `
			UPDATE messages
			SET status = $1, parts_json = $2::jsonb, error_json = $3::jsonb, updated_at = $4
			WHERE id = $5 AND session_id = $6 AND owner_id = $7
		`, string(status), string(partsJSON), string(errBytes), now, string(messageID), string(sessionID), string(ownerID))
		if err != nil {
			return domain.Message{}, err
		}
	} else {
		tag, err = tx.Exec(ctx, `
			UPDATE messages
			SET status = $1, error_json = $2::jsonb, updated_at = $3
			WHERE id = $4 AND session_id = $5 AND owner_id = $6
		`, string(status), string(errBytes), now, string(messageID), string(sessionID), string(ownerID))
		if err != nil {
			return domain.Message{}, err
		}
	}
	if err := requireRows(tag); err != nil {
		return domain.Message{}, err
	}
	msg, err := getMessageTx(ctx, tx, ownerID, sessionID, messageID)
	if err != nil {
		return domain.Message{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Message{}, err
	}
	return msg, nil
}

func (s *Store) ListMessages(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, afterSeq int64, limit int) ([]domain.Message, error) {
	if limit <= 0 {
		limit = 500
	}
	var exists int
	if err := s.pool.QueryRow(ctx,
		`SELECT 1 FROM sessions WHERE id = $1 AND owner_id = $2`,
		string(sessionID), string(ownerID),
	).Scan(&exists); errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrNotFound
	} else if err != nil {
		return nil, err
	}

	rows, err := s.pool.Query(ctx, `
		SELECT id, session_id, owner_id, turn_id, seq, role, status, parts_json::text, upstream_model, error_json::text, metadata_json::text, created_at, updated_at
		FROM messages
		WHERE session_id = $1 AND owner_id = $2 AND seq > $3
		ORDER BY seq ASC
		LIMIT $4
	`, string(sessionID), string(ownerID), afterSeq, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) SaveCompactionCheckpoint(ctx context.Context, cp domain.CompactionCheckpoint) (domain.CompactionCheckpoint, error) {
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
	defer tx.Rollback(ctx)

	tag, err := tx.Exec(ctx, `
		UPDATE sessions
		SET active_checkpoint_seq = GREATEST(active_checkpoint_seq, $1), updated_at = $2
		WHERE id = $3 AND owner_id = $4
	`, cp.CoveredThroughSeq, now, string(cp.SessionID), string(cp.OwnerID))
	if err != nil {
		return domain.CompactionCheckpoint{}, err
	}
	if err := requireRows(tag); err != nil {
		return domain.CompactionCheckpoint{}, err
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO compaction_checkpoints (id, session_id, owner_id, covered_through_seq, summary_markdown, active_facts_json, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, cp.ID, string(cp.SessionID), string(cp.OwnerID), cp.CoveredThroughSeq, cp.SummaryMarkdown, cp.ActiveFactsJSON, now); err != nil {
		return domain.CompactionCheckpoint{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.CompactionCheckpoint{}, err
	}
	return cp, nil
}

func (s *Store) GetLatestCompactionCheckpoint(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) (domain.CompactionCheckpoint, error) {
	var cp domain.CompactionCheckpoint
	err := s.pool.QueryRow(ctx, `
		SELECT id, session_id, owner_id, covered_through_seq, summary_markdown, active_facts_json, created_at
		FROM compaction_checkpoints
		WHERE session_id = $1 AND owner_id = $2
		ORDER BY covered_through_seq DESC, created_at DESC
		LIMIT 1
	`, string(sessionID), string(ownerID)).Scan(
		&cp.ID, &cp.SessionID, &cp.OwnerID, &cp.CoveredThroughSeq, &cp.SummaryMarkdown, &cp.ActiveFactsJSON, &cp.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.CompactionCheckpoint{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.CompactionCheckpoint{}, err
	}
	cp.CreatedAt = cp.CreatedAt.UTC()
	return cp, nil
}

func (s *Store) AppendBusinessEvent(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, eventType string, payloadJSON []byte) (domain.BusinessEvent, error) {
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
	defer tx.Rollback(ctx)

	var highWater int64
	err = tx.QueryRow(ctx,
		`SELECT high_water FROM sessions WHERE id = $1 AND owner_id = $2 FOR UPDATE`,
		string(sessionID), string(ownerID),
	).Scan(&highWater)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.BusinessEvent{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.BusinessEvent{}, err
	}

	now := nowUTC()
	cursor := highWater + 1

	if _, err := tx.Exec(ctx, `
		INSERT INTO business_events (session_id, cursor, owner_id, event_type, payload_json, created_at)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, string(sessionID), cursor, string(ownerID), eventType, payloadJSON, now); err != nil {
		return domain.BusinessEvent{}, err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE sessions SET high_water = $1, updated_at = $2 WHERE id = $3 AND owner_id = $4`,
		cursor, now, string(sessionID), string(ownerID),
	); err != nil {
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

func (s *Store) ListBusinessEventsAfter(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, afterCursor int64, limit int) ([]domain.BusinessEvent, error) {
	if limit <= 0 {
		limit = 500
	}
	var minRetained int64
	err := s.pool.QueryRow(ctx,
		`SELECT min_retained_cursor FROM sessions WHERE id = $1 AND owner_id = $2`,
		string(sessionID), string(ownerID),
	).Scan(&minRetained)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if afterCursor > 0 && afterCursor < minRetained {
		return nil, domain.ErrCursorExpired
	}

	rows, err := s.pool.Query(ctx, `
		SELECT cursor, session_id, owner_id, event_type, payload_json, created_at
		FROM business_events
		WHERE session_id = $1 AND owner_id = $2 AND cursor > $3
		ORDER BY cursor ASC
		LIMIT $4
	`, string(sessionID), string(ownerID), afterCursor, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.BusinessEvent
	for rows.Next() {
		var evt domain.BusinessEvent
		if err := scanBusinessEventRow(rows, &evt); err != nil {
			return nil, err
		}
		out = append(out, evt)
	}
	return out, rows.Err()
}

func (s *Store) PruneBusinessEventsBefore(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, keepFromCursor int64) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	tag, err := tx.Exec(ctx, `
		UPDATE sessions
		SET min_retained_cursor = GREATEST(min_retained_cursor, $1), updated_at = $2
		WHERE id = $3 AND owner_id = $4
	`, keepFromCursor, nowUTC(), string(sessionID), string(ownerID))
	if err != nil {
		return err
	}
	if err := requireRows(tag); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM business_events
		WHERE session_id = $1 AND owner_id = $2 AND cursor < $3
	`, string(sessionID), string(ownerID), keepFromCursor); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
