package context

import (
	"fmt"
	"maps"
	"slices"

	"github.com/yosuang/philo/server/internal/domain"
)

const checkpointSyntheticMetaKey = "synthetic"
const checkpointSyntheticMetaVal = "compaction_checkpoint"

func clearStaleToolResults(messages []domain.Message, keepRecentTurns int, minClearableBytes int) int {
	turnStarts := userTurnStartIndices(messages)
	if len(turnStarts) <= keepRecentTurns {
		return 0
	}
	cutoffIdx := turnStarts[len(turnStarts)-keepRecentTurns]
	cleared := 0

	for i := 0; i < cutoffIdx; i++ {
		parts := messages[i].Parts
		for j := range parts {
			tr := parts[j].ToolResult
			if tr == nil {
				continue
			}
			if isToolResultExempt(*tr) {
				continue
			}
			origBytes := len(tr.Output)
			if origBytes < minClearableBytes {
				continue
			}
			toolName := tr.Name
			if toolName == "" {
				toolName = "tool"
			}
			tr.Output = fmt.Sprintf("[tool output cleared: %d bytes; re-invoke %s if needed]", origBytes, toolName)
			cleared++
		}
	}
	return cleared
}

func isToolResultExempt(tr domain.ToolResultPart) bool {
	if tr.ExemptFromClearing {
		return true
	}
	switch tr.Name {
	case "memory_read", "memory_search":
		return true
	default:
		return false
	}
}

func userTurnStartIndices(messages []domain.Message) []int {
	var humanTurns []int
	var allUserRole []int
	for i, m := range messages {
		if m.Role != domain.MessageRoleUser || isSyntheticCheckpoint(m) {
			continue
		}
		allUserRole = append(allUserRole, i)
		if !isPureToolResultMessage(m) {
			humanTurns = append(humanTurns, i)
		}
	}
	if len(humanTurns) > 0 {
		return humanTurns
	}
	return allUserRole
}

func isSyntheticCheckpoint(m domain.Message) bool {
	return m.Metadata != nil && m.Metadata[checkpointSyntheticMetaKey] == checkpointSyntheticMetaVal
}

func isPureToolResultMessage(m domain.Message) bool {
	if len(m.Parts) == 0 {
		return false
	}
	for _, p := range m.Parts {
		if p.Kind != domain.ContentToolResult && p.ToolResult == nil {
			return false
		}
		if p.Text != "" || p.ToolCall != nil || p.Image != nil || p.Thinking != nil {
			return false
		}
	}
	return true
}

func cloneMessages(src []domain.Message) []domain.Message {
	if len(src) == 0 {
		return []domain.Message{}
	}
	out := make([]domain.Message, len(src))
	for i, m := range src {
		out[i] = cloneMessage(m)
	}
	return out
}

func cloneMessage(m domain.Message) domain.Message {
	cp := m
	if m.Parts != nil {
		cp.Parts = make([]domain.ContentPart, len(m.Parts))
		for i, p := range m.Parts {
			cp.Parts[i] = cloneContentPart(p)
		}
	}
	if m.Error != nil {
		e := *m.Error
		cp.Error = &e
	}
	if m.Metadata != nil {
		cp.Metadata = maps.Clone(m.Metadata)
	}
	return cp
}

func cloneContentPart(p domain.ContentPart) domain.ContentPart {
	cp := p
	if p.Thinking != nil {
		th := *p.Thinking
		th.OpaqueToken = slices.Clone(p.Thinking.OpaqueToken)
		cp.Thinking = &th
	}
	if p.ToolCall != nil {
		tc := *p.ToolCall
		cp.ToolCall = &tc
	}
	if p.ToolResult != nil {
		tr := *p.ToolResult
		cp.ToolResult = &tr
	}
	if p.Image != nil {
		im := *p.Image
		im.Data = slices.Clone(p.Image.Data)
		cp.Image = &im
	}
	return cp
}
