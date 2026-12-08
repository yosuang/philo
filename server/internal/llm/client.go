package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/yosuang/philo/server/internal/domain"
)

type SecretLookup func(ctx context.Context, ownerID domain.OwnerID, secretID domain.SecretID) ([]byte, error)

type ToolSpec struct {
	Name        string
	Description string
	InputSchema map[string]any
}

type SystemBlock struct {
	Text      string
	CacheHint bool
}

type TurnRequest struct {
	SessionID       domain.SessionID
	ModelID         string
	System          []SystemBlock
	Messages        []domain.Message
	Tools           []ToolSpec
	MaxOutputTokens int
	ReasoningEffort string
}

type StreamEventKind string

const (
	EventTextDelta     StreamEventKind = "text_delta"
	EventThinkingDelta StreamEventKind = "thinking_delta"
	EventThinkingDone  StreamEventKind = "thinking_done"
	EventToolCallDelta StreamEventKind = "tool_call_delta"
	EventToolCallDone  StreamEventKind = "tool_call_done"
	EventUsage         StreamEventKind = "usage"
	EventDone          StreamEventKind = "done"
)

type StopReason string

const (
	StopEndTurn   StopReason = "end_turn"
	StopToolUse   StopReason = "tool_use"
	StopMaxTokens StopReason = "max_tokens"
	StopSequence  StopReason = "stop_sequence"
)

type Usage struct {
	InputTokens      int
	OutputTokens     int
	CacheReadTokens  int
	CacheWriteTokens int
}

type StreamEvent struct {
	Kind          StreamEventKind
	TextDelta     string
	Thinking      *domain.ThinkingPart
	ToolCall      *domain.ToolCallPart
	ToolCallID    string
	ToolArgsDelta string
	Usage         *Usage
	StopReason    StopReason
	UpstreamModel string
}

type DiscoveredModel struct {
	ID           string
	DisplayName  string
	OwnedBy      string
	Capabilities domain.ModelCapabilities
}

type wireDriver interface {
	streamTurn(ctx context.Context, hc *http.Client, baseURL string, req TurnRequest, onEvent func(StreamEvent) error) error
	countTokens(ctx context.Context, hc *http.Client, baseURL string, req TurnRequest) (int, error)
}

type Client struct {
	baseHTTP *http.Client
	secrets  SecretLookup
	drivers  map[domain.DialectKind]wireDriver
}

func NewClient(baseHTTP *http.Client, secrets SecretLookup) *Client {
	if baseHTTP == nil {
		baseHTTP = &http.Client{}
	}
	return &Client{
		baseHTTP: baseHTTP,
		secrets:  secrets,
		drivers: map[domain.DialectKind]wireDriver{
			domain.DialectAnthropicMessages: anthropicMessagesDriver{},
			domain.DialectOpenAIResponses:   openAIResponsesDriver{},
			domain.DialectOpenAIChat:        openAIChatDriver{},
		},
	}
}

func (c *Client) StreamTurn(ctx context.Context, ep domain.ModelEndpoint, req TurnRequest, onEvent func(StreamEvent) error) error {
	driver, ok := c.drivers[ep.Dialect]
	if !ok {
		return fmt.Errorf("%w: unsupported dialect %q", domain.ErrInvalidInput, ep.Dialect)
	}
	modelID := strings.TrimSpace(req.ModelID)
	if modelID == "" {
		return fmt.Errorf("%w: model id is required", domain.ErrInvalidInput)
	}
	hc, err := c.httpClientForEndpoint(ctx, ep, req.SessionID, authModeForDialect(ep.Dialect))
	if err != nil {
		return err
	}
	sanitized := req
	sanitized.ModelID = modelID
	sanitized.Messages = SanitizeMessagesForTarget(req.Messages, ep.Dialect, modelID)
	if onEvent == nil {
		onEvent = func(StreamEvent) error { return nil }
	}
	return driver.streamTurn(ctx, hc, ep.BaseURL, sanitized, onEvent)
}

func (c *Client) CountTokens(ctx context.Context, ep domain.ModelEndpoint, req TurnRequest) (int, error) {
	if ep.BaseURL != "" {
		if _, err := parseAndValidateBaseURL(ep.BaseURL, ep.AllowPlainHTTP); err != nil {
			return 0, err
		}
	}
	if err := validateEndpointHeaders(ep, req.SessionID); err != nil {
		return 0, err
	}
	if ep.Dialect == domain.DialectAnthropicMessages && ep.BaseURL != "" && strings.TrimSpace(req.ModelID) != "" {
		driver := c.drivers[domain.DialectAnthropicMessages]
		hc, err := c.httpClientForEndpoint(ctx, ep, req.SessionID, authModeAnthropic)
		if err != nil {
			if errors.Is(err, domain.ErrInvalidInput) {
				return 0, err
			}
			return EstimateTokens(req), nil
		}
		sanitized := req
		sanitized.ModelID = strings.TrimSpace(req.ModelID)
		sanitized.Messages = SanitizeMessagesForTarget(req.Messages, ep.Dialect, sanitized.ModelID)
		if n, err := driver.countTokens(ctx, hc, ep.BaseURL, sanitized); err == nil && n > 0 {
			return n, nil
		}
	}
	return EstimateTokens(req), nil
}

func EstimateTokens(req TurnRequest) int {
	totalChars := 0
	extraTokens := 0
	for _, sys := range req.System {
		totalChars += len(sys.Text)
		extraTokens += 2
	}
	for _, msg := range req.Messages {
		extraTokens += 4
		for _, part := range msg.Parts {
			switch part.Kind {
			case domain.ContentText:
				totalChars += len(part.Text)
			case domain.ContentThinking:
				if part.Thinking != nil {
					totalChars += len(part.Thinking.Summary)
				}
			case domain.ContentToolCall:
				if part.ToolCall != nil {
					totalChars += len(part.ToolCall.Name) + len(part.ToolCall.ArgumentsJSON) + len(part.ToolCall.CallID)
					extraTokens += 4
				}
			case domain.ContentToolResult:
				if part.ToolResult != nil {
					totalChars += len(part.ToolResult.Name) + len(part.ToolResult.Output) + len(part.ToolResult.CallID)
					extraTokens += 4
				}
			case domain.ContentImage:
				if part.Image != nil {
					extraTokens += 256
				}
			}
		}
	}
	for _, tool := range req.Tools {
		totalChars += len(tool.Name) + len(tool.Description)
		if len(tool.InputSchema) > 0 {
			if raw, err := json.Marshal(tool.InputSchema); err == nil {
				totalChars += len(raw)
			}
		}
		extraTokens += 6
	}
	if totalChars == 0 && extraTokens == 0 {
		return 0
	}
	est := (totalChars+3)/4 + extraTokens
	if est < 1 {
		return 1
	}
	return est
}

type BindingResolver func(ctx context.Context, ownerID domain.OwnerID, role domain.ModelRole) (domain.ModelEndpoint, string, error)

type RoleRouter struct {
	client  *Client
	resolve BindingResolver
}

var (
	_ domain.TextSummarizer = (*RoleRouter)(nil)
	_ domain.Embedder       = (*RoleRouter)(nil)
	_ domain.Reranker       = (*RoleRouter)(nil)
)

func NewRoleRouter(client *Client, resolve BindingResolver) *RoleRouter {
	return &RoleRouter{
		client:  client,
		resolve: resolve,
	}
}

func (r *RoleRouter) Summarize(ctx context.Context, ownerID domain.OwnerID, systemPrompt, input string) (string, error) {
	if r == nil || r.client == nil || r.resolve == nil {
		return "", fmt.Errorf("%w: role router is not configured", domain.ErrInvalidInput)
	}
	ep, modelID, err := r.resolve(ctx, ownerID, domain.RoleBrainFast)
	if errors.Is(err, domain.ErrNotFound) {
		ep, modelID, err = r.resolve(ctx, ownerID, domain.RoleBrainPrimary)
	}
	if err != nil {
		return "", err
	}
	var sys []SystemBlock
	if systemPrompt != "" {
		sys = []SystemBlock{{Text: systemPrompt}}
	}
	req := TurnRequest{
		ModelID: modelID,
		System:  sys,
		Messages: []domain.Message{
			{
				OwnerID: ownerID,
				Role:    domain.MessageRoleUser,
				Parts: []domain.ContentPart{
					{Kind: domain.ContentText, Text: input},
				},
			},
		},
		MaxOutputTokens: 2048,
	}
	var out strings.Builder
	err = r.client.StreamTurn(ctx, ep, req, func(ev StreamEvent) error {
		if ev.Kind == EventTextDelta {
			out.WriteString(ev.TextDelta)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return out.String(), nil
}

func (r *RoleRouter) Embed(ctx context.Context, ownerID domain.OwnerID, texts []string) ([][]float32, error) {
	if r == nil || r.client == nil || r.resolve == nil {
		return nil, fmt.Errorf("%w: role router is not configured", domain.ErrInvalidInput)
	}
	ep, modelID, err := r.resolve(ctx, ownerID, domain.RoleMemoryEmbed)
	if err != nil {
		return nil, err
	}
	return r.client.Embed(ctx, ep, modelID, texts)
}

func (r *RoleRouter) Rerank(ctx context.Context, ownerID domain.OwnerID, query string, docs []string, topN int) ([]int, error) {
	if r == nil || r.client == nil || r.resolve == nil {
		return nil, fmt.Errorf("%w: role router is not configured", domain.ErrInvalidInput)
	}
	ep, modelID, err := r.resolve(ctx, ownerID, domain.RoleMemoryRerank)
	if err != nil {
		return nil, err
	}
	return r.client.Rerank(ctx, ep, modelID, query, docs, topN)
}
