//go:build cgo

// Package cobolgrammar links the pinned tree-sitter COBOL parser.
package cobolgrammar

/*
#include "tree_sitter/parser.h"
const TSLanguage *tree_sitter_COBOL(void);
static const TSLanguage *tree_sitter_cobol(void) { return tree_sitter_COBOL(); }
static unsigned cobol_abi(void) { return tree_sitter_cobol()->version; }
typedef struct TSParser TSParser;
TSParser *ts_parser_new(void);
void ts_parser_delete(TSParser *);
bool ts_parser_set_language(TSParser *, const TSLanguage *);
static bool cobol_language_accepted(void) {
	TSParser *parser = ts_parser_new();
	if (!parser) return false;
	bool accepted = ts_parser_set_language(parser, tree_sitter_cobol());
	ts_parser_delete(parser);
	return accepted;
}
*/
import "C"

import (
	"unsafe"

	sitter "github.com/smacker/go-tree-sitter"
)

func GetLanguage() *sitter.Language { return sitter.NewLanguage(unsafe.Pointer(C.tree_sitter_cobol())) }
func ABI() uint32                   { return uint32(C.cobol_abi()) }
func LanguageAccepted() bool        { return bool(C.cobol_language_accepted()) }
