//go:build cgo

package cfmlgrammar

import "testing"

func TestPinnedGrammarABI(t *testing.T) {
	if got := ABIs(); got != [3]uint32{14, 14, 14} { t.Fatalf("ABIs = %v, want [14 14 14]", got) }
	if !LanguagesAccepted() { t.Fatal("pinned CFML grammars were rejected by the runtime") }
}
