# CG-142 retrieval diagnostics

This document records the diagnostic contract for the retrieval benchmark. It
is evaluator-only: labels are never passed to retrieval, held-out queries are
never inspected when `-diagnostics` is enabled, and the default benchmark
output and production retrieval path are unchanged.

## Reproduction

```sh
go run ./tools/retrievalbench \
  -dataset tools/retrievalbench/datasets/v2.json \
  -corpora-root <pinned-corpora-root> \
  -diagnostics -runs 10 -warmup 2 \
  -out <report.json>
```

The report records the dataset digest, corpus identity checks, binary digest,
and the complete run configuration. The frozen v2 dataset digest for CG-142
is `9a29e53f10739e85653e562044f0da773dcd3f891e6d1501e052710b57977ff0`.

Diagnostic mode selects tuning queries before corpus opening, label validation,
search, context selection, evaluation, and aggregation. An explicit `-only`
selection containing a held-out query is refused. Omit `-diagnostics` for a
separately authorized held-out evaluation.

Each non-held-out query diagnostic contains:

- `candidate_recall_at_k`: historical recall over the first K search hits,
  deduplicated by file after the hit window; retained for baseline comparison
  at K=1,2,5,10,20,30,50,100;
- `candidate_recall_at_unique_file_k`: corrected recall over the first K unique
  candidate files;
- `ranking_upper_bound_at_10`: conditional-on-indexed ranking bound, retained
  for historical comparison;
- `ranking_upper_bound_at_10_all_relevant`: comparable all-label bound using
  the same denominator as candidate recall;
- full indexed-pool recall, distinguishing absent-from-index from
  indexed-but-absent-from-search-candidates;
- actual semantic-search seed identities and bounded `GraphSnapshot` results;
- edge kind, resolution confidence, unresolved-edge counts, and labelled files
  reached by the graph snapshot;
- stable query token/identifier observations for tuning analysis only.

The context stage continues to report missing-file attribution as either
`absent_from_search_candidates` or `in_search_candidates_but_not_selected`.
The latter means only that the file was present in the search file list but
absent from the final context response; it does not identify which internal
limit (ranking, max-files, symbols, or token budget) caused the loss.

## Current evidence and limits

The prior tuning report is preserved externally at
`/tmp/cg142-diagnostic-tuning.json` (SHA256
`e3eec055bc8d85f7212eb18fe0215368977cd9f131a117a39b59ad505938de24`). The
known baseline is search recall@10 `.6033` and context recall@10 `.6783`;
raising the context budget from 9k to 12k produced no improvement.

The graph diagnostic is bounded to depth 2 per unique ordinary retrieval seed
and is observational. It does not add candidates, change ranking, or promote
unresolved provenance. Full-pool recall is an oracle upper bound over indexed
files, not an achievable production result. Candidate-cap and query-decompose
ablations require the pinned corpus root and are not represented by this
instrumentation alone. Graph snapshots cannot distinguish ranking, max-files,
symbol, or token-limit loss inside context selection; they only report the
observed bounded graph traversal.

Future research hypothesis: if candidate-generation work resumes, inspect
bounded, label-blind upstream vocabulary/tokenization losses before considering
any graph-assisted expansion. This is not an active implementation task.

## Final M4 closeout

M4 structural retrieval is an evidence-backed `NO_GO`. The rejected experiment
remains recoverable locally as commit `c56a169084e47e1898258516ff43ce0ee2d9621e`
on `feat/m4-structural-retrieval`; it is not part of the retained product
candidate. Canonical M1-M3 remains
`a15bf070db846505414cb308cf9c1ecceeac4948`.

The frozen tuning-only evaluation used dataset SHA256
`9a29e53f10739e85653e562044f0da773dcd3f891e6d1501e052710b57977ff0`, with 10
tuning queries and 0 held-out queries. Baseline/A2 context recall@10 was
`0.6783333`, precision@10 `0.1952381`, MRR `0.925`, and 61 returned files.
Structural B had identical quality, 681 versus 679 symbols, 59,673 versus
59,585 estimated tokens, and context p50/p95 `104.03/105.38 ms` versus
`81.24/82.39 ms`. These are macro-averaged quality metrics; the separate
counts of 35 indexed relevant files, 19 reached by candidate generation, 17
indexed-but-absent candidates, and 18 relevant files at context@10 are pooled
file counts, not another recall denominator.

Structural reachability was not the measured loss: Cobra and Click had zero
eligible structural edges from semantic seeds. OkHttp had four seed matches
collapsing to three peers in one already-selected `RealCall.kt` file, adding no
relevant file. This does not prove an exclusive root cause for all missing
files; it only rules out this bounded expansion as a demonstrated remedy.

The OkHttp current index has 38,956 edges versus the historical census 38,260.
The observed difference reconciles arithmetically as
`696 = 528 method_override + 168 type_hierarchy`; historical per-kind identity
is unavailable, so this is not claimed as historical provenance. Strict corpus
validation and the frozen dataset remain unchanged. Experimental census
validation is not retained on this clean product branch.

M1-M3 retained value is the authenticated, conservative graph: structural
relationships and static receiver evidence remain available for correctness
queries, while unresolved or runtime-only dispatch stays unresolved. Further
CG142 tuning is future research, not a current product milestone.
