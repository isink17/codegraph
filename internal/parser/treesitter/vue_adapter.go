//go:build cgo

package treesitter

import (
	"bytes"
	"context"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/isink17/codegraph/internal/graph"
	"github.com/isink17/codegraph/internal/parser"
)

// VueAdapter indexes only the initial script blocks of a single-file
// component. Template markup, styles and compiler-generated bindings remain
// opaque until Vue-specific resolver evidence exists.
type VueAdapter struct{}

func NewVue() *VueAdapter                { return &VueAdapter{} }
func (*VueAdapter) Language() string     { return "vue" }
func (*VueAdapter) Extensions() []string { return []string{".vue"} }
func (*VueAdapter) Supports(path string) bool {
	return strings.EqualFold(filepath.Ext(path), ".vue")
}
func (*VueAdapter) Profile() parser.Profile {
	return parser.NewProfile("vue", "treesitter:vue:v1", false)
}

type vueScript struct {
	start, end int
	ts         bool
}

var vueAttr = regexp.MustCompile(`(?i)([a-z][a-z0-9-]*)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'))?`)

func vueScripts(content []byte) []vueScript {
	blocks := make([]vueScript, 0, 2)
	seenSetup := false
	seenPlain := false
	depth := 0
	for pos := 0; pos < len(content); {
		if content[pos] != '<' {
			pos++
			continue
		}
		if bytes.HasPrefix(content[pos:], []byte("<!--")) {
			end := bytes.Index(content[pos+4:], []byte("-->"))
			if end < 0 {
				return nil
			}
			pos += end + 7
			continue
		}
		if pos+2 <= len(content) && content[pos+1] == '/' {
			end := vueTagEnd(content, pos+2)
			if end < 0 || depth == 0 {
				return nil
			}
			depth--
			pos = end + 1
			continue
		}
		nameEnd := pos + 1
		for nameEnd < len(content) && ((content[nameEnd] >= 'a' && content[nameEnd] <= 'z') || (content[nameEnd] >= 'A' && content[nameEnd] <= 'Z') || content[nameEnd] == ':' || content[nameEnd] == '-') {
			nameEnd++
		}
		if nameEnd == pos+1 {
			return nil
		}
		name := strings.ToLower(string(content[pos+1 : nameEnd]))
		end := vueTagEnd(content, nameEnd)
		if end < 0 {
			return nil
		}
		if name == "script" {
			if depth != 0 {
				return nil
			}
			attrStart := nameEnd
			attrText := string(content[attrStart:end])
			bodyStart := end + 1
			bodyEnd := vueScriptEnd(content, bodyStart)
			if bodyEnd < 0 {
				return nil
			}
			if !vueClosingScriptTag(content, bodyEnd) {
				return nil
			}
			closeEnd := vueTagEnd(content, bodyEnd+2)
			if closeEnd < 0 {
				return nil
			}
			attrs := map[string]string{}
			last := 0
			for _, loc := range vueAttr.FindAllStringIndex(attrText, -1) {
				if strings.TrimSpace(attrText[last:loc[0]]) != "" {
					return nil
				}
				a := vueAttr.FindStringSubmatch(attrText[loc[0]:loc[1]])
				value := a[2]
				if value == "" {
					value = a[3]
				}
				name := strings.ToLower(a[1])
				if _, exists := attrs[name]; exists {
					return nil
				}
				attrs[name] = value
				last = loc[1]
			}
			if strings.TrimSpace(attrText[last:]) != "" {
				return nil
			}
			_, setup := attrs["setup"]
			if setup {
				if seenSetup {
					return nil
				}
				seenSetup = true
			} else {
				if seenPlain {
					return nil
				}
				seenPlain = true
			}
			for name := range attrs {
				if name != "setup" && name != "lang" {
					return nil
				}
			}
			lang := attrs["lang"]
			if lang != "" && lang != "js" && lang != "ts" {
				return nil
			}
			blocks = append(blocks, vueScript{start: bodyStart, end: bodyEnd, ts: lang == "ts"})
			pos = closeEnd + 1
			continue
		}
		if content[end-1] != '/' {
			depth++
		}
		pos = end + 1
	}
	return blocks
}

func vueTagEnd(content []byte, start int) int {
	var quote byte
	for i := start; i < len(content); i++ {
		if quote != 0 {
			if content[i] == quote {
				quote = 0
			}
			continue
		}
		if content[i] == '\'' || content[i] == '"' {
			quote = content[i]
		} else if content[i] == '>' {
			return i
		}
	}
	return -1
}

func indexFold(content []byte, start int, needle []byte) int {
	for i := start; i+len(needle) <= len(content); i++ {
		if strings.EqualFold(string(content[i:i+len(needle)]), string(needle)) {
			return i
		}
	}
	return -1
}

// vueScriptEnd finds a closing tag only outside JavaScript strings/comments.
// Vue's HTML boundary is not syntax inside the embedded script.
func vueScriptEnd(content []byte, start int) int {
	var quote byte
	for i := start; i < len(content); i++ {
		c := content[i]
		if quote != 0 {
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' || c == '`' {
			quote = c
			continue
		}
		if c == '/' && i+1 < len(content) && content[i+1] == '/' {
			for i < len(content) && content[i] != '\n' {
				i++
			}
			continue
		}
		if c == '/' && i+1 < len(content) && content[i+1] == '*' {
			i += 2
			for i+1 < len(content) && !(content[i] == '*' && content[i+1] == '/') {
				i++
			}
			if i+1 >= len(content) {
				return -1
			}
			i++
			continue
		}
		if c == '/' && i+1 < len(content) && vueRegexPrefix(content, start, i) {
			i++
			inClass := false
			for i < len(content) {
				if content[i] == '\\' {
					i += 2
					continue
				}
				if content[i] == '[' {
					inClass = true
				} else if content[i] == ']' {
					inClass = false
				} else if content[i] == '/' && !inClass {
					for i+1 < len(content) && ((content[i+1] >= 'a' && content[i+1] <= 'z') || (content[i+1] >= 'A' && content[i+1] <= 'Z')) {
						i++
					}
					break
				}
				i++
			}
			continue
		}
		if c == '<' && i+8 <= len(content) && strings.EqualFold(string(content[i:i+8]), "</script") {
			if i+8 == len(content) || content[i+8] == '>' || content[i+8] == '/' || content[i+8] == ' ' || content[i+8] == '\t' || content[i+8] == '\r' || content[i+8] == '\n' {
				return i
			}
		}
	}
	return -1
}

func vueRegexPrefix(content []byte, start, slash int) bool {
	for i := slash - 1; i >= start; i-- {
		switch content[i] {
		case ' ', '\t', '\r', '\n':
			continue
		case '=', '(', '[', '{', ',', ':', ';', '!', '&', '|', '?':
			return true
		default:
			j := i
			for j >= start && ((content[j] >= 'a' && content[j] <= 'z') || (content[j] >= 'A' && content[j] <= 'Z')) {
				j--
			}
			word := strings.ToLower(string(content[j+1 : i+1]))
			return word == "return" || word == "throw" || word == "case" || word == "delete" || word == "void" || word == "typeof" || word == "yield" || word == "await"
		}
	}
	return true
}

func vueClosingScriptTag(content []byte, start int) bool {
	for i := start + 8; i < len(content); i++ {
		if content[i] == '>' {
			return strings.TrimSpace(string(content[start+8:i])) == ""
		}
		if content[i] != ' ' && content[i] != '\t' && content[i] != '\r' && content[i] != '\n' {
			return false
		}
	}
	return false
}

func (*VueAdapter) Parse(ctx context.Context, logicalPath string, content []byte) (graph.ParsedFile, error) {
	out := graph.ParsedFile{Language: "vue", FileTokens: computeFileTokens(content)}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	for _, block := range vueScripts(content) {
		masked := bytes.Repeat([]byte{' '}, len(content))
		for i, b := range content {
			if b == '\n' || b == '\r' {
				masked[i] = b
			}
		}
		copy(masked[block.start:block.end], content[block.start:block.end])
		ext := ".js"
		if block.ts {
			ext = ".ts"
		}
		parsed, err := NewTypeScript().Parse(ctx, logicalPath+"#script"+ext, masked)
		if err != nil {
			return out, err
		}
		for _, symbol := range parsed.Symbols {
			symbol.Language = "vue"
			symbol.StableKey = strings.Replace(symbol.StableKey, ":typescript:", ":vue:", 1)
			out.Symbols = append(out.Symbols, symbol)
		}
		out.Imports = append(out.Imports, parsed.Imports...)
		out.References = append(out.References, parsed.References...)
	}
	return out, nil
}
