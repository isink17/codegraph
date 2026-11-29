//go:build cgo

package luaugrammar

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"testing"

	sitter "github.com/smacker/go-tree-sitter"
)

func TestPinnedArtifactsMatchProvenance(t *testing.T) {
	for path, want := range map[string]string{
		"LICENSE":              "099c44248f8cf353123211318680e93465587c005a4b3730ce8cb5334de043d6",
		"LUA_LICENSE.md":       "9a32b02e4c917b1ce6b5e79d8ea81e25cefd7f27d89c7235f2afb262c06cf32e",
		"REVISION":             "6794ae2c5528ea044915e1814b5e4a19f03c1426faf1d111c759b569b3fb993f",
		"grammar.js":           "ad99a020e2a2273c790161188f13cdf1a41c364c0f59609018ac2ee117deaae4",
		"node-types.json":      "a5dfe96ce2efaf8bcb2bffdfde2233bdf096ff4700ea94ed380fa8f6ca3d8c4b",
		"package-lock.json":    "c0d1a6132e0b1a231a62b8270d4c233fca9c21066b0af614fdb0a3edec0bd3ad",
		"package.json":         "3a087d236a1e3e77e3933db3bdf9bca382d649a33435af3830aa1bf6dc8dc82a",
		"parser.c":             "8f25bc1779400fa93d5492310e291fb895363ec051d44753444e724e99a08250",
		"scanner.c":            "a157bb5210454add058a08ce53eabcccad41aab6dac7006def2554e5cfebd376",
		"tree_sitter/alloc.h":  "b29c1c9fb7cc82f58c84b376df1297d6e2737a1d655fd356db0859e3c29c2fea",
		"tree_sitter/array.h":  "5bdf6ed1a78e3409fd443e085ca967a64c188a5d082aaf7f819bccd53a471c94",
		"tree_sitter/parser.h": "a1f6ef161fbaf48a0e10fca90ef5290a062462b307b3898aa562993853b9f80a",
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
	parser := sitter.NewParser()
	defer parser.Close()
	parser.SetLanguage(GetLanguage())
	tree, err := parser.ParseCtx(context.Background(), nil, []byte("function f(x: number): number return x + 1 end"))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close()
	if tree.RootNode().HasError() {
		t.Fatalf("valid fixture parsed with errors: %s", tree.RootNode().String())
	}
}
