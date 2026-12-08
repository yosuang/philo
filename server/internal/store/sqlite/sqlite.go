package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"

	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/idempotency"
	"github.com/yosuang/philo/server/internal/store"
	"github.com/yosuang/philo/server/internal/vault"
)

type Store struct {
	writer     *sql.DB
	reader     *sql.DB
	sharedConn bool
	vault      *vault.Vault
}

var _ store.Store = (*Store)(nil)

func Open(dsn string, v *vault.Vault) (*Store, error) {
	if v == nil {
		return nil, fmt.Errorf("%w: vault is required", domain.ErrInvalidInput)
	}
	raw := strings.TrimSpace(dsn)
	if raw == "" {
		return nil, fmt.Errorf("%w: empty sqlite dsn", domain.ErrInvalidInput)
	}
	raw = strings.TrimPrefix(raw, "sqlite://")

	if raw == ":memory:" || strings.HasPrefix(raw, "file::memory:") || strings.Contains(raw, "mode=memory") {
		memDSN := "file::memory:?_busy_timeout=5000&_foreign_keys=1&_synchronous=NORMAL&_txlock=immediate&_dqs=0&_defensive=1"
		db, err := sql.Open("sqlite", memDSN)
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
		if err := db.Ping(); err != nil {
			_ = db.Close()
			return nil, err
		}
		return &Store{writer: db, reader: db, sharedConn: true, vault: v}, nil
	}

	dbPath, err := extractFilePath(raw)
	if err != nil {
		return nil, err
	}
	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(absPath), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(absPath, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	_ = f.Close()
	if err := os.Chmod(absPath, 0o600); err != nil {
		return nil, err
	}

	baseURL := url.URL{Scheme: "file", Path: filepath.ToSlash(absPath)}
	writerDSN := baseURL.String() + "?_busy_timeout=5000&_foreign_keys=1&_journal_mode=WAL&_synchronous=NORMAL&_txlock=immediate&_dqs=0&_defensive=1"
	writer, err := sql.Open("sqlite", writerDSN)
	if err != nil {
		return nil, err
	}
	writer.SetMaxOpenConns(1)
	writer.SetMaxIdleConns(1)
	if err := writer.Ping(); err != nil {
		_ = writer.Close()
		return nil, err
	}

	readerDSN := baseURL.String() + "?_busy_timeout=5000&_foreign_keys=1&_journal_mode=WAL&_synchronous=NORMAL&_query_only=1&_dqs=0&_defensive=1"
	reader, err := sql.Open("sqlite", readerDSN)
	if err != nil {
		_ = writer.Close()
		return nil, err
	}
	readConns := max(4, runtime.NumCPU())
	reader.SetMaxOpenConns(readConns)
	reader.SetMaxIdleConns(readConns)
	if err := reader.Ping(); err != nil {
		_ = reader.Close()
		_ = writer.Close()
		return nil, err
	}

	return &Store{writer: writer, reader: reader, vault: v}, nil
}

func extractFilePath(raw string) (string, error) {
	if strings.HasPrefix(raw, "file:") {
		parsed, err := url.Parse(raw)
		if err != nil {
			return "", err
		}
		p := parsed.Path
		if p == "" {
			p = parsed.Opaque
		}
		if p == "" {
			return "", fmt.Errorf("%w: invalid file URI", domain.ErrInvalidInput)
		}
		return filepath.FromSlash(p), nil
	}
	if idx := strings.IndexByte(raw, '?'); idx >= 0 {
		raw = raw[:idx]
	}
	if raw == "" {
		return "", fmt.Errorf("%w: invalid sqlite file path", domain.ErrInvalidInput)
	}
	return raw, nil
}

func (s *Store) Migrate(ctx context.Context) error {
	_, err := s.writer.ExecContext(ctx, schemaDDL)
	return err
}

func (s *Store) Ping(ctx context.Context) error {
	if err := s.writer.PingContext(ctx); err != nil {
		return err
	}
	if !s.sharedConn {
		return s.reader.PingContext(ctx)
	}
	return nil
}

func (s *Store) Close() error {
	var rErr error
	if !s.sharedConn && s.reader != nil {
		rErr = s.reader.Close()
	}
	var wErr error
	if s.writer != nil {
		wErr = s.writer.Close()
	}
	return errors.Join(rErr, wErr)
}

func (s *Store) PutSecret(ctx context.Context, ownerID domain.OwnerID, secretID domain.SecretID, plaintext []byte) error {
	nonce, ciphertext, err := s.vault.Seal(ownerID, secretID, plaintext)
	if err != nil {
		return err
	}
	now := toNanos(nowUTC())
	_, err = s.writer.ExecContext(ctx, `
		INSERT INTO secrets (owner_id, secret_id, nonce, ciphertext, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (owner_id, secret_id) DO UPDATE SET
			nonce = excluded.nonce,
			ciphertext = excluded.ciphertext,
			updated_at = excluded.updated_at
	`, string(ownerID), string(secretID), nonce, ciphertext, now, now)
	return err
}

func (s *Store) GetSecret(ctx context.Context, ownerID domain.OwnerID, secretID domain.SecretID) ([]byte, error) {
	var nonce, ciphertext []byte
	err := s.reader.QueryRowContext(ctx,
		`SELECT nonce, ciphertext FROM secrets WHERE owner_id = ? AND secret_id = ?`,
		string(ownerID), string(secretID),
	).Scan(&nonce, &ciphertext)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.vault.Open(ownerID, secretID, nonce, ciphertext)
}

func (s *Store) DeleteSecret(ctx context.Context, ownerID domain.OwnerID, secretID domain.SecretID) error {
	res, err := s.writer.ExecContext(ctx,
		`DELETE FROM secrets WHERE owner_id = ? AND secret_id = ?`,
		string(ownerID), string(secretID),
	)
	if err != nil {
		return err
	}
	return requireRowsAffected(res)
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
	var createdNs, updatedNs int64
	err = s.writer.QueryRowContext(ctx, `
		INSERT INTO model_endpoints (
			owner_id, id, label, dialect, base_url, api_key_secret_id,
			static_headers_json, session_header_name, allow_plain_http, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (owner_id, id) DO UPDATE SET
			label = excluded.label,
			dialect = excluded.dialect,
			base_url = excluded.base_url,
			api_key_secret_id = excluded.api_key_secret_id,
			static_headers_json = excluded.static_headers_json,
			session_header_name = excluded.session_header_name,
			allow_plain_http = excluded.allow_plain_http,
			updated_at = excluded.updated_at
		RETURNING created_at, updated_at
	`,
		string(ep.OwnerID), string(ep.ID), ep.Label, string(ep.Dialect), ep.BaseURL,
		string(ep.APIKeySecretID), headersJSON, ep.SessionHeaderName, boolToInt(ep.AllowPlainHTTP),
		toNanos(now), toNanos(now),
	).Scan(&createdNs, &updatedNs)
	if err != nil {
		return domain.ModelEndpoint{}, err
	}
	ep.CreatedAt = fromNanos(createdNs)
	ep.UpdatedAt = fromNanos(updatedNs)
	return ep, nil
}

func (s *Store) GetModelEndpoint(ctx context.Context, ownerID domain.OwnerID, endpointID domain.EndpointID) (domain.ModelEndpoint, error) {
	row := s.reader.QueryRowContext(ctx, `
		SELECT owner_id, id, label, dialect, base_url, api_key_secret_id,
		       static_headers_json, session_header_name, allow_plain_http, created_at, updated_at
		FROM model_endpoints
		WHERE owner_id = ? AND id = ?
	`, string(ownerID), string(endpointID))
	return scanModelEndpoint(row)
}

func (s *Store) ListModelEndpoints(ctx context.Context, ownerID domain.OwnerID) ([]domain.ModelEndpoint, error) {
	rows, err := s.reader.QueryContext(ctx, `
		SELECT owner_id, id, label, dialect, base_url, api_key_secret_id,
		       static_headers_json, session_header_name, allow_plain_http, created_at, updated_at
		FROM model_endpoints
		WHERE owner_id = ?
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
	res, err := s.writer.ExecContext(ctx,
		`DELETE FROM model_endpoints WHERE owner_id = ? AND id = ?`,
		string(ownerID), string(endpointID),
	)
	if err != nil {
		return err
	}
	return requireRowsAffected(res)
}

func (s *Store) SetRoleBinding(ctx context.Context, binding domain.RoleBinding) (domain.RoleBinding, error) {
	if binding.OwnerID == "" || binding.Role == "" || binding.EndpointID == "" || binding.ModelID == "" {
		return domain.RoleBinding{}, fmt.Errorf("%w: ownerID, role, endpointID, and modelID are required", domain.ErrInvalidInput)
	}
	now := nowUTC()
	_, err := s.writer.ExecContext(ctx, `
		INSERT INTO role_bindings (owner_id, role, endpoint_id, model_id, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (owner_id, role) DO UPDATE SET
			endpoint_id = excluded.endpoint_id,
			model_id = excluded.model_id,
			updated_at = excluded.updated_at
	`, string(binding.OwnerID), string(binding.Role), string(binding.EndpointID), binding.ModelID, toNanos(now))
	if err != nil {
		if isForeignKeyErr(err) {
			return domain.RoleBinding{}, domain.ErrNotFound
		}
		return domain.RoleBinding{}, err
	}
	binding.UpdatedAt = now
	return binding, nil
}

func (s *Store) GetRoleBindings(ctx context.Context, ownerID domain.OwnerID) ([]domain.RoleBinding, error) {
	rows, err := s.reader.QueryContext(ctx, `
		SELECT owner_id, role, endpoint_id, model_id, updated_at
		FROM role_bindings
		WHERE owner_id = ?
		ORDER BY role ASC
	`, string(ownerID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.RoleBinding
	for rows.Next() {
		var rb domain.RoleBinding
		var updatedNs int64
		if err := rows.Scan(&rb.OwnerID, &rb.Role, &rb.EndpointID, &rb.ModelID, &updatedNs); err != nil {
			return nil, err
		}
		rb.UpdatedAt = fromNanos(updatedNs)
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
	_, err := s.writer.ExecContext(ctx, `
		INSERT INTO agents (id, owner_id, name, instructions, default_model_id, sandbox_driver, coding_driver, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, string(agent.ID), string(agent.OwnerID), agent.Name, agent.Instructions,
		agent.DefaultModelID, agent.SandboxDriver, agent.CodingDriver, toNanos(now), toNanos(now))
	if err != nil {
		if isConstraintErr(err) {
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
	var createdNs int64
	err := s.writer.QueryRowContext(ctx, `
		UPDATE agents
		SET name = ?, instructions = ?, default_model_id = ?, sandbox_driver = ?, coding_driver = ?, updated_at = ?
		WHERE id = ? AND owner_id = ?
		RETURNING created_at
	`, agent.Name, agent.Instructions, agent.DefaultModelID, agent.SandboxDriver, agent.CodingDriver,
		toNanos(now), string(agent.ID), string(agent.OwnerID)).Scan(&createdNs)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Agent{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Agent{}, err
	}
	agent.CreatedAt = fromNanos(createdNs)
	agent.UpdatedAt = now
	return agent, nil
}

func (s *Store) GetAgent(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID) (domain.Agent, error) {
	row := s.reader.QueryRowContext(ctx, `
		SELECT id, owner_id, name, instructions, default_model_id, sandbox_driver, coding_driver, created_at, updated_at
		FROM agents
		WHERE id = ? AND owner_id = ?
	`, string(agentID), string(ownerID))
	return scanAgent(row)
}

func (s *Store) ListAgents(ctx context.Context, ownerID domain.OwnerID) ([]domain.Agent, error) {
	rows, err := s.reader.QueryContext(ctx, `
		SELECT id, owner_id, name, instructions, default_model_id, sandbox_driver, coding_driver, created_at, updated_at
		FROM agents
		WHERE owner_id = ?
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
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Session{}, err
	}
	defer tx.Rollback()

	if err := ensureAgentOwnedTx(ctx, tx, ownerID, agentID); err != nil {
		return domain.Session{}, err
	}
	now := toNanos(nowUTC())
	candidateID := uuid.NewString()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sessions (id, owner_id, agent_id, is_default, taints, active_checkpoint_seq, high_water, min_retained_cursor, last_message_seq, created_at, updated_at)
		VALUES (?, ?, ?, 1, '', 0, 0, 0, 0, ?, ?)
		ON CONFLICT (owner_id, agent_id) WHERE is_default = 1 DO NOTHING
	`, candidateID, string(ownerID), string(agentID), now, now); err != nil {
		return domain.Session{}, err
	}

	sess, err := scanSession(tx.QueryRowContext(ctx, `
		SELECT id, owner_id, agent_id, is_default, taints, active_checkpoint_seq, high_water, created_at, updated_at
		FROM sessions
		WHERE owner_id = ? AND agent_id = ? AND is_default = 1
	`, string(ownerID), string(agentID)))
	if err != nil {
		return domain.Session{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Session{}, err
	}
	return sess, nil
}

func (s *Store) CreateSession(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID) (domain.Session, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Session{}, err
	}
	defer tx.Rollback()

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
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO sessions (id, owner_id, agent_id, is_default, taints, active_checkpoint_seq, high_water, min_retained_cursor, last_message_seq, created_at, updated_at)
		VALUES (?, ?, ?, 0, '', 0, 0, 0, 0, ?, ?)
	`, string(sess.ID), string(ownerID), string(agentID), toNanos(now), toNanos(now)); err != nil {
		return domain.Session{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Session{}, err
	}
	return sess, nil
}

func (s *Store) GetSession(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) (domain.Session, error) {
	return scanSession(s.reader.QueryRowContext(ctx, `
		SELECT id, owner_id, agent_id, is_default, taints, active_checkpoint_seq, high_water, created_at, updated_at
		FROM sessions
		WHERE id = ? AND owner_id = ?
	`, string(sessionID), string(ownerID)))
}

func (s *Store) UpdateSessionTaints(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, flags ...domain.TaintFlag) (domain.Session, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Session{}, err
	}
	defer tx.Rollback()

	sess, err := scanSession(tx.QueryRowContext(ctx, `
		SELECT id, owner_id, agent_id, is_default, taints, active_checkpoint_seq, high_water, created_at, updated_at
		FROM sessions
		WHERE id = ? AND owner_id = ?
	`, string(sessionID), string(ownerID)))
	if err != nil {
		return domain.Session{}, err
	}
	next := sess.Taints.With(flags...)
	now := nowUTC()
	if _, err := tx.ExecContext(ctx,
		`UPDATE sessions SET taints = ?, updated_at = ? WHERE id = ? AND owner_id = ?`,
		next.String(), toNanos(now), string(sessionID), string(ownerID),
	); err != nil {
		return domain.Session{}, err
	}
	if err := tx.Commit(); err != nil {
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

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return store.AcceptMessageResult{}, err
	}
	defer tx.Rollback()

	var highWater, lastSeq int64
	err = tx.QueryRowContext(ctx,
		`SELECT high_water, last_message_seq FROM sessions WHERE id = ? AND owner_id = ?`,
		string(params.SessionID), string(params.OwnerID),
	).Scan(&highWater, &lastSeq)
	if errors.Is(err, sql.ErrNoRows) {
		return store.AcceptMessageResult{}, domain.ErrNotFound
	}
	if err != nil {
		return store.AcceptMessageResult{}, err
	}

	var storedHash, turnID, msgID, inboxID string
	var evtCursor int64
	err = tx.QueryRowContext(ctx, `
		SELECT payload_hash, turn_id, message_id, event_cursor, inbox_event_id
		FROM idempotency_keys
		WHERE owner_id = ? AND session_id = ? AND idempotency_key = ?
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
		_ = scanBusinessEventRow(tx.QueryRowContext(ctx, `
			SELECT cursor, session_id, owner_id, event_type, payload_json, created_at
			FROM business_events WHERE session_id = ? AND cursor = ?
		`, string(params.SessionID), evtCursor), &evt)
		var inboxEvt domain.InboxEvent
		_ = scanInboxEventRow(tx.QueryRowContext(ctx, `
			SELECT id, owner_id, session_id, kind, dedup_key, payload_json, status, available_at, claimed_by, claim_expires_at, created_at
			FROM inbox_events WHERE id = ?
		`, inboxID), &inboxEvt)
		if err := tx.Commit(); err != nil {
			return store.AcceptMessageResult{}, err
		}
		return store.AcceptMessageResult{
			TurnID:     domain.TurnID(turnID),
			Message:    msg,
			Event:      evt,
			InboxEvent: inboxEvt,
			Replayed:   true,
		}, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return store.AcceptMessageResult{}, err
	}

	now := nowUTC()
	nowNs := toNanos(now)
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

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO messages (id, session_id, owner_id, turn_id, seq, role, status, parts_json, upstream_model, error_json, metadata_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, '', NULL, ?, ?, ?)
	`, string(newMsg.ID), string(newMsg.SessionID), string(newMsg.OwnerID), string(newMsg.TurnID),
		newMsg.Seq, string(newMsg.Role), string(newMsg.Status), string(partsJSON), metaJSON, nowNs, nowNs); err != nil {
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
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO business_events (session_id, cursor, owner_id, event_type, payload_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
	`, string(params.SessionID), nextCursor, string(params.OwnerID), newEvt.EventType, evtPayload, nowNs); err != nil {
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
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO inbox_events (id, owner_id, session_id, kind, dedup_key, payload_json, status, available_at, claimed_by, claim_expires_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, '', NULL, ?)
	`, string(newInbox.ID), string(newInbox.OwnerID), string(newInbox.SessionID), newInbox.Kind,
		newInbox.DedupKey, newInbox.PayloadJSON, string(newInbox.Status), nowNs, nowNs); err != nil {
		return store.AcceptMessageResult{}, err
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO idempotency_keys (owner_id, session_id, idempotency_key, payload_hash, turn_id, message_id, event_cursor, inbox_event_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, string(params.OwnerID), string(params.SessionID), params.IdempotencyKey, payloadHash,
		string(newTurnID), string(newMsg.ID), nextCursor, string(newInbox.ID), nowNs); err != nil {
		return store.AcceptMessageResult{}, err
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE sessions SET high_water = ?, last_message_seq = ?, updated_at = ?
		WHERE id = ? AND owner_id = ?
	`, nextCursor, nextSeq, nowNs, string(params.SessionID), string(params.OwnerID)); err != nil {
		return store.AcceptMessageResult{}, err
	}

	if err := tx.Commit(); err != nil {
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
	var errJSON sql.NullString
	if msg.Error != nil {
		rawErr, mErr := json.Marshal(msg.Error)
		if mErr != nil {
			return domain.Message{}, mErr
		}
		errJSON = sql.NullString{String: string(rawErr), Valid: true}
	}

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Message{}, err
	}
	defer tx.Rollback()

	var lastSeq int64
	err = tx.QueryRowContext(ctx,
		`SELECT last_message_seq FROM sessions WHERE id = ? AND owner_id = ?`,
		string(msg.SessionID), string(msg.OwnerID),
	).Scan(&lastSeq)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Message{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Message{}, err
	}

	now := nowUTC()
	nowNs := toNanos(now)
	msg.Seq = lastSeq + 1
	msg.CreatedAt = now
	msg.UpdatedAt = now

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO messages (id, session_id, owner_id, turn_id, seq, role, status, parts_json, upstream_model, error_json, metadata_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, string(msg.ID), string(msg.SessionID), string(msg.OwnerID), string(msg.TurnID),
		msg.Seq, string(msg.Role), string(msg.Status), string(partsJSON), msg.UpstreamModel, errJSON, metaJSON, nowNs, nowNs); err != nil {
		return domain.Message{}, err
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE sessions SET last_message_seq = ?, updated_at = ? WHERE id = ? AND owner_id = ?`,
		msg.Seq, nowNs, string(msg.SessionID), string(msg.OwnerID),
	); err != nil {
		return domain.Message{}, err
	}
	if err := tx.Commit(); err != nil {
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
	now := toNanos(nowUTC())

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Message{}, err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `
		UPDATE messages
		SET status = ?, parts_json = ?, upstream_model = ?, error_json = NULL, metadata_json = ?, updated_at = ?
		WHERE id = ? AND session_id = ? AND owner_id = ?
	`, string(domain.MessageStatusComplete), string(partsJSON), upstreamModel, metaJSON, now,
		string(messageID), string(sessionID), string(ownerID))
	if err != nil {
		return domain.Message{}, err
	}
	if err := requireRowsAffected(res); err != nil {
		return domain.Message{}, err
	}
	msg, err := getMessageTx(ctx, tx, ownerID, sessionID, messageID)
	if err != nil {
		return domain.Message{}, err
	}
	if err := tx.Commit(); err != nil {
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
	now := toNanos(nowUTC())

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Message{}, err
	}
	defer tx.Rollback()

	var res sql.Result
	if partialParts != nil {
		partsJSON, err := json.Marshal(partialParts)
		if err != nil {
			return domain.Message{}, err
		}
		res, err = tx.ExecContext(ctx, `
			UPDATE messages
			SET status = ?, parts_json = ?, error_json = ?, updated_at = ?
			WHERE id = ? AND session_id = ? AND owner_id = ?
		`, string(status), string(partsJSON), string(errBytes), now, string(messageID), string(sessionID), string(ownerID))
		if err != nil {
			return domain.Message{}, err
		}
	} else {
		res, err = tx.ExecContext(ctx, `
			UPDATE messages
			SET status = ?, error_json = ?, updated_at = ?
			WHERE id = ? AND session_id = ? AND owner_id = ?
		`, string(status), string(errBytes), now, string(messageID), string(sessionID), string(ownerID))
		if err != nil {
			return domain.Message{}, err
		}
	}
	if err := requireRowsAffected(res); err != nil {
		return domain.Message{}, err
	}
	msg, err := getMessageTx(ctx, tx, ownerID, sessionID, messageID)
	if err != nil {
		return domain.Message{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Message{}, err
	}
	return msg, nil
}

func (s *Store) ListMessages(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, afterSeq int64, limit int) ([]domain.Message, error) {
	if limit <= 0 {
		limit = 500
	}
	var exists int
	if err := s.reader.QueryRowContext(ctx,
		`SELECT 1 FROM sessions WHERE id = ? AND owner_id = ?`,
		string(sessionID), string(ownerID),
	).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrNotFound
	} else if err != nil {
		return nil, err
	}

	rows, err := s.reader.QueryContext(ctx, `
		SELECT id, session_id, owner_id, turn_id, seq, role, status, parts_json, upstream_model, error_json, metadata_json, created_at, updated_at
		FROM messages
		WHERE session_id = ? AND owner_id = ? AND seq > ?
		ORDER BY seq ASC
		LIMIT ?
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

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.CompactionCheckpoint{}, err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `
		UPDATE sessions
		SET active_checkpoint_seq = MAX(active_checkpoint_seq, ?), updated_at = ?
		WHERE id = ? AND owner_id = ?
	`, cp.CoveredThroughSeq, toNanos(now), string(cp.SessionID), string(cp.OwnerID))
	if err != nil {
		return domain.CompactionCheckpoint{}, err
	}
	if err := requireRowsAffected(res); err != nil {
		return domain.CompactionCheckpoint{}, err
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO compaction_checkpoints (id, session_id, owner_id, covered_through_seq, summary_markdown, active_facts_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, cp.ID, string(cp.SessionID), string(cp.OwnerID), cp.CoveredThroughSeq, cp.SummaryMarkdown, cp.ActiveFactsJSON, toNanos(now)); err != nil {
		return domain.CompactionCheckpoint{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.CompactionCheckpoint{}, err
	}
	return cp, nil
}

func (s *Store) GetLatestCompactionCheckpoint(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) (domain.CompactionCheckpoint, error) {
	var cp domain.CompactionCheckpoint
	var createdNs int64
	err := s.reader.QueryRowContext(ctx, `
		SELECT id, session_id, owner_id, covered_through_seq, summary_markdown, active_facts_json, created_at
		FROM compaction_checkpoints
		WHERE session_id = ? AND owner_id = ?
		ORDER BY covered_through_seq DESC, created_at DESC
		LIMIT 1
	`, string(sessionID), string(ownerID)).Scan(
		&cp.ID, &cp.SessionID, &cp.OwnerID, &cp.CoveredThroughSeq, &cp.SummaryMarkdown, &cp.ActiveFactsJSON, &createdNs,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.CompactionCheckpoint{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.CompactionCheckpoint{}, err
	}
	cp.CreatedAt = fromNanos(createdNs)
	return cp, nil
}

func (s *Store) AppendBusinessEvent(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, eventType string, payloadJSON []byte) (domain.BusinessEvent, error) {
	if ownerID == "" || sessionID == "" || strings.TrimSpace(eventType) == "" {
		return domain.BusinessEvent{}, fmt.Errorf("%w: ownerID, sessionID, and eventType are required", domain.ErrInvalidInput)
	}
	if len(payloadJSON) == 0 {
		payloadJSON = []byte("{}")
	}

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.BusinessEvent{}, err
	}
	defer tx.Rollback()

	var highWater int64
	err = tx.QueryRowContext(ctx,
		`SELECT high_water FROM sessions WHERE id = ? AND owner_id = ?`,
		string(sessionID), string(ownerID),
	).Scan(&highWater)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.BusinessEvent{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.BusinessEvent{}, err
	}

	now := nowUTC()
	nowNs := toNanos(now)
	cursor := highWater + 1

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO business_events (session_id, cursor, owner_id, event_type, payload_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
	`, string(sessionID), cursor, string(ownerID), eventType, payloadJSON, nowNs); err != nil {
		return domain.BusinessEvent{}, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE sessions SET high_water = ?, updated_at = ? WHERE id = ? AND owner_id = ?`,
		cursor, nowNs, string(sessionID), string(ownerID),
	); err != nil {
		return domain.BusinessEvent{}, err
	}
	if err := tx.Commit(); err != nil {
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
	err := s.reader.QueryRowContext(ctx,
		`SELECT min_retained_cursor FROM sessions WHERE id = ? AND owner_id = ?`,
		string(sessionID), string(ownerID),
	).Scan(&minRetained)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if afterCursor > 0 && afterCursor < minRetained {
		return nil, domain.ErrCursorExpired
	}

	rows, err := s.reader.QueryContext(ctx, `
		SELECT cursor, session_id, owner_id, event_type, payload_json, created_at
		FROM business_events
		WHERE session_id = ? AND owner_id = ? AND cursor > ?
		ORDER BY cursor ASC
		LIMIT ?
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
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `
		UPDATE sessions
		SET min_retained_cursor = MAX(min_retained_cursor, ?), updated_at = ?
		WHERE id = ? AND owner_id = ?
	`, keepFromCursor, toNanos(nowUTC()), string(sessionID), string(ownerID))
	if err != nil {
		return err
	}
	if err := requireRowsAffected(res); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM business_events
		WHERE session_id = ? AND owner_id = ? AND cursor < ?
	`, string(sessionID), string(ownerID), keepFromCursor); err != nil {
		return err
	}
	return tx.Commit()
}
