package context_test

import (
	stdctx "context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	pctx "github.com/yosuang/philo/server/internal/context"
	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/store"
	"github.com/yosuang/philo/server/internal/store/sqlite"
	"github.com/yosuang/philo/server/internal/vault"
)

type stubSummarizer struct {
	calls int
	fn    func(systemPrompt, input string) (string, error)
}

func (s *stubSummarizer) Summarize(_ stdctx.Context, _ domain.OwnerID, systemPrompt, input string) (string, error) {
	s.calls++
	return s.fn(systemPrompt, input)
}

func TestParseSkillFrontmatterAndFormatIndex(t *testing.T) {
	rawWithFM := "---\nname: \"deploy-homelab\"\ndescription: >\n  Roll out HomeLab containers\n  with health checks.\n---\n\n# Full Skill Body\nStep 1: SSH into host.\nStep 2: Run compose.\n"
	meta, body, err := pctx.ParseSkillFrontmatter("/memories/procedural/deploy-homelab/SKILL.md", rawWithFM)
	if err != nil {
		t.Fatalf("ParseSkillFrontmatter returned error: %v", err)
	}
	if meta.Name != "deploy-homelab" {
		t.Fatalf("got name %q, want %q", meta.Name, "deploy-homelab")
	}
	if meta.Description != "Roll out HomeLab containers with health checks." {
		t.Fatalf("got description %q", meta.Description)
	}
	if meta.Path != "/memories/procedural/deploy-homelab/SKILL.md" {
		t.Fatalf("got path %q", meta.Path)
	}
	if !strings.HasPrefix(body, "# Full Skill Body") {
		t.Fatalf("unexpected body %q", body)
	}

	rawNoFM := "# Plain Procedural Skill\nAlways check backups first.\n"
	metaPlain, bodyPlain, err := pctx.ParseSkillFrontmatter("/memories/procedural/backup-audit/SKILL.md", rawNoFM)
	if err != nil {
		t.Fatalf("ParseSkillFrontmatter without frontmatter failed: %v", err)
	}
	if metaPlain.Name != "backup-audit" {
		t.Fatalf("got fallback name %q, want %q", metaPlain.Name, "backup-audit")
	}
	if bodyPlain != rawNoFM {
		t.Fatalf("got body %q, want %q", bodyPlain, rawNoFM)
	}

	if _, _, err := pctx.ParseSkillFrontmatter("/memories/procedural/../escape/SKILL.md", rawNoFM); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for traversal path, got %v", err)
	}
	if _, _, err := pctx.ParseSkillFrontmatter("/memories/procedural/broken/SKILL.md", "---\nname: broken\n"); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for unclosed frontmatter, got %v", err)
	}

	idx := pctx.FormatSkillsIndex([]pctx.SkillMeta{meta, metaPlain})
	if strings.Contains(idx, "Full Skill Body") || strings.Contains(idx, "Always check backups") {
		t.Fatalf("skills index leaked skill body: %s", idx)
	}
	posBackup := strings.Index(idx, "/memories/procedural/backup-audit/SKILL.md")
	posDeploy := strings.Index(idx, "/memories/procedural/deploy-homelab/SKILL.md")
	if posBackup < 0 || posDeploy < 0 || posBackup >= posDeploy {
		t.Fatalf("expected deterministic path ordering in skills index, got:\n%s", idx)
	}
}

func TestAssemblePurityClearingAndExemptions(t *testing.T) {
	blob8K := strings.Repeat("x", 8192)
	memReadBlob := strings.Repeat("m", 4096)
	memSearchBlob := strings.Repeat("s", 4096)
	exemptBlob := strings.Repeat("e", 4096)
	smallBlob := strings.Repeat("z", 128)

	var history []domain.Message
	var seq int64
	for turn := 1; turn <= 12; turn++ {
		seq++
		history = append(history, domain.Message{
			ID:       domain.MessageID(fmt.Sprintf("u-%d", turn)),
			Seq:      seq,
			Role:     domain.MessageRoleUser,
			Status:   domain.MessageStatusComplete,
			Metadata: map[string]string{"turn": fmt.Sprintf("%d", turn)},
			Parts: []domain.ContentPart{
				{Kind: domain.ContentText, Text: fmt.Sprintf("User request for turn %d", turn)},
			},
		})

		toolName := "shell_exec"
		output := blob8K
		exempt := false
		switch turn {
		case 2:
			toolName = "memory_read"
			output = memReadBlob
		case 3:
			toolName = "memory_search"
			output = memSearchBlob
		case 4:
			toolName = "vault_inspect"
			output = exemptBlob
			exempt = true
		case 5:
			toolName = "quick_ping"
			output = smallBlob
		}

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
						CallID:             fmt.Sprintf("call-%d", turn),
						Name:               toolName,
						Output:             output,
						ExemptFromClearing: exempt,
						ByteSize:           len(output),
					},
				},
			},
		})
	}

	cfg := pctx.BudgetConfig{
		ContextWindow:       20000,
		MaxOutputTokens:     2000,
		ClearTriggerRatio:   0.50,
		CompactTriggerRatio: 0.80,
		KeepRecentTurns:     6,
		MinClearableBytes:   512,
	}
	skills := []pctx.SkillMeta{
		{Name: "ops", Description: "Ops playbook", Path: "/memories/procedural/ops/SKILL.md"},
	}

	assembled := pctx.Assemble("System instructions.", "Working profile facts.", skills, nil, history, cfg)

	if len(assembled.SystemBlocks) != 3 {
		t.Fatalf("got %d system blocks, want 3", len(assembled.SystemBlocks))
	}
	if assembled.SystemBlocks[0] != "System instructions." {
		t.Fatalf("unexpected block 0: %q", assembled.SystemBlocks[0])
	}
	if !strings.Contains(assembled.SystemBlocks[1], "/memories/procedural/ops/SKILL.md") {
		t.Fatalf("unexpected block 1: %q", assembled.SystemBlocks[1])
	}
	if assembled.SystemBlocks[2] != "Working profile facts." {
		t.Fatalf("unexpected block 2: %q", assembled.SystemBlocks[2])
	}

	if assembled.ClearedToolResults != 2 {
		t.Fatalf("got ClearedToolResults=%d, want 2 (turns 1 and 6 only)", assembled.ClearedToolResults)
	}
	if assembled.EstimatedTokens >= assembled.RawEstimatedTokens {
		t.Fatalf("expected EstimatedTokens (%d) < RawEstimatedTokens (%d)", assembled.EstimatedTokens, assembled.RawEstimatedTokens)
	}

	wantPlaceholder := "[tool output cleared: 8192 bytes; re-invoke shell_exec if needed]"
	if got := assembled.Messages[1].Parts[0].ToolResult.Output; got != wantPlaceholder {
		t.Fatalf("turn 1 tool output = %q, want %q", got, wantPlaceholder)
	}
	if got := assembled.Messages[3].Parts[0].ToolResult.Output; got != memReadBlob {
		t.Fatalf("memory_read output should be exempt from clearing")
	}
	if got := assembled.Messages[5].Parts[0].ToolResult.Output; got != memSearchBlob {
		t.Fatalf("memory_search output should be exempt from clearing")
	}
	if got := assembled.Messages[7].Parts[0].ToolResult.Output; got != exemptBlob {
		t.Fatalf("ExemptFromClearing=true output should be exempt from clearing")
	}
	if got := assembled.Messages[9].Parts[0].ToolResult.Output; got != smallBlob {
		t.Fatalf("sub-threshold tool output should not be cleared")
	}
	if got := assembled.Messages[11].Parts[0].ToolResult.Output; got != wantPlaceholder {
		t.Fatalf("turn 6 tool output = %q, want %q", got, wantPlaceholder)
	}
	if got := assembled.Messages[13].Parts[0].ToolResult.Output; got != blob8K {
		t.Fatalf("turn 7 (inside KeepRecentTurns=6) must remain intact")
	}

	if history[1].Parts[0].ToolResult.Output != blob8K {
		t.Fatalf("Assemble mutated rawHistory tool output in place")
	}
	assembled.Messages[0].Metadata["turn"] = "mutated"
	if history[0].Metadata["turn"] != "1" {
		t.Fatalf("Assemble shared Metadata map with rawHistory")
	}
}

func TestCompactAndAssemble120TurnsSQLite(t *testing.T) {
	ctx := stdctx.Background()
	st := openTestSQLite(t)
	defer st.Close()

	owner := domain.OwnerID("owner-ctx")
	agent, err := st.CreateAgent(ctx, domain.Agent{
		OwnerID:      owner,
		Name:         "Philo",
		Instructions: "You are Philo.",
	})
	if err != nil {
		t.Fatalf("CreateAgent: %v", err)
	}
	sess, err := st.OpenDefaultSession(ctx, owner, agent.ID)
	if err != nil {
		t.Fatalf("OpenDefaultSession: %v", err)
	}

	heavyToolOutput := strings.Repeat("log-line-payload-", 512)
	for turn := 1; turn <= 120; turn++ {
		userText := fmt.Sprintf("Turn %d routine diagnostic check.", turn)
		if turn == 5 {
			userText = "HomeLab NAS backup key rotation port is 49152 and retention is 37 days."
		}
		if turn == 90 {
			userText = "Correction: HomeLab NAS backup retention changed from 37 days to 14 days."
		}
		if _, err := st.AcceptUserMessage(ctx, store.AcceptMessageParams{
			OwnerID:        owner,
			SessionID:      sess.ID,
			IdempotencyKey: fmt.Sprintf("idem-%d", turn),
			Parts:          []domain.ContentPart{{Kind: domain.ContentText, Text: userText}},
		}); err != nil {
			t.Fatalf("AcceptUserMessage turn %d: %v", turn, err)
		}

		toolName := "shell_exec"
		if turn == 10 {
			toolName = "memory_read"
		}
		asst, err := st.CreateAssistantMessage(ctx, domain.Message{
			OwnerID:   owner,
			SessionID: sess.ID,
		})
		if err != nil {
			t.Fatalf("CreateAssistantMessage turn %d: %v", turn, err)
		}
		if _, err := st.CompleteAssistantMessage(ctx, owner, sess.ID, asst.ID, []domain.ContentPart{
			{
				Kind: domain.ContentToolCall,
				ToolCall: &domain.ToolCallPart{
					CallID:        fmt.Sprintf("c-%d", turn),
					Name:          toolName,
					ArgumentsJSON: `{"cmd":"status"}`,
				},
			},
			{
				Kind: domain.ContentToolResult,
				ToolResult: &domain.ToolResultPart{
					CallID:   fmt.Sprintf("c-%d", turn),
					Name:     toolName,
					Output:   heavyToolOutput,
					ByteSize: len(heavyToolOutput),
				},
			},
			{
				Kind: domain.ContentText,
				Text: fmt.Sprintf("Completed turn %d diagnostic.", turn),
			},
		}, "test-model", nil); err != nil {
			t.Fatalf("CompleteAssistantMessage turn %d: %v", turn, err)
		}
	}

	rawHistory, err := st.ListMessages(ctx, owner, sess.ID, 0, 500)
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(rawHistory) != 240 {
		t.Fatalf("got %d raw messages, want 240", len(rawHistory))
	}

	preCompact := pctx.Assemble(agent.Instructions, "Owner: HomeLab Admin", nil, nil, rawHistory, pctx.DefaultBudgetConfig())
	if preCompact.ClearedToolResults == 0 {
		t.Fatalf("expected mechanical clearing before compaction on 120 heavy turns")
	}
	memReadMsg := preCompact.Messages[19]
	if memReadMsg.Parts[1].ToolResult.Output != heavyToolOutput {
		t.Fatalf("turn 10 memory_read output was cleared, must be exempt")
	}

	summarizer := &stubSummarizer{
		fn: func(_, input string) (string, error) {
			if !strings.Contains(input, "49152") || !strings.Contains(input, "14 days") {
				return "", fmt.Errorf("compaction input missing planted facts")
			}
			payload := map[string]any{
				"summaryMarkdown": "## Session Summary\n- HomeLab NAS backup key rotation port is 49152.\n- Retention policy updated to 14 days.",
				"activeFacts": []string{
					"HomeLab NAS backup key rotation port is 49152",
					"HomeLab NAS backup retention is 14 days",
				},
			}
			raw, err := json.Marshal(payload)
			return string(raw), err
		},
	}

	cp, err := pctx.Compact(ctx, st, summarizer, owner, sess.ID, rawHistory, nil, 6)
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}
	if cp == nil {
		t.Fatalf("expected non-nil checkpoint")
	}
	if cp.CoveredThroughSeq != 228 {
		t.Fatalf("got CoveredThroughSeq=%d, want 228", cp.CoveredThroughSeq)
	}
	if !json.Valid([]byte(cp.ActiveFactsJSON)) {
		t.Fatalf("ActiveFactsJSON is not valid JSON: %s", cp.ActiveFactsJSON)
	}

	cpIdem, err := pctx.Compact(ctx, st, summarizer, owner, sess.ID, rawHistory, cp, 6)
	if err != nil {
		t.Fatalf("idempotent Compact: %v", err)
	}
	if cpIdem.ID != cp.ID || summarizer.calls != 1 {
		t.Fatalf("expected second Compact with no new turns to reuse checkpoint without calling summarizer (calls=%d)", summarizer.calls)
	}

	postCompact := pctx.Assemble(agent.Instructions, "Owner: HomeLab Admin", nil, cp, rawHistory, pctx.DefaultBudgetConfig())
	reduction := 1.0 - float64(postCompact.EstimatedTokens)/float64(postCompact.RawEstimatedTokens)
	if reduction <= 0.75 {
		t.Fatalf("got token reduction %.2f%% (Estimated=%d, Raw=%d), want > 75%%",
			reduction*100, postCompact.EstimatedTokens, postCompact.RawEstimatedTokens)
	}
	if len(postCompact.Messages) != 13 {
		t.Fatalf("got %d post-compact messages, want 13 (1 synthetic checkpoint + 12 recent messages)", len(postCompact.Messages))
	}
	cpText := postCompact.Messages[0].Parts[0].Text
	if !strings.Contains(cpText, cp.SummaryMarkdown) || !strings.Contains(cpText, cp.ActiveFactsJSON) {
		t.Fatalf("synthetic checkpoint message missing summary or active facts: %s", cpText)
	}

	persistedHistory, err := st.ListMessages(ctx, owner, sess.ID, 0, 500)
	if err != nil {
		t.Fatalf("ListMessages after Compact: %v", err)
	}
	if len(persistedHistory) != 240 {
		t.Fatalf("expected all 240 raw messages untouched in store, got %d", len(persistedHistory))
	}
}

func BenchmarkAssemble120Turns(b *testing.B) {
	heavy := strings.Repeat("diagnostic-output-segment-", 320)
	history := make([]domain.Message, 0, 240)
	var seq int64
	for turn := 1; turn <= 120; turn++ {
		seq++
		history = append(history, domain.Message{
			ID:     domain.MessageID(fmt.Sprintf("u-%d", turn)),
			Seq:    seq,
			Role:   domain.MessageRoleUser,
			Status: domain.MessageStatusComplete,
			Parts:  []domain.ContentPart{{Kind: domain.ContentText, Text: fmt.Sprintf("Turn %d user query payload", turn)}},
		})
		seq++
		history = append(history, domain.Message{
			ID:     domain.MessageID(fmt.Sprintf("a-%d", turn)),
			Seq:    seq,
			Role:   domain.MessageRoleTool,
			Status: domain.MessageStatusComplete,
			Parts: []domain.ContentPart{
				{
					Kind: domain.ContentToolResult,
					ToolResult: &domain.ToolResultPart{
						CallID:   fmt.Sprintf("call-%d", turn),
						Name:     "shell_exec",
						Output:   heavy,
						ByteSize: len(heavy),
					},
				},
			},
		})
	}
	skills := []pctx.SkillMeta{
		{Name: "deploy", Description: "Deploy services", Path: "/memories/procedural/deploy/SKILL.md"},
		{Name: "backup", Description: "Rotate NAS keys", Path: "/memories/procedural/backup/SKILL.md"},
	}
	cfg := pctx.DefaultBudgetConfig()

	b.ReportAllocs()
	b.ResetTimer()
	var totalCleared int
	for i := 0; i < b.N; i++ {
		res := pctx.Assemble("You are Philo.", "HomeLab profile", skills, nil, history, cfg)
		totalCleared += res.ClearedToolResults
	}
	if totalCleared == 0 {
		b.Fatalf("expected non-zero cleared tool results")
	}
}

func openTestSQLite(tb testing.TB) *sqlite.Store {
	tb.Helper()
	key := []byte("0123456789abcdef0123456789abcdef")
	v, err := vault.New(key)
	if err != nil {
		tb.Fatalf("vault.New: %v", err)
	}
	dbPath := filepath.Join(tb.TempDir(), "philo-context-test.db")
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
