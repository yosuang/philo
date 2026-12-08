package sqlite

const schemaDDL = `
CREATE TABLE IF NOT EXISTS secrets (
	owner_id   TEXT NOT NULL,
	secret_id  TEXT NOT NULL,
	nonce      BLOB NOT NULL,
	ciphertext BLOB NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (owner_id, secret_id)
);

CREATE TABLE IF NOT EXISTS model_endpoints (
	owner_id            TEXT NOT NULL,
	id                  TEXT NOT NULL,
	label               TEXT NOT NULL,
	dialect             TEXT NOT NULL,
	base_url            TEXT NOT NULL,
	api_key_secret_id   TEXT NOT NULL,
	static_headers_json TEXT NOT NULL,
	session_header_name TEXT NOT NULL,
	allow_plain_http    INTEGER NOT NULL,
	created_at          INTEGER NOT NULL,
	updated_at          INTEGER NOT NULL,
	PRIMARY KEY (owner_id, id)
);

CREATE TABLE IF NOT EXISTS role_bindings (
	owner_id    TEXT NOT NULL,
	role        TEXT NOT NULL,
	endpoint_id TEXT NOT NULL,
	model_id    TEXT NOT NULL,
	updated_at  INTEGER NOT NULL,
	PRIMARY KEY (owner_id, role),
	FOREIGN KEY (owner_id, endpoint_id) REFERENCES model_endpoints(owner_id, id) ON DELETE CASCADE
);

CREATE TABLE IF NOT EXISTS agents (
	id               TEXT PRIMARY KEY,
	owner_id         TEXT NOT NULL,
	name             TEXT NOT NULL,
	instructions     TEXT NOT NULL,
	default_model_id TEXT NOT NULL,
	sandbox_driver   TEXT NOT NULL,
	coding_driver    TEXT NOT NULL,
	created_at       INTEGER NOT NULL,
	updated_at       INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_agents_owner ON agents(owner_id, created_at);

CREATE TABLE IF NOT EXISTS sessions (
	id                    TEXT PRIMARY KEY,
	owner_id              TEXT NOT NULL,
	agent_id              TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
	is_default            INTEGER NOT NULL,
	taints                TEXT NOT NULL,
	active_checkpoint_seq INTEGER NOT NULL DEFAULT 0,
	high_water            INTEGER NOT NULL DEFAULT 0,
	min_retained_cursor   INTEGER NOT NULL DEFAULT 0,
	last_message_seq      INTEGER NOT NULL DEFAULT 0,
	created_at            INTEGER NOT NULL,
	updated_at            INTEGER NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_sessions_one_default ON sessions(owner_id, agent_id) WHERE is_default = 1;
CREATE INDEX IF NOT EXISTS idx_sessions_owner_agent ON sessions(owner_id, agent_id);

CREATE TABLE IF NOT EXISTS idempotency_keys (
	owner_id        TEXT NOT NULL,
	session_id      TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	idempotency_key TEXT NOT NULL,
	payload_hash    TEXT NOT NULL,
	turn_id         TEXT NOT NULL,
	message_id      TEXT NOT NULL,
	event_cursor    INTEGER NOT NULL,
	inbox_event_id  TEXT NOT NULL,
	created_at      INTEGER NOT NULL,
	PRIMARY KEY (owner_id, session_id, idempotency_key)
);

CREATE TABLE IF NOT EXISTS messages (
	id             TEXT PRIMARY KEY,
	session_id     TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	owner_id       TEXT NOT NULL,
	turn_id        TEXT NOT NULL,
	seq            INTEGER NOT NULL,
	role           TEXT NOT NULL,
	status         TEXT NOT NULL,
	parts_json     TEXT NOT NULL,
	upstream_model TEXT NOT NULL,
	error_json     TEXT,
	metadata_json  TEXT NOT NULL,
	created_at     INTEGER NOT NULL,
	updated_at     INTEGER NOT NULL,
	UNIQUE (session_id, seq)
);

CREATE TABLE IF NOT EXISTS compaction_checkpoints (
	id                  TEXT PRIMARY KEY,
	session_id          TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	owner_id            TEXT NOT NULL,
	covered_through_seq INTEGER NOT NULL,
	summary_markdown    TEXT NOT NULL,
	active_facts_json   TEXT NOT NULL,
	created_at          INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_checkpoints_session ON compaction_checkpoints(session_id, covered_through_seq DESC, created_at DESC);

CREATE TABLE IF NOT EXISTS business_events (
	session_id   TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	cursor       INTEGER NOT NULL,
	owner_id     TEXT NOT NULL,
	event_type   TEXT NOT NULL,
	payload_json BLOB NOT NULL,
	created_at   INTEGER NOT NULL,
	PRIMARY KEY (session_id, cursor)
);

CREATE TABLE IF NOT EXISTS session_leases (
	session_id TEXT PRIMARY KEY REFERENCES sessions(id) ON DELETE CASCADE,
	holder_id  TEXT NOT NULL,
	run_id     TEXT NOT NULL,
	expires_at INTEGER NOT NULL,
	epoch      INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS runs (
	id               TEXT PRIMARY KEY,
	owner_id         TEXT NOT NULL,
	session_id       TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	trigger_event_id TEXT NOT NULL,
	state            TEXT NOT NULL,
	error_json       TEXT,
	started_at       INTEGER NOT NULL,
	updated_at       INTEGER NOT NULL,
	completed_at     INTEGER
);

CREATE INDEX IF NOT EXISTS idx_runs_owner_session ON runs(owner_id, session_id);

CREATE TABLE IF NOT EXISTS inbox_events (
	id               TEXT PRIMARY KEY,
	owner_id         TEXT NOT NULL,
	session_id       TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	kind             TEXT NOT NULL,
	dedup_key        TEXT NOT NULL,
	payload_json     BLOB NOT NULL,
	status           TEXT NOT NULL,
	available_at     INTEGER NOT NULL,
	claimed_by       TEXT NOT NULL,
	claim_expires_at INTEGER,
	created_at       INTEGER NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_inbox_dedup ON inbox_events(session_id, dedup_key) WHERE dedup_key <> '';
CREATE INDEX IF NOT EXISTS idx_inbox_due ON inbox_events(status, available_at, claim_expires_at);

CREATE TABLE IF NOT EXISTS timers (
	id               TEXT PRIMARY KEY,
	owner_id         TEXT NOT NULL,
	session_id       TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	name             TEXT NOT NULL,
	cron_expr        TEXT NOT NULL,
	next_fire_at     INTEGER NOT NULL,
	prompt           TEXT NOT NULL,
	enabled          INTEGER NOT NULL,
	last_fired_at    INTEGER,
	claimed_by       TEXT NOT NULL DEFAULT '',
	claim_expires_at INTEGER,
	created_at       INTEGER NOT NULL,
	updated_at       INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_timers_due ON timers(enabled, next_fire_at, claim_expires_at);

CREATE TABLE IF NOT EXISTS approvals (
	id              TEXT PRIMARY KEY,
	owner_id        TEXT NOT NULL,
	session_id      TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	run_id          TEXT NOT NULL,
	message_id      TEXT NOT NULL,
	tool_call_id    TEXT NOT NULL,
	tool_name       TEXT NOT NULL,
	action_summary  TEXT NOT NULL,
	arguments_json  TEXT NOT NULL,
	arguments_hash  TEXT NOT NULL,
	requester_actor TEXT NOT NULL,
	status          TEXT NOT NULL,
	replaced_by     TEXT,
	decided_by      TEXT NOT NULL,
	decided_at      INTEGER,
	created_at      INTEGER NOT NULL,
	updated_at      INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_approvals_owner_session ON approvals(owner_id, session_id, created_at);

CREATE TABLE IF NOT EXISTS hand_tasks (
	id               TEXT PRIMARY KEY,
	owner_id         TEXT NOT NULL,
	session_id       TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
	run_id           TEXT NOT NULL,
	slot             TEXT NOT NULL,
	driver           TEXT NOT NULL,
	external_task_id TEXT NOT NULL,
	last_cursor      TEXT NOT NULL,
	status           TEXT NOT NULL,
	summary          TEXT NOT NULL,
	result_json      TEXT NOT NULL,
	created_at       INTEGER NOT NULL,
	updated_at       INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_hand_tasks_owner_session ON hand_tasks(owner_id, session_id, created_at);

CREATE TABLE IF NOT EXISTS memory_files (
	owner_id   TEXT NOT NULL,
	agent_id   TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
	path       TEXT NOT NULL,
	layer      TEXT NOT NULL,
	content    TEXT NOT NULL,
	version    INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (owner_id, agent_id, path)
);

CREATE TABLE IF NOT EXISTS memory_chunks (
	rowid          INTEGER PRIMARY KEY AUTOINCREMENT,
	id             TEXT NOT NULL UNIQUE,
	owner_id       TEXT NOT NULL,
	agent_id       TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
	file_path      TEXT NOT NULL,
	layer          TEXT NOT NULL,
	chunk_index    INTEGER NOT NULL,
	context_prefix TEXT NOT NULL,
	content        TEXT NOT NULL,
	embedding      BLOB,
	updated_at     INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_memory_chunks_file ON memory_chunks(owner_id, agent_id, file_path);

CREATE VIRTUAL TABLE IF NOT EXISTS memory_chunks_fts USING fts5(
	context_prefix,
	content,
	tokenize='unicode61'
);

CREATE TRIGGER IF NOT EXISTS trg_memory_chunks_ai AFTER INSERT ON memory_chunks BEGIN
	INSERT INTO memory_chunks_fts(rowid, context_prefix, content)
	VALUES (NEW.rowid, NEW.context_prefix, NEW.content);
END;

CREATE TRIGGER IF NOT EXISTS trg_memory_chunks_ad AFTER DELETE ON memory_chunks BEGIN
	DELETE FROM memory_chunks_fts WHERE rowid = OLD.rowid;
END;

CREATE TRIGGER IF NOT EXISTS trg_memory_chunks_au AFTER UPDATE ON memory_chunks BEGIN
	DELETE FROM memory_chunks_fts WHERE rowid = OLD.rowid;
	INSERT INTO memory_chunks_fts(rowid, context_prefix, content)
	VALUES (NEW.rowid, NEW.context_prefix, NEW.content);
END;
`
