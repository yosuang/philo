package memory_test

import (
	stdctx "context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	pctx "github.com/yosuang/philo/server/internal/context"
	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/memory"
	"github.com/yosuang/philo/server/internal/store"
	"github.com/yosuang/philo/server/internal/store/sqlite"
	"github.com/yosuang/philo/server/internal/vault"
)

const testEmbedDim = 1536

type hashEmbedder struct {
	dim int
}

func (h hashEmbedder) Embed(_ stdctx.Context, _ domain.OwnerID, texts []string) ([][]float32, error) {
	dim := h.dim
	if dim <= 0 {
		dim = testEmbedDim
	}
	out := make([][]float32, len(texts))
	for i, text := range texts {
		vec := make([]float32, dim)
		tokens := store.ExtractQueryTokens(strings.ToLower(text))
		for idx, tok := range tokens {
			addHashedFeature(vec, tok, 1.0)
			if idx+1 < len(tokens) {
				addHashedFeature(vec, tok+"_"+tokens[idx+1], 1.25)
			}
		}
		if len(tokens) == 0 {
			vec[0] = 1.0
		}
		out[i] = memory.NormalizeL2(vec)
	}
	return out, nil
}

func addHashedFeature(vec []float32, feature string, weight float32) {
	hasher := fnv.New64a()
	_, _ = hasher.Write([]byte(feature))
	sum := hasher.Sum64()
	slot := int(sum % uint64(len(vec)))
	sign := float32(1.0)
	if (sum>>63)&1 == 1 {
		sign = -1.0
	}
	vec[slot] += sign * weight
}

type keywordReranker struct {
	calls        int
	lastDocCount int
	boostTerm    string
}

func (r *keywordReranker) Rerank(_ stdctx.Context, _ domain.OwnerID, _ string, docs []string, topN int) ([]int, error) {
	r.calls++
	r.lastDocCount = len(docs)
	type idxScore struct {
		idx   int
		score int
	}
	scored := make([]idxScore, len(docs))
	for i, d := range docs {
		s := 0
		if strings.Contains(strings.ToLower(d), strings.ToLower(r.boostTerm)) {
			s += 100
		}
		scored[i] = idxScore{idx: i, score: s}
	}
	slices.SortStableFunc(scored, func(a, b idxScore) int {
		return b.score - a.score
	})
	if topN > len(scored) {
		topN = len(scored)
	}
	order := make([]int, topN)
	for i := 0; i < topN; i++ {
		order[i] = scored[i].idx
	}
	return order, nil
}

type reconcilingSummarizer struct {
	consolidateCalls int
	compactCalls     int
	docContextCalls  int
}

var (
	portPattern           = regexp.MustCompile(`port is (\d+)`)
	initialRetentionRegex = regexp.MustCompile(`retention is (\d+ days)`)
	changedRetentionRegex = regexp.MustCompile(`retention changed from \d+ days to (\d+ days)`)
)

func (s *reconcilingSummarizer) Summarize(_ stdctx.Context, _ domain.OwnerID, systemPrompt, input string) (string, error) {
	switch {
	case strings.HasPrefix(systemPrompt, "Contextual retrieval document summary:"):
		s.docContextCalls++
		return "HomeLab operational reference document.", nil

	case strings.HasPrefix(systemPrompt, "Compaction checkpoint:"):
		s.compactCalls++
		port, retention := extractReconciledNASFacts(input)
		var facts []string
		var md strings.Builder
		md.WriteString("## Compacted Session Checkpoint\n")
		if port != "" {
			fact := fmt.Sprintf("HomeLab NAS backup key rotation port is %s", port)
			facts = append(facts, fact)
			md.WriteString("- " + fact + ".\n")
		}
		if retention != "" {
			fact := fmt.Sprintf("HomeLab NAS backup retention is %s", retention)
			facts = append(facts, fact)
			md.WriteString("- " + fact + ".\n")
		}
		payload := map[string]any{
			"summaryMarkdown": md.String(),
			"activeFacts":     facts,
		}
		raw, err := json.Marshal(payload)
		return string(raw), err

	case strings.HasPrefix(systemPrompt, "Memory consolidation:"):
		s.consolidateCalls++
		port, retention := extractReconciledNASFacts(input)
		working := fmt.Sprintf("# Working Profile\n\n- Active Infrastructure: HomeLab NAS\n- Backup Key Rotation Port: %s\n- Backup Retention Policy: %s\n", port, retention)
		semantic := fmt.Sprintf("# HomeLab Authoritative Facts\n\n## NAS Backup Policy\nHomeLab NAS backup key rotation port is %s and retention is %s.\n", port, retention)
		episodic := fmt.Sprintf("- Reconciled HomeLab NAS backup configuration (port %s, retention %s).", port, retention)
		payload := map[string]string{
			"workingProfile": working,
			"semanticFacts":  semantic,
			"episodicEntry":  episodic,
		}
		raw, err := json.Marshal(payload)
		return string(raw), err

	default:
		return "Summary generated.", nil
	}
}

func extractReconciledNASFacts(input string) (port string, retention string) {
	for _, line := range strings.Split(input, "\n") {
		if m := portPattern.FindStringSubmatch(line); len(m) == 2 {
			port = m[1]
		}
		if m := regexp.MustCompile(`Backup Key Rotation Port: (\d+)`).FindStringSubmatch(line); len(m) == 2 && port == "" {
			port = m[1]
		}
		if m := initialRetentionRegex.FindStringSubmatch(line); len(m) == 2 {
			retention = m[1]
		}
		if m := changedRetentionRegex.FindStringSubmatch(line); len(m) == 2 {
			retention = m[1]
		}
	}
	return port, retention
}

func TestMemoryTreeChunkingSkillCatalogAndRerank(t *testing.T) {
	ctx := stdctx.Background()
	st := openMemoryTestSQLite(t)
	defer st.Close()

	owner := domain.OwnerID("owner-tree")
	agent, err := st.CreateAgent(ctx, domain.Agent{
		OwnerID:      owner,
		Name:         "TreeAgent",
		Instructions: "Test agent.",
	})
	if err != nil {
		t.Fatalf("CreateAgent: %v", err)
	}

	sum := &reconcilingSummarizer{}
	reranker := &keywordReranker{boostTerm: "zfs-replication-canary"}
	eng := memory.NewEngine(st, hashEmbedder{dim: 128}, reranker, sum)

	if _, err := eng.WriteFile(ctx, owner, agent.ID, domain.MemoryWorking, "/memories/../etc/passwd", "bad"); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on traversal path, got %v", err)
	}
	if _, err := eng.WriteFile(ctx, owner, agent.ID, domain.MemoryEpisodic, memory.WorkingProfilePath, "mismatch"); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on cross-layer path mismatch, got %v", err)
	}

	var largeDoc strings.Builder
	largeDoc.WriteString("# Network Topology\n\n")
	largeDoc.WriteString(strings.Repeat("VLAN 40 carries storage heartbeat frames across redundant switches. ", 14))
	largeDoc.WriteString("\n\n## Disaster Recovery\n\n")
	largeDoc.WriteString(strings.Repeat("Offsite snapshots verify zfs-replication-canary checksums hourly before pruning. ", 12))

	mf, err := eng.WriteFile(ctx, owner, agent.ID, domain.MemorySemantic, "/memories/semantic/network.md", largeDoc.String())
	if err != nil {
		t.Fatalf("WriteFile semantic: %v", err)
	}
	if mf.Version != 1 {
		t.Fatalf("got version %d, want 1", mf.Version)
	}
	if sum.docContextCalls != 1 {
		t.Fatalf("expected 1 contextual document summary call, got %d", sum.docContextCalls)
	}

	for i := 0; i < 6; i++ {
		_, err := eng.WriteFile(
			ctx,
			owner,
			agent.ID,
			domain.MemorySemantic,
			fmt.Sprintf("/memories/semantic/distractor-%d.md", i),
			fmt.Sprintf("# Storage Note %d\n\nOffsite snapshots run hourly maintenance checks on node %d.", i, i),
		)
		if err != nil {
			t.Fatalf("WriteFile distractor %d: %v", i, err)
		}
	}

	skillPath, err := memory.ProceduralSkillPath("rotate-keys")
	if err != nil {
		t.Fatalf("ProceduralSkillPath: %v", err)
	}
	skillContent := "---\nname: rotate-keys\ndescription: Rotate NAS encryption keys safely\n---\n\n# Detailed Procedure\n1. Lock vault.\n2. Issue key.\n"
	if _, err := eng.WriteFile(ctx, owner, agent.ID, domain.MemoryProcedural, skillPath, skillContent); err != nil {
		t.Fatalf("WriteFile procedural skill: %v", err)
	}

	skills, err := eng.LoadSkillCatalog(ctx, owner, agent.ID)
	if err != nil {
		t.Fatalf("LoadSkillCatalog: %v", err)
	}
	if len(skills) != 1 || skills[0].Name != "rotate-keys" || skills[0].Path != "/memories/procedural/rotate-keys/SKILL.md" {
		t.Fatalf("unexpected skill catalog: %+v", skills)
	}

	hits, err := eng.Search(ctx, owner, agent.ID, "offsite snapshots hourly checks", 2)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(hits) != 2 {
		t.Fatalf("got %d hits, want 2", len(hits))
	}
	if reranker.calls != 1 || reranker.lastDocCount < 7 {
		t.Fatalf("expected reranker to inspect candidate pool >= 7, got calls=%d docs=%d", reranker.calls, reranker.lastDocCount)
	}
	if !strings.Contains(hits[0].Chunk.Content, "zfs-replication-canary") {
		t.Fatalf("expected reranker-boosted chunk at rank #1, got %q", hits[0].Chunk.Content)
	}
	if !strings.Contains(hits[0].Chunk.ContextPrefix, "[file: /memories/semantic/network.md | layer: semantic | section: Disaster Recovery]") {
		t.Fatalf("unexpected ContextPrefix: %q", hits[0].Chunk.ContextPrefix)
	}
	if !strings.Contains(hits[0].Chunk.ContextPrefix, "HomeLab operational reference document.") {
		t.Fatalf("expected summarizer doc context in ContextPrefix: %q", hits[0].Chunk.ContextPrefix)
	}
	embNorm := store.VectorNorm(hits[0].Chunk.Embedding)
	if math.Abs(embNorm-1.0) > 1e-4 {
		t.Fatalf("expected L2-normalized chunk embedding, got norm=%f", embNorm)
	}

	if err := eng.DeleteFile(ctx, owner, agent.ID, "/memories/semantic/network.md"); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	if _, err := eng.ReadFile(ctx, owner, agent.ID, "/memories/semantic/network.md"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after DeleteFile, got %v", err)
	}
}

func TestEndToEnd120TurnContextCompactionAndMemoryConsolidation(t *testing.T) {
	ctx := stdctx.Background()
	st := openMemoryTestSQLite(t)
	defer st.Close()

	ownerA := domain.OwnerID("tenant-a")
	agentA, err := st.CreateAgent(ctx, domain.Agent{
		OwnerID:      ownerA,
		Name:         "Philo-A",
		Instructions: "You are Philo for Tenant A.",
	})
	if err != nil {
		t.Fatalf("CreateAgent A: %v", err)
	}
	sessA, err := st.OpenDefaultSession(ctx, ownerA, agentA.ID)
	if err != nil {
		t.Fatalf("OpenDefaultSession A: %v", err)
	}

	ownerB := domain.OwnerID("tenant-b")
	agentB, err := st.CreateAgent(ctx, domain.Agent{
		OwnerID:      ownerB,
		Name:         "Philo-B",
		Instructions: "You are Philo for Tenant B.",
	})
	if err != nil {
		t.Fatalf("CreateAgent B: %v", err)
	}
	if _, err := st.OpenDefaultSession(ctx, ownerB, agentB.ID); err != nil {
		t.Fatalf("OpenDefaultSession B: %v", err)
	}

	summarizer := &reconcilingSummarizer{}
	embedder := hashEmbedder{dim: testEmbedDim}
	eng := memory.NewEngine(st, embedder, nil, summarizer)

	if _, err := eng.WriteFile(
		ctx,
		ownerA,
		agentA.ID,
		domain.MemoryProcedural,
		"/memories/procedural/nas-backup/SKILL.md",
		"---\nname: nas-backup\ndescription: Verify and rotate HomeLab NAS backup keys\n---\n\n# NAS Backup Runbook\nExecute key check against configured rotation port.\n",
	); err != nil {
		t.Fatalf("WriteFile skill: %v", err)
	}

	for idx := 0; idx < 15; idx++ {
		if _, err := eng.WriteFile(
			ctx,
			ownerA,
			agentA.ID,
			domain.MemorySemantic,
			fmt.Sprintf("/memories/semantic/general-ops-%02d.md", idx),
			fmt.Sprintf("# General Ops Note %d\n\nContainer registry garbage collection runs weekly on Sunday maintenance window %d.", idx, idx),
		); err != nil {
			t.Fatalf("WriteFile distractor %d: %v", idx, err)
		}
	}

	heavy8KB := strings.Repeat("telemetry-frame-0123456789abcdef", 256)
	exemptMemoryPayload := strings.Repeat("procedural-skill-excerpt-", 120)

	for turn := 1; turn <= 120; turn++ {
		userText := fmt.Sprintf("Turn %d cluster status inspection.", turn)
		switch turn {
		case 5:
			userText = "Remember this critical setting: HomeLab NAS backup key rotation port is 49152 and retention is 37 days."
		case 90:
			userText = "Policy update: HomeLab NAS backup retention changed from 37 days to 14 days."
		}

		if _, err := st.AcceptUserMessage(ctx, store.AcceptMessageParams{
			OwnerID:        ownerA,
			SessionID:      sessA.ID,
			IdempotencyKey: fmt.Sprintf("turn-idem-%d", turn),
			Parts:          []domain.ContentPart{{Kind: domain.ContentText, Text: userText}},
		}); err != nil {
			t.Fatalf("AcceptUserMessage turn %d: %v", turn, err)
		}

		toolName := "container_logs"
		toolOutput := heavy8KB
		if turn == 12 {
			toolName = "memory_read"
			toolOutput = exemptMemoryPayload
		}

		asst, err := st.CreateAssistantMessage(ctx, domain.Message{
			OwnerID:   ownerA,
			SessionID: sessA.ID,
		})
		if err != nil {
			t.Fatalf("CreateAssistantMessage turn %d: %v", turn, err)
		}
		if _, err := st.CompleteAssistantMessage(ctx, ownerA, sessA.ID, asst.ID, []domain.ContentPart{
			{
				Kind: domain.ContentToolCall,
				ToolCall: &domain.ToolCallPart{
					CallID:        fmt.Sprintf("tc-%d", turn),
					Name:          toolName,
					ArgumentsJSON: `{"target":"homelab"}`,
				},
			},
			{
				Kind: domain.ContentToolResult,
				ToolResult: &domain.ToolResultPart{
					CallID:   fmt.Sprintf("tc-%d", turn),
					Name:     toolName,
					Output:   toolOutput,
					ByteSize: len(toolOutput),
				},
			},
			{
				Kind: domain.ContentText,
				Text: fmt.Sprintf("Turn %d acknowledged.", turn),
			},
		}, "philo-test-model", nil); err != nil {
			t.Fatalf("CompleteAssistantMessage turn %d: %v", turn, err)
		}
	}

	allMessages, err := st.ListMessages(ctx, ownerA, sessA.ID, 0, 500)
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(allMessages) != 240 {
		t.Fatalf("got %d raw messages, want 240 (120 user + 120 assistant)", len(allMessages))
	}

	day := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)

	earlyRes, err := eng.Consolidate(ctx, ownerA, agentA.ID, allMessages[:80], day)
	if err != nil {
		t.Fatalf("early Consolidate: %v", err)
	}
	if earlyRes.Skipped {
		t.Fatalf("expected early Consolidate to execute, got Skipped=true")
	}
	earlyRepeat, err := eng.Consolidate(ctx, ownerA, agentA.ID, allMessages[:80], day)
	if err != nil {
		t.Fatalf("early repeat Consolidate: %v", err)
	}
	if !earlyRepeat.Skipped || summarizer.consolidateCalls != 1 {
		t.Fatalf("expected idempotent skip on duplicate early span (skipped=%t, calls=%d)", earlyRepeat.Skipped, summarizer.consolidateCalls)
	}

	fullRes, err := eng.Consolidate(ctx, ownerA, agentA.ID, allMessages, day)
	if err != nil {
		t.Fatalf("full Consolidate: %v", err)
	}
	if fullRes.Skipped {
		t.Fatalf("expected full Consolidate with new correction span to execute")
	}
	fullRepeat, err := eng.Consolidate(ctx, ownerA, agentA.ID, allMessages, day)
	if err != nil {
		t.Fatalf("full repeat Consolidate: %v", err)
	}
	if !fullRepeat.Skipped || summarizer.consolidateCalls != 2 {
		t.Fatalf("expected idempotent skip on duplicate full span (skipped=%t, calls=%d)", fullRepeat.Skipped, summarizer.consolidateCalls)
	}

	semanticAfter, err := eng.ReadFile(ctx, ownerA, agentA.ID, memory.SemanticFactsPath)
	if err != nil {
		t.Fatalf("ReadFile semantic facts: %v", err)
	}
	if !strings.Contains(semanticAfter.Content, "49152") || !strings.Contains(semanticAfter.Content, "14 days") {
		t.Fatalf("semantic facts missing port 49152 or corrected 14 days: %s", semanticAfter.Content)
	}
	if strings.Contains(semanticAfter.Content, "37 days") {
		t.Fatalf("stale 37 days fact was not overwritten in semantic facts: %s", semanticAfter.Content)
	}

	workingAfter, err := eng.ReadFile(ctx, ownerA, agentA.ID, memory.WorkingProfilePath)
	if err != nil {
		t.Fatalf("ReadFile working profile: %v", err)
	}
	if strings.Contains(workingAfter.Content, "37 days") || !strings.Contains(workingAfter.Content, "14 days") {
		t.Fatalf("working profile did not reconcile retention correction: %s", workingAfter.Content)
	}

	skillsCatalog, err := eng.LoadSkillCatalog(ctx, ownerA, agentA.ID)
	if err != nil {
		t.Fatalf("LoadSkillCatalog: %v", err)
	}

	cfg := pctx.DefaultBudgetConfig()
	clearedView := pctx.Assemble(agentA.Instructions, workingAfter.Content, skillsCatalog, nil, allMessages, cfg)
	if clearedView.ClearedToolResults == 0 {
		t.Fatalf("expected stale tool outputs to be cleared")
	}
	turn12Asst := clearedView.Messages[23]
	if turn12Asst.Parts[1].ToolResult.Output != exemptMemoryPayload {
		t.Fatalf("memory_read tool output at turn 12 must be exempt from mechanical clearing")
	}
	if strings.Contains(strings.Join(clearedView.SystemBlocks, "\n"), "Execute key check against configured rotation port") {
		t.Fatalf("progressive skill disclosure violated: full SKILL.md body leaked into SystemBlocks")
	}

	cp, err := pctx.Compact(ctx, st, summarizer, ownerA, sessA.ID, allMessages, nil, cfg.KeepRecentTurns)
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	compactedView := pctx.Assemble(agentA.Instructions, workingAfter.Content, skillsCatalog, cp, allMessages, cfg)
	dropRatio := 1.0 - float64(compactedView.EstimatedTokens)/float64(compactedView.RawEstimatedTokens)
	if dropRatio <= 0.75 {
		t.Fatalf("expected > 75%% outbound token reduction, got %.2f%% (Estimated=%d, Raw=%d)",
			dropRatio*100, compactedView.EstimatedTokens, compactedView.RawEstimatedTokens)
	}

	persistedAfter, err := st.ListMessages(ctx, ownerA, sessA.ID, 0, 500)
	if err != nil {
		t.Fatalf("ListMessages after Compact: %v", err)
	}
	if len(persistedAfter) != 240 {
		t.Fatalf("raw message history corrupted: got %d messages, want 240", len(persistedAfter))
	}

	if _, err := st.CreateSession(ctx, ownerA, agentA.ID); err != nil {
		t.Fatalf("CreateSession fresh: %v", err)
	}
	top3, err := eng.Search(ctx, ownerA, agentA.ID, "HomeLab NAS backup key rotation port and retention days", 3)
	if err != nil {
		t.Fatalf("Search fresh session: %v", err)
	}
	if len(top3) == 0 {
		t.Fatalf("expected Top-3 results for Tenant A, got 0")
	}
	rank1 := top3[0].Chunk.Content
	if !strings.Contains(rank1, "49152") || !strings.Contains(rank1, "14 days") {
		t.Fatalf("expected #1 hit to carry port 49152 and corrected 14 days, got:\n%s", rank1)
	}
	if strings.Contains(rank1, "37 days") {
		t.Fatalf("#1 hit still contained stale 37 days: %s", rank1)
	}

	tenantBHits, err := eng.Search(ctx, ownerB, agentB.ID, "HomeLab NAS backup key rotation port 49152 retention 14 days", 3)
	if err != nil {
		t.Fatalf("Search Tenant B: %v", err)
	}
	if len(tenantBHits) != 0 {
		t.Fatalf("tenant isolation violated: Tenant B received %d hits", len(tenantBHits))
	}
}

func TestConcurrentSearchAndWriteSafety(t *testing.T) {
	ctx := stdctx.Background()
	st := openMemoryTestSQLite(t)
	defer st.Close()

	owner := domain.OwnerID("concurrent-owner")
	agent, err := st.CreateAgent(ctx, domain.Agent{
		OwnerID:      owner,
		Name:         "ConcurrentAgent",
		Instructions: "Concurrency test.",
	})
	if err != nil {
		t.Fatalf("CreateAgent: %v", err)
	}

	eng := memory.NewEngine(st, hashEmbedder{dim: 256}, nil, nil)
	for i := 0; i < 8; i++ {
		if _, err := eng.WriteFile(
			ctx,
			owner,
			agent.ID,
			domain.MemorySemantic,
			fmt.Sprintf("/memories/semantic/seed-%d.md", i),
			fmt.Sprintf("# Seed %d\n\nHomeLab service mesh port %d active.", i, 40000+i),
		); err != nil {
			t.Fatalf("seed WriteFile %d: %v", i, err)
		}
	}

	if _, err := eng.Search(ctx, owner, agent.ID, "HomeLab service mesh port", 3); err != nil {
		t.Fatalf("initial Search: %v", err)
	}

	errCh := make(chan error, 16)
	for g := 0; g < 6; g++ {
		go func(worker int) {
			for iter := 0; iter < 15; iter++ {
				hits, err := eng.Search(ctx, owner, agent.ID, "HomeLab service mesh port", 3)
				if err != nil {
					errCh <- err
					return
				}
				if len(hits) == 0 {
					errCh <- fmt.Errorf("worker %d saw 0 hits", worker)
					return
				}
				hits[0].Chunk.Embedding[0] = 999.0
			}
			errCh <- nil
		}(g)
	}
	for w := 0; w < 2; w++ {
		go func(writer int) {
			for iter := 0; iter < 6; iter++ {
				_, err := eng.WriteFile(
					ctx,
					owner,
					agent.ID,
					domain.MemorySemantic,
					fmt.Sprintf("/memories/semantic/live-%d.md", writer),
					fmt.Sprintf("# Live %d\n\nHomeLab service mesh port %d updated at iteration %d.", writer, 50000+writer, iter),
				)
				if err != nil {
					errCh <- err
					return
				}
			}
			errCh <- nil
		}(w)
	}

	for i := 0; i < 8; i++ {
		if err := <-errCh; err != nil {
			t.Fatalf("concurrent operation failed: %v", err)
		}
	}
}

func BenchmarkHybridRetrievalAndAssemble(b *testing.B) {
	ctx := stdctx.Background()
	st := openMemoryTestSQLite(b)
	defer st.Close()

	owner := domain.OwnerID("bench-owner")
	agent, err := st.CreateAgent(ctx, domain.Agent{
		OwnerID:      owner,
		Name:         "BenchPhilo",
		Instructions: "You are Philo benchmark agent.",
	})
	if err != nil {
		b.Fatalf("CreateAgent: %v", err)
	}

	embedder := hashEmbedder{dim: testEmbedDim}
	eng := memory.NewEngine(st, embedder, nil, nil)

	const (
		totalFiles    = 40
		chunksPerFile = 500
	)
	targetText := "HomeLab NAS backup key rotation port is 49152 and retention is 14 days."
	targetVecs, err := embedder.Embed(ctx, owner, []string{targetText})
	if err != nil {
		b.Fatalf("Embed target: %v", err)
	}
	targetVec := targetVecs[0]

	for fIdx := 0; fIdx < totalFiles; fIdx++ {
		filePath := fmt.Sprintf("/memories/semantic/corpus-%03d.md", fIdx)
		if _, err := st.PutMemoryFile(ctx, domain.MemoryFile{
			Path:    filePath,
			OwnerID: owner,
			AgentID: agent.ID,
			Layer:   domain.MemorySemantic,
			Content: fmt.Sprintf("# Corpus File %d\nSeeded benchmark file.", fIdx),
		}); err != nil {
			b.Fatalf("PutMemoryFile %d: %v", fIdx, err)
		}

		chunks := make([]domain.MemoryChunk, chunksPerFile)
		for cIdx := 0; cIdx < chunksPerFile; cIdx++ {
			globalIdx := fIdx*chunksPerFile + cIdx
			prefix := fmt.Sprintf("[file: %s | layer: semantic | section: Section %d]", filePath, cIdx/10)
			content := fmt.Sprintf("Subsystem telemetry record %d tracks node latency, disk IOPS, and scheduled scrub window %d.", globalIdx, globalIdx%97)
			emb := deterministicUnitVector(uint64(globalIdx+1), testEmbedDim)
			if globalIdx == 14321 {
				content = targetText
				emb = targetVec
			}
			chunks[cIdx] = domain.MemoryChunk{
				ID:            domain.MemoryChunkID(fmt.Sprintf("chk-%05d", globalIdx)),
				OwnerID:       owner,
				AgentID:       agent.ID,
				FilePath:      filePath,
				Layer:         domain.MemorySemantic,
				ChunkIndex:    cIdx,
				ContextPrefix: prefix,
				Content:       content,
				Embedding:     emb,
			}
		}
		if err := st.ReplaceMemoryChunksForFile(ctx, owner, agent.ID, filePath, domain.MemorySemantic, chunks); err != nil {
			b.Fatalf("ReplaceMemoryChunksForFile %d: %v", fIdx, err)
		}
	}

	heavy := strings.Repeat("container-inspection-log-entry-", 260)
	history := make([]domain.Message, 0, 240)
	var seq int64
	for turn := 1; turn <= 120; turn++ {
		seq++
		history = append(history, domain.Message{
			ID:     domain.MessageID(fmt.Sprintf("u-%d", turn)),
			Seq:    seq,
			Role:   domain.MessageRoleUser,
			Status: domain.MessageStatusComplete,
			Parts:  []domain.ContentPart{{Kind: domain.ContentText, Text: fmt.Sprintf("Turn %d inspect homelab status", turn)}},
		})
		seq++
		history = append(history, domain.Message{
			ID:     domain.MessageID(fmt.Sprintf("t-%d", turn)),
			Seq:    seq,
			Role:   domain.MessageRoleTool,
			Status: domain.MessageStatusComplete,
			Parts: []domain.ContentPart{
				{
					Kind: domain.ContentToolResult,
					ToolResult: &domain.ToolResultPart{
						CallID:   fmt.Sprintf("c-%d", turn),
						Name:     "shell_exec",
						Output:   heavy,
						ByteSize: len(heavy),
					},
				},
			},
		})
	}
	skills := []pctx.SkillMeta{
		{Name: "nas-backup", Description: "Rotate NAS keys", Path: "/memories/procedural/nas-backup/SKILL.md"},
	}
	cfg := pctx.DefaultBudgetConfig()

	b.Run("Search20kChunks1536Dim", func(b *testing.B) {
		warmHits, err := eng.Search(ctx, owner, agent.ID, "HomeLab NAS backup key rotation port 49152 retention 14 days", 5)
		if err != nil || len(warmHits) == 0 {
			b.Fatalf("warmup Search failed: hits=%d err=%v", len(warmHits), err)
		}

		durations := make([]time.Duration, b.N)
		b.ReportAllocs()
		b.ResetTimer()
		totalHits := 0
		for i := 0; i < b.N; i++ {
			t0 := time.Now()
			hits, err := eng.Search(ctx, owner, agent.ID, "HomeLab NAS backup key rotation port 49152 retention 14 days", 5)
			durations[i] = time.Since(t0)
			if err != nil {
				b.Fatalf("Search error: %v", err)
			}
			if len(hits) == 0 || !strings.Contains(hits[0].Chunk.Content, "49152") {
				b.Fatalf("unexpected top hit: %+v", hits)
			}
			totalHits += len(hits)
		}
		b.StopTimer()
		if totalHits != b.N*5 {
			b.Fatalf("got totalHits=%d, want %d", totalHits, b.N*5)
		}
		slices.Sort(durations)
		p95Idx := min(len(durations)-1, int(math.Ceil(float64(len(durations))*0.95))-1)
		if p95Idx >= 0 {
			b.ReportMetric(float64(durations[p95Idx].Nanoseconds())/1e6, "p95-ms")
		}
	})

	b.Run("Assemble120Turns", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		totalMessages := 0
		for i := 0; i < b.N; i++ {
			assembled := pctx.Assemble(agent.Instructions, "# Working Profile\nPort 49152", skills, nil, history, cfg)
			if assembled.ClearedToolResults == 0 {
				b.Fatalf("expected non-zero cleared tool results")
			}
			totalMessages += len(assembled.Messages)
		}
		if totalMessages != b.N*240 {
			b.Fatalf("got totalMessages=%d, want %d", totalMessages, b.N*240)
		}
	})
}

func deterministicUnitVector(seed uint64, dim int) []float32 {
	vec := make([]float32, dim)
	state := seed*6364136223846793005 + 1442695040888963407
	var normSq float64
	for i := 0; i < dim; i++ {
		state ^= state >> 12
		state ^= state << 25
		state ^= state >> 27
		val := float32(int32(uint32(state>>32))) / float32(math.MaxInt32)
		vec[i] = val
		normSq += float64(val) * float64(val)
	}
	inv := float32(1.0 / math.Sqrt(normSq))
	for i := range vec {
		vec[i] *= inv
	}
	return vec
}

func openMemoryTestSQLite(tb testing.TB) *sqlite.Store {
	tb.Helper()
	var key [32]byte
	binary.LittleEndian.PutUint64(key[0:8], 0x1122334455667788)
	binary.LittleEndian.PutUint64(key[8:16], 0x99aabbccddeeff00)
	v, err := vault.New(key[:])
	if err != nil {
		tb.Fatalf("vault.New: %v", err)
	}
	dbPath := filepath.Join(tb.TempDir(), "philo-memory-test.db")
	st, err := sqlite.Open(dbPath, v)
	if err != nil {
		tb.Fatalf("sqlite.Open: %v", err)
	}
	if err := st.Migrate(stdctx.Background()); err != nil {
		_ = st.Close()
		tb.Fatalf("st.Migrate: %v", err)
	}
	return st
}
