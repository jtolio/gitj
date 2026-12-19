package main

import (
	"strings"
	"testing"

	"github.com/jtolio/gitj/internal/diff"
	"github.com/jtolio/gitj/internal/repo"
)

func TestMovedLinesFold(t *testing.T) {
	// Two unchanged lines, twelve lines that moved to another file as one
	// block, and two unchanged lines.
	rev := &review{changes: []repo.Change{{Path: "a.go", OldPath: "a.go"}, {Path: "b.go", OldPath: "b.go"}}}
	rows := []diff.Row{{Old: 0, New: 0}, {Old: 1, New: 1}}
	for i := range 12 {
		rows = append(rows, diff.Row{Kind: diff.Delete, Old: 2 + i, New: -1, MovedTo: &diff.Move{File: 1, Line: 40 + i}})
	}
	rows = append(rows, diff.Row{Old: 14, New: 2}, diff.Row{Old: 15, New: 3})
	lines := make([]string, 16)
	folds := func(f *filePanel) (out []int) {
		f.chips = moveChips(rev, 0, f.rows)
		f.rebuild()
		for _, v := range f.vrows {
			out = append(out, v.fold)
		}
		return out
	}
	for _, split := range []bool{false, true} {
		f := &filePanel{rows: rows, old: lines, new: lines, split: split, fold: true, expanded: map[int]bool{}}
		// Three lines stay at each end of the block, and six are hidden.
		if got, want := folds(f), []int{0, 0, 0, 0, 0, 6, 0, 0, 0, 0, 0}; !equalInts(got, want) {
			t.Errorf("split %v: folds %v, want %v", split, got, want)
		}
		if got := f.vrows[5]; got.old != 5 {
			t.Errorf("split %v: the fold starts at row %d, want 5", split, got.old)
		}
		// A line that was edited on its way is shown, and the lines on
		// either side of it are too few to hide.
		edited := append([]diff.Row(nil), rows...)
		edited[8].OldMarks = []diff.Mark{{Start: 0, End: 1}}
		f = &filePanel{rows: edited, old: lines, new: lines, split: split, fold: true, expanded: map[int]bool{}}
		if got := folds(f); !equalInts(got, make([]int, len(rows))) {
			t.Errorf("split %v, with an edited line: folds %v, want none", split, got)
		}
	}
}

func TestMovedLinesHaveTheirOwnRows(t *testing.T) {
	// A removed line, two lines that moved away, a removed line and the
	// two lines that replaced it, and a line that moved in.
	rows := []diff.Row{
		{Old: 0, New: 0},
		{Kind: diff.Delete, Old: 1, New: -1},
		{Kind: diff.Delete, Old: 2, New: -1, MovedTo: &diff.Move{File: 1, Line: 40}},
		{Kind: diff.Delete, Old: 3, New: -1, MovedTo: &diff.Move{File: 1, Line: 41}},
		{Kind: diff.Delete, Old: 4, New: -1},
		{Kind: diff.Insert, Old: -1, New: 1},
		{Kind: diff.Insert, Old: -1, New: 2},
		{Kind: diff.Insert, Old: -1, New: 3, MovedFrom: &diff.Move{File: 1, Line: 7}},
		{Old: 5, New: 4},
	}
	lines := make([]string, 6)
	f := &filePanel{rows: rows, old: lines, new: lines, split: true, fold: true, expanded: map[int]bool{}}
	f.rebuild()
	var got [][2]int
	for _, v := range f.vrows {
		got = append(got, [2]int{v.old, v.new})
	}
	want := [][2]int{{0, 0}, {1, -1}, {2, -1}, {3, -1}, {4, 5}, {-1, 6}, {-1, 7}, {8, 8}}
	if len(got) != len(want) {
		t.Fatalf("rows %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("rows %v, want %v", got, want)
		}
	}
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestMaxScrollX(t *testing.T) {
	// The longer line is on the old side. Characters are 10 pixels wide,
	// and a side has one line number column of two characters.
	rows := []diff.Row{{Kind: diff.Change, Old: 0, New: 0}}
	old, new := []string{strings.Repeat("x", 100)}, []string{"short"}
	for _, test := range []struct {
		split, wrap bool
		want        int
	}{
		{split: false, want: 0},              // 1010 pixels of code fit in the 1040 beside two number columns
		{split: true, want: 1010 - 500 + 20}, // both sides scroll over the longer line
		{split: true, wrap: true, want: 0},
	} {
		f := &filePanel{rows: rows, old: old, new: new, split: test.split, wrap: test.wrap,
			digits: 1, advance: 10, rowWidth: 1000, expanded: map[int]bool{}}
		if !test.split {
			f.rowWidth = 1100
		}
		f.rebuild()
		if got := f.maxScrollX(); got != test.want {
			t.Errorf("split %v, wrap %v: %d, want %d", test.split, test.wrap, got, test.want)
		}
	}
}

func TestBesideAlignsAtMovedLine(t *testing.T) {
	// The open file has three added lines and then a line that moved from
	// line 5 of the other file, which kept its lines above that one.
	lines := make([]string, 8)
	f := &filePanel{old: lines, new: lines, split: true, expanded: map[int]bool{}}
	for i := range 3 {
		f.rows = append(f.rows, diff.Row{Kind: diff.Insert, Old: -1, New: i})
	}
	f.rows = append(f.rows, diff.Row{Kind: diff.Insert, Old: -1, New: 3, MovedFrom: &diff.Move{File: 1, Line: 5}})
	f.rebuild()
	b := &besideFile{side: sideOld, line: 5, openLine: 3}
	b.filePanel = filePanel{old: lines, new: lines, split: true}
	for i := range 5 {
		b.rows = append(b.rows, diff.Row{Old: i, New: i})
	}
	// An added line of the other file has no row.
	b.rows = append(b.rows, diff.Row{Kind: diff.Insert, Old: -1, New: 5},
		diff.Row{Kind: diff.Delete, Old: 5, New: -1, MovedTo: &diff.Move{File: 0, Line: 3}})
	b.build(f)
	if len(b.vrows) != 6 {
		t.Fatalf("%d rows beside, want 6", len(b.vrows))
	}
	// Row 3 of the open file shows the moved line, and row 5 beside.
	if got := b.lineRow(sideOld, b.line) - f.lineRow(sideNew, b.openLine); got != 2 {
		t.Errorf("shift %d, want 2", got)
	}
}
