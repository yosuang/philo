package httpapi

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/hands"
)

type discoveredModelDTO struct {
	ID           string                   `json:"id"`
	DisplayName  string                   `json:"displayName"`
	OwnedBy      string                   `json:"ownedBy,omitempty"`
	Capabilities domain.ModelCapabilities `json:"capabilities"`
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	pingCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	err := s.store.Ping(pingCtx)
	cancel()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"status": "unavailable",
			"driver": s.storeDriver,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status": "ok",
		"driver": s.storeDriver,
	})
}

func (s *Server) handlePutSecret(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "secret id is required")
		return
	}
	var req struct {
		Value string `json:"value"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.Value == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "secret value is required")
		return
	}
	if err := s.store.PutSecret(r.Context(), p.OwnerID, domain.SecretID(id), []byte(req.Value)); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"secretId": id,
		"stored":   true,
	})
}

func (s *Server) handleDeleteSecret(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "secret id is required")
		return
	}
	if err := s.store.DeleteSecret(r.Context(), p.OwnerID, domain.SecretID(id)); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"secretId": id,
		"deleted":  true,
	})
}

type modelEndpointRequest struct {
	ID                string            `json:"id"`
	Label             string            `json:"label"`
	Dialect           domain.DialectKind `json:"dialect"`
	BaseURL           string            `json:"baseUrl"`
	APIKeySecretID    string            `json:"apiKeySecretId"`
	StaticHeaders     map[string]string `json:"staticHeaders"`
	SessionHeaderName string            `json:"sessionHeaderName"`
	AllowPlainHTTP    bool              `json:"allowPlainHttp"`
}

func validateEndpointRequest(req modelEndpointRequest) string {
	switch req.Dialect {
	case domain.DialectAnthropicMessages, domain.DialectOpenAIResponses, domain.DialectOpenAIChat:
	default:
		return "valid dialect is required (anthropic-messages, openai-responses, or openai-chat)"
	}
	rawURL := strings.TrimSpace(req.BaseURL)
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return "valid baseUrl is required"
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme == "http" && !req.AllowPlainHTTP {
		return "plain HTTP baseUrl requires allowPlainHttp (enable 'Allow plain HTTP')"
	}
	if scheme != "https" && scheme != "http" {
		return "valid dialect and baseUrl are required"
	}
	return ""
}

func (s *Server) handleListModelEndpoints(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	eps, err := s.store.ListModelEndpoints(r.Context(), p.OwnerID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if eps == nil {
		eps = []domain.ModelEndpoint{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"endpoints": eps})
}

func (s *Server) handleCreateModelEndpoint(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	var req modelEndpointRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if msg := validateEndpointRequest(req); msg != "" {
		writeError(w, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	saved, err := s.store.UpsertModelEndpoint(r.Context(), domain.ModelEndpoint{
		ID:                domain.EndpointID(strings.TrimSpace(req.ID)),
		OwnerID:           p.OwnerID,
		Label:             strings.TrimSpace(req.Label),
		Dialect:           req.Dialect,
		BaseURL:           strings.TrimSpace(req.BaseURL),
		APIKeySecretID:    domain.SecretID(strings.TrimSpace(req.APIKeySecretID)),
		StaticHeaders:     req.StaticHeaders,
		SessionHeaderName: strings.TrimSpace(req.SessionHeaderName),
		AllowPlainHTTP:    req.AllowPlainHTTP,
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, saved)
}

func (s *Server) handlePutModelEndpoint(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "endpoint id is required")
		return
	}
	var req modelEndpointRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if msg := validateEndpointRequest(req); msg != "" {
		writeError(w, http.StatusBadRequest, "invalid_request", msg)
		return
	}
	saved, err := s.store.UpsertModelEndpoint(r.Context(), domain.ModelEndpoint{
		ID:                domain.EndpointID(id),
		OwnerID:           p.OwnerID,
		Label:             strings.TrimSpace(req.Label),
		Dialect:           req.Dialect,
		BaseURL:           strings.TrimSpace(req.BaseURL),
		APIKeySecretID:    domain.SecretID(strings.TrimSpace(req.APIKeySecretID)),
		StaticHeaders:     req.StaticHeaders,
		SessionHeaderName: strings.TrimSpace(req.SessionHeaderName),
		AllowPlainHTTP:    req.AllowPlainHTTP,
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleDeleteModelEndpoint(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "endpoint id is required")
		return
	}
	if err := s.store.DeleteModelEndpoint(r.Context(), p.OwnerID, domain.EndpointID(id)); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"endpointId": id,
		"deleted":    true,
	})
}

func (s *Server) handleListEndpointModels(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "endpoint id is required")
		return
	}
	if s.llmClient == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "llm client not configured")
		return
	}
	ep, err := s.store.GetModelEndpoint(r.Context(), p.OwnerID, domain.EndpointID(id))
	if err != nil {
		writeDomainError(w, err)
		return
	}
	discovered, err := s.llmClient.ListModels(r.Context(), ep)
	if err != nil {
		writeError(w, http.StatusBadGateway, "upstream_error", "failed to discover models from endpoint")
		return
	}
	out := make([]discoveredModelDTO, len(discovered))
	for i, m := range discovered {
		out[i] = discoveredModelDTO{
			ID:           m.ID,
			DisplayName:  m.DisplayName,
			OwnedBy:      m.OwnedBy,
			Capabilities: m.Capabilities,
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": out})
}

func (s *Server) handleGetRoleBindings(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	bindings, err := s.store.GetRoleBindings(r.Context(), p.OwnerID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if bindings == nil {
		bindings = []domain.RoleBinding{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"bindings": bindings})
}

func (s *Server) handlePutRoleBinding(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	role := domain.ModelRole(strings.TrimSpace(r.PathValue("role")))
	switch role {
	case domain.RoleBrainPrimary, domain.RoleBrainFast, domain.RoleMemoryEmbed, domain.RoleMemoryRerank:
	default:
		writeError(w, http.StatusBadRequest, "invalid_request", "unsupported model role")
		return
	}
	var req struct {
		EndpointID string `json:"endpointId"`
		ModelID    string `json:"modelId"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	epID := strings.TrimSpace(req.EndpointID)
	modelID := strings.TrimSpace(req.ModelID)
	if epID == "" || modelID == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "endpointId and modelId are required")
		return
	}
	saved, err := s.store.SetRoleBinding(r.Context(), domain.RoleBinding{
		OwnerID:    p.OwnerID,
		Role:       role,
		EndpointID: domain.EndpointID(epID),
		ModelID:    modelID,
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func (s *Server) handleGetHands(w http.ResponseWriter, r *http.Request) {
	sandboxDrivers := s.hands.SandboxDrivers()
	if sandboxDrivers == nil {
		sandboxDrivers = []string{}
	}
	codingDrivers := s.hands.CodingDrivers()
	if codingDrivers == nil {
		codingDrivers = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sandboxDrivers": sandboxDrivers,
		"codingDrivers":  codingDrivers,
	})
}

func (s *Server) validateHandDrivers(sandboxDriver, codingDriver string) bool {
	if sandboxDriver != "" {
		if _, err := s.hands.Sandbox(sandboxDriver); err != nil {
			return false
		}
	}
	if codingDriver != "" {
		if _, err := s.hands.Coding(codingDriver); err != nil {
			return false
		}
	}
	return true
}

func (s *Server) handleListAgents(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	agents, err := s.store.ListAgents(r.Context(), p.OwnerID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if agents == nil {
		agents = []domain.Agent{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"agents": agents})
}

func (s *Server) handleCreateAgent(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	var req struct {
		ID             string `json:"id"`
		Name           string `json:"name"`
		Instructions   string `json:"instructions"`
		DefaultModelID string `json:"defaultModelId"`
		SandboxDriver  string `json:"sandboxDriver"`
		CodingDriver   string `json:"codingDriver"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "agent name is required")
		return
	}
	sandboxDriver := strings.TrimSpace(req.SandboxDriver)
	if sandboxDriver == "" {
		sandboxDriver = hands.DriverSandboxNone
	}
	codingDriver := strings.TrimSpace(req.CodingDriver)
	if codingDriver == "" {
		codingDriver = hands.DriverCodingDisabled
	}
	if !s.validateHandDrivers(sandboxDriver, codingDriver) {
		writeError(w, http.StatusBadRequest, "invalid_request", "unknown sandboxDriver or codingDriver")
		return
	}
	created, err := s.store.CreateAgent(r.Context(), domain.Agent{
		ID:             domain.AgentID(strings.TrimSpace(req.ID)),
		OwnerID:        p.OwnerID,
		Name:           name,
		Instructions:   req.Instructions,
		DefaultModelID: strings.TrimSpace(req.DefaultModelID),
		SandboxDriver:  sandboxDriver,
		CodingDriver:   codingDriver,
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) handleGetAgent(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	id := domain.AgentID(strings.TrimSpace(r.PathValue("id")))
	agent, err := s.store.GetAgent(r.Context(), p.OwnerID, id)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, agent)
}

func (s *Server) handlePatchAgent(w http.ResponseWriter, r *http.Request) {
	p := principalFromContext(r.Context())
	id := domain.AgentID(strings.TrimSpace(r.PathValue("id")))
	cur, err := s.store.GetAgent(r.Context(), p.OwnerID, id)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	var req struct {
		Name           *string `json:"name"`
		Instructions   *string `json:"instructions"`
		DefaultModelID *string `json:"defaultModelId"`
		SandboxDriver  *string `json:"sandboxDriver"`
		CodingDriver   *string `json:"codingDriver"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.Name != nil {
		cur.Name = strings.TrimSpace(*req.Name)
		if cur.Name == "" {
			writeError(w, http.StatusBadRequest, "invalid_request", "agent name cannot be empty")
			return
		}
	}
	if req.Instructions != nil {
		cur.Instructions = *req.Instructions
	}
	if req.DefaultModelID != nil {
		cur.DefaultModelID = strings.TrimSpace(*req.DefaultModelID)
	}
	if req.SandboxDriver != nil {
		sd := strings.TrimSpace(*req.SandboxDriver)
		if sd == "" {
			sd = hands.DriverSandboxNone
		}
		cur.SandboxDriver = sd
	}
	if req.CodingDriver != nil {
		cd := strings.TrimSpace(*req.CodingDriver)
		if cd == "" {
			cd = hands.DriverCodingDisabled
		}
		cur.CodingDriver = cd
	}
	if !s.validateHandDrivers(cur.SandboxDriver, cur.CodingDriver) {
		writeError(w, http.StatusBadRequest, "invalid_request", "unknown sandboxDriver or codingDriver")
		return
	}
	updated, err := s.store.UpdateAgent(r.Context(), cur)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}
