# COBOL grammar provenance

- Upstream: https://github.com/yutaro-sakamoto/tree-sitter-cobol
- Preserved source snapshot: `7d6e24eb2808608b31b7134977f1c1a1cf2e2377`
- Generated parser ABI: 14
- License: MIT; see `internal/parser/treesitter/cobolgrammar/LICENSE`.

The generated parser and node metadata are vendored so builds do not depend on
a network checkout. The adapter records only declarations and explicit
`COPY`, `PERFORM`, and literal `CALL` evidence; dialect-specific, dynamic, and
ambiguous constructs remain unresolved. The original upstream revision was not
present in the preserved artifact; the snapshot identity above is the
reproducible provenance used here.
