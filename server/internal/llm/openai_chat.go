package llm

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strings"

	openai "github.com/openai/openai-go/v4"
	ooption "github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/shared"
	"github.com/yosuang/philo/server/internal/domain"
)

type openAIChatDriver struct{}

type chatToolAcc struct {
	id      string
	name    string
	argsBuf strings.Builder
	done    bool
}

func (openAIChatDriver) countTokens(context.Context, *http.Client, string, TurnRequest) (int, error) {
	return 0, domain.ErrNotFound
}

type chatSSEChoice struct {
	Index        int    `json:"index"`
	FinishReason string `json:"finish_reason"`
	Delta        struct {
		Content          string `json:"content"`
		ReasoningContent string `json:"reasoning_content"`
		Reasoning        string `json:"reasoning"`
		ToolCalls        []struct {
			Index    int    `json:"index"`
			ID       string `json:"id"`
			Function struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			} `json:"function"`
		} `json:"tool_calls"`
	} `json:"delta"`
}

type chatSSEChunk struct {
	Model   string          `json:"model"`
	Choices []chatSSEChoice `json:"choices"`
	Usage   *struct {
		PromptTokens        int `json:"prompt_tokens"`
		CompletionTokens    int `json:"completion_tokens"`
		TotalTokens         int `json:"total_tokens"`
		PromptTokensDetails struct {
			CachedTokens     int `json:"cached_tokens"`
			CacheWriteTokens int `json:"cache_write_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (openAIChatDriver) streamTurn(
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
	params := buildOpenAIChatParams(req)
	svc := openai.NewChatCompletionService(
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
		return errors.New("openai chat streaming response missing body")
	}

	var (
		toolAccs      []chatToolAcc
		thinkBuf      strings.Builder
		hasThinking   bool
		thinkingDone  bool
		upstreamModel = req.ModelID
		stopReason    = StopEndTurn
		usage         Usage
		hasUsage      bool
		chunk         chatSSEChunk
		choicesBacking = make([]chatSSEChoice, 0, 2)
	)

	ensureTool := func(idx int) *chatToolAcc {
		if idx < 0 {
			idx = 0
		}
		if idx >= len(toolAccs) {
			grown := make([]chatToolAcc, idx+1)
			copy(grown, toolAccs)
			toolAccs = grown
		}
		return &toolAccs[idx]
	}

	flushThinking := func() error {
		if !hasThinking || thinkingDone {
			return nil
		}
		thinkingDone = true
		return onEvent(StreamEvent{
			Kind: EventThinkingDone,
			Thinking: &domain.ThinkingPart{
				Summary:       thinkBuf.String(),
				SourceDialect: domain.DialectOpenAIChat,
				UpstreamModel: upstreamModel,
			},
			UpstreamModel: upstreamModel,
		})
	}

	flushTools := func() error {
		for i := range toolAccs {
			acc := &toolAccs[i]
			if acc.done || (acc.id == "" && acc.name == "" && acc.argsBuf.Len() == 0) {
				continue
			}
			acc.done = true
			if err := onEvent(StreamEvent{
				Kind:       EventToolCallDone,
				ToolCallID: acc.id,
				ToolCall: &domain.ToolCallPart{
					CallID:        acc.id,
					Name:          acc.name,
					ArgumentsJSON: RepairJSONObject(acc.argsBuf.String()),
				},
				UpstreamModel: upstreamModel,
			}); err != nil {
				return err
			}
		}
		return nil
	}

	reader := newSSEReader(rawResp.Body)
	for {
		data, isErrEv, ok := reader.next()
		if !ok {
			break
		}
		if len(data) == 0 {
			continue
		}
		if bytes.HasPrefix(data, []byte("[DONE]")) {
			break
		}
		for i := range choicesBacking {
			choicesBacking[i] = chatSSEChoice{}
		}
		chunk = chatSSEChunk{Choices: choicesBacking[:0]}
		if err := json.Unmarshal(data, &chunk); err != nil {
			return err
		}
		choicesBacking = chunk.Choices
		if isErrEv || chunk.Error != nil {
			if chunk.Error != nil && chunk.Error.Message != "" {
				return fmt.Errorf("chat stream error: %s", chunk.Error.Message)
			}
			return fmt.Errorf("chat stream error: %s", string(data))
		}

		if chunk.Model != "" {
			upstreamModel = chunk.Model
		}
		for _, choice := range chunk.Choices {
			rDelta := choice.Delta.ReasoningContent
			if rDelta == "" {
				rDelta = choice.Delta.Reasoning
			}
			if rDelta != "" {
				hasThinking = true
				thinkBuf.WriteString(rDelta)
				if err := onEvent(StreamEvent{
					Kind:          EventThinkingDelta,
					TextDelta:     rDelta,
					UpstreamModel: upstreamModel,
				}); err != nil {
					return err
				}
			}
			if choice.Delta.Content != "" {
				if err := flushThinking(); err != nil {
					return err
				}
				if err := onEvent(StreamEvent{
					Kind:          EventTextDelta,
					TextDelta:     choice.Delta.Content,
					UpstreamModel: upstreamModel,
				}); err != nil {
					return err
				}
			}
			for _, tc := range choice.Delta.ToolCalls {
				if err := flushThinking(); err != nil {
					return err
				}
				acc := ensureTool(tc.Index)
				if tc.ID != "" {
					acc.id = tc.ID
				}
				if tc.Function.Name != "" && acc.name == "" {
					acc.name = tc.Function.Name
				}
				if tc.Function.Arguments != "" {
					acc.argsBuf.WriteString(tc.Function.Arguments)
					if err := onEvent(StreamEvent{
						Kind:          EventToolCallDelta,
						ToolCallID:    acc.id,
						ToolArgsDelta: tc.Function.Arguments,
						UpstreamModel: upstreamModel,
					}); err != nil {
						return err
					}
				}
			}
			if choice.FinishReason != "" {
				if err := flushThinking(); err != nil {
					return err
				}
				if err := flushTools(); err != nil {
					return err
				}
				stopReason = mapOpenAIChatFinishReason(choice.FinishReason, len(toolAccs) > 0)
			}
		}

		if chunk.Usage != nil && (chunk.Usage.PromptTokens > 0 || chunk.Usage.CompletionTokens > 0 || chunk.Usage.TotalTokens > 0) {
			usage = Usage{
				InputTokens:      chunk.Usage.PromptTokens,
				OutputTokens:     chunk.Usage.CompletionTokens,
				CacheReadTokens:  chunk.Usage.PromptTokensDetails.CachedTokens,
				CacheWriteTokens: chunk.Usage.PromptTokensDetails.CacheWriteTokens,
			}
			hasUsage = true
			uCopy := usage
			if err := onEvent(StreamEvent{
				Kind:          EventUsage,
				Usage:         &uCopy,
				UpstreamModel: upstreamModel,
			}); err != nil {
				return err
			}
		}
	}

	if err := reader.err(); err != nil {
		return err
	}
	if err := flushThinking(); err != nil {
		return err
	}
	if err := flushTools(); err != nil {
		return err
	}
	if len(toolAccs) > 0 && stopReason == StopEndTurn {
		stopReason = StopToolUse
	}
	var doneUsage *Usage
	if hasUsage {
		uCopy := usage
		doneUsage = &uCopy
	}
	return onEvent(StreamEvent{
		Kind:          EventDone,
		Usage:         doneUsage,
		StopReason:    stopReason,
		UpstreamModel: upstreamModel,
	})
}

func buildOpenAIChatParams(req TurnRequest) openai.ChatCompletionNewParams {
	var msgs []openai.ChatCompletionMessageParamUnion

	var sysParts []string
	for _, sb := range req.System {
		if sb.Text != "" {
			sysParts = append(sysParts, sb.Text)
		}
	}
	if len(sysParts) > 0 {
		msgs = append(msgs, openai.SystemMessage(strings.Join(sysParts, "\n\n")))
	}

	for _, m := range req.Messages {
		switch m.Role {
		case domain.MessageRoleSystem:
			var sp []string
			for _, p := range m.Parts {
				if p.Kind == domain.ContentText && p.Text != "" {
					sp = append(sp, p.Text)
				}
			}
			if len(sp) > 0 {
				msgs = append(msgs, openai.SystemMessage(strings.Join(sp, "\n\n")))
			}

		case domain.MessageRoleUser:
			var (
				contentParts []openai.ChatCompletionContentPartUnionParam
				hasImages    bool
				texts        []string
			)
			flushUser := func() {
				if hasImages && len(contentParts) > 0 {
					msgs = append(msgs, openai.UserMessage(contentParts))
				} else if len(texts) > 0 {
					msgs = append(msgs, openai.UserMessage(strings.Join(texts, "\n")))
				}
				contentParts = nil
				texts = nil
				hasImages = false
			}
			for _, p := range m.Parts {
				switch p.Kind {
				case domain.ContentText:
					if p.Text != "" {
						texts = append(texts, p.Text)
						contentParts = append(contentParts, openai.TextContentPart(p.Text))
					}
				case domain.ContentImage:
					if p.Image != nil {
						if imgURL := imageDataOrURL(p.Image); imgURL != "" {
							hasImages = true
							contentParts = append(contentParts, openai.ImageContentPart(
								openai.ChatCompletionContentPartImageImageURLParam{URL: imgURL},
							))
						}
					}
				case domain.ContentToolResult:
					if p.ToolResult != nil {
						flushUser()
						msgs = append(msgs, openai.ToolMessage(p.ToolResult.Output, p.ToolResult.CallID))
					}
				}
			}
			flushUser()

		case domain.MessageRoleTool:
			for _, p := range m.Parts {
				if p.Kind == domain.ContentToolResult && p.ToolResult != nil {
					msgs = append(msgs, openai.ToolMessage(p.ToolResult.Output, p.ToolResult.CallID))
				}
			}

		case domain.MessageRoleAssistant:
			var (
				textParts []string
				toolCalls []openai.ChatCompletionMessageToolCallUnionParam
			)
			for _, p := range m.Parts {
				switch p.Kind {
				case domain.ContentText:
					if p.Text != "" {
						textParts = append(textParts, p.Text)
					}
				case domain.ContentToolCall:
					if p.ToolCall != nil {
						toolCalls = append(toolCalls, openai.ChatCompletionMessageToolCallUnionParam{
							OfFunction: &openai.ChatCompletionMessageFunctionToolCallParam{
								ID: p.ToolCall.CallID,
								Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{
									Name:      p.ToolCall.Name,
									Arguments: RepairJSONObject(p.ToolCall.ArgumentsJSON),
								},
							},
						})
					}
				}
			}
			if len(textParts) > 0 || len(toolCalls) > 0 {
				asst := openai.ChatCompletionAssistantMessageParam{
					ToolCalls: toolCalls,
				}
				if len(textParts) > 0 {
					asst.Content.OfString = openai.String(strings.Join(textParts, "\n"))
				}
				msgs = append(msgs, openai.ChatCompletionMessageParamUnion{OfAssistant: &asst})
			}
		}
	}

	params := openai.ChatCompletionNewParams{
		Model:    shared.ChatModel(req.ModelID),
		Messages: msgs,
		StreamOptions: openai.ChatCompletionStreamOptionsParam{
			IncludeUsage: openai.Bool(true),
		},
	}
	if req.MaxOutputTokens > 0 {
		params.MaxCompletionTokens = openai.Int(int64(req.MaxOutputTokens))
	}
	effort := strings.ToLower(strings.TrimSpace(req.ReasoningEffort))
	if effort != "" && effort != "none" && effort != "disabled" && effort != "off" {
		params.ReasoningEffort = shared.ReasoningEffort(effort)
	}
	if len(req.Tools) > 0 {
		tools := make([]openai.ChatCompletionToolUnionParam, 0, len(req.Tools))
		for _, t := range req.Tools {
			schema := t.InputSchema
			if len(schema) == 0 {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			fn := shared.FunctionDefinitionParam{
				Name:       t.Name,
				Parameters: shared.FunctionParameters(schema),
			}
			if t.Description != "" {
				fn.Description = openai.String(t.Description)
			}
			tools = append(tools, openai.ChatCompletionFunctionTool(fn))
		}
		params.Tools = tools
	}
	return params
}

func mapOpenAIChatFinishReason(reason string, hasTools bool) StopReason {
	switch reason {
	case "tool_calls", "function_call":
		return StopToolUse
	case "length":
		return StopMaxTokens
	case "stop":
		if hasTools {
			return StopToolUse
		}
		return StopEndTurn
	default:
		if hasTools {
			return StopToolUse
		}
		return StopEndTurn
	}
}

func (c *Client) Embed(ctx context.Context, ep domain.ModelEndpoint, modelID string, texts []string) ([][]float32, error) {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return nil, fmt.Errorf("%w: embedding model id is required", domain.ErrInvalidInput)
	}
	hc, err := c.httpClientForEndpoint(ctx, ep, "", authModeBearer)
	if err != nil {
		return nil, err
	}
	v1URL, err := normalizeOpenAIV1URL(ep.BaseURL, ep.AllowPlainHTTP)
	if err != nil {
		return nil, err
	}
	if len(texts) == 0 {
		return [][]float32{}, nil
	}
	svc := openai.NewEmbeddingService(
		ooption.WithBaseURL(v1URL),
		ooption.WithHTTPClient(hc),
		ooption.WithMaxRetries(0),
	)
	res, err := svc.New(ctx, openai.EmbeddingNewParams{
		Model:          openai.EmbeddingModel(modelID),
		Input:          openai.EmbeddingNewParamsInputUnion{OfArrayOfStrings: texts},
		EncodingFormat: openai.EmbeddingNewParamsEncodingFormatFloat,
	})
	if err != nil {
		return nil, err
	}
	if len(res.Data) != len(texts) {
		return nil, fmt.Errorf("embeddings count mismatch: got %d, want %d", len(res.Data), len(texts))
	}
	out := make([][]float32, len(texts))
	for pos, item := range res.Data {
		floats := item.Embedding.AsFloatArray()
		vec := make([]float32, len(floats))
		var sumSq float64
		for i, v := range floats {
			vec[i] = float32(v)
			sumSq += v * v
		}
		if sumSq > 0 {
			invNorm := float32(1.0 / math.Sqrt(sumSq))
			for i := range vec {
				vec[i] *= invNorm
			}
		}
		targetIdx := int(item.Index)
		if targetIdx < 0 || targetIdx >= len(out) || out[targetIdx] != nil {
			targetIdx = pos
		}
		out[targetIdx] = vec
	}
	return out, nil
}

type rerankWireRequest struct {
	Model     string   `json:"model"`
	Query     string   `json:"query"`
	Documents []string `json:"documents"`
	TopN      int      `json:"top_n"`
}

type rerankWireEntry struct {
	Index          int     `json:"index"`
	RelevanceScore float64 `json:"relevance_score"`
}

type rerankWireResponse struct {
	Results []rerankWireEntry `json:"results"`
	Data    []rerankWireEntry `json:"data"`
}

func (c *Client) Rerank(ctx context.Context, ep domain.ModelEndpoint, modelID string, query string, docs []string, topN int) ([]int, error) {
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return nil, fmt.Errorf("%w: rerank model id is required", domain.ErrInvalidInput)
	}
	hc, err := c.httpClientForEndpoint(ctx, ep, "", authModeBearer)
	if err != nil {
		return nil, err
	}
	v1URL, err := normalizeOpenAIV1URL(ep.BaseURL, ep.AllowPlainHTTP)
	if err != nil {
		return nil, err
	}
	if len(docs) == 0 {
		return []int{}, nil
	}
	if topN <= 0 || topN > len(docs) {
		topN = len(docs)
	}
	payload, err := json.Marshal(rerankWireRequest{
		Model:     modelID,
		Query:     query,
		Documents: docs,
		TopN:      topN,
	})
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, v1URL+"rerank", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")

	resp, err := hc.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("rerank http %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var parsed rerankWireResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode rerank response: %w", err)
	}
	entries := parsed.Results
	if len(entries) == 0 {
		entries = parsed.Data
	}
	slices.SortStableFunc(entries, func(a, b rerankWireEntry) int {
		return cmp.Compare(b.RelevanceScore, a.RelevanceScore)
	})
	seen := make([]bool, len(docs))
	out := make([]int, 0, min(topN, len(entries)))
	for _, entry := range entries {
		if entry.Index < 0 || entry.Index >= len(docs) || seen[entry.Index] {
			continue
		}
		seen[entry.Index] = true
		out = append(out, entry.Index)
		if len(out) == topN {
			break
		}
	}
	return out, nil
}
