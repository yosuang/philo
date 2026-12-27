package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	pctx "github.com/yosuang/philo/server/internal/context"
	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/events"
	"github.com/yosuang/philo/server/internal/hands"
	"github.com/yosuang/philo/server/internal/idempotency"
	"github.com/yosuang/philo/server/internal/llm"
	"github.com/yosuang/philo/server/internal/memory"
	"github.com/yosuang/philo/server/internal/store"
)

var (
	ErrServiceUnavailable = errors.New("service unavailable")
	ErrUpstreamError      = errors.New("upstream error")
)

type ServiceDependencies struct {
	Store      store.Store
	Secrets    *SecretBox
	LLMClient  *llm.Client
	RoleRouter *llm.RoleRouter
	Hands      *hands.Registry
	Memory     *memory.Engine
	Hub        *events.Hub
	Runtime    *Runtime
}

type Service struct {
	store     store.Store
	secrets   *SecretBox
	llmClient *llm.Client
	router    *llm.RoleRouter
	hands     *hands.Registry
	memory    *memory.Engine
	hub       *events.Hub
	runtime   *Runtime
}

func NewService(deps ServiceDependencies) *Service {
	handsReg := deps.Hands
	if handsReg == nil {
		handsReg = hands.NewDefaultRegistry()
	}
	return &Service{
		store:     deps.Store,
		secrets:   deps.Secrets,
		llmClient: deps.LLMClient,
		router:    deps.RoleRouter,
		hands:     handsReg,
		memory:    deps.Memory,
		hub:       deps.Hub,
		runtime:   deps.Runtime,
	}
}

type DiscoveredModel struct {
	ID           string                   `json:"id"`
	DisplayName  string                   `json:"displayName"`
	OwnedBy      string                   `json:"ownedBy,omitempty"`
	Capabilities domain.ModelCapabilities `json:"capabilities"`
}

type ModelEndpointInput struct {
	ID                string
	Label             string
	Dialect           domain.DialectKind
	BaseURL           string
	APIKeySecretID    string
	StaticHeaders     map[string]string
	SessionHeaderName string
	AllowPlainHTTP    bool
}

type CreateAgentInput struct {
	ID             string
	Name           string
	Instructions   string
	DefaultModelID string
	SandboxDriver  string
	CodingDriver   string
}

type PatchAgentInput struct {
	Name           *string
	Instructions   *string
	DefaultModelID *string
	SandboxDriver  *string
	CodingDriver   *string
}

type PostMessageInput struct {
	IdempotencyKey string
	Content        string
	Parts          []domain.ContentPart
	Metadata       map[string]string
}

type PostMessageResult struct {
	TurnID   domain.TurnID  `json:"turnId"`
	Replayed bool           `json:"replayed"`
	Message  domain.Message `json:"message"`
	Cursor   int64          `json:"cursor"`
}

type SessionSnapshot struct {
	Session   domain.Session    `json:"session"`
	HighWater int64             `json:"highWater"`
	Messages  []domain.Message  `json:"messages"`
	Approvals []domain.Approval `json:"approvals"`
	HandTasks []domain.HandTask `json:"handTasks"`
	Timers    []domain.Timer    `json:"timers"`
}

type SessionEventsResult struct {
	Events        []domain.BusinessEvent
	HighWater     int64
	CursorExpired bool
	Snapshot      *SessionSnapshot
}

type CompactSessionResult struct {
	Compacted  bool                         `json:"compacted"`
	Checkpoint *domain.CompactionCheckpoint `json:"checkpoint"`
}

type ReplaceApprovalInput struct {
	ActionSummary string
	ArgumentsJSON json.RawMessage
}

type ReplaceApprovalResult struct {
	Invalidated domain.Approval `json:"invalidated"`
	Replacement domain.Approval `json:"replacement"`
}

type CreateTimerInput struct {
	ID           string
	Name         string
	CronExpr     string
	DelaySeconds int
	NextFireAt   *time.Time
	Prompt       string
	Enabled      *bool
}

type ConsolidateResult struct {
	SpanHash     string            `json:"spanHash"`
	Skipped      bool              `json:"skipped"`
	WorkingFile  domain.MemoryFile `json:"workingFile"`
	SemanticFile domain.MemoryFile `json:"semanticFile"`
	EpisodicFile domain.MemoryFile `json:"episodicFile"`
}

func (s *Service) Ping(ctx context.Context) error {
	return s.store.Ping(ctx)
}

func (s *Service) PutSecret(ctx context.Context, ownerID domain.OwnerID, secretID string, value string) error {
	id := strings.TrimSpace(secretID)
	if id == "" {
		return fmt.Errorf("%w: secret id is required", domain.ErrInvalidInput)
	}
	if value == "" {
		return fmt.Errorf("%w: secret value is required", domain.ErrInvalidInput)
	}
	if s.secrets == nil {
		return fmt.Errorf("%w: secret vault not configured", ErrServiceUnavailable)
	}
	return s.secrets.Put(ctx, ownerID, domain.SecretID(id), []byte(value))
}

func (s *Service) DeleteSecret(ctx context.Context, ownerID domain.OwnerID, secretID string) error {
	id := strings.TrimSpace(secretID)
	if id == "" {
		return fmt.Errorf("%w: secret id is required", domain.ErrInvalidInput)
	}
	if s.secrets == nil {
		return fmt.Errorf("%w: secret vault not configured", ErrServiceUnavailable)
	}
	return s.secrets.Delete(ctx, ownerID, domain.SecretID(id))
}

func validateEndpointInput(in ModelEndpointInput) error {
	switch in.Dialect {
	case domain.DialectAnthropicMessages, domain.DialectOpenAIResponses, domain.DialectOpenAIChat:
	default:
		return fmt.Errorf("%w: valid dialect is required (anthropic-messages, openai-responses, or openai-chat)", domain.ErrInvalidInput)
	}
	rawURL := strings.TrimSpace(in.BaseURL)
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return fmt.Errorf("%w: valid baseUrl is required", domain.ErrInvalidInput)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme == "http" && !in.AllowPlainHTTP {
		return fmt.Errorf("%w: plain HTTP baseUrl requires allowPlainHttp (enable 'Allow plain HTTP')", domain.ErrInvalidInput)
	}
	if scheme != "https" && scheme != "http" {
		return fmt.Errorf("%w: valid dialect and baseUrl are required", domain.ErrInvalidInput)
	}
	return nil
}

func (s *Service) ListModelEndpoints(ctx context.Context, ownerID domain.OwnerID) ([]domain.ModelEndpoint, error) {
	eps, err := s.store.ListModelEndpoints(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	if eps == nil {
		return []domain.ModelEndpoint{}, nil
	}
	return eps, nil
}

func (s *Service) UpsertModelEndpoint(ctx context.Context, ownerID domain.OwnerID, in ModelEndpointInput, requireID bool) (domain.ModelEndpoint, error) {
	id := strings.TrimSpace(in.ID)
	if requireID && id == "" {
		return domain.ModelEndpoint{}, fmt.Errorf("%w: endpoint id is required", domain.ErrInvalidInput)
	}
	if err := validateEndpointInput(in); err != nil {
		return domain.ModelEndpoint{}, err
	}
	return s.store.UpsertModelEndpoint(ctx, domain.ModelEndpoint{
		ID:                domain.EndpointID(id),
		OwnerID:           ownerID,
		Label:             strings.TrimSpace(in.Label),
		Dialect:           in.Dialect,
		BaseURL:           strings.TrimSpace(in.BaseURL),
		APIKeySecretID:    domain.SecretID(strings.TrimSpace(in.APIKeySecretID)),
		StaticHeaders:     in.StaticHeaders,
		SessionHeaderName: strings.TrimSpace(in.SessionHeaderName),
		AllowPlainHTTP:    in.AllowPlainHTTP,
	})
}

func (s *Service) DeleteModelEndpoint(ctx context.Context, ownerID domain.OwnerID, endpointID string) error {
	id := strings.TrimSpace(endpointID)
	if id == "" {
		return fmt.Errorf("%w: endpoint id is required", domain.ErrInvalidInput)
	}
	return s.store.DeleteModelEndpoint(ctx, ownerID, domain.EndpointID(id))
}

func (s *Service) DiscoverEndpointModels(ctx context.Context, ownerID domain.OwnerID, endpointID string) ([]DiscoveredModel, error) {
	id := strings.TrimSpace(endpointID)
	if id == "" {
		return nil, fmt.Errorf("%w: endpoint id is required", domain.ErrInvalidInput)
	}
	if s.llmClient == nil {
		return nil, fmt.Errorf("%w: llm client not configured", ErrServiceUnavailable)
	}
	ep, err := s.store.GetModelEndpoint(ctx, ownerID, domain.EndpointID(id))
	if err != nil {
		return nil, err
	}
	discovered, err := s.llmClient.ListModels(ctx, ep)
	if err != nil {
		return nil, fmt.Errorf("%w: failed to discover models from endpoint", ErrUpstreamError)
	}
	out := make([]DiscoveredModel, len(discovered))
	for i, m := range discovered {
		out[i] = DiscoveredModel{
			ID:           m.ID,
			DisplayName:  m.DisplayName,
			OwnedBy:      m.OwnedBy,
			Capabilities: m.Capabilities,
		}
	}
	return out, nil
}

func (s *Service) GetRoleBindings(ctx context.Context, ownerID domain.OwnerID) ([]domain.RoleBinding, error) {
	bindings, err := s.store.GetRoleBindings(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	if bindings == nil {
		return []domain.RoleBinding{}, nil
	}
	return bindings, nil
}

func (s *Service) PutRoleBinding(ctx context.Context, ownerID domain.OwnerID, roleRaw, endpointID, modelID string) (domain.RoleBinding, error) {
	role := domain.ModelRole(strings.TrimSpace(roleRaw))
	switch role {
	case domain.RoleBrainPrimary, domain.RoleBrainFast, domain.RoleMemoryEmbed, domain.RoleMemoryRerank:
	default:
		return domain.RoleBinding{}, fmt.Errorf("%w: unsupported model role", domain.ErrInvalidInput)
	}
	epID := strings.TrimSpace(endpointID)
	mID := strings.TrimSpace(modelID)
	if epID == "" || mID == "" {
		return domain.RoleBinding{}, fmt.Errorf("%w: endpointId and modelId are required", domain.ErrInvalidInput)
	}
	return s.store.SetRoleBinding(ctx, domain.RoleBinding{
		OwnerID:    ownerID,
		Role:       role,
		EndpointID: domain.EndpointID(epID),
		ModelID:    mID,
	})
}

func (s *Service) ListHands() (sandboxDrivers []string, codingDrivers []string) {
	sandboxDrivers = s.hands.SandboxDrivers()
	if sandboxDrivers == nil {
		sandboxDrivers = []string{}
	}
	codingDrivers = s.hands.CodingDrivers()
	if codingDrivers == nil {
		codingDrivers = []string{}
	}
	return sandboxDrivers, codingDrivers
}

func (s *Service) validateHandDrivers(sandboxDriver, codingDriver string) bool {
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

func (s *Service) ListAgents(ctx context.Context, ownerID domain.OwnerID) ([]domain.Agent, error) {
	agents, err := s.store.ListAgents(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	if agents == nil {
		return []domain.Agent{}, nil
	}
	return agents, nil
}

func (s *Service) CreateAgent(ctx context.Context, ownerID domain.OwnerID, in CreateAgentInput) (domain.Agent, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return domain.Agent{}, fmt.Errorf("%w: agent name is required", domain.ErrInvalidInput)
	}
	sandboxDriver := strings.TrimSpace(in.SandboxDriver)
	if sandboxDriver == "" {
		sandboxDriver = hands.DriverSandboxNone
	}
	codingDriver := strings.TrimSpace(in.CodingDriver)
	if codingDriver == "" {
		codingDriver = hands.DriverCodingDisabled
	}
	if !s.validateHandDrivers(sandboxDriver, codingDriver) {
		return domain.Agent{}, fmt.Errorf("%w: unknown sandboxDriver or codingDriver", domain.ErrInvalidInput)
	}
	return s.store.CreateAgent(ctx, domain.Agent{
		ID:             domain.AgentID(strings.TrimSpace(in.ID)),
		OwnerID:        ownerID,
		Name:           name,
		Instructions:   in.Instructions,
		DefaultModelID: strings.TrimSpace(in.DefaultModelID),
		SandboxDriver:  sandboxDriver,
		CodingDriver:   codingDriver,
	})
}

func (s *Service) GetAgent(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID) (domain.Agent, error) {
	return s.store.GetAgent(ctx, ownerID, agentID)
}

func (s *Service) PatchAgent(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, in PatchAgentInput) (domain.Agent, error) {
	cur, err := s.store.GetAgent(ctx, ownerID, agentID)
	if err != nil {
		return domain.Agent{}, err
	}
	if in.Name != nil {
		cur.Name = strings.TrimSpace(*in.Name)
		if cur.Name == "" {
			return domain.Agent{}, fmt.Errorf("%w: agent name cannot be empty", domain.ErrInvalidInput)
		}
	}
	if in.Instructions != nil {
		cur.Instructions = *in.Instructions
	}
	if in.DefaultModelID != nil {
		cur.DefaultModelID = strings.TrimSpace(*in.DefaultModelID)
	}
	if in.SandboxDriver != nil {
		sd := strings.TrimSpace(*in.SandboxDriver)
		if sd == "" {
			sd = hands.DriverSandboxNone
		}
		cur.SandboxDriver = sd
	}
	if in.CodingDriver != nil {
		cd := strings.TrimSpace(*in.CodingDriver)
		if cd == "" {
			cd = hands.DriverCodingDisabled
		}
		cur.CodingDriver = cd
	}
	if !s.validateHandDrivers(cur.SandboxDriver, cur.CodingDriver) {
		return domain.Agent{}, fmt.Errorf("%w: unknown sandboxDriver or codingDriver", domain.ErrInvalidInput)
	}
	return s.store.UpdateAgent(ctx, cur)
}

func (s *Service) OpenDefaultConversation(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID) (domain.Session, error) {
	return s.store.OpenDefaultSession(ctx, ownerID, agentID)
}

func (s *Service) CreateSession(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID) (domain.Session, error) {
	return s.store.CreateSession(ctx, ownerID, agentID)
}

func (s *Service) GetSession(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) (domain.Session, error) {
	return s.store.GetSession(ctx, ownerID, sessionID)
}

func (s *Service) HasSession(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) (bool, error) {
	_, err := s.store.GetSession(ctx, ownerID, sessionID)
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (s *Service) PostMessage(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, in PostMessageInput) (PostMessageResult, error) {
	idemKey := strings.TrimSpace(in.IdempotencyKey)
	if idemKey == "" || len(idemKey) > 256 {
		return PostMessageResult{}, fmt.Errorf("%w: Idempotency-Key header is required", domain.ErrInvalidInput)
	}
	parts := in.Parts
	if len(parts) == 0 && strings.TrimSpace(in.Content) != "" {
		parts = []domain.ContentPart{
			{
				Kind: domain.ContentText,
				Text: in.Content,
			},
		}
	}
	if len(parts) == 0 {
		return PostMessageResult{}, fmt.Errorf("%w: content or parts are required", domain.ErrInvalidInput)
	}
	payloadHash, err := computeMessagePayloadHash(parts, in.Metadata)
	if err != nil {
		return PostMessageResult{}, fmt.Errorf("%w: invalid message payload", domain.ErrInvalidInput)
	}
	res, err := s.store.AcceptUserMessage(ctx, store.AcceptMessageParams{
		OwnerID:        ownerID,
		SessionID:      sessionID,
		IdempotencyKey: idemKey,
		PayloadHash:    payloadHash,
		Parts:          parts,
		Metadata:       in.Metadata,
	})
	if err != nil {
		return PostMessageResult{}, err
	}
	if !res.Replayed && s.hub != nil {
		s.hub.Publish(string(sessionID), map[string]any{
			"type":      "message.created",
			"cursor":    res.Event.Cursor,
			"sessionId": sessionID,
			"message":   res.Message,
		})
	}
	if s.runtime != nil {
		s.runtime.Notify()
	}
	return PostMessageResult{
		TurnID:   res.TurnID,
		Replayed: res.Replayed,
		Message:  res.Message,
		Cursor:   res.Event.Cursor,
	}, nil
}

func computeMessagePayloadHash(parts []domain.ContentPart, metadata map[string]string) (string, error) {
	raw, err := json.Marshal(map[string]any{
		"parts":    parts,
		"metadata": metadata,
	})
	if err != nil {
		return "", err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var generic any
	if err := dec.Decode(&generic); err != nil {
		return "", err
	}
	return idempotency.Hash(generic)
}

func (s *Service) ListMessages(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, afterSeq int64, limit int) ([]domain.Message, error) {
	msgs, err := s.store.ListMessages(ctx, ownerID, sessionID, afterSeq, limit)
	if err != nil {
		return nil, err
	}
	if msgs == nil {
		return []domain.Message{}, nil
	}
	return msgs, nil
}

func (s *Service) GetSessionSnapshot(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) (SessionSnapshot, error) {
	sess, err := s.store.GetSession(ctx, ownerID, sessionID)
	if err != nil {
		return SessionSnapshot{}, err
	}
	msgs, err := s.store.ListMessages(ctx, ownerID, sessionID, 0, 2000)
	if err != nil {
		return SessionSnapshot{}, err
	}
	if msgs == nil {
		msgs = []domain.Message{}
	}
	approvals, err := s.store.ListApprovals(ctx, ownerID, sessionID)
	if err != nil {
		return SessionSnapshot{}, err
	}
	if approvals == nil {
		approvals = []domain.Approval{}
	}
	handTasks, err := s.store.ListHandTasks(ctx, ownerID, sessionID)
	if err != nil {
		return SessionSnapshot{}, err
	}
	if handTasks == nil {
		handTasks = []domain.HandTask{}
	}
	timers, err := s.store.ListTimers(ctx, ownerID, sessionID)
	if err != nil {
		return SessionSnapshot{}, err
	}
	if timers == nil {
		timers = []domain.Timer{}
	}
	return SessionSnapshot{
		Session:   sess,
		HighWater: sess.HighWater,
		Messages:  msgs,
		Approvals: approvals,
		HandTasks: handTasks,
		Timers:    timers,
	}, nil
}

func (s *Service) ListSessionEvents(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, afterCursor int64, limit int) (SessionEventsResult, error) {
	sess, err := s.store.GetSession(ctx, ownerID, sessionID)
	if err != nil {
		return SessionEventsResult{}, err
	}
	evts, err := s.store.ListBusinessEventsAfter(ctx, ownerID, sessionID, afterCursor, limit)
	if err != nil {
		if errors.Is(err, domain.ErrCursorExpired) {
			snap, sErr := s.GetSessionSnapshot(ctx, ownerID, sessionID)
			if sErr != nil {
				return SessionEventsResult{}, sErr
			}
			return SessionEventsResult{
				CursorExpired: true,
				Snapshot:      &snap,
			}, nil
		}
		return SessionEventsResult{}, err
	}
	if evts == nil {
		evts = []domain.BusinessEvent{}
	}
	highWater := sess.HighWater
	if len(evts) > 0 && evts[len(evts)-1].Cursor > highWater {
		highWater = evts[len(evts)-1].Cursor
	}
	return SessionEventsResult{
		Events:    evts,
		HighWater: highWater,
	}, nil
}

func (s *Service) CancelSession(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) (bool, error) {
	if s.runtime == nil {
		if _, err := s.store.GetSession(ctx, ownerID, sessionID); err != nil {
			return false, err
		}
		return false, nil
	}
	return s.runtime.CancelSession(ctx, ownerID, sessionID)
}

func (s *Service) CompactSession(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, keepRecentTurns int) (CompactSessionResult, error) {
	if _, err := s.store.GetSession(ctx, ownerID, sessionID); err != nil {
		return CompactSessionResult{}, err
	}
	if s.router == nil {
		return CompactSessionResult{}, fmt.Errorf("%w: summarizer role router not configured", ErrServiceUnavailable)
	}
	rawHistory, err := s.store.ListMessages(ctx, ownerID, sessionID, 0, 5000)
	if err != nil {
		return CompactSessionResult{}, err
	}
	var prevPtr *domain.CompactionCheckpoint
	if prev, pErr := s.store.GetLatestCompactionCheckpoint(ctx, ownerID, sessionID); pErr == nil {
		prevPtr = &prev
	}
	nextCP, err := pctx.Compact(ctx, s.store, s.router, ownerID, sessionID, rawHistory, prevPtr, keepRecentTurns)
	if err != nil {
		return CompactSessionResult{}, err
	}
	compacted := nextCP != nil && (prevPtr == nil || nextCP.ID != prevPtr.ID)
	return CompactSessionResult{
		Compacted:  compacted,
		Checkpoint: nextCP,
	}, nil
}

func (s *Service) ListSessionApprovals(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) ([]domain.Approval, error) {
	if _, err := s.store.GetSession(ctx, ownerID, sessionID); err != nil {
		return nil, err
	}
	approvals, err := s.store.ListApprovals(ctx, ownerID, sessionID)
	if err != nil {
		return nil, err
	}
	if approvals == nil {
		return []domain.Approval{}, nil
	}
	return approvals, nil
}

func (s *Service) DecideApproval(ctx context.Context, ownerID domain.OwnerID, actorID domain.ActorID, approvalID domain.ApprovalID, decision string) (domain.Approval, error) {
	if approvalID == "" {
		return domain.Approval{}, fmt.Errorf("%w: approval id is required", domain.ErrInvalidInput)
	}
	var targetStatus domain.ApprovalStatus
	switch strings.ToLower(strings.TrimSpace(decision)) {
	case "approve":
		targetStatus = domain.ApprovalApproved
	case "reject":
		targetStatus = domain.ApprovalRejected
	default:
		return domain.Approval{}, fmt.Errorf("%w: decision must be approve or reject", domain.ErrInvalidInput)
	}

	now := time.Now().UTC()
	updated, err := s.store.DecideApproval(ctx, ownerID, approvalID, targetStatus, actorID, now)
	if err != nil {
		return domain.Approval{}, err
	}

	if payload, mErr := json.Marshal(updated); mErr == nil {
		if ev, eErr := s.store.AppendBusinessEvent(ctx, ownerID, updated.SessionID, "approval.updated", payload); eErr == nil && s.hub != nil {
			s.hub.Publish(string(updated.SessionID), map[string]any{
				"type":      "approval.updated",
				"cursor":    ev.Cursor,
				"sessionId": updated.SessionID,
				"approval":  updated,
			})
		}
	}

	if targetStatus == domain.ApprovalApproved {
		inboxPayload, _ := json.Marshal(map[string]string{"approvalId": string(updated.ID)})
		_, err = s.store.EnqueueInboxEvent(ctx, domain.InboxEvent{
			OwnerID:     ownerID,
			SessionID:   updated.SessionID,
			Kind:        "approval_decided",
			DedupKey:    "approval:" + string(updated.ID),
			PayloadJSON: inboxPayload,
			AvailableAt: now,
		})
		if err != nil {
			return domain.Approval{}, err
		}
		if s.runtime != nil {
			s.runtime.Notify()
		}
	}
	return updated, nil
}

func (s *Service) ReplaceApproval(ctx context.Context, ownerID domain.OwnerID, actorID domain.ActorID, approvalID domain.ApprovalID, in ReplaceApprovalInput) (ReplaceApprovalResult, error) {
	if approvalID == "" {
		return ReplaceApprovalResult{}, fmt.Errorf("%w: approval id is required", domain.ErrInvalidInput)
	}
	existing, err := s.store.GetApproval(ctx, ownerID, approvalID)
	if err != nil {
		return ReplaceApprovalResult{}, err
	}
	rawArgs := strings.TrimSpace(string(in.ArgumentsJSON))
	if rawArgs == "" || rawArgs == "null" {
		return ReplaceApprovalResult{}, fmt.Errorf("%w: argumentsJson is required", domain.ErrInvalidInput)
	}
	var argsStr string
	if strings.HasPrefix(rawArgs, `"`) {
		if err := json.Unmarshal(in.ArgumentsJSON, &argsStr); err != nil {
			return ReplaceApprovalResult{}, fmt.Errorf("%w: invalid argumentsJson string", domain.ErrInvalidInput)
		}
	} else {
		argsStr = rawArgs
	}
	repairedArgs := llm.RepairJSONObject(argsStr)
	argsHash := CanonicalArgumentsHash(repairedArgs)

	summary := strings.TrimSpace(in.ActionSummary)
	if summary == "" {
		summary = existing.ActionSummary
	}

	oldCard, newCard, err := s.store.InvalidateAndReplaceApproval(ctx, ownerID, approvalID, domain.Approval{
		RunID:          existing.RunID,
		MessageID:      existing.MessageID,
		ToolCallID:     existing.ToolCallID,
		ToolName:       existing.ToolName,
		ActionSummary:  summary,
		ArgumentsJSON:  repairedArgs,
		ArgumentsHash:  argsHash,
		RequesterActor: actorID,
	}, time.Now().UTC())
	if err != nil {
		return ReplaceApprovalResult{}, err
	}

	if payload, mErr := json.Marshal(oldCard); mErr == nil {
		if ev, eErr := s.store.AppendBusinessEvent(ctx, ownerID, oldCard.SessionID, "approval.updated", payload); eErr == nil && s.hub != nil {
			s.hub.Publish(string(oldCard.SessionID), map[string]any{
				"type":      "approval.updated",
				"cursor":    ev.Cursor,
				"sessionId": oldCard.SessionID,
				"approval":  oldCard,
			})
		}
	}
	if payload, mErr := json.Marshal(newCard); mErr == nil {
		if ev, eErr := s.store.AppendBusinessEvent(ctx, ownerID, newCard.SessionID, "approval.requested", payload); eErr == nil && s.hub != nil {
			s.hub.Publish(string(newCard.SessionID), map[string]any{
				"type":      "approval.requested",
				"cursor":    ev.Cursor,
				"sessionId": newCard.SessionID,
				"approval":  newCard,
			})
		}
	}
	return ReplaceApprovalResult{
		Invalidated: oldCard,
		Replacement: newCard,
	}, nil
}

func (s *Service) ListSessionHandTasks(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) ([]domain.HandTask, error) {
	if _, err := s.store.GetSession(ctx, ownerID, sessionID); err != nil {
		return nil, err
	}
	tasks, err := s.store.ListHandTasks(ctx, ownerID, sessionID)
	if err != nil {
		return nil, err
	}
	if tasks == nil {
		return []domain.HandTask{}, nil
	}
	return tasks, nil
}

func (s *Service) ListSessionTimers(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID) ([]domain.Timer, error) {
	if _, err := s.store.GetSession(ctx, ownerID, sessionID); err != nil {
		return nil, err
	}
	timers, err := s.store.ListTimers(ctx, ownerID, sessionID)
	if err != nil {
		return nil, err
	}
	if timers == nil {
		return []domain.Timer{}, nil
	}
	return timers, nil
}

func (s *Service) CreateSessionTimer(ctx context.Context, ownerID domain.OwnerID, sessionID domain.SessionID, in CreateTimerInput) (domain.Timer, error) {
	name := strings.TrimSpace(in.Name)
	prompt := strings.TrimSpace(in.Prompt)
	cronExpr := strings.TrimSpace(in.CronExpr)
	if name == "" || prompt == "" {
		return domain.Timer{}, fmt.Errorf("%w: timer name and prompt are required", domain.ErrInvalidInput)
	}
	if err := ValidateCronExpr(cronExpr); err != nil {
		return domain.Timer{}, err
	}
	now := time.Now().UTC()
	var nextFire time.Time
	switch {
	case in.NextFireAt != nil && !in.NextFireAt.IsZero():
		nextFire = in.NextFireAt.UTC()
	case in.DelaySeconds > 0:
		nextFire = now.Add(time.Duration(in.DelaySeconds) * time.Second)
	case cronExpr != "":
		var err error
		nextFire, _, err = ComputeNextFire(cronExpr, now)
		if err != nil {
			return domain.Timer{}, err
		}
	default:
		return domain.Timer{}, fmt.Errorf("%w: nextFireAt, delaySeconds, or cronExpr is required", domain.ErrInvalidInput)
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	saved, err := s.store.UpsertTimer(ctx, domain.Timer{
		ID:         domain.TimerID(strings.TrimSpace(in.ID)),
		OwnerID:    ownerID,
		SessionID:  sessionID,
		Name:       name,
		CronExpr:   cronExpr,
		NextFireAt: nextFire,
		Prompt:     prompt,
		Enabled:    enabled,
	})
	if err != nil {
		return domain.Timer{}, err
	}
	if s.runtime != nil && saved.Enabled {
		s.runtime.NotifyTimer()
	}
	return saved, nil
}

func (s *Service) DeleteTimer(ctx context.Context, ownerID domain.OwnerID, timerID domain.TimerID) error {
	if timerID == "" {
		return fmt.Errorf("%w: timer id is required", domain.ErrInvalidInput)
	}
	return s.store.DeleteTimer(ctx, ownerID, timerID)
}

func (s *Service) ensureAgentMemoryReady(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID) error {
	if s.memory == nil {
		return fmt.Errorf("%w: memory engine not configured", ErrServiceUnavailable)
	}
	if agentID == "" {
		return fmt.Errorf("%w: agent id is required", domain.ErrInvalidInput)
	}
	_, err := s.store.GetAgent(ctx, ownerID, agentID)
	return err
}

func (s *Service) ReadMemoryFile(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, filePath string) (domain.MemoryFile, error) {
	if err := s.ensureAgentMemoryReady(ctx, ownerID, agentID); err != nil {
		return domain.MemoryFile{}, err
	}
	return s.memory.ReadFile(ctx, ownerID, agentID, filePath)
}

func (s *Service) ListMemoryFiles(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, layer domain.MemoryLayer) ([]domain.MemoryFile, error) {
	if err := s.ensureAgentMemoryReady(ctx, ownerID, agentID); err != nil {
		return nil, err
	}
	files, err := s.memory.ListFiles(ctx, ownerID, agentID, layer)
	if err != nil {
		return nil, err
	}
	if files == nil {
		return []domain.MemoryFile{}, nil
	}
	return files, nil
}

func (s *Service) PutMemoryFile(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, layer domain.MemoryLayer, path, content string) (domain.MemoryFile, error) {
	if err := s.ensureAgentMemoryReady(ctx, ownerID, agentID); err != nil {
		return domain.MemoryFile{}, err
	}
	return s.memory.WriteFile(ctx, ownerID, agentID, layer, path, content)
}

func (s *Service) DeleteMemoryFile(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, filePath string) error {
	if err := s.ensureAgentMemoryReady(ctx, ownerID, agentID); err != nil {
		return err
	}
	if strings.TrimSpace(filePath) == "" {
		return fmt.Errorf("%w: path query parameter is required", domain.ErrInvalidInput)
	}
	return s.memory.DeleteFile(ctx, ownerID, agentID, filePath)
}

func (s *Service) SearchMemories(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, query string, limit int) ([]domain.ScoredMemoryChunk, error) {
	if err := s.ensureAgentMemoryReady(ctx, ownerID, agentID); err != nil {
		return nil, err
	}
	hits, err := s.memory.Search(ctx, ownerID, agentID, query, limit)
	if err != nil {
		return nil, err
	}
	if hits == nil {
		return []domain.ScoredMemoryChunk{}, nil
	}
	return hits, nil
}

func (s *Service) ConsolidateMemories(ctx context.Context, ownerID domain.OwnerID, agentID domain.AgentID, sessionIDRaw, dayRaw string) (ConsolidateResult, error) {
	if err := s.ensureAgentMemoryReady(ctx, ownerID, agentID); err != nil {
		return ConsolidateResult{}, err
	}
	var sessID domain.SessionID
	if trimmed := strings.TrimSpace(sessionIDRaw); trimmed != "" {
		sess, err := s.store.GetSession(ctx, ownerID, domain.SessionID(trimmed))
		if err != nil {
			return ConsolidateResult{}, err
		}
		if sess.AgentID != agentID {
			return ConsolidateResult{}, domain.ErrNotFound
		}
		sessID = sess.ID
	} else {
		sess, err := s.store.OpenDefaultSession(ctx, ownerID, agentID)
		if err != nil {
			return ConsolidateResult{}, err
		}
		sessID = sess.ID
	}

	var day time.Time
	if trimmedDay := strings.TrimSpace(dayRaw); trimmedDay != "" {
		parsed, err := time.Parse("2006-01-02", trimmedDay)
		if err != nil {
			return ConsolidateResult{}, fmt.Errorf("%w: day must be YYYY-MM-DD", domain.ErrInvalidInput)
		}
		day = parsed.UTC()
	}

	msgs, err := s.store.ListMessages(ctx, ownerID, sessID, 0, 5000)
	if err != nil {
		return ConsolidateResult{}, err
	}
	res, err := s.memory.Consolidate(ctx, ownerID, agentID, msgs, day)
	if err != nil {
		return ConsolidateResult{}, err
	}
	return ConsolidateResult{
		SpanHash:     res.SpanHash,
		Skipped:      res.Skipped,
		WorkingFile:  res.WorkingFile,
		SemanticFile: res.SemanticFile,
		EpisodicFile: res.EpisodicFile,
	}, nil
}
