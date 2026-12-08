package postgres

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/store"
)

func (s *Store) ClaimSessionLease(ctx context.Context, sessionID domain.SessionID, holderID string, runID domain.RunID, ttl time.Duration, now time.Time) (domain.SessionLease, error) {
	if sessionID == "" || strings.TrimSpace(holderID) == "" || ttl <= 0 {
		return domain.SessionLease{}, fmt.Errorf("%w: sessionID, holderID, and positive ttl are required", domain.ErrInvalidInput)
	}
	nowVal := normTime(now)
	expVal := normTime(nowVal.Add(ttl))

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.SessionLease{}, err
	}
	defer tx.Rollback(ctx)

	var exists int
	if err := tx.QueryRow(ctx, `SELECT 1 FROM sessions WHERE id = $1`, string(sessionID)).Scan(&exists); errors.Is(err, pgx.ErrNoRows) {
		return domain.SessionLease{}, domain.ErrNotFound
	} else if err != nil {
		return domain.SessionLease{}, err
	}

	var lease domain.SessionLease
	err = tx.QueryRow(ctx, `
		INSERT INTO session_leases (session_id, holder_id, run_id, expires_at, epoch)
		VALUES ($1, $2, $3, $4, 1)
		ON CONFLICT (session_id) DO UPDATE SET
			holder_id = EXCLUDED.holder_id,
			run_id = EXCLUDED.run_id,
			expires_at = EXCLUDED.expires_at,
			epoch = session_leases.epoch + 1
		WHERE session_leases.expires_at <= $5 OR session_leases.holder_id = EXCLUDED.holder_id
		RETURNING session_id, holder_id, run_id, expires_at, epoch
	`, string(sessionID), holderID, string(runID), expVal, nowVal).Scan(
		&lease.SessionID, &lease.HolderID, &lease.RunID, &lease.ExpiresAt, &lease.Epoch,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.SessionLease{}, domain.ErrLeaseHeld
	}
	if err != nil {
		return domain.SessionLease{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.SessionLease{}, err
	}
	lease.ExpiresAt = lease.ExpiresAt.UTC()
	return lease, nil
}

func (s *Store) RenewSessionLease(ctx context.Context, sessionID domain.SessionID, holderID string, epoch int64, ttl time.Duration, now time.Time) (domain.SessionLease, error) {
	if sessionID == "" || strings.TrimSpace(holderID) == "" || ttl <= 0 {
		return domain.SessionLease{}, fmt.Errorf("%w: sessionID, holderID, and positive ttl are required", domain.ErrInvalidInput)
	}
	nowVal := normTime(now)
	expVal := normTime(nowVal.Add(ttl))

	var lease domain.SessionLease
	err := s.pool.QueryRow(ctx, `
		UPDATE session_leases
		SET expires_at = $1
		WHERE session_id = $2 AND holder_id = $3 AND epoch = $4 AND expires_at > $5
		RETURNING session_id, holder_id, run_id, expires_at, epoch
	`, expVal, string(sessionID), holderID, epoch, nowVal).Scan(
		&lease.SessionID, &lease.HolderID, &lease.RunID, &lease.ExpiresAt, &lease.Epoch,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.SessionLease{}, domain.ErrLeaseHeld
	}
	if err != nil {
		return domain.SessionLease{}, err
	}
	lease.ExpiresAt = lease.ExpiresAt.UTC()
	return lease, nil
}

func (s *Store) ReleaseSessionLease(ctx context.Context, sessionID domain.SessionID, holderID string, epoch int64) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE session_leases
		SET holder_id = '', run_id = '', expires_at = '1970-01-01T00:00:00Z'::timestamptz
		WHERE session_id = $1 AND holder_id = $2 AND epoch = $3
	`, string(sessionID), holderID, epoch)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrLeaseHeld
	}
	return nil
}

func (s *Store) CreateRun(ctx context.Context, run domain.Run) (domain.Run, error) {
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
	defer tx.Rollback(ctx)

	if err := ensureSessionOwnedTx(ctx, tx, run.OwnerID, run.SessionID); err != nil {
		return domain.Run{}, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO runs (id, owner_id, session_id, trigger_event_id, state, error_json, started_at, updated_at, completed_at)
		VALUES ($1, $2, $3, $4, $5, NULL, $6, $6, NULL)
	`, string(run.ID), string(run.OwnerID), string(run.SessionID), string(run.TriggerEventID), string(run.State), now); err != nil {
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

func (s *Store) TransitionRunState(ctx context.Context, ownerID domain.OwnerID, runID domain.RunID, to domain.RunState, errDetail *domain.ErrorDetail, now time.Time) (domain.Run, error) {
	nowVal := normTime(now)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Run{}, err
	}
	defer tx.Rollback(ctx)

	run, err := scanRun(tx.QueryRow(ctx, `
		SELECT id, owner_id, session_id, trigger_event_id, state, error_json::text, started_at, updated_at, completed_at
		FROM runs
		WHERE id = $1 AND owner_id = $2
		FOR UPDATE
	`, string(runID), string(ownerID)))
	if err != nil {
		return domain.Run{}, err
	}
	if !domain.CanTransitionRun(run.State, to) {
		return domain.Run{}, domain.ErrInvalidTransition
	}

	var errJSON *string
	if errDetail != nil {
		raw, mErr := json.Marshal(errDetail)
		if mErr != nil {
			return domain.Run{}, mErr
		}
		str := string(raw)
		errJSON = &str
		cp := *errDetail
		run.Error = &cp
	} else {
		run.Error = nil
	}

	var completedAt *time.Time
	if to.IsTerminal() {
		completedAt = &nowVal
		run.CompletedAt = &nowVal
	}

	if _, err := tx.Exec(ctx, `
		UPDATE runs
		SET state = $1, error_json = $2::jsonb, updated_at = $3, completed_at = $4
		WHERE id = $5 AND owner_id = $6
	`, string(to), errJSON, nowVal, completedAt, string(runID), string(ownerID)); err != nil {
		return domain.Run{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Run{}, err
	}
	run.State = to
	run.UpdatedAt = nowVal
	return run, nil
}

func (s *Store) GetRun(ctx context.Context, ownerID domain.OwnerID, runID domain.RunID) (domain.Run, error) {
	return scanRun(s.pool.QueryRow(ctx, `
		SELECT id, owner_id, session_id, trigger_event_id, state, error_json::text, started_at, updated_at, completed_at
		FROM runs
		WHERE id = $1 AND owner_id = $2
	`, string(runID), string(ownerID)))
}

func (s *Store) EnqueueInboxEvent(ctx context.Context, evt domain.InboxEvent) (domain.InboxEvent, error) {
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
	defer tx.Rollback(ctx)

	if err := ensureSessionOwnedTx(ctx, tx, evt.OwnerID, evt.SessionID); err != nil {
		return domain.InboxEvent{}, err
	}

	if evt.DedupKey != "" {
		tag, err := tx.Exec(ctx, `
			INSERT INTO inbox_events (id, owner_id, session_id, kind, dedup_key, payload_json, status, available_at, claimed_by, claim_expires_at, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, '', NULL, $9)
			ON CONFLICT (session_id, dedup_key) WHERE dedup_key <> '' DO NOTHING
		`, string(evt.ID), string(evt.OwnerID), string(evt.SessionID), evt.Kind, evt.DedupKey,
			evt.PayloadJSON, string(evt.Status), evt.AvailableAt, evt.CreatedAt)
		if err != nil {
			return domain.InboxEvent{}, err
		}
		if tag.RowsAffected() == 0 {
			var existing domain.InboxEvent
			if err := scanInboxEventRow(tx.QueryRow(ctx, `
				SELECT id, owner_id, session_id, kind, dedup_key, payload_json, status, available_at, claimed_by, claim_expires_at, created_at
				FROM inbox_events
				WHERE session_id = $1 AND dedup_key = $2
			`, string(evt.SessionID), evt.DedupKey), &existing); err != nil {
				return domain.InboxEvent{}, err
			}
			if err := tx.Commit(ctx); err != nil {
				return domain.InboxEvent{}, err
			}
			return existing, nil
		}
	} else {
		if _, err := tx.Exec(ctx, `
			INSERT INTO inbox_events (id, owner_id, session_id, kind, dedup_key, payload_json, status, available_at, claimed_by, claim_expires_at, created_at)
			VALUES ($1, $2, $3, $4, '', $5, $6, $7, '', NULL, $8)
		`, string(evt.ID), string(evt.OwnerID), string(evt.SessionID), evt.Kind,
			evt.PayloadJSON, string(evt.Status), evt.AvailableAt, evt.CreatedAt); err != nil {
			return domain.InboxEvent{}, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return domain.InboxEvent{}, err
	}
	return evt, nil
}

func (s *Store) ClaimDueInboxEvents(ctx context.Context, workerID string, limit int, claimTTL time.Duration, now time.Time) ([]domain.InboxEvent, error) {
	if strings.TrimSpace(workerID) == "" || claimTTL <= 0 {
		return nil, fmt.Errorf("%w: workerID and positive claimTTL are required", domain.ErrInvalidInput)
	}
	if limit <= 0 {
		limit = 32
	}
	nowVal := normTime(now)
	expVal := normTime(nowVal.Add(claimTTL))

	rows, err := s.pool.Query(ctx, `
		WITH due AS (
			SELECT id
			FROM inbox_events
			WHERE status <> 'completed'
			  AND available_at <= $1
			  AND (status = 'pending' OR claim_expires_at <= $1)
			ORDER BY available_at ASC, created_at ASC, id ASC
			LIMIT $2
			FOR UPDATE SKIP LOCKED
		)
		UPDATE inbox_events e
		SET status = 'claimed', claimed_by = $3, claim_expires_at = $4
		FROM due
		WHERE e.id = due.id
		RETURNING e.id, e.owner_id, e.session_id, e.kind, e.dedup_key, e.payload_json, e.status, e.available_at, e.claimed_by, e.claim_expires_at, e.created_at
	`, nowVal, limit, workerID, expVal)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.InboxEvent
	for rows.Next() {
		var evt domain.InboxEvent
		if err := scanInboxEventRow(rows, &evt); err != nil {
			return nil, err
		}
		out = append(out, evt)
	}
	if err := rows.Err(); err != nil {
		return nil, err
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

func (s *Store) ReleaseInboxEvent(ctx context.Context, eventID domain.InboxEventID, workerID string, availableAt time.Time) error {
	availVal := normTime(availableAt)
	tag, err := s.pool.Exec(ctx, `
		UPDATE inbox_events
		SET status = 'pending', claimed_by = '', claim_expires_at = NULL, available_at = $1
		WHERE id = $2 AND status <> 'completed' AND ($3 = '' OR claimed_by = $3)
	`, availVal, string(eventID), workerID)
	if err != nil {
		return err
	}
	return requireRows(tag)
}

func (s *Store) CompleteInboxEvent(ctx context.Context, eventID domain.InboxEventID, workerID string) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE inbox_events
		SET status = 'completed', claim_expires_at = NULL
		WHERE id = $1 AND (status = 'completed' OR $2 = '' OR claimed_by = $2)
	`, string(eventID), workerID)
	if err != nil {
		return err
	}
	return requireRows(tag)
}

func (s *Store) UpsertTimer(ctx context.Context, timer domain.Timer) (domain.Timer, error) {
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
	defer tx.Rollback(ctx)

	if err := ensureSessionOwnedTx(ctx, tx, timer.OwnerID, timer.SessionID); err != nil {
		return domain.Timer{}, err
	}

	var lastFired *time.Time
	err = tx.QueryRow(ctx, `
		INSERT INTO timers (id, owner_id, session_id, name, cron_expr, next_fire_at, prompt, enabled, last_fired_at, claimed_by, claim_expires_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NULL, '', NULL, $9, $9)
		ON CONFLICT (id) DO UPDATE SET
			name = EXCLUDED.name,
			cron_expr = EXCLUDED.cron_expr,
			next_fire_at = EXCLUDED.next_fire_at,
			prompt = EXCLUDED.prompt,
			enabled = EXCLUDED.enabled,
			updated_at = EXCLUDED.updated_at
		WHERE timers.owner_id = EXCLUDED.owner_id AND timers.session_id = EXCLUDED.session_id
		RETURNING last_fired_at, created_at, updated_at
	`, string(timer.ID), string(timer.OwnerID), string(timer.SessionID), timer.Name, timer.CronExpr,
		timer.NextFireAt, timer.Prompt, timer.Enabled, now).Scan(&lastFired, &timer.CreatedAt, &timer.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Timer{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Timer{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Timer{}, err
	}
	if lastFired != nil {
		utc := lastFired.UTC()
		timer.LastFiredAt = &utc
	}
	timer.CreatedAt = timer.CreatedAt.UTC()
	timer.UpdatedAt = timer.UpdatedAt.UTC()
	return timer, nil
}

func (s *Store) GetTimer(ctx context.Context, ownerID domain.OwnerID, timerID domain.TimerID) (domain.Timer, error) {
	return scanTimer(s.pool.QueryRow(ctx, `
		SELECT id, owner_id, session_id, name, cron_expr, next_fire_at, prompt, enabled, last_fired_at, created_at, updated_at
		FROM timers
		WHERE id = $1 AND owner_id = $2
	`, string(timerID), string(ownerID)))
}

func (s *Store) DeleteTimer(ctx context.Context, ownerID domain.OwnerID, timerID domain.TimerID) error {
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM timers WHERE id = $1 AND owner_id = $2`,
		string(timerID), string(ownerID),
	)
	if err != nil {
		return err
	}
	return requireRows(tag)
}

func (s *Store) ListTimers(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) ([]domain.Timer, error) {
	var (
		rows pgx.Rows
		err  error
	)
	if sessionID != "" {
		rows, err = s.pool.Query(ctx, `
			SELECT id, owner_id, session_id, name, cron_expr, next_fire_at, prompt, enabled, last_fired_at, created_at, updated_at
			FROM timers
			WHERE owner_id = $1 AND session_id = $2
			ORDER BY created_at ASC, id ASC
		`, string(ownerID), string(sessionID))
	} else {
		rows, err = s.pool.Query(ctx, `
			SELECT id, owner_id, session_id, name, cron_expr, next_fire_at, prompt, enabled, last_fired_at, created_at, updated_at
			FROM timers
			WHERE owner_id = $1
			ORDER BY created_at ASC, id ASC
		`, string(ownerID))
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Timer
	for rows.Next() {
		tm, err := scanTimer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, tm)
	}
	return out, rows.Err()
}

func (s *Store) ClaimDueTimers(ctx context.Context, workerID string, limit int, claimTTL time.Duration, now time.Time) ([]domain.Timer, error) {
	if strings.TrimSpace(workerID) == "" || claimTTL <= 0 {
		return nil, fmt.Errorf("%w: workerID and positive claimTTL are required", domain.ErrInvalidInput)
	}
	if limit <= 0 {
		limit = 32
	}
	nowVal := normTime(now)
	expVal := normTime(nowVal.Add(claimTTL))

	rows, err := s.pool.Query(ctx, `
		WITH due AS (
			SELECT id
			FROM timers
			WHERE enabled = TRUE
			  AND next_fire_at <= $1
			  AND (claim_expires_at IS NULL OR claim_expires_at <= $1)
			ORDER BY next_fire_at ASC, id ASC
			LIMIT $2
			FOR UPDATE SKIP LOCKED
		)
		UPDATE timers t
		SET claimed_by = $3, claim_expires_at = $4
		FROM due
		WHERE t.id = due.id
		RETURNING t.id, t.owner_id, t.session_id, t.name, t.cron_expr, t.next_fire_at, t.prompt, t.enabled, t.last_fired_at, t.created_at, t.updated_at
	`, nowVal, limit, workerID, expVal)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.Timer
	for rows.Next() {
		tm, err := scanTimer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, tm)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.SortFunc(out, func(a, b domain.Timer) int {
		if c := a.NextFireAt.Compare(b.NextFireAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out, nil
}

func (s *Store) CompleteTimerFire(ctx context.Context, timerID domain.TimerID, workerID string, firedAt, nextFireAt time.Time, enabled bool) error {
	firedVal := normTime(firedAt)
	nextVal := normTime(nextFireAt)
	tag, err := s.pool.Exec(ctx, `
		UPDATE timers
		SET last_fired_at = $1, next_fire_at = $2, enabled = $3, claimed_by = '', claim_expires_at = NULL, updated_at = $1
		WHERE id = $4 AND ($5 = '' OR claimed_by = $5)
	`, firedVal, nextVal, enabled, string(timerID), workerID)
	if err != nil {
		return err
	}
	return requireRows(tag)
}

func (s *Store) RecoverOrphans(ctx context.Context, now time.Time) (store.OrphanRecoveryResult, error) {
	nowVal := normTime(now)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return store.OrphanRecoveryResult{}, err
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `
		UPDATE session_leases
		SET holder_id = '', run_id = '', expires_at = '1970-01-01T00:00:00Z'::timestamptz
		WHERE holder_id <> '' AND expires_at <= $1
	`, nowVal); err != nil {
		return store.OrphanRecoveryResult{}, err
	}

	errDetail := domain.ErrorDetail{
		Code:    "interrupted",
		Message: "interrupted by expired session lease",
	}
	errBytes, err := json.Marshal(errDetail)
	if err != nil {
		return store.OrphanRecoveryResult{}, err
	}
	errStr := string(errBytes)

	msgRows, err := tx.Query(ctx, `
		SELECT m.id, m.session_id, m.owner_id, m.turn_id, m.seq, m.role, m.status, m.parts_json::text, m.upstream_model, m.error_json::text, m.metadata_json::text, m.created_at, m.updated_at
		FROM messages m
		WHERE m.status = 'streaming'
		  AND NOT EXISTS (
			SELECT 1 FROM session_leases sl
			WHERE sl.session_id = m.session_id AND sl.holder_id <> '' AND sl.expires_at > $1
		  )
		ORDER BY m.created_at ASC, m.seq ASC
		FOR UPDATE
	`, nowVal)
	if err != nil {
		return store.OrphanRecoveryResult{}, err
	}
	var orphanMsgs []domain.Message
	for msgRows.Next() {
		m, sErr := scanMessage(msgRows)
		if sErr != nil {
			msgRows.Close()
			return store.OrphanRecoveryResult{}, sErr
		}
		orphanMsgs = append(orphanMsgs, m)
	}
	if err := msgRows.Err(); err != nil {
		msgRows.Close()
		return store.OrphanRecoveryResult{}, err
	}
	msgRows.Close()

	var out store.OrphanRecoveryResult
	for _, m := range orphanMsgs {
		if _, err := tx.Exec(ctx, `
			UPDATE messages
			SET status = $1, error_json = $2::jsonb, updated_at = $3
			WHERE id = $4 AND session_id = $5 AND owner_id = $6
		`, string(domain.MessageStatusError), errStr, nowVal, string(m.ID), string(m.SessionID), string(m.OwnerID)); err != nil {
			return store.OrphanRecoveryResult{}, err
		}
		m.Status = domain.MessageStatusError
		cpErr := errDetail
		m.Error = &cpErr
		m.UpdatedAt = nowVal

		var highWater int64
		if err := tx.QueryRow(ctx,
			`SELECT high_water FROM sessions WHERE id = $1 AND owner_id = $2 FOR UPDATE`,
			string(m.SessionID), string(m.OwnerID),
		).Scan(&highWater); err != nil {
			return store.OrphanRecoveryResult{}, err
		}
		cursor := highWater + 1
		payload, err := json.Marshal(m)
		if err != nil {
			return store.OrphanRecoveryResult{}, err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO business_events (session_id, cursor, owner_id, event_type, payload_json, created_at)
			VALUES ($1, $2, $3, 'message.error', $4, $5)
		`, string(m.SessionID), cursor, string(m.OwnerID), payload, nowVal); err != nil {
			return store.OrphanRecoveryResult{}, err
		}
		if _, err := tx.Exec(ctx,
			`UPDATE sessions SET high_water = $1, updated_at = $2 WHERE id = $3 AND owner_id = $4`,
			cursor, nowVal, string(m.SessionID), string(m.OwnerID),
		); err != nil {
			return store.OrphanRecoveryResult{}, err
		}
		out.Messages = append(out.Messages, store.RecoveredMessage{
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

	runRows, err := tx.Query(ctx, `
		SELECT r.id, r.owner_id, r.session_id, r.trigger_event_id, r.state, r.error_json::text, r.started_at, r.updated_at, r.completed_at
		FROM runs r
		WHERE r.state NOT IN ('completed', 'failed', 'canceled')
		  AND NOT EXISTS (
			SELECT 1 FROM session_leases sl
			WHERE sl.session_id = r.session_id AND sl.holder_id <> '' AND sl.run_id = r.id AND sl.expires_at > $1
		  )
		ORDER BY r.started_at ASC, r.id ASC
		FOR UPDATE
	`, nowVal)
	if err != nil {
		return store.OrphanRecoveryResult{}, err
	}
	var orphanRuns []domain.Run
	for runRows.Next() {
		r, sErr := scanRun(runRows)
		if sErr != nil {
			runRows.Close()
			return store.OrphanRecoveryResult{}, sErr
		}
		orphanRuns = append(orphanRuns, r)
	}
	if err := runRows.Err(); err != nil {
		runRows.Close()
		return store.OrphanRecoveryResult{}, err
	}
	runRows.Close()

	for _, r := range orphanRuns {
		if _, err := tx.Exec(ctx, `
			UPDATE runs
			SET state = $1, error_json = $2::jsonb, updated_at = $3, completed_at = $3
			WHERE id = $4 AND owner_id = $5
		`, string(domain.RunFailed), errStr, nowVal, string(r.ID), string(r.OwnerID)); err != nil {
			return store.OrphanRecoveryResult{}, err
		}
		r.State = domain.RunFailed
		cpErr := errDetail
		r.Error = &cpErr
		r.UpdatedAt = nowVal
		comp := nowVal
		r.CompletedAt = &comp
		out.Runs = append(out.Runs, r)
	}

	inboxTag, err := tx.Exec(ctx, `
		UPDATE inbox_events
		SET status = 'pending', claimed_by = '', claim_expires_at = NULL
		WHERE status = 'claimed' AND claim_expires_at <= $1
	`, nowVal)
	if err != nil {
		return store.OrphanRecoveryResult{}, err
	}
	out.ReclaimedInboxEvents = int(inboxTag.RowsAffected())

	timerTag, err := tx.Exec(ctx, `
		UPDATE timers
		SET claimed_by = '', claim_expires_at = NULL
		WHERE claimed_by <> '' AND claim_expires_at <= $1
	`, nowVal)
	if err != nil {
		return store.OrphanRecoveryResult{}, err
	}
	out.ReclaimedTimers = int(timerTag.RowsAffected())

	if err := tx.Commit(ctx); err != nil {
		return store.OrphanRecoveryResult{}, err
	}
	return out, nil
}

func (s *Store) CreateApproval(ctx context.Context, approval domain.Approval) (domain.Approval, error) {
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
	defer tx.Rollback(ctx)

	if err := ensureSessionOwnedTx(ctx, tx, approval.OwnerID, approval.SessionID); err != nil {
		return domain.Approval{}, err
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO approvals (
			id, owner_id, session_id, run_id, message_id, tool_call_id, tool_name,
			action_summary, arguments_json, arguments_hash, requester_actor,
			status, replaced_by, decided_by, decided_at, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, NULL, '', NULL, $13, $13)
	`, string(approval.ID), string(approval.OwnerID), string(approval.SessionID),
		string(approval.RunID), string(approval.MessageID), approval.ToolCallID, approval.ToolName,
		approval.ActionSummary, approval.ArgumentsJSON, approval.ArgumentsHash, string(approval.RequesterActor),
		string(approval.Status), now); err != nil {
		return domain.Approval{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Approval{}, err
	}
	return approval, nil
}

func (s *Store) GetApproval(ctx context.Context, ownerID domain.OwnerID, approvalID domain.ApprovalID) (domain.Approval, error) {
	return scanApproval(s.pool.QueryRow(ctx, `
		SELECT id, owner_id, session_id, run_id, message_id, tool_call_id, tool_name,
		       action_summary, arguments_json, arguments_hash, requester_actor,
		       status, replaced_by, decided_by, decided_at, created_at, updated_at
		FROM approvals
		WHERE id = $1 AND owner_id = $2
	`, string(approvalID), string(ownerID)))
}

func (s *Store) ListApprovals(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) ([]domain.Approval, error) {
	var (
		rows pgx.Rows
		err  error
	)
	if sessionID != "" {
		rows, err = s.pool.Query(ctx, `
			SELECT id, owner_id, session_id, run_id, message_id, tool_call_id, tool_name,
			       action_summary, arguments_json, arguments_hash, requester_actor,
			       status, replaced_by, decided_by, decided_at, created_at, updated_at
			FROM approvals
			WHERE owner_id = $1 AND session_id = $2
			ORDER BY created_at ASC, id ASC
		`, string(ownerID), string(sessionID))
	} else {
		rows, err = s.pool.Query(ctx, `
			SELECT id, owner_id, session_id, run_id, message_id, tool_call_id, tool_name,
			       action_summary, arguments_json, arguments_hash, requester_actor,
			       status, replaced_by, decided_by, decided_at, created_at, updated_at
			FROM approvals
			WHERE owner_id = $1
			ORDER BY created_at ASC, id ASC
		`, string(ownerID))
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Approval
	for rows.Next() {
		ap, err := scanApproval(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ap)
	}
	return out, rows.Err()
}

func (s *Store) DecideApproval(ctx context.Context, ownerID domain.OwnerID, approvalID domain.ApprovalID, status domain.ApprovalStatus, decidedBy domain.ActorID, now time.Time) (domain.Approval, error) {
	if status == domain.ApprovalInvalidated {
		return domain.Approval{}, domain.ErrInvalidTransition
	}
	nowVal := normTime(now)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Approval{}, err
	}
	defer tx.Rollback(ctx)

	cur, err := scanApproval(tx.QueryRow(ctx, `
		SELECT id, owner_id, session_id, run_id, message_id, tool_call_id, tool_name,
		       action_summary, arguments_json, arguments_hash, requester_actor,
		       status, replaced_by, decided_by, decided_at, created_at, updated_at
		FROM approvals
		WHERE id = $1 AND owner_id = $2
		FOR UPDATE
	`, string(approvalID), string(ownerID)))
	if err != nil {
		return domain.Approval{}, err
	}
	if !domain.CanTransitionApproval(cur.Status, status) {
		return domain.Approval{}, domain.ErrInvalidTransition
	}
	if cur.Status == domain.ApprovalPending {
		cur.DecidedBy = decidedBy
		cur.DecidedAt = &nowVal
	}

	if _, err := tx.Exec(ctx, `
		UPDATE approvals
		SET status = $1, decided_by = $2, decided_at = $3, updated_at = $4
		WHERE id = $5 AND owner_id = $6
	`, string(status), string(cur.DecidedBy), cur.DecidedAt, nowVal, string(approvalID), string(ownerID)); err != nil {
		return domain.Approval{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Approval{}, err
	}
	cur.Status = status
	cur.UpdatedAt = nowVal
	return cur, nil
}

func (s *Store) InvalidateAndReplaceApproval(ctx context.Context, ownerID domain.OwnerID, oldApprovalID domain.ApprovalID, replacement domain.Approval, now time.Time) (domain.Approval, domain.Approval, error) {
	nowVal := normTime(now)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.Approval{}, domain.Approval{}, err
	}
	defer tx.Rollback(ctx)

	oldCard, err := scanApproval(tx.QueryRow(ctx, `
		SELECT id, owner_id, session_id, run_id, message_id, tool_call_id, tool_name,
		       action_summary, arguments_json, arguments_hash, requester_actor,
		       status, replaced_by, decided_by, decided_at, created_at, updated_at
		FROM approvals
		WHERE id = $1 AND owner_id = $2
		FOR UPDATE
	`, string(oldApprovalID), string(ownerID)))
	if err != nil {
		return domain.Approval{}, domain.Approval{}, err
	}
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

	if _, err := tx.Exec(ctx, `
		INSERT INTO approvals (
			id, owner_id, session_id, run_id, message_id, tool_call_id, tool_name,
			action_summary, arguments_json, arguments_hash, requester_actor,
			status, replaced_by, decided_by, decided_at, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, NULL, '', NULL, $13, $13)
	`, string(replacement.ID), string(replacement.OwnerID), string(replacement.SessionID),
		string(replacement.RunID), string(replacement.MessageID), replacement.ToolCallID, replacement.ToolName,
		replacement.ActionSummary, replacement.ArgumentsJSON, replacement.ArgumentsHash, string(replacement.RequesterActor),
		string(replacement.Status), nowVal); err != nil {
		return domain.Approval{}, domain.Approval{}, err
	}

	if _, err := tx.Exec(ctx, `
		UPDATE approvals
		SET status = $1, replaced_by = $2, updated_at = $3
		WHERE id = $4 AND owner_id = $5
	`, string(domain.ApprovalInvalidated), string(replacement.ID), nowVal, string(oldApprovalID), string(ownerID)); err != nil {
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

func (s *Store) UpsertHandTask(ctx context.Context, task domain.HandTask) (domain.HandTask, error) {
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
	defer tx.Rollback(ctx)

	if err := ensureSessionOwnedTx(ctx, tx, task.OwnerID, task.SessionID); err != nil {
		return domain.HandTask{}, err
	}

	err = tx.QueryRow(ctx, `
		INSERT INTO hand_tasks (
			id, owner_id, session_id, run_id, slot, driver, external_task_id,
			last_cursor, status, summary, result_json, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $12)
		ON CONFLICT (id) DO UPDATE SET
			run_id = EXCLUDED.run_id,
			slot = EXCLUDED.slot,
			driver = EXCLUDED.driver,
			external_task_id = EXCLUDED.external_task_id,
			last_cursor = EXCLUDED.last_cursor,
			status = EXCLUDED.status,
			summary = EXCLUDED.summary,
			result_json = EXCLUDED.result_json,
			updated_at = EXCLUDED.updated_at
		WHERE hand_tasks.owner_id = EXCLUDED.owner_id AND hand_tasks.session_id = EXCLUDED.session_id
		RETURNING created_at, updated_at
	`, string(task.ID), string(task.OwnerID), string(task.SessionID), string(task.RunID),
		task.Slot, task.Driver, task.ExternalTaskID, task.LastCursor, string(task.Status),
		task.Summary, task.ResultJSON, now).Scan(&task.CreatedAt, &task.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.HandTask{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.HandTask{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.HandTask{}, err
	}
	task.CreatedAt = task.CreatedAt.UTC()
	task.UpdatedAt = task.UpdatedAt.UTC()
	return task, nil
}

func (s *Store) GetHandTask(ctx context.Context, ownerID domain.OwnerID, taskID domain.HandTaskID) (domain.HandTask, error) {
	return scanHandTask(s.pool.QueryRow(ctx, `
		SELECT id, owner_id, session_id, run_id, slot, driver, external_task_id,
		       last_cursor, status, summary, result_json, created_at, updated_at
		FROM hand_tasks
		WHERE id = $1 AND owner_id = $2
	`, string(taskID), string(ownerID)))
}

func (s *Store) ListHandTasks(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) ([]domain.HandTask, error) {
	var (
		rows pgx.Rows
		err  error
	)
	if sessionID != "" {
		rows, err = s.pool.Query(ctx, `
			SELECT id, owner_id, session_id, run_id, slot, driver, external_task_id,
			       last_cursor, status, summary, result_json, created_at, updated_at
			FROM hand_tasks
			WHERE owner_id = $1 AND session_id = $2
			ORDER BY created_at ASC, id ASC
		`, string(ownerID), string(sessionID))
	} else {
		rows, err = s.pool.Query(ctx, `
			SELECT id, owner_id, session_id, run_id, slot, driver, external_task_id,
			       last_cursor, status, summary, result_json, created_at, updated_at
			FROM hand_tasks
			WHERE owner_id = $1
			ORDER BY created_at ASC, id ASC
		`, string(ownerID))
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.HandTask
	for rows.Next() {
		ht, err := scanHandTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ht)
	}
	return out, rows.Err()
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

func requireRows(tag pgconn.CommandTag) error {
	if tag.RowsAffected() == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func isPGForeignKey(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

func isPGUnique(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func ensureAgentOwnedTx(ctx context.Context, tx pgx.Tx, ownerID domain.OwnerID, agentID domain.AgentID) error {
	var one int
	err := tx.QueryRow(ctx, `SELECT 1 FROM agents WHERE id = $1 AND owner_id = $2`, string(agentID), string(ownerID)).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrNotFound
	}
	return err
}

func ensureSessionOwnedTx(ctx context.Context, tx pgx.Tx, ownerID domain.OwnerID, sessionID domain.SessionID) error {
	var one int
	err := tx.QueryRow(ctx, `SELECT 1 FROM sessions WHERE id = $1 AND owner_id = $2`, string(sessionID), string(ownerID)).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrNotFound
	}
	return err
}

func getMessageTx(ctx context.Context, tx pgx.Tx, ownerID domain.OwnerID, sessionID domain.SessionID, messageID domain.MessageID) (domain.Message, error) {
	return scanMessage(tx.QueryRow(ctx, `
		SELECT id, session_id, owner_id, turn_id, seq, role, status, parts_json::text, upstream_model, error_json::text, metadata_json::text, created_at, updated_at
		FROM messages
		WHERE id = $1 AND session_id = $2 AND owner_id = $3
	`, string(messageID), string(sessionID), string(ownerID)))
}

func scanModelEndpoint(r rowScanner) (domain.ModelEndpoint, error) {
	var ep domain.ModelEndpoint
	var headersJSON string
	err := r.Scan(
		&ep.OwnerID, &ep.ID, &ep.Label, &ep.Dialect, &ep.BaseURL, &ep.APIKeySecretID,
		&headersJSON, &ep.SessionHeaderName, &ep.AllowPlainHTTP, &ep.CreatedAt, &ep.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ModelEndpoint{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.ModelEndpoint{}, err
	}
	headers, err := unmarshalStringMap(headersJSON)
	if err != nil {
		return domain.ModelEndpoint{}, err
	}
	ep.StaticHeaders = headers
	ep.CreatedAt = ep.CreatedAt.UTC()
	ep.UpdatedAt = ep.UpdatedAt.UTC()
	return ep, nil
}

func scanAgent(r rowScanner) (domain.Agent, error) {
	var a domain.Agent
	err := r.Scan(&a.ID, &a.OwnerID, &a.Name, &a.Instructions, &a.DefaultModelID, &a.SandboxDriver, &a.CodingDriver, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Agent{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Agent{}, err
	}
	a.CreatedAt = a.CreatedAt.UTC()
	a.UpdatedAt = a.UpdatedAt.UTC()
	return a, nil
}

func scanSession(r rowScanner) (domain.Session, error) {
	var sess domain.Session
	var taintsRaw string
	err := r.Scan(
		&sess.ID, &sess.OwnerID, &sess.AgentID, &sess.IsDefault, &taintsRaw,
		&sess.ActiveCheckpointSeq, &sess.HighWater, &sess.CreatedAt, &sess.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Session{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Session{}, err
	}
	sess.Taints = domain.ParseTaintSet(taintsRaw)
	sess.CreatedAt = sess.CreatedAt.UTC()
	sess.UpdatedAt = sess.UpdatedAt.UTC()
	return sess, nil
}

func scanMessage(r rowScanner) (domain.Message, error) {
	var m domain.Message
	var partsJSON, metaJSON string
	var errJSON sql.NullString
	err := r.Scan(
		&m.ID, &m.SessionID, &m.OwnerID, &m.TurnID, &m.Seq, &m.Role, &m.Status,
		&partsJSON, &m.UpstreamModel, &errJSON, &metaJSON, &m.CreatedAt, &m.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Message{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Message{}, err
	}
	if err := json.Unmarshal([]byte(partsJSON), &m.Parts); err != nil {
		return domain.Message{}, err
	}
	if errJSON.Valid && errJSON.String != "" {
		var ed domain.ErrorDetail
		if err := json.Unmarshal([]byte(errJSON.String), &ed); err != nil {
			return domain.Message{}, err
		}
		m.Error = &ed
	}
	meta, err := unmarshalStringMap(metaJSON)
	if err != nil {
		return domain.Message{}, err
	}
	m.Metadata = meta
	m.CreatedAt = m.CreatedAt.UTC()
	m.UpdatedAt = m.UpdatedAt.UTC()
	return m, nil
}

func scanBusinessEventRow(r rowScanner, evt *domain.BusinessEvent) error {
	var payload []byte
	if err := r.Scan(&evt.Cursor, &evt.SessionID, &evt.OwnerID, &evt.EventType, &payload, &evt.CreatedAt); err != nil {
		return err
	}
	evt.PayloadJSON = append([]byte(nil), payload...)
	evt.CreatedAt = evt.CreatedAt.UTC()
	return nil
}

func scanInboxEventRow(r rowScanner, evt *domain.InboxEvent) error {
	var payload []byte
	var claimExp *time.Time
	if err := r.Scan(
		&evt.ID, &evt.OwnerID, &evt.SessionID, &evt.Kind, &evt.DedupKey,
		&payload, &evt.Status, &evt.AvailableAt, &evt.ClaimedBy, &claimExp, &evt.CreatedAt,
	); err != nil {
		return err
	}
	evt.PayloadJSON = append([]byte(nil), payload...)
	evt.AvailableAt = evt.AvailableAt.UTC()
	evt.CreatedAt = evt.CreatedAt.UTC()
	if claimExp != nil {
		utc := claimExp.UTC()
		evt.ClaimExpiresAt = &utc
	}
	return nil
}

func scanRun(r rowScanner) (domain.Run, error) {
	var run domain.Run
	var errJSON sql.NullString
	var completedAt *time.Time
	err := r.Scan(
		&run.ID, &run.OwnerID, &run.SessionID, &run.TriggerEventID, &run.State,
		&errJSON, &run.StartedAt, &run.UpdatedAt, &completedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Run{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Run{}, err
	}
	if errJSON.Valid && errJSON.String != "" {
		var ed domain.ErrorDetail
		if err := json.Unmarshal([]byte(errJSON.String), &ed); err != nil {
			return domain.Run{}, err
		}
		run.Error = &ed
	}
	run.StartedAt = run.StartedAt.UTC()
	run.UpdatedAt = run.UpdatedAt.UTC()
	if completedAt != nil {
		utc := completedAt.UTC()
		run.CompletedAt = &utc
	}
	return run, nil
}

func scanTimer(r rowScanner) (domain.Timer, error) {
	var tm domain.Timer
	var lastFired *time.Time
	err := r.Scan(
		&tm.ID, &tm.OwnerID, &tm.SessionID, &tm.Name, &tm.CronExpr,
		&tm.NextFireAt, &tm.Prompt, &tm.Enabled, &lastFired, &tm.CreatedAt, &tm.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Timer{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Timer{}, err
	}
	tm.NextFireAt = tm.NextFireAt.UTC()
	tm.CreatedAt = tm.CreatedAt.UTC()
	tm.UpdatedAt = tm.UpdatedAt.UTC()
	if lastFired != nil {
		utc := lastFired.UTC()
		tm.LastFiredAt = &utc
	}
	return tm, nil
}

func scanApproval(r rowScanner) (domain.Approval, error) {
	var ap domain.Approval
	var repl sql.NullString
	var decidedAt *time.Time
	err := r.Scan(
		&ap.ID, &ap.OwnerID, &ap.SessionID, &ap.RunID, &ap.MessageID, &ap.ToolCallID, &ap.ToolName,
		&ap.ActionSummary, &ap.ArgumentsJSON, &ap.ArgumentsHash, &ap.RequesterActor,
		&ap.Status, &repl, &ap.DecidedBy, &decidedAt, &ap.CreatedAt, &ap.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Approval{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Approval{}, err
	}
	if repl.Valid && repl.String != "" {
		id := domain.ApprovalID(repl.String)
		ap.ReplacedBy = &id
	}
	if decidedAt != nil {
		utc := decidedAt.UTC()
		ap.DecidedAt = &utc
	}
	ap.CreatedAt = ap.CreatedAt.UTC()
	ap.UpdatedAt = ap.UpdatedAt.UTC()
	return ap, nil
}

func scanHandTask(r rowScanner) (domain.HandTask, error) {
	var ht domain.HandTask
	err := r.Scan(
		&ht.ID, &ht.OwnerID, &ht.SessionID, &ht.RunID, &ht.Slot, &ht.Driver, &ht.ExternalTaskID,
		&ht.LastCursor, &ht.Status, &ht.Summary, &ht.ResultJSON, &ht.CreatedAt, &ht.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.HandTask{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.HandTask{}, err
	}
	ht.CreatedAt = ht.CreatedAt.UTC()
	ht.UpdatedAt = ht.UpdatedAt.UTC()
	return ht, nil
}
