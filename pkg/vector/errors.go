package vector

import "errors"

// ErrClosed is returned when the store has been closed.
var ErrClosed = errors.New("vector: store closed")

// ErrCgoRequired is returned by builds compiled with CGO_ENABLED=0. SQLite and
// sqlite-vec are C libraries, so the vector store only exists in cgo builds.
var ErrCgoRequired = errors.New("vector: built without cgo; the vector store needs a cgo build")
