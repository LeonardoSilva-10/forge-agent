//go:build cgo

// Package vector is Forge's built-in vector store: metadata lives in a plain
// SQLite table and the embeddings live in a sqlite-vec `vec0` virtual table in
// the same database file. Keeping both in one file gives us ACID inserts and a
// single artifact to copy or back up — no side-car index to keep in sync.
//
// The package deliberately has no dependency on the JS runtime: pkg/runtime
// wraps Open/Add/Search in the forge_vector_* builtins.
package vector

import (
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	_ "github.com/mattn/go-sqlite3"

	"github.com/leonardosilva-10/forge-agent/pkg/vector/vec0"
)

// DSN options applied to every store.
//
//   - WAL lets readers proceed while a writer holds the write lock.
//   - busy_timeout makes concurrent writers wait instead of failing with
//     SQLITE_BUSY.
//   - synchronous=NORMAL is the recommended pairing with WAL: it keeps
//     durability across application crashes without an fsync per commit, which
//     is what makes bulk inserts of 100k vectors take seconds, not minutes.
const dsnOptions = "_journal_mode=WAL&_busy_timeout=5000&_synchronous=NORMAL"

// registerExtension installs sqlite-vec as an auto-extension exactly once per
// process. Every SQLite connection opened afterwards loads it, so a pooled
// connection can never silently miss the vec0 module.
var registerExtension = sync.OnceFunc(vec0.Auto)

// chunkSize is the number of vectors vec0 keeps in one on-disk chunk.
//
// sqlite-vec rewrites a chunk's blob on insert, so chunk_size decides how much
// I/O one 6 KiB vector costs at 1536 dimensions. Measured on an i7-1265U with
// 100k vectors (Store.Add, one transaction per row):
//
//	chunk_size=64   42.3 s
//	chunk_size=256  30.4 s   <- shipped
//	chunk_size=512  >120 s
//
// 64 loses to per-chunk overhead, 512+ to write amplification; 256 is the
// sweet spot. Note that this only affects newly created tables: chunk_size is
// baked into vec0's shadow tables at CREATE time.
const chunkSize = 256

// Store is a persistent vector store backed by SQLite.
type Store struct {
	mu     sync.Mutex
	db     *sql.DB
	dim    int
	path   string
	closed bool
	once   sync.Once

	insertDoc *sql.Stmt
	insertVec *sql.Stmt
	search    *sql.Stmt
}

// SearchResult is one row returned by Search. Distance is the sqlite-vec
// distance for the configured metric: with cosine, 0 means identical vectors
// and 2 means opposite ones.
type SearchResult struct {
	ID       int64          `json:"id"`
	Distance float32        `json:"distance"`
	Metadata map[string]any `json:"metadata"`
}

// Open opens (or creates) a vector store at the given path. dim is the
// dimensionality of the vectors, e.g. 1536 for OpenAI's text-embedding-3-small.
// Parent directories are created as needed.
func Open(path string, dim int) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("vector: open: path is empty")
	}
	if dim <= 0 {
		return nil, fmt.Errorf("vector: open: dim must be positive, got %d", dim)
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("vector: open: create %s: %w", dir, err)
		}
	}
	registerExtension()

	db, err := sql.Open("sqlite3", path+"?"+dsnOptions)
	if err != nil {
		return nil, fmt.Errorf("vector: open: %w", err)
	}
	// One connection is enough: every Store method is serialized by s.mu, and
	// a single connection keeps the prepared statements on the same handle.
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("vector: open: ping: %w", err)
	}

	s := &Store{db: db, dim: dim, path: path}
	if err := s.initSchema(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("vector: init schema: %w", err)
	}
	if err := s.prepare(); err != nil {
		_ = db.Close()
		return nil, err
	}
	// Safety net for callers that forget Close; Close clears it.
	runtime.SetFinalizer(s, (*Store).Close)
	return s, nil
}

// Path returns the file the store lives in.
func (s *Store) Path() string { return s.path }

// Dim returns the vector dimensionality the store was opened with.
func (s *Store) Dim() int { return s.dim }

// Add inserts one vector with its metadata and returns the row id. The
// metadata row and the embedding are written in a single transaction, so a
// failure never leaves a document without its vector (or vice versa).
func (s *Store) Add(vector []float32, metadata map[string]any) (int64, error) {
	if len(vector) != s.dim {
		return 0, fmt.Errorf("vector: add: expected %d dimensions, got %d", s.dim, len(vector))
	}
	blob := serializeFloat32(vector)
	if metadata == nil {
		metadata = map[string]any{}
	}
	metaJSON, err := json.Marshal(metadata)
	if err != nil {
		return 0, fmt.Errorf("vector: add: encode metadata: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, ErrClosed
	}

	tx, err := s.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("vector: add: begin: %w", err)
	}
	// Rollback is a no-op once the transaction has been committed.
	defer func() { _ = tx.Rollback() }()

	res, err := tx.Stmt(s.insertDoc).Exec(string(metaJSON))
	if err != nil {
		return 0, fmt.Errorf("vector: insert doc: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("vector: insert doc: last insert id: %w", err)
	}
	if _, err := tx.Stmt(s.insertVec).Exec(id, blob); err != nil {
		return 0, fmt.Errorf("vector: insert vec: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("vector: add: commit: %w", err)
	}
	return id, nil
}

// Search returns the k nearest neighbours of query, closest first.
func (s *Store) Search(query []float32, k int) ([]SearchResult, error) {
	if len(query) != s.dim {
		return nil, fmt.Errorf("vector: search: expected %d dimensions, got %d", s.dim, len(query))
	}
	if k <= 0 {
		return nil, fmt.Errorf("vector: search: k must be positive, got %d", k)
	}
	blob := serializeFloat32(query)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ErrClosed
	}

	// sqlite-vec requires k in the WHERE clause (or a LIMIT) to treat this as
	// a KNN query; without it the query silently degrades to a full scan.
	rows, err := s.search.Query(blob, k)
	if err != nil {
		return nil, fmt.Errorf("vector: search: %w", err)
	}
	defer rows.Close()

	results := make([]SearchResult, 0, k)
	for rows.Next() {
		var (
			id       int64
			distance float64
			metaJSON string
		)
		if err := rows.Scan(&id, &distance, &metaJSON); err != nil {
			return nil, fmt.Errorf("vector: search: scan: %w", err)
		}
		meta := map[string]any{}
		if metaJSON != "" {
			// Metadata was written by us, so a decode error means corruption
			// or a hand-edited row; surface it instead of hiding it.
			if err := json.Unmarshal([]byte(metaJSON), &meta); err != nil {
				return nil, fmt.Errorf("vector: search: decode metadata for row %d: %w", id, err)
			}
		}
		results = append(results, SearchResult{
			ID:       id,
			Distance: float32(distance),
			Metadata: meta,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("vector: search: %w", err)
	}
	return results, nil
}

// Close releases the prepared statements and the database handle. It is safe
// to call more than once.
func (s *Store) Close() error {
	var err error
	s.once.Do(func() {
		s.mu.Lock()
		s.closed = true
		for _, stmt := range []*sql.Stmt{s.insertDoc, s.insertVec, s.search} {
			if stmt != nil {
				if cerr := stmt.Close(); cerr != nil && err == nil {
					err = cerr
				}
			}
		}
		s.mu.Unlock()
		runtime.SetFinalizer(s, nil)
		if cerr := s.db.Close(); cerr != nil {
			err = cerr
		}
	})
	if err != nil {
		return fmt.Errorf("vector: close: %w", err)
	}
	return nil
}

// initSchema creates the metadata table and the vec0 virtual table, and pins
// the vector dimensionality so reopening a store with a different dim fails
// loudly instead of writing mismatched rows.
func (s *Store) initSchema() error {
	_, err := s.db.Exec(fmt.Sprintf(`
		CREATE TABLE IF NOT EXISTS documents (
			rowid    INTEGER PRIMARY KEY,
			metadata TEXT NOT NULL DEFAULT '{}'
		);
		CREATE TABLE IF NOT EXISTS store_meta (
			key   TEXT PRIMARY KEY,
			value TEXT NOT NULL
		);
		CREATE VIRTUAL TABLE IF NOT EXISTS vec_items USING vec0(
			embedding float[%d] distance_metric=cosine,
			chunk_size=%d
		);
	`, s.dim, chunkSize))
	if err != nil {
		return fmt.Errorf("vector: create tables: %w", err)
	}

	var stored string
	err = s.db.QueryRow(`SELECT value FROM store_meta WHERE key = 'dim'`).Scan(&stored)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if _, err := s.db.Exec(`INSERT INTO store_meta (key, value) VALUES ('dim', ?)`, fmt.Sprint(s.dim)); err != nil {
			return fmt.Errorf("vector: record dim: %w", err)
		}
		return nil
	case err != nil:
		return fmt.Errorf("vector: read dim: %w", err)
	}
	if stored != fmt.Sprint(s.dim) {
		return fmt.Errorf("vector: store %s holds %s-dimensional vectors, opened with dim %d", s.path, stored, s.dim)
	}
	return nil
}

// prepare compiles the statements used by Add and Search once, so a bulk
// insert does not re-parse the SQL for every row.
func (s *Store) prepare() error {
	var err error
	if s.insertDoc, err = s.db.Prepare(`INSERT INTO documents (metadata) VALUES (?)`); err != nil {
		return fmt.Errorf("vector: prepare insert doc: %w", err)
	}
	if s.insertVec, err = s.db.Prepare(`INSERT INTO vec_items (rowid, embedding) VALUES (?, ?)`); err != nil {
		return fmt.Errorf("vector: prepare insert vec: %w", err)
	}
	// The KNN constraint has to live in its own subquery: SQLite only turns
	// `MATCH ... AND k = ?` into a KNN scan when the vec0 table is not joined
	// to anything else in the same SELECT. Joining straight onto documents
	// silently degrades to a full scan.
	if s.search, err = s.db.Prepare(`
		SELECT v.rowid, v.distance, d.metadata
		FROM (SELECT rowid, distance FROM vec_items WHERE embedding MATCH ? AND k = ?) v
		JOIN documents d ON d.rowid = v.rowid
		ORDER BY v.distance`); err != nil {
		return fmt.Errorf("vector: prepare search: %w", err)
	}
	return nil
}

// serializeFloat32 encodes a vector as the raw little-endian blob that
// sqlite-vec expects. Vector blobs are fixed-size float32 arrays; no header or
// length prefix is involved.
func serializeFloat32(v []float32) []byte {
	b := make([]byte, len(v)*4)
	for i, f := range v {
		binary.LittleEndian.PutUint32(b[i*4:], math.Float32bits(f))
	}
	return b
}
