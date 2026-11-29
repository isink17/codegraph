//go:build cgo

package objcgrammar

import "testing"

func TestPinnedGrammarABI(t *testing.T) {
	if got := ABI(); got != 14 {
		t.Fatalf("ABI = %d, want 14", got)
	}
	if !LanguageAccepted() {
		t.Fatal("pinned Objective-C grammar was rejected by the runtime")
	}
}
