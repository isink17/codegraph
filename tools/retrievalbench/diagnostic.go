package main

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"github.com/isink17/codegraph/internal/query"
	"github.com/isink17/codegraph/internal/texttoken"
)

// RetrievalDiagnostic explains loss before context selection. It is derived
// from the frozen labels, indexed-file inventory, and the unchanged search
// response; it does not alter retrieval or inspect held-out results.
type RetrievalDiagnostic struct {
	LatencyMS         float64  `json:"diagnostic_latency_ms"`
	QueryTokens       []string `json:"query_tokens"`
	QueryIdentifiers  []string `json:"query_identifiers"`
	IndexedFiles      int      `json:"indexed_files"`
	RelevantIndexed   int      `json:"relevant_indexed"`
	RelevantCandidate int      `json:"relevant_candidate_files"`
	// CandidateRecallAtK is the historical hit-window metric. Keep it for
	// baseline comparison; it is not a unique-file top-K metric.
	CandidateRecallAtK               map[string]float64 `json:"candidate_recall_at_k"`
	CandidateRecallAtUniqueFileK     map[string]float64 `json:"candidate_recall_at_unique_file_k"`
	CandidateFiles                   int                `json:"candidate_files"`
	RankingUpperBoundAt10            float64            `json:"ranking_upper_bound_at_10"`
	RankingUpperBoundAt10AllRelevant float64            `json:"ranking_upper_bound_at_10_all_relevant"`
	FullPoolRelevant                 int                `json:"full_pool_relevant_files"`
	FullPoolRecall                   float64            `json:"full_pool_recall"`
	MissingReasons                   map[string]string  `json:"missing_reasons,omitempty"`
	Graph                            GraphDiagnostic    `json:"graph"`
}

type GraphDiagnostic struct {
	Seeds           int            `json:"seeds"`
	SeedIdentities  []string       `json:"seed_identities"`
	Snapshots       int            `json:"snapshots"`
	Symbols         int            `json:"symbols"`
	Edges           int            `json:"edges"`
	RelevantFiles   []string       `json:"relevant_files_reached"`
	ByKind          map[string]int `json:"edges_by_kind"`
	ByConfidence    map[string]int `json:"edges_by_confidence"`
	UnresolvedEdges int            `json:"unresolved_edges"`
	Unavailable     int            `json:"unavailable_snapshots"`
	Errors          map[string]int `json:"errors,omitempty"`
	TraversalDepth  int            `json:"traversal_depth"`
	MaxFanout       int            `json:"max_observed_fanout"`
	ByDirection     map[string]int `json:"edges_by_direction"`
}

func diagnostic(q Query, hits []map[string]any, indexed map[string]bool) RetrievalDiagnostic {
	d := RetrievalDiagnostic{
		QueryTokens:      texttoken.SemanticWeightsString(q.QueryText),
		QueryIdentifiers: identifiers(q.QueryText),
		IndexedFiles:     len(indexed), CandidateRecallAtK: map[string]float64{},
		CandidateRecallAtUniqueFileK: map[string]float64{},
		MissingReasons:               map[string]string{},
	}
	for _, l := range q.Relevant {
		if indexed[l.File] {
			d.RelevantIndexed++
		} else {
			d.MissingReasons[l.File] = "absent_from_index"
		}
	}
	d.FullPoolRelevant = d.RelevantIndexed
	if len(q.Relevant) > 0 {
		d.FullPoolRecall = float64(d.FullPoolRelevant) / float64(len(q.Relevant))
	}
	seen := map[string]bool{}
	for _, h := range hits {
		f, _ := h["file"].(string)
		if f == "" || seen[f] {
			continue
		}
		seen[f] = true
	}
	d.CandidateFiles = len(seen)
	for _, l := range q.Relevant {
		if !seen[l.File] {
			if indexed[l.File] {
				d.MissingReasons[l.File] = "indexed_but_absent_from_candidates"
			}
			continue
		}
		d.RelevantCandidate++
	}
	for _, k := range []int{1, 2, 5, 10, 20, 30, 50, 100} {
		// Preserve the historical metric: K search hits, then unique files.
		got := 0
		files := map[string]bool{}
		for _, h := range hits[:min(k, len(hits))] {
			if f, ok := h["file"].(string); ok {
				files[f] = true
			}
		}
		for _, l := range q.Relevant {
			if files[l.File] {
				got++
			}
		}
		if len(q.Relevant) > 0 {
			d.CandidateRecallAtK[strconv.Itoa(k)] = float64(got) / float64(len(q.Relevant))
		}
		// Correct top-K unique-file recall: rank unique files before slicing.
		uniqueFiles := make([]string, 0, len(seen))
		uniqueSeen := map[string]bool{}
		for _, h := range hits {
			f, ok := h["file"].(string)
			if ok && f != "" && !uniqueSeen[f] {
				uniqueSeen[f] = true
				uniqueFiles = append(uniqueFiles, f)
			}
		}
		files = map[string]bool{}
		for _, f := range uniqueFiles[:min(k, len(uniqueFiles))] {
			files[f] = true
		}
		got = 0
		for _, l := range q.Relevant {
			if files[l.File] {
				got++
			}
		}
		if len(q.Relevant) > 0 {
			d.CandidateRecallAtUniqueFileK[strconv.Itoa(k)] = float64(got) / float64(len(q.Relevant))
		}
	}
	if d.RelevantIndexed > 0 {
		d.RankingUpperBoundAt10 = float64(min(d.RelevantCandidate, 10)) / float64(d.RelevantIndexed)
	}
	if len(q.Relevant) > 0 {
		d.RankingUpperBoundAt10AllRelevant = float64(min(d.RelevantCandidate, 10)) / float64(len(q.Relevant))
	}
	return d
}

func graphDiagnostic(ctx context.Context, svc *query.Service, repoID int64, q Query, hits []map[string]any) (GraphDiagnostic, error) {
	g := GraphDiagnostic{ByKind: map[string]int{}, ByConfidence: map[string]int{}, RelevantFiles: []string{}, SeedIdentities: []string{}, Errors: map[string]int{}, ByDirection: map[string]int{}, TraversalDepth: 2}
	want := map[string]bool{}
	for _, l := range q.Relevant {
		want[l.File] = true
	}
	reached := map[string]bool{}
	seen := map[string]bool{}
	for _, h := range hits {
		name, _ := h["symbol"].(string)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		g.Seeds++
		g.SeedIdentities = append(g.SeedIdentities, name)
		syms, edges, err := svc.GraphSnapshot(ctx, repoID, name, 2)
		if err != nil {
			g.Unavailable++
			g.Errors[errorClass(err)]++
			continue
		}
		g.Snapshots++
		g.Symbols += len(syms)
		g.Edges += len(edges)
		ids := map[int64]bool{}
		for _, s := range syms {
			if s.QualifiedName == name {
				ids[s.ID] = true
			}
		}
		degree := map[int64]int{}
		for _, s := range syms {
			if want[s.FilePath] {
				reached[s.FilePath] = true
			}
		}
		for _, e := range edges {
			degree[e.SrcSymbolID]++
			if e.DstSymbolID != nil {
				degree[*e.DstSymbolID]++
			}
			direction := "outside_seed"
			if e.SrcSymbolID == 0 {
				direction = "unknown"
			} else if e.DstSymbolID != nil && ids[e.SrcSymbolID] && ids[*e.DstSymbolID] {
				direction = "within_snapshot"
			} else if ids[e.SrcSymbolID] {
				direction = "outgoing"
			} else if e.DstSymbolID != nil && ids[*e.DstSymbolID] {
				direction = "incoming"
			}
			g.ByDirection[direction]++
			g.ByKind[e.Kind]++
			if e.ResolutionConfidence == "" {
				g.UnresolvedEdges++
			} else {
				g.ByConfidence[e.ResolutionConfidence]++
			}
		}
		for _, n := range degree {
			if n > g.MaxFanout {
				g.MaxFanout = n
			}
		}
	}
	for f := range reached {
		g.RelevantFiles = append(g.RelevantFiles, f)
	}
	sort.Strings(g.RelevantFiles)
	sort.Strings(g.SeedIdentities)
	return g, nil
}

func errorClass(err error) string {
	s := err.Error()
	if strings.Contains(s, "ambiguous") {
		return "ambiguous_seed"
	}
	return "graph_snapshot_error"
}

func identifiers(s string) []string {
	seen := map[string]bool{}
	var out []string
	for _, raw := range strings.FieldsFunc(s, func(r rune) bool {
		return !(r == '_' || r == '.' || r == '-' || r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z')
	}) {
		if strings.ContainsAny(raw, "._-") && !seen[raw] {
			seen[raw] = true
			out = append(out, raw)
		}
	}
	sort.Strings(out)
	return out
}
