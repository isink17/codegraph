module github.com/isink17/codegraph

go 1.26.0

require (
	github.com/fsnotify/fsnotify v1.9.0
	// Optional sqlite_cgo builds use this CGO driver; the default build remains
	// on modernc.org/sqlite and does not require CGO.
	github.com/mattn/go-sqlite3 v1.14.53
	github.com/smacker/go-tree-sitter v0.0.0-20240827094217-dd81d9e9be82
	github.com/tree-sitter/tree-sitter-php v0.23.12
	golang.org/x/mod v0.41.0
	golang.org/x/sys v0.36.0
	golang.org/x/text v0.42.0
	modernc.org/libc v1.66.10
	modernc.org/sqlite v1.40.1
)

// fsnotify v1.9.0: preserve Windows Close requests consumed by sendError.
replace github.com/fsnotify/fsnotify v1.9.0 => ./third_party/fsnotify

require (
	github.com/dustin/go-humanize v1.0.1 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/mattn/go-isatty v0.0.20 // indirect
	github.com/ncruces/go-strftime v0.1.9 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	golang.org/x/exp v0.0.0-20250620022241-b7579e27df2b // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.11.0 // indirect
)
