# Bash grammar provenance

Upstream: https://github.com/tree-sitter/tree-sitter-bash
Pinned package: `tree-sitter-bash@0.23.3`, upstream revision `487734f8`, ABI 14.
The generated parser and scanner are copied from the pinned npm artifact; no
runtime npm or network dependency is introduced. License: MIT, Copyright (c)
2017 Max Brunsfeld. The adapter is CGO-only and uses no prebuilt binaries.

The adapter intentionally records only function declarations, command
references, and literal `source`/`.` imports. Shell expansion, aliases,
functions from sourced files, PATH lookup, and runtime dispatch remain unknown.
