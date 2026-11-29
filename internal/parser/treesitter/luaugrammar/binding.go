//go:build cgo

// Package luaugrammar links the pinned Luau grammar; see PROVENANCE.md.
package luaugrammar

// #include "tree_sitter/parser.h"
// const TSLanguage *tree_sitter_luau(void);
import "C"

import (
	sitter "github.com/smacker/go-tree-sitter"
	"unsafe"
)

func GetLanguage() *sitter.Language {
	return sitter.NewLanguage(unsafe.Pointer(C.tree_sitter_luau()))
}
