-- name: UpsertEncryptedSecret :exec
INSERT INTO secrets (owner_id, secret_id, nonce, ciphertext, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $5)
ON CONFLICT (owner_id, secret_id) DO UPDATE SET
	nonce = EXCLUDED.nonce,
	ciphertext = EXCLUDED.ciphertext,
	updated_at = EXCLUDED.updated_at;

-- name: GetEncryptedSecret :one
SELECT owner_id, secret_id, nonce, ciphertext, created_at, updated_at
FROM secrets
WHERE owner_id = $1 AND secret_id = $2;

-- name: DeleteSecret :execrows
DELETE FROM secrets
WHERE owner_id = $1 AND secret_id = $2;

-- name: UpsertModelEndpoint :one
INSERT INTO model_endpoints (
	owner_id, id, label, dialect, base_url, api_key_secret_id,
	static_headers_json, session_header_name, allow_plain_http, created_at, updated_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $10)
ON CONFLICT (owner_id, id) DO UPDATE SET
	label = EXCLUDED.label,
	dialect = EXCLUDED.dialect,
	base_url = EXCLUDED.base_url,
	api_key_secret_id = EXCLUDED.api_key_secret_id,
	static_headers_json = EXCLUDED.static_headers_json,
	session_header_name = EXCLUDED.session_header_name,
	allow_plain_http = EXCLUDED.allow_plain_http,
	updated_at = EXCLUDED.updated_at
RETURNING created_at, updated_at;

-- name: GetModelEndpoint :one
SELECT owner_id, id, label, dialect, base_url, api_key_secret_id,
       static_headers_json, session_header_name, allow_plain_http, created_at, updated_at
FROM model_endpoints
WHERE owner_id = $1 AND id = $2;

-- name: ListModelEndpoints :many
SELECT owner_id, id, label, dialect, base_url, api_key_secret_id,
       static_headers_json, session_header_name, allow_plain_http, created_at, updated_at
FROM model_endpoints
WHERE owner_id = $1
ORDER BY created_at ASC, id ASC;

-- name: DeleteModelEndpoint :execrows
DELETE FROM model_endpoints
WHERE owner_id = $1 AND id = $2;

-- name: UpsertRoleBinding :exec
INSERT INTO role_bindings (owner_id, role, endpoint_id, model_id, updated_at)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (owner_id, role) DO UPDATE SET
	endpoint_id = EXCLUDED.endpoint_id,
	model_id = EXCLUDED.model_id,
	updated_at = EXCLUDED.updated_at;

-- name: ListRoleBindings :many
SELECT owner_id, role, endpoint_id, model_id, updated_at
FROM role_bindings
WHERE owner_id = $1
ORDER BY role ASC;

-- name: CreateAgent :exec
INSERT INTO agents (id, owner_id, name, instructions, default_model_id, sandbox_driver, coding_driver, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $8);

-- name: UpdateAgent :one
UPDATE agents
SET name = $1, instructions = $2, default_model_id = $3, sandbox_driver = $4, coding_driver = $5, updated_at = $6
WHERE id = $7 AND owner_id = $8
RETURNING created_at;

-- name: GetAgent :one
SELECT id, owner_id, name, instructions, default_model_id, sandbox_driver, coding_driver, created_at, updated_at
FROM agents
WHERE id = $1 AND owner_id = $2;

-- name: ListAgents :many
SELECT id, owner_id, name, instructions, default_model_id, sandbox_driver, coding_driver, created_at, updated_at
FROM agents
WHERE owner_id = $1
ORDER BY created_at ASC, id ASC;

-- name: EnsureAgentOwned :one
SELECT 1::int AS exists_flag
FROM agents
WHERE id = $1 AND owner_id = $2;

-- name: InsertDefaultSessionIgnore :exec
INSERT INTO sessions (id, owner_id, agent_id, is_default, taints, active_checkpoint_seq, high_water, min_retained_cursor, last_message_seq, created_at, updated_at)
VALUES ($1, $2, $3, TRUE, '', 0, 0, 0, 0, $4, $4)
ON CONFLICT (owner_id, agent_id) WHERE is_default = TRUE DO NOTHING;

-- name: GetDefaultSession :one
SELECT id, owner_id, agent_id, is_default, taints, active_checkpoint_seq, high_water, min_retained_cursor, last_message_seq, created_at, updated_at
FROM sessions
WHERE owner_id = $1 AND agent_id = $2 AND is_default = TRUE;

-- name: CreateSession :exec
INSERT INTO sessions (id, owner_id, agent_id, is_default, taints, active_checkpoint_seq, high_water, min_retained_cursor, last_message_seq, created_at, updated_at)
VALUES ($1, $2, $3, FALSE, '', 0, 0, 0, 0, $4, $4);

-- name: GetSession :one
SELECT id, owner_id, agent_id, is_default, taints, active_checkpoint_seq, high_water, min_retained_cursor, last_message_seq, created_at, updated_at
FROM sessions
WHERE id = $1 AND owner_id = $2;

-- name: EnsureSessionExists :one
SELECT 1::int AS exists_flag
FROM sessions
WHERE id = $1;

-- name: EnsureSessionOwned :one
SELECT 1::int AS exists_flag
FROM sessions
WHERE id = $1 AND owner_id = $2;

-- name: GetSessionForUpdate :one
SELECT id, owner_id, agent_id, is_default, taints, active_checkpoint_seq, high_water, min_retained_cursor, last_message_seq, created_at, updated_at
FROM sessions
WHERE id = $1 AND owner_id = $2
FOR UPDATE;

-- name: UpdateSessionTaints :exec
UPDATE sessions
SET taints = $1, updated_at = $2
WHERE id = $3 AND owner_id = $4;

-- name: GetSessionWatermarksForUpdate :one
SELECT high_water, last_message_seq
FROM sessions
WHERE id = $1 AND owner_id = $2
FOR UPDATE;

-- name: UpdateSessionWatermarks :exec
UPDATE sessions
SET high_water = $1, last_message_seq = $2, updated_at = $3
WHERE id = $4 AND owner_id = $5;

-- name: GetSessionLastMessageSeqForUpdate :one
SELECT last_message_seq
FROM sessions
WHERE id = $1 AND owner_id = $2
FOR UPDATE;

-- name: UpdateSessionLastMessageSeq :exec
UPDATE sessions
SET last_message_seq = $1, updated_at = $2
WHERE id = $3 AND owner_id = $4;

-- name: GetSessionHighWaterForUpdate :one
SELECT high_water
FROM sessions
WHERE id = $1 AND owner_id = $2
FOR UPDATE;

-- name: UpdateSessionHighWater :exec
UPDATE sessions
SET high_water = $1, updated_at = $2
WHERE id = $3 AND owner_id = $4;

-- name: GetSessionMinRetainedCursor :one
SELECT min_retained_cursor
FROM sessions
WHERE id = $1 AND owner_id = $2;

-- name: UpdateSessionActiveCheckpointSeq :execrows
UPDATE sessions
SET active_checkpoint_seq = GREATEST(active_checkpoint_seq, sqlc.arg(checkpoint_seq)::bigint), updated_at = $1
WHERE id = $2 AND owner_id = $3;

-- name: UpdateSessionMinRetainedCursor :execrows
UPDATE sessions
SET min_retained_cursor = GREATEST(min_retained_cursor, sqlc.arg(keep_from_cursor)::bigint), updated_at = $1
WHERE id = $2 AND owner_id = $3;

-- name: GetIdempotencyKey :one
SELECT payload_hash, turn_id, message_id, event_cursor, inbox_event_id
FROM idempotency_keys
WHERE owner_id = $1 AND session_id = $2 AND idempotency_key = $3;

-- name: CreateIdempotencyKey :exec
INSERT INTO idempotency_keys (owner_id, session_id, idempotency_key, payload_hash, turn_id, message_id, event_cursor, inbox_event_id, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: InsertMessage :exec
INSERT INTO messages (id, session_id, owner_id, turn_id, seq, role, status, parts_json, upstream_model, error_json, metadata_json, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $12);

-- name: GetMessage :one
SELECT id, session_id, owner_id, turn_id, seq, role, status,
       parts_json, upstream_model, error_json, metadata_json, created_at, updated_at
FROM messages
WHERE id = $1 AND session_id = $2 AND owner_id = $3;

-- name: CompleteAssistantMessage :execrows
UPDATE messages
SET status = $1, parts_json = $2, upstream_model = $3, error_json = NULL, metadata_json = $4, updated_at = $5
WHERE id = $6 AND session_id = $7 AND owner_id = $8;

-- name: FailAssistantMessageWithParts :execrows
UPDATE messages
SET status = $1, parts_json = $2, error_json = $3, updated_at = $4
WHERE id = $5 AND session_id = $6 AND owner_id = $7;

-- name: FailAssistantMessageKeepParts :execrows
UPDATE messages
SET status = $1, error_json = $2, updated_at = $3
WHERE id = $4 AND session_id = $5 AND owner_id = $6;

-- name: ListMessagesAfterSeq :many
SELECT id, session_id, owner_id, turn_id, seq, role, status,
       parts_json, upstream_model, error_json, metadata_json, created_at, updated_at
FROM messages
WHERE session_id = $1 AND owner_id = $2 AND seq > $3
ORDER BY seq ASC
LIMIT $4;

-- name: ListOrphanStreamingMessagesForUpdate :many
SELECT m.id, m.session_id, m.owner_id, m.turn_id, m.seq, m.role, m.status,
       m.parts_json, m.upstream_model, m.error_json, m.metadata_json, m.created_at, m.updated_at
FROM messages m
WHERE m.status = 'streaming'
  AND NOT EXISTS (
    SELECT 1 FROM session_leases sl
    WHERE sl.session_id = m.session_id AND sl.holder_id <> '' AND sl.expires_at > $1
  )
ORDER BY m.created_at ASC, m.seq ASC
FOR UPDATE;

-- name: MarkMessageInterrupted :exec
UPDATE messages
SET status = $1, error_json = $2, updated_at = $3
WHERE id = $4 AND session_id = $5 AND owner_id = $6;

-- name: InsertCompactionCheckpoint :exec
INSERT INTO compaction_checkpoints (id, session_id, owner_id, covered_through_seq, summary_markdown, active_facts_json, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: GetLatestCompactionCheckpoint :one
SELECT id, session_id, owner_id, covered_through_seq, summary_markdown, active_facts_json, created_at
FROM compaction_checkpoints
WHERE session_id = $1 AND owner_id = $2
ORDER BY covered_through_seq DESC, created_at DESC
LIMIT 1;

-- name: InsertBusinessEvent :exec
INSERT INTO business_events (session_id, cursor, owner_id, event_type, payload_json, created_at)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: GetBusinessEvent :one
SELECT session_id, cursor, owner_id, event_type, payload_json, created_at
FROM business_events
WHERE session_id = $1 AND cursor = $2;

-- name: ListBusinessEventsAfter :many
SELECT session_id, cursor, owner_id, event_type, payload_json, created_at
FROM business_events
WHERE session_id = $1 AND owner_id = $2 AND cursor > $3
ORDER BY cursor ASC
LIMIT $4;

-- name: DeleteBusinessEventsBefore :exec
DELETE FROM business_events
WHERE session_id = $1 AND owner_id = $2 AND cursor < $3;

-- name: ClaimSessionLease :one
INSERT INTO session_leases (session_id, holder_id, run_id, expires_at, epoch)
VALUES ($1, $2, $3, $4, 1)
ON CONFLICT (session_id) DO UPDATE SET
	holder_id = EXCLUDED.holder_id,
	run_id = EXCLUDED.run_id,
	expires_at = EXCLUDED.expires_at,
	epoch = session_leases.epoch + 1
WHERE session_leases.expires_at <= $5 OR session_leases.holder_id = EXCLUDED.holder_id
RETURNING session_id, holder_id, run_id, expires_at, epoch;

-- name: RenewSessionLease :one
UPDATE session_leases
SET expires_at = $1
WHERE session_id = $2 AND holder_id = $3 AND epoch = $4 AND expires_at > $5
RETURNING session_id, holder_id, run_id, expires_at, epoch;

-- name: ReleaseSessionLease :execrows
UPDATE session_leases
SET holder_id = '', run_id = '', expires_at = '1970-01-01T00:00:00Z'::timestamptz
WHERE session_id = $1 AND holder_id = $2 AND epoch = $3;

-- name: ClearExpiredSessionLeases :exec
UPDATE session_leases
SET holder_id = '', run_id = '', expires_at = '1970-01-01T00:00:00Z'::timestamptz
WHERE holder_id <> '' AND expires_at <= $1;

-- name: InsertRun :exec
INSERT INTO runs (id, owner_id, session_id, trigger_event_id, state, error_json, started_at, updated_at, completed_at)
VALUES ($1, $2, $3, $4, $5, NULL, $6, $6, NULL);

-- name: GetRun :one
SELECT id, owner_id, session_id, trigger_event_id, state, error_json, started_at, updated_at, completed_at
FROM runs
WHERE id = $1 AND owner_id = $2;

-- name: GetRunForUpdate :one
SELECT id, owner_id, session_id, trigger_event_id, state, error_json, started_at, updated_at, completed_at
FROM runs
WHERE id = $1 AND owner_id = $2
FOR UPDATE;

-- name: UpdateRunState :exec
UPDATE runs
SET state = $1, error_json = $2, updated_at = $3, completed_at = $4
WHERE id = $5 AND owner_id = $6;

-- name: ListOrphanActiveRunsForUpdate :many
SELECT r.id, r.owner_id, r.session_id, r.trigger_event_id, r.state, r.error_json, r.started_at, r.updated_at, r.completed_at
FROM runs r
WHERE r.state NOT IN ('completed', 'failed', 'canceled')
  AND NOT EXISTS (
    SELECT 1 FROM session_leases sl
    WHERE sl.session_id = r.session_id AND sl.holder_id <> '' AND sl.run_id = r.id AND sl.expires_at > $1
  )
ORDER BY r.started_at ASC, r.id ASC
FOR UPDATE;

-- name: MarkRunInterrupted :exec
UPDATE runs
SET state = $1, error_json = $2, updated_at = $3, completed_at = $3
WHERE id = $4 AND owner_id = $5;

-- name: InsertInboxEvent :exec
INSERT INTO inbox_events (id, owner_id, session_id, kind, dedup_key, payload_json, status, available_at, claimed_by, claim_expires_at, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, '', NULL, $9);

-- name: InsertInboxEventDedup :execrows
INSERT INTO inbox_events (id, owner_id, session_id, kind, dedup_key, payload_json, status, available_at, claimed_by, claim_expires_at, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, '', NULL, $9)
ON CONFLICT (session_id, dedup_key) WHERE dedup_key <> '' DO NOTHING;

-- name: GetInboxEventByID :one
SELECT id, owner_id, session_id, kind, dedup_key, payload_json, status, available_at, claimed_by, claim_expires_at, created_at
FROM inbox_events
WHERE id = $1;

-- name: GetInboxEventByDedupKey :one
SELECT id, owner_id, session_id, kind, dedup_key, payload_json, status, available_at, claimed_by, claim_expires_at, created_at
FROM inbox_events
WHERE session_id = $1 AND dedup_key = $2;

-- name: ClaimDueInboxEvents :many
WITH due AS (
	SELECT i.id
	FROM inbox_events i
	WHERE i.status <> 'completed'
	  AND i.available_at <= $1
	  AND (i.status = 'pending' OR i.claim_expires_at <= $1)
	ORDER BY i.available_at ASC, i.created_at ASC, i.id ASC
	LIMIT $2
	FOR UPDATE SKIP LOCKED
)
UPDATE inbox_events e
SET status = 'claimed', claimed_by = $3, claim_expires_at = $4
FROM due
WHERE e.id = due.id
RETURNING e.id, e.owner_id, e.session_id, e.kind, e.dedup_key, e.payload_json, e.status, e.available_at, e.claimed_by, e.claim_expires_at, e.created_at;

-- name: ReleaseInboxEvent :execrows
UPDATE inbox_events
SET status = 'pending', claimed_by = '', claim_expires_at = NULL, available_at = $1
WHERE id = $2 AND status <> 'completed' AND (sqlc.arg(worker_id)::text = '' OR claimed_by = sqlc.arg(worker_id)::text);

-- name: CompleteInboxEvent :execrows
UPDATE inbox_events
SET status = 'completed', claim_expires_at = NULL
WHERE id = $1 AND (status = 'completed' OR sqlc.arg(worker_id)::text = '' OR claimed_by = sqlc.arg(worker_id)::text);

-- name: ReclaimExpiredInboxEvents :execrows
UPDATE inbox_events
SET status = 'pending', claimed_by = '', claim_expires_at = NULL
WHERE status = 'claimed' AND claim_expires_at <= $1;

-- name: UpsertTimer :one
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
RETURNING last_fired_at, created_at, updated_at;

-- name: GetTimer :one
SELECT id, owner_id, session_id, name, cron_expr, next_fire_at, prompt, enabled, last_fired_at, claimed_by, claim_expires_at, created_at, updated_at
FROM timers
WHERE id = $1 AND owner_id = $2;

-- name: DeleteTimer :execrows
DELETE FROM timers
WHERE id = $1 AND owner_id = $2;

-- name: ListTimersByOwner :many
SELECT id, owner_id, session_id, name, cron_expr, next_fire_at, prompt, enabled, last_fired_at, claimed_by, claim_expires_at, created_at, updated_at
FROM timers
WHERE owner_id = $1
ORDER BY created_at ASC, id ASC;

-- name: ListTimersBySession :many
SELECT id, owner_id, session_id, name, cron_expr, next_fire_at, prompt, enabled, last_fired_at, claimed_by, claim_expires_at, created_at, updated_at
FROM timers
WHERE owner_id = $1 AND session_id = $2
ORDER BY created_at ASC, id ASC;

-- name: ClaimDueTimers :many
WITH due AS (
	SELECT tm.id
	FROM timers tm
	WHERE tm.enabled = TRUE
	  AND tm.next_fire_at <= $1
	  AND (tm.claim_expires_at IS NULL OR tm.claim_expires_at <= $1)
	ORDER BY tm.next_fire_at ASC, tm.id ASC
	LIMIT $2
	FOR UPDATE SKIP LOCKED
)
UPDATE timers t
SET claimed_by = $3, claim_expires_at = $4
FROM due
WHERE t.id = due.id
RETURNING t.id, t.owner_id, t.session_id, t.name, t.cron_expr, t.next_fire_at, t.prompt, t.enabled, t.last_fired_at, t.claimed_by, t.claim_expires_at, t.created_at, t.updated_at;

-- name: CompleteTimerFire :execrows
UPDATE timers
SET last_fired_at = $1, next_fire_at = $2, enabled = $3, claimed_by = '', claim_expires_at = NULL, updated_at = $1
WHERE id = $4 AND (sqlc.arg(worker_id)::text = '' OR claimed_by = sqlc.arg(worker_id)::text);

-- name: ReclaimExpiredTimers :execrows
UPDATE timers
SET claimed_by = '', claim_expires_at = NULL
WHERE claimed_by <> '' AND claim_expires_at <= $1;

-- name: InsertApproval :exec
INSERT INTO approvals (
	id, owner_id, session_id, run_id, message_id, tool_call_id, tool_name,
	action_summary, arguments_json, arguments_hash, requester_actor,
	status, replaced_by, decided_by, decided_at, created_at, updated_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, NULL, '', NULL, $13, $13);

-- name: GetApproval :one
SELECT id, owner_id, session_id, run_id, message_id, tool_call_id, tool_name,
       action_summary, arguments_json, arguments_hash, requester_actor,
       status, replaced_by, decided_by, decided_at, created_at, updated_at
FROM approvals
WHERE id = $1 AND owner_id = $2;

-- name: GetApprovalForUpdate :one
SELECT id, owner_id, session_id, run_id, message_id, tool_call_id, tool_name,
       action_summary, arguments_json, arguments_hash, requester_actor,
       status, replaced_by, decided_by, decided_at, created_at, updated_at
FROM approvals
WHERE id = $1 AND owner_id = $2
FOR UPDATE;

-- name: ListApprovalsByOwner :many
SELECT id, owner_id, session_id, run_id, message_id, tool_call_id, tool_name,
       action_summary, arguments_json, arguments_hash, requester_actor,
       status, replaced_by, decided_by, decided_at, created_at, updated_at
FROM approvals
WHERE owner_id = $1
ORDER BY created_at ASC, id ASC;

-- name: ListApprovalsBySession :many
SELECT id, owner_id, session_id, run_id, message_id, tool_call_id, tool_name,
       action_summary, arguments_json, arguments_hash, requester_actor,
       status, replaced_by, decided_by, decided_at, created_at, updated_at
FROM approvals
WHERE owner_id = $1 AND session_id = $2
ORDER BY created_at ASC, id ASC;

-- name: UpdateApprovalDecision :exec
UPDATE approvals
SET status = $1, decided_by = $2, decided_at = $3, updated_at = $4
WHERE id = $5 AND owner_id = $6;

-- name: InvalidateApproval :exec
UPDATE approvals
SET status = $1, replaced_by = $2, updated_at = $3
WHERE id = $4 AND owner_id = $5;

-- name: UpsertHandTask :one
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
RETURNING created_at, updated_at;

-- name: GetHandTask :one
SELECT id, owner_id, session_id, run_id, slot, driver, external_task_id,
       last_cursor, status, summary, result_json, created_at, updated_at
FROM hand_tasks
WHERE id = $1 AND owner_id = $2;

-- name: ListHandTasksByOwner :many
SELECT id, owner_id, session_id, run_id, slot, driver, external_task_id,
       last_cursor, status, summary, result_json, created_at, updated_at
FROM hand_tasks
WHERE owner_id = $1
ORDER BY created_at ASC, id ASC;

-- name: ListHandTasksBySession :many
SELECT id, owner_id, session_id, run_id, slot, driver, external_task_id,
       last_cursor, status, summary, result_json, created_at, updated_at
FROM hand_tasks
WHERE owner_id = $1 AND session_id = $2
ORDER BY created_at ASC, id ASC;

-- name: UpsertMemoryFile :one
INSERT INTO memory_files (owner_id, agent_id, path, layer, content, version, updated_at)
VALUES ($1, $2, $3, $4, $5, 1, $6)
ON CONFLICT (owner_id, agent_id, path) DO UPDATE SET
	layer = EXCLUDED.layer,
	content = EXCLUDED.content,
	version = memory_files.version + 1,
	updated_at = EXCLUDED.updated_at
RETURNING version;

-- name: GetMemoryFile :one
SELECT owner_id, agent_id, path, layer, content, version, updated_at
FROM memory_files
WHERE owner_id = $1 AND agent_id = $2 AND path = $3;

-- name: ListMemoryFilesByAgent :many
SELECT owner_id, agent_id, path, layer, content, version, updated_at
FROM memory_files
WHERE owner_id = $1 AND agent_id = $2
ORDER BY path ASC;

-- name: ListMemoryFilesByLayer :many
SELECT owner_id, agent_id, path, layer, content, version, updated_at
FROM memory_files
WHERE owner_id = $1 AND agent_id = $2 AND layer = $3
ORDER BY path ASC;

-- name: DeleteMemoryFile :execrows
DELETE FROM memory_files
WHERE owner_id = $1 AND agent_id = $2 AND path = $3;
