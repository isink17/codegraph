# Pascal grammar provenance

- Upstream: https://github.com/Isopod/tree-sitter-pascal
- Pinned commit: `3a274dce7346b7d5e3238ff7450e0a45c0701d78`
- Generated parser ABI: 14
- License: MIT; see `LICENSE`.

The parser and node metadata are vendored so builds do not depend on a network
checkout. The adapter uses a bounded Pascal/Delphi declaration and call model;
dialect-specific or dynamic constructs remain unresolved.
