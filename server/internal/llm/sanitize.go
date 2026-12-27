package llm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/yosuang/philo/server/internal/domain"
)

func SanitizeMessagesForTarget(msgs []domain.Message, targetDialect domain.DialectKind, targetModel string) []domain.Message {
	if msgs == nil {
		return nil
	}
	targetModel = strings.TrimSpace(targetModel)
	out := make([]domain.Message, len(msgs))
	for i, src := range msgs {
		dst := src
		if src.Error != nil {
			errCopy := *src.Error
			dst.Error = &errCopy
		}
		if src.Metadata != nil {
			meta := make(map[string]string, len(src.Metadata))
			for k, v := range src.Metadata {
				meta[k] = v
			}
			dst.Metadata = meta
		}
		if src.Parts != nil {
			parts := make([]domain.ContentPart, len(src.Parts))
			for j, p := range src.Parts {
				pc := p
				if p.Thinking != nil {
					tp := *p.Thinking
					upstreamModel := strings.TrimSpace(tp.UpstreamModel)
					stripOpaque := tp.SourceDialect != targetDialect ||
						(upstreamModel != "" && targetModel != "" && upstreamModel != targetModel)
					if stripOpaque {
						tp.OpaqueToken = nil
					} else if tp.OpaqueToken != nil {
						tp.OpaqueToken = bytes.Clone(tp.OpaqueToken)
					}
					pc.Thinking = &tp
				}
				if p.ToolCall != nil {
					tc := *p.ToolCall
					tc.ArgumentsJSON = RepairJSONObject(tc.ArgumentsJSON)
					pc.ToolCall = &tc
				}
				if p.ToolResult != nil {
					tr := *p.ToolResult
					pc.ToolResult = &tr
				}
				if p.Image != nil {
					im := *p.Image
					if im.Data != nil {
						im.Data = bytes.Clone(im.Data)
					}
					pc.Image = &im
				}
				parts[j] = pc
			}
			dst.Parts = parts
		}
		out[i] = dst
	}
	return out
}

func isJSONObjectBytes(b []byte) bool {
	return len(b) >= 2 && b[0] == '{' && b[len(b)-1] == '}' && json.Valid(b)
}

func RepairJSONObject(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "{}"
	}
	if isJSONObjectBytes([]byte(trimmed)) {
		return trimmed
	}
	cleaned := stripMarkdownFence(trimmed)
	start := strings.IndexByte(cleaned, '{')
	if start < 0 {
		return "{}"
	}
	cleaned = cleaned[start:]
	if isJSONObjectBytes([]byte(cleaned)) {
		return cleaned
	}
	repaired := repairTruncatedObject(cleaned)
	if isJSONObjectBytes([]byte(repaired)) {
		return repaired
	}
	return "{}"
}

func stripMarkdownFence(s string) string {
	if !strings.HasPrefix(s, "```") {
		return s
	}
	if nl := strings.IndexByte(s, '\n'); nl >= 0 {
		s = s[nl+1:]
	} else {
		return s
	}
	if end := strings.LastIndex(s, "```"); end >= 0 {
		s = s[:end]
	}
	return strings.TrimSpace(s)
}

type containerPhase uint8

const (
	phaseObjExpectKeyOrEnd containerPhase = iota
	phaseObjAfterKey
	phaseObjExpectValue
	phaseObjAfterValue
	phaseArrExpectValOrEnd
	phaseArrAfterValue
)

type containerFrame struct {
	opener byte
	phase  containerPhase
	keyPos int
}

func repairTruncatedObject(src string) string {
	buf := make([]byte, 0, len(src)+16)
	stack := make([]containerFrame, 0, 8)
	inString := false
	escaped := false
	stringIsKey := false

	i := 0
	for i < len(src) {
		ch := src[i]
		if inString {
			if escaped {
				escaped = false
				if ch == 'u' {
					if i+4 >= len(src) || !isHex4(src[i+1:i+5]) {
						buf = buf[:len(buf)-1]
						break
					}
				}
				buf = append(buf, ch)
				i++
				continue
			}
			if ch == '\\' {
				if i+1 >= len(src) {
					break
				}
				next := src[i+1]
				switch next {
				case '"', '\\', '/', 'b', 'f', 'n', 'r', 't', 'u':
					escaped = true
					buf = append(buf, '\\')
				default:
					buf = append(buf, '\\', '\\')
				}
				i++
				continue
			}
			if ch == '"' {
				inString = false
				buf = append(buf, '"')
				if len(stack) > 0 {
					top := &stack[len(stack)-1]
					switch {
					case stringIsKey:
						top.phase = phaseObjAfterKey
					case top.opener == '{':
						top.phase = phaseObjAfterValue
					default:
						top.phase = phaseArrAfterValue
					}
				}
				stringIsKey = false
				i++
				continue
			}
			if ch < 0x20 {
				switch ch {
				case '\n':
					buf = append(buf, '\\', 'n')
				case '\r':
					buf = append(buf, '\\', 'r')
				case '\t':
					buf = append(buf, '\\', 't')
				default:
					buf = append(buf, fmt.Sprintf("\\u%04x", ch)...)
				}
				i++
				continue
			}
			buf = append(buf, ch)
			i++
			continue
		}

		if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' {
			i++
			continue
		}

		if len(stack) == 0 {
			if ch == '{' {
				buf = append(buf, '{')
				stack = append(stack, containerFrame{opener: '{', phase: phaseObjExpectKeyOrEnd, keyPos: len(buf)})
			}
			i++
			continue
		}

		top := &stack[len(stack)-1]
		switch ch {
		case '"':
			if top.opener == '{' && top.phase == phaseObjExpectKeyOrEnd {
				top.keyPos = len(buf)
				stringIsKey = true
			} else {
				stringIsKey = false
			}
			inString = true
			buf = append(buf, '"')
			i++
		case ':':
			if top.opener == '{' && top.phase == phaseObjAfterKey {
				buf = append(buf, ':')
				top.phase = phaseObjExpectValue
			}
			i++
		case ',':
			if top.opener == '{' && top.phase == phaseObjAfterValue {
				buf = append(buf, ',')
				top.phase = phaseObjExpectKeyOrEnd
				top.keyPos = len(buf)
			} else if top.opener == '[' && top.phase == phaseArrAfterValue {
				buf = append(buf, ',')
				top.phase = phaseArrExpectValOrEnd
			}
			i++
		case '{':
			if top.opener == '{' && top.phase != phaseObjExpectValue {
				i++
				continue
			}
			buf = append(buf, '{')
			if top.opener == '{' {
				top.phase = phaseObjAfterValue
			} else {
				top.phase = phaseArrAfterValue
			}
			stack = append(stack, containerFrame{opener: '{', phase: phaseObjExpectKeyOrEnd, keyPos: len(buf)})
			i++
		case '[':
			if top.opener == '{' && top.phase != phaseObjExpectValue {
				i++
				continue
			}
			buf = append(buf, '[')
			if top.opener == '{' {
				top.phase = phaseObjAfterValue
			} else {
				top.phase = phaseArrAfterValue
			}
			stack = append(stack, containerFrame{opener: '[', phase: phaseArrExpectValOrEnd})
			i++
		case '}':
			if top.opener != '{' {
				return closeRemaining(buf, stack)
			}
			buf = cleanBeforeClose(buf, top)
			buf = append(buf, '}')
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				return string(buf)
			}
			i++
		case ']':
			if top.opener != '[' {
				return closeRemaining(buf, stack)
			}
			buf = cleanBeforeClose(buf, top)
			buf = append(buf, ']')
			stack = stack[:len(stack)-1]
			i++
		default:
			if (top.opener == '{' && top.phase != phaseObjExpectValue) ||
				(top.opener == '[' && top.phase != phaseArrExpectValOrEnd) {
				i++
				continue
			}
			end := scanAtomEnd(src, i)
			atom := repairAtom(src[i:end])
			if atom == "" {
				return closeRemaining(buf, stack)
			}
			buf = append(buf, atom...)
			if top.opener == '{' {
				top.phase = phaseObjAfterValue
			} else {
				top.phase = phaseArrAfterValue
			}
			i = end
		}
	}

	if inString {
		buf = append(buf, '"')
		if len(stack) > 0 {
			top := &stack[len(stack)-1]
			switch {
			case stringIsKey:
				top.phase = phaseObjAfterKey
			case top.opener == '{':
				top.phase = phaseObjAfterValue
			default:
				top.phase = phaseArrAfterValue
			}
		}
	}

	return closeRemaining(buf, stack)
}

func cleanBeforeClose(buf []byte, top *containerFrame) []byte {
	if top.opener == '{' {
		switch top.phase {
		case phaseObjAfterKey:
			buf = buf[:top.keyPos]
		case phaseObjExpectValue:
			buf = append(buf, "null"...)
			top.phase = phaseObjAfterValue
		}
	}
	if len(buf) > 0 && buf[len(buf)-1] == ',' {
		buf = buf[:len(buf)-1]
	}
	return buf
}

func closeRemaining(buf []byte, stack []containerFrame) string {
	for len(stack) > 0 {
		top := &stack[len(stack)-1]
		buf = cleanBeforeClose(buf, top)
		if top.opener == '{' {
			buf = append(buf, '}')
		} else {
			buf = append(buf, ']')
		}
		stack = stack[:len(stack)-1]
	}
	return string(buf)
}

func scanAtomEnd(s string, start int) int {
	i := start
	for i < len(s) {
		switch s[i] {
		case ' ', '\t', '\n', '\r', ',', '}', ']', '{', '[', '"', ':':
			return i
		}
		i++
	}
	return i
}

func repairAtom(raw string) string {
	switch {
	case raw == "true" || raw == "false" || raw == "null":
		return raw
	case isLiteralPrefix(raw, "true"):
		return "true"
	case isLiteralPrefix(raw, "false"):
		return "false"
	case isLiteralPrefix(raw, "null"):
		return "null"
	}
	if json.Valid([]byte(raw)) {
		return raw
	}
	trimmed := strings.TrimRight(raw, ".eE+-")
	if trimmed != "" && json.Valid([]byte(trimmed)) {
		return trimmed
	}
	return "null"
}

func isLiteralPrefix(candidate, literal string) bool {
	return len(candidate) > 0 && len(candidate) <= len(literal) && literal[:len(candidate)] == candidate
}

func isHex4(s string) bool {
	if len(s) != 4 {
		return false
	}
	for i := range 4 {
		c := s[i]
		isDigit := c >= '0' && c <= '9'
		isLower := c >= 'a' && c <= 'f'
		isUpper := c >= 'A' && c <= 'F'
		if !isDigit && !isLower && !isUpper {
			return false
		}
	}
	return true
}
