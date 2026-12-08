package memory

import (
	"cmp"
	stdctx "context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/yosuang/philo/server/internal/domain"
)

const consolidationSystemPrompt = `Memory consolidation: reconcile the session transcript with the existing working profile and semantic facts. Return a JSON object with keys "workingProfile" (markdown for /memories/working/profile.md), "semanticFacts" (markdown for /memories/semantic/facts.md), and "episodicEntry" (concise markdown bullet summary of events in this span). When a later message corrects or updates an earlier value, overwrite and remove the stale value in workingProfile and semanticFacts so only the authoritative current value remains.`

const maxToolOutputInConsolidationInput = 384

type ConsolidateResult struct {
	SpanHash     string
	Skipped      bool
	WorkingFile  domain.MemoryFile
	SemanticFile domain.MemoryFile
	EpisodicFile domain.MemoryFile
}

func SpanDigest(messages []domain.Message) string {
	ordered := slices.Clone(messages)
	slices.SortFunc(ordered, func(a, b domain.Message) int {
		if c := cmp.Compare(a.Seq, b.Seq); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})

	h := sha256.New()
	var numBuf [32]byte
	for _, m := range ordered {
		_, _ = h.Write([]byte(m.ID))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(strconv.AppendInt(numBuf[:0], m.Seq, 10))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(strconv.AppendInt(numBuf[:0], m.UpdatedAt.UTC().UnixNano(), 10))
		_, _ = h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (e *Engine) Consolidate(
	ctx stdctx.Context,
	ownerID domain.OwnerID,
	agentID domain.AgentID,
	messages []domain.Message,
	day time.Time,
) (ConsolidateResult, error) {
	if e == nil || e.store == nil || e.summarizer == nil {
		return ConsolidateResult{}, fmt.Errorf("%w: store and summarizer are required for consolidation", domain.ErrInvalidInput)
	}
	if ownerID == "" || agentID == "" {
		return ConsolidateResult{}, fmt.Errorf("%w: ownerID and agentID are required", domain.ErrInvalidInput)
	}
	if len(messages) == 0 {
		return ConsolidateResult{Skipped: true}, nil
	}
	if day.IsZero() {
		day = time.Now().UTC()
	}

	episodicPath := EpisodicDayPath(day)
	spanHash := SpanDigest(messages)
	marker := fmt.Sprintf("[span:%s]", spanHash)

	existingEpisodic, err := e.readOptionalFile(ctx, ownerID, agentID, episodicPath)
	if err != nil {
		return ConsolidateResult{}, err
	}
	existingWorking, err := e.readOptionalFile(ctx, ownerID, agentID, WorkingProfilePath)
	if err != nil {
		return ConsolidateResult{}, err
	}
	existingSemantic, err := e.readOptionalFile(ctx, ownerID, agentID, SemanticFactsPath)
	if err != nil {
		return ConsolidateResult{}, err
	}

	if strings.Contains(existingEpisodic.Content, marker) {
		return ConsolidateResult{
			SpanHash:     spanHash,
			Skipped:      true,
			WorkingFile:  existingWorking,
			SemanticFile: existingSemantic,
			EpisodicFile: existingEpisodic,
		}, nil
	}

	ordered := slices.Clone(messages)
	slices.SortFunc(ordered, func(a, b domain.Message) int {
		if c := cmp.Compare(a.Seq, b.Seq); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})

	promptInput := formatConsolidationInput(existingWorking.Content, existingSemantic.Content, ordered)
	rawOut, err := e.summarizer.Summarize(ctx, ownerID, consolidationSystemPrompt, promptInput)
	if err != nil {
		return ConsolidateResult{}, err
	}

	nextWorking, nextSemantic, episodicSummary := parseConsolidationOutput(rawOut, existingWorking.Content, existingSemantic.Content)

	wf, err := e.writeFileInternal(
		ctx,
		ownerID,
		agentID,
		domain.MemoryWorking,
		WorkingProfilePath,
		nextWorking,
		"Consolidated working memory profile",
		false,
	)
	if err != nil {
		return ConsolidateResult{}, err
	}

	sf, err := e.writeFileInternal(
		ctx,
		ownerID,
		agentID,
		domain.MemorySemantic,
		SemanticFactsPath,
		nextSemantic,
		"Consolidated authoritative semantic facts",
		false,
	)
	if err != nil {
		return ConsolidateResult{}, err
	}

	nextEpisodic := appendEpisodicEntry(existingEpisodic.Content, day, marker, episodicSummary)
	ef, err := e.writeFileInternal(
		ctx,
		ownerID,
		agentID,
		domain.MemoryEpisodic,
		episodicPath,
		nextEpisodic,
		fmt.Sprintf("Episodic memory log for %s", day.UTC().Format("2006-01-02")),
		false,
	)
	if err != nil {
		return ConsolidateResult{}, err
	}

	return ConsolidateResult{
		SpanHash:     spanHash,
		Skipped:      false,
		WorkingFile:  wf,
		SemanticFile: sf,
		EpisodicFile: ef,
	}, nil
}

func (e *Engine) readOptionalFile(
	ctx stdctx.Context,
	ownerID domain.OwnerID,
	agentID domain.AgentID,
	filePath string,
) (domain.MemoryFile, error) {
	mf, err := e.store.GetMemoryFile(ctx, ownerID, agentID, filePath)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.MemoryFile{}, nil
	}
	return mf, err
}

func formatConsolidationInput(workingProfile string, semanticFacts string, messages []domain.Message) string {
	var b strings.Builder
	b.WriteString("Existing Working Profile (/memories/working/profile.md):\n")
	if strings.TrimSpace(workingProfile) == "" {
		b.WriteString("(empty)\n")
	} else {
		b.WriteString(strings.TrimSpace(workingProfile))
		b.WriteByte('\n')
	}

	b.WriteString("\nExisting Semantic Facts (/memories/semantic/facts.md):\n")
	if strings.TrimSpace(semanticFacts) == "" {
		b.WriteString("(empty)\n")
	} else {
		b.WriteString(strings.TrimSpace(semanticFacts))
		b.WriteByte('\n')
	}

	b.WriteString("\nSession Messages (chronological):\n")
	for _, m := range messages {
		fmt.Fprintf(&b, "[seq=%d role=%s]", m.Seq, m.Role)
		for _, p := range m.Parts {
			if p.Text != "" {
				b.WriteByte(' ')
				b.WriteString(strings.TrimSpace(p.Text))
			}
			if p.ToolCall != nil {
				fmt.Fprintf(&b, " [tool_call %s]", p.ToolCall.Name)
			}
			if p.ToolResult != nil {
				out := strings.TrimSpace(p.ToolResult.Output)
				if len(out) > maxToolOutputInConsolidationInput {
					cut := maxToolOutputInConsolidationInput
					for cut > 0 && (out[cut]&0xC0) == 0x80 {
						cut--
					}
					out = fmt.Sprintf("%s... [%d bytes]", out[:cut], len(out))
				}
				fmt.Fprintf(&b, " [tool_result %s: %s]", p.ToolResult.Name, out)
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

type structuredConsolidationPayload struct {
	WorkingProfile  string `json:"workingProfile"`
	SemanticFacts   string `json:"semanticFacts"`
	EpisodicEntry   string `json:"episodicEntry"`
	EpisodicSummary string `json:"episodicSummary"`
}

func parseConsolidationOutput(raw string, prevWorking string, prevSemantic string) (working, semantic, episodic string) {
	trimmed := strings.TrimSpace(raw)
	jsonCandidate := extractFencedOrRawJSON(trimmed)
	var payload structuredConsolidationPayload
	if jsonCandidate != "" && json.Unmarshal([]byte(jsonCandidate), &payload) == nil {
		working = strings.TrimSpace(payload.WorkingProfile)
		semantic = strings.TrimSpace(payload.SemanticFacts)
		episodic = strings.TrimSpace(payload.EpisodicEntry)
		if episodic == "" {
			episodic = strings.TrimSpace(payload.EpisodicSummary)
		}
		if working != "" || semantic != "" || episodic != "" {
			if working == "" {
				if strings.TrimSpace(prevWorking) != "" {
					working = strings.TrimSpace(prevWorking)
				} else {
					working = "# Working Profile\n\n" + firstNonEmpty(semantic, episodic)
				}
			}
			if semantic == "" {
				if strings.TrimSpace(prevSemantic) != "" {
					semantic = strings.TrimSpace(prevSemantic)
				} else {
					semantic = "# Semantic Facts\n\n" + firstNonEmpty(working, episodic)
				}
			}
			if episodic == "" {
				episodic = firstNonEmpty(semantic, working)
			}
			return working, semantic, episodic
		}
	}

	fallback := trimmed
	if fallback == "" {
		fallback = "- Consolidated session span."
	}
	working = "# Working Profile\n\n" + fallback
	semantic = "# Semantic Facts\n\n" + fallback
	episodic = fallback
	return working, semantic, episodic
}

func extractFencedOrRawJSON(s string) string {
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

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func appendEpisodicEntry(existing string, day time.Time, marker string, summary string) string {
	entry := fmt.Sprintf("## Entry %s\n%s", marker, strings.TrimSpace(summary))
	trimmedExisting := strings.TrimSpace(existing)
	if trimmedExisting == "" {
		return fmt.Sprintf("# Episodic Log %s\n\n%s\n", day.UTC().Format("2006-01-02"), entry)
	}
	return trimmedExisting + "\n\n" + entry + "\n"
}
