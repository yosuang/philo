package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/pgvector/pgvector-go"

	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/store"
)

func (s *Store) HasNativeVectorIndex() bool {
	return true
}

func (s *Store) PutMemoryFile(ctx context.Context, file domain.MemoryFile) (domain.MemoryFile, error) {
	if file.OwnerID == "" || file.AgentID == "" || !store.ValidMemoryLayer(file.Layer) {
		return domain.MemoryFile{}, fmt.Errorf("%w: ownerID, agentID, and valid memory layer are required", domain.ErrInvalidInput)
	}
	canonicalPath, err := domain.NormalizeMemoryPath(file.Path)
	if err != nil {
		return domain.MemoryFile{}, err
	}
	file.Path = canonicalPath

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.MemoryFile{}, err
	}
	defer tx.Rollback(ctx)

	if err := ensureAgentOwnedTx(ctx, tx, file.OwnerID, file.AgentID); err != nil {
		return domain.MemoryFile{}, err
	}

	now := nowUTC()
	err = tx.QueryRow(ctx, `
		INSERT INTO memory_files (owner_id, agent_id, path, layer, content, version, updated_at)
		VALUES ($1, $2, $3, $4, $5, 1, $6)
		ON CONFLICT (owner_id, agent_id, path) DO UPDATE SET
			layer = EXCLUDED.layer,
			content = EXCLUDED.content,
			version = memory_files.version + 1,
			updated_at = EXCLUDED.updated_at
		RETURNING version
	`, string(file.OwnerID), string(file.AgentID), file.Path, string(file.Layer), file.Content, now).Scan(&file.Version)
	if err != nil {
		return domain.MemoryFile{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.MemoryFile{}, err
	}
	file.UpdatedAt = now
	return file, nil
}

func (s *Store) GetMemoryFile(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, filePath string) (domain.MemoryFile, error) {
	canonicalPath, err := domain.NormalizeMemoryPath(filePath)
	if err != nil {
		return domain.MemoryFile{}, err
	}
	var mf domain.MemoryFile
	err = s.pool.QueryRow(ctx, `
		SELECT path, owner_id, agent_id, layer, content, version, updated_at
		FROM memory_files
		WHERE owner_id = $1 AND agent_id = $2 AND path = $3
	`, string(ownerID), string(agentID), canonicalPath).Scan(
		&mf.Path, &mf.OwnerID, &mf.AgentID, &mf.Layer, &mf.Content, &mf.Version, &mf.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.MemoryFile{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.MemoryFile{}, err
	}
	mf.UpdatedAt = mf.UpdatedAt.UTC()
	return mf, nil
}

func (s *Store) ListMemoryFiles(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, layer domain.MemoryLayer) ([]domain.MemoryFile, error) {
	var (
		rows pgx.Rows
		err  error
	)
	if layer != "" {
		rows, err = s.pool.Query(ctx, `
			SELECT path, owner_id, agent_id, layer, content, version, updated_at
			FROM memory_files
			WHERE owner_id = $1 AND agent_id = $2 AND layer = $3
			ORDER BY path ASC
		`, string(ownerID), string(agentID), string(layer))
	} else {
		rows, err = s.pool.Query(ctx, `
			SELECT path, owner_id, agent_id, layer, content, version, updated_at
			FROM memory_files
			WHERE owner_id = $1 AND agent_id = $2
			ORDER BY path ASC
		`, string(ownerID), string(agentID))
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.MemoryFile
	for rows.Next() {
		var mf domain.MemoryFile
		if err := rows.Scan(&mf.Path, &mf.OwnerID, &mf.AgentID, &mf.Layer, &mf.Content, &mf.Version, &mf.UpdatedAt); err != nil {
			return nil, err
		}
		mf.UpdatedAt = mf.UpdatedAt.UTC()
		out = append(out, mf)
	}
	return out, rows.Err()
}

func (s *Store) DeleteMemoryFile(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, filePath string) error {
	canonicalPath, err := domain.NormalizeMemoryPath(filePath)
	if err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `
		DELETE FROM memory_chunks
		WHERE owner_id = $1 AND agent_id = $2 AND file_path = $3
	`, string(ownerID), string(agentID), canonicalPath); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `
		DELETE FROM memory_files
		WHERE owner_id = $1 AND agent_id = $2 AND path = $3
	`, string(ownerID), string(agentID), canonicalPath)
	if err != nil {
		return err
	}
	if err := requireRows(tag); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) ReplaceMemoryChunksForFile(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, filePath string, layer domain.MemoryLayer, chunks []domain.MemoryChunk) error {
	if ownerID == "" || agentID == "" || !store.ValidMemoryLayer(layer) {
		return fmt.Errorf("%w: ownerID, agentID, and valid layer are required", domain.ErrInvalidInput)
	}
	canonicalPath, err := domain.NormalizeMemoryPath(filePath)
	if err != nil {
		return err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	if err := ensureAgentOwnedTx(ctx, tx, ownerID, agentID); err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, `
		DELETE FROM memory_chunks
		WHERE owner_id = $1 AND agent_id = $2 AND file_path = $3
	`, string(ownerID), string(agentID), canonicalPath); err != nil {
		return err
	}

	now := nowUTC()
	for i, ch := range chunks {
		id := ch.ID
		if id == "" {
			id = domain.MemoryChunkID(uuid.NewString())
		}
		idx := ch.ChunkIndex
		if idx == 0 && i > 0 {
			idx = i
		}
		vecLiteral := formatOptionalVector(ch.Embedding)
		if _, err := tx.Exec(ctx, `
			INSERT INTO memory_chunks (id, owner_id, agent_id, file_path, layer, chunk_index, context_prefix, content, embedding, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::text::vector, $10)
		`, string(id), string(ownerID), string(agentID), canonicalPath, string(layer), idx, ch.ContextPrefix, ch.Content, vecLiteral, now); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *Store) SearchMemoryChunks(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, queryText string, queryEmbedding []float32, limit int) ([]domain.ScoredMemoryChunk, error) {
	if ownerID == "" || agentID == "" {
		return nil, fmt.Errorf("%w: ownerID and agentID are required", domain.ErrInvalidInput)
	}
	if limit <= 0 {
		limit = 10
	}
	candidateLimit := max(limit*4, 50)

	var lexical []domain.MemoryChunk
	if strings.TrimSpace(queryText) != "" && len(store.ExtractQueryTokens(queryText)) > 0 {
		rows, err := s.pool.Query(ctx, `
			WITH q AS (
				SELECT CASE
					WHEN numnode(plainto_tsquery('simple', $3)) = 0 THEN NULL::tsquery
					ELSE replace(plainto_tsquery('simple', $3)::text, ' & ', ' | ')::tsquery
				END AS tsq
			)
			SELECT c.id, c.owner_id, c.agent_id, c.file_path, c.layer, c.chunk_index, c.context_prefix, c.content, c.embedding::text, c.updated_at
			FROM memory_chunks c, q
			WHERE q.tsq IS NOT NULL
			  AND c.owner_id = $1
			  AND c.agent_id = $2
			  AND to_tsvector('simple', c.context_prefix || ' ' || c.content) @@ q.tsq
			ORDER BY ts_rank_cd(to_tsvector('simple', c.context_prefix || ' ' || c.content), q.tsq) DESC, c.id ASC
			LIMIT $4
		`, string(ownerID), string(agentID), queryText, candidateLimit)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			ch, err := scanMemoryChunk(rows)
			if err != nil {
				rows.Close()
				return nil, err
			}
			lexical = append(lexical, ch)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}

	var vector []domain.MemoryChunk
	if len(queryEmbedding) > 0 && store.VectorNorm(queryEmbedding) > 0 {
		qVec := pgvector.NewVector(queryEmbedding).String()
		rows, err := s.pool.Query(ctx, `
			SELECT id, owner_id, agent_id, file_path, layer, chunk_index, context_prefix, content, embedding::text, updated_at
			FROM memory_chunks
			WHERE owner_id = $1
			  AND agent_id = $2
			  AND embedding IS NOT NULL
			  AND vector_dims(embedding) = $3
			  AND (embedding <=> $4::text::vector) <> 'NaN'::float8
			ORDER BY embedding <=> $4::text::vector ASC, id ASC
			LIMIT $5
		`, string(ownerID), string(agentID), len(queryEmbedding), qVec, candidateLimit)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			ch, err := scanMemoryChunk(rows)
			if err != nil {
				rows.Close()
				return nil, err
			}
			vector = append(vector, ch)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}

	if len(lexical) == 0 && len(vector) == 0 {
		return []domain.ScoredMemoryChunk{}, nil
	}
	return store.FuseRRF(lexical, vector, limit), nil
}

func formatOptionalVector(vec []float32) *string {
	if len(vec) == 0 {
		return nil
	}
	s := pgvector.NewVector(vec).String()
	return &s
}

func parseOptionalVector(raw sql.NullString) ([]float32, error) {
	if !raw.Valid || raw.String == "" {
		return nil, nil
	}
	var pv pgvector.Vector
	if err := pv.Parse(raw.String); err != nil {
		return nil, err
	}
	return pv.Slice(), nil
}

func scanMemoryChunk(r rowScanner) (domain.MemoryChunk, error) {
	var ch domain.MemoryChunk
	var vecRaw sql.NullString
	if err := r.Scan(
		&ch.ID, &ch.OwnerID, &ch.AgentID, &ch.FilePath, &ch.Layer,
		&ch.ChunkIndex, &ch.ContextPrefix, &ch.Content, &vecRaw, &ch.UpdatedAt,
	); err != nil {
		return domain.MemoryChunk{}, err
	}
	vec, err := parseOptionalVector(vecRaw)
	if err != nil {
		return domain.MemoryChunk{}, err
	}
	ch.Embedding = vec
	ch.UpdatedAt = ch.UpdatedAt.UTC()
	return ch, nil
}
