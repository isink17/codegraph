//go:build cgo

// Package cfmlgrammar links the pinned ABI-14 CFML family parsers.
package cfmlgrammar

/*
#include "tree_sitter/parser.h"
const TSLanguage *tree_sitter_cfml(void);
const TSLanguage *tree_sitter_cfscript(void);
const TSLanguage *tree_sitter_cfquery(void);
static unsigned cfml_abi(void) { return tree_sitter_cfml()->version; }
static unsigned cfscript_abi(void) { return tree_sitter_cfscript()->version; }
static unsigned cfquery_abi(void) { return tree_sitter_cfquery()->version; }
typedef struct TSParser TSParser;
TSParser *ts_parser_new(void);
void ts_parser_delete(TSParser *);
bool ts_parser_set_language(TSParser *, const TSLanguage *);
static bool accepts(const TSLanguage *language) {
	TSParser *parser = ts_parser_new();
	if (!parser) return false;
	bool accepted = ts_parser_set_language(parser, language);
	ts_parser_delete(parser);
	return accepted;
}
*/
import "C"

import (
	"unsafe"

	sitter "github.com/smacker/go-tree-sitter"
)

func CFML() *sitter.Language     { return sitter.NewLanguage(unsafe.Pointer(C.tree_sitter_cfml())) }
func CFScript() *sitter.Language { return sitter.NewLanguage(unsafe.Pointer(C.tree_sitter_cfscript())) }
func CFQuery() *sitter.Language  { return sitter.NewLanguage(unsafe.Pointer(C.tree_sitter_cfquery())) }
func ABIs() [3]uint32 {
	return [3]uint32{uint32(C.cfml_abi()), uint32(C.cfscript_abi()), uint32(C.cfquery_abi())}
}
func LanguagesAccepted() bool {
	return bool(C.accepts(C.tree_sitter_cfml())) && bool(C.accepts(C.tree_sitter_cfscript())) && bool(C.accepts(C.tree_sitter_cfquery()))
}
