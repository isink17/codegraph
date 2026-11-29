//go:build cgo

package bashgrammar

// #include "tree_sitter/parser.h"
// const TSLanguage *tree_sitter_bash(void);
import "C"

import (
	sitter "github.com/smacker/go-tree-sitter"
	"unsafe"
)

func GetLanguage() *sitter.Language { return sitter.NewLanguage(unsafe.Pointer(C.tree_sitter_bash())) }
