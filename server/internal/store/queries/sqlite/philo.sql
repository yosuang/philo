-- name: UpsertEncryptedSecret :exec
INSERT INTO secrets (owner_id, secret_id, nonce, ciphertext, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (owner_id, secret_id) DO UPDATE SET
	nonce = excluded.nonce,
	ciphertext = excluded.ciphertext,
	updated_at = excluded.updated_at;

-- name: GetEncryptedSecret :one
SELECT owner_id, secret_id, nonce, ciphertext, created_at, updated_at
FROM secrets
WHERE owner_id = ? AND secret_id = ?;

-- name: DeleteSecret :execrows
DELETE FROM secrets
WHERE owner_id = ? AND secret_id = ?;

-- name: UpsertModelEndpoint :one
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
RETURNING created_at, updated_at;

-- name: GetModelEndpoint :one
SELECT owner_id, id, label, dialect, base_url, api_key_secret_id,
       static_headers_json, session_header_name, allow_plain_http, created_at, updated_at
FROM model_endpoints
WHERE owner_id = ? AND id = ?;

-- name: ListModelEndpoints :many
SELECT owner_id, id, label, dialect, base_url, api_key_secret_id,
       static_headers_json, session_header_name, allow_plain_http, created_at, updated_at
FROM model_endpoints
WHERE owner_id = ?
ORDER BY created_at ASC, id ASC;

-- name: DeleteModelEndpoint :execrows
DELETE FROM model_endpoints
WHERE owner_id = ? AND id = ?;

-- name: UpsertRoleBinding :exec
INSERT INTO role_bindings (owner_id, role, endpoint_id, model_id, updated_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT (owner_id, role) DO UPDATE SET
	endpoint_id = excluded.endpoint_id,
	model_id = excluded.model_id,
	updated_at = excluded.updated_at;

-- name: ListRoleBindings :many
SELECT owner_id, role, endpoint_id, model_id, updated_at
FROM role_bindings
WHERE owner_id = ?
ORDER BY role ASC;

-- name: CreateAgent :exec
INSERT INTO agents (id, owner_id, name, instructions, default_model_id, sandbox_driver, coding_driver, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: UpdateAgent :one
UPDATE agents
SET name = ?, instructions = ?, default_model_id = ?, sandbox_driver = ?, coding_driver = ?, updated_at = ?
WHERE id = ? AND owner_id = ?
RETURNING created_at;

-- name: GetAgent :one
SELECT id, owner_id, name, instructions, default_model_id, sandbox_driver, coding_driver, created_at, updated_at
FROM agents
WHERE id = ? AND owner_id = ?;

-- name: ListAgents :many
SELECT id, owner_id, name, instructions, default_model_id, sandbox_driver, coding_driver, created_at, updated_at
FROM agents
WHERE owner_id = ?
ORDER BY created_at ASC, id ASC;

-- name: EnsureAgentOwned :one
SELECT 1 AS exists_flag
FROM agents
WHERE id = ? AND owner_id = ?;

-- name: InsertDefaultSessionIgnore :exec
INSERT INTO sessions (id, owner_id, agent_id, is_default, taints, active_checkpoint_seq, high_water, min_retained_cursor, last_message_seq, created_at, updated_at)
VALUES (?, ?, ?, 1, '', 0, 0, 0, 0, ?, ?)
ON CONFLICT (owner_id, agent_id) WHERE is_default = 1 DO NOTHING;

-- name: GetDefaultSession :one
SELECT id, owner_id, agent_id, is_default, taints, active_checkpoint_seq, high_water, min_retained_cursor, last_message_seq, created_at, updated_at
FROM sessions
WHERE owner_id = ? AND agent_id = ? AND is_default = 1;

-- name: CreateSession :exec
INSERT INTO sessions (id, owner_id, agent_id, is_default, taints, active_checkpoint_seq, high_water, min_retained_cursor, last_message_seq, created_at, updated_at)
VALUES (?, ?, ?, 0, '', 0, 0, 0, 0, ?, ?);

-- name: GetSession :one
SELECT id, owner_id, agent_id, is_default, taints, active_checkpoint_seq, high_water, min_retained_cursor, last_message_seq, created_at, updated_at
FROM sessions
WHERE id = ? AND owner_id = ?;

-- name: EnsureSessionExists :one
SELECT 1 AS exists_flag
FROM sessions
WHERE id = ?;

-- name: EnsureSessionOwned :one
SELECT 1 AS exists_flag
FROM sessions
WHERE id = ? AND owner_id = ?;

-- name: UpdateSessionTaints :exec
UPDATE sessions
SET taints = ?, updated_at = ?
WHERE id = ? AND owner_id = ?;

-- name: GetSessionWatermarks :one
SELECT high_water, last_message_seq
FROM sessions
WHERE id = ? AND owner_id = ?;

-- name: UpdateSessionWatermarks :exec
UPDATE sessions
SET high_water = ?, last_message_seq = ?, updated_at = ?
WHERE id = ? AND owner_id = ?;

-- name: GetSessionLastMessageSeq :one
SELECT last_message_seq
FROM sessions
WHERE id = ? AND owner_id = ?;

-- name: UpdateSessionLastMessageSeq :exec
UPDATE sessions
SET last_message_seq = ?, updated_at = ?
WHERE id = ? AND owner_id = ?;

-- name: GetSessionHighWater :one
SELECT high_water
FROM sessions
WHERE id = ? AND owner_id = ?;

-- name: UpdateSessionHighWater :exec
UPDATE sessions
SET high_water = ?, updated_at = ?
WHERE id = ? AND owner_id = ?;

-- name: GetSessionMinRetainedCursor :one
SELECT min_retained_cursor
FROM sessions
WHERE id = ? AND owner_id = ?;

-- name: UpdateSessionActiveCheckpointSeq :execrows
UPDATE sessions
SET active_checkpoint_seq = MAX(active_checkpoint_seq, CAST(sqlc.arg(checkpoint_seq) AS INTEGER)), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id) AND owner_id = sqlc.arg(owner_id);

-- name: UpdateSessionMinRetainedCursor :execrows
UPDATE sessions
SET min_retained_cursor = MAX(min_retained_cursor, CAST(sqlc.arg(keep_from_cursor) AS INTEGER)), updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id) AND owner_id = sqlc.arg(owner_id);

-- name: GetIdempotencyKey :one
SELECT payload_hash, turn_id, message_id, event_cursor, inbox_event_id
FROM idempotency_keys
WHERE owner_id = ? AND session_id = ? AND idempotency_key = ?;

-- name: CreateIdempotencyKey :exec
INSERT INTO idempotency_keys (owner_id, session_id, idempotency_key, payload_hash, turn_id, message_id, event_cursor, inbox_event_id, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: InsertMessage :exec
INSERT INTO messages (id, session_id, owner_id, turn_id, seq, role, status, parts_json, upstream_model, error_json, metadata_json, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetMessage :one
SELECT id, session_id, owner_id, turn_id, seq, role, status,
       parts_json, upstream_model, error_json, metadata_json,
       created_at, updated_at
FROM messages
WHERE id = ? AND session_id = ? AND owner_id = ?;

-- name: CompleteAssistantMessage :execrows
UPDATE messages
SET status = ?, parts_json = ?, upstream_model = ?, error_json = NULL, metadata_json = ?, updated_at = ?
WHERE id = ? AND session_id = ? AND owner_id = ?;

-- name: FailAssistantMessageWithParts :execrows
UPDATE messages
SET status = ?, parts_json = ?, error_json = ?, updated_at = ?
WHERE id = ? AND session_id = ? AND owner_id = ?;

-- name: FailAssistantMessageKeepParts :execrows
UPDATE messages
SET status = ?, error_json = ?, updated_at = ?
WHERE id = ? AND session_id = ? AND owner_id = ?;

-- name: ListMessagesAfterSeq :many
SELECT id, session_id, owner_id, turn_id, seq, role, status,
       parts_json, upstream_model, error_json, metadata_json,
       created_at, updated_at
FROM messages
WHERE session_id = ? AND owner_id = ? AND seq > ?
ORDER BY seq ASC
LIMIT ?;

-- name: ListOrphanStreamingMessages :many
SELECT m.id, m.session_id, m.owner_id, m.turn_id, m.seq, m.role, m.status,
       m.parts_json, m.upstream_model, m.error_json, m.metadata_json,
       m.created_at, m.updated_at
FROM messages m
WHERE m.status = 'streaming'
  AND NOT EXISTS (
    SELECT 1 FROM session_leases sl
    WHERE sl.session_id = m.session_id AND sl.holder_id <> '' AND sl.expires_at > ?
  )
ORDER BY m.created_at ASC, m.seq ASC;

-- name: MarkMessageInterrupted :exec
UPDATE messages
SET status = ?, error_json = ?, updated_at = ?
WHERE id = ? AND session_id = ? AND owner_id = ?;

-- name: InsertCompactionCheckpoint :exec
INSERT INTO compaction_checkpoints (id, session_id, owner_id, covered_through_seq, summary_markdown, active_facts_json, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: GetLatestCompactionCheckpoint :one
SELECT id, session_id, owner_id, covered_through_seq, summary_markdown, active_facts_json, created_at
FROM compaction_checkpoints
WHERE session_id = ? AND owner_id = ?
ORDER BY covered_through_seq DESC, created_at DESC
LIMIT 1;

-- name: InsertBusinessEvent :exec
INSERT INTO business_events (session_id, cursor, owner_id, event_type, payload_json, created_at)
VALUES (?, ?, ?, ?, ?, ?);

-- name: GetBusinessEvent :one
SELECT session_id, cursor, owner_id, event_type, payload_json, created_at
FROM business_events
WHERE session_id = ? AND cursor = ?;

-- name: ListBusinessEventsAfter :many
SELECT session_id, cursor, owner_id, event_type, payload_json, created_at
FROM business_events
WHERE session_id = ? AND owner_id = ? AND cursor > ?
ORDER BY cursor ASC
LIMIT ?;

-- name: DeleteBusinessEventsBefore :exec
DELETE FROM business_events
WHERE session_id = ? AND owner_id = ? AND cursor < ?;

-- name: GetSessionLease :one
SELECT session_id, holder_id, run_id, expires_at, epoch
FROM session_leases
WHERE session_id = ?;

-- name: InsertSessionLease :one
INSERT INTO session_leases (session_id, holder_id, run_id, expires_at, epoch)
VALUES (?, ?, ?, ?, 1)
RETURNING session_id, holder_id, run_id, expires_at, epoch;

-- name: TakeoverSessionLease :one
UPDATE session_leases
SET holder_id = ?, run_id = ?, expires_at = ?, epoch = epoch + 1
WHERE session_id = ? AND (expires_at <= ? OR holder_id = ?)
RETURNING session_id, holder_id, run_id, expires_at, epoch;

-- name: RenewSessionLease :one
UPDATE session_leases
SET expires_at = ?
WHERE session_id = ? AND holder_id = ? AND epoch = ? AND expires_at > ?
RETURNING session_id, holder_id, run_id, expires_at, epoch;

-- name: ReleaseSessionLease :execrows
UPDATE session_leases
SET holder_id = '', run_id = '', expires_at = 0
WHERE session_id = ? AND holder_id = ? AND epoch = ?;

-- name: ClearExpiredSessionLeases :exec
UPDATE session_leases
SET holder_id = '', run_id = '', expires_at = 0
WHERE holder_id <> '' AND expires_at <= ?;

-- name: InsertRun :exec
INSERT INTO runs (id, owner_id, session_id, trigger_event_id, state, error_json, started_at, updated_at, completed_at)
VALUES (?, ?, ?, ?, ?, NULL, ?, ?, NULL);

-- name: GetRun :one
SELECT id, owner_id, session_id, trigger_event_id, state, error_json, started_at, updated_at, completed_at
FROM runs
WHERE id = ? AND owner_id = ?;

-- name: UpdateRunState :exec
UPDATE runs
SET state = ?, error_json = ?, updated_at = ?, completed_at = ?
WHERE id = ? AND owner_id = ?;

-- name: ListOrphanActiveRuns :many
SELECT r.id, r.owner_id, r.session_id, r.trigger_event_id, r.state, r.error_json, r.started_at, r.updated_at, r.completed_at
FROM runs r
WHERE r.state NOT IN ('completed', 'failed', 'canceled')
  AND NOT EXISTS (
    SELECT 1 FROM session_leases sl
    WHERE sl.session_id = r.session_id AND sl.holder_id <> '' AND sl.run_id = r.id AND sl.expires_at > ?
  )
ORDER BY r.started_at ASC, r.id ASC;

-- name: MarkRunInterrupted :exec
UPDATE runs
SET state = ?, error_json = ?, updated_at = ?, completed_at = ?
WHERE id = ? AND owner_id = ?;

-- name: InsertInboxEvent :exec
INSERT INTO inbox_events (id, owner_id, session_id, kind, dedup_key, payload_json, status, available_at, claimed_by, claim_expires_at, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, '', NULL, ?);

-- name: InsertInboxEventDedup :execrows
INSERT INTO inbox_events (id, owner_id, session_id, kind, dedup_key, payload_json, status, available_at, claimed_by, claim_expires_at, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, '', NULL, ?)
ON CONFLICT (session_id, dedup_key) WHERE dedup_key <> '' DO NOTHING;

-- name: GetInboxEventByID :one
SELECT id, owner_id, session_id, kind, dedup_key, payload_json, status, available_at, claimed_by, claim_expires_at, created_at
FROM inbox_events
WHERE id = ?;

-- name: GetInboxEventByDedupKey :one
SELECT id, owner_id, session_id, kind, dedup_key, payload_json, status, available_at, claimed_by, claim_expires_at, created_at
FROM inbox_events
WHERE session_id = ? AND dedup_key = ?;

-- name: ListDueInboxEvents :many
SELECT id, owner_id, session_id, kind, dedup_key, payload_json, status, available_at, claimed_by, claim_expires_at, created_at
FROM inbox_events
WHERE status <> 'completed'
  AND available_at <= ?
  AND (status = 'pending' OR claim_expires_at <= ?)
ORDER BY available_at ASC, created_at ASC, id ASC
LIMIT ?;

-- name: MarkInboxEventClaimed :exec
UPDATE inbox_events
SET status = 'claimed', claimed_by = ?, claim_expires_at = ?
WHERE id = ?;

-- name: ReleaseInboxEvent :execrows
UPDATE inbox_events
SET status = 'pending', claimed_by = '', claim_expires_at = NULL, available_at = sqlc.arg(available_at)
WHERE id = sqlc.arg(id) AND status <> 'completed' AND (CAST(sqlc.arg(worker_id) AS TEXT) = '' OR claimed_by = CAST(sqlc.arg(worker_id) AS TEXT));

-- name: CompleteInboxEvent :execrows
UPDATE inbox_events
SET status = 'completed', claim_expires_at = NULL
WHERE id = sqlc.arg(id) AND (status = 'completed' OR CAST(sqlc.arg(worker_id) AS TEXT) = '' OR claimed_by = CAST(sqlc.arg(worker_id) AS TEXT));

-- name: ReclaimExpiredInboxEvents :execrows
UPDATE inbox_events
SET status = 'pending', claimed_by = '', claim_expires_at = NULL
WHERE status = 'claimed' AND claim_expires_at <= ?;

-- name: UpsertTimer :one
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
RETURNING last_fired_at, created_at, updated_at;

-- name: GetTimer :one
SELECT id, owner_id, session_id, name, cron_expr, next_fire_at, prompt, enabled, last_fired_at, claimed_by, claim_expires_at, created_at, updated_at
FROM timers
WHERE id = ? AND owner_id = ?;

-- name: DeleteTimer :execrows
DELETE FROM timers
WHERE id = ? AND owner_id = ?;

-- name: ListTimersByOwner :many
SELECT id, owner_id, session_id, name, cron_expr, next_fire_at, prompt, enabled, last_fired_at, claimed_by, claim_expires_at, created_at, updated_at
FROM timers
WHERE owner_id = ?
ORDER BY created_at ASC, id ASC;

-- name: ListTimersBySession :many
SELECT id, owner_id, session_id, name, cron_expr, next_fire_at, prompt, enabled, last_fired_at, claimed_by, claim_expires_at, created_at, updated_at
FROM timers
WHERE owner_id = ? AND session_id = ?
ORDER BY created_at ASC, id ASC;

-- name: ListDueTimers :many
SELECT id, owner_id, session_id, name, cron_expr, next_fire_at, prompt, enabled, last_fired_at, claimed_by, claim_expires_at, created_at, updated_at
FROM timers
WHERE enabled = 1
  AND next_fire_at <= ?
  AND (claim_expires_at IS NULL OR claim_expires_at <= ?)
ORDER BY next_fire_at ASC, id ASC
LIMIT ?;

-- name: MarkTimerClaimed :exec
UPDATE timers
SET claimed_by = ?, claim_expires_at = ?
WHERE id = ?;

-- name: CompleteTimerFire :execrows
UPDATE timers
SET last_fired_at = sqlc.arg(last_fired_at), next_fire_at = sqlc.arg(next_fire_at), enabled = sqlc.arg(enabled), claimed_by = '', claim_expires_at = NULL, updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id) AND (CAST(sqlc.arg(worker_id) AS TEXT) = '' OR claimed_by = CAST(sqlc.arg(worker_id) AS TEXT));

-- name: ReclaimExpiredTimers :execrows
UPDATE timers
SET claimed_by = '', claim_expires_at = NULL
WHERE claimed_by <> '' AND claim_expires_at <= ?;

-- name: InsertApproval :exec
INSERT INTO approvals (
	id, owner_id, session_id, run_id, message_id, tool_call_id, tool_name,
	action_summary, arguments_json, arguments_hash, requester_actor,
	status, replaced_by, decided_by, decided_at, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, '', NULL, ?, ?);

-- name: GetApproval :one
SELECT id, owner_id, session_id, run_id, message_id, tool_call_id, tool_name,
       action_summary, arguments_json, arguments_hash, requester_actor,
       status, replaced_by, decided_by, decided_at, created_at, updated_at
FROM approvals
WHERE id = ? AND owner_id = ?;

-- name: ListApprovalsByOwner :many
SELECT id, owner_id, session_id, run_id, message_id, tool_call_id, tool_name,
       action_summary, arguments_json, arguments_hash, requester_actor,
       status, replaced_by, decided_by, decided_at, created_at, updated_at
FROM approvals
WHERE owner_id = ?
ORDER BY created_at ASC, id ASC;

-- name: ListApprovalsBySession :many
SELECT id, owner_id, session_id, run_id, message_id, tool_call_id, tool_name,
       action_summary, arguments_json, arguments_hash, requester_actor,
       status, replaced_by, decided_by, decided_at, created_at, updated_at
FROM approvals
WHERE owner_id = ? AND session_id = ?
ORDER BY created_at ASC, id ASC;

-- name: UpdateApprovalDecision :exec
UPDATE approvals
SET status = ?, decided_by = ?, decided_at = ?, updated_at = ?
WHERE id = ? AND owner_id = ?;

-- name: InvalidateApproval :exec
UPDATE approvals
SET status = ?, replaced_by = ?, updated_at = ?
WHERE id = ? AND owner_id = ?;

-- name: UpsertHandTask :one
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
RETURNING created_at, updated_at;

-- name: GetHandTask :one
SELECT id, owner_id, session_id, run_id, slot, driver, external_task_id,
       last_cursor, status, summary, result_json, created_at, updated_at
FROM hand_tasks
WHERE id = ? AND owner_id = ?;

-- name: ListHandTasksByOwner :many
SELECT id, owner_id, session_id, run_id, slot, driver, external_task_id,
       last_cursor, status, summary, result_json, created_at, updated_at
FROM hand_tasks
WHERE owner_id = ?
ORDER BY created_at ASC, id ASC;

-- name: ListHandTasksBySession :many
SELECT id, owner_id, session_id, run_id, slot, driver, external_task_id,
       last_cursor, status, summary, result_json, created_at, updated_at
FROM hand_tasks
WHERE owner_id = ? AND session_id = ?
ORDER BY created_at ASC, id ASC;

-- name: UpsertMemoryFile :one
INSERT INTO memory_files (owner_id, agent_id, path, layer, content, version, updated_at)
VALUES (?, ?, ?, ?, ?, 1, ?)
ON CONFLICT (owner_id, agent_id, path) DO UPDATE SET
	layer = excluded.layer,
	content = excluded.content,
	version = memory_files.version + 1,
	updated_at = excluded.updated_at
RETURNING version;

-- name: GetMemoryFile :one
SELECT owner_id, agent_id, path, layer, content, version, updated_at
FROM memory_files
WHERE owner_id = ? AND agent_id = ? AND path = ?;

-- name: ListMemoryFilesByAgent :many
SELECT owner_id, agent_id, path, layer, content, version, updated_at
FROM memory_files
WHERE owner_id = ? AND agent_id = ?
ORDER BY path ASC;

-- name: ListMemoryFilesByLayer :many
SELECT owner_id, agent_id, path, layer, content, version, updated_at
FROM memory_files
WHERE owner_id = ? AND agent_id = ? AND layer = ?
ORDER BY path ASC;

-- name: DeleteMemoryFile :execrows
DELETE FROM memory_files
WHERE owner_id = ? AND agent_id = ? AND path = ?;
