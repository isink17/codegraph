//go:build cgo

package pascalgrammar

import "testing"

func TestPinnedGrammarABI(t *testing.T) {
	if got := ABI(); got != 14 {
		t.Fatalf("ABI = %d, want 14", got)
	}
	if !LanguageAccepted() {
		t.Fatal("pinned Pascal grammar was rejected by the runtime")
	}
}
