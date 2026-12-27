package server

import (
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/runtime"
	"github.com/yosuang/philo/server/pkg/protocol"
)

func (s *Server) PutSecret(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	var req protocol.PutSecretRequest
	if ok, err := decodeJSONBody(c, &req); !ok {
		return err
	}
	if err := s.service.PutSecret(c.Request().Context(), p.OwnerID, id, req.Value); err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, protocol.PutSecretResponse{
		SecretID: strings.TrimSpace(id),
		Stored:   true,
	})
}

func (s *Server) DeleteSecret(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	if err := s.service.DeleteSecret(c.Request().Context(), p.OwnerID, id); err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, protocol.DeleteSecretResponse{
		SecretID: strings.TrimSpace(id),
		Deleted:  true,
	})
}

func (s *Server) ListModelEndpoints(c *echo.Context) error {
	p := principalFromContext(c.Request().Context())
	eps, err := s.service.ListModelEndpoints(c.Request().Context(), p.OwnerID)
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, map[string]any{"endpoints": eps})
}

func (s *Server) CreateModelEndpoint(c *echo.Context) error {
	p := principalFromContext(c.Request().Context())
	var req protocol.ModelEndpointRequest
	if ok, err := decodeJSONBody(c, &req); !ok {
		return err
	}
	saved, err := s.service.UpsertModelEndpoint(c.Request().Context(), p.OwnerID, modelEndpointInputFromDTO("", req), false)
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusCreated, saved)
}

func (s *Server) PutModelEndpoint(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	var req protocol.ModelEndpointRequest
	if ok, err := decodeJSONBody(c, &req); !ok {
		return err
	}
	saved, err := s.service.UpsertModelEndpoint(c.Request().Context(), p.OwnerID, modelEndpointInputFromDTO(id, req), true)
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, saved)
}

func (s *Server) DeleteModelEndpoint(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	if err := s.service.DeleteModelEndpoint(c.Request().Context(), p.OwnerID, id); err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, protocol.DeleteModelEndpointResponse{
		EndpointID: strings.TrimSpace(id),
		Deleted:    true,
	})
}

func (s *Server) ListEndpointModels(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	models, err := s.service.DiscoverEndpointModels(c.Request().Context(), p.OwnerID, id)
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, map[string]any{"models": models})
}

func (s *Server) GetRoleBindings(c *echo.Context) error {
	p := principalFromContext(c.Request().Context())
	bindings, err := s.service.GetRoleBindings(c.Request().Context(), p.OwnerID)
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, map[string]any{"bindings": bindings})
}

func (s *Server) PutRoleBinding(c *echo.Context, role string) error {
	p := principalFromContext(c.Request().Context())
	var req protocol.PutRoleBindingRequest
	if ok, err := decodeJSONBody(c, &req); !ok {
		return err
	}
	saved, err := s.service.PutRoleBinding(c.Request().Context(), p.OwnerID, role, req.EndpointID, req.ModelID)
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, saved)
}

func (s *Server) GetHands(c *echo.Context) error {
	sandboxDrivers, codingDrivers := s.service.ListHands()
	return c.JSON(http.StatusOK, protocol.HandsCatalog{
		SandboxDrivers: sandboxDrivers,
		CodingDrivers:  codingDrivers,
	})
}

func (s *Server) ListAgents(c *echo.Context) error {
	p := principalFromContext(c.Request().Context())
	agents, err := s.service.ListAgents(c.Request().Context(), p.OwnerID)
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, map[string]any{"agents": agents})
}

func (s *Server) CreateAgent(c *echo.Context) error {
	p := principalFromContext(c.Request().Context())
	var req protocol.CreateAgentRequest
	if ok, err := decodeJSONBody(c, &req); !ok {
		return err
	}
	created, err := s.service.CreateAgent(c.Request().Context(), p.OwnerID, runtime.CreateAgentInput{
		ID:             req.ID,
		Name:           req.Name,
		Instructions:   req.Instructions,
		DefaultModelID: req.DefaultModelID,
		SandboxDriver:  req.SandboxDriver,
		CodingDriver:   req.CodingDriver,
	})
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusCreated, created)
}

func (s *Server) GetAgent(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	agent, err := s.service.GetAgent(c.Request().Context(), p.OwnerID, domain.AgentID(strings.TrimSpace(id)))
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, agent)
}

func (s *Server) PatchAgent(c *echo.Context, id PathID) error {
	p := principalFromContext(c.Request().Context())
	var req protocol.PatchAgentRequest
	if ok, err := decodeJSONBody(c, &req); !ok {
		return err
	}
	updated, err := s.service.PatchAgent(c.Request().Context(), p.OwnerID, domain.AgentID(strings.TrimSpace(id)), runtime.PatchAgentInput{
		Name:           req.Name,
		Instructions:   req.Instructions,
		DefaultModelID: req.DefaultModelID,
		SandboxDriver:  req.SandboxDriver,
		CodingDriver:   req.CodingDriver,
	})
	if err != nil {
		return writeDomainError(c, err)
	}
	return c.JSON(http.StatusOK, updated)
}

func modelEndpointInputFromDTO(overrideID string, req protocol.ModelEndpointRequest) runtime.ModelEndpointInput {
	id := req.ID
	if overrideID != "" {
		id = overrideID
	}
	return runtime.ModelEndpointInput{
		ID:                id,
		Label:             req.Label,
		Dialect:           domain.DialectKind(req.Dialect),
		BaseURL:           req.BaseURL,
		APIKeySecretID:    req.APIKeySecretID,
		StaticHeaders:     req.StaticHeaders,
		SessionHeaderName: req.SessionHeaderName,
		AllowPlainHTTP:    req.AllowPlainHTTP,
	}
}
