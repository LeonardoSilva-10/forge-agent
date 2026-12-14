//go:build cgo

package vector

import (
	"path/filepath"
	"testing"
)

// openTemp opens a 4-dimensional store in the test's temp directory.
func openTemp(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "vectors.sqlite"), 4)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestOpenCreatesSchemaAndExtension(t *testing.T) {
	s := openTemp(t)

	var vecVersion, journal string
	if err := s.db.QueryRow("SELECT vec_version()").Scan(&vecVersion); err != nil {
		t.Fatalf("vec_version(): %v", err)
	}
	if vecVersion == "" {
		t.Fatal("vec_version() returned an empty string: extension not loaded")
	}
	if err := s.db.QueryRow("PRAGMA journal_mode").Scan(&journal); err != nil {
		t.Fatalf("PRAGMA journal_mode: %v", err)
	}
	if journal != "wal" {
		t.Fatalf("journal_mode = %q, want wal", journal)
	}
}

func TestAddAndSearchCosineOrder(t *testing.T) {
	s := openTemp(t)

	docs := []struct {
		vec  []float32
		text string
	}{
		{[]float32{1, 0, 0, 0}, "exact"},
		{[]float32{1, 1, 0, 0}, "near"},
		{[]float32{0, 1, 0, 0}, "orthogonal"},
		{[]float32{-1, 0, 0, 0}, "opposite"},
	}
	for i, d := range docs {
		id, err := s.Add(d.vec, map[string]any{"text": d.text, "index": i})
		if err != nil {
			t.Fatalf("Add(%s): %v", d.text, err)
		}
		if id != int64(i+1) {
			t.Fatalf("Add(%s) id = %d, want %d", d.text, id, i+1)
		}
	}

	got, err := s.Search([]float32{1, 0, 0, 0}, 3)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("Search returned %d results, want 3", len(got))
	}
	wantOrder := []string{"exact", "near", "orthogonal"}
	for i, want := range wantOrder {
		if got[i].Metadata["text"] != want {
			t.Fatalf("result %d = %v, want %q", i, got[i].Metadata["text"], want)
		}
	}
	// Cosine distance is 1 - similarity: identical vectors are ~0.
	if got[0].Distance > 0.001 {
		t.Fatalf("distance to identical vector = %f, want ~0", got[0].Distance)
	}
	if got[2].Distance < 0.999 || got[2].Distance > 1.001 {
		t.Fatalf("distance to orthogonal vector = %f, want ~1", got[2].Distance)
	}
	// Metadata values survive the JSON round-trip as float64.
	if got[0].Metadata["index"] != float64(0) {
		t.Fatalf("metadata index = %v (%T), want 0", got[0].Metadata["index"], got[0].Metadata["index"])
	}
}

func TestSearchPersistsAcrossReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vectors.sqlite")
	s, err := Open(path, 4)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := s.Add([]float32{0, 0, 1, 0}, map[string]any{"text": "persisted"}); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := Open(path, 4)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()

	got, err := reopened.Search([]float32{0, 0, 1, 0}, 1)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(got) != 1 || got[0].Metadata["text"] != "persisted" {
		t.Fatalf("Search after reopen = %+v", got)
	}
}

func TestAddRejectsWrongDimension(t *testing.T) {
	s := openTemp(t)
	if _, err := s.Add([]float32{1, 2, 3}, map[string]any{}); err == nil {
		t.Fatal("Add with 3 dims succeeded, want error")
	}
	if _, err := s.Search([]float32{1, 2, 3, 4, 5}, 1); err == nil {
		t.Fatal("Search with 5 dims succeeded, want error")
	}
}

func TestOpenRejectsChangedDimension(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vectors.sqlite")
	s, err := Open(path, 4)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := s.Add([]float32{1, 0, 0, 0}, nil); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := Open(path, 8); err == nil {
		t.Fatal("Open with a different dim succeeded, want error")
	}
}

func TestOpenRejectsBadArguments(t *testing.T) {
	if _, err := Open("", 4); err == nil {
		t.Fatal("Open with empty path succeeded, want error")
	}
	if _, err := Open(filepath.Join(t.TempDir(), "x.sqlite"), 0); err == nil {
		t.Fatal("Open with dim 0 succeeded, want error")
	}
}

func TestCloseIsIdempotentAndRejectsUseAfterClose(t *testing.T) {
	s := openTemp(t)
	if err := s.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := s.Add([]float32{1, 0, 0, 0}, nil); err == nil {
		t.Fatal("Add after Close succeeded, want error")
	}
	if _, err := s.Search([]float32{1, 0, 0, 0}, 1); err == nil {
		t.Fatal("Search after Close succeeded, want error")
	}
}
