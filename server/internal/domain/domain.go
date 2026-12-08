package domain

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

type (
	OwnerID       string
	ActorID       string
	AgentID       string
	SessionID     string
	RunID         string
	TurnID        string
	MessageID     string
	EndpointID    string
	SecretID      string
	ApprovalID    string
	TimerID       string
	InboxEventID  string
	HandTaskID    string
	MemoryChunkID string
)

var (
	ErrNotFound            = errors.New("not found")
	ErrForbidden           = errors.New("forbidden")
	ErrConflict            = errors.New("conflict")
	ErrIdempotencyConflict = errors.New("idempotency conflict")
	ErrCursorExpired       = errors.New("cursor expired")
	ErrInvalidTransition   = errors.New("invalid state transition")
	ErrInvalidInput        = errors.New("invalid input")
	ErrLeaseHeld           = errors.New("session lease held")
)

type TaintFlag string

const (
	TaintExternalWeb       TaintFlag = "external_web"
	TaintExternalFile      TaintFlag = "external_file"
	TaintThirdPartyMessage TaintFlag = "third_party_message"
)

type TaintSet struct {
	canonical string
}

func ParseTaintSet(raw string) TaintSet {
	if strings.TrimSpace(raw) == "" {
		return TaintSet{}
	}
	parts := strings.Split(raw, ",")
	flags := make([]TaintFlag, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			flags = append(flags, TaintFlag(p))
		}
	}
	return TaintSet{}.With(flags...)
}

func (s TaintSet) IsTainted() bool {
	return s.canonical != ""
}

func (s TaintSet) Has(flag TaintFlag) bool {
	target := strings.TrimSpace(string(flag))
	if target == "" || s.canonical == "" {
		return false
	}
	for _, item := range strings.Split(s.canonical, ",") {
		if item == target {
			return true
		}
	}
	return false
}

func (s TaintSet) With(flags ...TaintFlag) TaintSet {
	merged := s.Flags()
	for _, f := range flags {
		cleaned := TaintFlag(strings.TrimSpace(string(f)))
		if cleaned == "" || strings.ContainsRune(string(cleaned), ',') {
			continue
		}
		merged = append(merged, cleaned)
	}
	if len(merged) == 0 {
		return TaintSet{}
	}
	slices.Sort(merged)
	merged = slices.Compact(merged)
	strs := make([]string, len(merged))
	for i, f := range merged {
		strs[i] = string(f)
	}
	return TaintSet{canonical: strings.Join(strs, ",")}
}

func (s TaintSet) Flags() []TaintFlag {
	if s.canonical == "" {
		return nil
	}
	parts := strings.Split(s.canonical, ",")
	out := make([]TaintFlag, len(parts))
	for i, p := range parts {
		out[i] = TaintFlag(p)
	}
	return out
}

func (s TaintSet) String() string {
	return s.canonical
}

func (s TaintSet) MarshalJSON() ([]byte, error) {
	flags := s.Flags()
	if flags == nil {
		flags = []TaintFlag{}
	}
	return json.Marshal(flags)
}

func (s *TaintSet) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "null" {
		*s = TaintSet{}
		return nil
	}
	var flags []TaintFlag
	if err := json.Unmarshal(data, &flags); err != nil {
		return err
	}
	*s = TaintSet{}.With(flags...)
	return nil
}

type DialectKind string

const (
	DialectAnthropicMessages DialectKind = "anthropic-messages"
	DialectOpenAIResponses   DialectKind = "openai-responses"
	DialectOpenAIChat        DialectKind = "openai-chat"
)

type ModelRole string

const (
	RoleBrainPrimary ModelRole = "brain.primary"
	RoleBrainFast    ModelRole = "brain.fast"
	RoleMemoryEmbed  ModelRole = "memory.embed"
	RoleMemoryRerank ModelRole = "memory.rerank"
)

type ModelEndpoint struct {
	ID                EndpointID        `json:"id"`
	OwnerID           OwnerID           `json:"ownerId"`
	Label             string            `json:"label"`
	Dialect           DialectKind       `json:"dialect"`
	BaseURL           string            `json:"baseUrl"`
	APIKeySecretID    SecretID          `json:"apiKeySecretId,omitempty"`
	StaticHeaders     map[string]string `json:"staticHeaders,omitempty"`
	SessionHeaderName string            `json:"sessionHeaderName,omitempty"`
	AllowPlainHTTP    bool              `json:"allowPlainHttp"`
	CreatedAt         time.Time         `json:"createdAt"`
	UpdatedAt         time.Time         `json:"updatedAt"`
}

type RoleBinding struct {
	OwnerID    OwnerID    `json:"ownerId"`
	Role       ModelRole  `json:"role"`
	EndpointID EndpointID `json:"endpointId"`
	ModelID    string     `json:"modelId"`
	UpdatedAt  time.Time  `json:"updatedAt"`
}

type ModelCapabilities struct {
	ContextWindow   int      `json:"contextWindow"`
	MaxOutputTokens int      `json:"maxOutputTokens"`
	SupportsVision  bool     `json:"supportsVision"`
	SupportsTools   bool     `json:"supportsTools"`
	ReasoningLevels []string `json:"reasoningLevels,omitempty"`
	Kind            string   `json:"kind"`
}

type Agent struct {
	ID             AgentID   `json:"id"`
	OwnerID        OwnerID   `json:"ownerId"`
	Name           string    `json:"name"`
	Instructions   string    `json:"instructions"`
	DefaultModelID string    `json:"defaultModelId"`
	SandboxDriver  string    `json:"sandboxDriver"`
	CodingDriver   string    `json:"codingDriver"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

type Session struct {
	ID                  SessionID `json:"id"`
	OwnerID             OwnerID   `json:"ownerId"`
	AgentID             AgentID   `json:"agentId"`
	IsDefault           bool      `json:"isDefault"`
	Taints              TaintSet  `json:"taints"`
	ActiveCheckpointSeq int64     `json:"activeCheckpointSeq"`
	HighWater           int64     `json:"highWater"`
	CreatedAt           time.Time `json:"createdAt"`
	UpdatedAt           time.Time `json:"updatedAt"`
}

type ContentKind string

const (
	ContentText       ContentKind = "text"
	ContentThinking   ContentKind = "thinking"
	ContentToolCall   ContentKind = "tool_call"
	ContentToolResult ContentKind = "tool_result"
	ContentImage      ContentKind = "image"
)

type ThinkingPart struct {
	Summary       string      `json:"summary,omitempty"`
	SourceDialect DialectKind `json:"sourceDialect,omitempty"`
	UpstreamModel string      `json:"upstreamModel,omitempty"`
	OpaqueToken   []byte      `json:"opaqueToken,omitempty"`
}

type ToolCallPart struct {
	CallID        string `json:"callId"`
	Name          string `json:"name"`
	ArgumentsJSON string `json:"argumentsJson"`
}

type ToolResultPart struct {
	CallID             string `json:"callId"`
	Name               string `json:"name"`
	Output             string `json:"output"`
	IsError            bool   `json:"isError"`
	ExemptFromClearing bool   `json:"exemptFromClearing"`
	ByteSize           int    `json:"byteSize"`
}

type ImagePart struct {
	MediaType string `json:"mediaType,omitempty"`
	URL       string `json:"url,omitempty"`
	Data      []byte `json:"data,omitempty"`
}

type ContentPart struct {
	Kind       ContentKind     `json:"kind"`
	Text       string          `json:"text,omitempty"`
	Thinking   *ThinkingPart   `json:"thinking,omitempty"`
	ToolCall   *ToolCallPart   `json:"toolCall,omitempty"`
	ToolResult *ToolResultPart `json:"toolResult,omitempty"`
	Image      *ImagePart      `json:"image,omitempty"`
}

type ErrorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type MessageRole string

const (
	MessageRoleUser      MessageRole = "user"
	MessageRoleAssistant MessageRole = "assistant"
	MessageRoleSystem    MessageRole = "system"
	MessageRoleTool      MessageRole = "tool"
)

type MessageStatus string

const (
	MessageStatusStreaming MessageStatus = "streaming"
	MessageStatusComplete  MessageStatus = "complete"
	MessageStatusError     MessageStatus = "error"
	MessageStatusCanceled  MessageStatus = "canceled"
)

type Message struct {
	ID            MessageID         `json:"id"`
	SessionID     SessionID         `json:"sessionId"`
	OwnerID       OwnerID           `json:"ownerId"`
	TurnID        TurnID            `json:"turnId,omitempty"`
	Seq           int64             `json:"seq"`
	Role          MessageRole       `json:"role"`
	Status        MessageStatus     `json:"status"`
	Parts         []ContentPart     `json:"parts"`
	UpstreamModel string            `json:"upstreamModel,omitempty"`
	Error         *ErrorDetail      `json:"error,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
	CreatedAt     time.Time         `json:"createdAt"`
	UpdatedAt     time.Time         `json:"updatedAt"`
}

type CompactionCheckpoint struct {
	ID                string    `json:"id"`
	SessionID         SessionID `json:"sessionId"`
	OwnerID           OwnerID   `json:"ownerId"`
	CoveredThroughSeq int64     `json:"coveredThroughSeq"`
	SummaryMarkdown   string    `json:"summaryMarkdown"`
	ActiveFactsJSON   string    `json:"activeFactsJson"`
	CreatedAt         time.Time `json:"createdAt"`
}

type BusinessEvent struct {
	Cursor      int64           `json:"cursor"`
	SessionID   SessionID       `json:"sessionId"`
	OwnerID     OwnerID         `json:"ownerId"`
	EventType   string          `json:"eventType"`
	PayloadJSON json.RawMessage `json:"payloadJson"`
	CreatedAt   time.Time       `json:"createdAt"`
}

type SessionLease struct {
	SessionID SessionID `json:"sessionId"`
	HolderID  string    `json:"holderId"`
	RunID     RunID     `json:"runId"`
	ExpiresAt time.Time `json:"expiresAt"`
	Epoch     int64     `json:"epoch"`
}

type Run struct {
	ID             RunID        `json:"id"`
	OwnerID        OwnerID      `json:"ownerId"`
	SessionID      SessionID    `json:"sessionId"`
	TriggerEventID InboxEventID `json:"triggerEventId"`
	State          RunState     `json:"state"`
	Error          *ErrorDetail `json:"error,omitempty"`
	StartedAt      time.Time    `json:"startedAt"`
	UpdatedAt      time.Time    `json:"updatedAt"`
	CompletedAt    *time.Time   `json:"completedAt,omitempty"`
}

type InboxEventStatus string

const (
	InboxPending   InboxEventStatus = "pending"
	InboxClaimed   InboxEventStatus = "claimed"
	InboxCompleted InboxEventStatus = "completed"
)

type InboxEvent struct {
	ID             InboxEventID     `json:"id"`
	OwnerID        OwnerID          `json:"ownerId"`
	SessionID      SessionID        `json:"sessionId"`
	Kind           string           `json:"kind"`
	DedupKey       string           `json:"dedupKey,omitempty"`
	PayloadJSON    []byte           `json:"payloadJson"`
	Status         InboxEventStatus `json:"status"`
	AvailableAt    time.Time        `json:"availableAt"`
	ClaimedBy      string           `json:"claimedBy,omitempty"`
	ClaimExpiresAt *time.Time       `json:"claimExpiresAt,omitempty"`
	CreatedAt      time.Time        `json:"createdAt"`
}

type Timer struct {
	ID          TimerID    `json:"id"`
	OwnerID     OwnerID    `json:"ownerId"`
	SessionID   SessionID  `json:"sessionId"`
	Name        string     `json:"name"`
	CronExpr    string     `json:"cronExpr"`
	NextFireAt  time.Time  `json:"nextFireAt"`
	Prompt      string     `json:"prompt"`
	Enabled     bool       `json:"enabled"`
	LastFiredAt *time.Time `json:"lastFiredAt,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
}

type Approval struct {
	ID             ApprovalID     `json:"id"`
	OwnerID        OwnerID        `json:"ownerId"`
	SessionID      SessionID      `json:"sessionId"`
	RunID          RunID          `json:"runId"`
	MessageID      MessageID      `json:"messageId"`
	ToolCallID     string         `json:"toolCallId"`
	ToolName       string         `json:"toolName"`
	ActionSummary  string         `json:"actionSummary"`
	ArgumentsJSON  string         `json:"argumentsJson"`
	ArgumentsHash  string         `json:"argumentsHash"`
	RequesterActor ActorID        `json:"requesterActor"`
	Status         ApprovalStatus `json:"status"`
	ReplacedBy     *ApprovalID    `json:"replacedBy,omitempty"`
	DecidedBy      ActorID        `json:"decidedBy,omitempty"`
	DecidedAt      *time.Time     `json:"decidedAt,omitempty"`
	CreatedAt      time.Time      `json:"createdAt"`
	UpdatedAt      time.Time      `json:"updatedAt"`
}

type HandTask struct {
	ID             HandTaskID     `json:"id"`
	OwnerID        OwnerID        `json:"ownerId"`
	SessionID      SessionID      `json:"sessionId"`
	RunID          RunID          `json:"runId"`
	Slot           string         `json:"slot"`
	Driver         string         `json:"driver"`
	ExternalTaskID string         `json:"externalTaskId"`
	LastCursor     string         `json:"lastCursor,omitempty"`
	Status         HandTaskStatus `json:"status"`
	Summary        string         `json:"summary"`
	ResultJSON     string         `json:"resultJson,omitempty"`
	CreatedAt      time.Time      `json:"createdAt"`
	UpdatedAt      time.Time      `json:"updatedAt"`
}

type TextSummarizer interface {
	Summarize(ctx context.Context, ownerID OwnerID, systemPrompt, input string) (string, error)
}

type Embedder interface {
	Embed(ctx context.Context, ownerID OwnerID, texts []string) ([][]float32, error)
}

type Reranker interface {
	Rerank(ctx context.Context, ownerID OwnerID, query string, docs []string, topN int) ([]int, error)
}
