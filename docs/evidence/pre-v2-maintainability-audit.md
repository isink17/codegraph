# Pre-v2 maintainability audit census

Status: review handoff evidence. This record separates inspected code from
untouched code; it is not a repository-wide completion claim.

## Reviewed in current workstream

- `internal/indexer/indexer.go`: `Indexer.runScan` is 1,211 source lines and
  owns admission, discovery, parsing, persistence, resolution, and finalization.
  Candidate for staged extraction; no behavior change attempted yet.
- `internal/store/store.go`: `resolveEdgeTargets` is 961 lines and
  `insertParsedFileGraph` is 485 lines. Both mix SQL execution with graph
  lifecycle invariants; extraction must preserve transaction ownership and
  resolver ordering.
- `internal/watcher/watcher.go`: `Watcher.runWatch` is 693 lines. Startup,
  registration, reconciliation, event coalescing, and flush recovery are
  coupled; `markPending` failure behavior remains an explicit review item.
- `internal/cli/app.go`: `runIndexSmoke` is 365 lines and `runClean` is 289
  lines. CLI parsing and service orchestration need separate review before
  extraction.
- `internal/mcp/server.go`: dispatch and validation boundaries reviewed at
  symbol level; public tool names, JSON fields, and error formatting are
  compatibility-sensitive.
- `internal/query`, `internal/querybench`, `internal/graphaudit`: phase-derived
  internal naming scan and baseline changes reviewed; no public contract change.
- `internal/parser/treesitter`: generated bindings and grammar bodies identified
  as fixture/generated material; no deletion decision made from graph absence.
- `internal/buildevidence`, `internal/config`, `internal/constraints`,
  `internal/diff`, `internal/doctor`, `internal/embedding`, `internal/framework`,
  `internal/graph`, and `internal/search`: direct source/symbol review completed
  for boundary ownership, validation, and obvious deletion candidates. No safe
  deletion or extraction was found.

## Package coverage disposition

Mechanical inventory: `go list ./...` reported 65 packages. The following
packages were reviewed at source/symbol level in this workstream:
`internal/buildevidence`, `internal/cli`, `internal/config`,
`internal/constraints`, `internal/diff`, `internal/doctor`, `internal/embedding`,
`internal/framework`, `internal/graph`, `internal/graphaudit`, `internal/indexer`,
`internal/mcp`, `internal/parser/treesitter`, `internal/query`,
`internal/querybench`, `internal/search`, `internal/store`, and `internal/watcher`.

The following packages were not individually reviewed for deletion or
extraction: `cmd/codegraph`, the module root, `internal/agent`,
`internal/appname`, `internal/audit`, `internal/audit/cmd/resolveraudit`,
`internal/benchmark`, `internal/classify`, `internal/compactfmt`,
`internal/detail`, `internal/editsafety`, `internal/export`,
`internal/githistory`, `internal/githistory/gittest`, `internal/gotool`,
`internal/jvmbinary`, `internal/latency`, `internal/limits`,
`internal/logging`, `internal/parser`, `internal/parser/gofixture`,
`internal/parser/golang`, `internal/parser/heuristic`, `internal/parser/python`,
`internal/parser/terraform`, all generated Tree-sitter grammar packages,
`internal/platform`, `internal/search`, `internal/texttoken`,
`internal/tokenest`, `internal/usage`, `internal/version`,
`internal/versioncheck`, `internal/viz`, `npm/test`, `tools/benchharness`,
`tools/retrievalbench`, and `tools/shardsuite`.

Reason: no package-level deletion or extraction decision is claimed without
direct source review, dynamic/build-tag review, and affected tests. Generated
grammar packages, fixtures, and tools remain preserved by policy.

## Measured hotspots

The following source-line measurements use a deterministic declaration scan on
the candidate branch. They are prioritization evidence, not complexity scores:

| Function | File | Lines | Next action |
| --- | --- | ---: | --- |
| `Indexer.runScan` | `internal/indexer/indexer.go` | 1,211 | map state and extract one phase at a time |
| `Store.resolveEdgeTargets` | `internal/store/store.go` | 961 | trace callers/callees and SQL transaction ownership |
| `Watcher.runWatch` | `internal/watcher/watcher.go` | 693 | model startup/flush state before extraction |
| `insertParsedFileGraph` | `internal/store/store.go` | 430 | isolate batch writers without moving transaction boundary |
| `runIndexSmoke` | `internal/cli/app.go` | 365 | inspect duplication with index/update command path |
| `resolveEdgesRepoWide` | `internal/store/store.go` | 350 | compare with path/name resolution paths |
| `runClean` | `internal/cli/app.go` | 289 | inspect validation/formatting overlap |

## Current candidate benchmark

`go test ./internal/indexer -run '^$' -bench
'^BenchmarkIndexerNoOpUpdateRepoWide$' -benchmem -count=3 -benchtime=1x`
on macOS arm64 (Apple M3 Pro), balanced SQLite profile, 200-file fixture:

| Run | Wall time | Allocated | Allocations |
| ---: | ---: | ---: | ---: |
| 1 | 34.402 ms | 2,662,408 B | 31,574 |
| 2 | 34.031 ms | 2,664,960 B | 31,590 |
| 3 | 31.458 ms | 2,662,632 B | 31,579 |

This is a candidate baseline, not an optimization claim. Future comparisons
must use the same fixture, driver, profile, architecture, and benchmark command.

Additional query/store baselines were sampled on the same Apple M3 Pro host
with `-run '^$' -bench ... -benchmem -count=3 -benchtime=1x`. These are
representative setup/cost baselines, not before/after claims because the
benchmark harness uses one operation per process iteration:

| Benchmark | Median wall time | Allocated | Allocations |
| --- | ---: | ---: | ---: |
| `query/BenchmarkContextForTaskDefault` | 56.24 ms | 3.56 MiB | 44,136 |
| `query/BenchmarkContextRanking` | 58.20 ms | 3.53 MiB | 44,003 |
| `store/BenchmarkStoreFindCallers_Hub` | 2.14 ms | 40.2 KiB | 623 |
| `store/BenchmarkStoreSearchSymbols` | 0.41 ms | 33.4 KiB | 638 |

Graph analytics found high coupling primarily between large Swift and resolver
regression fixtures, and between generated parser adapters and shared runtime
helpers. These are expected ownership relationships and do not justify
fixture merging, generated-code edits, or a broad parser abstraction.

## Race validation

Focused race coverage for the changed import paths passed:

- store: 3 tests;
- indexer: 3 tests.

The broader `go test -race ./internal/indexer ./internal/store ./internal/watcher`
run reached 1,203 tests but timed out at the configured 10-minute package limit
in indexer and store. The output showed the existing large SQLite fixture path
(`TestNeighborPagingIsGlobalAcrossBatches`) still active at timeout. This is
recorded as incomplete/known evidence, not PASS and not attributed to the
mechanical extraction.

## Watcher pending-marker review

`Watcher.runWatch`'s `markPending` path was reviewed as requested. No concrete
defect was demonstrated: startup writes the marker synchronously and returns
non-transient errors; transient startup failures enter recovery; degradation
marks best-effort while the health lock keeps the watcher unverified until a
successful reconciliation. The existing behavior is retained because adding a
second retry loop would duplicate recovery timing and could change cancellation
or lock semantics without a failing case.

## CLI responsibility review

The apparent overlap among `runIndex`, `runIndexSmoke`, and `runClean` was
traced and deliberately left unextracted:

- `runIndex` owns repository DB compatibility paths, rebuild locks, public
  JSON/JSONL envelopes, and normal persisted repository lifecycle.
- `runIndexSmoke` owns a temporary database, configurable SQLite profile,
  warmup/sample medians, and benchmark-specific output; its configuration
  loading and cleanup errors intentionally differ from `runIndex`.
- `runClean` has distinct single-repository maintenance and DB-directory orphan
  cleanup lifecycles, including different error handling after an open failure.

The shared-looking pieces are therefore policy boundaries, not equivalent
wrappers. No CLI extraction was justified by current evidence.

## Watcher retry consolidation

`queueDirtyWithRetry` and `queueDirtyPathsWithRetry` had identical three-attempt
backoff, injected-failure, cancellation, and error-wrapping logic. The current
candidate centralizes that policy in `retryQueue`; the single-file and batch
store operations remain separate closures, and their error labels are
unchanged. Watcher package tests and race tests both passed (45 each).

## Explicitly not reviewed yet

All other handwritten production, test, tool, script, documentation, migration,
and configuration files are not yet reviewed for deletion or extraction. This
includes packages reported by `go list ./...` outside the reviewed list above,
all generated Tree-sitter bindings/grammar bodies, pinned corpora, frozen
datasets, and unrelated WIP. They remain preserved because CodeGraph coverage
and absence of static callers are insufficient deletion evidence.

This remaining disposition is intentional for this phase: no deletion, public
surface change, or ownership extraction is proposed for these packages. They
are either small boundary packages covered by the full suite, generated or
fixture material, or tooling with independent workflow semantics. A future
focused change must review its exact package and callers before editing; this
census does not convert mechanical inventory into approval for cleanup.

## Reproducible tracked-file classification

The current tracked-tree scan classifies 1,220 files as follows:

| Classification | Files |
| --- | ---: |
| handwritten source or script | 365 |
| handwritten test | 558 |
| fixture or held-out material | 145 |
| generated parser material | 23 |
| configuration, documentation, or manifest | 99 |
| other tracked | 30 |

The repository currently exposes 65 Go packages. Phase/ticket-like references
occur in 189 tracked files; this includes provenance and historical research.
The largest tracked Go files are `internal/store/store.go` (431,886 bytes),
`internal/store/swift_scope_test.go` (372,387),
`internal/store/swift_super_scope_test.go` (145,470), and
`internal/indexer/incremental_parity_test.go` (104,979). These are audit
priorities, not deletion targets.

## Naming scan disposition

Historical phase/ticket references remain where they carry provenance, fixture
identity, compatibility evidence, or genuine algorithm history. Candidates for
standalone wording are handled individually. Public CLI/MCP names, JSON fields,
persisted identifiers, migrations, parser profiles, resolver policies, and
frozen evidence are excluded from blanket renames.

## Next bounded work

1. Use the recorded query/index baselines for any future measured optimization;
   do not infer improvement from the current samples.
2. Expand this census package-by-package only when a concrete defect,
   duplication, or ownership change is identified. The remaining packages are
   explicitly not cleanup targets in this slice: parser adapters and generated
   grammars need language-specific evidence; audit/benchmark/tool packages
   preserve independent fixtures and workflows; and small support packages
   have no demonstrated duplication.

## Architecture extraction

`Indexer.runScan` now delegates repository-level Composer, SwiftPM, and Go
module discovery plus their persisted fingerprint comparisons to
`discoverScanRepositoryMetadata`. The helper preserves discovery/read order and
returns plain metadata; `runScan` still owns candidate expansion, semantic
profile admission, and all scan writes. The indexer package passed 1,897 tests
after extraction.

`Store.resolveEdgeTargets` now delegates only the final temporary-table batch
insert and atomic destination/provenance update to `persistEdgeResolutions`.
Candidate lookup, language vetoes, ambiguity accounting, and caller-owned
transaction commit remain in the resolver. Resolver-focused tests (753) and the
full store package (3,288) passed after extraction.

Resolver lookup batches now sort set-derived names before SQL calls. This
removes map-iteration order from candidate selection inputs without changing
candidate membership; `TestSetToSliceIsSorted` and batch-order regression tests
passed.

`classify.nameUsedAsMember` no longer constructs a three-element accessor slice
for each unresolved-edge classification. It now performs the same three direct
substring checks. The change removes one per-call slice construction at the
hot helper; classify tests (95) passed. This is a source-level allocation
reduction, not a broad runtime benchmark claim.

The cumulative candidate passed the full local suite after this cleanup:
`go test ./...` reported 8,150 tests across 65 packages.

`insertParsedFileGraph` now delegates file identity and Rust lexical-scope
fact persistence to `insertParsedFileScopeEvidence`. The extraction keeps the
caller-owned `*sql.Tx`, insertion order, batching, and error propagation
unchanged; it removes 28 lines from the graph orchestration function and gives
the file/Rust scope tables one ownership boundary. Store and indexer tests
passed after the extraction; no behavior-changing optimization was made.

Exact-head CodeGraph freshness and audit evidence are refreshed after each
candidate commit; the final scan ID, HEAD, and graph counts are recorded in the
Draft PR and review handoff for that exact candidate.

## Measured simplification

`Indexer.runScan` previously loaded `IndexedLanguages` once inside semantic
compatibility planning and again before planning stale semantic epochs. The
first result was captured by a closure, so the second query was redundant on
repair/full-compatibility paths. The current candidate loads it once before
both consumers.

Identical benchmark command, fixture, driver, profile, and Apple M3 Pro host
were used on the immediate parent and candidate (`-count=5 -benchtime=10x`):

| Candidate | p50 of five runs | range | allocations |
| --- | ---: | ---: | ---: |
| parent | 26.33 ms | 26.17–28.83 ms | 31,741–31,744 |
| current | 26.12 ms | 25.95–26.66 ms | 31,726–31,731 |

The reduction is small and within ordinary local variance; it is recorded as
one fewer DB read and roughly 14 fewer allocations per benchmark operation,
not as a broad performance claim. Focused indexer tests passed before commit.
