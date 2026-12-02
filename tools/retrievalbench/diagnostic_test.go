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
