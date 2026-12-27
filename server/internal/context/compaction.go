package context

import (
	"cmp"
	stdctx "context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/store"
)

const compactionSystemPrompt = `Compaction checkpoint: summarize the conversation prefix into a structured JSON object with keys "summaryMarkdown" (concise markdown preserving user goals, decisions, constraints, and unresolved tasks) and "activeFacts" (JSON array of current authoritative facts, overwriting any superseded values when later messages correct earlier ones).`

const maxToolOutputInCompactionInput = 512

type TextSummarizer interface {
	Summarize(ctx stdctx.Context, ownerID domain.OwnerID, systemPrompt, input string) (string, error)
}

func Compact(
	ctx stdctx.Context,
	st store.Store,
	summarizer TextSummarizer,
	ownerID domain.OwnerID,
	sessionID domain.SessionID,
	rawHistory []domain.Message,
	prev *domain.CompactionCheckpoint,
	keepRecentTurns int,
) (*domain.CompactionCheckpoint, error) {
	if st == nil || summarizer == nil || ownerID == "" || sessionID == "" {
		return nil, fmt.Errorf("%w: store, summarizer, ownerID, and sessionID are required", domain.ErrInvalidInput)
	}
	if keepRecentTurns <= 0 {
		keepRecentTurns = DefaultKeepRecentTurns
	}

	ordered := slices.Clone(rawHistory)
	slices.SortFunc(ordered, func(a, b domain.Message) int {
		return cmp.Compare(a.Seq, b.Seq)
	})

	turnStarts := userTurnStartIndices(ordered)
	if len(turnStarts) <= keepRecentTurns {
		return prev, nil
	}
	cutoffIdx := turnStarts[len(turnStarts)-keepRecentTurns]
	if cutoffIdx <= 0 {
		return prev, nil
	}

	prefix := ordered[:cutoffIdx]
	coveredThroughSeq := prefix[len(prefix)-1].Seq
	if prev != nil && coveredThroughSeq <= prev.CoveredThroughSeq {
		return prev, nil
	}

	var delta []domain.Message
	if prev != nil {
		for _, m := range prefix {
			if m.Seq > prev.CoveredThroughSeq {
				delta = append(delta, m)
			}
		}
	} else {
		delta = prefix
	}
	if len(delta) == 0 {
		return prev, nil
	}

	input := formatCompactionInput(prev, delta)
	rawSummary, err := summarizer.Summarize(ctx, ownerID, compactionSystemPrompt, input)
	if err != nil {
		return nil, err
	}

	summaryMD, activeFactsJSON := parseCompactionSummary(rawSummary)

	cp := domain.CompactionCheckpoint{
		ID:                uuid.NewString(),
		SessionID:         sessionID,
		OwnerID:           ownerID,
		CoveredThroughSeq: coveredThroughSeq,
		SummaryMarkdown:   summaryMD,
		ActiveFactsJSON:   activeFactsJSON,
	}
	saved, err := st.SaveCompactionCheckpoint(ctx, cp)
	if err != nil {
		return nil, err
	}
	return &saved, nil
}

func formatCompactionInput(prev *domain.CompactionCheckpoint, delta []domain.Message) string {
	var b strings.Builder
	if prev != nil {
		fmt.Fprintf(&b, "Previous Checkpoint (covered through seq %d):\n", prev.CoveredThroughSeq)
		if strings.TrimSpace(prev.SummaryMarkdown) != "" {
			b.WriteString(strings.TrimSpace(prev.SummaryMarkdown))
			b.WriteByte('\n')
		}
		if strings.TrimSpace(prev.ActiveFactsJSON) != "" {
			b.WriteString("Previous Active Facts JSON:\n")
			b.WriteString(strings.TrimSpace(prev.ActiveFactsJSON))
			b.WriteByte('\n')
		}
		b.WriteString("\nNew Messages to Incorporate:\n")
	} else {
		b.WriteString("Messages to Compact:\n")
	}

	for _, m := range delta {
		fmt.Fprintf(&b, "[seq=%d role=%s]", m.Seq, m.Role)
		for _, p := range m.Parts {
			if p.Text != "" {
				b.WriteByte(' ')
				b.WriteString(strings.TrimSpace(p.Text))
			}
			if p.ToolCall != nil {
				fmt.Fprintf(&b, " [tool_call %s(%s)]", p.ToolCall.Name, truncateForPrompt(p.ToolCall.ArgumentsJSON, maxToolOutputInCompactionInput))
			}
			if p.ToolResult != nil {
				fmt.Fprintf(&b, " [tool_result %s error=%t: %s]", p.ToolResult.Name, p.ToolResult.IsError, truncateForPrompt(p.ToolResult.Output, maxToolOutputInCompactionInput))
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func truncateForPrompt(s string, maxBytes int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return fmt.Sprintf("%s... [%d bytes total]", s[:cut], len(s))
}

type structuredCompactionPayload struct {
	SummaryMarkdown string          `json:"summaryMarkdown"`
	Summary         string          `json:"summary"`
	ActiveFacts     json.RawMessage `json:"activeFacts"`
}

func parseCompactionSummary(raw string) (summaryMarkdown string, activeFactsJSON string) {
	trimmed := strings.TrimSpace(raw)
	candidate := extractJSONBlock(trimmed)
	var payload structuredCompactionPayload
	if candidate != "" && json.Unmarshal([]byte(candidate), &payload) == nil {
		summary := strings.TrimSpace(payload.SummaryMarkdown)
		if summary == "" {
			summary = strings.TrimSpace(payload.Summary)
		}
		factsRaw := strings.TrimSpace(string(payload.ActiveFacts))
		if summary != "" {
			if factsRaw != "" && factsRaw != "null" && json.Valid([]byte(factsRaw)) {
				return summary, factsRaw
			}
			return summary, extractFallbackFactsJSON(summary)
		}
	}

	if summaryMarkdown == "" {
		summaryMarkdown = trimmed
	}
	if summaryMarkdown == "" {
		summaryMarkdown = "Compacted conversation checkpoint."
	}
	return summaryMarkdown, extractFallbackFactsJSON(summaryMarkdown)
}

func extractJSONBlock(s string) string {
	if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
		return s
	}
	if idx := strings.Index(s, "```json"); idx >= 0 {
		rest := s[idx+len("```json"):]
		if end := strings.Index(rest, "```"); end >= 0 {
			return strings.TrimSpace(rest[:end])
		}
	}
	if idx := strings.Index(s, "```"); idx >= 0 {
		rest := s[idx+len("```"):]
		if end := strings.Index(rest, "```"); end >= 0 {
			inner := strings.TrimSpace(rest[:end])
			if strings.HasPrefix(inner, "{") && strings.HasSuffix(inner, "}") {
				return inner
			}
		}
	}
	return ""
}

func extractFallbackFactsJSON(markdown string) string {
	var facts []string
	for _, line := range strings.Split(markdown, "\n") {
		t := strings.TrimSpace(line)
		t = strings.TrimPrefix(t, "- ")
		t = strings.TrimPrefix(t, "* ")
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		facts = append(facts, t)
		if len(facts) >= 32 {
			break
		}
	}
	if facts == nil {
		facts = []string{}
	}
	encoded, err := json.Marshal(facts)
	if err != nil {
		return "[]"
	}
	return string(encoded)
}
