//go:build !cgo

package vecstore

// driverName is "" without cgo: DuckDB cannot be linked, Open reports ErrUnavailable and the
// vector leg reads the row store (db.VectorSearch), which returns the same rows, slower.
const driverName = ""
