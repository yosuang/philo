package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	anthropic "github.com/anthropics/anthropic-sdk-go/v2"
	aoption "github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/yosuang/philo/server/internal/domain"
)

type anthropicMessagesDriver struct{}

type anthropicBlockAcc struct {
	kind             string
	toolID           string
	toolName         string
	initialInputJSON string
	argsBuf          strings.Builder
	thinkBuf         strings.Builder
	sigBuf           strings.Builder
}

type anthropicSSEEvent struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Message *struct {
		Model string `json:"model"`
		Usage struct {
			InputTokens              int `json:"input_tokens"`
			OutputTokens             int `json:"output_tokens"`
			CacheReadInputTokens     int `json:"cache_read_input_tokens"`
			CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	} `json:"message"`
	ContentBlock *struct {
		Type      string          `json:"type"`
		ID        string          `json:"id"`
		Name      string          `json:"name"`
		Text      string          `json:"text"`
		Thinking  string          `json:"thinking"`
		Signature string          `json:"signature"`
		Input     json.RawMessage `json:"input"`
	} `json:"content_block"`
	Delta struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		Thinking    string `json:"thinking"`
		Signature   string `json:"signature"`
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Usage *struct {
		InputTokens              int `json:"input_tokens"`
		OutputTokens             int `json:"output_tokens"`
		CacheReadInputTokens     int `json:"cache_read_input_tokens"`
		CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	} `json:"usage"`
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

func (anthropicMessagesDriver) streamTurn(
	ctx context.Context,
	hc *http.Client,
	baseURL string,
	req TurnRequest,
	onEvent func(StreamEvent) error,
) error {
	rootURL, err := normalizeAnthropicBaseURL(baseURL, true)
	if err != nil {
		return err
	}
	params := buildAnthropicMessageParams(req)
	svc := anthropic.NewMessageService(
		aoption.WithBaseURL(rootURL),
		aoption.WithHTTPClient(hc),
		aoption.WithMaxRetries(0),
	)
	var rawResp *http.Response
	stream := svc.NewStreaming(ctx, params, aoption.WithResponseInto(&rawResp))
	defer stream.Close()
	if err := stream.Err(); err != nil {
		return err
	}
	if rawResp == nil || rawResp.Body == nil {
		return errors.New("anthropic streaming response missing body")
	}

	var (
		blocks        []anthropicBlockAcc
		upstreamModel = req.ModelID
		usage         Usage
		emittedUsage  bool
		emittedDone   bool
		stopReason    = StopEndTurn
		hasToolUse    bool
		ev            anthropicSSEEvent
	)

	ensureBlock := func(idx int) *anthropicBlockAcc {
		if idx < 0 {
			idx = 0
		}
		if idx >= len(blocks) {
			grown := make([]anthropicBlockAcc, idx+1)
			copy(grown, blocks)
			blocks = grown
		}
		return &blocks[idx]
	}

	reader := newSSEReader(rawResp.Body)
	for {
		data, isErrEv, ok := reader.next()
		if !ok {
			break
		}
		if len(data) == 0 || bytes.HasPrefix(data, []byte("[DONE]")) {
			continue
		}
		ev = anthropicSSEEvent{}
		if err := json.Unmarshal(data, &ev); err != nil {
			return err
		}
		if isErrEv || ev.Type == "error" || ev.Error != nil {
			if ev.Error != nil && ev.Error.Message != "" {
				return fmt.Errorf("anthropic stream error: %s", ev.Error.Message)
			}
			return fmt.Errorf("anthropic stream error: %s", string(data))
		}

		switch ev.Type {
		case "message_start":
			if ev.Message != nil {
				if ev.Message.Model != "" {
					upstreamModel = ev.Message.Model
				}
				usage.InputTokens = ev.Message.Usage.InputTokens
				usage.OutputTokens = ev.Message.Usage.OutputTokens
				usage.CacheReadTokens = ev.Message.Usage.CacheReadInputTokens
				usage.CacheWriteTokens = ev.Message.Usage.CacheCreationInputTokens
			}

		case "content_block_start":
			if ev.ContentBlock == nil {
				continue
			}
			b := ensureBlock(ev.Index)
			*b = anthropicBlockAcc{kind: ev.ContentBlock.Type}
			switch ev.ContentBlock.Type {
			case "text":
				if ev.ContentBlock.Text != "" {
					if err := onEvent(StreamEvent{
						Kind:          EventTextDelta,
						TextDelta:     ev.ContentBlock.Text,
						UpstreamModel: upstreamModel,
					}); err != nil {
						return err
					}
				}
			case "thinking":
				if ev.ContentBlock.Thinking != "" {
					b.thinkBuf.WriteString(ev.ContentBlock.Thinking)
					if err := onEvent(StreamEvent{
						Kind:          EventThinkingDelta,
						TextDelta:     ev.ContentBlock.Thinking,
						UpstreamModel: upstreamModel,
					}); err != nil {
						return err
					}
				}
				if ev.ContentBlock.Signature != "" {
					b.sigBuf.WriteString(ev.ContentBlock.Signature)
				}
			case "tool_use":
				hasToolUse = true
				b.toolID = ev.ContentBlock.ID
				b.toolName = ev.ContentBlock.Name
				trimmedIn := bytes.TrimSpace(ev.ContentBlock.Input)
				if len(trimmedIn) > 2 && !bytes.Equal(trimmedIn, []byte("{}")) && !bytes.Equal(trimmedIn, []byte("null")) {
					b.initialInputJSON = string(trimmedIn)
				}
			}

		case "content_block_delta":
			b := ensureBlock(ev.Index)
			switch ev.Delta.Type {
			case "text_delta":
				if ev.Delta.Text != "" {
					if err := onEvent(StreamEvent{
						Kind:          EventTextDelta,
						TextDelta:     ev.Delta.Text,
						UpstreamModel: upstreamModel,
					}); err != nil {
						return err
					}
				}
			case "thinking_delta":
				if ev.Delta.Thinking != "" {
					b.thinkBuf.WriteString(ev.Delta.Thinking)
					if err := onEvent(StreamEvent{
						Kind:          EventThinkingDelta,
						TextDelta:     ev.Delta.Thinking,
						UpstreamModel: upstreamModel,
					}); err != nil {
						return err
					}
				}
			case "signature_delta":
				if ev.Delta.Signature != "" {
					b.sigBuf.WriteString(ev.Delta.Signature)
				}
			case "input_json_delta":
				if ev.Delta.PartialJSON != "" {
					b.argsBuf.WriteString(ev.Delta.PartialJSON)
					if err := onEvent(StreamEvent{
						Kind:          EventToolCallDelta,
						ToolCallID:    b.toolID,
						ToolArgsDelta: ev.Delta.PartialJSON,
						UpstreamModel: upstreamModel,
					}); err != nil {
						return err
					}
				}
			}

		case "content_block_stop":
			idx := ev.Index
			if idx < 0 || idx >= len(blocks) {
				continue
			}
			b := &blocks[idx]
			switch b.kind {
			case "thinking":
				var opaque []byte
				if b.sigBuf.Len() > 0 {
					opaque = []byte(b.sigBuf.String())
				}
				if err := onEvent(StreamEvent{
					Kind: EventThinkingDone,
					Thinking: &domain.ThinkingPart{
						Summary:       b.thinkBuf.String(),
						SourceDialect: domain.DialectAnthropicMessages,
						UpstreamModel: upstreamModel,
						OpaqueToken:   opaque,
					},
					UpstreamModel: upstreamModel,
				}); err != nil {
					return err
				}
			case "tool_use":
				rawArgs := b.argsBuf.String()
				if rawArgs == "" && b.initialInputJSON != "" {
					rawArgs = b.initialInputJSON
				}
				argsJSON := RepairJSONObject(rawArgs)
				if err := onEvent(StreamEvent{
					Kind:       EventToolCallDone,
					ToolCallID: b.toolID,
					ToolCall: &domain.ToolCallPart{
						CallID:        b.toolID,
						Name:          b.toolName,
						ArgumentsJSON: argsJSON,
					},
					UpstreamModel: upstreamModel,
				}); err != nil {
					return err
				}
			}

		case "message_delta":
			if ev.Delta.StopReason != "" {
				stopReason = mapAnthropicStopReason(ev.Delta.StopReason, hasToolUse)
			}
			if ev.Usage != nil {
				if ev.Usage.InputTokens > 0 {
					usage.InputTokens = ev.Usage.InputTokens
				}
				if ev.Usage.OutputTokens > 0 {
					usage.OutputTokens = ev.Usage.OutputTokens
				}
				if ev.Usage.CacheReadInputTokens > 0 {
					usage.CacheReadTokens = ev.Usage.CacheReadInputTokens
				}
				if ev.Usage.CacheCreationInputTokens > 0 {
					usage.CacheWriteTokens = ev.Usage.CacheCreationInputTokens
				}
			}
			uCopy := usage
			emittedUsage = true
			if err := onEvent(StreamEvent{
				Kind:          EventUsage,
				Usage:         &uCopy,
				UpstreamModel: upstreamModel,
			}); err != nil {
				return err
			}

		case "message_stop":
			if !emittedUsage && (usage.InputTokens > 0 || usage.OutputTokens > 0 || usage.CacheReadTokens > 0 || usage.CacheWriteTokens > 0) {
				uCopy := usage
				emittedUsage = true
				if err := onEvent(StreamEvent{
					Kind:          EventUsage,
					Usage:         &uCopy,
					UpstreamModel: upstreamModel,
				}); err != nil {
					return err
				}
			}
			if hasToolUse && stopReason == StopEndTurn {
				stopReason = StopToolUse
			}
			uCopy := usage
			emittedDone = true
			if err := onEvent(StreamEvent{
				Kind:          EventDone,
				Usage:         &uCopy,
				StopReason:    stopReason,
				UpstreamModel: upstreamModel,
			}); err != nil {
				return err
			}
		}
	}

	if err := reader.err(); err != nil {
		return err
	}
	if !emittedDone {
		if hasToolUse && stopReason == StopEndTurn {
			stopReason = StopToolUse
		}
		uCopy := usage
		if err := onEvent(StreamEvent{
			Kind:          EventDone,
			Usage:         &uCopy,
			StopReason:    stopReason,
			UpstreamModel: upstreamModel,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (anthropicMessagesDriver) countTokens(
	ctx context.Context,
	hc *http.Client,
	baseURL string,
	req TurnRequest,
) (int, error) {
	rootURL, err := normalizeAnthropicBaseURL(baseURL, true)
	if err != nil {
		return 0, err
	}
	msgParams := buildAnthropicMessageParams(req)
	countParams := anthropic.MessageCountTokensParams{
		Model:    msgParams.Model,
		Messages: msgParams.Messages,
		Thinking: msgParams.Thinking,
	}
	if len(msgParams.System) > 0 {
		countParams.System = anthropic.MessageCountTokensParamsSystemUnion{
			OfTextBlockArray: msgParams.System,
		}
	}
	if len(msgParams.Tools) > 0 {
		tools := make([]anthropic.MessageCountTokensToolUnionParam, 0, len(msgParams.Tools))
		for _, t := range msgParams.Tools {
			if t.OfTool != nil {
				tc := *t.OfTool
				tools = append(tools, anthropic.MessageCountTokensToolUnionParam{OfTool: &tc})
			}
		}
		countParams.Tools = tools
	}
	svc := anthropic.NewMessageService(
		aoption.WithBaseURL(rootURL),
		aoption.WithHTTPClient(hc),
		aoption.WithMaxRetries(0),
	)
	res, err := svc.CountTokens(ctx, countParams)
	if err != nil {
		return 0, err
	}
	return int(res.InputTokens), nil
}

func buildAnthropicMessageParams(req TurnRequest) anthropic.MessageNewParams {
	var sysBlocks []anthropic.TextBlockParam
	for _, sb := range req.System {
		if sb.Text == "" {
			continue
		}
		tb := anthropic.TextBlockParam{Text: sb.Text}
		if sb.CacheHint {
			tb.CacheControl = anthropic.NewCacheControlEphemeralParam()
		}
		sysBlocks = append(sysBlocks, tb)
	}

	var (
		messages          []anthropic.MessageParam
		pendingRole       string
		pendingBlocks     []anthropic.ContentBlockParamUnion
		hasSignedThinking bool
	)

	flushPending := func() {
		if len(pendingBlocks) == 0 {
			pendingRole = ""
			return
		}
		switch pendingRole {
		case "user":
			messages = append(messages, anthropic.NewUserMessage(pendingBlocks...))
		case "assistant":
			messages = append(messages, anthropic.NewAssistantMessage(pendingBlocks...))
		}
		pendingBlocks = nil
		pendingRole = ""
	}

	appendRoleBlocks := func(role string, blocks []anthropic.ContentBlockParamUnion) {
		if len(blocks) == 0 {
			return
		}
		if pendingRole != "" && pendingRole != role {
			flushPending()
		}
		pendingRole = role
		pendingBlocks = append(pendingBlocks, blocks...)
	}

	for _, m := range req.Messages {
		switch m.Role {
		case domain.MessageRoleSystem:
			for _, p := range m.Parts {
				if p.Kind == domain.ContentText && p.Text != "" {
					sysBlocks = append(sysBlocks, anthropic.TextBlockParam{Text: p.Text})
				}
			}

		case domain.MessageRoleUser, domain.MessageRoleTool:
			var blocks []anthropic.ContentBlockParamUnion
			for _, p := range m.Parts {
				switch p.Kind {
				case domain.ContentText:
					if p.Text != "" {
						blocks = append(blocks, anthropic.NewTextBlock(p.Text))
					}
				case domain.ContentToolResult:
					if p.ToolResult != nil {
						blocks = append(blocks, anthropic.NewToolResultBlock(
							p.ToolResult.CallID,
							p.ToolResult.Output,
							p.ToolResult.IsError,
						))
					}
				case domain.ContentImage:
					if p.Image != nil {
						if len(p.Image.Data) > 0 {
							mt := p.Image.MediaType
							if mt == "" {
								mt = "image/png"
							}
							blocks = append(blocks, anthropic.NewImageBlockBase64(
								mt,
								base64.StdEncoding.EncodeToString(p.Image.Data),
							))
						} else if p.Image.URL != "" {
							blocks = append(blocks, anthropic.NewImageBlock(anthropic.URLImageSourceParam{
								URL: p.Image.URL,
							}))
						}
					}
				}
			}
			appendRoleBlocks("user", blocks)

		case domain.MessageRoleAssistant:
			var (
				blocks          []anthropic.ContentBlockParamUnion
				fallbackSummary string
			)
			for _, p := range m.Parts {
				switch p.Kind {
				case domain.ContentThinking:
					if p.Thinking != nil {
						if len(p.Thinking.OpaqueToken) > 0 {
							hasSignedThinking = true
							blocks = append(blocks, anthropic.NewThinkingBlock(
								string(p.Thinking.OpaqueToken),
								p.Thinking.Summary,
							))
						} else if p.Thinking.Summary != "" && fallbackSummary == "" {
							fallbackSummary = p.Thinking.Summary
						}
					}
				case domain.ContentText:
					if p.Text != "" {
						blocks = append(blocks, anthropic.NewTextBlock(p.Text))
					}
				case domain.ContentToolCall:
					if p.ToolCall != nil {
						argsJSON := RepairJSONObject(p.ToolCall.ArgumentsJSON)
						blocks = append(blocks, anthropic.NewToolUseBlock(
							p.ToolCall.CallID,
							json.RawMessage(argsJSON),
							p.ToolCall.Name,
						))
					}
				}
			}
			if len(blocks) == 0 && fallbackSummary != "" {
				blocks = append(blocks, anthropic.NewTextBlock(fallbackSummary))
			}
			appendRoleBlocks("assistant", blocks)
		}
	}
	flushPending()

	maxTokens := int64(req.MaxOutputTokens)
	if maxTokens <= 0 {
		maxTokens = 4096
	}

	params := anthropic.MessageNewParams{
		Model:     anthropic.Model(req.ModelID),
		MaxTokens: maxTokens,
		Messages:  messages,
		System:    sysBlocks,
	}

	if budget := anthropicThinkingBudget(req.ReasoningEffort, hasSignedThinking); budget > 0 {
		if params.MaxTokens <= budget {
			params.MaxTokens = budget + 1024
		}
		params.Thinking = anthropic.ThinkingConfigParamOfEnabled(budget)
	}

	if len(req.Tools) > 0 {
		tools := make([]anthropic.ToolUnionParam, 0, len(req.Tools))
		for _, t := range req.Tools {
			schema := toAnthropicInputSchema(t.InputSchema)
			tp := anthropic.ToolParam{
				Name:        t.Name,
				InputSchema: schema,
			}
			if t.Description != "" {
				tp.Description = anthropic.String(t.Description)
			}
			tools = append(tools, anthropic.ToolUnionParam{OfTool: &tp})
		}
		params.Tools = tools
	}

	return params
}

func anthropicThinkingBudget(effort string, hasSignedThinking bool) int64 {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "none", "disabled", "off":
		if hasSignedThinking {
			return 1024
		}
		return 0
	case "low", "minimal":
		return 2048
	case "medium":
		return 4096
	case "high":
		return 8192
	case "xhigh", "max":
		return 16384
	case "":
		if hasSignedThinking {
			return 2048
		}
		return 0
	default:
		return 4096
	}
}

func toAnthropicInputSchema(raw map[string]any) anthropic.ToolInputSchemaParam {
	var out anthropic.ToolInputSchemaParam
	if len(raw) == 0 {
		out.Properties = map[string]any{}
		return out
	}
	if props, ok := raw["properties"]; ok {
		out.Properties = props
	} else {
		out.Properties = map[string]any{}
	}
	if reqRaw, ok := raw["required"]; ok {
		switch v := reqRaw.(type) {
		case []string:
			out.Required = append([]string(nil), v...)
		case []any:
			reqs := make([]string, 0, len(v))
			for _, item := range v {
				if s, ok := item.(string); ok {
					reqs = append(reqs, s)
				}
			}
			out.Required = reqs
		}
	}
	for k, v := range raw {
		if k == "type" || k == "properties" || k == "required" {
			continue
		}
		if out.ExtraFields == nil {
			out.ExtraFields = make(map[string]any)
		}
		out.ExtraFields[k] = v
	}
	return out
}

func mapAnthropicStopReason(reason string, hasToolUse bool) StopReason {
	switch reason {
	case "tool_use":
		return StopToolUse
	case "max_tokens":
		return StopMaxTokens
	case "stop_sequence":
		return StopSequence
	case "end_turn":
		if hasToolUse {
			return StopToolUse
		}
		return StopEndTurn
	default:
		if hasToolUse {
			return StopToolUse
		}
		return StopEndTurn
	}
}
