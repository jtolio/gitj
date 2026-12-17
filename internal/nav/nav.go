// Package nav finds where the names in the files of a commit are defined
// and used.
//
// A search for text lists the lines of any file that contain a word. A
// search for definitions parses the files with such a line, in the
// languages that have a parser, and lists the places where their syntax
// trees define that name. Neither tells which definition a use means.
package nav

import (
	"context"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
)

// Source provides the files of one commit.
type Source interface {
	// Grep returns, by path, the lines that contain word as a whole
	// word, counted from 0. more says that it left lines out.
	Grep(ctx context.Context, word string) (lines map[string][]int, more bool, err error)
	// Lines returns the lines of a file, and a key that is the same
	// wherever the file has the same content.
	Lines(path string) (lines []string, key string, ok bool)
}

// Def is a definition of a name in a file.
type Def struct {
	Name string
	Kind string // such as "function", "class" or "var"
	// Line and Col are where the name is, counted from 0, with Col in
	// bytes. Start and End are the first and the last line of the whole
	// definition.
	Line, Col  int
	Start, End int
	// Local is set for a variable or a parameter that only the code
	// around it can name.
	Local bool
	scope int // index of the innermost scope around the name, or -1 for the file
}

type pos struct{ line, col int }

func (p pos) before(q pos) bool { return p.line < q.line || p.line == q.line && p.col < q.col }

// span is the text from start up to end.
type span struct{ start, end pos }

func (s span) contains(p pos) bool { return !p.before(s.start) && p.before(s.end) }

// Index holds what is known about one file.
type Index struct {
	Defs     []Def  // in the order of the file
	scopes   []span // the blocks that limit where a local name is visible
	parent   []int  // the scope around each scope, or -1
	comments []span
}

// finish orders the parts of an index and puts every definition in its
// scope.
func (x *Index) finish() *Index {
	order := func(a, b span) int {
		switch {
		case a.start.before(b.start):
			return -1
		case b.start.before(a.start):
			return 1
		case b.end.before(a.end): // the outer of two scopes comes first
			return -1
		case a.end.before(b.end):
			return 1
		}
		return 0
	}
	slices.SortFunc(x.scopes, order)
	x.scopes = slices.Compact(x.scopes)
	slices.SortFunc(x.comments, order)
	x.parent = make([]int, len(x.scopes))
	var open []int
	for i, s := range x.scopes {
		for len(open) > 0 && !x.scopes[open[len(open)-1]].contains(s.start) {
			open = open[:len(open)-1]
		}
		x.parent[i] = -1
		if len(open) > 0 {
			x.parent[i] = open[len(open)-1]
		}
		open = append(open, i)
	}
	slices.SortStableFunc(x.Defs, func(a, b Def) int {
		return order(span{start: pos{a.Line, a.Col}}, span{start: pos{b.Line, b.Col}})
	})
	// Of two definitions at one place, the first has the better kind.
	x.Defs = slices.CompactFunc(x.Defs, func(a, b Def) bool { return a.Line == b.Line && a.Col == b.Col })
	for i := range x.Defs {
		d := &x.Defs[i]
		d.scope = x.scopeAt(pos{d.Line, d.Col})
		d.Local = d.scope >= 0 && (d.Kind == "var" || d.Kind == "parameter")
	}
	return x
}

// scopeAt returns the innermost scope at a position, or -1.
func (x *Index) scopeAt(p pos) int {
	at := -1
	for i, s := range x.scopes {
		if p.before(s.start) {
			break
		}
		if s.contains(p) {
			at = i
		}
	}
	return at
}

// commented reports whether a position is in a comment.
func (x *Index) commented(p pos) bool {
	i := sort.Search(len(x.comments), func(i int) bool { return p.before(x.comments[i].end) })
	return i < len(x.comments) && x.comments[i].contains(p)
}

// defAt returns the definition whose name is at a position, or nil.
func (x *Index) defAt(line, col int) *Def {
	for i := range x.Defs {
		if d := &x.Defs[i]; d.Line == line && d.Col == col {
			return d
		}
	}
	return nil
}

// locals returns the definitions of the local variables and parameters
// with a name whose scope a position is in.
func (x *Index) locals(p pos, name string) []*Def {
	var found []*Def
	for i := range x.Defs {
		d := &x.Defs[i]
		if !d.Local || d.Name != name {
			continue
		}
		for s := x.scopeAt(p); s >= 0; s = x.parent[s] {
			if s == d.scope {
				found = append(found, d)
			}
		}
	}
	return found
}

// Cache keeps the indexes of files by the key of their content.
type Cache struct {
	mu sync.Mutex
	m  map[string]*Index
}

// maxCached is the number of indexes that a cache holds before it starts
// over.
const maxCached = 20000

func (c *Cache) index(key, path string, lines []string) *Index {
	key += "\x00" + path // the language depends on the name
	c.mu.Lock()
	x := c.m[key]
	c.mu.Unlock()
	if x != nil {
		return x
	}
	if x = parseTree(path, lines); x == nil {
		return nil
	}
	x.finish()
	c.mu.Lock()
	if c.m == nil || len(c.m) >= maxCached {
		c.m = map[string]*Index{}
	}
	c.m[key] = x
	c.mu.Unlock()
	return x
}

// Navigator answers questions about the names in the files of a commit.
type Navigator struct {
	Source
	Cache *Cache
}

// Result is a line that a search found.
type Result struct {
	Path      string
	Line, Col int    // counted from 0, with Col in bytes
	Text      string // the line
	Def       *Def   // the definition on the line, for a search for definitions
}

// file returns the lines and the index of a file. It reports false for
// a file that is missing or in a language without a parser.
func (n Navigator) file(path string) ([]string, *Index, bool) {
	if !Supported(path) {
		return nil, nil, false
	}
	lines, key, ok := n.Lines(path)
	if !ok {
		return nil, nil, false
	}
	x := n.Cache.index(key, path, lines)
	return lines, x, x != nil
}

// Text returns the lines that contain a word as a whole word, in files
// of any kind, by path and line. more says that there are lines beyond
// those returned.
func (n Navigator) Text(ctx context.Context, word string) (results []Result, more bool, err error) {
	hits, more, err := n.Grep(ctx, word)
	if err != nil {
		return nil, false, err
	}
	for _, file := range slices.Sorted(maps.Keys(hits)) {
		lines, _, ok := n.Lines(file)
		if !ok {
			continue
		}
		for _, line := range slices.Compact(slices.Sorted(slices.Values(hits[file]))) {
			if line < len(lines) {
				results = append(results, Result{Path: file, Line: line, Text: lines[line]})
			}
		}
	}
	return results, more, ctx.Err()
}

// named returns the definitions with a name in the files that have a
// parser, except those of local variables, by path and line.
func (n Navigator) named(ctx context.Context, name string) ([]Result, error) {
	hits, _, err := n.Grep(ctx, name)
	if err != nil {
		return nil, err
	}
	var (
		mu      sync.Mutex
		wg      sync.WaitGroup
		slot    = make(chan struct{}, 8) // files parsed at a time
		results []Result
	)
	for file := range hits {
		if !Supported(file) {
			continue
		}
		wg.Add(1)
		slot <- struct{}{}
		go func() {
			defer func() { <-slot; wg.Done() }()
			lines, x, ok := n.file(file)
			if !ok || ctx.Err() != nil {
				return
			}
			for i := range x.Defs {
				if d := &x.Defs[i]; d.Name == name && !d.Local && d.Line < len(lines) {
					mu.Lock()
					results = append(results, Result{file, d.Line, d.Col, lines[d.Line], d})
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	slices.SortFunc(results, func(a, b Result) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		return a.Line - b.Line
	})
	return results, ctx.Err()
}

// Definitions returns the definitions with a name that code at a
// position of a file can refer to: the local variables and parameters of
// the scopes around the position, and then every other definition with
// that name, in any file and any language. A parser does not tell which
// of them the code means.
func (n Navigator) Definitions(ctx context.Context, file string, line, col int, name string) ([]Result, error) {
	var defs []Result
	if lines, x, ok := n.file(file); ok {
		for _, d := range x.locals(pos{line, col}, name) {
			if d.Line < len(lines) {
				defs = append(defs, Result{file, d.Line, d.Col, lines[d.Line], d})
			}
		}
	}
	named, err := n.named(ctx, name)
	return append(defs, named...), err
}

// Outline returns the definitions in a file that are not local.
func (n Navigator) Outline(file string) []Result {
	lines, x, ok := n.file(file)
	if !ok {
		return nil
	}
	var out []Result
	for i := range x.Defs {
		if d := &x.Defs[i]; !d.Local && d.Line < len(lines) {
			out = append(out, Result{file, d.Line, d.Col, lines[d.Line], d})
		}
	}
	return out
}

// Limits of what Doc returns.
const (
	maxDocComment   = 12
	maxDocSignature = 8
)

// Doc returns the lines that describe a definition: the comment directly
// above it and its first lines up to the end of its parameters.
func (n Navigator) Doc(r Result) []string {
	lines, x, ok := n.file(r.Path)
	if !ok || r.Def == nil || r.Def.Line >= len(lines) {
		return nil
	}
	start := min(r.Def.Start, r.Def.Line)
	first := start
	for first > 0 && start-first < maxDocComment {
		text := lines[first-1]
		indent := len(text) - len(strings.TrimLeft(text, " "))
		if indent == len(text) || !x.commented(pos{first - 1, indent}) {
			break
		}
		first--
	}
	// The signature runs on while a parenthesis is open.
	end, depth := start, 0
	for ; end < len(lines) && end-start < maxDocSignature; end++ {
		depth += strings.Count(lines[end], "(") - strings.Count(lines[end], ")")
		if end >= r.Def.Line && depth <= 0 {
			end++
			break
		}
	}
	doc := slices.Clone(lines[first:min(end, len(lines))])
	// The lines keep their indentation relative to each other.
	indent := 1 << 30
	for _, l := range doc {
		if strings.TrimSpace(l) != "" {
			indent = min(indent, len(l)-len(strings.TrimLeft(l, " ")))
		}
	}
	for i, l := range doc {
		doc[i] = l[min(indent, len(l)):]
	}
	if n := len(doc) - 1; n >= 0 {
		doc[n] = strings.TrimRight(strings.TrimSuffix(strings.TrimRight(doc[n], " "), "{"), " ")
	}
	return doc
}
