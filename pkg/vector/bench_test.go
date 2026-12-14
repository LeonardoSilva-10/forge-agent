//go:build cgo

package vector

import (
	"math/rand"
	"path/filepath"
	"testing"
)

// benchVectors returns n distinct 1536-dimensional vectors, generated the way
// the agent benchmarks do it (uniform [0,1)).
func benchVectors(n, dim int) [][]float32 {
	rng := rand.New(rand.NewSource(42))
	out := make([][]float32, n)
	for i := range out {
		v := make([]float32, dim)
		for j := range v {
			v[j] = rng.Float32()
		}
		out[i] = v
	}
	return out
}

// BenchmarkAdd measures one transaction per vector, which is what
// forge_vector_add does.
func BenchmarkAdd(b *testing.B) {
	const dim = 1536
	store, err := Open(filepath.Join(b.TempDir(), "bench.sqlite"), dim)
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer store.Close()

	vecs := benchVectors(b.N, dim)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := store.Add(vecs[i], map[string]any{"id": i}); err != nil {
			b.Fatalf("Add: %v", err)
		}
	}
}

// BenchmarkSearch measures a top-10 KNN query against a 1000-row store.
func BenchmarkSearch(b *testing.B) {
	const dim = 1536
	store, err := Open(filepath.Join(b.TempDir(), "bench.sqlite"), dim)
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer store.Close()

	vecs := benchVectors(1000, dim)
	for i, v := range vecs {
		if _, err := store.Add(v, map[string]any{"id": i}); err != nil {
			b.Fatalf("Add: %v", err)
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := store.Search(vecs[i%len(vecs)], 10); err != nil {
			b.Fatalf("Search: %v", err)
		}
	}
}
