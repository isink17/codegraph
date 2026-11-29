//go:build cgo

package treesitter

import (
	"context"
	"testing"
)

func TestObjCAdapterExtractsBoundedDeclarationsAndReferences(t *testing.T) {
	parsed, err := NewObjC().Parse(context.Background(), "Example.m", []byte(`
@interface Example
- (void)run:(int)value;
@end
@implementation Example
- (void)run:(int)value { helper(value); [self finish]; }
@end
void helper(int value) { helper(value); }
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Symbols) != 2 {
		t.Fatalf("symbols = %+v", parsed.Symbols)
	}
	wantSymbols := map[string]bool{"Example.run": true, "helper": true}
	for _, symbol := range parsed.Symbols {
		delete(wantSymbols, symbol.QualifiedName)
	}
	if len(wantSymbols) != 0 {
		t.Fatalf("symbols = %+v", parsed.Symbols)
	}
	if len(parsed.References) != 3 {
		t.Fatalf("references = %+v", parsed.References)
	}
	seen := map[string]int{}
	for _, reference := range parsed.References {
		seen[reference.Name]++
	}
	if seen["helper"] != 2 || seen["finish"] != 1 {
		t.Fatalf("references = %+v", parsed.References)
	}
}

func TestObjCAdapterRoutesOnlyImplementationFiles(t *testing.T) {
	a := NewObjC()
	if !a.Supports("Example.m") || !a.Supports("Example.MM") || a.Supports("Example.h") || a.Supports("Example.cpp") {
		t.Fatal("Objective-C extension routing incorrect")
	}
	if p := a.Profile(); p.ID != "treesitter:objc:v1" || p.EmitsCallEdges || p.SemanticEpoch != 1 {
		t.Fatalf("profile = %+v", p)
	}
}

func TestObjCAdapterPersistsLiteralImports(t *testing.T) {
	parsed, err := NewObjC().Parse(context.Background(), "Example.m", []byte("#import <Foundation/Foundation.h>\n#import \"Local.h\"\n@import UIKit;\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Imports) != 3 || parsed.Imports[0] != "Foundation/Foundation.h" || parsed.Imports[1] != "Local.h" || parsed.Imports[2] != "UIKit" {
		t.Fatalf("imports = %+v", parsed.Imports)
	}
	if len(parsed.References) != 3 {
		t.Fatalf("import references = %+v", parsed.References)
	}
}

func TestObjCAdapterRefusesMultiPartSelectors(t *testing.T) {
	parsed, err := NewObjC().Parse(context.Background(), "Example.m", []byte(`
@implementation Example
- (void)send:(int)x to:(int)y { [self send:x to:y]; }
@end
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Symbols) != 0 || len(parsed.References) != 0 {
		t.Fatalf("multi-part selector was partially modeled: symbols=%+v references=%+v", parsed.Symbols, parsed.References)
	}
}
