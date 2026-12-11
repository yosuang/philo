package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"

	"charm.land/catwalk/v3/pkg/catwalk"
	"charm.land/catwalk/v3/pkg/embedded"
	"github.com/yosuang/philo/server/internal/domain"
)

type catwalkIndex struct {
	byID   map[string]domain.ModelCapabilities
	keys   []string
}

var loadCatwalkIndex = sync.OnceValue(func() *catwalkIndex {
	providers := embedded.GetAll()
	byID := make(map[string]domain.ModelCapabilities, 256)
	for _, p := range providers {
		for _, m := range p.Models {
			caps := catwalkModelToCapabilities(m)
			normID := normalizeModelLookupKey(m.ID)
			if normID == "" {
				continue
			}
			if existing, ok := byID[normID]; !ok || caps.ContextWindow > existing.ContextWindow {
				byID[normID] = caps
			}
			if slash := strings.LastIndexByte(normID, '/'); slash >= 0 && slash+1 < len(normID) {
				shortID := normID[slash+1:]
				if _, exists := byID[shortID]; !exists {
					byID[shortID] = caps
				}
			}
		}
	}
	keys := make([]string, 0, len(byID))
	for k := range byID {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b string) int {
		if len(a) != len(b) {
			return len(b) - len(a)
		}
		return strings.Compare(a, b)
	})
	return &catwalkIndex{byID: byID, keys: keys}
})

func catwalkModelToCapabilities(m catwalk.Model) domain.ModelCapabilities {
	levels := m.ReasoningEffortLevels()
	if len(levels) == 0 && m.CanReason() {
		levels = []string{"low", "medium", "high"}
	}
	kind := inferModelKind(m.ID)
	return domain.ModelCapabilities{
		ContextWindow:   int(m.ContextWindow),
		MaxOutputTokens: int(m.DefaultMaxTokens),
		SupportsVision:  m.Capabilities.Vision,
		SupportsTools:   kind == "chat",
		ReasoningLevels: slices.Clone(levels),
		Kind:            kind,
	}
}

func normalizeModelLookupKey(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}

func stripDateSuffix(id string) string {
	if len(id) > 9 && id[len(id)-9] == '-' && isAllDigits(id[len(id)-8:]) {
		return id[:len(id)-9]
	}
	if len(id) > 11 && id[len(id)-11] == '-' && id[len(id)-6] == '-' && id[len(id)-3] == '-' &&
		isAllDigits(id[len(id)-10:len(id)-6]) &&
		isAllDigits(id[len(id)-5:len(id)-3]) &&
		isAllDigits(id[len(id)-2:]) {
		return id[:len(id)-11]
	}
	return strings.TrimSuffix(id, "-latest")
}

func isAllDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

func lookupCatwalkCapabilities(modelID string) (domain.ModelCapabilities, bool) {
	idx := loadCatwalkIndex()
	key := normalizeModelLookupKey(modelID)
	if key == "" {
		return domain.ModelCapabilities{}, false
	}
	candidates := []string{key}
	if slash := strings.LastIndexByte(key, '/'); slash >= 0 && slash+1 < len(key) {
		candidates = append(candidates, key[slash+1:])
	}
	for _, cand := range candidates {
		if caps, ok := idx.byID[cand]; ok {
			return cloneCapabilities(caps), true
		}
		stripped := stripDateSuffix(cand)
		if stripped != cand {
			if caps, ok := idx.byID[stripped]; ok {
				return cloneCapabilities(caps), true
			}
			if caps, ok := idx.byID[stripped+"-latest"]; ok {
				return cloneCapabilities(caps), true
			}
		}
		for _, k := range idx.keys {
			if strings.HasPrefix(cand, k+"-") || (stripped != cand && strings.HasPrefix(k, stripped+"-")) {
				return cloneCapabilities(idx.byID[k]), true
			}
		}
	}
	return domain.ModelCapabilities{}, false
}

func cloneCapabilities(c domain.ModelCapabilities) domain.ModelCapabilities {
	c.ReasoningLevels = slices.Clone(c.ReasoningLevels)
	return c
}

func inferModelKind(modelID string) string {
	lower := strings.ToLower(modelID)
	switch {
	case strings.Contains(lower, "embed"):
		return "embedding"
	case strings.Contains(lower, "rerank"):
		return "rerank"
	default:
		return "chat"
	}
}

func ResolveCapabilities(modelID string, discovered *domain.ModelCapabilities) domain.ModelCapabilities {
	return resolveCapabilitiesWithPresence(modelID, discovered, false, false)
}

func (c *Client) ResolveCapabilities(modelID string, discovered *domain.ModelCapabilities) domain.ModelCapabilities {
	return ResolveCapabilities(modelID, discovered)
}

func resolveCapabilitiesWithPresence(
	modelID string,
	discovered *domain.ModelCapabilities,
	visionExplicit bool,
	toolsExplicit bool,
) domain.ModelCapabilities {
	fallback, hasFallback := lookupCatwalkCapabilities(modelID)
	var out domain.ModelCapabilities
	if discovered != nil {
		out = cloneCapabilities(*discovered)
	}
	if out.ContextWindow <= 0 && hasFallback {
		out.ContextWindow = fallback.ContextWindow
	}
	if out.MaxOutputTokens <= 0 && hasFallback {
		out.MaxOutputTokens = fallback.MaxOutputTokens
	}
	if !out.SupportsVision && !visionExplicit && hasFallback {
		out.SupportsVision = fallback.SupportsVision
	}
	if len(out.ReasoningLevels) == 0 && hasFallback && len(fallback.ReasoningLevels) > 0 {
		out.ReasoningLevels = slices.Clone(fallback.ReasoningLevels)
	}
	if out.Kind == "" {
		if hasFallback && fallback.Kind != "" {
			out.Kind = fallback.Kind
		} else {
			out.Kind = inferModelKind(modelID)
		}
	}
	if !out.SupportsTools && !toolsExplicit {
		if hasFallback {
			out.SupportsTools = fallback.SupportsTools
		} else if out.Kind == "chat" {
			out.SupportsTools = true
		}
	}
	return out
}

type wireModelsListResponse struct {
	Data []wireModelEntry `json:"data"`
}

type wireModelEntry struct {
	ID                       string          `json:"id"`
	DisplayName              string          `json:"display_name"`
	Name                     string          `json:"name"`
	OwnedBy                  string          `json:"owned_by"`
	ContextWindow            int             `json:"context_window"`
	ContextLength            int             `json:"context_length"`
	MaxOutputTokens          int             `json:"max_output_tokens"`
	ReasoningLevels          json.RawMessage `json:"reasoning_levels"`
	SupportedReasoningLevels json.RawMessage `json:"supported_reasoning_levels"`
	Modalities               json.RawMessage `json:"modalities"`
	SupportsVision           *bool           `json:"supports_vision"`
	SupportsTools            *bool           `json:"supports_tools"`
	ToolCall                 *bool           `json:"tool_call"`
	Kind                     string          `json:"kind"`
}

func (c *Client) ListModels(ctx context.Context, ep domain.ModelEndpoint) ([]DiscoveredModel, error) {
	hc, err := c.httpClientForEndpoint(ctx, ep, "", authModeCatalog)
	if err != nil {
		return nil, err
	}
	v1URL, err := normalizeOpenAIV1URL(ep.BaseURL, ep.AllowPlainHTTP)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v1URL+"models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("list models http %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var parsed wireModelsListResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode models list: %w", err)
	}
	out := make([]DiscoveredModel, 0, len(parsed.Data))
	for _, entry := range parsed.Data {
		id := strings.TrimSpace(entry.ID)
		if id == "" {
			continue
		}
		display := strings.TrimSpace(entry.DisplayName)
		if display == "" {
			display = strings.TrimSpace(entry.Name)
		}
		if display == "" {
			display = id
		}
		ctxWin := entry.ContextWindow
		if ctxWin <= 0 {
			ctxWin = entry.ContextLength
		}
		levels := parseReasoningLevels(entry.ReasoningLevels)
		if len(levels) == 0 {
			levels = parseReasoningLevels(entry.SupportedReasoningLevels)
		}
		modalVision, hasModalities := parseModalitiesVision(entry.Modalities)
		visionExplicit := entry.SupportsVision != nil || hasModalities
		supportsVision := modalVision
		if entry.SupportsVision != nil {
			supportsVision = *entry.SupportsVision
		}
		toolsExplicit := entry.SupportsTools != nil || entry.ToolCall != nil
		supportsTools := false
		if entry.SupportsTools != nil {
			supportsTools = *entry.SupportsTools
		} else if entry.ToolCall != nil {
			supportsTools = *entry.ToolCall
		}
		rawCaps := domain.ModelCapabilities{
			ContextWindow:   ctxWin,
			MaxOutputTokens: entry.MaxOutputTokens,
			SupportsVision:  supportsVision,
			SupportsTools:   supportsTools,
			ReasoningLevels: levels,
			Kind:            strings.TrimSpace(entry.Kind),
		}
		caps := resolveCapabilitiesWithPresence(id, &rawCaps, visionExplicit, toolsExplicit)
		out = append(out, DiscoveredModel{
			ID:           id,
			DisplayName:  display,
			OwnedBy:      strings.TrimSpace(entry.OwnedBy),
			Capabilities: caps,
		})
	}
	return out, nil
}

func parseReasoningLevels(raw json.RawMessage) []string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		out := make([]string, 0, len(list))
		for _, item := range list {
			if s := strings.TrimSpace(item); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	var objs []struct {
		Effort string `json:"effort"`
		Level  string `json:"level"`
		ID     string `json:"id"`
	}
	if json.Unmarshal(raw, &objs) == nil {
		out := make([]string, 0, len(objs))
		for _, item := range objs {
			s := strings.TrimSpace(item.Effort)
			if s == "" {
				s = strings.TrimSpace(item.Level)
			}
			if s == "" {
				s = strings.TrimSpace(item.ID)
			}
			if s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func parseModalitiesVision(raw json.RawMessage) (supportsVision bool, present bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return false, false
	}
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		return sliceHasVisionModality(list), true
	}
	var obj struct {
		Input  []string `json:"input"`
		Output []string `json:"output"`
	}
	if json.Unmarshal(raw, &obj) == nil && (len(obj.Input) > 0 || len(obj.Output) > 0) {
		return sliceHasVisionModality(obj.Input), true
	}
	return false, false
}

func sliceHasVisionModality(mods []string) bool {
	for _, m := range mods {
		switch strings.ToLower(strings.TrimSpace(m)) {
		case "image", "images", "vision", "video", "multimodal":
			return true
		}
	}
	return false
}
