# Pre-v2 maintainability baseline

Baseline anchor: `ef458482c401c7f6edc4b9f1a02cf91db35d721b`  
Tree: `a13d9c6ced9b06ce18d037505a02717815b00bec`  
Captured: 2026-12-07, primary macOS checkout.

## Repository census

| Measure | Result |
| --- | ---: |
| Tracked files | 1,218 |
| Go files | 833 |
| Go production files | 277 |
| Go test files | 556 |
| Go production LOC | 106,993 |
| Go test LOC | 160,270 |
| Go declarations | 8,026 |
| `go list -deps ./...` packages | 353 |

Tracked files include generated bindings, grammar assets, fixtures, vendor-like
inputs, scripts, and documentation. Go LOC therefore is not a handwritten-only
measure. No deletion decision uses this census alone.

## CodeGraph baseline

The known-stale local index was refreshed once with `codegraph update .`.
`codegraph stats .` and `codegraph audit .` then reported:

- scan 20, completed, HEAD unchanged during scan;
- 1,417 indexed files, 10,631 symbols, 429,995 references, 102,535 edges;
- 33,430 resolved edges and 69,105 unresolved edges;
- zero dirty files and no known staleness;
- audit status `ok`, schema version 12, no findings.

Graph evidence narrows inspection only. Direct source search remains required
for deletion, dynamic dispatch, generated code, build tags, and platform paths.

## Initial performance signal

The refresh recorded a reproducible full-update wall time of 25,530 ms:
walk 13,173 ms, parse 26,597 ms, write 8,145 ms, edge resolution 6,425 ms.
These phase times overlap and are diagnostic rather than additive. This is the
baseline for later identical-input comparisons; no optimization claim is made
from this single run.

## Initial naming findings

Phase/ticket references are concentrated in historical rationale and regression
provenance, but also occur in active comments and one internal name. The first
cleanup renames `preP4Reason` to `legacyResolutionReason` in graph audit and
removes the phase label from the query benchmark budget comment. Public names,
JSON fields, persisted identifiers, migrations, fixture provenance, and test
intent remain unchanged.

## Validation at capture

`go test ./... -run '^$'` passed package compilation. Full tests, build, vet,
race checks, function-size/complexity extraction, coupling, duplication, and
warm/cold query benchmarks remain follow-up measurements before optimization
claims.
