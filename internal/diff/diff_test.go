package diff

import (
	"fmt"
	"strings"
	"testing"
)

// render prints rows in a compact form for comparison:
//
//	"  text"            context
//	"- text"            deleted
//	"+ text"            inserted
//	"~ old => new"      edited, with changed words in brackets
//	"< text @f:n"       deleted here, moved to line n of file f
//	"> text @f:n"       inserted here, moved from line n of file f
//
// A moved line that was edited on its way has its changed words in brackets.
func render(f *File) string {
	var b strings.Builder
	for _, r := range f.Rows {
		switch r.Kind {
		case Context:
			fmt.Fprintf(&b, "  %s\n", f.New[r.New])
		case Delete:
			if r.MovedTo != nil {
				fmt.Fprintf(&b, "< %s @%d:%d\n", bracket(f.Old[r.Old], r.OldMarks), r.MovedTo.File, r.MovedTo.Line)
			} else {
				fmt.Fprintf(&b, "- %s\n", f.Old[r.Old])
			}
		case Insert:
			if r.MovedFrom != nil {
				fmt.Fprintf(&b, "> %s @%d:%d\n", bracket(f.New[r.New], r.NewMarks), r.MovedFrom.File, r.MovedFrom.Line)
			} else {
				fmt.Fprintf(&b, "+ %s\n", f.New[r.New])
			}
		case Change:
			fmt.Fprintf(&b, "~ %s => %s\n", bracket(f.Old[r.Old], r.OldMarks), bracket(f.New[r.New], r.NewMarks))
		}
	}
	// Trailing spaces are dropped so expectations survive editors that strip them.
	out := strings.Split(b.String(), "\n")
	for i, l := range out {
		out[i] = strings.TrimRight(l, " ")
	}
	return strings.Join(out, "\n")
}

func bracket(s string, marks []Mark) string {
	for i := len(marks) - 1; i >= 0; i-- {
		m := marks[i]
		s = s[:m.Start] + "[" + s[m.Start:m.End] + "]" + s[m.End:]
	}
	return s
}

func lines(s string) []string { return Lines(strings.TrimPrefix(s, "\n")) }

func check(t *testing.T, f *File, want string) {
	t.Helper()
	if got := render(f); got != strings.TrimPrefix(want, "\n") {
		t.Errorf("got:\n%s\nwant:%s", got, want)
	}
}

func TestEditedLinesPairBySimilarity(t *testing.T) {
	f := &File{
		Old: lines("start\ncount := 1\nprocess(a, b, c)\nend\n"),
		New: lines("start\nreset()\nprocess(a, b, c, d)\nend\n"),
	}
	diffFiles([]*File{f})
	check(t, f, `
  start
- count := 1
+ reset()
~ process(a, b, c) => process(a, b, c[, d])
  end
`)
	if f.Added != 2 || f.Removed != 2 {
		t.Errorf("Added = %d, Removed = %d", f.Added, f.Removed)
	}
}

// The brace between the old and new statements is unchanged, but it must
// not keep the assignment above it from pairing with its edit below it.
func TestRewrittenFunction(t *testing.T) {
	f := &File{
		Old: lines(`
func (p Policy) Next(attempt int) time.Duration {
    if attempt > p.MaxAttempts {
        return 0
    }
    d := p.Base << attempt
    return d
}`),
		New: lines(`
func (p Policy) Next(attempt int) time.Duration {
    d := p.Base << uint(attempt)
    if d > p.Cap {
        d = p.Cap
    }
    return p.jitter(d)
}`),
	}
	diffFiles([]*File{f})
	check(t, f, `
  func (p Policy) Next(attempt int) time.Duration {
-     if attempt > p.MaxAttempts {
-         return 0
-     }
~     d := p.Base << attempt =>     d := p.Base << [uint(]attempt[)]
+     if d > p.Cap {
+         d = p.Cap
+     }
~     return d =>     return [p.jitter(]d[)]
  }
`)
}

func TestWordMarks(t *testing.T) {
	tests := []struct{ a, b, wantA, wantB string }{
		{"MaxAttempts int", "MaxAttempts uint", "MaxAttempts [int]", "MaxAttempts [uint]"},
		{"Base time.Duration", "Base, Cap time.Duration", "Base time.Duration", "Base[, Cap ]time.Duration"},
		{"a  b", "a b", "a[  ]b", "a[ ]b"},
		{"x := héllo(1)", "x := wörld(1)", "x := [héllo](1)", "x := [wörld](1)"},
	}
	for _, tt := range tests {
		am, bm := wordMarks(tt.a, tt.b)
		if a, b := bracket(tt.a, am), bracket(tt.b, bm); a != tt.wantA || b != tt.wantB {
			t.Errorf("wordMarks(%q, %q) = %q, %q", tt.a, tt.b, a, b)
		}
	}
}

func TestMoveWithinFile(t *testing.T) {
	f := &File{
		Old: lines(`
package p

func clamp(d, max time.Duration) time.Duration {
	if d > max { return max }
	return d
}

func a() {}

func b() {}
`),
		New: lines(`
package p

func a() {}

func b() {}

	func clamp(d, max time.Duration) time.Duration {
		if d > max { return max }
		return d
	}
`),
	}
	diffFiles([]*File{f})
	check(t, f, `
  package p

< func clamp(d, max time.Duration) time.Duration { @0:6
<     if d > max { return max } @0:7
<     return d @0:8
< } @0:9
-
  func a() {}

  func b() {}
+
>     func clamp(d, max time.Duration) time.Duration { @0:2
>         if d > max { return max } @0:3
>         return d @0:4
>     } @0:5
`)
}

// A line diff may align the braces of a moved function with those of an
// unrelated one. The move must still cover the whole function, and the
// lines that lose their partner count as deleted.
func TestMoveExtendsOverAlignedBraces(t *testing.T) {
	clamp := []string{
		"func clamp(d, max time.Duration) time.Duration {",
		"    if d > max {",
		"        return max",
		"    }",
		"    return d",
		"}",
	}
	total := []string{
		"func total(values []int) int {",
		"    for _, v := range values {",
		"        sum += v",
		"    }",
		"    return sum",
		"}",
	}
	f := &File{
		Old: append(append(append([]string{}, clamp...), ""), total...),
		New: append([]string{"package p"}, clamp...),
	}
	// Only the braces of total are aligned, with the braces of the new clamp.
	m := match{make([]int, len(f.Old)), make([]int, len(f.New))}
	for i := range m.oldTo {
		m.oldTo[i] = -1
	}
	for j := range m.newFrom {
		m.newFrom[j] = -1
	}
	m.oldTo[10], m.newFrom[4] = 4, 10
	m.oldTo[12], m.newFrom[6] = 6, 12

	movedTo, movedFrom := findMoves([]*File{f}, []match{m})
	for i := range clamp {
		if to := movedTo[0][i]; to == nil || to.Line != i+1 {
			t.Errorf("old line %d moved to %+v, want new line %d", i, to, i+1)
		}
		if from := movedFrom[0][i+1]; from == nil || from.Line != i {
			t.Errorf("new line %d moved from %+v, want old line %d", i+1, from, i)
		}
	}
	if m.oldTo[10] != -1 || m.oldTo[12] != -1 {
		t.Errorf("braces of total are still aligned: %v", m.oldTo)
	}
}

// Two lines that share only a keyword are not one edited line, while a
// changed type name is.
func TestKeywordsCountLess(t *testing.T) {
	f := &File{
		Old: lines("a\nreturn sum\nb\nMaxAttempts int\nc\n"),
		New: lines("a\nreturn d\nb\nMaxAttempts uint\nc\n"),
	}
	diffFiles([]*File{f})
	check(t, f, `
  a
- return sum
+ return d
  b
~ MaxAttempts [int] => MaxAttempts [uint]
  c
`)
}

// The added loop starts with the same line as the loop after it. A plain
// line diff reports the body, the closing brace and the next loop's first
// line as added. The block must be reported as one whole loop.
func TestAddedBlockBoundaries(t *testing.T) {
	f := &File{
		Old: lines("func a() {\n}\n\nfor a {\n    one()\n}\nend\n"),
		New: lines("func a() {\n}\n\nfor a {\n    zero()\n}\nfor a {\n    one()\n}\nend\n"),
	}
	diffFiles([]*File{f})
	check(t, f, `
  func a() {
  }

+ for a {
+     zero()
+ }
  for a {
      one()
  }
  end
`)
}

func TestMoveAcrossFiles(t *testing.T) {
	helper := "func helper(values []int) int {\n\treturn len(values) * 2\n}\n"
	a := &File{Old: Lines("package a\n\n" + helper + "\nvar x = 1\n"), New: Lines("package a\n\nvar x = 1\n")}
	b := &File{Old: Lines("package b\n"), New: Lines("package b\n\n" + helper)}
	diffFiles([]*File{a, b})
	check(t, a, `
  package a

< func helper(values []int) int { @1:2
<     return len(values) * 2 @1:3
< } @1:4
-
  var x = 1
`)
	check(t, b, `
  package b
+
> func helper(values []int) int { @0:2
>     return len(values) * 2 @0:3
> } @0:4
`)
}

func TestEditedLinesMoveWithTheirBlock(t *testing.T) {
	a := &File{
		Old: lines(`
keep
  void run() {
    auto first = compute(input, 1);
    auto second = compute(first, 2);
    auto result = parent.lookup(second);
    }
    auto third = compute(result, 3);
    auto fourth = compute(third, 4);
  }
`),
		New: lines(`
keep
`),
	}
	b := &File{
		Old: lines(`
top
bottom
`),
		New: lines(`
top
void run() {
  auto first = compute(input, 1);
  auto second = compute(first, 2);
  auto result = storage->lookup(second);
  audit(result);
  }
  auto third = compute(result, 3);
  auto fourth = compute(third, 4);
}
bottom
`),
	}
	diffFiles([]*File{a, b})
	// The edited line and the brace beside it belong to the move. The
	// added line does not.
	check(t, a, `
  keep
<   void run() { @1:1
<     auto first = compute(input, 1); @1:2
<     auto second = compute(first, 2); @1:3
<     auto result = [parent.]lookup(second); @1:4
<     } @1:6
<     auto third = compute(result, 3); @1:7
<     auto fourth = compute(third, 4); @1:8
<   } @1:9
`)
	check(t, b, `
  top
> void run() { @0:1
>   auto first = compute(input, 1); @0:2
>   auto second = compute(first, 2); @0:3
>   auto result = [storage->]lookup(second); @0:4
+   audit(result);
>   } @0:5
>   auto third = compute(result, 3); @0:6
>   auto fourth = compute(third, 4); @0:7
> } @0:8
  bottom
`)
}

func TestSmallBlocksAreNotMoves(t *testing.T) {
	f := &File{Old: lines("a {\n}\nmiddle\n"), New: lines("middle\na {\n}\n")}
	diffFiles([]*File{f})
	for _, r := range f.Rows {
		if r.MovedTo != nil || r.MovedFrom != nil {
			t.Fatalf("unexpected move in:\n%s", render(f))
		}
	}
}

func TestAddedAndDeletedFiles(t *testing.T) {
	added := &File{New: lines("one\ntwo\n")}
	deleted := &File{Old: lines("three\n")}
	empty := &File{}
	diffFiles([]*File{added, deleted, empty})
	check(t, added, "+ one\n+ two\n")
	check(t, deleted, "- three\n")
	check(t, empty, "")
}

func TestLines(t *testing.T) {
	got := Lines("a\tb\r\n\tc\n\nlast")
	want := []string{"a   b", "    c", "", "last"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("Lines = %q, want %q", got, want)
	}
	if Lines("") != nil {
		t.Error("Lines of empty text is not empty")
	}
}

func TestManyUniqueLines(t *testing.T) {
	var old, new []string
	for i := range 70000 {
		old = append(old, fmt.Sprint("line ", i))
		new = append(new, fmt.Sprint("line ", i))
	}
	new[60000] = "edited line"
	f := &File{Old: old, New: new}
	diffFiles([]*File{f})
	if f.Added != 1 || f.Removed != 1 || len(f.Rows) != 70000 {
		t.Errorf("Added = %d, Removed = %d, rows = %d", f.Added, f.Removed, len(f.Rows))
	}
}

func TestMerge3(t *testing.T) {
	base := lines("one\ntwo\nthree\nfour\nfive\nsix\n")
	tests := []struct {
		name         string
		ours, theirs string
		want         string
		conflicts    int
	}{
		{"only theirs changed", "one\ntwo\nthree\nfour\nfive\nsix\n", "one\nTWO\nthree\nfour\nfive\nsix\n",
			"one TWO three four five six", 0},
		{"only ours changed", "one\ntwo\nthree\nfour\nFIVE\nsix\n", "one\ntwo\nthree\nfour\nfive\nsix\n",
			"one two three four FIVE six", 0},
		{"different lines changed", "one\ntwo\nthree\nfour\nFIVE\nsix\n", "zero\none\nTWO\nthree\nfour\nfive\nsix\n",
			"zero one TWO three four FIVE six", 0},
		// Changes to neighboring lines have no unchanged line between
		// them, so they count as one place.
		{"neighboring lines changed", "one\ntwo\nthree\nfour\nFIVE\nsix\n", "one\ntwo\nthree\nfour\nfive\n",
			"one two three four FIVE six", 1},
		{"the same change on both sides", "one\nTWO\nthree\nfour\nfive\nsix\n", "one\nTWO\nthree\nfour\nfive\nsix\n",
			"one TWO three four five six", 0},
		{"the same line changed differently", "one\nours\nthree\nfour\nfive\nsix\n", "one\ntheirs\nthree\nfour\nfive\nsix\n",
			"one ours three four five six", 1},
	}
	for _, tt := range tests {
		got, conflicts := Merge3(base, lines(tt.ours), lines(tt.theirs))
		if s := strings.Join(got, " "); s != tt.want || conflicts != tt.conflicts {
			t.Errorf("%s: merged %q with %d conflicts, want %q with %d", tt.name, s, conflicts, tt.want, tt.conflicts)
		}
	}
}

// A block that loses the braces around it changes in its indentation
// only. Two of its lines equal other lines of the block at their new
// indentation: the report in the first check with the one in the second.
// The lines still pair with the ones that they became. Closing braces
// all look alike without their indentation, so the one that goes at the
// end is the first of them and not the last.
func TestReindentedBlockStaysInPlace(t *testing.T) {
	f := &File{
		Old: lines(`
func run() {
    {
        if err := open(name); err != nil {
            if verbose {
                report(err)
            }
        }
        value := compute(name)
        if err := write(value); err != nil {
            report(err)
        }
    }
}
`),
		New: lines(`
func run() {
    if err := open(name); err != nil {
        if verbose {
            report(err)
        }
    }
    value := compute(name)
    if err := write(value); err != nil {
        report(err)
    }
}
`),
	}
	diffFiles([]*File{f})
	check(t, f, `
  func run() {
-     {
~     [    ]if err := open(name); err != nil { =>     if err := open(name); err != nil {
~         [    ]if verbose { =>         if verbose {
~             [    ]report(err) =>             report(err)
~         [    ]} =>         }
~     [    ]} =>     }
~     [    ]value := compute(name) =>     value := compute(name)
~     [    ]if err := write(value); err != nil { =>     if err := write(value); err != nil {
~         [    ]report(err) =>         report(err)
-         }
      }
  }
`)
}

// A brace of the old body equals a brace of the new one. Pairing the two
// would show the new body in two parts, around the brace.
func TestLoneBraceDoesNotSplitRewrite(t *testing.T) {
	f := &File{
		Old: lines(`
func sync() {
    state := load()
    if state.stale() {
        return
    }
    batch := parse(state)
    store(batch)
}`),
		New: lines(`
func sync() {
    for _, item := range pending() {
        emit(item)
    }
    done()
}`),
	}
	diffFiles([]*File{f})
	check(t, f, `
  func sync() {
-     state := load()
-     if state.stale() {
-         return
-     }
-     batch := parse(state)
-     store(batch)
+     for _, item := range pending() {
+         emit(item)
+     }
+     done()
  }
`)
}

func TestBraceBesideEditedLineIsUnchanged(t *testing.T) {
	f := &File{
		Old: lines("start\nif ready(a) {\n    run(a)\n}\nfinish(a)\nend\n"),
		New: lines("start\nif ready(a, b) {\n    run(a, b)\n}\nfinish(a, b)\nend\n"),
	}
	diffFiles([]*File{f})
	check(t, f, `
  start
~ if ready(a) { => if ready(a[, b]) {
~     run(a) =>     run(a[, b])
  }
~ finish(a) => finish(a[, b])
  end
`)
}

func TestInsertedLinesFollowEditedLine(t *testing.T) {
	f := &File{
		Old: lines("start\ntotal := sum(a)\ndrain(queue)\nflush()\nend\n"),
		New: lines("start\ntotal := sum(a, b)\nnotify(user)\nend\n"),
	}
	diffFiles([]*File{f})
	check(t, f, `
  start
~ total := sum(a) => total := sum(a[, b])
+ notify(user)
- drain(queue)
- flush()
  end
`)
}

// A line that one file deleted equals a line inside a block that moved
// from another file. The block is the longer match, so it has the line.
func TestLongMoveBeatsShortOne(t *testing.T) {
	field := "srsMetricsObjectParams(srsMetricsObjectParams),"
	block := "Consumer::Consumer(Params params)\n    : objectId(params.objectId),\n      " + field +
		"\n      callback(params.takeCallback()) {}\n"
	a := &File{Old: Lines("Prefetcher::Prefetcher()\n    : ready(false),\n      " + field + "\n      done(true) {}\n"),
		New: Lines("Prefetcher::Prefetcher()\n    : ready(false),\n      done(true) {}\n")}
	b := &File{Old: Lines("namespace b {\n" + block + "}  // namespace b\n"), New: Lines("namespace b {\n}  // namespace b\n")}
	c := &File{New: Lines("namespace c {\n" + block + "}  // namespace c\n")}
	diffFiles([]*File{a, b, c})
	check(t, b, `
  namespace b {
< Consumer::Consumer(Params params) @2:1
<     : objectId(params.objectId), @2:2
<       srsMetricsObjectParams(srsMetricsObjectParams), @2:3
<       callback(params.takeCallback()) {} @2:4
  }  // namespace b
`)
	for _, r := range a.Rows {
		if r.MovedTo != nil {
			t.Errorf("line %d of a is shown as moved", r.Old+1)
		}
	}
}
