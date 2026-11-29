//go:build cgo

package rgrammar

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"testing"

	sitter "github.com/smacker/go-tree-sitter"
)

func TestGeneratedArtifactsMatchApprovedHashes(t *testing.T) {
	for path, want := range map[string]string{
		"parser.c":  "43ec2413de8aec823c76e6994991fe07d9877e019ab2e1892534a76ce81a0771",
		"scanner.c": "e99e003ab8b0463dee975432b6f9f7e39cd75eb0047989f064fdf57927fa8e9d",
		"LICENSE":   "de2e49529f03d573bc3fa229dc83acfe22c63a5ad1766b289563edfd45b72dea",
	} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != want {
			t.Errorf("%s SHA-256 = %s, want %s", path, got, want)
		}
	}
}

func TestABIV14LoadsAndParses(t *testing.T) {
	if ABI() != 14 || !LanguageAccepted() {
		t.Fatalf("R grammar ABI=%d accepted=%v", ABI(), LanguageAccepted())
	}
	p := sitter.NewParser()
	defer p.Close()
	p.SetLanguage(GetLanguage())
	tree, err := p.ParseCtx(context.Background(), nil, []byte("f <- function(x) x + 1\nf(2)"))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	if tree.RootNode().HasError() {
		t.Fatalf("valid R fixture parsed with errors: %s", tree.RootNode().String())
	}
}
