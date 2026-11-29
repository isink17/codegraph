//go:build cgo

// Package rgrammar links the pinned tree-sitter-r parser. See PROVENANCE.md.
package rgrammar

/*
#include "tree_sitter/parser.h"
const TSLanguage *tree_sitter_r(void);
static unsigned r_abi(void) { return tree_sitter_r()->version; }
typedef struct TSParser TSParser;
TSParser *ts_parser_new(void);
bool ts_parser_set_language(TSParser *, const TSLanguage *);
void ts_parser_delete(TSParser *);
static bool r_language_accepted(void) {
	TSParser *parser = ts_parser_new();
	if (!parser) return false;
	bool accepted = ts_parser_set_language(parser, tree_sitter_r());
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
	return sitter.NewLanguage(unsafe.Pointer(C.tree_sitter_r()))
}

func ABI() uint32 { return uint32(C.r_abi()) }

func LanguageAccepted() bool { return bool(C.r_language_accepted()) }
