# Luau grammar provenance

Upstream: https://github.com/tree-sitter-grammars/tree-sitter-luau
Exact revision: a8914d6c1fc5131f8e1c13f769fa704c9f5eb02f
Upstream package version: 1.2.0. Files are copied unmodified, not regenerated.
License: MIT, Copyright (c) 2023 Amaan Qureshi (LICENSE).
The grammar extends @muniftanjim/tree-sitter-lua 0.0.19, pinned in the
upstream package-lock.json (including npm integrity). Its MIT license is
copied from that exact npm tarball as LUA_LICENSE.md. The downloaded archive's
SHA-512 was verified against the lockfile integrity before extracting it.

Generated parser.c declares LANGUAGE_VERSION 14. This matches the pinned
smacker/go-tree-sitter runtime (dd81d9e9be82). The upstream development
constraint is tree-sitter-cli ^0.24.5; this does not establish the precise
CLI executable used to produce the checked-in C. We ship those exact C bytes
instead of claiming an unverified generator version.

Go compiles parser.c and scanner.c directly with CGO through binding.go;
there are no downloaded binaries, npm install hooks, node, C++, or generator
requirements at build or runtime. The scanner allocates its Scanner with
calloc per parser and frees it in destroy; no mutable global scanner state.
The adapter closes both its parser and tree deterministically.

Refresh by downloading each upstream file at the exact commit above (src/
is removed in local filenames), checking these SHA-256 hashes and ABI,
reviewing scanner allocation and dependencies, and running the adapter tests.
Do not regenerate silently or accept ABI 15 without migrating the runtime.

| Local file | SHA-256 |
|---|---|
| `LICENSE` | `099c44248f8cf353123211318680e93465587c005a4b3730ce8cb5334de043d6` |
| `LUA_LICENSE.md` | `9a32b02e4c917b1ce6b5e79d8ea81e25cefd7f27d89c7235f2afb262c06cf32e` |
| `REVISION` (CodeGraph pin record) | `6794ae2c5528ea044915e1814b5e4a19f03c1426faf1d111c759b569b3fb993f` |
| `grammar.js` | `ad99a020e2a2273c790161188f13cdf1a41c364c0f59609018ac2ee117deaae4` |
| `node-types.json` | `a5dfe96ce2efaf8bcb2bffdfde2233bdf096ff4700ea94ed380fa8f6ca3d8c4b` |
| `package-lock.json` | `c0d1a6132e0b1a231a62b8270d4c233fca9c21066b0af614fdb0a3edec0bd3ad` |
| `package.json` | `3a087d236a1e3e77e3933db3bdf9bca382d649a33435af3830aa1bf6dc8dc82a` |
| `parser.c` | `8f25bc1779400fa93d5492310e291fb895363ec051d44753444e724e99a08250` |
| `scanner.c` | `a157bb5210454add058a08ce53eabcccad41aab6dac7006def2554e5cfebd376` |
| `tree_sitter/alloc.h` | `b29c1c9fb7cc82f58c84b376df1297d6e2737a1d655fd356db0859e3c29c2fea` |
| `tree_sitter/array.h` | `5bdf6ed1a78e3409fd443e085ca967a64c188a5d082aaf7f819bccd53a471c94` |
| `tree_sitter/parser.h` | `a1f6ef161fbaf48a0e10fca90ef5290a062462b307b3898aa562993853b9f80a` |
