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

	openai "github.com/openai/openai-go/v4"
	ooption "github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/responses"
	"github.com/openai/openai-go/v4/shared"
	"github.com/yosuang/philo/server/internal/domain"
)

type openAIResponsesDriver struct{}

type responsesItemAcc struct {
	kind    string
	itemID  string
	callID  string
	name    string
	argsBuf strings.Builder
	sumBuf  strings.Builder
	done    bool
}

type responsesSSEEvent struct {
	Type        string `json:"type"`
	OutputIndex int    `json:"output_index"`
	ItemID      string `json:"item_id"`
	Delta       string `json:"delta"`
	Arguments   string `json:"arguments"`
	Message     string `json:"message"`
	Item        *struct {
		ID               string          `json:"id"`
		Type             string          `json:"type"`
		CallID           string          `json:"call_id"`
		Name             string          `json:"name"`
		Arguments        json.RawMessage `json:"arguments"`
		EncryptedContent string          `json:"encrypted_content"`
		Summary          []struct {
			Text string `json:"text"`
		} `json:"summary"`
	} `json:"item"`
	Response *struct {
		Model  string `json:"model"`
		Status string `json:"status"`
		Output []struct {
			Type string `json:"type"`
		} `json:"output"`
		Usage struct {
			InputTokens        int `json:"input_tokens"`
			OutputTokens       int `json:"output_tokens"`
			InputTokensDetails struct {
				CachedTokens     int `json:"cached_tokens"`
				CacheWriteTokens int `json:"cache_write_tokens"`
			} `json:"input_tokens_details"`
		} `json:"usage"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	} `json:"response"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (openAIResponsesDriver) countTokens(context.Context, *http.Client, string, TurnRequest) (int, error) {
	return 0, domain.ErrNotFound
}

func (openAIResponsesDriver) streamTurn(
	ctx context.Context,
	hc *http.Client,
	baseURL string,
	req TurnRequest,
	onEvent func(StreamEvent) error,
) error {
	v1URL, err := normalizeOpenAIV1URL(baseURL, true)
	if err != nil {
		return err
	}
	params := buildOpenAIResponsesParams(req)
	svc := responses.NewResponseService(
		ooption.WithBaseURL(v1URL),
		ooption.WithHTTPClient(hc),
		ooption.WithMaxRetries(0),
	)
	var rawResp *http.Response
	stream := svc.NewStreaming(ctx, params, ooption.WithResponseInto(&rawResp))
	defer stream.Close()
	if err := stream.Err(); err != nil {
		return err
	}
	if rawResp == nil || rawResp.Body == nil {
		return errors.New("openai responses streaming response missing body")
	}

	var (
		items         []responsesItemAcc
		upstreamModel = req.ModelID
		hasToolCalls  bool
		usage         Usage
		emittedUsage  bool
		emittedDone   bool
		ev            responsesSSEEvent
	)

	ensureItem := func(idx int) *responsesItemAcc {
		if idx < 0 {
			idx = 0
		}
		if idx >= len(items) {
			grown := make([]responsesItemAcc, idx+1)
			copy(grown, items)
			items = grown
		}
		return &items[idx]
	}

	findItem := func(outIdx int, itemID string) *responsesItemAcc {
		if outIdx >= 0 && outIdx < len(items) && (itemID == "" || items[outIdx].itemID == "" || items[outIdx].itemID == itemID) {
			return &items[outIdx]
		}
		if itemID != "" {
			for i := range items {
				if items[i].itemID == itemID {
					return &items[i]
				}
			}
		}
		return ensureItem(outIdx)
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
		ev = responsesSSEEvent{}
		if err := json.Unmarshal(data, &ev); err != nil {
			return err
		}
		if isErrEv || ev.Type == "error" || ev.Type == "response.failed" || ev.Error != nil {
			if ev.Error != nil && ev.Error.Message != "" {
				return fmt.Errorf("responses stream error: %s", ev.Error.Message)
			}
			if ev.Response != nil && ev.Response.Error != nil && ev.Response.Error.Message != "" {
				return fmt.Errorf("responses stream error: %s", ev.Response.Error.Message)
			}
			if ev.Message != "" {
				return fmt.Errorf("responses stream error: %s", ev.Message)
			}
			return fmt.Errorf("responses stream error: %s", string(data))
		}

		switch ev.Type {
		case "response.created", "response.in_progress":
			if ev.Response != nil && ev.Response.Model != "" {
				upstreamModel = ev.Response.Model
			}

		case "response.output_item.added":
			if ev.Item == nil {
				continue
			}
			acc := ensureItem(ev.OutputIndex)
			acc.kind = ev.Item.Type
			acc.itemID = ev.Item.ID
			switch ev.Item.Type {
			case "function_call":
				hasToolCalls = true
				acc.callID = ev.Item.CallID
				if acc.callID == "" {
					acc.callID = ev.Item.ID
				}
				acc.name = ev.Item.Name
			case "reasoning":
				for _, s := range ev.Item.Summary {
					if s.Text != "" {
						acc.sumBuf.WriteString(s.Text)
					}
				}
			}

		case "response.output_text.delta":
			if ev.Delta != "" {
				if err := onEvent(StreamEvent{
					Kind:          EventTextDelta,
					TextDelta:     ev.Delta,
					UpstreamModel: upstreamModel,
				}); err != nil {
					return err
				}
			}

		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			if ev.Delta != "" {
				acc := findItem(ev.OutputIndex, ev.ItemID)
				if acc.kind == "" {
					acc.kind = "reasoning"
				}
				acc.sumBuf.WriteString(ev.Delta)
				if err := onEvent(StreamEvent{
					Kind:          EventThinkingDelta,
					TextDelta:     ev.Delta,
					UpstreamModel: upstreamModel,
				}); err != nil {
					return err
				}
			}

		case "response.function_call_arguments.delta":
			acc := findItem(ev.OutputIndex, ev.ItemID)
			if acc.kind == "" {
				acc.kind = "function_call"
			}
			hasToolCalls = true
			callID := acc.callID
			if callID == "" {
				callID = ev.ItemID
			}
			if ev.Delta != "" {
				acc.argsBuf.WriteString(ev.Delta)
				if err := onEvent(StreamEvent{
					Kind:          EventToolCallDelta,
					ToolCallID:    callID,
					ToolArgsDelta: ev.Delta,
					UpstreamModel: upstreamModel,
				}); err != nil {
					return err
				}
			}

		case "response.function_call_arguments.done":
			acc := findItem(ev.OutputIndex, ev.ItemID)
			if acc.argsBuf.Len() == 0 && ev.Arguments != "" {
				acc.argsBuf.WriteString(ev.Arguments)
			}

		case "response.output_item.done":
			if ev.Item == nil {
				continue
			}
			acc := findItem(ev.OutputIndex, ev.Item.ID)
			acc.done = true
			switch ev.Item.Type {
			case "reasoning":
				var summary string
				if len(ev.Item.Summary) > 0 {
					var sb strings.Builder
					for _, s := range ev.Item.Summary {
						sb.WriteString(s.Text)
					}
					summary = sb.String()
				}
				if summary == "" {
					summary = acc.sumBuf.String()
				}
				var opaque []byte
				if ev.Item.EncryptedContent != "" {
					opaque = []byte(ev.Item.EncryptedContent)
				}
				if err := onEvent(StreamEvent{
					Kind: EventThinkingDone,
					Thinking: &domain.ThinkingPart{
						Summary:       summary,
						SourceDialect: domain.DialectOpenAIResponses,
						UpstreamModel: upstreamModel,
						OpaqueToken:   opaque,
					},
					UpstreamModel: upstreamModel,
				}); err != nil {
					return err
				}

			case "function_call":
				hasToolCalls = true
				callID := ev.Item.CallID
				if callID == "" {
					callID = acc.callID
				}
				if callID == "" {
					callID = ev.Item.ID
				}
				name := ev.Item.Name
				if name == "" {
					name = acc.name
				}
				rawArgs := decodeRawArguments(ev.Item.Arguments)
				if rawArgs == "" {
					rawArgs = acc.argsBuf.String()
				}
				argsJSON := RepairJSONObject(rawArgs)
				if err := onEvent(StreamEvent{
					Kind:       EventToolCallDone,
					ToolCallID: callID,
					ToolCall: &domain.ToolCallPart{
						CallID:        callID,
						Name:          name,
						ArgumentsJSON: argsJSON,
					},
					UpstreamModel: upstreamModel,
				}); err != nil {
					return err
				}
			}

		case "response.completed", "response.incomplete":
			if ev.Response != nil {
				if ev.Response.Model != "" {
					upstreamModel = ev.Response.Model
				}
				for _, outItem := range ev.Response.Output {
					if outItem.Type == "function_call" {
						hasToolCalls = true
					}
				}
				usage = Usage{
					InputTokens:      ev.Response.Usage.InputTokens,
					OutputTokens:     ev.Response.Usage.OutputTokens,
					CacheReadTokens:  ev.Response.Usage.InputTokensDetails.CachedTokens,
					CacheWriteTokens: ev.Response.Usage.InputTokensDetails.CacheWriteTokens,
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
			stop := StopEndTurn
			if ev.Type == "response.incomplete" || (ev.Response != nil && ev.Response.Status == "incomplete") {
				stop = StopMaxTokens
			} else if hasToolCalls {
				stop = StopToolUse
			}
			uDone := usage
			emittedDone = true
			if err := onEvent(StreamEvent{
				Kind:          EventDone,
				Usage:         &uDone,
				StopReason:    stop,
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
		for i := range items {
			acc := &items[i]
			if acc.done {
				continue
			}
			switch acc.kind {
			case "reasoning":
				if err := onEvent(StreamEvent{
					Kind: EventThinkingDone,
					Thinking: &domain.ThinkingPart{
						Summary:       acc.sumBuf.String(),
						SourceDialect: domain.DialectOpenAIResponses,
						UpstreamModel: upstreamModel,
					},
					UpstreamModel: upstreamModel,
				}); err != nil {
					return err
				}
			case "function_call":
				hasToolCalls = true
				if err := onEvent(StreamEvent{
					Kind:       EventToolCallDone,
					ToolCallID: acc.callID,
					ToolCall: &domain.ToolCallPart{
						CallID:        acc.callID,
						Name:          acc.name,
						ArgumentsJSON: RepairJSONObject(acc.argsBuf.String()),
					},
					UpstreamModel: upstreamModel,
				}); err != nil {
					return err
				}
			}
		}
		if !emittedUsage && (usage.InputTokens > 0 || usage.OutputTokens > 0) {
			uCopy := usage
			if err := onEvent(StreamEvent{
				Kind:          EventUsage,
				Usage:         &uCopy,
				UpstreamModel: upstreamModel,
			}); err != nil {
				return err
			}
		}
		stop := StopEndTurn
		if hasToolCalls {
			stop = StopToolUse
		}
		uDone := usage
		if err := onEvent(StreamEvent{
			Kind:          EventDone,
			Usage:         &uDone,
			StopReason:    stop,
			UpstreamModel: upstreamModel,
		}); err != nil {
			return err
		}
	}
	return nil
}

func decodeRawArguments(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return s
		}
	}
	return string(trimmed)
}

func buildOpenAIResponsesParams(req TurnRequest) responses.ResponseNewParams {
	var sysParts []string
	for _, sb := range req.System {
		if sb.Text != "" {
			sysParts = append(sysParts, sb.Text)
		}
	}

	var (
		items             responses.ResponseInputParam
		hasEncryptedInput bool
		reasoningSeq      int
	)

	for _, m := range req.Messages {
		switch m.Role {
		case domain.MessageRoleSystem:
			for _, p := range m.Parts {
				if p.Kind == domain.ContentText && p.Text != "" {
					sysParts = append(sysParts, p.Text)
				}
			}

		case domain.MessageRoleUser:
			var contentList responses.ResponseInputMessageContentListParam
			flushUser := func() {
				if len(contentList) > 0 {
					items = append(items, responses.ResponseInputItemParamOfMessage(
						contentList,
						responses.EasyInputMessageRoleUser,
					))
					contentList = nil
				}
			}
			for _, p := range m.Parts {
				switch p.Kind {
				case domain.ContentText:
					if p.Text != "" {
						contentList = append(contentList, responses.ResponseInputContentParamOfInputText(p.Text))
					}
				case domain.ContentImage:
					if p.Image != nil {
						imgURL := imageDataOrURL(p.Image)
						if imgURL != "" {
							im := responses.ResponseInputContentParamOfInputImage(responses.ResponseInputImageDetail("auto"))
							im.OfInputImage.ImageURL = openai.String(imgURL)
							contentList = append(contentList, im)
						}
					}
				case domain.ContentToolResult:
					if p.ToolResult != nil {
						flushUser()
						outItem := responses.ResponseInputItemParamOfFunctionCallOutput(p.ToolResult.Output)
						outItem.OfFunctionCallOutput.CallID = openai.String(p.ToolResult.CallID)
						items = append(items, outItem)
					}
				}
			}
			flushUser()

		case domain.MessageRoleTool:
			for _, p := range m.Parts {
				if p.Kind == domain.ContentToolResult && p.ToolResult != nil {
					outItem := responses.ResponseInputItemParamOfFunctionCallOutput(p.ToolResult.Output)
					outItem.OfFunctionCallOutput.CallID = openai.String(p.ToolResult.CallID)
					items = append(items, outItem)
				}
			}

		case domain.MessageRoleAssistant:
			for _, p := range m.Parts {
				switch p.Kind {
				case domain.ContentThinking:
					if p.Thinking != nil && len(p.Thinking.OpaqueToken) > 0 {
						hasEncryptedInput = true
						summaries := make([]responses.ResponseReasoningItemSummaryParam, 0, 1)
						if p.Thinking.Summary != "" {
							summaries = append(summaries, responses.ResponseReasoningItemSummaryParam{
								Text: p.Thinking.Summary,
							})
						}
						rItem := responses.ResponseReasoningItemParam{
							ID:               fmt.Sprintf("rs_%d", reasoningSeq),
							Summary:          summaries,
							EncryptedContent: openai.String(string(p.Thinking.OpaqueToken)),
						}
						reasoningSeq++
						items = append(items, responses.ResponseInputItemUnionParam{OfReasoning: &rItem})
					}
				case domain.ContentText:
					if p.Text != "" {
						items = append(items, responses.ResponseInputItemParamOfMessage(
							p.Text,
							responses.EasyInputMessageRole("assistant"),
						))
					}
				case domain.ContentToolCall:
					if p.ToolCall != nil {
						items = append(items, responses.ResponseInputItemParamOfFunctionCall(
							RepairJSONObject(p.ToolCall.ArgumentsJSON),
							p.ToolCall.CallID,
							p.ToolCall.Name,
						))
					}
				}
			}
		}
	}

	params := responses.ResponseNewParams{
		Model: shared.ResponsesModel(req.ModelID),
		Store: openai.Bool(false),
		Input: responses.ResponseNewParamsInputUnion{
			OfInputItemList: items,
		},
	}
	if len(sysParts) > 0 {
		params.Instructions = openai.String(strings.Join(sysParts, "\n\n"))
	}
	if req.MaxOutputTokens > 0 {
		params.MaxOutputTokens = openai.Int(int64(req.MaxOutputTokens))
	}

	effort := strings.ToLower(strings.TrimSpace(req.ReasoningEffort))
	if effort != "" && effort != "none" && effort != "disabled" && effort != "off" {
		params.Reasoning = shared.ReasoningParam{
			Effort:  shared.ReasoningEffort(effort),
			Summary: shared.ReasoningSummary("auto"),
		}
		params.Include = []responses.ResponseIncludable{
			responses.ResponseIncludable("reasoning.encrypted_content"),
		}
	} else if hasEncryptedInput {
		params.Include = []responses.ResponseIncludable{
			responses.ResponseIncludable("reasoning.encrypted_content"),
		}
	}

	if len(req.Tools) > 0 {
		tools := make([]responses.ToolUnionParam, 0, len(req.Tools))
		for _, t := range req.Tools {
			schema := t.InputSchema
			if len(schema) == 0 {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			fn := responses.FunctionToolParam{
				Name:       t.Name,
				Parameters: schema,
				Strict:     openai.Bool(false),
			}
			if t.Description != "" {
				fn.Description = openai.String(t.Description)
			}
			tools = append(tools, responses.ToolUnionParam{OfFunction: &fn})
		}
		params.Tools = tools
	}

	return params
}

func imageDataOrURL(im *domain.ImagePart) string {
	if im == nil {
		return ""
	}
	if len(im.Data) > 0 {
		mt := im.MediaType
		if mt == "" {
			mt = "image/png"
		}
		return "data:" + mt + ";base64," + base64.StdEncoding.EncodeToString(im.Data)
	}
	return im.URL
}
