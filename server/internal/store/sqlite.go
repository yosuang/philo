package store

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
	"time"

	"github.com/google/uuid"
	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"

	"github.com/yosuang/philo/server/internal/config"
	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/idempotency"
	"github.com/yosuang/philo/server/internal/store/sqlitedb"
)

type sqliteStore struct {
	writer     *sql.DB
	reader     *sql.DB
	sharedConn bool
	wq         *sqlitedb.Queries
	rq         *sqlitedb.Queries
}

var _ Store = (*sqliteStore)(nil)

func openSQLite(ctx context.Context, cfg config.DatabaseConfig) (Store, error) {
	raw := strings.TrimSpace(cfg.DSN)
	if raw == "" {
		return nil, fmt.Errorf("%w: empty sqlite dsn", domain.ErrInvalidInput)
	}
	raw = strings.TrimPrefix(raw, "sqlite://")

	var st *sqliteStore
	if raw == ":memory:" || strings.HasPrefix(raw, "file::memory:") || strings.Contains(raw, "mode=memory") {
		memDSN := "file::memory:?_busy_timeout=5000&_foreign_keys=1&_synchronous=NORMAL&_txlock=immediate&_dqs=0&_defensive=1"
		db, err := sql.Open("sqlite", memDSN)
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
		if err := db.PingContext(ctx); err != nil {
			_ = db.Close()
			return nil, err
		}
		q := sqlitedb.New(db)
		st = &sqliteStore{writer: db, reader: db, sharedConn: true, wq: q, rq: q}
	} else {
		dbPath, err := extractSQLiteFilePath(raw)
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
		if err := writer.PingContext(ctx); err != nil {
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
		if err := reader.PingContext(ctx); err != nil {
			_ = reader.Close()
			_ = writer.Close()
			return nil, err
		}
		st = &sqliteStore{
			writer: writer,
			reader: reader,
			wq:     sqlitedb.New(writer),
			rq:     sqlitedb.New(reader),
		}
	}

	if cfg.AutoMigrate {
		if err := st.Migrate(ctx); err != nil {
			_ = st.Close()
			return nil, err
		}
	}
	return st, nil
}

func extractSQLiteFilePath(raw string) (string, error) {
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

func (s *sqliteStore) Driver() string { return config.DriverSQLite }

func (s *sqliteStore) Migrate(ctx context.Context) error {
	return runMigrations(ctx, goose.DialectSQLite3, s.writer, "sqlite")
}

func (s *sqliteStore) Ping(ctx context.Context) error {
	if err := s.writer.PingContext(ctx); err != nil {
		return err
	}
	if !s.sharedConn {
		return s.reader.PingContext(ctx)
	}
	return nil
}

func (s *sqliteStore) Close() error {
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

func (s *sqliteStore) UpsertEncryptedSecret(ctx context.Context, sec EncryptedSecret) error {
	if sec.OwnerID == "" || sec.SecretID == "" {
		return fmt.Errorf("%w: ownerID and secretID are required", domain.ErrInvalidInput)
	}
	now := toNanos(nowUTC())
	return s.wq.UpsertEncryptedSecret(ctx, sqlitedb.UpsertEncryptedSecretParams{
		OwnerID:    string(sec.OwnerID),
		SecretID:   string(sec.SecretID),
		Nonce:      sec.Nonce,
		Ciphertext: sec.Ciphertext,
		CreatedAt:  now,
		UpdatedAt:  now,
	})
}

func (s *sqliteStore) GetEncryptedSecret(ctx context.Context, ownerID domain.OwnerID, secretID domain.SecretID) (EncryptedSecret, error) {
	row, err := s.rq.GetEncryptedSecret(ctx, sqlitedb.GetEncryptedSecretParams{
		OwnerID:  string(ownerID),
		SecretID: string(secretID),
	})
	if isNoRows(err) {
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
		CreatedAt:  fromNanos(row.CreatedAt),
		UpdatedAt:  fromNanos(row.UpdatedAt),
	}, nil
}

func (s *sqliteStore) DeleteSecret(ctx context.Context, ownerID domain.OwnerID, secretID domain.SecretID) error {
	n, err := s.wq.DeleteSecret(ctx, sqlitedb.DeleteSecretParams{
		OwnerID:  string(ownerID),
		SecretID: string(secretID),
	})
	if err != nil {
		return err
	}
	return requireRowsCount(n)
}

func (s *sqliteStore) UpsertModelEndpoint(ctx context.Context, ep domain.ModelEndpoint) (domain.ModelEndpoint, error) {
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
	now := toNanos(nowUTC())
	row, err := s.wq.UpsertModelEndpoint(ctx, sqlitedb.UpsertModelEndpointParams{
		OwnerID:           string(ep.OwnerID),
		ID:                string(ep.ID),
		Label:             ep.Label,
		Dialect:           string(ep.Dialect),
		BaseUrl:           ep.BaseURL,
		ApiKeySecretID:    string(ep.APIKeySecretID),
		StaticHeadersJson: headersJSON,
		SessionHeaderName: ep.SessionHeaderName,
		AllowPlainHttp:    boolToInt64(ep.AllowPlainHTTP),
		CreatedAt:         now,
		UpdatedAt:         now,
	})
	if err != nil {
		return domain.ModelEndpoint{}, err
	}
	ep.CreatedAt = fromNanos(row.CreatedAt)
	ep.UpdatedAt = fromNanos(row.UpdatedAt)
	return ep, nil
}

func (s *sqliteStore) GetModelEndpoint(ctx context.Context, ownerID domain.OwnerID, endpointID domain.EndpointID) (domain.ModelEndpoint, error) {
	row, err := s.rq.GetModelEndpoint(ctx, sqlitedb.GetModelEndpointParams{
		OwnerID: string(ownerID),
		ID:      string(endpointID),
	})
	if isNoRows(err) {
		return domain.ModelEndpoint{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.ModelEndpoint{}, err
	}
	return sqliteModelEndpointToDomain(row)
}

func (s *sqliteStore) ListModelEndpoints(ctx context.Context, ownerID domain.OwnerID) ([]domain.ModelEndpoint, error) {
	rows, err := s.rq.ListModelEndpoints(ctx, string(ownerID))
	if err != nil {
		return nil, err
	}
	out := make([]domain.ModelEndpoint, 0, len(rows))
	for _, r := range rows {
		ep, err := sqliteModelEndpointToDomain(r)
		if err != nil {
			return nil, err
		}
		out = append(out, ep)
	}
	return out, nil
}

func (s *sqliteStore) DeleteModelEndpoint(ctx context.Context, ownerID domain.OwnerID, endpointID domain.EndpointID) error {
	n, err := s.wq.DeleteModelEndpoint(ctx, sqlitedb.DeleteModelEndpointParams{
		OwnerID: string(ownerID),
		ID:      string(endpointID),
	})
	if err != nil {
		return err
	}
	return requireRowsCount(n)
}

func (s *sqliteStore) SetRoleBinding(ctx context.Context, binding domain.RoleBinding) (domain.RoleBinding, error) {
	if binding.OwnerID == "" || binding.Role == "" || binding.EndpointID == "" || binding.ModelID == "" {
		return domain.RoleBinding{}, fmt.Errorf("%w: ownerID, role, endpointID, and modelID are required", domain.ErrInvalidInput)
	}
	now := nowUTC()
	err := s.wq.UpsertRoleBinding(ctx, sqlitedb.UpsertRoleBindingParams{
		OwnerID:    string(binding.OwnerID),
		Role:       string(binding.Role),
		EndpointID: string(binding.EndpointID),
		ModelID:    binding.ModelID,
		UpdatedAt:  toNanos(now),
	})
	if err != nil {
		if isSQLiteForeignKey(err) {
			return domain.RoleBinding{}, domain.ErrNotFound
		}
		return domain.RoleBinding{}, err
	}
	binding.UpdatedAt = now
	return binding, nil
}

func (s *sqliteStore) GetRoleBindings(ctx context.Context, ownerID domain.OwnerID) ([]domain.RoleBinding, error) {
	rows, err := s.rq.ListRoleBindings(ctx, string(ownerID))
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
			UpdatedAt:  fromNanos(r.UpdatedAt),
		})
	}
	return out, nil
}

func (s *sqliteStore) CreateAgent(ctx context.Context, agent domain.Agent) (domain.Agent, error) {
	if agent.OwnerID == "" || strings.TrimSpace(agent.Name) == "" {
		return domain.Agent{}, fmt.Errorf("%w: ownerID and name are required", domain.ErrInvalidInput)
	}
	if agent.ID == "" {
		agent.ID = domain.AgentID(uuid.NewString())
	}
	now := nowUTC()
	nowNs := toNanos(now)
	agent.CreatedAt = now
	agent.UpdatedAt = now
	err := s.wq.CreateAgent(ctx, sqlitedb.CreateAgentParams{
		ID:             string(agent.ID),
		OwnerID:        string(agent.OwnerID),
		Name:           agent.Name,
		Instructions:   agent.Instructions,
		DefaultModelID: agent.DefaultModelID,
		SandboxDriver:  agent.SandboxDriver,
		CodingDriver:   agent.CodingDriver,
		CreatedAt:      nowNs,
		UpdatedAt:      nowNs,
	})
	if err != nil {
		if isSQLiteConstraint(err) {
			return domain.Agent{}, domain.ErrConflict
		}
		return domain.Agent{}, err
	}
	return agent, nil
}

func (s *sqliteStore) UpdateAgent(ctx context.Context, agent domain.Agent) (domain.Agent, error) {
	if agent.ID == "" || agent.OwnerID == "" || strings.TrimSpace(agent.Name) == "" {
		return domain.Agent{}, fmt.Errorf("%w: id, ownerID, and name are required", domain.ErrInvalidInput)
	}
	now := nowUTC()
	createdNs, err := s.wq.UpdateAgent(ctx, sqlitedb.UpdateAgentParams{
		Name:           agent.Name,
		Instructions:   agent.Instructions,
		DefaultModelID: agent.DefaultModelID,
		SandboxDriver:  agent.SandboxDriver,
		CodingDriver:   agent.CodingDriver,
		UpdatedAt:      toNanos(now),
		ID:             string(agent.ID),
		OwnerID:        string(agent.OwnerID),
	})
	if isNoRows(err) {
		return domain.Agent{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Agent{}, err
	}
	agent.CreatedAt = fromNanos(createdNs)
	agent.UpdatedAt = now
	return agent, nil
}

func (s *sqliteStore) GetAgent(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID) (domain.Agent, error) {
	row, err := s.rq.GetAgent(ctx, sqlitedb.GetAgentParams{
		ID:      string(agentID),
		OwnerID: string(ownerID),
	})
	if isNoRows(err) {
		return domain.Agent{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Agent{}, err
	}
	return sqliteAgentToDomain(row), nil
}

func (s *sqliteStore) ListAgents(ctx context.Context, ownerID domain.OwnerID) ([]domain.Agent, error) {
	rows, err := s.rq.ListAgents(ctx, string(ownerID))
	if err != nil {
		return nil, err
	}
	out := make([]domain.Agent, 0, len(rows))
	for _, r := range rows {
		out = append(out, sqliteAgentToDomain(r))
	}
	return out, nil
}

func (s *sqliteStore) OpenDefaultSession(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID) (domain.Session, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Session{}, err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.wq.WithTx(tx)

	if err := ensureSQLiteAgentOwned(ctx, qtx, ownerID, agentID); err != nil {
		return domain.Session{}, err
	}
	nowNs := toNanos(nowUTC())
	if err := qtx.InsertDefaultSessionIgnore(ctx, sqlitedb.InsertDefaultSessionIgnoreParams{
		ID:        uuid.NewString(),
		OwnerID:   string(ownerID),
		AgentID:   string(agentID),
		CreatedAt: nowNs,
		UpdatedAt: nowNs,
	}); err != nil {
		return domain.Session{}, err
	}
	row, err := qtx.GetDefaultSession(ctx, sqlitedb.GetDefaultSessionParams{
		OwnerID: string(ownerID),
		AgentID: string(agentID),
	})
	if isNoRows(err) {
		return domain.Session{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Session{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Session{}, err
	}
	return sqliteSessionToDomain(row), nil
}

func (s *sqliteStore) CreateSession(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID) (domain.Session, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Session{}, err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.wq.WithTx(tx)

	if err := ensureSQLiteAgentOwned(ctx, qtx, ownerID, agentID); err != nil {
		return domain.Session{}, err
	}
	now := nowUTC()
	nowNs := toNanos(now)
	sess := domain.Session{
		ID:        domain.SessionID(uuid.NewString()),
		OwnerID:   ownerID,
		AgentID:   agentID,
		IsDefault: false,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := qtx.CreateSession(ctx, sqlitedb.CreateSessionParams{
		ID:        string(sess.ID),
		OwnerID:   string(ownerID),
		AgentID:   string(agentID),
		CreatedAt: nowNs,
		UpdatedAt: nowNs,
	}); err != nil {
		return domain.Session{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Session{}, err
	}
	return sess, nil
}

func (s *sqliteStore) GetSession(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) (domain.Session, error) {
	row, err := s.rq.GetSession(ctx, sqlitedb.GetSessionParams{
		ID:      string(sessionID),
		OwnerID: string(ownerID),
	})
	if isNoRows(err) {
		return domain.Session{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Session{}, err
	}
	return sqliteSessionToDomain(row), nil
}

func (s *sqliteStore) UpdateSessionTaints(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, flags ...domain.TaintFlag) (domain.Session, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Session{}, err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.wq.WithTx(tx)

	row, err := qtx.GetSession(ctx, sqlitedb.GetSessionParams{
		ID:      string(sessionID),
		OwnerID: string(ownerID),
	})
	if isNoRows(err) {
		return domain.Session{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Session{}, err
	}
	sess := sqliteSessionToDomain(row)
	next := sess.Taints.With(flags...)
	now := nowUTC()
	if err := qtx.UpdateSessionTaints(ctx, sqlitedb.UpdateSessionTaintsParams{
		Taints:    next.String(),
		UpdatedAt: toNanos(now),
		ID:        string(sessionID),
		OwnerID:   string(ownerID),
	}); err != nil {
		return domain.Session{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Session{}, err
	}
	sess.Taints = next
	sess.UpdatedAt = now
	return sess, nil
}

func (s *sqliteStore) AcceptUserMessage(ctx context.Context, params AcceptMessageParams) (AcceptMessageResult, error) {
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

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return AcceptMessageResult{}, err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.wq.WithTx(tx)

	wm, err := qtx.GetSessionWatermarks(ctx, sqlitedb.GetSessionWatermarksParams{
		ID:      string(params.SessionID),
		OwnerID: string(params.OwnerID),
	})
	if isNoRows(err) {
		return AcceptMessageResult{}, domain.ErrNotFound
	}
	if err != nil {
		return AcceptMessageResult{}, err
	}

	ik, err := qtx.GetIdempotencyKey(ctx, sqlitedb.GetIdempotencyKeyParams{
		OwnerID:        string(params.OwnerID),
		SessionID:      string(params.SessionID),
		IdempotencyKey: params.IdempotencyKey,
	})
	if err == nil {
		if ik.PayloadHash != payloadHash {
			return AcceptMessageResult{}, domain.ErrIdempotencyConflict
		}
		msgRow, err := qtx.GetMessage(ctx, sqlitedb.GetMessageParams{
			ID:        ik.MessageID,
			SessionID: string(params.SessionID),
			OwnerID:   string(params.OwnerID),
		})
		if isNoRows(err) {
			return AcceptMessageResult{}, domain.ErrNotFound
		}
		if err != nil {
			return AcceptMessageResult{}, err
		}
		msg, err := sqliteMessageToDomain(msgRow)
		if err != nil {
			return AcceptMessageResult{}, err
		}
		var evt domain.BusinessEvent
		if evtRow, eErr := qtx.GetBusinessEvent(ctx, sqlitedb.GetBusinessEventParams{
			SessionID: string(params.SessionID),
			Cursor:    ik.EventCursor,
		}); eErr == nil {
			evt = sqliteBusinessEventToDomain(evtRow)
		}
		var inboxEvt domain.InboxEvent
		if ibRow, iErr := qtx.GetInboxEventByID(ctx, ik.InboxEventID); iErr == nil {
			inboxEvt = sqliteInboxEventToDomain(ibRow)
		}
		if err := tx.Commit(); err != nil {
			return AcceptMessageResult{}, err
		}
		return AcceptMessageResult{
			TurnID:     domain.TurnID(ik.TurnID),
			Message:    msg,
			Event:      evt,
			InboxEvent: inboxEvt,
			Replayed:   true,
		}, nil
	} else if !isNoRows(err) {
		return AcceptMessageResult{}, err
	}

	now := nowUTC()
	nowNs := toNanos(now)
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

	if err := qtx.InsertMessage(ctx, sqlitedb.InsertMessageParams{
		ID:            string(newMsg.ID),
		SessionID:     string(newMsg.SessionID),
		OwnerID:       string(newMsg.OwnerID),
		TurnID:        string(newMsg.TurnID),
		Seq:           newMsg.Seq,
		Role:          string(newMsg.Role),
		Status:        string(newMsg.Status),
		PartsJson:     string(partsJSON),
		UpstreamModel: "",
		ErrorJson:     sql.NullString{},
		MetadataJson:  metaJSON,
		CreatedAt:     nowNs,
		UpdatedAt:     nowNs,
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
	if err := qtx.InsertBusinessEvent(ctx, sqlitedb.InsertBusinessEventParams{
		SessionID:   string(params.SessionID),
		Cursor:      nextCursor,
		OwnerID:     string(params.OwnerID),
		EventType:   newEvt.EventType,
		PayloadJson: evtPayload,
		CreatedAt:   nowNs,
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
	if err := qtx.InsertInboxEvent(ctx, sqlitedb.InsertInboxEventParams{
		ID:          string(newInbox.ID),
		OwnerID:     string(newInbox.OwnerID),
		SessionID:   string(newInbox.SessionID),
		Kind:        newInbox.Kind,
		DedupKey:    newInbox.DedupKey,
		PayloadJson: newInbox.PayloadJSON,
		Status:      string(newInbox.Status),
		AvailableAt: nowNs,
		CreatedAt:   nowNs,
	}); err != nil {
		return AcceptMessageResult{}, err
	}

	if err := qtx.CreateIdempotencyKey(ctx, sqlitedb.CreateIdempotencyKeyParams{
		OwnerID:        string(params.OwnerID),
		SessionID:      string(params.SessionID),
		IdempotencyKey: params.IdempotencyKey,
		PayloadHash:    payloadHash,
		TurnID:         string(newTurnID),
		MessageID:      string(newMsg.ID),
		EventCursor:    nextCursor,
		InboxEventID:   string(newInbox.ID),
		CreatedAt:      nowNs,
	}); err != nil {
		return AcceptMessageResult{}, err
	}

	if err := qtx.UpdateSessionWatermarks(ctx, sqlitedb.UpdateSessionWatermarksParams{
		HighWater:      nextCursor,
		LastMessageSeq: nextSeq,
		UpdatedAt:      nowNs,
		ID:             string(params.SessionID),
		OwnerID:        string(params.OwnerID),
	}); err != nil {
		return AcceptMessageResult{}, err
	}

	if err := tx.Commit(); err != nil {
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

func (s *sqliteStore) AppendMessage(ctx context.Context, msg domain.Message) (domain.Message, error) {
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
	defer func() { _ = tx.Rollback() }()
	qtx := s.wq.WithTx(tx)

	lastSeq, err := qtx.GetSessionLastMessageSeq(ctx, sqlitedb.GetSessionLastMessageSeqParams{
		ID:      string(msg.SessionID),
		OwnerID: string(msg.OwnerID),
	})
	if isNoRows(err) {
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

	if err := qtx.InsertMessage(ctx, sqlitedb.InsertMessageParams{
		ID:            string(msg.ID),
		SessionID:     string(msg.SessionID),
		OwnerID:       string(msg.OwnerID),
		TurnID:        string(msg.TurnID),
		Seq:           msg.Seq,
		Role:          string(msg.Role),
		Status:        string(msg.Status),
		PartsJson:     string(partsJSON),
		UpstreamModel: msg.UpstreamModel,
		ErrorJson:     errJSON,
		MetadataJson:  metaJSON,
		CreatedAt:     nowNs,
		UpdatedAt:     nowNs,
	}); err != nil {
		return domain.Message{}, err
	}
	if err := qtx.UpdateSessionLastMessageSeq(ctx, sqlitedb.UpdateSessionLastMessageSeqParams{
		LastMessageSeq: msg.Seq,
		UpdatedAt:      nowNs,
		ID:             string(msg.SessionID),
		OwnerID:        string(msg.OwnerID),
	}); err != nil {
		return domain.Message{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Message{}, err
	}
	return msg, nil
}

func (s *sqliteStore) CreateAssistantMessage(ctx context.Context, msg domain.Message) (domain.Message, error) {
	msg.Role = domain.MessageRoleAssistant
	if msg.Status == "" {
		msg.Status = domain.MessageStatusStreaming
	}
	return s.AppendMessage(ctx, msg)
}

func (s *sqliteStore) CompleteAssistantMessage(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, messageID domain.MessageID, parts []domain.ContentPart, upstreamModel string, metadata map[string]string) (domain.Message, error) {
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
	nowNs := toNanos(nowUTC())

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Message{}, err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.wq.WithTx(tx)

	n, err := qtx.CompleteAssistantMessage(ctx, sqlitedb.CompleteAssistantMessageParams{
		Status:        string(domain.MessageStatusComplete),
		PartsJson:     string(partsJSON),
		UpstreamModel: upstreamModel,
		MetadataJson:  metaJSON,
		UpdatedAt:     nowNs,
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
	row, err := qtx.GetMessage(ctx, sqlitedb.GetMessageParams{
		ID:        string(messageID),
		SessionID: string(sessionID),
		OwnerID:   string(ownerID),
	})
	if err != nil {
		return domain.Message{}, err
	}
	msg, err := sqliteMessageToDomain(row)
	if err != nil {
		return domain.Message{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Message{}, err
	}
	return msg, nil
}

func (s *sqliteStore) FailAssistantMessage(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, messageID domain.MessageID, status domain.MessageStatus, partialParts []domain.ContentPart, errDetail domain.ErrorDetail) (domain.Message, error) {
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
	errStr := sql.NullString{String: string(errBytes), Valid: true}
	nowNs := toNanos(nowUTC())

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Message{}, err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.wq.WithTx(tx)

	var n int64
	if partialParts != nil {
		partsJSON, err := json.Marshal(partialParts)
		if err != nil {
			return domain.Message{}, err
		}
		n, err = qtx.FailAssistantMessageWithParts(ctx, sqlitedb.FailAssistantMessageWithPartsParams{
			Status:    string(status),
			PartsJson: string(partsJSON),
			ErrorJson: errStr,
			UpdatedAt: nowNs,
			ID:        string(messageID),
			SessionID: string(sessionID),
			OwnerID:   string(ownerID),
		})
		if err != nil {
			return domain.Message{}, err
		}
	} else {
		n, err = qtx.FailAssistantMessageKeepParts(ctx, sqlitedb.FailAssistantMessageKeepPartsParams{
			Status:    string(status),
			ErrorJson: errStr,
			UpdatedAt: nowNs,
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
	row, err := qtx.GetMessage(ctx, sqlitedb.GetMessageParams{
		ID:        string(messageID),
		SessionID: string(sessionID),
		OwnerID:   string(ownerID),
	})
	if err != nil {
		return domain.Message{}, err
	}
	msg, err := sqliteMessageToDomain(row)
	if err != nil {
		return domain.Message{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Message{}, err
	}
	return msg, nil
}

func (s *sqliteStore) ListMessages(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, afterSeq int64, limit int) ([]domain.Message, error) {
	if limit <= 0 {
		limit = 500
	}
	if err := ensureSQLiteSessionOwned(ctx, s.rq, ownerID, sessionID); err != nil {
		return nil, err
	}
	rows, err := s.rq.ListMessagesAfterSeq(ctx, sqlitedb.ListMessagesAfterSeqParams{
		SessionID: string(sessionID),
		OwnerID:   string(ownerID),
		Seq:       afterSeq,
		Limit:     int64(limit),
	})
	if err != nil {
		return nil, err
	}
	out := make([]domain.Message, 0, len(rows))
	for _, r := range rows {
		m, err := sqliteMessageToDomain(r)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

func (s *sqliteStore) SaveCompactionCheckpoint(ctx context.Context, cp domain.CompactionCheckpoint) (domain.CompactionCheckpoint, error) {
	if cp.OwnerID == "" || cp.SessionID == "" || cp.CoveredThroughSeq < 0 {
		return domain.CompactionCheckpoint{}, fmt.Errorf("%w: ownerID, sessionID, and non-negative coveredThroughSeq required", domain.ErrInvalidInput)
	}
	if cp.ID == "" {
		cp.ID = uuid.NewString()
	}
	now := nowUTC()
	nowNs := toNanos(now)
	cp.CreatedAt = now

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.CompactionCheckpoint{}, err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.wq.WithTx(tx)

	n, err := qtx.UpdateSessionActiveCheckpointSeq(ctx, sqlitedb.UpdateSessionActiveCheckpointSeqParams{
		CheckpointSeq: cp.CoveredThroughSeq,
		UpdatedAt:     nowNs,
		ID:            string(cp.SessionID),
		OwnerID:       string(cp.OwnerID),
	})
	if err != nil {
		return domain.CompactionCheckpoint{}, err
	}
	if err := requireRowsCount(n); err != nil {
		return domain.CompactionCheckpoint{}, err
	}
	if err := qtx.InsertCompactionCheckpoint(ctx, sqlitedb.InsertCompactionCheckpointParams{
		ID:                cp.ID,
		SessionID:         string(cp.SessionID),
		OwnerID:           string(cp.OwnerID),
		CoveredThroughSeq: cp.CoveredThroughSeq,
		SummaryMarkdown:   cp.SummaryMarkdown,
		ActiveFactsJson:   cp.ActiveFactsJSON,
		CreatedAt:         nowNs,
	}); err != nil {
		return domain.CompactionCheckpoint{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.CompactionCheckpoint{}, err
	}
	return cp, nil
}

func (s *sqliteStore) GetLatestCompactionCheckpoint(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) (domain.CompactionCheckpoint, error) {
	row, err := s.rq.GetLatestCompactionCheckpoint(ctx, sqlitedb.GetLatestCompactionCheckpointParams{
		SessionID: string(sessionID),
		OwnerID:   string(ownerID),
	})
	if isNoRows(err) {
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
		CreatedAt:         fromNanos(row.CreatedAt),
	}, nil
}

func (s *sqliteStore) AppendBusinessEvent(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, eventType string, payloadJSON []byte) (domain.BusinessEvent, error) {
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
	defer func() { _ = tx.Rollback() }()
	qtx := s.wq.WithTx(tx)

	highWater, err := qtx.GetSessionHighWater(ctx, sqlitedb.GetSessionHighWaterParams{
		ID:      string(sessionID),
		OwnerID: string(ownerID),
	})
	if isNoRows(err) {
		return domain.BusinessEvent{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.BusinessEvent{}, err
	}

	now := nowUTC()
	nowNs := toNanos(now)
	cursor := highWater + 1
	if err := qtx.InsertBusinessEvent(ctx, sqlitedb.InsertBusinessEventParams{
		SessionID:   string(sessionID),
		Cursor:      cursor,
		OwnerID:     string(ownerID),
		EventType:   eventType,
		PayloadJson: payloadJSON,
		CreatedAt:   nowNs,
	}); err != nil {
		return domain.BusinessEvent{}, err
	}
	if err := qtx.UpdateSessionHighWater(ctx, sqlitedb.UpdateSessionHighWaterParams{
		HighWater: cursor,
		UpdatedAt: nowNs,
		ID:        string(sessionID),
		OwnerID:   string(ownerID),
	}); err != nil {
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

func (s *sqliteStore) ListBusinessEventsAfter(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, afterCursor int64, limit int) ([]domain.BusinessEvent, error) {
	if limit <= 0 {
		limit = 500
	}
	minRetained, err := s.rq.GetSessionMinRetainedCursor(ctx, sqlitedb.GetSessionMinRetainedCursorParams{
		ID:      string(sessionID),
		OwnerID: string(ownerID),
	})
	if isNoRows(err) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if afterCursor > 0 && afterCursor < minRetained {
		return nil, domain.ErrCursorExpired
	}
	rows, err := s.rq.ListBusinessEventsAfter(ctx, sqlitedb.ListBusinessEventsAfterParams{
		SessionID: string(sessionID),
		OwnerID:   string(ownerID),
		Cursor:    afterCursor,
		Limit:     int64(limit),
	})
	if err != nil {
		return nil, err
	}
	out := make([]domain.BusinessEvent, 0, len(rows))
	for _, r := range rows {
		out = append(out, sqliteBusinessEventToDomain(r))
	}
	return out, nil
}

func (s *sqliteStore) PruneBusinessEventsBefore(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, keepFromCursor int64) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.wq.WithTx(tx)

	n, err := qtx.UpdateSessionMinRetainedCursor(ctx, sqlitedb.UpdateSessionMinRetainedCursorParams{
		KeepFromCursor: keepFromCursor,
		UpdatedAt:      toNanos(nowUTC()),
		ID:             string(sessionID),
		OwnerID:        string(ownerID),
	})
	if err != nil {
		return err
	}
	if err := requireRowsCount(n); err != nil {
		return err
	}
	if err := qtx.DeleteBusinessEventsBefore(ctx, sqlitedb.DeleteBusinessEventsBeforeParams{
		SessionID: string(sessionID),
		OwnerID:   string(ownerID),
		Cursor:    keepFromCursor,
	}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *sqliteStore) ClaimSessionLease(ctx context.Context, sessionID domain.SessionID, holderID string, runID domain.RunID, ttl time.Duration, now time.Time) (domain.SessionLease, error) {
	if sessionID == "" || strings.TrimSpace(holderID) == "" || ttl <= 0 {
		return domain.SessionLease{}, fmt.Errorf("%w: sessionID, holderID, and positive ttl are required", domain.ErrInvalidInput)
	}
	nowVal := normTime(now)
	expVal := normTime(nowVal.Add(ttl))

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.SessionLease{}, err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.wq.WithTx(tx)

	if _, err := qtx.EnsureSessionExists(ctx, string(sessionID)); isNoRows(err) {
		return domain.SessionLease{}, domain.ErrNotFound
	} else if err != nil {
		return domain.SessionLease{}, err
	}

	var row sqlitedb.SessionLease
	if _, gErr := qtx.GetSessionLease(ctx, string(sessionID)); isNoRows(gErr) {
		row, err = qtx.InsertSessionLease(ctx, sqlitedb.InsertSessionLeaseParams{
			SessionID: string(sessionID),
			HolderID:  holderID,
			RunID:     string(runID),
			ExpiresAt: toNanos(expVal),
		})
	} else if gErr != nil {
		return domain.SessionLease{}, gErr
	} else {
		row, err = qtx.TakeoverSessionLease(ctx, sqlitedb.TakeoverSessionLeaseParams{
			HolderID:    holderID,
			RunID:       string(runID),
			ExpiresAt:   toNanos(expVal),
			SessionID:   string(sessionID),
			ExpiresAt_2: toNanos(nowVal),
			HolderID_2:  holderID,
		})
	}
	if isNoRows(err) {
		return domain.SessionLease{}, domain.ErrLeaseHeld
	}
	if err != nil {
		return domain.SessionLease{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.SessionLease{}, err
	}
	return sqliteLeaseToDomain(row), nil
}

func (s *sqliteStore) RenewSessionLease(ctx context.Context, sessionID domain.SessionID, holderID string, epoch int64, ttl time.Duration, now time.Time) (domain.SessionLease, error) {
	if sessionID == "" || strings.TrimSpace(holderID) == "" || ttl <= 0 {
		return domain.SessionLease{}, fmt.Errorf("%w: sessionID, holderID, and positive ttl are required", domain.ErrInvalidInput)
	}
	nowVal := normTime(now)
	expVal := normTime(nowVal.Add(ttl))

	row, err := s.wq.RenewSessionLease(ctx, sqlitedb.RenewSessionLeaseParams{
		ExpiresAt:   toNanos(expVal),
		SessionID:   string(sessionID),
		HolderID:    holderID,
		Epoch:       epoch,
		ExpiresAt_2: toNanos(nowVal),
	})
	if isNoRows(err) {
		return domain.SessionLease{}, domain.ErrLeaseHeld
	}
	if err != nil {
		return domain.SessionLease{}, err
	}
	return sqliteLeaseToDomain(row), nil
}

func (s *sqliteStore) ReleaseSessionLease(ctx context.Context, sessionID domain.SessionID, holderID string, epoch int64) error {
	n, err := s.wq.ReleaseSessionLease(ctx, sqlitedb.ReleaseSessionLeaseParams{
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

func (s *sqliteStore) CreateRun(ctx context.Context, run domain.Run) (domain.Run, error) {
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
	nowNs := toNanos(now)
	run.StartedAt = now
	run.UpdatedAt = now
	run.CompletedAt = nil

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Run{}, err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.wq.WithTx(tx)

	if err := ensureSQLiteSessionOwned(ctx, qtx, run.OwnerID, run.SessionID); err != nil {
		return domain.Run{}, err
	}
	if err := qtx.InsertRun(ctx, sqlitedb.InsertRunParams{
		ID:             string(run.ID),
		OwnerID:        string(run.OwnerID),
		SessionID:      string(run.SessionID),
		TriggerEventID: string(run.TriggerEventID),
		State:          string(run.State),
		StartedAt:      nowNs,
		UpdatedAt:      nowNs,
	}); err != nil {
		if isSQLiteConstraint(err) {
			return domain.Run{}, domain.ErrConflict
		}
		return domain.Run{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Run{}, err
	}
	return run, nil
}

func (s *sqliteStore) TransitionRunState(ctx context.Context, ownerID domain.OwnerID, runID domain.RunID, to domain.RunState, errDetail *domain.ErrorDetail, now time.Time) (domain.Run, error) {
	nowVal := normTime(now)
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Run{}, err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.wq.WithTx(tx)

	row, err := qtx.GetRun(ctx, sqlitedb.GetRunParams{
		ID:      string(runID),
		OwnerID: string(ownerID),
	})
	if isNoRows(err) {
		return domain.Run{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Run{}, err
	}
	run, err := sqliteRunToDomain(row)
	if err != nil {
		return domain.Run{}, err
	}
	if !domain.CanTransitionRun(run.State, to) {
		return domain.Run{}, domain.ErrInvalidTransition
	}

	var errJSON sql.NullString
	if errDetail != nil {
		raw, mErr := json.Marshal(errDetail)
		if mErr != nil {
			return domain.Run{}, mErr
		}
		errJSON = sql.NullString{String: string(raw), Valid: true}
		cp := *errDetail
		run.Error = &cp
	} else {
		run.Error = nil
	}

	var compNs sql.NullInt64
	if to.IsTerminal() {
		compNs = sql.NullInt64{Int64: toNanos(nowVal), Valid: true}
		cp := nowVal
		run.CompletedAt = &cp
	}

	if err := qtx.UpdateRunState(ctx, sqlitedb.UpdateRunStateParams{
		State:       string(to),
		ErrorJson:   errJSON,
		UpdatedAt:   toNanos(nowVal),
		CompletedAt: compNs,
		ID:          string(runID),
		OwnerID:     string(ownerID),
	}); err != nil {
		return domain.Run{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Run{}, err
	}
	run.State = to
	run.UpdatedAt = nowVal
	return run, nil
}

func (s *sqliteStore) GetRun(ctx context.Context, ownerID domain.OwnerID, runID domain.RunID) (domain.Run, error) {
	row, err := s.rq.GetRun(ctx, sqlitedb.GetRunParams{
		ID:      string(runID),
		OwnerID: string(ownerID),
	})
	if isNoRows(err) {
		return domain.Run{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Run{}, err
	}
	return sqliteRunToDomain(row)
}

func (s *sqliteStore) EnqueueInboxEvent(ctx context.Context, evt domain.InboxEvent) (domain.InboxEvent, error) {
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

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.InboxEvent{}, err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.wq.WithTx(tx)

	if err := ensureSQLiteSessionOwned(ctx, qtx, evt.OwnerID, evt.SessionID); err != nil {
		return domain.InboxEvent{}, err
	}

	if evt.DedupKey != "" {
		n, err := qtx.InsertInboxEventDedup(ctx, sqlitedb.InsertInboxEventDedupParams{
			ID:          string(evt.ID),
			OwnerID:     string(evt.OwnerID),
			SessionID:   string(evt.SessionID),
			Kind:        evt.Kind,
			DedupKey:    evt.DedupKey,
			PayloadJson: evt.PayloadJSON,
			Status:      string(evt.Status),
			AvailableAt: toNanos(evt.AvailableAt),
			CreatedAt:   toNanos(evt.CreatedAt),
		})
		if err != nil {
			return domain.InboxEvent{}, err
		}
		if n == 0 {
			existingRow, err := qtx.GetInboxEventByDedupKey(ctx, sqlitedb.GetInboxEventByDedupKeyParams{
				SessionID: string(evt.SessionID),
				DedupKey:  evt.DedupKey,
			})
			if err != nil {
				return domain.InboxEvent{}, err
			}
			if err := tx.Commit(); err != nil {
				return domain.InboxEvent{}, err
			}
			return sqliteInboxEventToDomain(existingRow), nil
		}
	} else {
		if err := qtx.InsertInboxEvent(ctx, sqlitedb.InsertInboxEventParams{
			ID:          string(evt.ID),
			OwnerID:     string(evt.OwnerID),
			SessionID:   string(evt.SessionID),
			Kind:        evt.Kind,
			DedupKey:    "",
			PayloadJson: evt.PayloadJSON,
			Status:      string(evt.Status),
			AvailableAt: toNanos(evt.AvailableAt),
			CreatedAt:   toNanos(evt.CreatedAt),
		}); err != nil {
			return domain.InboxEvent{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return domain.InboxEvent{}, err
	}
	return evt, nil
}

func (s *sqliteStore) ClaimDueInboxEvents(ctx context.Context, workerID string, limit int, claimTTL time.Duration, now time.Time) ([]domain.InboxEvent, error) {
	if strings.TrimSpace(workerID) == "" || claimTTL <= 0 {
		return nil, fmt.Errorf("%w: workerID and positive claimTTL are required", domain.ErrInvalidInput)
	}
	if limit <= 0 {
		limit = 32
	}
	nowVal := normTime(now)
	expVal := normTime(nowVal.Add(claimTTL))
	nowNs := toNanos(nowVal)
	expNs := toNanos(expVal)

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.wq.WithTx(tx)

	rows, err := qtx.ListDueInboxEvents(ctx, sqlitedb.ListDueInboxEventsParams{
		AvailableAt:    nowNs,
		ClaimExpiresAt: sql.NullInt64{Int64: nowNs, Valid: true},
		Limit:          int64(limit),
	})
	if err != nil {
		return nil, err
	}
	claimed := make([]domain.InboxEvent, 0, len(rows))
	for _, r := range rows {
		if err := qtx.MarkInboxEventClaimed(ctx, sqlitedb.MarkInboxEventClaimedParams{
			ClaimedBy:      workerID,
			ClaimExpiresAt: sql.NullInt64{Int64: expNs, Valid: true},
			ID:             r.ID,
		}); err != nil {
			return nil, err
		}
		evt := sqliteInboxEventToDomain(r)
		evt.Status = domain.InboxClaimed
		evt.ClaimedBy = workerID
		cpExp := expVal
		evt.ClaimExpiresAt = &cpExp
		claimed = append(claimed, evt)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return claimed, nil
}

func (s *sqliteStore) ReleaseInboxEvent(ctx context.Context, eventID domain.InboxEventID, workerID string, availableAt time.Time) error {
	n, err := s.wq.ReleaseInboxEvent(ctx, sqlitedb.ReleaseInboxEventParams{
		AvailableAt: toNanos(normTime(availableAt)),
		ID:          string(eventID),
		WorkerID:    workerID,
	})
	if err != nil {
		return err
	}
	return requireRowsCount(n)
}

func (s *sqliteStore) CompleteInboxEvent(ctx context.Context, eventID domain.InboxEventID, workerID string) error {
	n, err := s.wq.CompleteInboxEvent(ctx, sqlitedb.CompleteInboxEventParams{
		ID:       string(eventID),
		WorkerID: workerID,
	})
	if err != nil {
		return err
	}
	return requireRowsCount(n)
}

func (s *sqliteStore) UpsertTimer(ctx context.Context, timer domain.Timer) (domain.Timer, error) {
	if timer.OwnerID == "" || timer.SessionID == "" || strings.TrimSpace(timer.Name) == "" || timer.NextFireAt.IsZero() {
		return domain.Timer{}, fmt.Errorf("%w: ownerID, sessionID, name, and nextFireAt are required", domain.ErrInvalidInput)
	}
	if timer.ID == "" {
		timer.ID = domain.TimerID(uuid.NewString())
	}
	timer.NextFireAt = normTime(timer.NextFireAt)
	nowNs := toNanos(nowUTC())

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Timer{}, err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.wq.WithTx(tx)

	if err := ensureSQLiteSessionOwned(ctx, qtx, timer.OwnerID, timer.SessionID); err != nil {
		return domain.Timer{}, err
	}

	row, err := qtx.UpsertTimer(ctx, sqlitedb.UpsertTimerParams{
		ID:         string(timer.ID),
		OwnerID:    string(timer.OwnerID),
		SessionID:  string(timer.SessionID),
		Name:       timer.Name,
		CronExpr:   timer.CronExpr,
		NextFireAt: toNanos(timer.NextFireAt),
		Prompt:     timer.Prompt,
		Enabled:    boolToInt64(timer.Enabled),
		CreatedAt:  nowNs,
		UpdatedAt:  nowNs,
	})
	if isNoRows(err) {
		return domain.Timer{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Timer{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Timer{}, err
	}
	if row.LastFiredAt.Valid {
		utc := fromNanos(row.LastFiredAt.Int64)
		timer.LastFiredAt = &utc
	}
	timer.CreatedAt = fromNanos(row.CreatedAt)
	timer.UpdatedAt = fromNanos(row.UpdatedAt)
	return timer, nil
}

func (s *sqliteStore) GetTimer(ctx context.Context, ownerID domain.OwnerID, timerID domain.TimerID) (domain.Timer, error) {
	row, err := s.rq.GetTimer(ctx, sqlitedb.GetTimerParams{
		ID:      string(timerID),
		OwnerID: string(ownerID),
	})
	if isNoRows(err) {
		return domain.Timer{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Timer{}, err
	}
	return sqliteTimerToDomain(row), nil
}

func (s *sqliteStore) DeleteTimer(ctx context.Context, ownerID domain.OwnerID, timerID domain.TimerID) error {
	n, err := s.wq.DeleteTimer(ctx, sqlitedb.DeleteTimerParams{
		ID:      string(timerID),
		OwnerID: string(ownerID),
	})
	if err != nil {
		return err
	}
	return requireRowsCount(n)
}

func (s *sqliteStore) ListTimers(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) ([]domain.Timer, error) {
	var (
		rows []sqlitedb.Timer
		err  error
	)
	if sessionID != "" {
		rows, err = s.rq.ListTimersBySession(ctx, sqlitedb.ListTimersBySessionParams{
			OwnerID:   string(ownerID),
			SessionID: string(sessionID),
		})
	} else {
		rows, err = s.rq.ListTimersByOwner(ctx, string(ownerID))
	}
	if err != nil {
		return nil, err
	}
	out := make([]domain.Timer, 0, len(rows))
	for _, r := range rows {
		out = append(out, sqliteTimerToDomain(r))
	}
	return out, nil
}

func (s *sqliteStore) ClaimDueTimers(ctx context.Context, workerID string, limit int, claimTTL time.Duration, now time.Time) ([]domain.Timer, error) {
	if strings.TrimSpace(workerID) == "" || claimTTL <= 0 {
		return nil, fmt.Errorf("%w: workerID and positive claimTTL are required", domain.ErrInvalidInput)
	}
	if limit <= 0 {
		limit = 32
	}
	nowVal := normTime(now)
	expVal := normTime(nowVal.Add(claimTTL))
	nowNs := toNanos(nowVal)
	expNs := toNanos(expVal)

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.wq.WithTx(tx)

	rows, err := qtx.ListDueTimers(ctx, sqlitedb.ListDueTimersParams{
		NextFireAt:     nowNs,
		ClaimExpiresAt: sql.NullInt64{Int64: nowNs, Valid: true},
		Limit:          int64(limit),
	})
	if err != nil {
		return nil, err
	}
	out := make([]domain.Timer, 0, len(rows))
	for _, r := range rows {
		if err := qtx.MarkTimerClaimed(ctx, sqlitedb.MarkTimerClaimedParams{
			ClaimedBy:      workerID,
			ClaimExpiresAt: sql.NullInt64{Int64: expNs, Valid: true},
			ID:             r.ID,
		}); err != nil {
			return nil, err
		}
		out = append(out, sqliteTimerToDomain(r))
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *sqliteStore) CompleteTimerFire(ctx context.Context, timerID domain.TimerID, workerID string, firedAt, nextFireAt time.Time, enabled bool) error {
	firedNs := toNanos(normTime(firedAt))
	n, err := s.wq.CompleteTimerFire(ctx, sqlitedb.CompleteTimerFireParams{
		LastFiredAt: sql.NullInt64{Int64: firedNs, Valid: true},
		NextFireAt:  toNanos(normTime(nextFireAt)),
		Enabled:     boolToInt64(enabled),
		UpdatedAt:   firedNs,
		ID:          string(timerID),
		WorkerID:    workerID,
	})
	if err != nil {
		return err
	}
	return requireRowsCount(n)
}

func (s *sqliteStore) RecoverOrphans(ctx context.Context, now time.Time) (OrphanRecoveryResult, error) {
	nowVal := normTime(now)
	nowNs := toNanos(nowVal)

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return OrphanRecoveryResult{}, err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.wq.WithTx(tx)

	if err := qtx.ClearExpiredSessionLeases(ctx, nowNs); err != nil {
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
	errNull := sql.NullString{String: string(errBytes), Valid: true}

	msgRows, err := qtx.ListOrphanStreamingMessages(ctx, nowNs)
	if err != nil {
		return OrphanRecoveryResult{}, err
	}
	var out OrphanRecoveryResult
	for _, mr := range msgRows {
		m, err := sqliteMessageToDomain(mr)
		if err != nil {
			return OrphanRecoveryResult{}, err
		}
		if err := qtx.MarkMessageInterrupted(ctx, sqlitedb.MarkMessageInterruptedParams{
			Status:    string(domain.MessageStatusError),
			ErrorJson: errNull,
			UpdatedAt: nowNs,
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

		highWater, err := qtx.GetSessionHighWater(ctx, sqlitedb.GetSessionHighWaterParams{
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
		if err := qtx.InsertBusinessEvent(ctx, sqlitedb.InsertBusinessEventParams{
			SessionID:   string(m.SessionID),
			Cursor:      cursor,
			OwnerID:     string(m.OwnerID),
			EventType:   "message.error",
			PayloadJson: payload,
			CreatedAt:   nowNs,
		}); err != nil {
			return OrphanRecoveryResult{}, err
		}
		if err := qtx.UpdateSessionHighWater(ctx, sqlitedb.UpdateSessionHighWaterParams{
			HighWater: cursor,
			UpdatedAt: nowNs,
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

	runRows, err := qtx.ListOrphanActiveRuns(ctx, nowNs)
	if err != nil {
		return OrphanRecoveryResult{}, err
	}
	for _, rr := range runRows {
		r, err := sqliteRunToDomain(rr)
		if err != nil {
			return OrphanRecoveryResult{}, err
		}
		if err := qtx.MarkRunInterrupted(ctx, sqlitedb.MarkRunInterruptedParams{
			State:       string(domain.RunFailed),
			ErrorJson:   errNull,
			UpdatedAt:   nowNs,
			CompletedAt: sql.NullInt64{Int64: nowNs, Valid: true},
			ID:          string(r.ID),
			OwnerID:     string(r.OwnerID),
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

	reclaimedInbox, err := qtx.ReclaimExpiredInboxEvents(ctx, sql.NullInt64{Int64: nowNs, Valid: true})
	if err != nil {
		return OrphanRecoveryResult{}, err
	}
	out.ReclaimedInboxEvents = int(reclaimedInbox)

	reclaimedTimers, err := qtx.ReclaimExpiredTimers(ctx, sql.NullInt64{Int64: nowNs, Valid: true})
	if err != nil {
		return OrphanRecoveryResult{}, err
	}
	out.ReclaimedTimers = int(reclaimedTimers)

	if err := tx.Commit(); err != nil {
		return OrphanRecoveryResult{}, err
	}
	return out, nil
}

func (s *sqliteStore) CreateApproval(ctx context.Context, approval domain.Approval) (domain.Approval, error) {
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
	nowNs := toNanos(now)
	approval.CreatedAt = now
	approval.UpdatedAt = now
	approval.ReplacedBy = nil
	approval.DecidedBy = ""
	approval.DecidedAt = nil

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Approval{}, err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.wq.WithTx(tx)

	if err := ensureSQLiteSessionOwned(ctx, qtx, approval.OwnerID, approval.SessionID); err != nil {
		return domain.Approval{}, err
	}
	if err := qtx.InsertApproval(ctx, sqlitedb.InsertApprovalParams{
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
		CreatedAt:      nowNs,
		UpdatedAt:      nowNs,
	}); err != nil {
		return domain.Approval{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Approval{}, err
	}
	return approval, nil
}

func (s *sqliteStore) GetApproval(ctx context.Context, ownerID domain.OwnerID, approvalID domain.ApprovalID) (domain.Approval, error) {
	row, err := s.rq.GetApproval(ctx, sqlitedb.GetApprovalParams{
		ID:      string(approvalID),
		OwnerID: string(ownerID),
	})
	if isNoRows(err) {
		return domain.Approval{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Approval{}, err
	}
	return sqliteApprovalToDomain(row), nil
}

func (s *sqliteStore) ListApprovals(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) ([]domain.Approval, error) {
	var (
		rows []sqlitedb.Approval
		err  error
	)
	if sessionID != "" {
		rows, err = s.rq.ListApprovalsBySession(ctx, sqlitedb.ListApprovalsBySessionParams{
			OwnerID:   string(ownerID),
			SessionID: string(sessionID),
		})
	} else {
		rows, err = s.rq.ListApprovalsByOwner(ctx, string(ownerID))
	}
	if err != nil {
		return nil, err
	}
	out := make([]domain.Approval, 0, len(rows))
	for _, r := range rows {
		out = append(out, sqliteApprovalToDomain(r))
	}
	return out, nil
}

func (s *sqliteStore) DecideApproval(ctx context.Context, ownerID domain.OwnerID, approvalID domain.ApprovalID, status domain.ApprovalStatus, decidedBy domain.ActorID, now time.Time) (domain.Approval, error) {
	if status == domain.ApprovalInvalidated {
		return domain.Approval{}, domain.ErrInvalidTransition
	}
	nowVal := normTime(now)
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Approval{}, err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.wq.WithTx(tx)

	row, err := qtx.GetApproval(ctx, sqlitedb.GetApprovalParams{
		ID:      string(approvalID),
		OwnerID: string(ownerID),
	})
	if isNoRows(err) {
		return domain.Approval{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Approval{}, err
	}
	cur := sqliteApprovalToDomain(row)
	if !domain.CanTransitionApproval(cur.Status, status) {
		return domain.Approval{}, domain.ErrInvalidTransition
	}
	if cur.Status == domain.ApprovalPending {
		cur.DecidedBy = decidedBy
		cp := nowVal
		cur.DecidedAt = &cp
	}

	var decidedNs sql.NullInt64
	if cur.DecidedAt != nil {
		decidedNs = sql.NullInt64{Int64: toNanos(*cur.DecidedAt), Valid: true}
	}
	if err := qtx.UpdateApprovalDecision(ctx, sqlitedb.UpdateApprovalDecisionParams{
		Status:    string(status),
		DecidedBy: string(cur.DecidedBy),
		DecidedAt: decidedNs,
		UpdatedAt: toNanos(nowVal),
		ID:        string(approvalID),
		OwnerID:   string(ownerID),
	}); err != nil {
		return domain.Approval{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Approval{}, err
	}
	cur.Status = status
	cur.UpdatedAt = nowVal
	return cur, nil
}

func (s *sqliteStore) InvalidateAndReplaceApproval(ctx context.Context, ownerID domain.OwnerID, oldApprovalID domain.ApprovalID, replacement domain.Approval, now time.Time) (domain.Approval, domain.Approval, error) {
	nowVal := normTime(now)
	nowNs := toNanos(nowVal)
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Approval{}, domain.Approval{}, err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.wq.WithTx(tx)

	row, err := qtx.GetApproval(ctx, sqlitedb.GetApprovalParams{
		ID:      string(oldApprovalID),
		OwnerID: string(ownerID),
	})
	if isNoRows(err) {
		return domain.Approval{}, domain.Approval{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Approval{}, domain.Approval{}, err
	}
	oldCard := sqliteApprovalToDomain(row)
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

	if err := qtx.InsertApproval(ctx, sqlitedb.InsertApprovalParams{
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
		CreatedAt:      nowNs,
		UpdatedAt:      nowNs,
	}); err != nil {
		return domain.Approval{}, domain.Approval{}, err
	}
	if err := qtx.InvalidateApproval(ctx, sqlitedb.InvalidateApprovalParams{
		Status:     string(domain.ApprovalInvalidated),
		ReplacedBy: sql.NullString{String: string(replacement.ID), Valid: true},
		UpdatedAt:  nowNs,
		ID:         string(oldApprovalID),
		OwnerID:    string(ownerID),
	}); err != nil {
		return domain.Approval{}, domain.Approval{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Approval{}, domain.Approval{}, err
	}
	replID := replacement.ID
	oldCard.Status = domain.ApprovalInvalidated
	oldCard.ReplacedBy = &replID
	oldCard.UpdatedAt = nowVal
	return oldCard, replacement, nil
}

func (s *sqliteStore) UpsertHandTask(ctx context.Context, task domain.HandTask) (domain.HandTask, error) {
	if task.OwnerID == "" || task.SessionID == "" || strings.TrimSpace(task.Driver) == "" {
		return domain.HandTask{}, fmt.Errorf("%w: ownerID, sessionID, and driver are required", domain.ErrInvalidInput)
	}
	if task.ID == "" {
		task.ID = domain.HandTaskID(uuid.NewString())
	}
	if task.Status == "" {
		task.Status = domain.HandTaskQueued
	}
	nowNs := toNanos(nowUTC())

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.HandTask{}, err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.wq.WithTx(tx)

	if err := ensureSQLiteSessionOwned(ctx, qtx, task.OwnerID, task.SessionID); err != nil {
		return domain.HandTask{}, err
	}
	row, err := qtx.UpsertHandTask(ctx, sqlitedb.UpsertHandTaskParams{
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
		CreatedAt:      nowNs,
		UpdatedAt:      nowNs,
	})
	if isNoRows(err) {
		return domain.HandTask{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.HandTask{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.HandTask{}, err
	}
	task.CreatedAt = fromNanos(row.CreatedAt)
	task.UpdatedAt = fromNanos(row.UpdatedAt)
	return task, nil
}

func (s *sqliteStore) GetHandTask(ctx context.Context, ownerID domain.OwnerID, taskID domain.HandTaskID) (domain.HandTask, error) {
	row, err := s.rq.GetHandTask(ctx, sqlitedb.GetHandTaskParams{
		ID:      string(taskID),
		OwnerID: string(ownerID),
	})
	if isNoRows(err) {
		return domain.HandTask{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.HandTask{}, err
	}
	return sqliteHandTaskToDomain(row), nil
}

func (s *sqliteStore) ListHandTasks(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) ([]domain.HandTask, error) {
	var (
		rows []sqlitedb.HandTask
		err  error
	)
	if sessionID != "" {
		rows, err = s.rq.ListHandTasksBySession(ctx, sqlitedb.ListHandTasksBySessionParams{
			OwnerID:   string(ownerID),
			SessionID: string(sessionID),
		})
	} else {
		rows, err = s.rq.ListHandTasksByOwner(ctx, string(ownerID))
	}
	if err != nil {
		return nil, err
	}
	out := make([]domain.HandTask, 0, len(rows))
	for _, r := range rows {
		out = append(out, sqliteHandTaskToDomain(r))
	}
	return out, nil
}

func isSQLiteForeignKey(err error) bool {
	return err != nil && strings.Contains(strings.ToUpper(err.Error()), "FOREIGN KEY")
}

func isSQLiteConstraint(err error) bool {
	return err != nil && strings.Contains(strings.ToUpper(err.Error()), "CONSTRAINT")
}

func ensureSQLiteAgentOwned(ctx context.Context, q *sqlitedb.Queries, ownerID domain.OwnerID, agentID domain.AgentID) error {
	if _, err := q.EnsureAgentOwned(ctx, sqlitedb.EnsureAgentOwnedParams{
		ID:      string(agentID),
		OwnerID: string(ownerID),
	}); isNoRows(err) {
		return domain.ErrNotFound
	} else {
		return err
	}
}

func ensureSQLiteSessionOwned(ctx context.Context, q *sqlitedb.Queries, ownerID domain.OwnerID, sessionID domain.SessionID) error {
	if _, err := q.EnsureSessionOwned(ctx, sqlitedb.EnsureSessionOwnedParams{
		ID:      string(sessionID),
		OwnerID: string(ownerID),
	}); isNoRows(err) {
		return domain.ErrNotFound
	} else {
		return err
	}
}

func sqliteModelEndpointToDomain(r sqlitedb.ModelEndpoint) (domain.ModelEndpoint, error) {
	headers, err := unmarshalStringMap(r.StaticHeadersJson)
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
		AllowPlainHTTP:    int64ToBool(r.AllowPlainHttp),
		CreatedAt:         fromNanos(r.CreatedAt),
		UpdatedAt:         fromNanos(r.UpdatedAt),
	}, nil
}

func sqliteAgentToDomain(r sqlitedb.Agent) domain.Agent {
	return domain.Agent{
		ID:             domain.AgentID(r.ID),
		OwnerID:        domain.OwnerID(r.OwnerID),
		Name:           r.Name,
		Instructions:   r.Instructions,
		DefaultModelID: r.DefaultModelID,
		SandboxDriver:  r.SandboxDriver,
		CodingDriver:   r.CodingDriver,
		CreatedAt:      fromNanos(r.CreatedAt),
		UpdatedAt:      fromNanos(r.UpdatedAt),
	}
}

func sqliteSessionToDomain(r sqlitedb.Session) domain.Session {
	return domain.Session{
		ID:                  domain.SessionID(r.ID),
		OwnerID:             domain.OwnerID(r.OwnerID),
		AgentID:             domain.AgentID(r.AgentID),
		IsDefault:           int64ToBool(r.IsDefault),
		Taints:              domain.ParseTaintSet(r.Taints),
		ActiveCheckpointSeq: r.ActiveCheckpointSeq,
		HighWater:           r.HighWater,
		CreatedAt:           fromNanos(r.CreatedAt),
		UpdatedAt:           fromNanos(r.UpdatedAt),
	}
}

func sqliteMessageToDomain(r sqlitedb.Message) (domain.Message, error) {
	var parts []domain.ContentPart
	if err := json.Unmarshal([]byte(r.PartsJson), &parts); err != nil {
		return domain.Message{}, err
	}
	var errDetail *domain.ErrorDetail
	if r.ErrorJson.Valid && r.ErrorJson.String != "" {
		var ed domain.ErrorDetail
		if err := json.Unmarshal([]byte(r.ErrorJson.String), &ed); err != nil {
			return domain.Message{}, err
		}
		errDetail = &ed
	}
	meta, err := unmarshalStringMap(r.MetadataJson)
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
		CreatedAt:     fromNanos(r.CreatedAt),
		UpdatedAt:     fromNanos(r.UpdatedAt),
	}, nil
}

func sqliteBusinessEventToDomain(r sqlitedb.BusinessEvent) domain.BusinessEvent {
	return domain.BusinessEvent{
		Cursor:      r.Cursor,
		SessionID:   domain.SessionID(r.SessionID),
		OwnerID:     domain.OwnerID(r.OwnerID),
		EventType:   r.EventType,
		PayloadJSON: append([]byte(nil), r.PayloadJson...),
		CreatedAt:   fromNanos(r.CreatedAt),
	}
}

func sqliteInboxEventToDomain(r sqlitedb.InboxEvent) domain.InboxEvent {
	out := domain.InboxEvent{
		ID:          domain.InboxEventID(r.ID),
		OwnerID:     domain.OwnerID(r.OwnerID),
		SessionID:   domain.SessionID(r.SessionID),
		Kind:        r.Kind,
		DedupKey:    r.DedupKey,
		PayloadJSON: append([]byte(nil), r.PayloadJson...),
		Status:      domain.InboxEventStatus(r.Status),
		AvailableAt: fromNanos(r.AvailableAt),
		ClaimedBy:   r.ClaimedBy,
		CreatedAt:   fromNanos(r.CreatedAt),
	}
	if r.ClaimExpiresAt.Valid {
		utc := fromNanos(r.ClaimExpiresAt.Int64)
		out.ClaimExpiresAt = &utc
	}
	return out
}

func sqliteLeaseToDomain(r sqlitedb.SessionLease) domain.SessionLease {
	return domain.SessionLease{
		SessionID: domain.SessionID(r.SessionID),
		HolderID:  r.HolderID,
		RunID:     domain.RunID(r.RunID),
		ExpiresAt: fromNanos(r.ExpiresAt),
		Epoch:     r.Epoch,
	}
}

func sqliteRunToDomain(r sqlitedb.Run) (domain.Run, error) {
	out := domain.Run{
		ID:             domain.RunID(r.ID),
		OwnerID:        domain.OwnerID(r.OwnerID),
		SessionID:      domain.SessionID(r.SessionID),
		TriggerEventID: domain.InboxEventID(r.TriggerEventID),
		State:          domain.RunState(r.State),
		StartedAt:      fromNanos(r.StartedAt),
		UpdatedAt:      fromNanos(r.UpdatedAt),
	}
	if r.ErrorJson.Valid && r.ErrorJson.String != "" {
		var ed domain.ErrorDetail
		if err := json.Unmarshal([]byte(r.ErrorJson.String), &ed); err != nil {
			return domain.Run{}, err
		}
		out.Error = &ed
	}
	if r.CompletedAt.Valid {
		utc := fromNanos(r.CompletedAt.Int64)
		out.CompletedAt = &utc
	}
	return out, nil
}

func sqliteTimerToDomain(r sqlitedb.Timer) domain.Timer {
	out := domain.Timer{
		ID:         domain.TimerID(r.ID),
		OwnerID:    domain.OwnerID(r.OwnerID),
		SessionID:  domain.SessionID(r.SessionID),
		Name:       r.Name,
		CronExpr:   r.CronExpr,
		NextFireAt: fromNanos(r.NextFireAt),
		Prompt:     r.Prompt,
		Enabled:    int64ToBool(r.Enabled),
		CreatedAt:  fromNanos(r.CreatedAt),
		UpdatedAt:  fromNanos(r.UpdatedAt),
	}
	if r.LastFiredAt.Valid {
		utc := fromNanos(r.LastFiredAt.Int64)
		out.LastFiredAt = &utc
	}
	return out
}

func sqliteApprovalToDomain(r sqlitedb.Approval) domain.Approval {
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
		CreatedAt:      fromNanos(r.CreatedAt),
		UpdatedAt:      fromNanos(r.UpdatedAt),
	}
	if r.ReplacedBy.Valid && r.ReplacedBy.String != "" {
		id := domain.ApprovalID(r.ReplacedBy.String)
		out.ReplacedBy = &id
	}
	if r.DecidedAt.Valid {
		utc := fromNanos(r.DecidedAt.Int64)
		out.DecidedAt = &utc
	}
	return out
}

func sqliteHandTaskToDomain(r sqlitedb.HandTask) domain.HandTask {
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
		CreatedAt:      fromNanos(r.CreatedAt),
		UpdatedAt:      fromNanos(r.UpdatedAt),
	}
}
