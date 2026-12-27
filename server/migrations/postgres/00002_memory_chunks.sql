-- +goose Up

CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE IF NOT EXISTS memory_chunks (
	id             TEXT PRIMARY KEY,
	owner_id       TEXT NOT NULL,
	agent_id       TEXT NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
	file_path      TEXT NOT NULL,
	layer          TEXT NOT NULL,
	chunk_index    INTEGER NOT NULL,
	context_prefix TEXT NOT NULL,
	content        TEXT NOT NULL,
	embedding      vector,
	updated_at     TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_memory_chunks_file ON memory_chunks(owner_id, agent_id, file_path);
CREATE INDEX IF NOT EXISTS idx_memory_chunks_fts ON memory_chunks USING GIN (to_tsvector('simple', context_prefix || ' ' || content));

-- +goose Down

DROP TABLE IF EXISTS memory_chunks;
