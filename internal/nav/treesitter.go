package nav

import (
	"path"
	"strings"
	"sync"
	"unsafe"

	"github.com/alexaandru/go-sitter-forest/bash"
	"github.com/alexaandru/go-sitter-forest/c"
	"github.com/alexaandru/go-sitter-forest/c_sharp"
	"github.com/alexaandru/go-sitter-forest/cpp"
	"github.com/alexaandru/go-sitter-forest/dart"
	"github.com/alexaandru/go-sitter-forest/elixir"
	golang "github.com/alexaandru/go-sitter-forest/go"
	"github.com/alexaandru/go-sitter-forest/java"
	"github.com/alexaandru/go-sitter-forest/javascript"
	"github.com/alexaandru/go-sitter-forest/kotlin"
	"github.com/alexaandru/go-sitter-forest/lua"
	"github.com/alexaandru/go-sitter-forest/php"
	"github.com/alexaandru/go-sitter-forest/python"
	"github.com/alexaandru/go-sitter-forest/ruby"
	"github.com/alexaandru/go-sitter-forest/rust"
	"github.com/alexaandru/go-sitter-forest/scala"
	"github.com/alexaandru/go-sitter-forest/starlark"
	"github.com/alexaandru/go-sitter-forest/swift"
	"github.com/alexaandru/go-sitter-forest/tsx"
	"github.com/alexaandru/go-sitter-forest/typescript"
	"github.com/alexaandru/go-sitter-forest/zig"
	ts "github.com/tree-sitter/go-tree-sitter"
)

// language is a grammar with the queries that find the definitions and
// the scopes in its syntax trees.
type language struct {
	name string
	// files lists the extensions and the whole names of its files.
	files   []string
	grammar func() unsafe.Pointer
	// query returns a query that comes with the grammar, by its name and
	// by where it is from.
	query func(name string, from ...byte) []byte
	// base is a language that this one extends, whose queries apply too.
	base string

	once    sync.Once
	lang    *ts.Language
	queries []*ts.Query
}

// To parse one more language, add its grammar here.
var languages = []*language{
	{name: "bash", files: []string{".sh", ".bash"}, grammar: bash.GetLanguage, query: bash.GetQuery},
	{name: "c", files: []string{".c"}, grammar: c.GetLanguage, query: c.GetQuery},
	{name: "c_sharp", files: []string{".cs"}, grammar: c_sharp.GetLanguage, query: c_sharp.GetQuery},
	// A header may be C++, and the C++ grammar reads C as well.
	{name: "cpp", files: []string{".cc", ".cpp", ".cxx", ".c++", ".h", ".hh", ".hpp", ".hxx", ".h++", ".ipp", ".inl"}, grammar: cpp.GetLanguage, query: cpp.GetQuery, base: "c"},
	{name: "dart", files: []string{".dart"}, grammar: dart.GetLanguage, query: dart.GetQuery},
	{name: "elixir", files: []string{".ex", ".exs"}, grammar: elixir.GetLanguage, query: elixir.GetQuery},
	{name: "go", files: []string{".go"}, grammar: golang.GetLanguage, query: golang.GetQuery},
	{name: "java", files: []string{".java"}, grammar: java.GetLanguage, query: java.GetQuery},
	{name: "javascript", files: []string{".js", ".mjs", ".cjs", ".jsx"}, grammar: javascript.GetLanguage, query: javascript.GetQuery},
	{name: "kotlin", files: []string{".kt", ".kts"}, grammar: kotlin.GetLanguage, query: kotlin.GetQuery},
	{name: "lua", files: []string{".lua"}, grammar: lua.GetLanguage, query: lua.GetQuery},
	{name: "php", files: []string{".php"}, grammar: php.GetLanguage, query: php.GetQuery},
	{name: "python", files: []string{".py", ".pyi"}, grammar: python.GetLanguage, query: python.GetQuery},
	{name: "ruby", files: []string{".rb", ".rake", "Rakefile", "Gemfile"}, grammar: ruby.GetLanguage, query: ruby.GetQuery},
	{name: "rust", files: []string{".rs"}, grammar: rust.GetLanguage, query: rust.GetQuery},
	{name: "scala", files: []string{".scala", ".sc"}, grammar: scala.GetLanguage, query: scala.GetQuery},
	{name: "starlark", files: []string{".bzl", ".bazel", ".star", "BUILD", "WORKSPACE"}, grammar: starlark.GetLanguage, query: starlark.GetQuery},
	{name: "swift", files: []string{".swift"}, grammar: swift.GetLanguage, query: swift.GetQuery},
	{name: "tsx", files: []string{".tsx"}, grammar: tsx.GetLanguage, query: tsx.GetQuery, base: "typescript"},
	{name: "typescript", files: []string{".ts", ".mts", ".cts"}, grammar: typescript.GetLanguage, query: typescript.GetQuery, base: "javascript"},
	{name: "zig", files: []string{".zig"}, grammar: zig.GetLanguage, query: zig.GetQuery},
}

var byFile, byName = map[string]*language{}, map[string]*language{}

func init() {
	for _, l := range languages {
		byName[l.name] = l
		for _, f := range l.files {
			byFile[f] = l
		}
	}
}

// languageOf returns the language of a file by its name, or nil.
func languageOf(file string) *language {
	if l := byFile[path.Ext(file)]; l != nil {
		return l
	}
	return byFile[path.Base(file)]
}

// Supported reports whether a file is in a language that has a parser.
func Supported(file string) bool { return languageOf(file) != nil }

// Language returns the name of the language of a file, such as "cpp",
// or "" for a file without a parser.
func Language(file string) string {
	if l := languageOf(file); l != nil {
		return l.name
	}
	return ""
}

// sources returns the text of the queries of a language: those of the
// language it extends, the query that tags definitions, and the queries
// that mark scopes and the names defined in them, as the editor Neovim
// and as the grammar itself have them.
func (l *language) sources() []string {
	var out []string
	if b := byName[l.base]; b != nil {
		out = b.sources()
	}
	for _, q := range [][]byte{l.query("tags", c.NativeOnly), l.query("locals", c.NvimOnly), l.query("locals", c.NativeOnly)} {
		if len(q) > 0 {
			out = append(out, string(q))
		}
	}
	return out
}

// load compiles the queries. One that the grammar does not accept, as a
// query of an extended language may be, is left out.
func (l *language) load() {
	l.lang = ts.NewLanguage(l.grammar())
	for _, src := range l.sources() {
		if q, err := ts.NewQuery(l.lang, src); err == nil {
			l.queries = append(l.queries, q)
		}
	}
}

// isName reports whether text is one name, and not a larger piece of
// syntax that a query marks.
func isName(s string) bool {
	for i := range len(s) {
		c := s[i]
		if c != '_' && (c < '0' || c > '9') && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && c < 0x80 {
			return false
		}
	}
	return s != ""
}

// parseTree builds the index of a file from its syntax tree. It returns
// nil for a file that has no parser.
func parseTree(file string, lines []string) *Index {
	l := languageOf(file)
	if l == nil {
		return nil
	}
	l.once.Do(l.load)
	src := []byte(strings.Join(lines, "\n"))
	parser := ts.NewParser()
	defer parser.Close()
	if parser.SetLanguage(l.lang) != nil {
		return nil
	}
	tree := parser.Parse(src, nil)
	if tree == nil {
		return nil
	}
	defer tree.Close()
	at := func(p ts.Point) pos { return pos{int(p.Row), int(p.Column)} }
	x := &Index{}
	root := tree.RootNode()

	// Comments are the nodes that are named so.
	cursor := tree.Walk()
	defer cursor.Close()
	for done := false; !done; {
		n := cursor.Node()
		comment := strings.Contains(n.Kind(), "comment")
		if comment {
			x.comments = append(x.comments, span{at(n.StartPosition()), at(n.EndPosition())})
		}
		if !comment && cursor.GotoFirstChild() {
			continue
		}
		for !cursor.GotoNextSibling() {
			if !cursor.GotoParent() {
				done = true
				break
			}
		}
	}

	for _, q := range l.queries {
		names := q.CaptureNames()
		qc := ts.NewQueryCursor()
		matches := qc.Matches(q, root, src)
		for m := matches.Next(); m != nil; m = matches.Next() {
			// A match of the tags query holds a definition and its name.
			// A match of a scope query holds a scope, or a name that is
			// defined.
			var def, name *ts.Node
			kind := ""
			for i := range m.Captures {
				n := &m.Captures[i].Node
				switch capture := names[m.Captures[i].Index]; {
				case capture == "local.scope":
					// A scope that is the whole file limits nothing.
					if n.StartByte() != root.StartByte() || n.EndByte() != root.EndByte() {
						x.scopes = append(x.scopes, span{at(n.StartPosition()), at(n.EndPosition())})
					}
				case capture == "name":
					name = n
				case strings.HasPrefix(capture, "definition."):
					def, kind = n, strings.TrimPrefix(capture, "definition.")
				case strings.HasPrefix(capture, "local.definition"):
					def, name = n, n
					if kind = strings.TrimPrefix(capture, "local.definition."); kind == capture {
						kind = "var"
					}
				}
			}
			if def == nil || name == nil {
				continue
			}
			if text := name.Utf8Text(src); isName(text) {
				p := at(name.StartPosition())
				x.Defs = append(x.Defs, Def{Name: text, Kind: kind, Line: p.line, Col: p.col,
					Start: int(def.StartPosition().Row), End: int(def.EndPosition().Row)})
			}
		}
		qc.Close()
	}
	return x
}
