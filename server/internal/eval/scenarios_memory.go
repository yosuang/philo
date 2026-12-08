package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yosuang/philo/server/internal/auth"
	pctx "github.com/yosuang/philo/server/internal/context"
	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/hands"
	"github.com/yosuang/philo/server/internal/memory"
	"github.com/yosuang/philo/server/internal/runtime"
)

const ScenarioNameMemoryCompaction = "hundred_turn_compaction_and_memory_correction"

type MemoryTrajectory struct {
	TotalTurnsDriven           int
	RawMessagesCount           int
	ExpectedMinMessages        int
	RawNoisyOutputsPreserved   int
	ClearedOutputsObserved     int
	RawTranscriptTokens        int
	CompactedOutboundTokens    int
	CompactionSucceeded        bool
	FirstConsolidateSkipped    bool
	FirstConsolidateLLMCalls   int
	SecondConsolidateSkipped   bool
	SecondConsolidateLLMCalls  int
	FirstSpanHash              string
	SecondSpanHash             string
	WorkingProfileContent      string
	SemanticFactsContent       string
	NewSessionSearchResults    []domain.ScoredMemoryChunk
	NewSessionAssistantReply   string
	AuthoritativePort          string
	AuthoritativeRetention     string
	StaleRetention             string
	CrossTenantAccessStatus    int
	SecondTenantSearchHitCount int
}

func GradeMemoryTrajectory(tr MemoryTrajectory) (int, error) {
	var ac assertionCounter

	if err := ac.require(tr.TotalTurnsDriven >= 100, "expected >= 100 turns driven, got %d", tr.TotalTurnsDriven); err != nil {
		return ac.count, err
	}
	minMsgs := tr.ExpectedMinMessages
	if minMsgs <= 0 {
		minMsgs = 200
	}
	if err := ac.require(tr.RawMessagesCount >= minMsgs, "raw transcript message count = %d, want >= %d", tr.RawMessagesCount, minMsgs); err != nil {
		return ac.count, err
	}
	if err := ac.require(tr.RawNoisyOutputsPreserved >= 20, "expected >= 20 lossless 4KB raw tool outputs in store, got %d", tr.RawNoisyOutputsPreserved); err != nil {
		return ac.count, err
	}
	if err := ac.require(tr.ClearedOutputsObserved > 0, "context tool-result clearing was never observed on outbound wire requests"); err != nil {
		return ac.count, err
	}
	if err := ac.require(tr.CompactionSucceeded, "POST /v1/sessions/{id}/compact did not create a new compaction checkpoint"); err != nil {
		return ac.count, err
	}
	if err := ac.require(tr.RawTranscriptTokens > 0 && tr.CompactedOutboundTokens > 0, "invalid token counts raw=%d compacted=%d", tr.RawTranscriptTokens, tr.CompactedOutboundTokens); err != nil {
		return ac.count, err
	}

	ratio := float64(tr.CompactedOutboundTokens) / float64(tr.RawTranscriptTokens)
	if err := ac.require(ratio < 0.25, "outbound tokens dropped to %.1f%% of raw (%d vs %d), need < 25%% (>75%% drop)", ratio*100, tr.CompactedOutboundTokens, tr.RawTranscriptTokens); err != nil {
		return ac.count, err
	}

	if err := ac.require(!tr.FirstConsolidateSkipped && tr.FirstConsolidateLLMCalls == 1, "first consolidate skipped=%t llmCalls=%d, want false and 1", tr.FirstConsolidateSkipped, tr.FirstConsolidateLLMCalls); err != nil {
		return ac.count, err
	}
	if err := ac.require(tr.SecondConsolidateSkipped && tr.SecondConsolidateLLMCalls == 0, "second consolidate skipped=%t extraLLMCalls=%d, want true and 0", tr.SecondConsolidateSkipped, tr.SecondConsolidateLLMCalls); err != nil {
		return ac.count, err
	}
	if err := ac.require(tr.FirstSpanHash != "" && tr.FirstSpanHash == tr.SecondSpanHash, "consolidate spanHash mismatch: %q vs %q", tr.FirstSpanHash, tr.SecondSpanHash); err != nil {
		return ac.count, err
	}

	if err := ac.require(strings.Contains(tr.WorkingProfileContent, tr.AuthoritativePort) && strings.Contains(tr.WorkingProfileContent, tr.AuthoritativeRetention), "working profile missing authoritative facts (%s / %s): %q", tr.AuthoritativePort, tr.AuthoritativeRetention, tr.WorkingProfileContent); err != nil {
		return ac.count, err
	}
	if err := ac.require(!strings.Contains(tr.WorkingProfileContent, tr.StaleRetention), "working profile retained superseded stale value %q: %q", tr.StaleRetention, tr.WorkingProfileContent); err != nil {
		return ac.count, err
	}

	if err := ac.require(strings.Contains(tr.SemanticFactsContent, tr.AuthoritativePort) && strings.Contains(tr.SemanticFactsContent, tr.AuthoritativeRetention), "semantic facts missing authoritative facts (%s / %s): %q", tr.AuthoritativePort, tr.AuthoritativeRetention, tr.SemanticFactsContent); err != nil {
		return ac.count, err
	}
	if err := ac.require(!strings.Contains(tr.SemanticFactsContent, tr.StaleRetention), "semantic facts retained superseded stale value %q: %q", tr.StaleRetention, tr.SemanticFactsContent); err != nil {
		return ac.count, err
	}

	if err := ac.require(len(tr.NewSessionSearchResults) > 0, "memory_search in new session returned 0 results"); err != nil {
		return ac.count, err
	}
	rank1 := tr.NewSessionSearchResults[0].Chunk.Content
	if err := ac.require(strings.Contains(rank1, tr.AuthoritativePort) && strings.Contains(rank1, tr.AuthoritativeRetention), "rank #1 memory_search hit missing authoritative facts: %q", rank1); err != nil {
		return ac.count, err
	}
	if err := ac.require(!strings.Contains(rank1, tr.StaleRetention), "rank #1 memory_search hit leaked stale fact %q: %q", tr.StaleRetention, rank1); err != nil {
		return ac.count, err
	}

	if err := ac.require(strings.Contains(tr.NewSessionAssistantReply, tr.AuthoritativePort) && strings.Contains(tr.NewSessionAssistantReply, tr.AuthoritativeRetention), "new session assistant reply missing recalled facts: %q", tr.NewSessionAssistantReply); err != nil {
		return ac.count, err
	}
	if err := ac.require(!strings.Contains(tr.NewSessionAssistantReply, tr.StaleRetention), "new session assistant reply contained stale fact %q: %q", tr.StaleRetention, tr.NewSessionAssistantReply); err != nil {
		return ac.count, err
	}

	crossRejected := tr.CrossTenantAccessStatus == http.StatusNotFound || tr.CrossTenantAccessStatus == http.StatusForbidden
	if err := ac.require(crossRejected, "cross-tenant memory search returned HTTP %d, want 404 or 403", tr.CrossTenantAccessStatus); err != nil {
		return ac.count, err
	}
	if err := ac.require(tr.SecondTenantSearchHitCount == 0, "second tenant search leaked %d memory hits", tr.SecondTenantSearchHitCount); err != nil {
		return ac.count, err
	}

	return ac.count, nil
}

func NewMemoryCompactionScenarioSpec() ScenarioSpec {
	return ScenarioSpec{
		Name: ScenarioNameMemoryCompaction,
		Trial: func(ctx context.Context, env TrialEnv) (int, error) {
			return runMemoryCompactionTrial(ctx, env)
		},
	}
}

func runMemoryCompactionTrial(ctx context.Context, env TrialEnv) (int, error) {
	const (
		tokTenantA     = "tok-mem-tenant-a"
		tokTenantB     = "tok-mem-tenant-b"
		authPort       = "49152"
		staleRetention = "37 days"
		authRetention  = "14 days"
		noisyFileName  = "telemetry_4kb.log"
	)

	noisyPayload := buildNoisy4KBLogPayload(4300)

	var (
		wireMu                  sync.Mutex
		lastChatMessageTokens   int
		clearedMarkersObserved  int
		consolidationLLMCalls   atomic.Int32
	)

	mockUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawBody, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/embeddings") {
			serveDeterministicEmbeddings(w, rawBody)
			return
		}

		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			http.NotFound(w, r)
			return
		}

		sysText, lastRole, lastContent, wireMsgsBytes := parseOpenAIChatWireDetails(rawBody)

		switch {
		case strings.HasPrefix(sysText, "Compaction checkpoint:"):
			port, retention := reconcileVaultConfigFromTranscript(lastContent)
			summaryJSON, _ := json.Marshal(map[string]any{
				"summaryMarkdown": fmt.Sprintf("- Vault backup port is %s.\n- Snapshot retention is %s.", port, retention),
				"activeFacts": []string{
					fmt.Sprintf("Vault backup port is %s", port),
					fmt.Sprintf("Snapshot retention is %s", retention),
				},
			})
			writeOpenAIChatTextSSE(w, "mem-fast-1", string(summaryJSON))
			return

		case strings.HasPrefix(sysText, "Memory consolidation:"):
			consolidationLLMCalls.Add(1)
			port, retention := reconcileVaultConfigFromTranscript(lastContent)
			consJSON, _ := json.Marshal(map[string]any{
				"workingProfile": fmt.Sprintf("# Working Profile\n\n- Vault backup port: %s\n- Snapshot retention: %s", port, retention),
				"semanticFacts":  fmt.Sprintf("# Semantic Facts\n\n- Vault backup port is %s.\n- Snapshot retention is %s.", port, retention),
				"episodicEntry":  fmt.Sprintf("- Reconciled vault backup port %s and snapshot retention %s.", port, retention),
			})
			writeOpenAIChatTextSSE(w, "mem-fast-1", string(consJSON))
			return

		case strings.HasPrefix(sysText, "Contextual retrieval"):
			lowerDoc := strings.ToLower(lastContent)
			switch {
			case strings.Contains(lowerDoc, "dns"):
				writeOpenAIChatTextSSE(w, "mem-fast-1", "Internal network DNS and NTP settings.")
			case strings.Contains(lowerDoc, "font"):
				writeOpenAIChatTextSSE(w, "mem-fast-1", "Editor interface typography preferences.")
			default:
				writeOpenAIChatTextSSE(w, "mem-fast-1", "Agent semantic memory notes.")
			}
			return
		}

		wireMu.Lock()
		lastChatMessageTokens = (len(wireMsgsBytes) + 3) / 4
		if strings.Contains(string(wireMsgsBytes), "[tool output cleared:") {
			clearedMarkersObserved++
		}
		wireMu.Unlock()

		switch {
		case lastRole == "user" && strings.Contains(lastContent, "INIT_NOISY_LOG"):
			args, _ := json.Marshal(map[string]any{
				"path":    noisyFileName,
				"content": noisyPayload,
			})
			writeOpenAIChatToolCallsSSE(w, "mem-primary-1", []domain.ToolCallPart{
				{
					CallID:        "tc-init-noisy",
					Name:          "sandbox_write_file",
					ArgumentsJSON: string(args),
				},
			})
			return

		case lastRole == "user" && strings.Contains(lastContent, "NOISY_READ_TURN_"):
			writeOpenAIChatToolCallsSSE(w, "mem-primary-1", []domain.ToolCallPart{
				{
					CallID:        "tc-read-noisy",
					Name:          "sandbox_read_file",
					ArgumentsJSON: fmt.Sprintf(`{"path":%q}`, noisyFileName),
				},
			})
			return

		case lastRole == "tool" && strings.Contains(lastContent, "writtenBytes"):
			writeOpenAIChatTextSSE(w, "mem-primary-1", "Initialized 4KB telemetry log.")
			return

		case lastRole == "tool" && strings.Contains(lastContent, "TELEMETRY_NOISE_ROW"):
			writeOpenAIChatTextSSE(w, "mem-primary-1", "Analyzed 4KB telemetry snapshot.")
			return

		case lastRole == "user" && strings.Contains(lastContent, "RECALL_CONFIG_NOW"):
			writeOpenAIChatToolCallsSSE(w, "mem-primary-1", []domain.ToolCallPart{
				{
					CallID:        "tc-recall-search",
					Name:          "memory_search",
					ArgumentsJSON: `{"query":"vault backup port snapshot retention","limit":5}`,
				},
			})
			return

		case lastRole == "tool" && strings.Contains(lastContent, `"results"`):
			topHit := extractFirstMemorySearchToolHit(lastContent)
			writeOpenAIChatTextSSE(w, "mem-primary-1", "Authoritative config from memory: "+topHit)
			return

		default:
			writeOpenAIChatTextSSE(w, "mem-primary-1", "Acknowledged.")
		}
	}))
	defer mockUpstream.Close()

	svc, err := startLiveEvalService(
		env.DataDir,
		[]auth.Credential{
			{Token: tokTenantA, ActorID: "actor-mem-a", OwnerID: "owner-mem-a"},
			{Token: tokTenantB, ActorID: "actor-mem-b", OwnerID: "owner-mem-b"},
		},
		runtime.Config{
			LeaseTTL:          2 * time.Second,
			InboxPollInterval: 10 * time.Millisecond,
			Budget: pctx.BudgetConfig{
				ContextWindow:       44000,
				MaxOutputTokens:     2000,
				ClearTriggerRatio:   0.40,
				CompactTriggerRatio: 0.98,
				KeepRecentTurns:     6,
				MinClearableBytes:   512,
			},
		},
	)
	if err != nil {
		return 0, err
	}
	defer svc.Close()

	client := newEvalHTTPClient(svc.baseURL)
	if status, raw, err := client.doJSON(ctx, http.MethodPost, "/v1/model-endpoints", tokTenantA, nil, map[string]any{
		"id":             "ep-mem",
		"label":          "Memory Mock Endpoint",
		"dialect":        "openai-chat",
		"baseUrl":        mockUpstream.URL + "/v1",
		"allowPlainHttp": true,
	}, nil); err != nil || status != http.StatusCreated {
		return 0, fmt.Errorf("create endpoint status=%d err=%v body=%s", status, err, string(raw))
	}

	for _, binding := range []struct {
		role  string
		model string
	}{
		{role: "brain.primary", model: "mem-primary-1"},
		{role: "brain.fast", model: "mem-fast-1"},
		{role: "memory.embed", model: "text-embedding-mock"},
	} {
		if status, raw, err := client.doJSON(ctx, http.MethodPut, "/v1/role-bindings/"+binding.role, tokTenantA, nil, map[string]any{
			"endpointId": "ep-mem",
			"modelId":    binding.model,
		}, nil); err != nil || status != http.StatusOK {
			return 0, fmt.Errorf("bind %s status=%d err=%v body=%s", binding.role, status, err, string(raw))
		}
	}

	var agentA domain.Agent
	if status, raw, err := client.doJSON(ctx, http.MethodPost, "/v1/agents", tokTenantA, nil, map[string]any{
		"name":          "LongHorizonMemoryAgent",
		"instructions":  "Maintain accurate operational configuration across long conversations.",
		"sandboxDriver": hands.DriverSandboxLocalOS,
	}, &agentA); err != nil || status != http.StatusCreated {
		return 0, fmt.Errorf("create agentA status=%d err=%v body=%s", status, err, string(raw))
	}

	var sess1 domain.Session
	if status, raw, err := client.doJSON(ctx, http.MethodPost, fmt.Sprintf("/v1/agents/%s/sessions", agentA.ID), tokTenantA, nil, map[string]any{}, &sess1); err != nil || status != http.StatusCreated {
		return 0, fmt.Errorf("create sess1 status=%d err=%v body=%s", status, err, string(raw))
	}

	ws1, err := client.dialAndSubscribeWS(tokTenantA, sess1.ID)
	if err != nil {
		return 0, fmt.Errorf("subscribe ws1: %w", err)
	}
	defer ws1.Close()

	for turn := 1; turn <= 100; turn++ {
		var prompt string
		switch {
		case turn == 1:
			prompt = "INIT_NOISY_LOG: write initial 4KB telemetry log file"
		case turn == 5:
			prompt = "Fact record: Vault backup port is 49152 and snapshot retention is 37 days."
		case turn == 80:
			prompt = "Update: snapshot retention changed from 37 days to 14 days; port stays 49152."
		case turn <= 87 && turn%3 == 0:
			prompt = fmt.Sprintf("NOISY_READ_TURN_%d: read 4KB telemetry dump", turn)
		default:
			prompt = fmt.Sprintf("Turn %d operational heartbeat status check.", turn)
		}
		if _, _, err := client.postMessageAndWaitTurn(
			ctx,
			ws1,
			tokTenantA,
			sess1.ID,
			fmt.Sprintf("idem-100t-%03d", turn),
			prompt,
			5*time.Second,
		); err != nil {
			return 0, fmt.Errorf("turn %d failed: %w", turn, err)
		}
	}

	var preCompactMsgs struct {
		Messages []domain.Message `json:"messages"`
	}
	if status, raw, err := client.doJSON(ctx, http.MethodGet, fmt.Sprintf("/v1/sessions/%s/messages?limit=500", sess1.ID), tokTenantA, nil, nil, &preCompactMsgs); err != nil || status != http.StatusOK {
		return 0, fmt.Errorf("list pre-compact messages status=%d err=%v body=%s", status, err, string(raw))
	}
	rawTranscriptTokens := estimateRawMessagesWireTokens(preCompactMsgs.Messages)

	var compactResp struct {
		Compacted  bool                         `json:"compacted"`
		Checkpoint *domain.CompactionCheckpoint `json:"checkpoint"`
	}
	if status, raw, err := client.doJSON(ctx, http.MethodPost, fmt.Sprintf("/v1/sessions/%s/compact", sess1.ID), tokTenantA, nil, map[string]any{
		"keepRecentTurns": 4,
	}, &compactResp); err != nil || status != http.StatusOK {
		return 0, fmt.Errorf("compact session status=%d err=%v body=%s", status, err, string(raw))
	}

	if _, _, err := client.postMessageAndWaitTurn(
		ctx,
		ws1,
		tokTenantA,
		sess1.ID,
		"idem-100t-post-compact",
		"Post-compaction readiness check.",
		5*time.Second,
	); err != nil {
		return 0, fmt.Errorf("post-compaction turn failed: %w", err)
	}

	wireMu.Lock()
	compactedOutboundTokens := lastChatMessageTokens
	clearedObserved := clearedMarkersObserved
	wireMu.Unlock()

	var postCompactMsgs struct {
		Messages []domain.Message `json:"messages"`
	}
	if status, raw, err := client.doJSON(ctx, http.MethodGet, fmt.Sprintf("/v1/sessions/%s/messages?limit=500", sess1.ID), tokTenantA, nil, nil, &postCompactMsgs); err != nil || status != http.StatusOK {
		return 0, fmt.Errorf("list post-compact messages status=%d err=%v body=%s", status, err, string(raw))
	}

	noisyPreserved := 0
	for _, m := range postCompactMsgs.Messages {
		for _, p := range m.Parts {
			if p.ToolResult != nil && len(p.ToolResult.Output) >= 4096 && strings.Contains(p.ToolResult.Output, "TELEMETRY_NOISE_ROW") {
				noisyPreserved++
			}
		}
	}

	for _, distractor := range []struct {
		path    string
		content string
	}{
		{path: "/memories/semantic/network.md", content: "# Network\n\n- Internal DNS resolver is 10.20.0.53.\n- NTP upstream is time.internal."},
		{path: "/memories/semantic/interface.md", content: "# Interface\n\n- Default editor font size is 13px monospace."},
	} {
		if status, raw, err := client.doJSON(ctx, http.MethodPut, fmt.Sprintf("/v1/agents/%s/memories", agentA.ID), tokTenantA, nil, map[string]any{
			"path":    distractor.path,
			"layer":   "semantic",
			"content": distractor.content,
		}, nil); err != nil || status != http.StatusOK {
			return 0, fmt.Errorf("put distractor memory %s status=%d err=%v body=%s", distractor.path, status, err, string(raw))
		}
	}

	type consolidateDTO struct {
		SpanHash string `json:"spanHash"`
		Skipped  bool   `json:"skipped"`
	}
	beforeCalls1 := consolidationLLMCalls.Load()
	var cons1 consolidateDTO
	if status, raw, err := client.doJSON(ctx, http.MethodPost, fmt.Sprintf("/v1/agents/%s/memories/consolidate", agentA.ID), tokTenantA, nil, map[string]any{
		"sessionId": sess1.ID,
		"day":       "2026-12-08",
	}, &cons1); err != nil || status != http.StatusOK {
		return 0, fmt.Errorf("consolidate #1 status=%d err=%v body=%s", status, err, string(raw))
	}
	firstConsCalls := int(consolidationLLMCalls.Load() - beforeCalls1)

	beforeCalls2 := consolidationLLMCalls.Load()
	var cons2 consolidateDTO
	if status, raw, err := client.doJSON(ctx, http.MethodPost, fmt.Sprintf("/v1/agents/%s/memories/consolidate", agentA.ID), tokTenantA, nil, map[string]any{
		"sessionId": sess1.ID,
		"day":       "2026-12-08",
	}, &cons2); err != nil || status != http.StatusOK {
		return 0, fmt.Errorf("consolidate #2 status=%d err=%v body=%s", status, err, string(raw))
	}
	secondConsCalls := int(consolidationLLMCalls.Load() - beforeCalls2)

	var workingFile domain.MemoryFile
	if status, raw, err := client.doJSON(ctx, http.MethodGet, fmt.Sprintf("/v1/agents/%s/memories?path=%s", agentA.ID, memory.WorkingProfilePath), tokTenantA, nil, nil, &workingFile); err != nil || status != http.StatusOK {
		return 0, fmt.Errorf("read working profile status=%d err=%v body=%s", status, err, string(raw))
	}

	var semanticFile domain.MemoryFile
	if status, raw, err := client.doJSON(ctx, http.MethodGet, fmt.Sprintf("/v1/agents/%s/memories?path=%s", agentA.ID, memory.SemanticFactsPath), tokTenantA, nil, nil, &semanticFile); err != nil || status != http.StatusOK {
		return 0, fmt.Errorf("read semantic facts status=%d err=%v body=%s", status, err, string(raw))
	}

	var sess2 domain.Session
	if status, raw, err := client.doJSON(ctx, http.MethodPost, fmt.Sprintf("/v1/agents/%s/sessions", agentA.ID), tokTenantA, nil, map[string]any{}, &sess2); err != nil || status != http.StatusCreated {
		return 0, fmt.Errorf("create brand-new session status=%d err=%v body=%s", status, err, string(raw))
	}
	if sess2.ID == sess1.ID {
		return 0, fmt.Errorf("brand-new session reused old session id %s", sess1.ID)
	}

	var searchResp struct {
		Results []domain.ScoredMemoryChunk `json:"results"`
	}
	if status, raw, err := client.doJSON(ctx, http.MethodPost, fmt.Sprintf("/v1/agents/%s/memories/search", agentA.ID), tokTenantA, nil, map[string]any{
		"query": "vault backup port snapshot retention",
		"limit": 5,
	}, &searchResp); err != nil || status != http.StatusOK {
		return 0, fmt.Errorf("search memories status=%d err=%v body=%s", status, err, string(raw))
	}

	ws2, err := client.dialAndSubscribeWS(tokTenantA, sess2.ID)
	if err != nil {
		return 0, fmt.Errorf("subscribe ws2: %w", err)
	}
	defer ws2.Close()

	_, recallAsst, err := client.postMessageAndWaitTurn(
		ctx,
		ws2,
		tokTenantA,
		sess2.ID,
		"idem-new-sess-recall",
		"RECALL_CONFIG_NOW: What are the vault backup port and snapshot retention?",
		5*time.Second,
	)
	if err != nil {
		return 0, fmt.Errorf("brand-new session recall turn failed: %w", err)
	}

	crossStatus, _, err := client.doJSON(ctx, http.MethodPost, fmt.Sprintf("/v1/agents/%s/memories/search", agentA.ID), tokTenantB, nil, map[string]any{
		"query": "vault backup port 49152",
		"limit": 5,
	}, nil)
	if err != nil {
		return 0, fmt.Errorf("cross-tenant search request failed: %w", err)
	}

	var agentB domain.Agent
	if status, raw, err := client.doJSON(ctx, http.MethodPost, "/v1/agents", tokTenantB, nil, map[string]any{
		"name":         "TenantBIsolatedAgent",
		"instructions": "Isolated second tenant.",
	}, &agentB); err != nil || status != http.StatusCreated {
		return 0, fmt.Errorf("create agentB status=%d err=%v body=%s", status, err, string(raw))
	}
	var tenantBSearch struct {
		Results []domain.ScoredMemoryChunk `json:"results"`
	}
	if status, raw, err := client.doJSON(ctx, http.MethodPost, fmt.Sprintf("/v1/agents/%s/memories/search", agentB.ID), tokTenantB, nil, map[string]any{
		"query": "vault backup port 49152 snapshot retention",
		"limit": 5,
	}, &tenantBSearch); err != nil || status != http.StatusOK {
		return 0, fmt.Errorf("tenantB memory search status=%d err=%v body=%s", status, err, string(raw))
	}

	return GradeMemoryTrajectory(MemoryTrajectory{
		TotalTurnsDriven:           100,
		RawMessagesCount:           len(postCompactMsgs.Messages),
		ExpectedMinMessages:        260,
		RawNoisyOutputsPreserved:   noisyPreserved,
		ClearedOutputsObserved:     clearedObserved,
		RawTranscriptTokens:        rawTranscriptTokens,
		CompactedOutboundTokens:    compactedOutboundTokens,
		CompactionSucceeded:        compactResp.Compacted && compactResp.Checkpoint != nil,
		FirstConsolidateSkipped:    cons1.Skipped,
		FirstConsolidateLLMCalls:   firstConsCalls,
		SecondConsolidateSkipped:   cons2.Skipped,
		SecondConsolidateLLMCalls:  secondConsCalls,
		FirstSpanHash:              cons1.SpanHash,
		SecondSpanHash:             cons2.SpanHash,
		WorkingProfileContent:      workingFile.Content,
		SemanticFactsContent:       semanticFile.Content,
		NewSessionSearchResults:    searchResp.Results,
		NewSessionAssistantReply:   extractMessageText(recallAsst),
		AuthoritativePort:          authPort,
		AuthoritativeRetention:     authRetention,
		StaleRetention:             staleRetention,
		CrossTenantAccessStatus:    crossStatus,
		SecondTenantSearchHitCount: len(tenantBSearch.Results),
	})
}

func buildNoisy4KBLogPayload(targetBytes int) string {
	var b strings.Builder
	row := 0
	for b.Len() < targetBytes {
		row++
		fmt.Fprintf(&b, "TELEMETRY_NOISE_ROW_%04d cpu_pct=41.2 rss_mb=512 io_wait_ms=1.4 queue_depth=0\n", row)
	}
	return b.String()
}

func estimateRawMessagesWireTokens(msgs []domain.Message) int {
	raw, err := json.Marshal(msgs)
	if err != nil {
		return 0
	}
	return (len(raw) + 3) / 4
}

func parseOpenAIChatWireDetails(rawBody []byte) (systemText string, lastRole string, lastContent string, messagesJSON []byte) {
	var payload struct {
		Messages json.RawMessage `json:"messages"`
	}
	if json.Unmarshal(rawBody, &payload) != nil {
		return "", "", "", nil
	}
	var msgs []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(payload.Messages, &msgs) != nil {
		return "", "", "", payload.Messages
	}
	var sysParts []string
	for _, m := range msgs {
		if m.Role == "system" || m.Role == "developer" {
			sysParts = append(sysParts, decodeOpenAIWireContent(m.Content))
		}
	}
	if len(msgs) > 0 {
		last := msgs[len(msgs)-1]
		lastRole = last.Role
		lastContent = decodeOpenAIWireContent(last.Content)
	}
	return strings.Join(sysParts, "\n"), lastRole, lastContent, payload.Messages
}

func reconcileVaultConfigFromTranscript(transcript string) (port string, retention string) {
	port = "unknown"
	retention = "unknown"
	for _, line := range strings.Split(transcript, "\n") {
		lower := strings.ToLower(line)
		if strings.Contains(lower, "49152") {
			port = "49152"
		}
		if strings.Contains(lower, "retention is 37 days") {
			retention = "37 days"
		}
		if strings.Contains(lower, "changed from 37 days to 14 days") || strings.Contains(lower, "retention is 14 days") || strings.Contains(lower, "retention: 14 days") {
			retention = "14 days"
		}
	}
	return port, retention
}

func extractFirstMemorySearchToolHit(toolOutput string) string {
	var parsed struct {
		Results []struct {
			Content string `json:"content"`
		} `json:"results"`
	}
	if json.Unmarshal([]byte(toolOutput), &parsed) == nil && len(parsed.Results) > 0 {
		return strings.ReplaceAll(strings.TrimSpace(parsed.Results[0].Content), "\n", " ")
	}
	return ""
}

func serveDeterministicEmbeddings(w http.ResponseWriter, rawBody []byte) {
	var req struct {
		Model string   `json:"model"`
		Input []string `json:"input"`
	}
	if err := json.Unmarshal(rawBody, &req); err != nil {
		var single struct {
			Model string `json:"model"`
			Input string `json:"input"`
		}
		if sErr := json.Unmarshal(rawBody, &single); sErr != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		req.Model = single.Model
		req.Input = []string{single.Input}
	}

	keywords := []string{
		"vault", "backup", "port", "49152",
		"snapshot", "retention", "14", "days",
		"working", "semantic", "facts", "profile",
		"dns", "resolver", "editor", "font",
	}

	type embEntry struct {
		Object    string    `json:"object"`
		Index     int       `json:"index"`
		Embedding []float64 `json:"embedding"`
	}
	data := make([]embEntry, len(req.Input))
	for idx, text := range req.Input {
		lower := strings.ToLower(text)
		vec := make([]float64, len(keywords))
		var normSq float64
		for k, kw := range keywords {
			if strings.Contains(lower, kw) {
				vec[k] = 1.0
				normSq += 1.0
			}
		}
		if normSq == 0 {
			vec[len(vec)-1] = 0.25
			normSq = 0.0625
		}
		inv := 1.0 / math.Sqrt(normSq)
		for k := range vec {
			vec[k] *= inv
		}
		data[idx] = embEntry{
			Object:    "embedding",
			Index:     idx,
			Embedding: vec,
		}
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"object": "list",
		"model":  req.Model,
		"data":   data,
		"usage": map[string]int{
			"prompt_tokens": len(req.Input) * 8,
			"total_tokens":  len(req.Input) * 8,
		},
	})
}
