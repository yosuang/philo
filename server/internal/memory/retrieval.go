package memory

import (
	"cmp"
	stdctx "context"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/store"
)

const (
	chunkSoftMinChars   = 600
	chunkHardMaxChars   = 900
	maxHydrateChunkRows = 1000000
	parallelScanMinRows = 2048
)

type nativeVectorSearchStore interface {
	HasNativeVectorIndex() bool
}

type vectorIndexKey struct {
	ownerID domain.OwnerID
	agentID domain.AgentID
	dim     int
}

type agentVectorIndex struct {
	dim    int
	chunks []domain.MemoryChunk
	slab   []float32
}

type heapItem struct {
	idx int
	sim float64
}

func (e *Engine) Search(
	ctx stdctx.Context,
	ownerID domain.OwnerID,
	agentID domain.AgentID,
	query string,
	limit int,
) ([]domain.ScoredMemoryChunk, error) {
	if e == nil || e.store == nil {
		return nil, fmt.Errorf("%w: memory store is required", domain.ErrInvalidInput)
	}
	if ownerID == "" || agentID == "" {
		return nil, fmt.Errorf("%w: ownerID and agentID are required", domain.ErrInvalidInput)
	}
	trimmedQuery := strings.TrimSpace(query)
	if trimmedQuery == "" {
		return []domain.ScoredMemoryChunk{}, nil
	}
	if limit <= 0 {
		limit = 10
	}

	var queryVec []float32
	if e.embedder != nil {
		vecs, err := e.embedder.Embed(ctx, ownerID, []string{trimmedQuery})
		if err != nil {
			return nil, err
		}
		if len(vecs) > 0 {
			queryVec = NormalizeL2(vecs[0])
		}
	}

	fetchLimit := limit
	if e.reranker != nil {
		fetchLimit = max(limit*3, 20)
	}

	var candidates []domain.ScoredMemoryChunk
	if len(queryVec) > 0 && store.VectorNorm(queryVec) > 0 && !e.usesNativeStoreVectorIndex() {
		var err error
		candidates, err = e.hybridSearchWithSlab(ctx, ownerID, agentID, trimmedQuery, queryVec, fetchLimit)
		if err != nil {
			return nil, err
		}
	} else {
		var err error
		candidates, err = e.store.SearchMemoryChunks(ctx, ownerID, agentID, trimmedQuery, queryVec, fetchLimit)
		if err != nil {
			return nil, err
		}
	}

	if len(candidates) == 0 {
		return []domain.ScoredMemoryChunk{}, nil
	}

	if e.reranker == nil {
		if len(candidates) > limit {
			candidates = candidates[:limit]
		}
		cloneResultEmbeddings(candidates)
		return candidates, nil
	}

	docs := make([]string, len(candidates))
	for i, c := range candidates {
		if c.Chunk.ContextPrefix != "" {
			docs[i] = c.Chunk.ContextPrefix + "\n" + c.Chunk.Content
		} else {
			docs[i] = c.Chunk.Content
		}
	}

	topN := min(limit, len(candidates))
	order, err := e.reranker.Rerank(ctx, ownerID, trimmedQuery, docs, topN)
	if err != nil {
		return nil, err
	}

	seen := make([]bool, len(candidates))
	reranked := make([]domain.ScoredMemoryChunk, 0, topN)
	for _, idx := range order {
		if idx < 0 || idx >= len(candidates) || seen[idx] {
			continue
		}
		seen[idx] = true
		reranked = append(reranked, candidates[idx])
		if len(reranked) >= limit {
			break
		}
	}
	cloneResultEmbeddings(reranked)
	return reranked, nil
}

func (e *Engine) usesNativeStoreVectorIndex() bool {
	if e == nil || e.store == nil {
		return false
	}
	native, ok := e.store.(nativeVectorSearchStore)
	return ok && native.HasNativeVectorIndex()
}

func cloneResultEmbeddings(results []domain.ScoredMemoryChunk) {
	for i := range results {
		if len(results[i].Chunk.Embedding) > 0 {
			results[i].Chunk.Embedding = slices.Clone(results[i].Chunk.Embedding)
		}
	}
}

func (e *Engine) hybridSearchWithSlab(
	ctx stdctx.Context,
	ownerID domain.OwnerID,
	agentID domain.AgentID,
	query string,
	queryVec []float32,
	fetchLimit int,
) ([]domain.ScoredMemoryChunk, error) {
	candidateLimit := max(fetchLimit*4, 50)

	idx, err := e.getOrHydrateVectorIndex(ctx, ownerID, agentID, len(queryVec))
	if err != nil {
		return nil, err
	}

	lexicalScored, err := e.store.SearchMemoryChunks(ctx, ownerID, agentID, query, nil, candidateLimit)
	if err != nil {
		return nil, err
	}
	lexical := make([]domain.MemoryChunk, len(lexicalScored))
	for i, sc := range lexicalScored {
		lexical[i] = sc.Chunk
	}

	vector := idx.searchTopK(queryVec, candidateLimit)
	if len(lexical) == 0 && len(vector) == 0 {
		return []domain.ScoredMemoryChunk{}, nil
	}
	return store.FuseRRF(lexical, vector, fetchLimit), nil
}

func (e *Engine) getOrHydrateVectorIndex(
	ctx stdctx.Context,
	ownerID domain.OwnerID,
	agentID domain.AgentID,
	dim int,
) (*agentVectorIndex, error) {
	key := vectorIndexKey{ownerID: ownerID, agentID: agentID, dim: dim}

	e.mu.RLock()
	existing := e.indices[key]
	e.mu.RUnlock()
	if existing != nil {
		return existing, nil
	}

	probe := make([]float32, dim)
	probe[0] = 1.0
	scored, err := e.store.SearchMemoryChunks(ctx, ownerID, agentID, "", probe, maxHydrateChunkRows)
	if err != nil {
		return nil, err
	}

	rawChunks := make([]domain.MemoryChunk, len(scored))
	for i, sc := range scored {
		rawChunks[i] = sc.Chunk
	}
	hydrated := newAgentVectorIndex(dim, rawChunks)

	e.mu.Lock()
	if raced := e.indices[key]; raced != nil {
		e.mu.Unlock()
		return raced, nil
	}
	e.indices[key] = hydrated
	e.mu.Unlock()
	return hydrated, nil
}

func (e *Engine) invalidateAgentIndices(ownerID domain.OwnerID, agentID domain.AgentID) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for k := range e.indices {
		if k.ownerID == ownerID && k.agentID == agentID {
			delete(e.indices, k)
		}
	}
}

func (e *Engine) replaceFileInCachedIndices(
	ownerID domain.OwnerID,
	agentID domain.AgentID,
	canonicalPath string,
	newChunks []domain.MemoryChunk,
) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for k, prev := range e.indices {
		if k.ownerID != ownerID || k.agentID != agentID {
			continue
		}
		retained := make([]domain.MemoryChunk, 0, len(prev.chunks)+len(newChunks))
		for _, ch := range prev.chunks {
			if ch.FilePath != canonicalPath {
				retained = append(retained, ch)
			}
		}
		for _, ch := range newChunks {
			if len(ch.Embedding) == k.dim {
				retained = append(retained, ch)
			}
		}
		e.indices[k] = newAgentVectorIndex(k.dim, retained)
	}
}

func newAgentVectorIndex(dim int, src []domain.MemoryChunk) *agentVectorIndex {
	if dim <= 0 || len(src) == 0 {
		return &agentVectorIndex{dim: dim}
	}
	valid := make([]domain.MemoryChunk, 0, len(src))
	for _, ch := range src {
		if len(ch.Embedding) != dim {
			continue
		}
		if store.VectorNorm(ch.Embedding) <= 0 {
			continue
		}
		valid = append(valid, ch)
	}
	slab := make([]float32, len(valid)*dim)
	for i := range valid {
		off := i * dim
		dst := slab[off : off+dim : off+dim]
		normalizeInto(dst, valid[i].Embedding)
		valid[i].Embedding = dst
	}
	return &agentVectorIndex{
		dim:    dim,
		chunks: valid,
		slab:   slab,
	}
}

func normalizeInto(dst, src []float32) {
	norm := store.VectorNorm(src)
	if norm <= 0 {
		clear(dst)
		return
	}
	inv := 1.0 / norm
	for i, v := range src {
		dst[i] = float32(float64(v) * inv)
	}
}

func (idx *agentVectorIndex) searchTopK(queryUnit []float32, k int) []domain.MemoryChunk {
	n := len(idx.chunks)
	if n == 0 || k <= 0 || len(queryUnit) != idx.dim {
		return nil
	}
	targetK := min(k, n)

	workers := 1
	if n >= parallelScanMinRows {
		workers = min(8, max(1, runtime.GOMAXPROCS(0)))
	}

	if workers == 1 {
		heap := idx.scanRangeTopK(queryUnit, 0, n, targetK)
		return idx.finalizeHeap(heap, targetK)
	}

	perWorkerHeaps := make([][]heapItem, workers)
	chunkSpan := (n + workers - 1) / workers
	var wg sync.WaitGroup
	for w := range workers {
		start := w * chunkSpan
		if start >= n {
			break
		}
		end := min(n, start+chunkSpan)
		wg.Add(1)
		go func(slot, lo, hi int) {
			defer wg.Done()
			perWorkerHeaps[slot] = idx.scanRangeTopK(queryUnit, lo, hi, min(targetK, hi-lo))
		}(w, start, end)
	}
	wg.Wait()

	merged := make([]heapItem, 0, targetK)
	for _, h := range perWorkerHeaps {
		for _, item := range h {
			merged = idx.pushTopKHeap(merged, targetK, item)
		}
	}
	return idx.finalizeHeap(merged, targetK)
}

func (idx *agentVectorIndex) scanRangeTopK(queryUnit []float32, start, end, k int) []heapItem {
	dim := idx.dim
	slab := idx.slab
	heap := make([]heapItem, 0, k)
	for i := start; i < end; i++ {
		off := i * dim
		sim := dotFloat32(queryUnit, slab[off:off+dim])
		if len(heap) < k {
			heap = append(heap, heapItem{idx: i, sim: sim})
			if len(heap) == k {
				idx.buildMinHeap(heap)
			}
			continue
		}
		if idx.isBetterCandidate(i, sim, heap[0].idx, heap[0].sim) {
			heap[0] = heapItem{idx: i, sim: sim}
			idx.siftDownMinHeap(heap, 0)
		}
	}
	return heap
}

func (idx *agentVectorIndex) pushTopKHeap(heap []heapItem, k int, candidate heapItem) []heapItem {
	if len(heap) < k {
		heap = append(heap, candidate)
		if len(heap) == k {
			idx.buildMinHeap(heap)
		}
		return heap
	}
	if idx.isBetterCandidate(candidate.idx, candidate.sim, heap[0].idx, heap[0].sim) {
		heap[0] = candidate
		idx.siftDownMinHeap(heap, 0)
	}
	return heap
}

func (idx *agentVectorIndex) finalizeHeap(items []heapItem, k int) []domain.MemoryChunk {
	slices.SortFunc(items, func(a, b heapItem) int {
		if a.sim != b.sim {
			if a.sim > b.sim {
				return -1
			}
			return 1
		}
		return cmp.Compare(idx.chunks[a.idx].ID, idx.chunks[b.idx].ID)
	})
	if len(items) > k {
		items = items[:k]
	}
	out := make([]domain.MemoryChunk, len(items))
	for i, item := range items {
		out[i] = idx.chunks[item.idx]
	}
	return out
}

func (idx *agentVectorIndex) isBetterCandidate(candIdx int, candSim float64, curIdx int, curSim float64) bool {
	if candSim != curSim {
		return candSim > curSim
	}
	return idx.chunks[candIdx].ID < idx.chunks[curIdx].ID
}

func (idx *agentVectorIndex) buildMinHeap(h []heapItem) {
	for i := len(h)/2 - 1; i >= 0; i-- {
		idx.siftDownMinHeap(h, i)
	}
}

func (idx *agentVectorIndex) siftDownMinHeap(h []heapItem, root int) {
	n := len(h)
	for {
		smallest := root
		left := 2*root + 1
		right := left + 1
		if left < n && idx.isBetterCandidate(h[smallest].idx, h[smallest].sim, h[left].idx, h[left].sim) {
			smallest = left
		}
		if right < n && idx.isBetterCandidate(h[smallest].idx, h[smallest].sim, h[right].idx, h[right].sim) {
			smallest = right
		}
		if smallest == root {
			return
		}
		h[root], h[smallest] = h[smallest], h[root]
		root = smallest
	}
}

func dotFloat32(a, b []float32) float64 {
	n := len(a)
	if n == 0 || len(b) < n {
		return 0
	}
	_ = b[n-1]
	var d0, d1, d2, d3, d4, d5, d6, d7 float32
	i := 0
	for ; i+7 < n; i += 8 {
		d0 += a[i] * b[i]
		d1 += a[i+1] * b[i+1]
		d2 += a[i+2] * b[i+2]
		d3 += a[i+3] * b[i+3]
		d4 += a[i+4] * b[i+4]
		d5 += a[i+5] * b[i+5]
		d6 += a[i+6] * b[i+6]
		d7 += a[i+7] * b[i+7]
	}
	sum := ((d0 + d1) + (d2 + d3)) + ((d4 + d5) + (d6 + d7))
	for ; i < n; i++ {
		sum += a[i] * b[i]
	}
	return float64(sum)
}

func NormalizeL2(vec []float32) []float32 {
	if len(vec) == 0 {
		return nil
	}
	out := make([]float32, len(vec))
	normalizeInto(out, vec)
	return out
}

type rawSection struct {
	heading string
	body    string
}

func buildContextualChunks(
	ownerID domain.OwnerID,
	agentID domain.AgentID,
	canonicalPath string,
	layer domain.MemoryLayer,
	content string,
	docContext string,
) []domain.MemoryChunk {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	if strings.TrimSpace(normalized) == "" {
		return []domain.MemoryChunk{}
	}

	sections := splitMarkdownSections(normalized)
	var chunks []domain.MemoryChunk
	chunkIdx := 0

	for _, sec := range sections {
		pieces := splitSectionIntoChunks(sec.body, chunkSoftMinChars, chunkHardMaxChars)
		prefix := formatContextPrefix(canonicalPath, layer, sec.heading, docContext)
		for _, piece := range pieces {
			trimmed := strings.TrimSpace(piece)
			if trimmed == "" {
				continue
			}
			chunks = append(chunks, domain.MemoryChunk{
				ID:            domain.MemoryChunkID(uuid.NewString()),
				OwnerID:       ownerID,
				AgentID:       agentID,
				FilePath:      canonicalPath,
				Layer:         layer,
				ChunkIndex:    chunkIdx,
				ContextPrefix: prefix,
				Content:       trimmed,
			})
			chunkIdx++
		}
	}
	return chunks
}

func formatContextPrefix(filePath string, layer domain.MemoryLayer, heading string, docContext string) string {
	section := strings.TrimSpace(heading)
	if section == "" {
		section = "root"
	}
	base := fmt.Sprintf("[file: %s | layer: %s | section: %s]", filePath, layer, section)
	if docContext == "" {
		return base
	}
	return base + " " + docContext
}

func splitMarkdownSections(doc string) []rawSection {
	lines := strings.Split(doc, "\n")
	var sections []rawSection
	currentHeading := "root"
	var buf strings.Builder
	inFence := false

	flush := func() {
		text := strings.TrimSpace(buf.String())
		if text != "" {
			sections = append(sections, rawSection{
				heading: currentHeading,
				body:    text,
			})
		}
		buf.Reset()
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
		}
		if !inFence {
			if heading, ok := parseATXHeading(trimmed); ok {
				flush()
				currentHeading = heading
			}
		}
		if buf.Len() > 0 {
			buf.WriteByte('\n')
		}
		buf.WriteString(line)
	}
	flush()
	return sections
}

func parseATXHeading(trimmedLine string) (string, bool) {
	if !strings.HasPrefix(trimmedLine, "#") {
		return "", false
	}
	hashes := 0
	for hashes < len(trimmedLine) && trimmedLine[hashes] == '#' {
		hashes++
	}
	if hashes == 0 || hashes > 6 || hashes >= len(trimmedLine) || trimmedLine[hashes] != ' ' {
		return "", false
	}
	title := strings.TrimSpace(strings.TrimRight(trimmedLine[hashes:], "# "))
	if title == "" {
		return "", false
	}
	return title, true
}

func splitSectionIntoChunks(body string, softMin int, hardMax int) []string {
	paragraphs := splitParagraphs(body)
	var out []string
	var current strings.Builder

	flush := func() {
		if current.Len() > 0 {
			t := strings.TrimSpace(current.String())
			if t != "" {
				out = append(out, t)
			}
			current.Reset()
		}
	}

	for _, para := range paragraphs {
		if len(para) > hardMax {
			if current.Len() >= softMin {
				flush()
			}
			subPieces := splitOversizedBlock(para, hardMax)
			for _, sp := range subPieces {
				switch {
				case current.Len() == 0:
					current.WriteString(sp)
				case current.Len()+1+len(sp) <= hardMax:
					current.WriteByte('\n')
					current.WriteString(sp)
				default:
					flush()
					current.WriteString(sp)
				}
			}
			continue
		}

		if current.Len() == 0 {
			current.WriteString(para)
			continue
		}
		if current.Len()+2+len(para) <= hardMax {
			current.WriteString("\n\n")
			current.WriteString(para)
			continue
		}
		flush()
		current.WriteString(para)
	}
	flush()
	return out
}

func splitParagraphs(s string) []string {
	rawBlocks := strings.Split(s, "\n\n")
	out := make([]string, 0, len(rawBlocks))
	for _, blk := range rawBlocks {
		t := strings.TrimSpace(blk)
		if t != "" {
			out = append(out, t)
		}
	}
	return out
}

func splitOversizedBlock(block string, hardMax int) []string {
	var out []string
	var current strings.Builder

	flush := func() {
		if current.Len() > 0 {
			t := strings.TrimSpace(current.String())
			if t != "" {
				out = append(out, t)
			}
			current.Reset()
		}
	}

	for _, line := range strings.Split(block, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if len(line) > hardMax {
			flush()
			out = append(out, splitLongLine(line, hardMax)...)
			continue
		}
		switch {
		case current.Len() == 0:
			current.WriteString(line)
		case current.Len()+1+len(line) <= hardMax:
			current.WriteByte('\n')
			current.WriteString(line)
		default:
			flush()
			current.WriteString(line)
		}
	}
	flush()
	return out
}

func splitLongLine(line string, hardMax int) []string {
	var pieces []string
	remaining := strings.TrimSpace(line)
	for len(remaining) > hardMax {
		cut := findNaturalBreak(remaining, hardMax)
		piece := strings.TrimSpace(remaining[:cut])
		if piece != "" {
			pieces = append(pieces, piece)
		}
		remaining = strings.TrimSpace(remaining[cut:])
	}
	if remaining != "" {
		pieces = append(pieces, remaining)
	}
	return pieces
}

func findNaturalBreak(s string, hardMax int) int {
	limit := min(hardMax, len(s))
	for limit > 0 && !utf8.RuneStart(s[limit]) && limit < len(s) {
		limit--
	}
	minFloor := limit / 2
	for _, sep := range []string{". ", "! ", "? ", "; ", ", ", " "} {
		if idx := strings.LastIndex(s[:limit], sep); idx >= minFloor {
			return idx + len(sep)
		}
	}
	if limit <= 0 {
		_, width := utf8.DecodeRuneInString(s)
		return max(1, width)
	}
	return limit
}
