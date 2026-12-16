package main

import (
	"reflect"
	"testing"
	"time"

	"gioui.org/f32"

	"github.com/jtolio/gitj/internal/diff"
)

// selectionPanel shows a three-line file whose middle line was replaced.
// Side by side it has three list rows, because the deleted and the
// inserted line share one:
//
//	row 0  one      one
//	row 1  two      TWO!
//	row 2  three    three
//
// Combined it has four: one, two, TWO!, three.
func selectionPanel(split bool) *filePanel {
	f := &filePanel{
		old:   []string{"one", "two", "three"},
		new:   []string{"one", "TWO!", "three"},
		split: split,
		rows: []diff.Row{
			{Kind: diff.Context, Old: 0, New: 0},
			{Kind: diff.Delete, Old: 1, New: -1},
			{Kind: diff.Insert, Old: -1, New: 1},
			{Kind: diff.Context, Old: 2, New: 2},
		},
		expanded: map[int]bool{},
		digits:   3,
		rowWidth: 400,
	}
	f.rebuild()
	return f
}

func TestSelectedText(t *testing.T) {
	tests := []struct {
		name         string
		split        bool
		side         int
		anchor, head textPos
		want         string
	}{
		{"within a line", true, sideNew, textPos{0, 1}, textPos{0, 3}, "ne"},
		{"backwards", true, sideNew, textPos{0, 3}, textPos{0, 1}, "ne"},
		{"old side", true, sideOld, textPos{0, 1}, textPos{2, 2}, "ne\ntwo\nth"},
		{"new side", true, sideNew, textPos{0, 1}, textPos{2, 2}, "ne\nTWO!\nth"},
		{"past the line end", true, sideNew, textPos{1, 2}, textPos{1, 99}, "O!"},
		{"combined", false, -1, textPos{0, 0}, textPos{3, 5}, "one\ntwo\nTWO!\nthree"},
		{"empty", true, sideNew, textPos{1, 2}, textPos{1, 2}, ""},
	}
	for _, tt := range tests {
		f := selectionPanel(tt.split)
		f.sel = selection{side: tt.side, anchor: tt.anchor, head: tt.head}
		if got := f.selectedText(); got != tt.want {
			t.Errorf("%s: selectedText = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestLocate(t *testing.T) {
	cell := cellMetrics{advance: 10, height: 20}
	f := selectionPanel(true)
	// Code starts 4 cells in: 3 digits and a space. The new side starts
	// one pixel past the middle of the 400 pixel row.
	tests := []struct {
		pos      f32.Point
		side     int
		wantSide int
		want     textPos
	}{
		{f32.Pt(40, 0), -2, sideOld, textPos{0, 0}},
		{f32.Pt(64, 25), -2, sideOld, textPos{1, 2}},
		{f32.Pt(266, 45), -2, sideNew, textPos{2, 3}},
		// A drag that started on the new side stays on it.
		{f32.Pt(100, 45), sideNew, sideNew, textPos{2, 0}},
		{f32.Pt(266, 500), -2, sideNew, textPos{2, 3}},
	}
	for _, tt := range tests {
		side, got := f.locate(tt.pos, cell, tt.side)
		if side != tt.wantSide || got != tt.want {
			t.Errorf("locate(%v, %d) = side %d, %+v, want side %d, %+v", tt.pos, tt.side, side, got, tt.wantSide, tt.want)
		}
	}
}

// With wrapping, a line longer than a column takes several list rows, and
// a selection across them copies the line without breaks.
func TestWrappedSelection(t *testing.T) {
	long := "0123456789abcdefghijABCDEFGHIJ0123456789klmno" // 45 characters
	f := &filePanel{
		old:      []string{long, "short"},
		new:      []string{long, "short"},
		rows:     []diff.Row{{Old: 0, New: 0}, {Old: 1, New: 1}},
		expanded: map[int]bool{},
		digits:   3,
		wrap:     true,
		// At 10 pixels a character, 240 pixels less 40 of line numbers
		// and a spare character leave 19 columns, which rounds up to
		// the minimum of 20.
		rowWidth: 240,
		advance:  10,
	}
	f.rebuild()
	if f.wrapCols != 20 || len(f.vrows) != 4 {
		t.Fatalf("wrapCols = %d, rows = %d, want 20 and 4", f.wrapCols, len(f.vrows))
	}
	parts := []string{"0123456789abcdefghij", "ABCDEFGHIJ0123456789", "klmno", "short"}
	for vi, want := range parts {
		if got, _ := f.rowText(f.vrows[vi], -1); got != want {
			t.Errorf("row %d shows %q, want %q", vi, got, want)
		}
	}
	f.sel = selection{side: -1, anchor: textPos{0, 15}, head: textPos{3, 2}}
	if got, want := f.selectedText(), "fghijABCDEFGHIJ0123456789klmno\nsh"; got != want {
		t.Errorf("selectedText = %q, want %q", got, want)
	}
}

func TestWrapParts(t *testing.T) {
	tests := []struct {
		text string
		cols int
		want []string
	}{
		{"short", 10, []string{"short"}},
		{"", 10, []string{""}},
		// A row ends after the last space that fits.
		{"alpha beta gamma delta", 12, []string{"alpha beta ", "gamma delta"}},
		{"    return compute(first, second)", 20, []string{"    return ", "compute(first, ", "second)"}},
		// Without a space in the second half of a row, the row is full.
		{"a verylongwordwithoutanyspaces", 10, []string{"a verylong", "wordwithou", "tanyspaces"}},
	}
	for _, tt := range tests {
		starts := wrapParts(tt.text, tt.cols)
		var got []string
		for i, from := range starts {
			to := len(tt.text)
			if i+1 < len(starts) {
				to = starts[i+1]
			}
			got = append(got, tt.text[from:to])
		}
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("wrapParts(%q, %d) gives %q, want %q", tt.text, tt.cols, got, tt.want)
		}
	}
}

// A selection is offered as the primary selection once it has rested,
// and only once.
func TestPrimaryText(t *testing.T) {
	start := time.Unix(1000, 0)
	var p primaryText
	if due := p.update("", start); !due.IsZero() || p.sent {
		t.Errorf("empty selection: due %v, sent %v", due, p.sent)
	}
	// The selection grows during a drag, which restarts the wait.
	if due := p.update("ab", start); !due.Equal(start.Add(primaryDelay)) {
		t.Errorf("new selection due at %v", due)
	}
	later := start.Add(primaryDelay / 2)
	if due := p.update("abc", later); !due.Equal(later.Add(primaryDelay)) || p.sent {
		t.Errorf("grown selection due at %v, sent %v", due, p.sent)
	}
	// Nothing is installed under this name, so offering it does nothing.
	t.Setenv("PATH", t.TempDir())
	rested := later.Add(primaryDelay)
	if due := p.update("abc", rested); !due.IsZero() || !p.sent {
		t.Errorf("rested selection: due %v, sent %v", due, p.sent)
	}
	if due := p.update("abc", rested.Add(time.Hour)); !due.IsZero() {
		t.Errorf("selection offered twice, due %v", due)
	}
}
