//go:build cgo

package vbnetgrammar

/*
#include "tree_sitter/parser.h"
const TSLanguage *tree_sitter_vbnet(void);
static unsigned vbnet_abi(void) { return tree_sitter_vbnet()->version; }
typedef struct TSParser TSParser; TSParser *ts_parser_new(void); void ts_parser_delete(TSParser *); bool ts_parser_set_language(TSParser *, const TSLanguage *);
static bool accepts(void) { TSParser *p=ts_parser_new(); if (!p) return false; bool ok=ts_parser_set_language(p, tree_sitter_vbnet()); ts_parser_delete(p); return ok; }
*/
import "C"
import (
	sitter "github.com/smacker/go-tree-sitter"
	"unsafe"
)

func GetLanguage() *sitter.Language { return sitter.NewLanguage(unsafe.Pointer(C.tree_sitter_vbnet())) }
func ABI() uint32                   { return uint32(C.vbnet_abi()) }
func LanguagesAccepted() bool       { return bool(C.accepts()) }
