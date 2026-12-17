package nav

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// files is a Source over files in memory, by path.
type files map[string]string

func (f files) Grep(_ context.Context, word string) (map[string][]int, bool, error) {
	hits := map[string][]int{}
	for path, text := range f {
		for i, line := range strings.Split(text, "\n") {
			if regexp.MustCompile(`\b` + word + `\b`).MatchString(line) {
				hits[path] = append(hits[path], i)
			}
		}
	}
	return hits, false, nil
}

func (f files) Lines(path string) ([]string, string, bool) {
	text, ok := f[path]
	return strings.Split(text, "\n"), text, ok
}

var tree = files{
	"store/store.go": `package store

// Open opens the store at a path.
// It fails when the path is taken.
func Open(path string,
	flags int) (*Store, error) {
	s := &Store{path: path}
	return s, s.load()
}

type Store struct{ path string }

func (s *Store) load() error { return nil }

var Limit = 10

func (s *Store) at(path string) bool { return s.path == path }
`,
	"cache/cache.go": `package cache

func Open(size int) *Cache { return nil }

// A string that says Open is not a use: "Open".
type Cache struct{}
`,
	"main.go": `package main

import "example.com/x/store"

func main() {
	s, err := store.Open("x", 0)
	helper(s, store.Limit, err)
}

func helper(s *store.Store, err error) {}
`,
	"lib/shape.h": `class Shape {
 public:
  // Area returns the area.
  virtual double Area() const;
};
#define LIMIT 10
`,
	"lib/shape.cc": `#include "shape.h"
double Shape::Area() const {
  double limit = LIMIT;
  return limit;
}
`,
	"src/server/autogate.h": `class Autogate {
 public:
  static bool isEnabled(AutogateKey key);
};
`,
	"src/server/autogate.c++": `#include "autogate.h"
bool Autogate::isEnabled(AutogateKey key) {
  return true;
}
`,
	"src/api/flags.js": `function isEnabled(flag) {
  return true;
}
`,
	"src/sched/pipeline.c++": `void run() {
  if (Autogate::isEnabled(AutogateKey::X)) {}
}
`,
	"tool.pl": `# sub build is not this one
sub build {
}
build();
`,
}

func navigator() Navigator { return Navigator{tree, &Cache{}} }

// at finds the first occurrence of word in a file after the text before.
func at(t *testing.T, path, before, word string) (line, col int) {
	t.Helper()
	text := tree[path]
	i := strings.Index(text, before)
	j := strings.Index(text[i+len(before):], word)
	if i < 0 || j < 0 {
		t.Fatalf("%q after %q is not in %s", word, before, path)
	}
	head := text[:i+len(before)+j]
	return strings.Count(head, "\n"), len(head) - strings.LastIndexByte(head, '\n') - 1
}

func show(results []Result) string {
	var out []string
	for _, r := range results {
		s := fmt.Sprintf("%s:%d", r.Path, r.Line+1)
		if r.Def != nil {
			s += " " + r.Def.Kind
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}

func TestDefinitions(t *testing.T) {
	n := navigator()
	for _, c := range []struct {
		path, before, word string
		want               string
	}{
		// The local variables and parameters of the scopes around a name
		// come first, also where the name is a field.
		{"store/store.go", "return ", "s", "store/store.go:7 var"},
		{"store/store.go", "&Store{path: ", "path", "store/store.go:5 var"},
		{"store/store.go", "return s.", "path", "store/store.go:17 var"},
		{"lib/shape.cc", "return ", "limit", "lib/shape.cc:3 var"},
		// A local variable of another function is not listed.
		{"store/store.go", "load() ", "error", ""},
		{"main.go", "helper(", "s", "main.go:6 var"},
		// Then come all other definitions with that name, in every
		// language, wherever the name is taken from.
		{"main.go", "store.Open", "helper", "main.go:10 function"},
		{"main.go", "store.", "Open", "cache/cache.go:3 function, store/store.go:5 function"},
		{"main.go", "*store.", "Store", "store/store.go:11 type"},
		{"main.go", "s, ", "Limit", "store/store.go:15 var"},
		{"lib/shape.cc", "Shape::", "Area", "lib/shape.cc:2 method, lib/shape.h:4 function"},
		{"lib/shape.cc", "limit = ", "LIMIT", "lib/shape.h:6 macro"},
		{"src/sched/pipeline.c++", "Autogate::", "isEnabled", "src/api/flags.js:1 function, src/server/autogate.c++:2 method, src/server/autogate.h:3 function"},
		// A file without a parser has no definitions.
		{"tool.pl", "}\n", "build", ""},
	} {
		line, col := at(t, c.path, c.before, c.word)
		defs, err := n.Definitions(context.Background(), c.path, line, col, c.word)
		if err != nil {
			t.Fatal(err)
		}
		if got := show(defs); got != c.want {
			t.Errorf("%s, %q after %q: got %s, want %s", c.path, c.word, c.before, got, c.want)
		}
	}
}

func TestText(t *testing.T) {
	n := navigator()
	for word, want := range map[string]string{
		// Every line with the word counts, in a comment, in a string and
		// in a file without a parser.
		"Open":  "cache/cache.go:3, cache/cache.go:5, main.go:6, store/store.go:3, store/store.go:5",
		"build": "tool.pl:1, tool.pl:2, tool.pl:4",
	} {
		results, _, err := n.Text(context.Background(), word)
		if err != nil {
			t.Fatal(err)
		}
		if got := show(results); got != want {
			t.Errorf("%s: got %s, want %s", word, got, want)
		}
	}
}

func TestOutlineAndDoc(t *testing.T) {
	n := navigator()
	outline := n.Outline("store/store.go")
	if got, want := show(outline), "store/store.go:1 namespace, store/store.go:5 function, store/store.go:11 type, store/store.go:13 method, store/store.go:15 var, store/store.go:17 method"; got != want {
		t.Errorf("outline: got %s, want %s", got, want)
	}
	got := strings.Join(n.Doc(outline[1]), "\n")
	want := "// Open opens the store at a path.\n// It fails when the path is taken.\nfunc Open(path string,\n\tflags int) (*Store, error)"
	if got != want {
		t.Errorf("doc: got %q, want %q", got, want)
	}
}

// Every language has a grammar that loads and a query that finds
// definitions.
func TestLanguages(t *testing.T) {
	for _, l := range languages {
		l.once.Do(l.load)
		if len(l.queries) == 0 {
			t.Errorf("%s: no query compiles", l.name)
		}
		if got, want := len(l.queries), len(l.sources()); got != want {
			t.Logf("%s: %d of %d queries compile", l.name, got, want)
		}
	}
}
