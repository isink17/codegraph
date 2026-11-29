# Pascal grammar provenance

The CGO Pascal adapter uses the vendored `Isopod/tree-sitter-pascal` grammar
at commit `3a274dce7346b7d5e3238ff7450e0a45c0701d78`, generated for parser ABI
14 and licensed MIT. The pin, hashes, and refresh procedure are recorded in
`internal/parser/treesitter/pascalgrammar/PROVENANCE.md`.

The adapter accepts `.pas`, `.dpr`, `.dpk`, and `.lpr`. It extracts bounded
type, class, interface, enum, procedure/function, import, and direct-call
syntax evidence. It does not interpret dialect-specific dynamic dispatch or
`.dfm`/`.fmx` forms, and unresolved syntax is intentionally left unresolved.
Without CGO, Pascal is reported as unavailable.
