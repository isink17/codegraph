package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDiagnosticSeparatesIndexAndCandidateLoss(t *testing.T) {
	q := Query{Relevant: []Label{{File: "a.go"}, {File: "b.go"}, {File: "c.go"}}}
	got := diagnostic(q, []map[string]any{{"file": "a.go"}}, map[string]bool{"a.go": true, "b.go": true})
	if got.RelevantIndexed != 2 || got.RelevantCandidate != 1 {
		t.Fatalf("coverage = indexed %d, candidate %d", got.RelevantIndexed, got.RelevantCandidate)
	}
	if got.MissingReasons["b.go"] != "indexed_but_absent_from_candidates" || got.MissingReasons["c.go"] != "absent_from_index" {
		t.Fatalf("loss reasons = %#v", got.MissingReasons)
	}
	if got.CandidateRecallAtK["1"] != 1.0/3.0 {
		t.Fatalf("candidate recall@1 = %v", got.CandidateRecallAtK["1"])
	}
	if got.CandidateRecallAtK["100"] != 1.0/3.0 {
		t.Fatalf("candidate recall@100 = %v", got.CandidateRecallAtK["100"])
	}
	if got.CandidateRecallAtUniqueFileK["1"] != 1.0/3.0 || got.CandidateRecallAtUniqueFileK["100"] != 1.0/3.0 {
		t.Fatalf("unique-file recall = %#v", got.CandidateRecallAtUniqueFileK)
	}
	if got.RankingUpperBoundAt10 != 0.5 || got.RankingUpperBoundAt10AllRelevant != 1.0/3.0 {
		t.Fatalf("ranking bounds = indexed %v, all %v", got.RankingUpperBoundAt10, got.RankingUpperBoundAt10AllRelevant)
	}
}

func TestDiagnosticRecallUsesDistinctFilesBeforeUniqueFileK(t *testing.T) {
	q := Query{Relevant: []Label{{File: "a.go"}, {File: "b.go"}}}
	hits := []map[string]any{{"file": "a.go"}, {"file": "a.go"}, {"file": "b.go"}}
	got := diagnostic(q, hits, map[string]bool{"a.go": true, "b.go": true})
	if got.CandidateRecallAtK["1"] != 0.5 || got.CandidateRecallAtK["2"] != 0.5 || got.CandidateRecallAtK["5"] != 1 {
		t.Fatalf("historical hit-window recall = %#v", got.CandidateRecallAtK)
	}
	if got.CandidateRecallAtUniqueFileK["1"] != 0.5 || got.CandidateRecallAtUniqueFileK["2"] != 1 || got.CandidateRecallAtUniqueFileK["5"] != 1 {
		t.Fatalf("unique-file recall = %#v", got.CandidateRecallAtUniqueFileK)
	}
}

func TestDiagnosticRecallKBoundariesAndDenominators(t *testing.T) {
	q := Query{Relevant: []Label{{File: "a.go"}, {File: "missing.go"}}}
	got := diagnostic(q, []map[string]any{{"file": "a.go"}}, map[string]bool{"a.go": true})
	if got.CandidateRecallAtUniqueFileK["1"] != 0.5 || got.CandidateRecallAtUniqueFileK["100"] != 0.5 {
		t.Fatalf("boundary recall = %#v", got.CandidateRecallAtUniqueFileK)
	}
	if got.RankingUpperBoundAt10AllRelevant != 0.5 {
		t.Fatalf("all-relevant bound = %v", got.RankingUpperBoundAt10AllRelevant)
	}
	if got.RankingUpperBoundAt10 != 1 {
		t.Fatalf("indexed conditional bound = %v", got.RankingUpperBoundAt10)
	}
}

func TestDiagnosticsAreOptInAndExcludeHeldOut(t *testing.T) {
	if diagnosticsEnabled(RunConfig{}, Query{}) {
		t.Fatal("default diagnostics enabled")
	}
	if diagnosticsEnabled(RunConfig{Diagnostics: true}, Query{HeldOut: true}) {
		t.Fatal("held-out diagnostics enabled")
	}
	if !diagnosticsEnabled(RunConfig{Diagnostics: true}, Query{}) {
		t.Fatal("tuning diagnostics disabled")
	}
	b, err := json.Marshal(QueryResult{ID: "q"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"diagnostic"`) {
		t.Fatalf("default report unexpectedly changed: %s", b)
	}
}
