# CFML grammar provenance

- Upstream: https://github.com/cfmleditor/tree-sitter-cfml
- Pinned commit: `455a4420b804570eaee1c14aee4324c49901d105`
- Generated with: `tree-sitter-cli@0.24.7`
- Generated parser ABI: 14
- License: MIT; see the vendored upstream `LICENSE`.

The tag, script, and query grammar sources are vendored with generated ABI-14
artifacts. CodeGraph records bounded declarations, literal includes, and call
syntax references; dynamic includes, runtime dispatch, inheritance, and
expression-driven relationships remain unresolved.
