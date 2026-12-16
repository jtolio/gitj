package main

import (
	"testing"

	"gioui.org/f32"

	"gitj/internal/diff"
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
