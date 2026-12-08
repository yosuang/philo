package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/store"
)

func (s *Store) ClaimSessionLease(ctx context.Context, sessionID domain.SessionID, holderID string, runID domain.RunID, ttl time.Duration, now time.Time) (domain.SessionLease, error) {
	if sessionID == "" || strings.TrimSpace(holderID) == "" || ttl <= 0 {
		return domain.SessionLease{}, fmt.Errorf("%w: sessionID, holderID, and positive ttl are required", domain.ErrInvalidInput)
	}
	nowVal := normTime(now)
	expVal := normTime(nowVal.Add(ttl))

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.SessionLease{}, err
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM sessions WHERE id = ?`, string(sessionID)).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
		return domain.SessionLease{}, domain.ErrNotFound
	} else if err != nil {
		return domain.SessionLease{}, err
	}

	var lease domain.SessionLease
	var expNs int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO session_leases (session_id, holder_id, run_id, expires_at, epoch)
		VALUES (?, ?, ?, ?, 1)
		ON CONFLICT (session_id) DO UPDATE SET
			holder_id = excluded.holder_id,
			run_id = excluded.run_id,
			expires_at = excluded.expires_at,
			epoch = session_leases.epoch + 1
		WHERE session_leases.expires_at <= ? OR session_leases.holder_id = excluded.holder_id
		RETURNING session_id, holder_id, run_id, expires_at, epoch
	`, string(sessionID), holderID, string(runID), toNanos(expVal), toNanos(nowVal)).Scan(
		&lease.SessionID, &lease.HolderID, &lease.RunID, &expNs, &lease.Epoch,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.SessionLease{}, domain.ErrLeaseHeld
	}
	if err != nil {
		return domain.SessionLease{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.SessionLease{}, err
	}
	lease.ExpiresAt = fromNanos(expNs)
	return lease, nil
}

func (s *Store) RenewSessionLease(ctx context.Context, sessionID domain.SessionID, holderID string, epoch int64, ttl time.Duration, now time.Time) (domain.SessionLease, error) {
	if sessionID == "" || strings.TrimSpace(holderID) == "" || ttl <= 0 {
		return domain.SessionLease{}, fmt.Errorf("%w: sessionID, holderID, and positive ttl are required", domain.ErrInvalidInput)
	}
	nowVal := normTime(now)
	expVal := normTime(nowVal.Add(ttl))

	var lease domain.SessionLease
	var expNs int64
	err := s.writer.QueryRowContext(ctx, `
		UPDATE session_leases
		SET expires_at = ?
		WHERE session_id = ? AND holder_id = ? AND epoch = ? AND expires_at > ?
		RETURNING session_id, holder_id, run_id, expires_at, epoch
	`, toNanos(expVal), string(sessionID), holderID, epoch, toNanos(nowVal)).Scan(
		&lease.SessionID, &lease.HolderID, &lease.RunID, &expNs, &lease.Epoch,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.SessionLease{}, domain.ErrLeaseHeld
	}
	if err != nil {
		return domain.SessionLease{}, err
	}
	lease.ExpiresAt = fromNanos(expNs)
	return lease, nil
}

func (s *Store) ReleaseSessionLease(ctx context.Context, sessionID domain.SessionID, holderID string, epoch int64) error {
	res, err := s.writer.ExecContext(ctx, `
		UPDATE session_leases
		SET holder_id = '', run_id = '', expires_at = 0
		WHERE session_id = ? AND holder_id = ? AND epoch = ?
	`, string(sessionID), holderID, epoch)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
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

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Run{}, err
	}
	defer tx.Rollback()

	if err := ensureSessionOwnedTx(ctx, tx, run.OwnerID, run.SessionID); err != nil {
		return domain.Run{}, err
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO runs (id, owner_id, session_id, trigger_event_id, state, error_json, started_at, updated_at, completed_at)
		VALUES (?, ?, ?, ?, ?, NULL, ?, ?, NULL)
	`, string(run.ID), string(run.OwnerID), string(run.SessionID), string(run.TriggerEventID),
		string(run.State), toNanos(now), toNanos(now)); err != nil {
		if isConstraintErr(err) {
			return domain.Run{}, domain.ErrConflict
		}
		return domain.Run{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Run{}, err
	}
	return run, nil
}

func (s *Store) TransitionRunState(ctx context.Context, ownerID domain.OwnerID, runID domain.RunID, to domain.RunState, errDetail *domain.ErrorDetail, now time.Time) (domain.Run, error) {
	nowVal := normTime(now)
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Run{}, err
	}
	defer tx.Rollback()

	run, err := scanRun(tx.QueryRowContext(ctx, `
		SELECT id, owner_id, session_id, trigger_event_id, state, error_json, started_at, updated_at, completed_at
		FROM runs
		WHERE id = ? AND owner_id = ?
	`, string(runID), string(ownerID)))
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
		run.CompletedAt = &nowVal
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE runs
		SET state = ?, error_json = ?, updated_at = ?, completed_at = ?
		WHERE id = ? AND owner_id = ?
	`, string(to), errJSON, toNanos(nowVal), compNs, string(runID), string(ownerID)); err != nil {
		return domain.Run{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Run{}, err
	}
	run.State = to
	run.UpdatedAt = nowVal
	return run, nil
}

func (s *Store) GetRun(ctx context.Context, ownerID domain.OwnerID, runID domain.RunID) (domain.Run, error) {
	return scanRun(s.reader.QueryRowContext(ctx, `
		SELECT id, owner_id, session_id, trigger_event_id, state, error_json, started_at, updated_at, completed_at
		FROM runs
		WHERE id = ? AND owner_id = ?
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

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.InboxEvent{}, err
	}
	defer tx.Rollback()

	if err := ensureSessionOwnedTx(ctx, tx, evt.OwnerID, evt.SessionID); err != nil {
		return domain.InboxEvent{}, err
	}

	if evt.DedupKey != "" {
		res, err := tx.ExecContext(ctx, `
			INSERT INTO inbox_events (id, owner_id, session_id, kind, dedup_key, payload_json, status, available_at, claimed_by, claim_expires_at, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, '', NULL, ?)
			ON CONFLICT (session_id, dedup_key) WHERE dedup_key <> '' DO NOTHING
		`, string(evt.ID), string(evt.OwnerID), string(evt.SessionID), evt.Kind, evt.DedupKey,
			evt.PayloadJSON, string(evt.Status), toNanos(evt.AvailableAt), toNanos(evt.CreatedAt))
		if err != nil {
			return domain.InboxEvent{}, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return domain.InboxEvent{}, err
		}
		if n == 0 {
			var existing domain.InboxEvent
			if err := scanInboxEventRow(tx.QueryRowContext(ctx, `
				SELECT id, owner_id, session_id, kind, dedup_key, payload_json, status, available_at, claimed_by, claim_expires_at, created_at
				FROM inbox_events
				WHERE session_id = ? AND dedup_key = ?
			`, string(evt.SessionID), evt.DedupKey), &existing); err != nil {
				return domain.InboxEvent{}, err
			}
			if err := tx.Commit(); err != nil {
				return domain.InboxEvent{}, err
			}
			return existing, nil
		}
	} else {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO inbox_events (id, owner_id, session_id, kind, dedup_key, payload_json, status, available_at, claimed_by, claim_expires_at, created_at)
			VALUES (?, ?, ?, ?, '', ?, ?, ?, '', NULL, ?)
		`, string(evt.ID), string(evt.OwnerID), string(evt.SessionID), evt.Kind,
			evt.PayloadJSON, string(evt.Status), toNanos(evt.AvailableAt), toNanos(evt.CreatedAt)); err != nil {
			return domain.InboxEvent{}, err
		}
	}

	if err := tx.Commit(); err != nil {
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

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `
		SELECT id, owner_id, session_id, kind, dedup_key, payload_json, status, available_at, claimed_by, claim_expires_at, created_at
		FROM inbox_events
		WHERE status <> 'completed'
		  AND available_at <= ?
		  AND (status = 'pending' OR claim_expires_at <= ?)
		ORDER BY available_at ASC, created_at ASC, id ASC
		LIMIT ?
	`, toNanos(nowVal), toNanos(nowVal), limit)
	if err != nil {
		return nil, err
	}
	var claimed []domain.InboxEvent
	for rows.Next() {
		var evt domain.InboxEvent
		if err := scanInboxEventRow(rows, &evt); err != nil {
			rows.Close()
			return nil, err
		}
		claimed = append(claimed, evt)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	expNs := toNanos(expVal)
	for i := range claimed {
		if _, err := tx.ExecContext(ctx, `
			UPDATE inbox_events
			SET status = 'claimed', claimed_by = ?, claim_expires_at = ?
			WHERE id = ?
		`, workerID, expNs, string(claimed[i].ID)); err != nil {
			return nil, err
		}
		claimed[i].Status = domain.InboxClaimed
		claimed[i].ClaimedBy = workerID
		cpExp := expVal
		claimed[i].ClaimExpiresAt = &cpExp
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return claimed, nil
}

func (s *Store) ReleaseInboxEvent(ctx context.Context, eventID domain.InboxEventID, workerID string, availableAt time.Time) error {
	availVal := normTime(availableAt)
	res, err := s.writer.ExecContext(ctx, `
		UPDATE inbox_events
		SET status = 'pending', claimed_by = '', claim_expires_at = NULL, available_at = ?
		WHERE id = ? AND status <> 'completed' AND (? = '' OR claimed_by = ?)
	`, toNanos(availVal), string(eventID), workerID, workerID)
	if err != nil {
		return err
	}
	return requireRowsAffected(res)
}

func (s *Store) CompleteInboxEvent(ctx context.Context, eventID domain.InboxEventID, workerID string) error {
	res, err := s.writer.ExecContext(ctx, `
		UPDATE inbox_events
		SET status = 'completed', claim_expires_at = NULL
		WHERE id = ? AND (status = 'completed' OR ? = '' OR claimed_by = ?)
	`, string(eventID), workerID, workerID)
	if err != nil {
		return err
	}
	return requireRowsAffected(res)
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

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Timer{}, err
	}
	defer tx.Rollback()

	if err := ensureSessionOwnedTx(ctx, tx, timer.OwnerID, timer.SessionID); err != nil {
		return domain.Timer{}, err
	}

	var createdNs, updatedNs int64
	var lastFiredNs sql.NullInt64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO timers (id, owner_id, session_id, name, cron_expr, next_fire_at, prompt, enabled, last_fired_at, claimed_by, claim_expires_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULL, '', NULL, ?, ?)
		ON CONFLICT (id) DO UPDATE SET
			name = excluded.name,
			cron_expr = excluded.cron_expr,
			next_fire_at = excluded.next_fire_at,
			prompt = excluded.prompt,
			enabled = excluded.enabled,
			updated_at = excluded.updated_at
		WHERE timers.owner_id = excluded.owner_id AND timers.session_id = excluded.session_id
		RETURNING last_fired_at, created_at, updated_at
	`, string(timer.ID), string(timer.OwnerID), string(timer.SessionID), timer.Name, timer.CronExpr,
		toNanos(timer.NextFireAt), timer.Prompt, boolToInt(timer.Enabled), toNanos(now), toNanos(now)).Scan(
		&lastFiredNs, &createdNs, &updatedNs,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Timer{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Timer{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Timer{}, err
	}
	if lastFiredNs.Valid {
		t := fromNanos(lastFiredNs.Int64)
		timer.LastFiredAt = &t
	}
	timer.CreatedAt = fromNanos(createdNs)
	timer.UpdatedAt = fromNanos(updatedNs)
	return timer, nil
}

func (s *Store) GetTimer(ctx context.Context, ownerID domain.OwnerID, timerID domain.TimerID) (domain.Timer, error) {
	return scanTimer(s.reader.QueryRowContext(ctx, `
		SELECT id, owner_id, session_id, name, cron_expr, next_fire_at, prompt, enabled, last_fired_at, created_at, updated_at
		FROM timers
		WHERE id = ? AND owner_id = ?
	`, string(timerID), string(ownerID)))
}

func (s *Store) DeleteTimer(ctx context.Context, ownerID domain.OwnerID, timerID domain.TimerID) error {
	res, err := s.writer.ExecContext(ctx,
		`DELETE FROM timers WHERE id = ? AND owner_id = ?`,
		string(timerID), string(ownerID),
	)
	if err != nil {
		return err
	}
	return requireRowsAffected(res)
}

func (s *Store) ListTimers(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) ([]domain.Timer, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if sessionID != "" {
		rows, err = s.reader.QueryContext(ctx, `
			SELECT id, owner_id, session_id, name, cron_expr, next_fire_at, prompt, enabled, last_fired_at, created_at, updated_at
			FROM timers
			WHERE owner_id = ? AND session_id = ?
			ORDER BY created_at ASC, id ASC
		`, string(ownerID), string(sessionID))
	} else {
		rows, err = s.reader.QueryContext(ctx, `
			SELECT id, owner_id, session_id, name, cron_expr, next_fire_at, prompt, enabled, last_fired_at, created_at, updated_at
			FROM timers
			WHERE owner_id = ?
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

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `
		SELECT id, owner_id, session_id, name, cron_expr, next_fire_at, prompt, enabled, last_fired_at, created_at, updated_at
		FROM timers
		WHERE enabled = 1
		  AND next_fire_at <= ?
		  AND (claim_expires_at IS NULL OR claim_expires_at <= ?)
		ORDER BY next_fire_at ASC, id ASC
		LIMIT ?
	`, toNanos(nowVal), toNanos(nowVal), limit)
	if err != nil {
		return nil, err
	}
	var claimed []domain.Timer
	for rows.Next() {
		tm, err := scanTimer(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		claimed = append(claimed, tm)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	expNs := toNanos(expVal)
	for _, tm := range claimed {
		if _, err := tx.ExecContext(ctx, `
			UPDATE timers
			SET claimed_by = ?, claim_expires_at = ?
			WHERE id = ?
		`, workerID, expNs, string(tm.ID)); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return claimed, nil
}

func (s *Store) CompleteTimerFire(ctx context.Context, timerID domain.TimerID, workerID string, firedAt, nextFireAt time.Time, enabled bool) error {
	firedVal := normTime(firedAt)
	nextVal := normTime(nextFireAt)
	res, err := s.writer.ExecContext(ctx, `
		UPDATE timers
		SET last_fired_at = ?, next_fire_at = ?, enabled = ?, claimed_by = '', claim_expires_at = NULL, updated_at = ?
		WHERE id = ? AND (? = '' OR claimed_by = ?)
	`, toNanos(firedVal), toNanos(nextVal), boolToInt(enabled), toNanos(firedVal), string(timerID), workerID, workerID)
	if err != nil {
		return err
	}
	return requireRowsAffected(res)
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

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Approval{}, err
	}
	defer tx.Rollback()

	if err := ensureSessionOwnedTx(ctx, tx, approval.OwnerID, approval.SessionID); err != nil {
		return domain.Approval{}, err
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO approvals (
			id, owner_id, session_id, run_id, message_id, tool_call_id, tool_name,
			action_summary, arguments_json, arguments_hash, requester_actor,
			status, replaced_by, decided_by, decided_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, '', NULL, ?, ?)
	`, string(approval.ID), string(approval.OwnerID), string(approval.SessionID),
		string(approval.RunID), string(approval.MessageID), approval.ToolCallID, approval.ToolName,
		approval.ActionSummary, approval.ArgumentsJSON, approval.ArgumentsHash, string(approval.RequesterActor),
		string(approval.Status), toNanos(now), toNanos(now)); err != nil {
		return domain.Approval{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Approval{}, err
	}
	return approval, nil
}

func (s *Store) GetApproval(ctx context.Context, ownerID domain.OwnerID, approvalID domain.ApprovalID) (domain.Approval, error) {
	return scanApproval(s.reader.QueryRowContext(ctx, `
		SELECT id, owner_id, session_id, run_id, message_id, tool_call_id, tool_name,
		       action_summary, arguments_json, arguments_hash, requester_actor,
		       status, replaced_by, decided_by, decided_at, created_at, updated_at
		FROM approvals
		WHERE id = ? AND owner_id = ?
	`, string(approvalID), string(ownerID)))
}

func (s *Store) ListApprovals(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) ([]domain.Approval, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if sessionID != "" {
		rows, err = s.reader.QueryContext(ctx, `
			SELECT id, owner_id, session_id, run_id, message_id, tool_call_id, tool_name,
			       action_summary, arguments_json, arguments_hash, requester_actor,
			       status, replaced_by, decided_by, decided_at, created_at, updated_at
			FROM approvals
			WHERE owner_id = ? AND session_id = ?
			ORDER BY created_at ASC, id ASC
		`, string(ownerID), string(sessionID))
	} else {
		rows, err = s.reader.QueryContext(ctx, `
			SELECT id, owner_id, session_id, run_id, message_id, tool_call_id, tool_name,
			       action_summary, arguments_json, arguments_hash, requester_actor,
			       status, replaced_by, decided_by, decided_at, created_at, updated_at
			FROM approvals
			WHERE owner_id = ?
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
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Approval{}, err
	}
	defer tx.Rollback()

	cur, err := scanApproval(tx.QueryRowContext(ctx, `
		SELECT id, owner_id, session_id, run_id, message_id, tool_call_id, tool_name,
		       action_summary, arguments_json, arguments_hash, requester_actor,
		       status, replaced_by, decided_by, decided_at, created_at, updated_at
		FROM approvals
		WHERE id = ? AND owner_id = ?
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
	var decidedNs sql.NullInt64
	if cur.DecidedAt != nil {
		decidedNs = sql.NullInt64{Int64: toNanos(*cur.DecidedAt), Valid: true}
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE approvals
		SET status = ?, decided_by = ?, decided_at = ?, updated_at = ?
		WHERE id = ? AND owner_id = ?
	`, string(status), string(cur.DecidedBy), decidedNs, toNanos(nowVal), string(approvalID), string(ownerID)); err != nil {
		return domain.Approval{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Approval{}, err
	}
	cur.Status = status
	cur.UpdatedAt = nowVal
	return cur, nil
}

func (s *Store) InvalidateAndReplaceApproval(ctx context.Context, ownerID domain.OwnerID, oldApprovalID domain.ApprovalID, replacement domain.Approval, now time.Time) (domain.Approval, domain.Approval, error) {
	nowVal := normTime(now)
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.Approval{}, domain.Approval{}, err
	}
	defer tx.Rollback()

	oldCard, err := scanApproval(tx.QueryRowContext(ctx, `
		SELECT id, owner_id, session_id, run_id, message_id, tool_call_id, tool_name,
		       action_summary, arguments_json, arguments_hash, requester_actor,
		       status, replaced_by, decided_by, decided_at, created_at, updated_at
		FROM approvals
		WHERE id = ? AND owner_id = ?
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

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO approvals (
			id, owner_id, session_id, run_id, message_id, tool_call_id, tool_name,
			action_summary, arguments_json, arguments_hash, requester_actor,
			status, replaced_by, decided_by, decided_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, '', NULL, ?, ?)
	`, string(replacement.ID), string(replacement.OwnerID), string(replacement.SessionID),
		string(replacement.RunID), string(replacement.MessageID), replacement.ToolCallID, replacement.ToolName,
		replacement.ActionSummary, replacement.ArgumentsJSON, replacement.ArgumentsHash, string(replacement.RequesterActor),
		string(replacement.Status), toNanos(nowVal), toNanos(nowVal)); err != nil {
		return domain.Approval{}, domain.Approval{}, err
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE approvals
		SET status = ?, replaced_by = ?, updated_at = ?
		WHERE id = ? AND owner_id = ?
	`, string(domain.ApprovalInvalidated), string(replacement.ID), toNanos(nowVal), string(oldApprovalID), string(ownerID)); err != nil {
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

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.HandTask{}, err
	}
	defer tx.Rollback()

	if err := ensureSessionOwnedTx(ctx, tx, task.OwnerID, task.SessionID); err != nil {
		return domain.HandTask{}, err
	}

	var createdNs, updatedNs int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO hand_tasks (
			id, owner_id, session_id, run_id, slot, driver, external_task_id,
			last_cursor, status, summary, result_json, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET
			run_id = excluded.run_id,
			slot = excluded.slot,
			driver = excluded.driver,
			external_task_id = excluded.external_task_id,
			last_cursor = excluded.last_cursor,
			status = excluded.status,
			summary = excluded.summary,
			result_json = excluded.result_json,
			updated_at = excluded.updated_at
		WHERE hand_tasks.owner_id = excluded.owner_id AND hand_tasks.session_id = excluded.session_id
		RETURNING created_at, updated_at
	`, string(task.ID), string(task.OwnerID), string(task.SessionID), string(task.RunID),
		task.Slot, task.Driver, task.ExternalTaskID, task.LastCursor, string(task.Status),
		task.Summary, task.ResultJSON, toNanos(now), toNanos(now)).Scan(&createdNs, &updatedNs)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.HandTask{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.HandTask{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.HandTask{}, err
	}
	task.CreatedAt = fromNanos(createdNs)
	task.UpdatedAt = fromNanos(updatedNs)
	return task, nil
}

func (s *Store) GetHandTask(ctx context.Context, ownerID domain.OwnerID, taskID domain.HandTaskID) (domain.HandTask, error) {
	return scanHandTask(s.reader.QueryRowContext(ctx, `
		SELECT id, owner_id, session_id, run_id, slot, driver, external_task_id,
		       last_cursor, status, summary, result_json, created_at, updated_at
		FROM hand_tasks
		WHERE id = ? AND owner_id = ?
	`, string(taskID), string(ownerID)))
}

func (s *Store) ListHandTasks(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) ([]domain.HandTask, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if sessionID != "" {
		rows, err = s.reader.QueryContext(ctx, `
			SELECT id, owner_id, session_id, run_id, slot, driver, external_task_id,
			       last_cursor, status, summary, result_json, created_at, updated_at
			FROM hand_tasks
			WHERE owner_id = ? AND session_id = ?
			ORDER BY created_at ASC, id ASC
		`, string(ownerID), string(sessionID))
	} else {
		rows, err = s.reader.QueryContext(ctx, `
			SELECT id, owner_id, session_id, run_id, slot, driver, external_task_id,
			       last_cursor, status, summary, result_json, created_at, updated_at
			FROM hand_tasks
			WHERE owner_id = ?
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

func (s *Store) RecoverOrphans(ctx context.Context, now time.Time) (store.OrphanRecoveryResult, error) {
	nowVal := normTime(now)
	nowNs := toNanos(nowVal)

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return store.OrphanRecoveryResult{}, err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `
		UPDATE session_leases
		SET holder_id = '', run_id = '', expires_at = 0
		WHERE holder_id <> '' AND expires_at <= ?
	`, nowNs); err != nil {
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

	msgRows, err := tx.QueryContext(ctx, `
		SELECT m.id, m.session_id, m.owner_id, m.turn_id, m.seq, m.role, m.status, m.parts_json, m.upstream_model, m.error_json, m.metadata_json, m.created_at, m.updated_at
		FROM messages m
		WHERE m.status = 'streaming'
		  AND NOT EXISTS (
			SELECT 1 FROM session_leases sl
			WHERE sl.session_id = m.session_id AND sl.holder_id <> '' AND sl.expires_at > ?
		  )
		ORDER BY m.created_at ASC, m.seq ASC
	`, nowNs)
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
		if _, err := tx.ExecContext(ctx, `
			UPDATE messages
			SET status = ?, error_json = ?, updated_at = ?
			WHERE id = ? AND session_id = ? AND owner_id = ?
		`, string(domain.MessageStatusError), string(errBytes), nowNs, string(m.ID), string(m.SessionID), string(m.OwnerID)); err != nil {
			return store.OrphanRecoveryResult{}, err
		}
		m.Status = domain.MessageStatusError
		cpErr := errDetail
		m.Error = &cpErr
		m.UpdatedAt = nowVal

		var highWater int64
		if err := tx.QueryRowContext(ctx,
			`SELECT high_water FROM sessions WHERE id = ? AND owner_id = ?`,
			string(m.SessionID), string(m.OwnerID),
		).Scan(&highWater); err != nil {
			return store.OrphanRecoveryResult{}, err
		}
		cursor := highWater + 1
		payload, err := json.Marshal(m)
		if err != nil {
			return store.OrphanRecoveryResult{}, err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO business_events (session_id, cursor, owner_id, event_type, payload_json, created_at)
			VALUES (?, ?, ?, 'message.error', ?, ?)
		`, string(m.SessionID), cursor, string(m.OwnerID), payload, nowNs); err != nil {
			return store.OrphanRecoveryResult{}, err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE sessions SET high_water = ?, updated_at = ? WHERE id = ? AND owner_id = ?`,
			cursor, nowNs, string(m.SessionID), string(m.OwnerID),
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

	runRows, err := tx.QueryContext(ctx, `
		SELECT r.id, r.owner_id, r.session_id, r.trigger_event_id, r.state, r.error_json, r.started_at, r.updated_at, r.completed_at
		FROM runs r
		WHERE r.state NOT IN ('completed', 'failed', 'canceled')
		  AND NOT EXISTS (
			SELECT 1 FROM session_leases sl
			WHERE sl.session_id = r.session_id AND sl.holder_id <> '' AND sl.run_id = r.id AND sl.expires_at > ?
		  )
		ORDER BY r.started_at ASC, r.id ASC
	`, nowNs)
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
		if _, err := tx.ExecContext(ctx, `
			UPDATE runs
			SET state = ?, error_json = ?, updated_at = ?, completed_at = ?
			WHERE id = ? AND owner_id = ?
		`, string(domain.RunFailed), string(errBytes), nowNs, nowNs, string(r.ID), string(r.OwnerID)); err != nil {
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

	inboxRes, err := tx.ExecContext(ctx, `
		UPDATE inbox_events
		SET status = 'pending', claimed_by = '', claim_expires_at = NULL
		WHERE status = 'claimed' AND claim_expires_at <= ?
	`, nowNs)
	if err != nil {
		return store.OrphanRecoveryResult{}, err
	}
	if n, nErr := inboxRes.RowsAffected(); nErr == nil {
		out.ReclaimedInboxEvents = int(n)
	}

	timerRes, err := tx.ExecContext(ctx, `
		UPDATE timers
		SET claimed_by = '', claim_expires_at = NULL
		WHERE claimed_by <> '' AND claim_expires_at <= ?
	`, nowNs)
	if err != nil {
		return store.OrphanRecoveryResult{}, err
	}
	if n, nErr := timerRes.RowsAffected(); nErr == nil {
		out.ReclaimedTimers = int(n)
	}

	if err := tx.Commit(); err != nil {
		return store.OrphanRecoveryResult{}, err
	}
	return out, nil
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
	return t.UTC().Truncate(time.Microsecond).UnixNano()
}

func fromNanos(ns int64) time.Time {
	return time.Unix(0, ns).UTC()
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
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

func requireRowsAffected(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func isForeignKeyErr(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "foreign key")
}

func isConstraintErr(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "constraint")
}

func ensureAgentOwnedTx(ctx context.Context, tx *sql.Tx, ownerID domain.OwnerID, agentID domain.AgentID) error {
	var one int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM agents WHERE id = ? AND owner_id = ?`, string(agentID), string(ownerID)).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.ErrNotFound
	}
	return err
}

func ensureSessionOwnedTx(ctx context.Context, tx *sql.Tx, ownerID domain.OwnerID, sessionID domain.SessionID) error {
	var one int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM sessions WHERE id = ? AND owner_id = ?`, string(sessionID), string(ownerID)).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.ErrNotFound
	}
	return err
}

func getMessageTx(ctx context.Context, tx *sql.Tx, ownerID domain.OwnerID, sessionID domain.SessionID, messageID domain.MessageID) (domain.Message, error) {
	return scanMessage(tx.QueryRowContext(ctx, `
		SELECT id, session_id, owner_id, turn_id, seq, role, status, parts_json, upstream_model, error_json, metadata_json, created_at, updated_at
		FROM messages
		WHERE id = ? AND session_id = ? AND owner_id = ?
	`, string(messageID), string(sessionID), string(ownerID)))
}

func scanModelEndpoint(r rowScanner) (domain.ModelEndpoint, error) {
	var ep domain.ModelEndpoint
	var headersJSON string
	var allowPlain int
	var createdNs, updatedNs int64
	err := r.Scan(
		&ep.OwnerID, &ep.ID, &ep.Label, &ep.Dialect, &ep.BaseURL, &ep.APIKeySecretID,
		&headersJSON, &ep.SessionHeaderName, &allowPlain, &createdNs, &updatedNs,
	)
	if errors.Is(err, sql.ErrNoRows) {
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
	ep.AllowPlainHTTP = allowPlain != 0
	ep.CreatedAt = fromNanos(createdNs)
	ep.UpdatedAt = fromNanos(updatedNs)
	return ep, nil
}

func scanAgent(r rowScanner) (domain.Agent, error) {
	var a domain.Agent
	var createdNs, updatedNs int64
	err := r.Scan(&a.ID, &a.OwnerID, &a.Name, &a.Instructions, &a.DefaultModelID, &a.SandboxDriver, &a.CodingDriver, &createdNs, &updatedNs)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Agent{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Agent{}, err
	}
	a.CreatedAt = fromNanos(createdNs)
	a.UpdatedAt = fromNanos(updatedNs)
	return a, nil
}

func scanSession(r rowScanner) (domain.Session, error) {
	var sess domain.Session
	var isDefault int
	var taintsRaw string
	var createdNs, updatedNs int64
	err := r.Scan(
		&sess.ID, &sess.OwnerID, &sess.AgentID, &isDefault, &taintsRaw,
		&sess.ActiveCheckpointSeq, &sess.HighWater, &createdNs, &updatedNs,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Session{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Session{}, err
	}
	sess.IsDefault = isDefault != 0
	sess.Taints = domain.ParseTaintSet(taintsRaw)
	sess.CreatedAt = fromNanos(createdNs)
	sess.UpdatedAt = fromNanos(updatedNs)
	return sess, nil
}

func scanMessage(r rowScanner) (domain.Message, error) {
	var m domain.Message
	var partsJSON, metaJSON string
	var errJSON sql.NullString
	var createdNs, updatedNs int64
	err := r.Scan(
		&m.ID, &m.SessionID, &m.OwnerID, &m.TurnID, &m.Seq, &m.Role, &m.Status,
		&partsJSON, &m.UpstreamModel, &errJSON, &metaJSON, &createdNs, &updatedNs,
	)
	if errors.Is(err, sql.ErrNoRows) {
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
	m.CreatedAt = fromNanos(createdNs)
	m.UpdatedAt = fromNanos(updatedNs)
	return m, nil
}

func scanBusinessEventRow(r rowScanner, evt *domain.BusinessEvent) error {
	var payload []byte
	var createdNs int64
	if err := r.Scan(&evt.Cursor, &evt.SessionID, &evt.OwnerID, &evt.EventType, &payload, &createdNs); err != nil {
		return err
	}
	evt.PayloadJSON = append([]byte(nil), payload...)
	evt.CreatedAt = fromNanos(createdNs)
	return nil
}

func scanInboxEventRow(r rowScanner, evt *domain.InboxEvent) error {
	var payload []byte
	var availNs, createdNs int64
	var expNs sql.NullInt64
	if err := r.Scan(
		&evt.ID, &evt.OwnerID, &evt.SessionID, &evt.Kind, &evt.DedupKey,
		&payload, &evt.Status, &availNs, &evt.ClaimedBy, &expNs, &createdNs,
	); err != nil {
		return err
	}
	evt.PayloadJSON = append([]byte(nil), payload...)
	evt.AvailableAt = fromNanos(availNs)
	evt.CreatedAt = fromNanos(createdNs)
	if expNs.Valid {
		t := fromNanos(expNs.Int64)
		evt.ClaimExpiresAt = &t
	}
	return nil
}

func scanRun(r rowScanner) (domain.Run, error) {
	var run domain.Run
	var errJSON sql.NullString
	var startNs, updNs int64
	var compNs sql.NullInt64
	err := r.Scan(
		&run.ID, &run.OwnerID, &run.SessionID, &run.TriggerEventID, &run.State,
		&errJSON, &startNs, &updNs, &compNs,
	)
	if errors.Is(err, sql.ErrNoRows) {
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
	run.StartedAt = fromNanos(startNs)
	run.UpdatedAt = fromNanos(updNs)
	if compNs.Valid {
		t := fromNanos(compNs.Int64)
		run.CompletedAt = &t
	}
	return run, nil
}

func scanTimer(r rowScanner) (domain.Timer, error) {
	var tm domain.Timer
	var enabled int
	var nextNs, createdNs, updatedNs int64
	var lastNs sql.NullInt64
	err := r.Scan(
		&tm.ID, &tm.OwnerID, &tm.SessionID, &tm.Name, &tm.CronExpr,
		&nextNs, &tm.Prompt, &enabled, &lastNs, &createdNs, &updatedNs,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Timer{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Timer{}, err
	}
	tm.Enabled = enabled != 0
	tm.NextFireAt = fromNanos(nextNs)
	tm.CreatedAt = fromNanos(createdNs)
	tm.UpdatedAt = fromNanos(updatedNs)
	if lastNs.Valid {
		t := fromNanos(lastNs.Int64)
		tm.LastFiredAt = &t
	}
	return tm, nil
}

func scanApproval(r rowScanner) (domain.Approval, error) {
	var ap domain.Approval
	var repl sql.NullString
	var decidedNs sql.NullInt64
	var createdNs, updatedNs int64
	err := r.Scan(
		&ap.ID, &ap.OwnerID, &ap.SessionID, &ap.RunID, &ap.MessageID, &ap.ToolCallID, &ap.ToolName,
		&ap.ActionSummary, &ap.ArgumentsJSON, &ap.ArgumentsHash, &ap.RequesterActor,
		&ap.Status, &repl, &ap.DecidedBy, &decidedNs, &createdNs, &updatedNs,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Approval{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Approval{}, err
	}
	if repl.Valid && repl.String != "" {
		id := domain.ApprovalID(repl.String)
		ap.ReplacedBy = &id
	}
	if decidedNs.Valid {
		t := fromNanos(decidedNs.Int64)
		ap.DecidedAt = &t
	}
	ap.CreatedAt = fromNanos(createdNs)
	ap.UpdatedAt = fromNanos(updatedNs)
	return ap, nil
}

func scanHandTask(r rowScanner) (domain.HandTask, error) {
	var ht domain.HandTask
	var createdNs, updatedNs int64
	err := r.Scan(
		&ht.ID, &ht.OwnerID, &ht.SessionID, &ht.RunID, &ht.Slot, &ht.Driver, &ht.ExternalTaskID,
		&ht.LastCursor, &ht.Status, &ht.Summary, &ht.ResultJSON, &createdNs, &updatedNs,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.HandTask{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.HandTask{}, err
	}
	ht.CreatedAt = fromNanos(createdNs)
	ht.UpdatedAt = fromNanos(updatedNs)
	return ht, nil
}
