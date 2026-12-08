package store

import (
	"math"
	"testing"

	"github.com/yosuang/philo/server/internal/domain"
)

func TestBuildFTS5QueryEscapesOperators(t *testing.T) {
	if got := BuildFTS5Query("   *** ::: () ???   "); got != "" {
		t.Fatalf("BuildFTS5Query(punct) = %q, want empty", got)
	}
	got := BuildFTS5Query(`"hello" * NEAR/3 (world OR test):col`)
	want := `"hello" OR "NEAR" OR "3" OR "world" OR "OR" OR "test" OR "col"`
	if got != want {
		t.Fatalf("BuildFTS5Query = %q, want %q", got, want)
	}
}

func TestCosineSimilarityUnrolledAndTail(t *testing.T) {
	q := []float32{1, 2, 3, 4, 5, 6, 7}
	blob := EncodeFloat32LE(q)
	sim, ok := CosineSimilarityFloat32LE(q, VectorNorm(q), blob)
	if !ok || math.Abs(sim-1.0) > 1e-6 {
		t.Fatalf("self similarity = (%v, %v), want (1.0, true)", sim, ok)
	}
	ortho := EncodeFloat32LE([]float32{1, 0, 0, 0, 0})
	simOrtho, ok := CosineSimilarityFloat32LE([]float32{0, 1, 0, 0, 0}, 1.0, ortho)
	if !ok || math.Abs(simOrtho) > 1e-6 {
		t.Fatalf("orthogonal similarity = (%v, %v), want (0.0, true)", simOrtho, ok)
	}
	if _, ok := CosineSimilarityFloat32LE([]float32{1, 0}, 1.0, EncodeFloat32LE([]float32{0, 0})); ok {
		t.Fatal("zero vector should return ok=false")
	}
}

func TestFuseRRF(t *testing.T) {
	lex := []domain.MemoryChunk{{ID: "a"}, {ID: "b"}}
	vec := []domain.MemoryChunk{{ID: "b"}, {ID: "c"}}
	fused := FuseRRF(lex, vec, 2)
	if len(fused) != 2 || fused[0].Chunk.ID != "b" {
		t.Fatalf("unexpected fused top result: %+v", fused)
	}
	wantB := 1.0/62.0 + 1.0/61.0
	if math.Abs(fused[0].RRFScore-wantB) > 1e-9 {
		t.Fatalf("RRFScore = %v, want %v", fused[0].RRFScore, wantB)
	}
}
