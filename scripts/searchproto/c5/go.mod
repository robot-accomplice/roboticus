module searchproto/c5

go 1.25

require (
	github.com/asg017/sqlite-vec-go-bindings v0.1.6
	github.com/ncruces/go-sqlite3 v0.17.1
	github.com/tetratelabs/wazero v1.8.2
)

require (
	github.com/ncruces/julianday v1.0.0 // indirect
	golang.org/x/sys v0.28.0 // indirect
)

// The sqlite-vec v0.1.6 wasm build imports the go_busy_timeout signature of driver v0.19 or later,
// but the bindings module still requires v0.17.1, which fails at load. v0.21.0 is measured.
replace github.com/ncruces/go-sqlite3 => github.com/ncruces/go-sqlite3 v0.21.0
