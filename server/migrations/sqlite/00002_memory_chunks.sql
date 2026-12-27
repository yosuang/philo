-- +goose Up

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

-- +goose StatementBegin
CREATE TRIGGER IF NOT EXISTS trg_memory_chunks_ai AFTER INSERT ON memory_chunks BEGIN
	INSERT INTO memory_chunks_fts(rowid, context_prefix, content)
	VALUES (NEW.rowid, NEW.context_prefix, NEW.content);
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER IF NOT EXISTS trg_memory_chunks_ad AFTER DELETE ON memory_chunks BEGIN
	DELETE FROM memory_chunks_fts WHERE rowid = OLD.rowid;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER IF NOT EXISTS trg_memory_chunks_au AFTER UPDATE ON memory_chunks BEGIN
	DELETE FROM memory_chunks_fts WHERE rowid = OLD.rowid;
	INSERT INTO memory_chunks_fts(rowid, context_prefix, content)
	VALUES (NEW.rowid, NEW.context_prefix, NEW.content);
END;
-- +goose StatementEnd

-- +goose Down

DROP TRIGGER IF EXISTS trg_memory_chunks_au;
DROP TRIGGER IF EXISTS trg_memory_chunks_ad;
DROP TRIGGER IF EXISTS trg_memory_chunks_ai;
DROP TABLE IF EXISTS memory_chunks_fts;
DROP TABLE IF EXISTS memory_chunks;
