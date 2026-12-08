package httpapi

import (
	"net/http"
	"strings"
	"time"

	"github.com/yosuang/philo/server/internal/domain"
)

type consolidateResponseDTO struct {
	SpanHash     string            `json:"spanHash"`
	Skipped      bool              `json:"skipped"`
	WorkingFile  domain.MemoryFile `json:"workingFile"`
	SemanticFile domain.MemoryFile `json:"semanticFile"`
	EpisodicFile domain.MemoryFile `json:"episodicFile"`
}

func (s *Server) ensureAgentOwned(w http.ResponseWriter, r *http.Request) (domain.OwnerID, domain.AgentID, bool) {
	if s.memory == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "memory engine not configured")
		return "", "", false
	}
	p := principalFromContext(r.Context())
	agentID := domain.AgentID(strings.TrimSpace(r.PathValue("id")))
	if agentID == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "agent id is required")
		return "", "", false
	}
	if _, err := s.store.GetAgent(r.Context(), p.OwnerID, agentID); err != nil {
		writeDomainError(w, err)
		return "", "", false
	}
	return p.OwnerID, agentID, true
}

func (s *Server) handleGetAgentMemories(w http.ResponseWriter, r *http.Request) {
	ownerID, agentID, ok := s.ensureAgentOwned(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	if filePath := strings.TrimSpace(q.Get("path")); filePath != "" {
		mf, err := s.memory.ReadFile(r.Context(), ownerID, agentID, filePath)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, mf)
		return
	}
	layer := domain.MemoryLayer(strings.TrimSpace(q.Get("layer")))
	files, err := s.memory.ListFiles(r.Context(), ownerID, agentID, layer)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if files == nil {
		files = []domain.MemoryFile{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": files})
}

func (s *Server) handlePutAgentMemory(w http.ResponseWriter, r *http.Request) {
	ownerID, agentID, ok := s.ensureAgentOwned(w, r)
	if !ok {
		return
	}
	var req struct {
		Path    string `json:"path"`
		Layer   string `json:"layer"`
		Content string `json:"content"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	mf, err := s.memory.WriteFile(
		r.Context(),
		ownerID,
		agentID,
		domain.MemoryLayer(strings.TrimSpace(req.Layer)),
		req.Path,
		req.Content,
	)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, mf)
}

func (s *Server) handleDeleteAgentMemory(w http.ResponseWriter, r *http.Request) {
	ownerID, agentID, ok := s.ensureAgentOwned(w, r)
	if !ok {
		return
	}
	filePath := strings.TrimSpace(r.URL.Query().Get("path"))
	if filePath == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "path query parameter is required")
		return
	}
	if err := s.memory.DeleteFile(r.Context(), ownerID, agentID, filePath); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":    filePath,
		"deleted": true,
	})
}

func (s *Server) handleSearchAgentMemories(w http.ResponseWriter, r *http.Request) {
	ownerID, agentID, ok := s.ensureAgentOwned(w, r)
	if !ok {
		return
	}
	var req struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	hits, err := s.memory.Search(r.Context(), ownerID, agentID, req.Query, req.Limit)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if hits == nil {
		hits = []domain.ScoredMemoryChunk{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": hits})
}

func (s *Server) handleConsolidateAgentMemories(w http.ResponseWriter, r *http.Request) {
	ownerID, agentID, ok := s.ensureAgentOwned(w, r)
	if !ok {
		return
	}
	var req struct {
		SessionID string `json:"sessionId"`
		Day       string `json:"day"`
	}
	if !decodeOptionalJSONBody(w, r, &req) {
		return
	}

	var sessID domain.SessionID
	if trimmed := strings.TrimSpace(req.SessionID); trimmed != "" {
		sess, err := s.store.GetSession(r.Context(), ownerID, domain.SessionID(trimmed))
		if err != nil {
			writeDomainError(w, err)
			return
		}
		if sess.AgentID != agentID {
			writeError(w, http.StatusNotFound, "not_found", "session not found for agent")
			return
		}
		sessID = sess.ID
	} else {
		sess, err := s.store.OpenDefaultSession(r.Context(), ownerID, agentID)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		sessID = sess.ID
	}

	var day time.Time
	if trimmedDay := strings.TrimSpace(req.Day); trimmedDay != "" {
		parsed, err := time.Parse("2006-01-02", trimmedDay)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "day must be YYYY-MM-DD")
			return
		}
		day = parsed.UTC()
	}

	msgs, err := s.store.ListMessages(r.Context(), ownerID, sessID, 0, 5000)
	if err != nil {
		writeDomainError(w, err)
		return
	}

	res, err := s.memory.Consolidate(r.Context(), ownerID, agentID, msgs, day)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, consolidateResponseDTO{
		SpanHash:     res.SpanHash,
		Skipped:      res.Skipped,
		WorkingFile:  res.WorkingFile,
		SemanticFile: res.SemanticFile,
		EpisodicFile: res.EpisodicFile,
	})
}
