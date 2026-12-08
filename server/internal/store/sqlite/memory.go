package sqlite

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/store"
)

func (s *Store) PutMemoryFile(ctx context.Context, file domain.MemoryFile) (domain.MemoryFile, error) {
	if file.OwnerID == "" || file.AgentID == "" || !store.ValidMemoryLayer(file.Layer) {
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
	defer tx.Rollback()

	if err := ensureAgentOwnedTx(ctx, tx, file.OwnerID, file.AgentID); err != nil {
		return domain.MemoryFile{}, err
	}

	now := nowUTC()
	err = tx.QueryRowContext(ctx, `
		INSERT INTO memory_files (owner_id, agent_id, path, layer, content, version, updated_at)
		VALUES (?, ?, ?, ?, ?, 1, ?)
		ON CONFLICT (owner_id, agent_id, path) DO UPDATE SET
			layer = excluded.layer,
			content = excluded.content,
			version = memory_files.version + 1,
			updated_at = excluded.updated_at
		RETURNING version
	`, string(file.OwnerID), string(file.AgentID), file.Path, string(file.Layer), file.Content, toNanos(now)).Scan(&file.Version)
	if err != nil {
		return domain.MemoryFile{}, err
	}
	if err := tx.Commit(); err != nil {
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
	var updatedNs int64
	err = s.reader.QueryRowContext(ctx, `
		SELECT path, owner_id, agent_id, layer, content, version, updated_at
		FROM memory_files
		WHERE owner_id = ? AND agent_id = ? AND path = ?
	`, string(ownerID), string(agentID), canonicalPath).Scan(
		&mf.Path, &mf.OwnerID, &mf.AgentID, &mf.Layer, &mf.Content, &mf.Version, &updatedNs,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.MemoryFile{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.MemoryFile{}, err
	}
	mf.UpdatedAt = fromNanos(updatedNs)
	return mf, nil
}

func (s *Store) ListMemoryFiles(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, layer domain.MemoryLayer) ([]domain.MemoryFile, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if layer != "" {
		rows, err = s.reader.QueryContext(ctx, `
			SELECT path, owner_id, agent_id, layer, content, version, updated_at
			FROM memory_files
			WHERE owner_id = ? AND agent_id = ? AND layer = ?
			ORDER BY path ASC
		`, string(ownerID), string(agentID), string(layer))
	} else {
		rows, err = s.reader.QueryContext(ctx, `
			SELECT path, owner_id, agent_id, layer, content, version, updated_at
			FROM memory_files
			WHERE owner_id = ? AND agent_id = ?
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
		var updatedNs int64
		if err := rows.Scan(&mf.Path, &mf.OwnerID, &mf.AgentID, &mf.Layer, &mf.Content, &mf.Version, &updatedNs); err != nil {
			return nil, err
		}
		mf.UpdatedAt = fromNanos(updatedNs)
		out = append(out, mf)
	}
	return out, rows.Err()
}

func (s *Store) DeleteMemoryFile(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, filePath string) error {
	canonicalPath, err := domain.NormalizeMemoryPath(filePath)
	if err != nil {
		return err
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `
		DELETE FROM memory_chunks
		WHERE owner_id = ? AND agent_id = ? AND file_path = ?
	`, string(ownerID), string(agentID), canonicalPath); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `
		DELETE FROM memory_files
		WHERE owner_id = ? AND agent_id = ? AND path = ?
	`, string(ownerID), string(agentID), canonicalPath)
	if err != nil {
		return err
	}
	if err := requireRowsAffected(res); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ReplaceMemoryChunksForFile(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, filePath string, layer domain.MemoryLayer, chunks []domain.MemoryChunk) error {
	if ownerID == "" || agentID == "" || !store.ValidMemoryLayer(layer) {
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
	defer tx.Rollback()

	if err := ensureAgentOwnedTx(ctx, tx, ownerID, agentID); err != nil {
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
		embBlob := store.EncodeFloat32LE(ch.Embedding)
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO memory_chunks (id, owner_id, agent_id, file_path, layer, chunk_index, context_prefix, content, embedding, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, string(id), string(ownerID), string(agentID), canonicalPath, string(layer), idx, ch.ContextPrefix, ch.Content, embBlob, nowNs); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) SearchMemoryChunks(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, queryText string, queryEmbedding []float32, limit int) ([]domain.ScoredMemoryChunk, error) {
	if ownerID == "" || agentID == "" {
		return nil, fmt.Errorf("%w: ownerID and agentID are required", domain.ErrInvalidInput)
	}
	if limit <= 0 {
		limit = 10
	}
	candidateLimit := max(limit*4, 50)

	ftsQuery := store.BuildFTS5Query(queryText)
	var lexical []domain.MemoryChunk
	if ftsQuery != "" {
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
	queryNorm := store.VectorNorm(queryEmbedding)
	if len(queryEmbedding) > 0 && queryNorm > 0 {
		expectedBytes := len(queryEmbedding) * 4
		rows, err := s.reader.QueryContext(ctx, `
			SELECT id, owner_id, agent_id, file_path, layer, chunk_index, context_prefix, content, embedding, updated_at
			FROM memory_chunks
			WHERE owner_id = ? AND agent_id = ? AND embedding IS NOT NULL AND length(embedding) = ?
		`, string(ownerID), string(agentID), expectedBytes)
		if err != nil {
			return nil, err
		}
		type scoredVec struct {
			chunk domain.MemoryChunk
			sim   float64
		}
		var candidates []scoredVec
		for rows.Next() {
			var ch domain.MemoryChunk
			var blob []byte
			var updatedNs int64
			if err := rows.Scan(
				&ch.ID, &ch.OwnerID, &ch.AgentID, &ch.FilePath, &ch.Layer,
				&ch.ChunkIndex, &ch.ContextPrefix, &ch.Content, &blob, &updatedNs,
			); err != nil {
				rows.Close()
				return nil, err
			}
			sim, ok := store.CosineSimilarityFloat32LE(queryEmbedding, queryNorm, blob)
			if !ok {
				continue
			}
			ch.Embedding = store.DecodeFloat32LE(blob)
			ch.UpdatedAt = fromNanos(updatedNs)
			candidates = append(candidates, scoredVec{chunk: ch, sim: sim})
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()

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
	return store.FuseRRF(lexical, vector, limit), nil
}

func scanMemoryChunk(r rowScanner) (domain.MemoryChunk, error) {
	var ch domain.MemoryChunk
	var blob []byte
	var updatedNs int64
	if err := r.Scan(
		&ch.ID, &ch.OwnerID, &ch.AgentID, &ch.FilePath, &ch.Layer,
		&ch.ChunkIndex, &ch.ContextPrefix, &ch.Content, &blob, &updatedNs,
	); err != nil {
		return domain.MemoryChunk{}, err
	}
	ch.Embedding = store.DecodeFloat32LE(blob)
	ch.UpdatedAt = fromNanos(updatedNs)
	return ch, nil
}
