package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"charm.land/catwalk/v3/pkg/embedded"

	"github.com/yosuang/philo/server/internal/domain"
)

func testSecretLookup(secrets map[domain.SecretID]string) SecretLookup {
	return func(_ context.Context, _ domain.OwnerID, secretID domain.SecretID) ([]byte, error) {
		v, ok := secrets[secretID]
		if !ok {
			return nil, domain.ErrNotFound
		}
		return []byte(v), nil
	}
}

func writeSSE(w http.ResponseWriter, eventType string, data string) {
	if eventType != "" {
		_, _ = fmt.Fprintf(w, "event: %s\n", eventType)
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func TestAnthropicMessagesMultiTurnToolAndThinking(t *testing.T) {
	var (
		mu       sync.Mutex
		turn     int
		captured []map[string]any
		headers  []http.Header
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" {
			http.Error(w, "unexpected path: "+r.URL.Path, http.StatusNotFound)
			return
		}
		bodyBytes, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var payload map[string]any
		if err := json.Unmarshal(bodyBytes, &payload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		mu.Lock()
		turn++
		curTurn := turn
		captured = append(captured, payload)
		headers = append(headers, r.Header.Clone())
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)

		switch curTurn {
		case 1:
			writeSSE(w, "message_start", `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4-5-20250929","content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":42,"output_tokens":1,"cache_read_input_tokens":10,"cache_creation_input_tokens":5}}}`)
			writeSSE(w, "content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`)
			writeSSE(w, "content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Checking weather tool"}}`)
			writeSSE(w, "content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-anth-opaque-token-1"}}`)
			writeSSE(w, "content_block_stop", `{"type":"content_block_stop","index":0}`)
			writeSSE(w, "content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`)
			writeSSE(w, "content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Let me check."}}`)
			writeSSE(w, "content_block_stop", `{"type":"content_block_stop","index":1}`)
			writeSSE(w, "content_block_start", `{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_01","name":"get_weather","input":{}}}`)
			writeSSE(w, "content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"city\":"}}`)
			writeSSE(w, "content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"\"Kyoto\"}"}}`)
			writeSSE(w, "content_block_stop", `{"type":"content_block_stop","index":2}`)
			writeSSE(w, "message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":28}}`)
			writeSSE(w, "message_stop", `{"type":"message_stop"}`)

		case 2, 3:
			modelName := "claude-sonnet-4-5-20250929"
			if curTurn == 3 {
				modelName = "claude-opus-4-6"
			}
			writeSSE(w, "message_start", fmt.Sprintf(`{"type":"message_start","message":{"id":"msg_%d","type":"message","role":"assistant","model":%q,"content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":80,"output_tokens":1,"cache_read_input_tokens":40,"cache_creation_input_tokens":0}}}`, curTurn, modelName))
			writeSSE(w, "content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
			writeSSE(w, "content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"It is 18C in Kyoto."}}`)
			writeSSE(w, "content_block_stop", `{"type":"content_block_stop","index":0}`)
			writeSSE(w, "message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":12}}`)
			writeSSE(w, "message_stop", `{"type":"message_stop"}`)
		}
	}))
	defer srv.Close()

	client := NewClient(srv.Client(), testSecretLookup(map[domain.SecretID]string{
		"sec_anth": "anth-secret-key",
	}))
	ep := domain.ModelEndpoint{
		ID:                "ep_anth",
		OwnerID:           "owner_1",
		Dialect:           domain.DialectAnthropicMessages,
		BaseURL:           srv.URL + "/v1",
		APIKeySecretID:    "sec_anth",
		SessionHeaderName: "X-Session-Affinity",
		StaticHeaders:     map[string]string{"X-Custom-Tenant": "philo-test"},
		AllowPlainHTTP:    true,
	}

	tools := []ToolSpec{
		{
			Name:        "get_weather",
			Description: "Lookup city weather",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"city": map[string]any{"type": "string"},
				},
				"required": []string{"city"},
			},
		},
	}

	var (
		gotThinking *domain.ThinkingPart
		gotToolCall *domain.ToolCallPart
		gotText     strings.Builder
		gotDone     StreamEvent
	)
	req1 := TurnRequest{
		SessionID:       "sess_anth_99",
		ModelID:         "claude-sonnet-4-5-20250929",
		System:          []SystemBlock{{Text: "You are Philo.", CacheHint: true}},
		Messages:        []domain.Message{{Role: domain.MessageRoleUser, Parts: []domain.ContentPart{{Kind: domain.ContentText, Text: "Weather in Kyoto?"}}}},
		Tools:           tools,
		MaxOutputTokens: 2048,
		ReasoningEffort: "low",
	}

	err := client.StreamTurn(context.Background(), ep, req1, func(ev StreamEvent) error {
		switch ev.Kind {
		case EventTextDelta:
			gotText.WriteString(ev.TextDelta)
		case EventThinkingDone:
			gotThinking = ev.Thinking
		case EventToolCallDone:
			gotToolCall = ev.ToolCall
		case EventDone:
			gotDone = ev
		}
		return nil
	})
	if err != nil {
		t.Fatalf("turn 1 StreamTurn failed: %v", err)
	}
	if gotThinking == nil || string(gotThinking.OpaqueToken) != "sig-anth-opaque-token-1" || gotThinking.Summary != "Checking weather tool" {
		t.Fatalf("unexpected thinking part: %+v", gotThinking)
	}
	if gotThinking.SourceDialect != domain.DialectAnthropicMessages || gotThinking.UpstreamModel != "claude-sonnet-4-5-20250929" {
		t.Fatalf("unexpected thinking provenance: %+v", gotThinking)
	}
	if gotToolCall == nil || gotToolCall.CallID != "toolu_01" || gotToolCall.Name != "get_weather" || gotToolCall.ArgumentsJSON != `{"city":"Kyoto"}` {
		t.Fatalf("unexpected tool call: %+v", gotToolCall)
	}
	if gotDone.StopReason != StopToolUse || gotDone.Usage == nil || gotDone.Usage.InputTokens != 42 || gotDone.Usage.OutputTokens != 28 || gotDone.Usage.CacheReadTokens != 10 || gotDone.Usage.CacheWriteTokens != 5 {
		t.Fatalf("unexpected done event: %+v (usage=%+v)", gotDone, gotDone.Usage)
	}

	history := []domain.Message{
		req1.Messages[0],
		{
			Role: domain.MessageRoleAssistant,
			Parts: []domain.ContentPart{
				{Kind: domain.ContentThinking, Thinking: gotThinking},
				{Kind: domain.ContentText, Text: gotText.String()},
				{Kind: domain.ContentToolCall, ToolCall: gotToolCall},
			},
		},
		{
			Role: domain.MessageRoleTool,
			Parts: []domain.ContentPart{
				{
					Kind: domain.ContentToolResult,
					ToolResult: &domain.ToolResultPart{
						CallID: "toolu_01",
						Name:   "get_weather",
						Output: `{"temp_c":18}`,
					},
				},
			},
		},
	}

	var turn2Text strings.Builder
	var turn2Done StreamEvent
	req2 := TurnRequest{
		SessionID:       "sess_anth_99",
		ModelID:         "claude-sonnet-4-5-20250929",
		System:          req1.System,
		Messages:        history,
		Tools:           tools,
		MaxOutputTokens: 2048,
	}
	if err := client.StreamTurn(context.Background(), ep, req2, func(ev StreamEvent) error {
		if ev.Kind == EventTextDelta {
			turn2Text.WriteString(ev.TextDelta)
		}
		if ev.Kind == EventDone {
			turn2Done = ev
		}
		return nil
	}); err != nil {
		t.Fatalf("turn 2 StreamTurn failed: %v", err)
	}
	if turn2Text.String() != "It is 18C in Kyoto." || turn2Done.StopReason != StopEndTurn {
		t.Fatalf("unexpected turn 2 output=%q stop=%q", turn2Text.String(), turn2Done.StopReason)
	}

	req3 := req2
	req3.ModelID = "claude-opus-4-6"
	if err := client.StreamTurn(context.Background(), ep, req3, nil); err != nil {
		t.Fatalf("turn 3 StreamTurn failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(captured) != 3 {
		t.Fatalf("expected 3 captured requests, got %d", len(captured))
	}
	for i, h := range headers {
		if h.Get("User-Agent") != "philo/0.2.0" {
			t.Fatalf("turn %d User-Agent = %q", i+1, h.Get("User-Agent"))
		}
		if h.Get("X-Api-Key") != "anth-secret-key" {
			t.Fatalf("turn %d x-api-key = %q", i+1, h.Get("X-Api-Key"))
		}
		if h.Get("X-Session-Affinity") != "sess_anth_99" {
			t.Fatalf("turn %d session header = %q", i+1, h.Get("X-Session-Affinity"))
		}
		if h.Get("X-Custom-Tenant") != "philo-test" {
			t.Fatalf("turn %d static header = %q", i+1, h.Get("X-Custom-Tenant"))
		}
	}

	sys1, _ := json.Marshal(captured[0]["system"])
	if !strings.Contains(string(sys1), `"ephemeral"`) {
		t.Fatalf("expected cache_control ephemeral on turn 1 system block: %s", string(sys1))
	}
	turn2Raw, _ := json.Marshal(captured[1]["messages"])
	if !strings.Contains(string(turn2Raw), `"sig-anth-opaque-token-1"`) {
		t.Fatalf("expected same-model turn 2 to retain opaque signature: %s", string(turn2Raw))
	}
	turn3Raw, _ := json.Marshal(captured[2]["messages"])
	if strings.Contains(string(turn3Raw), `"sig-anth-opaque-token-1"`) {
		t.Fatalf("expected cross-model turn 3 to strip opaque signature: %s", string(turn3Raw))
	}
}

func TestOpenAIResponsesMultiTurnToolAndEncryptedReasoning(t *testing.T) {
	var (
		mu       sync.Mutex
		turn     int
		captured []map[string]any
		headers  []http.Header
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" {
			http.Error(w, "unexpected path: "+r.URL.Path, http.StatusNotFound)
			return
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var payload map[string]any
		if err := json.Unmarshal(raw, &payload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		turn++
		curTurn := turn
		captured = append(captured, payload)
		headers = append(headers, r.Header.Clone())
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)

		switch curTurn {
		case 1:
			writeSSE(w, "response.created", `{"type":"response.created","sequence_number":1,"response":{"id":"resp_1","object":"response","model":"gpt-5.2-2026-01","status":"in_progress","output":[]}}`)
			writeSSE(w, "response.output_item.added", `{"type":"response.output_item.added","sequence_number":2,"output_index":0,"item":{"id":"rs_abc","type":"reasoning","summary":[]}}`)
			writeSSE(w, "response.reasoning_summary_text.delta", `{"type":"response.reasoning_summary_text.delta","sequence_number":3,"item_id":"rs_abc","output_index":0,"summary_index":0,"delta":"Need calculator"}`)
			writeSSE(w, "response.output_item.done", `{"type":"response.output_item.done","sequence_number":4,"output_index":0,"item":{"id":"rs_abc","type":"reasoning","summary":[{"type":"summary_text","text":"Need calculator"}],"encrypted_content":"enc-resp-opaque-777"}}`)
			writeSSE(w, "response.output_item.added", `{"type":"response.output_item.added","sequence_number":5,"output_index":1,"item":{"id":"fc_1","type":"function_call","call_id":"call_resp_1","name":"multiply","arguments":""}}`)
			writeSSE(w, "response.function_call_arguments.delta", `{"type":"response.function_call_arguments.delta","sequence_number":6,"item_id":"fc_1","output_index":1,"delta":"{\"a\":6,"}`)
			writeSSE(w, "response.function_call_arguments.delta", `{"type":"response.function_call_arguments.delta","sequence_number":7,"item_id":"fc_1","output_index":1,"delta":"\"b\":7}"}`)
			writeSSE(w, "response.function_call_arguments.done", `{"type":"response.function_call_arguments.done","sequence_number":8,"item_id":"fc_1","output_index":1,"arguments":"{\"a\":6,\"b\":7}"}`)
			writeSSE(w, "response.output_item.done", `{"type":"response.output_item.done","sequence_number":9,"output_index":1,"item":{"id":"fc_1","type":"function_call","call_id":"call_resp_1","name":"multiply","arguments":"{\"a\":6,\"b\":7}"}}`)
			writeSSE(w, "response.completed", `{"type":"response.completed","sequence_number":10,"response":{"id":"resp_1","object":"response","model":"gpt-5.2-2026-01","status":"completed","output":[{"id":"fc_1","type":"function_call","call_id":"call_resp_1","name":"multiply","arguments":"{\"a\":6,\"b\":7}"}],"usage":{"input_tokens":50,"output_tokens":20,"total_tokens":70,"input_tokens_details":{"cached_tokens":16,"cache_write_tokens":0},"output_tokens_details":{"reasoning_tokens":8}}}}`)

		case 2, 3:
			writeSSE(w, "response.created", `{"type":"response.created","sequence_number":1,"response":{"id":"resp_2","object":"response","model":"gpt-5.2-2026-01","status":"in_progress","output":[]}}`)
			writeSSE(w, "response.output_text.delta", `{"type":"response.output_text.delta","sequence_number":2,"item_id":"msg_out","output_index":0,"content_index":0,"delta":"6 * 7 = 42"}`)
			writeSSE(w, "response.completed", `{"type":"response.completed","sequence_number":3,"response":{"id":"resp_2","object":"response","model":"gpt-5.2-2026-01","status":"completed","output":[],"usage":{"input_tokens":64,"output_tokens":9,"total_tokens":73,"input_tokens_details":{"cached_tokens":32,"cache_write_tokens":0},"output_tokens_details":{"reasoning_tokens":0}}}}`)
		}
	}))
	defer srv.Close()

	client := NewClient(srv.Client(), testSecretLookup(map[domain.SecretID]string{
		"sec_oai": "oai-bearer-token",
	}))
	ep := domain.ModelEndpoint{
		ID:                "ep_resp",
		OwnerID:           "owner_1",
		Dialect:           domain.DialectOpenAIResponses,
		BaseURL:           srv.URL,
		APIKeySecretID:    "sec_oai",
		SessionHeaderName: "X-Affinity-Key",
		AllowPlainHTTP:    true,
	}
	tools := []ToolSpec{
		{
			Name:        "multiply",
			Description: "Multiply integers",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"a": map[string]any{"type": "integer"},
					"b": map[string]any{"type": "integer"},
				},
			},
		},
	}

	var (
		thinkingPart *domain.ThinkingPart
		toolPart     *domain.ToolCallPart
		doneEv       StreamEvent
	)
	req1 := TurnRequest{
		SessionID:       "sess_resp_1",
		ModelID:         "gpt-5.2-2026-01",
		System:          []SystemBlock{{Text: "Use tools accurately."}},
		Messages:        []domain.Message{{Role: domain.MessageRoleUser, Parts: []domain.ContentPart{{Kind: domain.ContentText, Text: "Compute 6*7"}}}},
		Tools:           tools,
		MaxOutputTokens: 1024,
		ReasoningEffort: "high",
	}
	if err := client.StreamTurn(context.Background(), ep, req1, func(ev StreamEvent) error {
		switch ev.Kind {
		case EventThinkingDone:
			thinkingPart = ev.Thinking
		case EventToolCallDone:
			toolPart = ev.ToolCall
		case EventDone:
			doneEv = ev
		}
		return nil
	}); err != nil {
		t.Fatalf("responses turn 1 failed: %v", err)
	}
	if thinkingPart == nil || string(thinkingPart.OpaqueToken) != "enc-resp-opaque-777" || thinkingPart.Summary != "Need calculator" {
		t.Fatalf("unexpected responses thinking part: %+v", thinkingPart)
	}
	if toolPart == nil || toolPart.CallID != "call_resp_1" || toolPart.ArgumentsJSON != `{"a":6,"b":7}` {
		t.Fatalf("unexpected responses tool call: %+v", toolPart)
	}
	if doneEv.StopReason != StopToolUse || doneEv.Usage == nil || doneEv.Usage.CacheReadTokens != 16 {
		t.Fatalf("unexpected responses done event: %+v", doneEv)
	}

	history := []domain.Message{
		req1.Messages[0],
		{
			Role: domain.MessageRoleAssistant,
			Parts: []domain.ContentPart{
				{Kind: domain.ContentThinking, Thinking: thinkingPart},
				{Kind: domain.ContentToolCall, ToolCall: toolPart},
			},
		},
		{
			Role: domain.MessageRoleTool,
			Parts: []domain.ContentPart{
				{
					Kind: domain.ContentToolResult,
					ToolResult: &domain.ToolResultPart{
						CallID: "call_resp_1",
						Name:   "multiply",
						Output: "42",
					},
				},
			},
		},
	}

	var answer strings.Builder
	req2 := TurnRequest{
		SessionID: "sess_resp_1",
		ModelID:   "gpt-5.2-2026-01",
		System:    req1.System,
		Messages:  history,
		Tools:     tools,
	}
	if err := client.StreamTurn(context.Background(), ep, req2, func(ev StreamEvent) error {
		if ev.Kind == EventTextDelta {
			answer.WriteString(ev.TextDelta)
		}
		return nil
	}); err != nil {
		t.Fatalf("responses turn 2 failed: %v", err)
	}
	if answer.String() != "6 * 7 = 42" {
		t.Fatalf("unexpected turn 2 text: %q", answer.String())
	}

	req3 := req2
	req3.ModelID = "gpt-5.3-other"
	if err := client.StreamTurn(context.Background(), ep, req3, nil); err != nil {
		t.Fatalf("responses turn 3 failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if headers[0].Get("Authorization") != "Bearer oai-bearer-token" {
		t.Fatalf("expected bearer token, got %q", headers[0].Get("Authorization"))
	}
	if headers[1].Get("X-Affinity-Key") != "sess_resp_1" {
		t.Fatalf("expected session header on turn 2, got %q", headers[1].Get("X-Affinity-Key"))
	}
	in2, _ := json.Marshal(captured[1]["input"])
	if !strings.Contains(string(in2), `"enc-resp-opaque-777"`) || !strings.Contains(string(in2), `"function_call_output"`) || !strings.Contains(string(in2), `"call_resp_1"`) {
		t.Fatalf("turn 2 missing encrypted reasoning or function_call_output: %s", string(in2))
	}
	in3, _ := json.Marshal(captured[2]["input"])
	if strings.Contains(string(in3), `"enc-resp-opaque-777"`) {
		t.Fatalf("turn 3 cross-model failed to strip encrypted_content: %s", string(in3))
	}
}

func TestOpenAIChatMultiTurnToolStreaming(t *testing.T) {
	var (
		mu       sync.Mutex
		turn     int
		captured []map[string]any
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			http.Error(w, "unexpected path: "+r.URL.Path, http.StatusNotFound)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(raw, &payload)

		mu.Lock()
		turn++
		curTurn := turn
		captured = append(captured, payload)
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)

		if curTurn == 1 {
			writeSSE(w, "", `{"id":"chat_1","object":"chat.completion.chunk","created":1700000000,"model":"deepseek-r1","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"Thinking via chat..."},"finish_reason":null}]}`)
			writeSSE(w, "", `{"id":"chat_1","object":"chat.completion.chunk","created":1700000000,"model":"deepseek-r1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_chat_9","type":"function","function":{"name":"read_note","arguments":"{\"id\":"}}]},"finish_reason":null}]}`)
			writeSSE(w, "", `{"id":"chat_1","object":"chat.completion.chunk","created":1700000000,"model":"deepseek-r1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"n1\"}"}}]},"finish_reason":"tool_calls"}]}`)
			writeSSE(w, "", `{"id":"chat_1","object":"chat.completion.chunk","created":1700000000,"model":"deepseek-r1","choices":[],"usage":{"prompt_tokens":31,"completion_tokens":14,"total_tokens":45,"prompt_tokens_details":{"cached_tokens":8}}}`)
			writeSSE(w, "", `[DONE]`)
			return
		}

		writeSSE(w, "", `{"id":"chat_2","object":"chat.completion.chunk","created":1700000001,"model":"deepseek-r1","choices":[{"index":0,"delta":{"role":"assistant","content":"Note n1 says hello."},"finish_reason":"stop"}]}`)
		writeSSE(w, "", `{"id":"chat_2","object":"chat.completion.chunk","created":1700000001,"model":"deepseek-r1","choices":[],"usage":{"prompt_tokens":45,"completion_tokens":6,"total_tokens":51}}`)
		writeSSE(w, "", `[DONE]`)
	}))
	defer srv.Close()

	client := NewClient(srv.Client(), testSecretLookup(map[domain.SecretID]string{
		"sec_chat": "chat-key",
	}))
	ep := domain.ModelEndpoint{
		ID:             "ep_chat",
		OwnerID:        "owner_1",
		Dialect:        domain.DialectOpenAIChat,
		BaseURL:        srv.URL + "/v1",
		APIKeySecretID: "sec_chat",
		AllowPlainHTTP: true,
	}

	var (
		gotThinking *domain.ThinkingPart
		gotTool     *domain.ToolCallPart
		gotDone     StreamEvent
	)
	req1 := TurnRequest{
		SessionID: "sess_chat",
		ModelID:   "deepseek-r1",
		System:    []SystemBlock{{Text: "Helpful assistant"}},
		Messages:  []domain.Message{{Role: domain.MessageRoleUser, Parts: []domain.ContentPart{{Kind: domain.ContentText, Text: "Read note n1"}}}},
		Tools: []ToolSpec{
			{Name: "read_note", InputSchema: map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}}},
		},
	}
	if err := client.StreamTurn(context.Background(), ep, req1, func(ev StreamEvent) error {
		switch ev.Kind {
		case EventThinkingDone:
			gotThinking = ev.Thinking
		case EventToolCallDone:
			gotTool = ev.ToolCall
		case EventDone:
			gotDone = ev
		}
		return nil
	}); err != nil {
		t.Fatalf("chat turn 1 failed: %v", err)
	}
	if gotThinking == nil || gotThinking.Summary != "Thinking via chat..." {
		t.Fatalf("expected chat thinking summary, got %+v", gotThinking)
	}
	if gotTool == nil || gotTool.CallID != "call_chat_9" || gotTool.ArgumentsJSON != `{"id":"n1"}` {
		t.Fatalf("unexpected chat tool call: %+v", gotTool)
	}
	if gotDone.StopReason != StopToolUse || gotDone.Usage == nil || gotDone.Usage.InputTokens != 31 || gotDone.Usage.CacheReadTokens != 8 {
		t.Fatalf("unexpected chat done event: %+v", gotDone)
	}

	req2 := TurnRequest{
		SessionID: "sess_chat",
		ModelID:   "deepseek-r1",
		Messages: []domain.Message{
			req1.Messages[0],
			{
				Role: domain.MessageRoleAssistant,
				Parts: []domain.ContentPart{
					{
						Kind: domain.ContentThinking,
						Thinking: &domain.ThinkingPart{
							Summary:       "foreign thinking",
							SourceDialect: domain.DialectAnthropicMessages,
							UpstreamModel: "claude-sonnet-4-5",
							OpaqueToken:   []byte("foreign-sig"),
						},
					},
					{
						Kind: domain.ContentToolCall,
						ToolCall: &domain.ToolCallPart{
							CallID:        "call_chat_9",
							Name:          "read_note",
							ArgumentsJSON: `{"id":"n1"`,
						},
					},
				},
			},
			{
				Role: domain.MessageRoleTool,
				Parts: []domain.ContentPart{
					{
						Kind:       domain.ContentToolResult,
						ToolResult: &domain.ToolResultPart{CallID: "call_chat_9", Name: "read_note", Output: "hello"},
					},
				},
			},
		},
	}

	var finalText strings.Builder
	if err := client.StreamTurn(context.Background(), ep, req2, func(ev StreamEvent) error {
		if ev.Kind == EventTextDelta {
			finalText.WriteString(ev.TextDelta)
		}
		return nil
	}); err != nil {
		t.Fatalf("chat turn 2 failed: %v", err)
	}
	if finalText.String() != "Note n1 says hello." {
		t.Fatalf("unexpected chat turn 2 text: %q", finalText.String())
	}

	mu.Lock()
	defer mu.Unlock()
	rawTurn2, _ := json.Marshal(captured[1]["messages"])
	if strings.Contains(string(rawTurn2), "foreign-sig") {
		t.Fatalf("foreign opaque token leaked into chat messages: %s", string(rawTurn2))
	}
	if !strings.Contains(string(rawTurn2), `\"id\":\"n1\"`) {
		t.Fatalf("expected truncated tool call arguments to be repaired on wire: %s", string(rawTurn2))
	}
}

func TestNonLoopbackPlainHTTPGatewayPolicyAndHeaders(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Host != "llm-gateway:3425" {
			http.Error(w, "unexpected host: "+r.Host, http.StatusBadRequest)
			return
		}
		if r.Header.Get("Authorization") != "Bearer gw-secret" && r.Header.Get("X-Api-Key") != "gw-secret" {
			http.Error(w, "missing auth header", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/v1/responses":
			w.Header().Set("Content-Type", "text/event-stream")
			writeSSE(w, "response.output_text.delta", `{"type":"response.output_text.delta","sequence_number":1,"delta":"ok-resp"}`)
			writeSSE(w, "response.completed", `{"type":"response.completed","sequence_number":2,"response":{"id":"r1","object":"response","model":"gpt-5.2","status":"completed","output":[],"usage":{"input_tokens":5,"output_tokens":2,"total_tokens":7,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0},"output_tokens_details":{"reasoning_tokens":0}}}}`)
		case "/v1/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			writeSSE(w, "", `{"id":"c1","object":"chat.completion.chunk","created":1,"model":"gpt-5.2","choices":[{"index":0,"delta":{"content":"ok-chat"},"finish_reason":"stop"}]}`)
			writeSSE(w, "", `[DONE]`)
		case "/v1/messages":
			w.Header().Set("Content-Type", "text/event-stream")
			writeSSE(w, "message_start", `{"type":"message_start","message":{"id":"m1","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[],"usage":{"input_tokens":4,"output_tokens":1,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`)
			writeSSE(w, "content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
			writeSSE(w, "content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok-anth"}}`)
			writeSSE(w, "content_block_stop", `{"type":"content_block_stop","index":0}`)
			writeSSE(w, "message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`)
			writeSSE(w, "message_stop", `{"type":"message_stop"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	targetAddr := srv.Listener.Addr().String()
	dialer := &net.Dialer{}
	customHTTP := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				if addr == "llm-gateway:3425" {
					return dialer.DialContext(ctx, network, targetAddr)
				}
				return nil, fmt.Errorf("unexpected dial address %q", addr)
			},
		},
	}

	client := NewClient(customHTTP, testSecretLookup(map[domain.SecretID]string{
		"sec_gw":   "gw-secret",
		"sec_crlf": "bad\r\nInjected: true",
	}))

	turnReq := TurnRequest{
		SessionID: "sess_gw",
		ModelID:   "gw-model",
		Messages:  []domain.Message{{Role: domain.MessageRoleUser, Parts: []domain.ContentPart{{Kind: domain.ContentText, Text: "ping"}}}},
	}

	for _, dialect := range []domain.DialectKind{
		domain.DialectOpenAIResponses,
		domain.DialectOpenAIChat,
		domain.DialectAnthropicMessages,
	} {
		epBlocked := domain.ModelEndpoint{
			OwnerID:        "owner_1",
			Dialect:        dialect,
			BaseURL:        "http://llm-gateway:3425/v1",
			APIKeySecretID: "sec_gw",
			AllowPlainHTTP: false,
		}
		err := client.StreamTurn(context.Background(), epBlocked, turnReq, nil)
		if !errors.Is(err, domain.ErrInvalidInput) {
			t.Fatalf("dialect %s with AllowPlainHTTP=false expected ErrInvalidInput, got %v", dialect, err)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("expected 0 server hits when AllowPlainHTTP=false, got %d", hits.Load())
	}

	for _, dialect := range []domain.DialectKind{
		domain.DialectOpenAIResponses,
		domain.DialectOpenAIChat,
		domain.DialectAnthropicMessages,
	} {
		epAllowed := domain.ModelEndpoint{
			OwnerID:        "owner_1",
			Dialect:        dialect,
			BaseURL:        "http://llm-gateway:3425/v1",
			APIKeySecretID: "sec_gw",
			AllowPlainHTTP: true,
		}
		var out strings.Builder
		if err := client.StreamTurn(context.Background(), epAllowed, turnReq, func(ev StreamEvent) error {
			if ev.Kind == EventTextDelta {
				out.WriteString(ev.TextDelta)
			}
			return nil
		}); err != nil {
			t.Fatalf("dialect %s over http://llm-gateway:3425/v1 with AllowPlainHTTP=true failed: %v", dialect, err)
		}
		if !strings.HasPrefix(out.String(), "ok-") {
			t.Fatalf("dialect %s unexpected output %q", dialect, out.String())
		}
	}

	crlfCases := []struct {
		name string
		ep   domain.ModelEndpoint
		sess domain.SessionID
	}{
		{
			name: "ftp scheme",
			ep:   domain.ModelEndpoint{Dialect: domain.DialectOpenAIChat, BaseURL: "ftp://llm-gateway:3425/v1", AllowPlainHTTP: true},
		},
		{
			name: "static header value newline",
			ep:   domain.ModelEndpoint{Dialect: domain.DialectOpenAIChat, BaseURL: "http://llm-gateway:3425/v1", AllowPlainHTTP: true, StaticHeaders: map[string]string{"X-Test": "a\nb"}},
		},
		{
			name: "session header name crlf",
			ep:   domain.ModelEndpoint{Dialect: domain.DialectOpenAIChat, BaseURL: "http://llm-gateway:3425/v1", AllowPlainHTTP: true, SessionHeaderName: "X-Bad\rName"},
			sess: "s1",
		},
		{
			name: "session id crlf",
			ep:   domain.ModelEndpoint{Dialect: domain.DialectOpenAIChat, BaseURL: "http://llm-gateway:3425/v1", AllowPlainHTTP: true, SessionHeaderName: "X-Session"},
			sess: "s1\nEvil: 1",
		},
		{
			name: "resolved secret crlf",
			ep:   domain.ModelEndpoint{Dialect: domain.DialectOpenAIChat, BaseURL: "http://llm-gateway:3425/v1", AllowPlainHTTP: true, APIKeySecretID: "sec_crlf"},
		},
	}
	for _, tc := range crlfCases {
		r := turnReq
		r.SessionID = tc.sess
		if err := client.StreamTurn(context.Background(), tc.ep, r, nil); !errors.Is(err, domain.ErrInvalidInput) {
			t.Fatalf("%s: expected ErrInvalidInput, got %v", tc.name, err)
		}
	}
}

func TestSanitizeMessagesForTargetAndRepairJSONObject(t *testing.T) {
	origToken := []byte("secret-opaque-token")
	origMsgs := []domain.Message{
		{
			Role: domain.MessageRoleAssistant,
			Parts: []domain.ContentPart{
				{
					Kind: domain.ContentThinking,
					Thinking: &domain.ThinkingPart{
						Summary:       "Step 1 reasoning",
						SourceDialect: domain.DialectAnthropicMessages,
						UpstreamModel: "claude-sonnet-4-5-20250929",
						OpaqueToken:   origToken,
					},
				},
				{
					Kind: domain.ContentToolCall,
					ToolCall: &domain.ToolCallPart{
						CallID:        "c1",
						Name:          "search",
						ArgumentsJSON: `{"query":"philo", "limit": 5,`,
					},
				},
			},
		},
	}

	sameTarget := SanitizeMessagesForTarget(origMsgs, domain.DialectAnthropicMessages, "claude-sonnet-4-5-20250929")
	if string(sameTarget[0].Parts[0].Thinking.OpaqueToken) != "secret-opaque-token" {
		t.Fatalf("expected same dialect + same model to retain OpaqueToken")
	}
	sameTarget[0].Parts[0].Thinking.OpaqueToken[0] = 'X'
	if origToken[0] != 's' {
		t.Fatalf("SanitizeMessagesForTarget aliased caller OpaqueToken slice")
	}

	crossModel := SanitizeMessagesForTarget(origMsgs, domain.DialectAnthropicMessages, "claude-opus-4-6")
	if crossModel[0].Parts[0].Thinking.OpaqueToken != nil {
		t.Fatalf("expected cross-model OpaqueToken to be stripped, got %q", crossModel[0].Parts[0].Thinking.OpaqueToken)
	}
	if crossModel[0].Parts[0].Thinking.Summary != "Step 1 reasoning" {
		t.Fatalf("expected Summary to be preserved on cross-model strip")
	}

	crossDialect := SanitizeMessagesForTarget(origMsgs, domain.DialectOpenAIResponses, "claude-sonnet-4-5-20250929")
	if crossDialect[0].Parts[0].Thinking.OpaqueToken != nil {
		t.Fatalf("expected cross-dialect OpaqueToken to be stripped")
	}
	if crossDialect[0].Parts[1].ToolCall.ArgumentsJSON != `{"query":"philo","limit":5}` {
		t.Fatalf("expected malformed tool ArgumentsJSON to be repaired, got %q", crossDialect[0].Parts[1].ToolCall.ArgumentsJSON)
	}
	if origMsgs[0].Parts[1].ToolCall.ArgumentsJSON != `{"query":"philo", "limit": 5,` {
		t.Fatalf("SanitizeMessagesForTarget mutated caller ToolCallPart")
	}

	repairCases := []struct {
		in   string
		want string
	}{
		{in: "", want: "{}"},
		{in: "   ", want: "{}"},
		{in: `{"ok":true}`, want: `{"ok":true}`},
		{in: `{"city":"Tok`, want: `{"city":"Tok"}`},
		{in: `{"city":"Tokyo","d`, want: `{"city":"Tokyo"}`},
		{in: `{"city":`, want: `{"city":null}`},
		{in: `{"flag":tru`, want: `{"flag":true}`},
		{in: `{"items":[1,2,`, want: `{"items":[1,2]}`},
		{in: "{\"text\":\"line1\nline2", want: `{"text":"line1\nline2"}`},
		{in: "```json\n{\"x\": 1,}\n```", want: `{"x":1}`},
		{in: `{"badUnicode":"\u00`, want: `{"badUnicode":""}`},
		{in: `[1, 2, 3]`, want: `{}`},
		{in: `plain garbage`, want: `{}`},
	}
	for _, tc := range repairCases {
		got := RepairJSONObject(tc.in)
		if !json.Valid([]byte(got)) || got[0] != '{' {
			t.Fatalf("RepairJSONObject(%q) produced invalid JSON object %q", tc.in, got)
		}
		if got != tc.want {
			t.Fatalf("RepairJSONObject(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCatalogDiscoveryCatwalkFallbackEmbeddingsRerankCountTokensAndRoleRouter(t *testing.T) {
	var catwalkModelID string
	for _, p := range embedded.GetAll() {
		for _, m := range p.Models {
			if m.ContextWindow > 0 && m.DefaultMaxTokens > 0 {
				catwalkModelID = m.ID
				break
			}
		}
		if catwalkModelID != "" {
			break
		}
	}
	if catwalkModelID == "" {
		t.Fatal("expected at least one model with capabilities in embedded catwalk catalog")
	}

	var failCountTokens atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			resp := map[string]any{
				"object": "list",
				"data": []map[string]any{
					{
						"id":                         "custom-omni-pro",
						"display_name":               "Custom Omni Pro",
						"owned_by":                   "acme",
						"context_window":             262144,
						"max_output_tokens":          32768,
						"supported_reasoning_levels": []string{"low", "medium", "high"},
						"modalities":                 []string{"text", "image"},
						"kind":                       "chat",
					},
					{
						"id":       catwalkModelID,
						"owned_by": "catalog-fallback",
					},
				},
			}
			_ = json.NewEncoder(w).Encode(resp)

		case "/v1/embeddings":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","model":"embed-v1","data":[{"object":"embedding","index":1,"embedding":[0,-5]},{"object":"embedding","index":0,"embedding":[3,4]}],"usage":{"prompt_tokens":6,"total_tokens":6}}`))

		case "/v1/rerank":
			var reqBody rerankWireRequest
			_ = json.NewDecoder(r.Body).Decode(&reqBody)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"results":[{"index":0,"relevance_score":0.15},{"index":2,"relevance_score":0.95},{"index":1,"relevance_score":0.62}]}`))

		case "/v1/messages/count_tokens":
			if failCountTokens.Load() {
				http.Error(w, "not implemented", http.StatusNotImplemented)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"input_tokens":321}`))

		case "/v1/chat/completions":
			w.Header().Set("Content-Type", "text/event-stream")
			writeSSE(w, "", `{"id":"sum_1","object":"chat.completion.chunk","created":1,"model":"fast-1","choices":[{"index":0,"delta":{"content":"Compacted summary."},"finish_reason":"stop"}]}`)
			writeSSE(w, "", `[DONE]`)

		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewClient(srv.Client(), testSecretLookup(map[domain.SecretID]string{
		"sec_all": "token-all",
	}))
	ep := domain.ModelEndpoint{
		ID:             "ep_all",
		OwnerID:        "owner_1",
		Dialect:        domain.DialectOpenAIChat,
		BaseURL:        srv.URL,
		APIKeySecretID: "sec_all",
		AllowPlainHTTP: true,
	}

	models, err := client.ListModels(context.Background(), ep)
	if err != nil {
		t.Fatalf("ListModels failed: %v", err)
	}
	if len(models) != 2 {
		t.Fatalf("expected 2 discovered models, got %d", len(models))
	}
	if models[0].ID != "custom-omni-pro" || models[0].Capabilities.ContextWindow != 262144 || !models[0].Capabilities.SupportsVision || len(models[0].Capabilities.ReasoningLevels) != 3 {
		t.Fatalf("unexpected extended model capabilities: %+v", models[0])
	}
	if models[1].ID != catwalkModelID || models[1].Capabilities.ContextWindow <= 0 || models[1].Capabilities.MaxOutputTokens <= 0 || !models[1].Capabilities.SupportsTools {
		t.Fatalf("expected catwalk offline fallback for %q, got %+v", catwalkModelID, models[1].Capabilities)
	}

	vecs, err := client.Embed(context.Background(), ep, "embed-v1", []string{"alpha", "beta"})
	if err != nil {
		t.Fatalf("Embed failed: %v", err)
	}
	if len(vecs) != 2 || len(vecs[0]) != 2 || len(vecs[1]) != 2 {
		t.Fatalf("unexpected embeddings shape: %+v", vecs)
	}
	if math.Abs(float64(vecs[0][0])-0.6) > 1e-5 || math.Abs(float64(vecs[0][1])-0.8) > 1e-5 {
		t.Fatalf("vec[0] not L2 normalized or not ordered by index: %+v", vecs[0])
	}
	if math.Abs(float64(vecs[1][0])) > 1e-5 || math.Abs(float64(vecs[1][1])+1.0) > 1e-5 {
		t.Fatalf("vec[1] not L2 normalized: %+v", vecs[1])
	}

	ranked, err := client.Rerank(context.Background(), ep, "rerank-v1", "best doc", []string{"d0", "d1", "d2"}, 2)
	if err != nil {
		t.Fatalf("Rerank failed: %v", err)
	}
	if len(ranked) != 2 || ranked[0] != 2 || ranked[1] != 1 {
		t.Fatalf("unexpected rerank top-2 indices: %+v", ranked)
	}

	anthEP := ep
	anthEP.Dialect = domain.DialectAnthropicMessages
	countReq := TurnRequest{
		ModelID:  catwalkModelID,
		System:   []SystemBlock{{Text: "System instructions"}},
		Messages: []domain.Message{{Role: domain.MessageRoleUser, Parts: []domain.ContentPart{{Kind: domain.ContentText, Text: "Hello token counter"}}}},
	}
	nExact, err := client.CountTokens(context.Background(), anthEP, countReq)
	if err != nil || nExact != 321 {
		t.Fatalf("expected Anthropic count_tokens=321, got %d (err=%v)", nExact, err)
	}
	failCountTokens.Store(true)
	nFallback, err := client.CountTokens(context.Background(), anthEP, countReq)
	if err != nil || nFallback <= 0 || nFallback == 321 {
		t.Fatalf("expected fallback EstimateTokens > 0, got %d (err=%v)", nFallback, err)
	}

	router := NewRoleRouter(client, func(_ context.Context, ownerID domain.OwnerID, role domain.ModelRole) (domain.ModelEndpoint, string, error) {
		if ownerID != "owner_1" {
			return domain.ModelEndpoint{}, "", domain.ErrForbidden
		}
		switch role {
		case domain.RoleBrainFast:
			return domain.ModelEndpoint{}, "", domain.ErrNotFound
		case domain.RoleBrainPrimary:
			return ep, "fast-1", nil
		case domain.RoleMemoryEmbed:
			return ep, "embed-v1", nil
		case domain.RoleMemoryRerank:
			return ep, "rerank-v1", nil
		default:
			return domain.ModelEndpoint{}, "", domain.ErrNotFound
		}
	})

	sumText, err := router.Summarize(context.Background(), "owner_1", "Summarize concisely", "Long transcript...")
	if err != nil || sumText != "Compacted summary." {
		t.Fatalf("RoleRouter.Summarize = %q, err=%v", sumText, err)
	}
	rVecs, err := router.Embed(context.Background(), "owner_1", []string{"one", "two"})
	if err != nil || len(rVecs) != 2 {
		t.Fatalf("RoleRouter.Embed err=%v len=%d", err, len(rVecs))
	}
	rIdx, err := router.Rerank(context.Background(), "owner_1", "q", []string{"d0", "d1", "d2"}, 2)
	if err != nil || len(rIdx) != 2 || rIdx[0] != 2 {
		t.Fatalf("RoleRouter.Rerank = %+v, err=%v", rIdx, err)
	}
}

func TestZeroGatewayBrandLeakage(t *testing.T) {
	forbidden := strings.ToLower("mag" + "pie")
	roots := []string{
		filepath.Clean("../../"),
		filepath.Clean("../../../desktop"),
	}
	skipDirs := map[string]bool{
		".git":         true,
		"node_modules": true,
		"target":       true,
		"dist":         true,
	}

	scannedFiles := 0
	for _, root := range roots {
		info, err := os.Stat(root)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			t.Fatalf("stat %s: %v", root, err)
		}
		if !info.IsDir() {
			continue
		}
		err = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			nameLower := strings.ToLower(d.Name())
			if strings.Contains(nameLower, forbidden) {
				t.Errorf("forbidden brand name found in path: %s", path)
			}
			if d.IsDir() {
				if skipDirs[d.Name()] {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			if !shouldScanBrandFile(d) {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
				return nil
			}
			scannedFiles++
			if strings.Contains(strings.ToLower(string(data)), forbidden) {
				t.Errorf("forbidden brand name found in file contents: %s", path)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
	if scannedFiles == 0 {
		t.Fatal("expected TestZeroGatewayBrandLeakage to scan files, scanned 0")
	}
}

func shouldScanBrandFile(d fs.DirEntry) bool {
	fi, err := d.Info()
	return err == nil && fi.Size() <= 4<<20
}

type staticSSERoundTripper struct {
	payload []byte
}

func (s *staticSSERoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	hdr := make(http.Header, 1)
	hdr.Set("Content-Type", "text/event-stream")
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Header:     hdr,
		Body:       io.NopCloser(bytes.NewReader(s.payload)),
		Request:    req,
	}, nil
}

func build500ChunkAnthropicSSE() []byte {
	var buf bytes.Buffer
	buf.WriteString("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_b\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-sonnet-4-5\",\"content\":[],\"usage\":{\"input_tokens\":25,\"output_tokens\":1,\"cache_read_input_tokens\":0,\"cache_creation_input_tokens\":0}}}\n\n")
	buf.WriteString("event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
	for i := range 500 {
		fmt.Fprintf(&buf, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"tok_%03d\"}}\n\n", i)
	}
	buf.WriteString("event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n")
	buf.WriteString("event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":500}}\n\n")
	buf.WriteString("event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	return buf.Bytes()
}

func build500ChunkOpenAIResponsesSSE() []byte {
	var buf bytes.Buffer
	buf.WriteString("event: response.created\ndata: {\"type\":\"response.created\",\"sequence_number\":0,\"response\":{\"id\":\"resp_b\",\"object\":\"response\",\"model\":\"gpt-5.2\",\"status\":\"in_progress\",\"output\":[]}}\n\n")
	for i := range 500 {
		fmt.Fprintf(&buf, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"sequence_number\":%d,\"output_index\":0,\"content_index\":0,\"delta\":\"tok_%03d\"}\n\n", i+1, i)
	}
	buf.WriteString("event: response.completed\ndata: {\"type\":\"response.completed\",\"sequence_number\":501,\"response\":{\"id\":\"resp_b\",\"object\":\"response\",\"model\":\"gpt-5.2\",\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":25,\"output_tokens\":500,\"total_tokens\":525,\"input_tokens_details\":{\"cached_tokens\":0,\"cache_write_tokens\":0},\"output_tokens_details\":{\"reasoning_tokens\":0}}}}\n\n")
	return buf.Bytes()
}

func build500ChunkOpenAIChatSSE() []byte {
	var buf bytes.Buffer
	for i := range 500 {
		fmt.Fprintf(&buf, "data: {\"id\":\"chatcmpl_b\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"gpt-5.2\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"tok_%03d\"},\"finish_reason\":null}]}\n\n", i)
	}
	buf.WriteString("data: {\"id\":\"chatcmpl_b\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"gpt-5.2\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":25,\"completion_tokens\":500,\"total_tokens\":525}}\n\n")
	buf.WriteString("data: [DONE]\n\n")
	return buf.Bytes()
}

func BenchmarkWireDrivers(b *testing.B) {
	const chunks = 500
	cases := []struct {
		name    string
		dialect domain.DialectKind
		payload []byte
	}{
		{
			name:    "anthropic-messages",
			dialect: domain.DialectAnthropicMessages,
			payload: build500ChunkAnthropicSSE(),
		},
		{
			name:    "openai-responses",
			dialect: domain.DialectOpenAIResponses,
			payload: build500ChunkOpenAIResponsesSSE(),
		},
		{
			name:    "openai-chat",
			dialect: domain.DialectOpenAIChat,
			payload: build500ChunkOpenAIChatSSE(),
		},
	}

	req := TurnRequest{
		SessionID: "sess_bench",
		ModelID:   "bench-model",
		System:    []SystemBlock{{Text: "Benchmark prompt"}},
		Messages: []domain.Message{
			{
				Role:  domain.MessageRoleUser,
				Parts: []domain.ContentPart{{Kind: domain.ContentText, Text: "Stream 500 chunks"}},
			},
		},
		MaxOutputTokens: 1024,
	}

	for _, bc := range cases {
		b.Run(bc.name, func(b *testing.B) {
			hc := &http.Client{Transport: &staticSSERoundTripper{payload: bc.payload}}
			client := NewClient(hc, testSecretLookup(map[domain.SecretID]string{"sec": "bench-key"}))
			ep := domain.ModelEndpoint{
				OwnerID:           "owner_bench",
				Dialect:           bc.dialect,
				BaseURL:           "https://llm.internal/v1",
				APIKeySecretID:    "sec",
				SessionHeaderName: "X-Session-ID",
			}

			b.ReportAllocs()
			b.ResetTimer()

			for range b.N {
				textChunks := 0
				textBytes := 0
				err := client.StreamTurn(context.Background(), ep, req, func(ev StreamEvent) error {
					if ev.Kind == EventTextDelta {
						textChunks++
						textBytes += len(ev.TextDelta)
					}
					return nil
				})
				if err != nil {
					b.Fatalf("StreamTurn error: %v", err)
				}
				if textChunks != chunks || textBytes != chunks*7 {
					b.Fatalf("got %d chunks (%d bytes), want %d chunks (%d bytes)", textChunks, textBytes, chunks, chunks*7)
				}
			}
		})
	}
}

func TestListModelsObjectReasoningLevels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"object": "list",
			"data": [
				{
					"id": "deepseek/deepseek-flash",
					"display_name": "DeepSeek-V4.1-Flash",
					"owned_by": "deepseek",
					"context_window": 1048576,
					"max_output_tokens": 393216,
					"modalities": {"input": ["text", "image"], "output": ["text"]},
					"reasoning_levels": ["none", "low", "high", "max"],
					"supported_reasoning_levels": [{"effort": "none"}, {"effort": "low"}, {"effort": "high"}, {"effort": "max"}],
					"tool_call": true
				},
				{
					"id": "obj-only-reasoning",
					"supported_reasoning_levels": [{"effort": "low"}, {"effort": "high"}],
					"tool_call": false
				}
			]
		}`))
	}))
	defer srv.Close()

	client := NewClient(srv.Client(), testSecretLookup(map[domain.SecretID]string{"sec": "gateway-key"}))
	ep := domain.ModelEndpoint{
		ID:             "local-gateway",
		OwnerID:        "owner_1",
		Dialect:        domain.DialectOpenAIResponses,
		BaseURL:        srv.URL + "/v1",
		APIKeySecretID: "sec",
		AllowPlainHTTP: true,
	}

	models, err := client.ListModels(context.Background(), ep)
	if err != nil {
		t.Fatalf("ListModels failed on object reasoning_levels payload: %v", err)
	}
	if len(models) != 2 {
		t.Fatalf("expected 2 models, got %d", len(models))
	}
	if models[0].ID != "deepseek/deepseek-flash" || !models[0].Capabilities.SupportsVision || !models[0].Capabilities.SupportsTools || len(models[0].Capabilities.ReasoningLevels) != 4 {
		t.Fatalf("unexpected first model: %+v", models[0])
	}
	if models[1].ID != "obj-only-reasoning" || models[1].Capabilities.SupportsTools || len(models[1].Capabilities.ReasoningLevels) != 2 || models[1].Capabilities.ReasoningLevels[0] != "low" {
		t.Fatalf("unexpected second model: %+v", models[1])
	}
}
