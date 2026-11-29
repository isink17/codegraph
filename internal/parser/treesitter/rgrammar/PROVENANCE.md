# Provenance

Generated parser from `r-lib/tree-sitter-r` at pinned commit
`58a22794466c0fc15b0d3b40531db751593721e8` (`main`). The upstream license is
MIT and is copied as `LICENSE`. The generated parser reports ABI 14, accepted
by the current go-tree-sitter runtime.

| File | SHA-256 |
|---|---|
| `parser.c` | `43ec2413de8aec823c76e6994991fe07d9877e019ab2e1892534a76ce81a0771` |
| `scanner.c` | `e99e003ab8b0463dee975432b6f9f7e39cd75eb0047989f064fdf57927fa8e9d` |
| `LICENSE` | `de2e49529f03d573bc3fa229dc83acfe22c63a5ad1766b289563edfd45b72dea` |

The source grammar and upstream corpus were inspected at this commit before
vendoring. The upstream package declares `tree-sitter-cli` `^0.24.7`; the
refresh command is pinned to `npx --yes tree-sitter-cli@0.24.7 generate
--abi 14`. Generated artifacts must be checked for ABI 14 before refresh.
