package store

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
	"github.com/yosuang/philo/server/internal/store/pgdb"
)

func (s *pgStore) HasNativeVectorIndex() bool {
	return true
}

func (s *pgStore) PutMemoryFile(ctx context.Context, file domain.MemoryFile) (domain.MemoryFile, error) {
	if file.OwnerID == "" || file.AgentID == "" || !ValidMemoryLayer(file.Layer) {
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
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := pgdb.New(tx)

	if err := ensurePGAgentOwned(ctx, qtx, file.OwnerID, file.AgentID); err != nil {
		return domain.MemoryFile{}, err
	}

	now := nowUTC()
	ver, err := qtx.UpsertMemoryFile(ctx, pgdb.UpsertMemoryFileParams{
		OwnerID:   string(file.OwnerID),
		AgentID:   string(file.AgentID),
		Path:      file.Path,
		Layer:     string(file.Layer),
		Content:   file.Content,
		UpdatedAt: pgTimestamp(now),
	})
	if err != nil {
		return domain.MemoryFile{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.MemoryFile{}, err
	}
	file.Version = ver
	file.UpdatedAt = now
	return file, nil
}

func (s *pgStore) GetMemoryFile(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, filePath string) (domain.MemoryFile, error) {
	canonicalPath, err := domain.NormalizeMemoryPath(filePath)
	if err != nil {
		return domain.MemoryFile{}, err
	}
	row, err := s.q.GetMemoryFile(ctx, pgdb.GetMemoryFileParams{
		OwnerID: string(ownerID),
		AgentID: string(agentID),
		Path:    canonicalPath,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.MemoryFile{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.MemoryFile{}, err
	}
	return pgMemoryFileToDomain(row), nil
}

func (s *pgStore) ListMemoryFiles(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, layer domain.MemoryLayer) ([]domain.MemoryFile, error) {
	var (
		rows []pgdb.MemoryFile
		err  error
	)
	if layer != "" {
		rows, err = s.q.ListMemoryFilesByLayer(ctx, pgdb.ListMemoryFilesByLayerParams{
			OwnerID: string(ownerID),
			AgentID: string(agentID),
			Layer:   string(layer),
		})
	} else {
		rows, err = s.q.ListMemoryFilesByAgent(ctx, pgdb.ListMemoryFilesByAgentParams{
			OwnerID: string(ownerID),
			AgentID: string(agentID),
		})
	}
	if err != nil {
		return nil, err
	}
	out := make([]domain.MemoryFile, 0, len(rows))
	for _, r := range rows {
		out = append(out, pgMemoryFileToDomain(r))
	}
	return out, nil
}

func (s *pgStore) DeleteMemoryFile(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, filePath string) error {
	canonicalPath, err := domain.NormalizeMemoryPath(filePath)
	if err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := pgdb.New(tx)

	if _, err := tx.Exec(ctx, `
		DELETE FROM memory_chunks
		WHERE owner_id = $1 AND agent_id = $2 AND file_path = $3
	`, string(ownerID), string(agentID), canonicalPath); err != nil {
		return err
	}
	n, err := qtx.DeleteMemoryFile(ctx, pgdb.DeleteMemoryFileParams{
		OwnerID: string(ownerID),
		AgentID: string(agentID),
		Path:    canonicalPath,
	})
	if err != nil {
		return err
	}
	if err := requireRowsCount(n); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *pgStore) ReplaceMemoryChunksForFile(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, filePath string, layer domain.MemoryLayer, chunks []domain.MemoryChunk) error {
	if ownerID == "" || agentID == "" || !ValidMemoryLayer(layer) {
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
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := pgdb.New(tx)

	if err := ensurePGAgentOwned(ctx, qtx, ownerID, agentID); err != nil {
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

func (s *pgStore) SearchMemoryChunks(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, queryText string, queryEmbedding []float32, limit int) ([]domain.ScoredMemoryChunk, error) {
	if ownerID == "" || agentID == "" {
		return nil, fmt.Errorf("%w: ownerID and agentID are required", domain.ErrInvalidInput)
	}
	if limit <= 0 {
		limit = 10
	}
	candidateLimit := max(limit*4, 50)

	var lexical []domain.MemoryChunk
	if strings.TrimSpace(queryText) != "" && len(ExtractQueryTokens(queryText)) > 0 {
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
			ch, err := scanPGMemoryChunk(rows)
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
	if len(queryEmbedding) > 0 && VectorNorm(queryEmbedding) > 0 {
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
			ch, err := scanPGMemoryChunk(rows)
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
	return FuseRRF(lexical, vector, limit), nil
}

func pgMemoryFileToDomain(r pgdb.MemoryFile) domain.MemoryFile {
	return domain.MemoryFile{
		Path:      r.Path,
		OwnerID:   domain.OwnerID(r.OwnerID),
		AgentID:   domain.AgentID(r.AgentID),
		Layer:     domain.MemoryLayer(r.Layer),
		Content:   r.Content,
		Version:   r.Version,
		UpdatedAt: r.UpdatedAt.Time.UTC(),
	}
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

func scanPGMemoryChunk(r rowScanner) (domain.MemoryChunk, error) {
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
