package main

import (
	"image"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/op"

	"github.com/jtolio/gitj/internal/lsp"
	"github.com/jtolio/gitj/internal/nav"
)

// textPos is a position in the file panel: a list row and a character
// column of the code in that row.
type textPos struct {
	vi, col int
}

func (p textPos) before(q textPos) bool {
	return p.vi < q.vi || p.vi == q.vi && p.col < q.col
}

// selection is the code that the user selected with the mouse. Code is
// drawn on a grid of equal cells, so a pointer position maps to a row and
// a column by arithmetic, and the selection is kept in those terms.
type selection struct {
	// side is the side of the side-by-side view that the selection is
	// on, or -1 when rows hold one line each.
	side         int
	anchor, head textPos
	placed       bool // a press has set the anchor
	dragging     bool
	pointer      f32.Point // last pointer position while dragging
}

func (s *selection) empty() bool {
	return s.anchor == s.head
}

// bounds returns the ends of the selection in order.
func (s *selection) bounds() (from, to textPos) {
	if s.head.before(s.anchor) {
		return s.head, s.anchor
	}
	return s.anchor, s.head
}

// codeX returns the horizontal position at which code starts in a row
// with the given number of line number columns.
func (f *filePanel) codeX(cols int, advance float32) float32 {
	x := float32(f.pad) + float32(cols*(f.digits+1))*advance
	if cols > 1 {
		x += 2 * advance // the sign column
	}
	return x
}

// locate maps a pointer position in the list to a text position. With
// side set to -2 it also finds the side under the pointer, otherwise it
// measures columns on the given side.
func (f *filePanel) locate(pos f32.Point, cell cellMetrics, side int) (int, textPos) {
	p := f.list.Position
	vi := p.First + int(math.Floor(float64(pos.Y+float32(p.Offset))/float64(cell.height)))
	vi = min(max(vi, 0), len(f.vrows)-1)
	x := pos.X
	cols := 1
	switch {
	case f.plain:
		side = -1
	case !f.split:
		side, cols = -1, 2
	default:
		half := float32(f.rowWidth / 2)
		if side == -2 {
			side = sideOld
			if x > half {
				side = sideNew
			}
		}
		if side == sideNew {
			x -= half + 1
		}
	}
	scroll := float32(f.scrollX)
	if f.wrap {
		scroll = 0 // each row starts at its own part of the line
	}
	col := int(math.Round(float64((x - f.codeX(cols, cell.advance) + scroll) / cell.advance)))
	return side, textPos{vi, max(col, 0)}
}

// lineText returns the whole line that a list row shows on a side, and
// false for a row without a line there.
func (f *filePanel) lineText(v vrow, side int) (string, bool) {
	switch {
	case v.text != nil:
		// Text rows span both sides, so they belong to a selection only
		// when rows hold one line each.
		return v.text.String(), side < 0
	case v.fold > 0:
		return "", false
	case side == sideOld && v.old >= 0:
		return f.old[f.rows[v.old].Old], true
	case side == sideNew && v.new >= 0:
		return f.new[f.rows[v.new].New], true
	case side >= 0:
		return "", false
	case v.new >= 0:
		return f.new[f.rows[v.new].New], true
	}
	return f.old[f.rows[v.old].Old], true
}

// rowText returns the text that a list row shows on a side, and false
// for a row without a line there. With wrapping that is the part of the
// line on this row.
func (f *filePanel) rowText(v vrow, side int) (string, bool) {
	text, ok := f.lineText(v, side)
	if ok && f.wrap && v.text == nil {
		from, to := f.partOf(text, v.part)
		text = string([]rune(text)[from:to])
	}
	return text, ok
}

// wrapParts returns the offsets, in characters, at which the rows of a
// line start when it is wrapped to cols characters. A row ends after the
// last space that fits, or at the full width when its second half holds
// no space.
func wrapParts(text string, cols int) []int {
	runes := []rune(text)
	starts := []int{0}
	for at := 0; len(runes)-at > cols; {
		cut := at + cols
		for i := cut; i > at+cols/2; i-- {
			if runes[i-1] == ' ' {
				cut = i
				break
			}
		}
		starts = append(starts, cut)
		at = cut
	}
	return starts
}

// partOf returns the range of characters of a line that row number part
// of the wrapped line shows. It is empty for a row past the end.
func (f *filePanel) partOf(text string, part int) (from, to int) {
	length := utf8.RuneCountInString(text)
	starts := wrapParts(text, f.wrapCols)
	switch {
	case part >= len(starts):
		return length, length
	case part == len(starts)-1:
		return starts[part], length
	}
	return starts[part], starts[part+1]
}

// selectedCols returns the range of columns of a list row that is
// selected on a side. The range may extend past the end of the line.
func (f *filePanel) selectedCols(vi, side int) (from, to int, ok bool) {
	s := &f.sel
	if s.empty() || s.side >= 0 && s.side != side {
		return 0, 0, false
	}
	a, b := s.bounds()
	if vi < a.vi || vi > b.vi {
		return 0, 0, false
	}
	from, to = 0, math.MaxInt32
	if vi == a.vi {
		from = a.col
	}
	if vi == b.vi {
		to = b.col
	}
	return from, to, true
}

// selectedText returns the selected code, one line per row.
func (f *filePanel) selectedText() string {
	if f.sel.empty() {
		return ""
	}
	a, b := f.sel.bounds()
	var lines []string
	for vi := a.vi; vi <= b.vi && vi < len(f.vrows); vi++ {
		text, ok := f.rowText(f.vrows[vi], f.sel.side)
		if !ok {
			continue
		}
		runes := []rune(text)
		from, to, _ := f.selectedCols(vi, f.sel.side)
		from, to = min(from, len(runes)), min(to, len(runes))
		// A row that continues a wrapped line continues its text.
		if v := f.vrows[vi]; v.part > 0 && vi > a.vi && len(lines) > 0 {
			lines[len(lines)-1] += string(runes[from:to])
			continue
		}
		lines = append(lines, string(runes[from:to]))
	}
	return strings.Join(lines, "\n")
}

// doubleClick is the longest time between the presses of a double click.
const doubleClick = 400 * time.Millisecond

// selectionEvent updates the selection from a pointer event in the list.
func (a *App) selectionEvent(gtx C, e pointer.Event) {
	f := &a.file
	s := &f.sel
	switch e.Kind {
	case pointer.Press:
		if e.Buttons == pointer.ButtonSecondary {
			a.focus = panelFile
			a.fileMenu(e.Position)
		}
		if e.Buttons != pointer.ButtonPrimary || len(f.vrows) == 0 {
			return
		}
		if sym, ok := a.symbolUnder(e.Position); ok && nav.Supported(sym.path) && e.Modifiers.Contain(key.ModShortcut) {
			a.focus = panelFile
			if p, ok := a.precise(sym); ok && p.can(lsp.Definitions) {
				a.goToDefinition(p)
			} else {
				a.findDefinitions(sym)
			}
			return
		}
		// A second press on the same row within a moment is a double
		// click, which starts a comment on that line.
		side, at := f.locate(e.Position, a.cell, -2)
		double := at.vi == f.pressedRow && e.Time-f.pressedAt < doubleClick
		f.pressedRow, f.pressedAt = at.vi, e.Time
		if double {
			if target, title, ok := a.commentTarget(at.vi, side); ok {
				f.pressedRow = -1
				a.commentOn(target, title)
				gtx.Execute(op.InvalidateCmd{}) // show the comment box now
				return
			}
		}
		a.focus = panelFile
		// The commit hash gives up the keyboard, so that ctrl-C copies code.
		gtx.Execute(key.FocusCmd{})
		a.history.idText.ClearSelection()
		if e.Modifiers.Contain(key.ModShift) && s.placed {
			_, s.head = f.locate(e.Position, a.cell, s.side)
		} else {
			side, pos := f.locate(e.Position, a.cell, -2)
			*s = selection{side: side, anchor: pos, head: pos, placed: true}
		}
		s.dragging, s.pointer = true, e.Position
	case pointer.Drag:
		if s.dragging {
			s.pointer = e.Position
			_, s.head = f.locate(e.Position, a.cell, s.side)
		}
	case pointer.Release, pointer.Cancel:
		// A finished selection is offered for a paste with the middle
		// button.
		if s.dragging && e.Kind == pointer.Release {
			setPrimary(f.selectedText())
		}
		s.dragging = false
	}
}

// scrollSelection scrolls the list while the pointer is held above or
// below it during a selection.
func (a *App) scrollSelection(gtx C, size image.Point) {
	f := &a.file
	s := &f.sel
	if !s.dragging || s.pointer.Y >= 0 && s.pointer.Y <= float32(size.Y) {
		return
	}
	lines := float32(2)
	if s.pointer.Y < 0 {
		lines = -2
	}
	f.list.ScrollBy(lines)
	_, s.head = f.locate(s.pointer, a.cell, s.side)
	gtx.Execute(op.InvalidateCmd{})
}

// copySelection puts the selected text on the clipboard: the selection
// in the commit hash while that has the keyboard or no code is selected,
// otherwise the selected code.
func (a *App) copySelection(gtx C) {
	text := a.file.selectedText()
	if text == "" || gtx.Focused(&a.history.idText) {
		text = a.history.selectedID()
	}
	if text != "" {
		a.copyText(gtx, text)
	}
}
