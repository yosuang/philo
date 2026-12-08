package context

import (
	"fmt"
	"strings"

	"github.com/yosuang/philo/server/internal/domain"
)

const (
	DefaultContextWindow       = 200000
	DefaultMaxOutputTokens     = 8192
	DefaultClearTriggerRatio   = 0.65
	DefaultCompactTriggerRatio = 0.80
	DefaultKeepRecentTurns     = 6
	DefaultMinClearableBytes   = 512
)

type BudgetConfig struct {
	ContextWindow       int
	MaxOutputTokens     int
	ClearTriggerRatio   float64
	CompactTriggerRatio float64
	KeepRecentTurns     int
	MinClearableBytes   int
}

func DefaultBudgetConfig() BudgetConfig {
	return BudgetConfig{
		ContextWindow:       DefaultContextWindow,
		MaxOutputTokens:     DefaultMaxOutputTokens,
		ClearTriggerRatio:   DefaultClearTriggerRatio,
		CompactTriggerRatio: DefaultCompactTriggerRatio,
		KeepRecentTurns:     DefaultKeepRecentTurns,
		MinClearableBytes:   DefaultMinClearableBytes,
	}
}

func (c BudgetConfig) withDefaults() BudgetConfig {
	if c.ContextWindow <= 0 {
		c.ContextWindow = DefaultContextWindow
	}
	if c.MaxOutputTokens <= 0 {
		c.MaxOutputTokens = DefaultMaxOutputTokens
	}
	if c.ClearTriggerRatio <= 0 || c.ClearTriggerRatio > 1 {
		c.ClearTriggerRatio = DefaultClearTriggerRatio
	}
	if c.CompactTriggerRatio <= 0 || c.CompactTriggerRatio > 1 {
		c.CompactTriggerRatio = DefaultCompactTriggerRatio
	}
	if c.KeepRecentTurns <= 0 {
		c.KeepRecentTurns = DefaultKeepRecentTurns
	}
	if c.MinClearableBytes <= 0 {
		c.MinClearableBytes = DefaultMinClearableBytes
	}
	return c
}

type AssembledContext struct {
	SystemBlocks       []string
	Messages           []domain.Message
	EstimatedTokens    int
	RawEstimatedTokens int
	ClearedToolResults int
	NeedsCompaction    bool
}

func Assemble(
	instructions string,
	workingProfile string,
	skills []SkillMeta,
	checkpoint *domain.CompactionCheckpoint,
	rawHistory []domain.Message,
	cfg BudgetConfig,
) AssembledContext {
	cfg = cfg.withDefaults()
	usableWindow := cfg.ContextWindow - cfg.MaxOutputTokens
	if usableWindow <= 0 {
		usableWindow = max(1, cfg.ContextWindow/2)
	}

	systemBlocks := buildSystemBlocks(instructions, workingProfile, skills)

	var activeMessages []domain.Message
	filteredAny := false
	if checkpoint != nil {
		activeMessages = make([]domain.Message, 0, len(rawHistory)+1)
		activeMessages = append(activeMessages, buildCheckpointMessage(*checkpoint))
		for _, m := range rawHistory {
			if m.Seq > checkpoint.CoveredThroughSeq {
				activeMessages = append(activeMessages, cloneMessage(m))
			} else {
				filteredAny = true
			}
		}
	} else {
		activeMessages = cloneMessages(rawHistory)
	}

	activePreClearTokens := estimateContextTokens(systemBlocks, activeMessages)
	rawEstimatedTokens := activePreClearTokens
	if checkpoint != nil && filteredAny {
		rawEstimatedTokens = max(estimateContextTokens(systemBlocks, rawHistory), activePreClearTokens)
	}

	clearedCount := 0
	estimatedTokens := activePreClearTokens
	if float64(estimatedTokens) > cfg.ClearTriggerRatio*float64(usableWindow) {
		clearedCount = clearStaleToolResults(activeMessages, cfg.KeepRecentTurns, cfg.MinClearableBytes)
		if clearedCount > 0 {
			estimatedTokens = estimateContextTokens(systemBlocks, activeMessages)
		}
	}

	needsCompaction := estimatedTokens >= int(cfg.CompactTriggerRatio*float64(usableWindow))

	return AssembledContext{
		SystemBlocks:       systemBlocks,
		Messages:           activeMessages,
		EstimatedTokens:    estimatedTokens,
		RawEstimatedTokens: rawEstimatedTokens,
		ClearedToolResults: clearedCount,
		NeedsCompaction:    needsCompaction,
	}
}

func buildSystemBlocks(instructions string, workingProfile string, skills []SkillMeta) []string {
	blocks := make([]string, 0, 3)
	if trimmedInstructions := strings.TrimSpace(instructions); trimmedInstructions != "" {
		blocks = append(blocks, trimmedInstructions)
	}
	if skillsIdx := FormatSkillsIndex(skills); skillsIdx != "" {
		blocks = append(blocks, skillsIdx)
	}
	if trimmedProfile := strings.TrimSpace(workingProfile); trimmedProfile != "" {
		blocks = append(blocks, trimmedProfile)
	}
	return blocks
}

func buildCheckpointMessage(cp domain.CompactionCheckpoint) domain.Message {
	var b strings.Builder
	fmt.Fprintf(&b, "[Compaction Checkpoint through seq %d]\n", cp.CoveredThroughSeq)
	if summary := strings.TrimSpace(cp.SummaryMarkdown); summary != "" {
		b.WriteString("## Summary\n")
		b.WriteString(summary)
		b.WriteByte('\n')
	}
	if facts := strings.TrimSpace(cp.ActiveFactsJSON); facts != "" {
		b.WriteString("## Active Facts\n")
		b.WriteString(facts)
	}

	msgID := "checkpoint"
	if cp.ID != "" {
		msgID = "checkpoint:" + cp.ID
	}

	return domain.Message{
		ID:        domain.MessageID(msgID),
		SessionID: cp.SessionID,
		OwnerID:   cp.OwnerID,
		Seq:       cp.CoveredThroughSeq,
		Role:      domain.MessageRoleUser,
		Status:    domain.MessageStatusComplete,
		Parts: []domain.ContentPart{
			{
				Kind: domain.ContentText,
				Text: strings.TrimSpace(b.String()),
			},
		},
		Metadata: map[string]string{
			checkpointSyntheticMetaKey: checkpointSyntheticMetaVal,
			"checkpointId":             cp.ID,
		},
		CreatedAt: cp.CreatedAt,
		UpdatedAt: cp.CreatedAt,
	}
}

func estimateContextTokens(systemBlocks []string, messages []domain.Message) int {
	total := 0
	for _, blk := range systemBlocks {
		total += estimateStringTokens(blk) + 4
	}
	for _, msg := range messages {
		total += estimateMessageTokens(msg)
	}
	return total
}

func estimateMessageTokens(msg domain.Message) int {
	tokens := 4
	for _, part := range msg.Parts {
		tokens += estimateStringTokens(part.Text)
		if part.Thinking != nil {
			tokens += estimateStringTokens(part.Thinking.Summary)
			tokens += (len(part.Thinking.OpaqueToken) + 3) / 4
		}
		if part.ToolCall != nil {
			tokens += 4 + estimateStringTokens(part.ToolCall.CallID) +
				estimateStringTokens(part.ToolCall.Name) +
				estimateStringTokens(part.ToolCall.ArgumentsJSON)
		}
		if part.ToolResult != nil {
			tokens += 4 + estimateStringTokens(part.ToolResult.CallID) +
				estimateStringTokens(part.ToolResult.Name) +
				estimateStringTokens(part.ToolResult.Output)
		}
		if part.Image != nil {
			if len(part.Image.Data) > 0 {
				tokens += max(256, len(part.Image.Data)/768)
			} else if part.Image.URL != "" {
				tokens += 256
			}
		}
	}
	return tokens
}

func estimateStringTokens(s string) int {
	if len(s) == 0 {
		return 0
	}
	return (len(s) + 3) / 4
}
