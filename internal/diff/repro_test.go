package diff

import (
	"strings"
	"testing"
	"time"
)

// Each test here is the smallest input found for one violation.

func rowsOf(old, new []string) *File {
	f := &File{Old: old, New: new}
	diffFiles([]*File{f})
	return f
}

// A line that changed in its trailing space only is reported as a move
// without marks, to the place it already has. One letter less and it is an
// edited line.
func TestTrailingSpaceIsAMove(t *testing.T) {
	f := rowsOf([]string{"abcdefghijklmnopqrst"}, []string{"abcdefghijklmnopqrst "})
	t.Logf("20 letters:\n%s", render(f))
	if v := violations([]*File{f}); len(v) > 0 {
		t.Error(strings.Join(v, "\n"))
	}
	control := rowsOf([]string{"abcdefghijklmnopqrs"}, []string{"abcdefghijklmnopqrs "})
	t.Logf("19 letters:\n%s", render(control))
	if v := violations([]*File{control}); len(v) > 0 {
		t.Errorf("control: %s", strings.Join(v, "\n"))
	}
	inContext := rowsOf(
		[]string{"first line", "abcdefghijklmnopqrst", "last line"},
		[]string{"first line", "abcdefghijklmnopqrst ", "last line"})
	t.Logf("between unchanged lines:\n%s", render(inContext))
	if v := violations([]*File{inContext}); len(v) > 0 {
		t.Errorf("between unchanged lines: %s", strings.Join(v, "\n"))
	}
}

// Two lines that differ in trailing space only are one moved line without
// marks, across files too.
func TestTrailingSpaceMoveAcrossFiles(t *testing.T) {
	a := &File{Old: []string{"abcdefghijklmnopqrst\f"}}
	b := &File{New: []string{"abcdefghijklmnopqrst  x"[:21]}}
	diffFiles([]*File{a, b})
	t.Logf("file 0:\n%sfile 1:\n%s", render(a), render(b))
	if v := violations([]*File{a, b}); len(v) > 0 {
		t.Error(strings.Join(v, "\n"))
	}
}

// Two lines that swap places both show as changed: the line without letters
// as deleted and inserted, the other as moved to the next row.
func TestSwapWithBrace(t *testing.T) {
	knownWrong(t, "cases")
	f := rowsOf([]string{"{", "alpha beta gamma delta epsilon"}, []string{"alpha beta gamma delta epsilon", "{"})
	t.Logf("\n%s", render(f))
	if v := violations([]*File{f}); len(v) > 0 {
		t.Error(strings.Join(v, "\n"))
	}
	// The same swap past a line with a letter keeps that line unchanged.
	control := rowsOf([]string{"x", "alpha beta gamma delta epsilon"}, []string{"alpha beta gamma delta epsilon", "x"})
	t.Logf("control:\n%s", render(control))
	if control.Added+control.Removed > 2 {
		t.Errorf("control: Added %d, Removed %d", control.Added, control.Removed)
	}
	if f.Added+f.Removed > 2 {
		t.Errorf("Added %d, Removed %d: one line moving past one other needs one deletion and one insertion", f.Added, f.Removed)
	}
}

// A line whose indentation changed, and which passed no line, shows as moved
// to the next row.
func TestReindentedLineIsAMove(t *testing.T) {
	knownWrong(t, "cases")
	f := rowsOf(
		[]string{"} else {", "func (s *Server) handle(w Writer, r *Request) {", "var cache = map[string]*Entry{}"},
		[]string{" func (s *Server) handle(w Writer, r *Request) {", "var cache = map[string]*Entry{}", " } else {", "var cache = map[string]*Entry{}", ""})
	t.Logf("\n%s", render(f))
	if v := violations([]*File{f}); len(v) > 0 {
		t.Error(strings.Join(v, "\n"))
	}
}

// Indentation of the same length in tabs and in spaces gives an empty mark.
// Lines expands tabs, so only lines that did not come from Lines get here.
func TestEmptyMark(t *testing.T) {
	knownWrong(t, "cases")
	f := rowsOf([]string{"    s.mu.Lock()"}, []string{"   \ts.mu.Lock()"})
	t.Logf("%+v", f.Rows)
	if v := violations([]*File{f}); len(v) > 0 {
		t.Error(strings.Join(v, "\n"))
	}
}

// Lines replaces invalid UTF-8 by U+FFFD, but only in a line with a tab.
func TestLinesRewritesInvalidUTF8(t *testing.T) {
	withTab, without := Lines("\xff\tx"), Lines("\xff x")
	t.Logf("with tab %q, without %q", withTab, without)
	if strings.Contains(withTab[0], "�") != strings.Contains(without[0], "�") {
		t.Errorf("Lines(%q) = %q but Lines(%q) = %q", "\xff\tx", withTab, "\xff x", without)
	}
}

// The time to pair two lines grows with the product of their word counts,
// without a limit.
func TestLongLinePairing(t *testing.T) {
	line := func(tag string, words int) string {
		return strings.Repeat(tag+" ", words)
	}
	var times []time.Duration
	for _, words := range []int{5000, 10000, 20000} {
		start := time.Now()
		rowsOf([]string{line("a", words) + "x"}, []string{line("a", words) + "y"})
		times = append(times, time.Since(start))
		t.Logf("one line of %d words: %v", words, times[len(times)-1].Round(time.Millisecond))
	}
	if times[2] > 250*time.Millisecond {
		t.Errorf("one edited line of 20000 words took %v", times[2])
	}
}
