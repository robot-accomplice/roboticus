//go:build !cgo

package vecstore

import (
	"context"
	"errors"
	"testing"
)

// WHY. A build without cgo cannot link DuckDB. Open must say so with ErrUnavailable, so the
// daemon keeps the row-store vector leg (same rows, slower) and logs why, instead of failing.
func TestOpen_WithoutCgoIsUnavailable(t *testing.T) {
	if _, err := Open(context.Background(), t.TempDir()+"/x.duckdb", nil, "s"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("want ErrUnavailable without cgo, got %v", err)
	}
}
