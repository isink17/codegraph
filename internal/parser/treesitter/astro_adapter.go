//go:build cgo

package treesitter

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"

	"github.com/isink17/codegraph/internal/graph"
	"github.com/isink17/codegraph/internal/parser"
)

// AstroAdapter indexes only the JavaScript/TypeScript frontmatter block of an
// Astro component. Markup, styles and generated component bindings are opaque.
type AstroAdapter struct{}

func NewAstro() *AstroAdapter              { return &AstroAdapter{} }
func (*AstroAdapter) Language() string     { return "astro" }
func (*AstroAdapter) Extensions() []string { return []string{".astro"} }
func (*AstroAdapter) Supports(path string) bool {
	return strings.EqualFold(filepath.Ext(path), ".astro")
}
func (*AstroAdapter) Profile() parser.Profile {
	return parser.NewProfile("astro", "treesitter:astro:v1", false)
}

func astroFrontmatter(content []byte) (start, end int, ok bool) {
	if !bytes.HasPrefix(content, []byte("---")) || (len(content) > 3 && content[3] != '\n' && content[3] != '\r') {
		return 0, 0, false
	}
	openEnd := 3
	if openEnd < len(content) && content[openEnd] == '\r' {
		openEnd++
	}
	if openEnd < len(content) && content[openEnd] == '\n' {
		openEnd++
	}
	blockComment, template, regex, regexClass, quote, escaped := false, false, false, false, byte(0), false
	for pos := openEnd; pos < len(content); {
		lineEnd := bytes.IndexByte(content[pos:], '\n')
		if lineEnd < 0 {
			lineEnd = len(content) - pos
		}
		line := bytes.TrimSuffix(content[pos:pos+lineEnd], []byte{'\r'})
		if bytes.Equal(line, []byte("---")) && !blockComment && !template && quote == 0 {
			return openEnd, pos, true
		}
		for i := 0; i < len(line); i++ {
			c := line[i]
			if escaped {
				escaped = false
				continue
			}
			if regex {
				if c == '\\' {
					escaped = true
				} else if c == '[' {
					regexClass = true
				} else if c == ']' {
					regexClass = false
				} else if c == '/' && !regexClass {
					regex = false
				}
				continue
			}
			if quote != 0 {
				if c == '\\' {
					escaped = true
				} else if c == quote {
					quote = 0
				}
				continue
			}
			if blockComment {
				if c == '*' && i+1 < len(line) && line[i+1] == '/' {
					blockComment = false
					i++
				}
				continue
			}
			if template {
				if c == '\\' {
					escaped = true
				} else if c == '`' {
					template = false
				}
				continue
			}
			if c == '/' && i+1 < len(line) && line[i+1] == '*' {
				blockComment = true
				i++
				continue
			}
			if c == '/' && i+1 < len(line) && line[i+1] == '/' {
				break
			}
			if c == '/' && i+1 < len(line) && line[i+1] != '/' && astroRegexClosesOnLine(line, i+1) {
				regex = true
				continue
			}
			if c == '`' {
				template = true
				continue
			}
			if c == '\'' || c == '"' {
				quote = c
			}
		}
		pos += lineEnd
		if pos < len(content) {
			pos++
		}
	}
	return 0, 0, false
}

func astroRegexClosesOnLine(line []byte, start int) bool {
	class, escaped := false, false
	for i := start; i < len(line); i++ {
		if escaped {
			escaped = false
			continue
		}
		if line[i] == '\\' {
			escaped = true
			continue
		}
		if line[i] == '[' {
			class = true
			continue
		}
		if line[i] == ']' {
			class = false
			continue
		}
		if line[i] == '/' && !class {
			return true
		}
		if line[i] == ';' {
			return false
		}
	}
	return false
}

func (*AstroAdapter) Parse(ctx context.Context, logicalPath string, content []byte) (graph.ParsedFile, error) {
	out := graph.ParsedFile{Language: "astro", FileTokens: computeFileTokens(content)}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	start, end, ok := astroFrontmatter(content)
	if !ok {
		return out, nil
	}
	masked := bytes.Repeat([]byte{' '}, len(content))
	for i, b := range content {
		if b == '\n' || b == '\r' {
			masked[i] = b
		}
	}
	copy(masked[start:end], content[start:end])
	parsed, err := NewTypeScript().Parse(ctx, logicalPath+"#frontmatter.ts", masked)
	if err != nil {
		return out, err
	}
	for _, symbol := range parsed.Symbols {
		symbol.Language = "astro"
		symbol.StableKey = strings.Replace(symbol.StableKey, ":typescript:", ":astro:", 1)
		out.Symbols = append(out.Symbols, symbol)
	}
	out.Imports = append(out.Imports, parsed.Imports...)
	out.References = append(out.References, parsed.References...)
	return out, nil
}
