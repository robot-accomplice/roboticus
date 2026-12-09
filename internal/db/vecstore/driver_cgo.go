//go:build cgo

package vecstore

import _ "github.com/duckdb/duckdb-go/v2" // registers the "duckdb" database/sql driver

// driverName is the database/sql driver of the index. DuckDB is C++, so the index exists only in
// cgo builds; a build without cgo has driverName "" and Open reports ErrUnavailable.
const driverName = "duckdb"
