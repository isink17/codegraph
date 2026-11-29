# Objective-C grammar provenance

- Upstream: `https://github.com/tree-sitter-grammars/tree-sitter-objc`
- Pinned commit: `181a81b8f23a2d593e7ab4259981f50122909fda`
- Generated parser ABI: 14
- Generator: `tree-sitter-cli@0.24.5`
- License: MIT; see `LICENSE`.

`parser.c` and the generated node metadata are vendored so builds do not
depend on a network checkout. The adapter intentionally leaves dynamic
dispatch and ambiguous Objective-C selectors unresolved.
