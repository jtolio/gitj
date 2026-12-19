package main

import (
	"image"

	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/widget"
)

// besideFile is the other end of a move, shown side by side over the
// side of the open file that the moved line is not on. For a line that
// moved here, it is the old version of the file that the line moved from,
// over the old side. For a line that moved away, it is the new version of
// the file that the line moved to, over the new side.
//
// It shows the whole file in its own order, with its lines marked as in
// its own diff. It scrolls with the open file, placed so that the moved
// line is in the row of its other end. The lines of that moved block are
// then beside their other ends, and so are the lines around it as far as
// both sides have the same number of rows.
type besideFile struct {
	// The panel holds the diff of the file. Its list rows are those of
	// one side, which is the side of the open file that it covers.
	filePanel
	side int
	// The sides are aligned at one moved line: line of the file, and
	// openLine of the open file on its other side.
	line, openLine int
	close          widget.Clickable
}

// besideShown reports whether a file is shown over one of the sides.
func (f *filePanel) besideShown() bool {
	return f.beside != nil && f.split && !f.plain
}

// covered reports whether a file beside hides the code at horizontal
// position x of the list.
func (f *filePanel) covered(x float32) bool {
	return f.besideShown() && (x < float32(f.rowWidth/2)) == (f.beside.side == sideOld)
}

// showBeside shows, over the given side of the open file, the file at
// the other end of the moved line that diff row number row has on the
// other side, aligned at that line.
func (a *App) showBeside(row, side int) {
	f := &a.file
	mv := f.movedLine(row, 1-side)
	b := &besideFile{side: side, line: mv.Line, openLine: [2]int{f.rows[row].Old, f.rows[row].New}[1-side]}
	b.setDiff(a.rev, mv.File)
	b.split = true
	b.mark(side, *f.chips[1-side][row])
	// Both sides have line numbers of one width, so that a line wraps on
	// one side as it does on the other.
	b.digits = max(b.ownDigits(), f.ownDigits())
	f.digits = b.digits
	a.setBeside(b)
}

// closeBeside shows both sides of the open file again.
func (a *App) closeBeside() {
	f := &a.file
	f.digits = f.ownDigits()
	a.setBeside(nil)
}

// setBeside sets the file beside and keeps the line at the top of the
// list in place, because the folds of moved blocks open and close.
func (a *App) setBeside(b *besideFile) {
	f := &a.file
	row, side := f.top()
	f.beside = b
	f.rebuild()
	f.scrollTo(f.find(row, side))
}

// build computes the list rows of b for the column that f shows it in:
// a row for each line of its side.
func (b *besideFile) build(f *filePanel) {
	b.wrap, b.rowWidth, b.advance, b.pad = f.wrap, f.rowWidth, f.advance, f.pad
	b.clicks = map[int]*widget.Clickable{}
	b.vrows = b.vrows[:0]
	for i, r := range b.rows {
		v := vrow{old: -1, new: -1}
		if b.side == sideOld && r.Old >= 0 {
			v.old = i
		} else if b.side == sideNew && r.New >= 0 {
			v.new = i
		}
		if v.row(b.side) >= 0 {
			b.vrows = append(b.vrows, v)
		}
	}
	if b.wrap {
		b.wrapRows()
	}
}

// layoutBeside draws the file beside over its side of the rows of the
// code list, which has the given size.
func (a *App) layoutBeside(gtx C, size image.Point) {
	f := &a.file
	if !f.besideShown() {
		return
	}
	b := f.beside
	b.scrollX = f.scrollX
	if b.vrows == nil || b.wrap != f.wrap || b.rowWidth != f.rowWidth || b.advance != f.advance || b.pad != f.pad {
		b.build(f)
	}
	// shift is the number of list rows from the row of the aligned line
	// in the open file to its row in b.
	shift := b.lineRow(b.side, b.line) - f.lineRow(1-b.side, b.openLine)
	// The column is the one that fileRow gives the side.
	left, width := 0, f.rowWidth/2
	if b.side == sideNew {
		left, width = width+1, f.rowWidth-width-1
	}
	defer op.Offset(image.Pt(left, 0)).Push(gtx.Ops).Pop()
	defer clip.Rect{Max: image.Pt(width, size.Y)}.Push(gtx.Ops).Pop()
	fillRect(gtx, image.Rectangle{Max: image.Pt(width, size.Y)}, colRowAbsent)
	b.clicked = -1
	p := f.list.Position
	for vi, y := p.First+shift, -p.Offset; y < size.Y; vi, y = vi+1, y+a.cell.height {
		if vi < 0 || vi >= len(b.vrows) {
			continue
		}
		stack := op.Offset(image.Pt(0, y)).Push(gtx.Ops)
		a.drawLine(gtx, &b.filePanel, vi, width, b.lineSpec(b.vrows[vi].row(b.side), b.side, 1))
		stack.Pop()
	}
}
