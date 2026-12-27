package store

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/store/sqlitedb"
)

func (s *sqliteStore) PutMemoryFile(ctx context.Context, file domain.MemoryFile) (domain.MemoryFile, error) {
	if file.OwnerID == "" || file.AgentID == "" || !ValidMemoryLayer(file.Layer) {
		return domain.MemoryFile{}, fmt.Errorf("%w: ownerID, agentID, and valid memory layer are required", domain.ErrInvalidInput)
	}
	canonicalPath, err := domain.NormalizeMemoryPath(file.Path)
	if err != nil {
		return domain.MemoryFile{}, err
	}
	file.Path = canonicalPath

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return domain.MemoryFile{}, err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.wq.WithTx(tx)

	if err := ensureSQLiteAgentOwned(ctx, qtx, file.OwnerID, file.AgentID); err != nil {
		return domain.MemoryFile{}, err
	}

	now := nowUTC()
	ver, err := qtx.UpsertMemoryFile(ctx, sqlitedb.UpsertMemoryFileParams{
		OwnerID:   string(file.OwnerID),
		AgentID:   string(file.AgentID),
		Path:      file.Path,
		Layer:     string(file.Layer),
		Content:   file.Content,
		UpdatedAt: toNanos(now),
	})
	if err != nil {
		return domain.MemoryFile{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.MemoryFile{}, err
	}
	file.Version = ver
	file.UpdatedAt = now
	return file, nil
}

func (s *sqliteStore) GetMemoryFile(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, filePath string) (domain.MemoryFile, error) {
	canonicalPath, err := domain.NormalizeMemoryPath(filePath)
	if err != nil {
		return domain.MemoryFile{}, err
	}
	row, err := s.rq.GetMemoryFile(ctx, sqlitedb.GetMemoryFileParams{
		OwnerID: string(ownerID),
		AgentID: string(agentID),
		Path:    canonicalPath,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return domain.MemoryFile{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.MemoryFile{}, err
	}
	return sqliteMemoryFileToDomain(row), nil
}

func (s *sqliteStore) ListMemoryFiles(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, layer domain.MemoryLayer) ([]domain.MemoryFile, error) {
	var (
		rows []sqlitedb.MemoryFile
		err  error
	)
	if layer != "" {
		rows, err = s.rq.ListMemoryFilesByLayer(ctx, sqlitedb.ListMemoryFilesByLayerParams{
			OwnerID: string(ownerID),
			AgentID: string(agentID),
			Layer:   string(layer),
		})
	} else {
		rows, err = s.rq.ListMemoryFilesByAgent(ctx, sqlitedb.ListMemoryFilesByAgentParams{
			OwnerID: string(ownerID),
			AgentID: string(agentID),
		})
	}
	if err != nil {
		return nil, err
	}
	out := make([]domain.MemoryFile, 0, len(rows))
	for _, r := range rows {
		out = append(out, sqliteMemoryFileToDomain(r))
	}
	return out, nil
}

func (s *sqliteStore) DeleteMemoryFile(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, filePath string) error {
	canonicalPath, err := domain.NormalizeMemoryPath(filePath)
	if err != nil {
		return err
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.wq.WithTx(tx)

	if _, err := tx.ExecContext(ctx, `
		DELETE FROM memory_chunks
		WHERE owner_id = ? AND agent_id = ? AND file_path = ?
	`, string(ownerID), string(agentID), canonicalPath); err != nil {
		return err
	}
	n, err := qtx.DeleteMemoryFile(ctx, sqlitedb.DeleteMemoryFileParams{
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
	return tx.Commit()
}

func (s *sqliteStore) ReplaceMemoryChunksForFile(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, filePath string, layer domain.MemoryLayer, chunks []domain.MemoryChunk) error {
	if ownerID == "" || agentID == "" || !ValidMemoryLayer(layer) {
		return fmt.Errorf("%w: ownerID, agentID, and valid layer are required", domain.ErrInvalidInput)
	}
	canonicalPath, err := domain.NormalizeMemoryPath(filePath)
	if err != nil {
		return err
	}

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	qtx := s.wq.WithTx(tx)

	if err := ensureSQLiteAgentOwned(ctx, qtx, ownerID, agentID); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `
		DELETE FROM memory_chunks
		WHERE owner_id = ? AND agent_id = ? AND file_path = ?
	`, string(ownerID), string(agentID), canonicalPath); err != nil {
		return err
	}

	nowNs := toNanos(nowUTC())
	for i, ch := range chunks {
		id := ch.ID
		if id == "" {
			id = domain.MemoryChunkID(uuid.NewString())
		}
		idx := ch.ChunkIndex
		if idx == 0 && i > 0 {
			idx = i
		}
		embBlob := EncodeFloat32LE(ch.Embedding)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO memory_chunks (id, owner_id, agent_id, file_path, layer, chunk_index, context_prefix, content, embedding, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, string(id), string(ownerID), string(agentID), canonicalPath, string(layer), idx, ch.ContextPrefix, ch.Content, embBlob, nowNs); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *sqliteStore) SearchMemoryChunks(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, queryText string, queryEmbedding []float32, limit int) ([]domain.ScoredMemoryChunk, error) {
	if ownerID == "" || agentID == "" {
		return nil, fmt.Errorf("%w: ownerID and agentID are required", domain.ErrInvalidInput)
	}
	if limit <= 0 {
		limit = 10
	}
	candidateLimit := max(limit*4, 50)

	ftsQuery := BuildFTS5Query(queryText)
	var lexical []domain.MemoryChunk
	if ftsQuery != "" {
		if err := func() error {
			rows, err := s.reader.QueryContext(ctx, `
			SELECT c.id, c.owner_id, c.agent_id, c.file_path, c.layer, c.chunk_index, c.context_prefix, c.content, c.embedding, c.updated_at
			FROM memory_chunks_fts
			JOIN memory_chunks c ON c.rowid = memory_chunks_fts.rowid
			WHERE memory_chunks_fts MATCH ?
			  AND c.owner_id = ?
			  AND c.agent_id = ?
			ORDER BY bm25(memory_chunks_fts) ASC, c.id ASC
			LIMIT ?
		`, ftsQuery, string(ownerID), string(agentID), candidateLimit)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				ch, err := scanSQLiteMemoryChunk(rows)
				if err != nil {
					return err
				}
				lexical = append(lexical, ch)
			}
			return rows.Err()
		}(); err != nil {
			return nil, err
		}
	}

	var vector []domain.MemoryChunk
	queryNorm := VectorNorm(queryEmbedding)
	if len(queryEmbedding) > 0 && queryNorm > 0 {
		expectedBytes := len(queryEmbedding) * 4
		type scoredVec struct {
			chunk domain.MemoryChunk
			sim   float64
		}
		var candidates []scoredVec
		if err := func() error {
			rows, err := s.reader.QueryContext(ctx, `
			SELECT id, owner_id, agent_id, file_path, layer, chunk_index, context_prefix, content, embedding, updated_at
			FROM memory_chunks
			WHERE owner_id = ? AND agent_id = ? AND embedding IS NOT NULL AND length(embedding) = ?
		`, string(ownerID), string(agentID), expectedBytes)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var ch domain.MemoryChunk
				var blob []byte
				var updatedNs int64
				if err := rows.Scan(
					&ch.ID, &ch.OwnerID, &ch.AgentID, &ch.FilePath, &ch.Layer,
					&ch.ChunkIndex, &ch.ContextPrefix, &ch.Content, &blob, &updatedNs,
				); err != nil {
					return err
				}
				sim, ok := CosineSimilarityFloat32LE(queryEmbedding, queryNorm, blob)
				if !ok {
					continue
				}
				ch.Embedding = DecodeFloat32LE(blob)
				ch.UpdatedAt = fromNanos(updatedNs)
				candidates = append(candidates, scoredVec{chunk: ch, sim: sim})
			}
			return rows.Err()
		}(); err != nil {
			return nil, err
		}

		slices.SortFunc(candidates, func(a, b scoredVec) int {
			if a.sim != b.sim {
				if a.sim > b.sim {
					return -1
				}
				return 1
			}
			return cmp.Compare(a.chunk.ID, b.chunk.ID)
		})
		if len(candidates) > candidateLimit {
			candidates = candidates[:candidateLimit]
		}
		vector = make([]domain.MemoryChunk, len(candidates))
		for i, c := range candidates {
			vector[i] = c.chunk
		}
	}

	if len(lexical) == 0 && len(vector) == 0 {
		return []domain.ScoredMemoryChunk{}, nil
	}
	return FuseRRF(lexical, vector, limit), nil
}

func sqliteMemoryFileToDomain(r sqlitedb.MemoryFile) domain.MemoryFile {
	return domain.MemoryFile{
		Path:      r.Path,
		OwnerID:   domain.OwnerID(r.OwnerID),
		AgentID:   domain.AgentID(r.AgentID),
		Layer:     domain.MemoryLayer(r.Layer),
		Content:   r.Content,
		Version:   r.Version,
		UpdatedAt: fromNanos(r.UpdatedAt),
	}
}

func scanSQLiteMemoryChunk(r rowScanner) (domain.MemoryChunk, error) {
	var ch domain.MemoryChunk
	var blob []byte
	var updatedNs int64
	if err := r.Scan(
		&ch.ID, &ch.OwnerID, &ch.AgentID, &ch.FilePath, &ch.Layer,
		&ch.ChunkIndex, &ch.ContextPrefix, &ch.Content, &blob, &updatedNs,
	); err != nil {
		return domain.MemoryChunk{}, err
	}
	ch.Embedding = DecodeFloat32LE(blob)
	ch.UpdatedAt = fromNanos(updatedNs)
	return ch, nil
}
