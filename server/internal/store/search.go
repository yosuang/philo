package store

import (
	"cmp"
	"encoding/binary"
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/yosuang/philo/server/internal/domain"
)

const rrfConstant = 60.0

func BuildFTS5Query(raw string) string {
	tokens := ExtractQueryTokens(raw)
	if len(tokens) == 0 {
		return ""
	}
	quoted := make([]string, len(tokens))
	for i, tok := range tokens {
		quoted[i] = `"` + strings.ReplaceAll(tok, `"`, `""`) + `"`
	}
	return strings.Join(quoted, " OR ")
}

func ExtractQueryTokens(raw string) []string {
	var tokens []string
	var buf strings.Builder
	flush := func() {
		if buf.Len() > 0 {
			tokens = append(tokens, buf.String())
			buf.Reset()
		}
	}
	for _, r := range raw {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			buf.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	if len(tokens) > 64 {
		tokens = tokens[:64]
	}
	return tokens
}

func FuseRRF(lexical, vector []domain.MemoryChunk, limit int) []domain.ScoredMemoryChunk {
	if limit <= 0 {
		limit = 10
	}
	byID := make(map[domain.MemoryChunkID]*domain.ScoredMemoryChunk, len(lexical)+len(vector))
	order := make([]domain.MemoryChunkID, 0, len(lexical)+len(vector))

	for i, ch := range lexical {
		rank := i + 1
		entry, ok := byID[ch.ID]
		if !ok {
			cp := ch
			entry = &domain.ScoredMemoryChunk{Chunk: cp}
			byID[ch.ID] = entry
			order = append(order, ch.ID)
		}
		entry.LexicalRank = rank
		entry.RRFScore += 1.0 / (rrfConstant + float64(rank))
	}

	for i, ch := range vector {
		rank := i + 1
		entry, ok := byID[ch.ID]
		if !ok {
			cp := ch
			entry = &domain.ScoredMemoryChunk{Chunk: cp}
			byID[ch.ID] = entry
			order = append(order, ch.ID)
		} else if len(entry.Chunk.Embedding) == 0 && len(ch.Embedding) > 0 {
			entry.Chunk.Embedding = ch.Embedding
		}
		entry.VectorRank = rank
		entry.RRFScore += 1.0 / (rrfConstant + float64(rank))
	}

	results := make([]domain.ScoredMemoryChunk, 0, len(order))
	for _, id := range order {
		results = append(results, *byID[id])
	}

	slices.SortFunc(results, func(a, b domain.ScoredMemoryChunk) int {
		if a.RRFScore != b.RRFScore {
			if a.RRFScore > b.RRFScore {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(bestRank(a), bestRank(b)); c != 0 {
			return c
		}
		return cmp.Compare(a.Chunk.ID, b.Chunk.ID)
	})

	if len(results) > limit {
		results = results[:limit]
	}
	return results
}

func bestRank(s domain.ScoredMemoryChunk) int {
	switch {
	case s.LexicalRank == 0:
		return s.VectorRank
	case s.VectorRank == 0:
		return s.LexicalRank
	case s.LexicalRank < s.VectorRank:
		return s.LexicalRank
	default:
		return s.VectorRank
	}
}

func EncodeFloat32LE(vec []float32) []byte {
	if len(vec) == 0 {
		return nil
	}
	buf := make([]byte, len(vec)*4)
	for i, v := range vec {
		binary.LittleEndian.PutUint32(buf[i*4:(i+1)*4], math.Float32bits(v))
	}
	return buf
}

func DecodeFloat32LE(blob []byte) []float32 {
	if len(blob) == 0 || len(blob)%4 != 0 {
		return nil
	}
	n := len(blob) / 4
	out := make([]float32, n)
	for i := range n {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(blob[i*4 : (i+1)*4]))
	}
	return out
}

func VectorNorm(vec []float32) float64 {
	var n0, n1, n2, n3 float64
	i := 0
	for ; i+3 < len(vec); i += 4 {
		v0, v1, v2, v3 := float64(vec[i]), float64(vec[i+1]), float64(vec[i+2]), float64(vec[i+3])
		n0 += v0 * v0
		n1 += v1 * v1
		n2 += v2 * v2
		n3 += v3 * v3
	}
	sum := (n0 + n1) + (n2 + n3)
	for ; i < len(vec); i++ {
		v := float64(vec[i])
		sum += v * v
	}
	if sum <= 0 || math.IsNaN(sum) || math.IsInf(sum, 0) {
		return 0
	}
	return math.Sqrt(sum)
}

func CosineSimilarityFloat32LE(query []float32, queryNorm float64, blob []byte) (float64, bool) {
	n := len(query)
	if n == 0 || queryNorm <= 0 || len(blob) != n*4 {
		return 0, false
	}
	var dot0, dot1, dot2, dot3 float64
	var norm0, norm1, norm2, norm3 float64
	i := 0
	for ; i+3 < n; i += 4 {
		off := i * 4
		v0 := float64(math.Float32frombits(binary.LittleEndian.Uint32(blob[off : off+4])))
		v1 := float64(math.Float32frombits(binary.LittleEndian.Uint32(blob[off+4 : off+8])))
		v2 := float64(math.Float32frombits(binary.LittleEndian.Uint32(blob[off+8 : off+12])))
		v3 := float64(math.Float32frombits(binary.LittleEndian.Uint32(blob[off+12 : off+16])))

		dot0 += float64(query[i]) * v0
		dot1 += float64(query[i+1]) * v1
		dot2 += float64(query[i+2]) * v2
		dot3 += float64(query[i+3]) * v3

		norm0 += v0 * v0
		norm1 += v1 * v1
		norm2 += v2 * v2
		norm3 += v3 * v3
	}
	dot := (dot0 + dot1) + (dot2 + dot3)
	vNormSq := (norm0 + norm1) + (norm2 + norm3)
	for ; i < n; i++ {
		off := i * 4
		v := float64(math.Float32frombits(binary.LittleEndian.Uint32(blob[off : off+4])))
		dot += float64(query[i]) * v
		vNormSq += v * v
	}
	if vNormSq <= 0 || math.IsNaN(vNormSq) || math.IsNaN(dot) || math.IsInf(vNormSq, 0) || math.IsInf(dot, 0) {
		return 0, false
	}
	return dot / (queryNorm * math.Sqrt(vNormSq)), true
}

func ValidMemoryLayer(layer domain.MemoryLayer) bool {
	switch layer {
	case domain.MemoryWorking, domain.MemoryEpisodic, domain.MemorySemantic, domain.MemoryProcedural:
		return true
	default:
		return false
	}
}
