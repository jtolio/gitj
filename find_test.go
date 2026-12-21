package main

import (
	"fmt"
	"testing"

	"github.com/jtolio/gitj/internal/diff"
)

func TestMatcher(t *testing.T) {
	for _, c := range []struct {
		text string
		mode findMode
		line string
		want string
	}{
		{"Policy", findFold, "Policy policy", "[{0 6} {7 13}]"},
		{"Policy", findExact, "Policy policy", "[{0 6}]"},
		{"aa", findFold, "aaaa", "[{0 2} {2 4}]"},
		{"", findFold, "aaaa", "[]"},
		{"a.", findExact, "aa a.", "[{3 5}]"},
		{"a.", findRegexp, "aa a.", "[{0 2} {3 5}]"},
		{"^P|y$", findRegexp, "Policy policy", "[{0 1} {12 13}]"},
		// A pattern that matches no text marks nothing, and so does one
		// that is not a pattern.
		{"x*", findRegexp, "aaaa", "[]"},
		{"(", findRegexp, "((", "[]"},
		// A letter whose lower case is longer keeps its place.
		{"STAN", findFold, "İSTAN stan", "[{2 6} {7 11}]"},
		{"x", findFold, "\xffX", "[]"},
	} {
		m := newMatcher(c.text, c.mode)
		if got := fmt.Sprint(m.marks(c.line)); got != c.want {
			t.Errorf("%q, mode %d, in %q: got %s, want %s", c.text, c.mode, c.line, got, c.want)
		}
		if got, want := m.in(c.line), c.want != "[]"; got != want {
			t.Errorf("%q, mode %d, in %q: got %v, want %v", c.text, c.mode, c.line, got, want)
		}
	}
}

func TestSearchOfFilePanel(t *testing.T) {
	// A changed line with ten unchanged lines on either side. The text
	// is on the changed line, on a line beside it, and on lines further
	// away.
	var rows []diff.Row
	lines := make([]string, 21)
	for i := range lines {
		rows = append(rows, diff.Row{Old: i, New: i})
	}
	rows[10].Kind = diff.Change
	for _, i := range []int{0, 1, 9, 10, 20} {
		lines[i] = "a Word here"
	}
	f := &filePanel{rows: rows, old: lines, new: lines, split: true, fold: true, expanded: map[int]bool{},
		match: newMatcher("word", findFold)}
	f.rebuild()
	// The folds hide the lines that are more than three lines away.
	if got, want := fmt.Sprint(f.found, f.foundHidden), "[3 4] 3"; got != want {
		t.Errorf("with folds: got %s, want %s", got, want)
	}
	f.setFold(false)
	if got, want := fmt.Sprint(f.found, f.foundHidden), "[0 1 9 10 20] 0"; got != want {
		t.Errorf("with all lines: got %s, want %s", got, want)
	}
	// From the top of the file, the steps go to each row in turn, and
	// from the last to the first.
	f.list.Position.Count = 3
	var at []int
	for range 6 {
		f.nextFound(1)
		at = append(at, f.foundAt)
		f.list.Position.First = f.foundAt
	}
	if got, want := fmt.Sprint(at), "[0 1 9 10 20 0]"; got != want {
		t.Errorf("steps: got %s, want %s", got, want)
	}
	f.nextFound(-1)
	if f.foundAt != 20 {
		t.Errorf("a step back from the first row: got %d, want 20", f.foundAt)
	}
	f.match = newMatcher("word", findExact)
	f.search()
	if len(f.found) != 0 {
		t.Errorf("in the case typed: got rows %v, want none", f.found)
	}
}
