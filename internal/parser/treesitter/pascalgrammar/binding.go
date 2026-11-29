//go:build cgo

// Package pascalgrammar links the pinned tree-sitter Pascal parser.
package pascalgrammar

/*
#include "tree_sitter/parser.h"
const TSLanguage *tree_sitter_pascal(void);
static unsigned pascal_abi(void) { return tree_sitter_pascal()->version; }
typedef struct TSParser TSParser;
TSParser *ts_parser_new(void);
void ts_parser_delete(TSParser *);
bool ts_parser_set_language(TSParser *, const TSLanguage *);
static bool pascal_language_accepted(void) {
	TSParser *parser = ts_parser_new();
	if (!parser) return false;
	bool accepted = ts_parser_set_language(parser, tree_sitter_pascal());
	ts_parser_delete(parser);
	return accepted;
}
*/
import "C"

import (
	"unsafe"

	sitter "github.com/smacker/go-tree-sitter"
)

func GetLanguage() *sitter.Language {
	return sitter.NewLanguage(unsafe.Pointer(C.tree_sitter_pascal()))
}
func ABI() uint32            { return uint32(C.pascal_abi()) }
func LanguageAccepted() bool { return bool(C.pascal_language_accepted()) }
