# Luau parsing and integration

The CGO `NewLuau` adapter accepts `.luau` only and reports language `luau`,
profile `treesitter:luau:v1`, semantic epoch 1. It does not extend ordinary
Lua support. It emits function, method and type-alias symbols (including
generic aliases), typed declaration signatures, call references and static
`require` operand references. Ranges cover the complete declaration, including
`local` / `export`, annotations and `end`; columns are 1-based byte columns
with exclusive ends. Stable keys include declaration kind, qualified spelling
and start position, distinguishing repeated declarations within a snapshot.

The grammar is [tree-sitter-grammars/tree-sitter-luau](https://github.com/tree-sitter-grammars/tree-sitter-luau/tree/a8914d6c1fc5131f8e1c13f769fa704c9f5eb02f),
exact commit `a8914d6c1fc5131f8e1c13f769fa704c9f5eb02f`, package 1.2.0,
MIT licensed. It extends the MIT Lua grammar 0.0.19 pinned by its upstream
npm lockfile. Both license texts, original grammar, lockfile, generated C,
node types, headers and SHA-256 manifest are in
`internal/parser/treesitter/luaugrammar/PROVENANCE.md`. The checked-in C
declares ABI 14, compatible with the pinned smacker runtime. The precise
generator executable is not established by a development version constraint;
the pin and hashes identify the actual generated artifacts instead.

CGO compiles the vendored C parser and scanner from source. Node/npm,
tree-sitter CLI, a system Luau installation and downloaded native binaries
are unnecessary. Scanner state is allocated per parser; the adapter closes
trees and parsers on completion. Without CGO there is no Luau adapter or
fallback, and neither parsing nor call graphs may be advertised. Native
execution was verified on macOS arm64; Windows and Linux execution have not
been verified. This uses portable C and Go APIs, without host path assumptions.

`require` references describe spelling, not module identity. A single plain
string without escapes or interpolation, or a dotted `script.*` operand,
is recorded as kind `require`, with the operand's source range. These remain
references even when a local parameter shadows `require` or `script`: the
adapter makes no assertion about the called value. Computed keys, aliases,
numeric asset IDs, concatenation, interpolation, extra arguments,
`game:GetService`, `WaitForChild` and `FindFirstChild` do not produce require
operand references. No import paths, call edges, Roblox Instance identity,
service resolution, Rojo mappings or filesystem targets are inferred.
Any syntax error suppresses all declaration/reference extraction for that
file. This is useful partial Luau syntax support, not a claim to support
every Luau release (for example newer type-function syntax).

Tests cover typed generics, annotations, casts, conditional expressions,
compound assignments, binary literals, exact declaration ranges, negative
require cases, cancellation, repeated/concurrent parsing, and the unmodified
upstream Luau `ifelseexpr.luau` conformance fixture with its own exact pin and
license. A custom registry checks fresh indexing, incremental replacement and
no-op graph equality without modifying production registration.

## Coordinator integration plan

The scoped parser contribution intentionally leaves shared registration and
capability files untouched. Before advertising shipped support, the coordinator
must register `NewLuau()` in the CGO default registry, add the `luau` display
name and `treesitter:luau` semantic epoch 1 in the shared profile metadata,
and declare symbols/references available with call graph, call resolution,
import resolution and type resolution false. Non-CGO Luau parsing and call
graphs must be false, with no heuristic adapter claiming `.luau`.

The coordinator must also copy root `THIRD_PARTY_NOTICES` to
`npm/THIRD_PARTY_NOTICES`. That file is outside this task's allowed scope;
the existing notice-parity test intentionally fails until integration copies
it. Run `go test ./internal/parser/treesitter ./internal/parser` after that
copy and run the full repository test/build and default-registry index/update
checks before shipping. No shared dependency changes are required.

## Worker validation

- `go test ./internal/parser/treesitter -run Luau -count=1`: passed.
- `go test -race ./internal/parser/treesitter -run Luau -count=1`: passed.
- Parser package tests with `-skip '^TestThirdPartyNoticesCoverGrammars$'`:
  passed, both CGO and `CGO_ENABLED=0` (Luau itself is absent without CGO).
- The unfiltered requested package tests fail only on the notice-copy parity
  described above.
- `go build -o /dev/null ./cmd/codegraph`: passed on macOS arm64.
- `go test ./...`: attempted; unrelated Git-dependent tests fail because
  `/var/folders/.../T/xcrun_db-*` cache creation is denied by the execution
  environment, contaminating revision strings captured by those tests.
