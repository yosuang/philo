package server

import (
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/pkg/protocol"
)

func (s *Server) GetAgentMemories(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	agentID := domain.AgentID(strings.TrimSpace(id))
	q := c.Request().URL.Query()
	if filePath := strings.TrimSpace(q.Get("path")); filePath != "" {
		mf, err := s.service.ReadMemoryFile(c.Request().Context(), p.OwnerID, agentID, filePath)
		if err != nil {
			return writeDomainError(c, err)
		}
		return c.JSON(http.StatusOK, mf)
	}
	layer := domain.MemoryLayer(strings.TrimSpace(q.Get("layer")))
	files, err := s.service.ListMemoryFiles(c.Request().Context(), p.OwnerID, agentID, layer)
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, map[string]any{"files": files})
}

func (s *Server) PutAgentMemory(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	agentID := domain.AgentID(strings.TrimSpace(id))
	var req protocol.PutMemoryRequest
	if ok, err := decodeJSONBody(c, &req); !ok {
		return err
	}
	mf, err := s.service.PutMemoryFile(c.Request().Context(), p.OwnerID, agentID, domain.MemoryLayer(strings.TrimSpace(req.Layer)), req.Path, req.Content)
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, mf)
}

func (s *Server) DeleteAgentMemory(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	agentID := domain.AgentID(strings.TrimSpace(id))
	filePath := strings.TrimSpace(c.Request().URL.Query().Get("path"))
	if err := s.service.DeleteMemoryFile(c.Request().Context(), p.OwnerID, agentID, filePath); err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, protocol.DeleteMemoryResponse{
		Path:    filePath,
		Deleted: true,
	})
}

func (s *Server) SearchAgentMemories(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	agentID := domain.AgentID(strings.TrimSpace(id))
	var req protocol.SearchMemoriesRequest
	if ok, err := decodeJSONBody(c, &req); !ok {
		return err
	}
	hits, err := s.service.SearchMemories(c.Request().Context(), p.OwnerID, agentID, req.Query, req.Limit)
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, map[string]any{"results": hits})
}

func (s *Server) ConsolidateAgentMemories(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	agentID := domain.AgentID(strings.TrimSpace(id))
	var req protocol.ConsolidateMemoriesRequest
	if ok, err := decodeOptionalJSONBody(c, &req); !ok {
		return err
	}
	res, err := s.service.ConsolidateMemories(c.Request().Context(), p.OwnerID, agentID, req.SessionID, req.Day)
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, res)
}
