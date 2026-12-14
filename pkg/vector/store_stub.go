//go:build !cgo

// Package vector exposes the same API whether or not cgo is available. This
// file is the no-cgo variant: SQLite and sqlite-vec are C code, so without cgo
// there is no store to talk to and every call reports ErrCgoRequired instead of
// failing to link. CI builds and `make build-nocgo` rely on this.
package vector

// Store is a placeholder in builds without cgo.
type Store struct {
	path string
	dim  int
}

// SearchResult mirrors the cgo implementation so callers compile unchanged.
type SearchResult struct {
	ID       int64          `json:"id"`
	Distance float32        `json:"distance"`
	Metadata map[string]any `json:"metadata"`
}

// Open always fails in builds without cgo.
func Open(path string, dim int) (*Store, error) {
	return nil, ErrCgoRequired
}

// Path returns the path the store would have been opened at.
func (s *Store) Path() string { return s.path }

// Dim returns the dimensionality the store would have been opened with.
func (s *Store) Dim() int { return s.dim }

// Add always fails in builds without cgo.
func (s *Store) Add(vector []float32, metadata map[string]any) (int64, error) {
	return 0, ErrCgoRequired
}

// Search always fails in builds without cgo.
func (s *Store) Search(query []float32, k int) ([]SearchResult, error) {
	return nil, ErrCgoRequired
}

// Close is a no-op in builds without cgo.
func (s *Store) Close() error { return nil }
