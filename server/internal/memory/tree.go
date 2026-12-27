package memory

import (
	"cmp"
	stdctx "context"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	pctx "github.com/yosuang/philo/server/internal/context"
	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/store"
)

const (
	WorkingProfilePath = "/memories/working/profile.md"
	SemanticFactsPath  = "/memories/semantic/facts.md"
)

const contextualDocumentSystemPrompt = "Contextual retrieval document summary: return one concise sentence describing this memory file's topic and entities."

func EpisodicDayPath(day time.Time) string {
	if day.IsZero() {
		day = time.Now().UTC()
	}
	return fmt.Sprintf("/memories/episodic/%s.md", day.UTC().Format("2006-01-02"))
}

func SemanticPath(slug string) (string, error) {
	trimmed := strings.TrimSpace(slug)
	trimmed = strings.TrimSuffix(trimmed, ".md")
	if trimmed == "" || strings.Contains(trimmed, "/") {
		return "", fmt.Errorf("%w: invalid semantic slug", domain.ErrInvalidInput)
	}
	return domain.NormalizeMemoryPath("/memories/semantic/" + trimmed + ".md")
}

func ProceduralSkillPath(skill string) (string, error) {
	trimmed := strings.TrimSpace(skill)
	if trimmed == "" || strings.Contains(trimmed, "/") {
		return "", fmt.Errorf("%w: invalid skill name", domain.ErrInvalidInput)
	}
	return domain.NormalizeMemoryPath("/memories/procedural/" + trimmed + "/SKILL.md")
}

type TextSummarizer = pctx.TextSummarizer

type Embedder interface {
	Embed(ctx stdctx.Context, ownerID domain.OwnerID, texts []string) ([][]float32, error)
}

type Reranker interface {
	Rerank(ctx stdctx.Context, ownerID domain.OwnerID, query string, docs []string, topN int) ([]int, error)
}

type Engine struct {
	store      store.Store
	embedder   Embedder
	reranker   Reranker
	summarizer TextSummarizer

	mu      sync.RWMutex
	indices map[vectorIndexKey]*agentVectorIndex
}

func NewEngine(
	st store.Store,
	embedder Embedder,
	reranker Reranker,
	summarizer TextSummarizer,
) *Engine {
	return &Engine{
		store:      st,
		embedder:   embedder,
		reranker:   reranker,
		summarizer: summarizer,
		indices:    make(map[vectorIndexKey]*agentVectorIndex),
	}
}

func (e *Engine) WriteFile(
	ctx stdctx.Context,
	ownerID domain.OwnerID,
	agentID domain.AgentID,
	layer domain.MemoryLayer,
	filePath string,
	content string,
) (domain.MemoryFile, error) {
	return e.writeFileInternal(ctx, ownerID, agentID, layer, filePath, content, "", true)
}

func (e *Engine) writeFileInternal(
	ctx stdctx.Context,
	ownerID domain.OwnerID,
	agentID domain.AgentID,
	layer domain.MemoryLayer,
	filePath string,
	content string,
	explicitDocContext string,
	allowSummarizer bool,
) (domain.MemoryFile, error) {
	if e == nil || e.store == nil {
		return domain.MemoryFile{}, fmt.Errorf("%w: memory store is required", domain.ErrInvalidInput)
	}
	if ownerID == "" || agentID == "" {
		return domain.MemoryFile{}, fmt.Errorf("%w: ownerID and agentID are required", domain.ErrInvalidInput)
	}

	canonicalPath, resolvedLayer, err := resolvePathAndLayer(filePath, layer)
	if err != nil {
		return domain.MemoryFile{}, err
	}

	docContext := sanitizeDocContext(explicitDocContext)
	if docContext == "" && allowSummarizer && e.summarizer != nil && strings.TrimSpace(content) != "" {
		rawSummary, err := e.summarizer.Summarize(ctx, ownerID, contextualDocumentSystemPrompt, content)
		if err != nil {
			return domain.MemoryFile{}, err
		}
		docContext = sanitizeDocContext(rawSummary)
	}

	chunks := buildContextualChunks(ownerID, agentID, canonicalPath, resolvedLayer, content, docContext)
	if len(chunks) > 0 && e.embedder != nil {
		inputs := make([]string, len(chunks))
		for i, ch := range chunks {
			inputs[i] = ch.ContextPrefix + "\n" + ch.Content
		}
		vecs, err := e.embedder.Embed(ctx, ownerID, inputs)
		if err != nil {
			return domain.MemoryFile{}, err
		}
		if len(vecs) != len(chunks) {
			return domain.MemoryFile{}, fmt.Errorf("%w: embedder returned %d vectors for %d chunks", domain.ErrInvalidInput, len(vecs), len(chunks))
		}
		for i, vec := range vecs {
			chunks[i].Embedding = NormalizeL2(vec)
		}
	}

	savedFile, err := e.store.PutMemoryFile(ctx, domain.MemoryFile{
		Path:    canonicalPath,
		OwnerID: ownerID,
		AgentID: agentID,
		Layer:   resolvedLayer,
		Content: content,
	})
	if err != nil {
		return domain.MemoryFile{}, err
	}

	if err := e.store.ReplaceMemoryChunksForFile(ctx, ownerID, agentID, canonicalPath, resolvedLayer, chunks); err != nil {
		e.invalidateAgentIndices(ownerID, agentID)
		return domain.MemoryFile{}, err
	}

	now := savedFile.UpdatedAt
	for i := range chunks {
		chunks[i].UpdatedAt = now
	}
	e.replaceFileInCachedIndices(ownerID, agentID, canonicalPath, chunks)

	return savedFile, nil
}

func (e *Engine) ReadFile(
	ctx stdctx.Context,
	ownerID domain.OwnerID,
	agentID domain.AgentID,
	filePath string,
) (domain.MemoryFile, error) {
	if e == nil || e.store == nil {
		return domain.MemoryFile{}, fmt.Errorf("%w: memory store is required", domain.ErrInvalidInput)
	}
	if ownerID == "" || agentID == "" {
		return domain.MemoryFile{}, fmt.Errorf("%w: ownerID and agentID are required", domain.ErrInvalidInput)
	}
	canonicalPath, err := domain.NormalizeMemoryPath(filePath)
	if err != nil {
		return domain.MemoryFile{}, err
	}
	return e.store.GetMemoryFile(ctx, ownerID, agentID, canonicalPath)
}

func (e *Engine) ListFiles(
	ctx stdctx.Context,
	ownerID domain.OwnerID,
	agentID domain.AgentID,
	layer domain.MemoryLayer,
) ([]domain.MemoryFile, error) {
	if e == nil || e.store == nil {
		return nil, fmt.Errorf("%w: memory store is required", domain.ErrInvalidInput)
	}
	if ownerID == "" || agentID == "" {
		return nil, fmt.Errorf("%w: ownerID and agentID are required", domain.ErrInvalidInput)
	}
	if layer != "" && !store.ValidMemoryLayer(layer) {
		return nil, fmt.Errorf("%w: invalid memory layer %q", domain.ErrInvalidInput, layer)
	}
	return e.store.ListMemoryFiles(ctx, ownerID, agentID, layer)
}

func (e *Engine) DeleteFile(
	ctx stdctx.Context,
	ownerID domain.OwnerID,
	agentID domain.AgentID,
	filePath string,
) error {
	if e == nil || e.store == nil {
		return fmt.Errorf("%w: memory store is required", domain.ErrInvalidInput)
	}
	if ownerID == "" || agentID == "" {
		return fmt.Errorf("%w: ownerID and agentID are required", domain.ErrInvalidInput)
	}
	canonicalPath, err := domain.NormalizeMemoryPath(filePath)
	if err != nil {
		return err
	}
	if err := e.store.DeleteMemoryFile(ctx, ownerID, agentID, canonicalPath); err != nil {
		return err
	}
	e.replaceFileInCachedIndices(ownerID, agentID, canonicalPath, nil)
	return nil
}

func (e *Engine) LoadSkillCatalog(
	ctx stdctx.Context,
	ownerID domain.OwnerID,
	agentID domain.AgentID,
) ([]pctx.SkillMeta, error) {
	files, err := e.ListFiles(ctx, ownerID, agentID, domain.MemoryProcedural)
	if err != nil {
		return nil, err
	}
	catalog := make([]pctx.SkillMeta, 0, len(files))
	for _, f := range files {
		if !strings.HasPrefix(f.Path, "/memories/procedural/") || path.Base(f.Path) != "SKILL.md" {
			continue
		}
		meta, _, err := pctx.ParseSkillFrontmatter(f.Path, f.Content)
		if err != nil {
			return nil, err
		}
		catalog = append(catalog, meta)
	}
	slices.SortFunc(catalog, func(a, b pctx.SkillMeta) int {
		if c := cmp.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return catalog, nil
}

func resolvePathAndLayer(rawPath string, layer domain.MemoryLayer) (string, domain.MemoryLayer, error) {
	canonicalPath, err := domain.NormalizeMemoryPath(rawPath)
	if err != nil {
		return "", "", err
	}
	inferred, hasLayerPrefix := inferLayerFromPath(canonicalPath)
	if layer == "" {
		if !hasLayerPrefix {
			return "", "", fmt.Errorf("%w: memory layer required for path %q", domain.ErrInvalidInput, canonicalPath)
		}
		layer = inferred
	} else if hasLayerPrefix && layer != inferred {
		return "", "", fmt.Errorf("%w: path %q resides in layer %q, not %q", domain.ErrInvalidInput, canonicalPath, inferred, layer)
	}
	if !store.ValidMemoryLayer(layer) {
		return "", "", fmt.Errorf("%w: invalid memory layer %q", domain.ErrInvalidInput, layer)
	}
	return canonicalPath, layer, nil
}

func inferLayerFromPath(canonicalPath string) (domain.MemoryLayer, bool) {
	rel := strings.TrimPrefix(canonicalPath, "/memories/")
	slash := strings.IndexByte(rel, '/')
	if slash <= 0 {
		return "", false
	}
	candidate := domain.MemoryLayer(rel[:slash])
	if !store.ValidMemoryLayer(candidate) {
		return "", false
	}
	return candidate, true
}

func sanitizeDocContext(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
		var obj map[string]any
		if json.Unmarshal([]byte(trimmed), &obj) == nil {
			for _, k := range []string{"documentContext", "context", "summary"} {
				if v, ok := obj[k].(string); ok && strings.TrimSpace(v) != "" {
					trimmed = v
					break
				}
			}
		}
	}
	collapsed := strings.Join(strings.Fields(trimmed), " ")
	if len(collapsed) <= 240 {
		return collapsed
	}
	cut := 240
	for cut > 0 && (collapsed[cut]&0xC0) == 0x80 {
		cut--
	}
	return strings.TrimSpace(collapsed[:cut])
}
