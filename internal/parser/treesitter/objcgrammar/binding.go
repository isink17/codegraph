//go:build cgo

// Package objcgrammar links the pinned tree-sitter Objective-C parser.
package objcgrammar

/*
#include "tree_sitter/parser.h"
const TSLanguage *tree_sitter_objc(void);
static unsigned objc_abi(void) { return tree_sitter_objc()->version; }
typedef struct TSParser TSParser;
TSParser *ts_parser_new(void);
void ts_parser_delete(TSParser *);
bool ts_parser_set_language(TSParser *, const TSLanguage *);
static bool objc_language_accepted(void) {
	TSParser *parser = ts_parser_new();
	if (!parser) return false;
	bool accepted = ts_parser_set_language(parser, tree_sitter_objc());
	ts_parser_delete(parser);
	return accepted;
}
*/
import "C"

import (
	sitter "github.com/smacker/go-tree-sitter"
	"unsafe"
)

func GetLanguage() *sitter.Language { return sitter.NewLanguage(unsafe.Pointer(C.tree_sitter_objc())) }
func ABI() uint32                   { return uint32(C.objc_abi()) }
func LanguageAccepted() bool        { return bool(C.objc_language_accepted()) }
