package domain

import (
	"fmt"
	"path"
	"strings"
	"time"
)

type MemoryLayer string

const (
	MemoryWorking    MemoryLayer = "working"
	MemoryEpisodic   MemoryLayer = "episodic"
	MemorySemantic   MemoryLayer = "semantic"
	MemoryProcedural MemoryLayer = "procedural"
)

const memoryRootPrefix = "/memories/"

func NormalizeMemoryPath(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("%w: empty memory path", ErrInvalidInput)
	}
	if strings.ContainsRune(raw, 0) || strings.ContainsRune(raw, '\\') {
		return "", fmt.Errorf("%w: invalid character in memory path", ErrInvalidInput)
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("%w: control character in memory path", ErrInvalidInput)
		}
	}
	if !strings.HasPrefix(raw, "/") || strings.HasSuffix(raw, "/") {
		return "", fmt.Errorf("%w: memory path must name a file under /memories/", ErrInvalidInput)
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == ".." || seg == "." {
			return "", fmt.Errorf("%w: relative segment in memory path", ErrInvalidInput)
		}
	}
	cleaned := path.Clean(raw)
	if !strings.HasPrefix(cleaned, memoryRootPrefix) || len(cleaned) <= len(memoryRootPrefix) {
		return "", fmt.Errorf("%w: memory path must reside under /memories/", ErrInvalidInput)
	}
	return cleaned, nil
}

type MemoryFile struct {
	Path      string      `json:"path"`
	OwnerID   OwnerID     `json:"ownerId"`
	AgentID   AgentID     `json:"agentId"`
	Layer     MemoryLayer `json:"layer"`
	Content   string      `json:"content"`
	Version   int64       `json:"version"`
	UpdatedAt time.Time   `json:"updatedAt"`
}

type MemoryChunk struct {
	ID            MemoryChunkID `json:"id"`
	OwnerID       OwnerID       `json:"ownerId"`
	AgentID       AgentID       `json:"agentId"`
	FilePath      string        `json:"filePath"`
	Layer         MemoryLayer   `json:"layer"`
	ChunkIndex    int           `json:"chunkIndex"`
	ContextPrefix string        `json:"contextPrefix,omitempty"`
	Content       string        `json:"content"`
	Embedding     []float32     `json:"embedding,omitempty"`
	UpdatedAt     time.Time     `json:"updatedAt"`
}

type ScoredMemoryChunk struct {
	Chunk       MemoryChunk `json:"chunk"`
	LexicalRank int         `json:"lexicalRank"`
	VectorRank  int         `json:"vectorRank"`
	RRFScore    float64     `json:"rrfScore"`
}
