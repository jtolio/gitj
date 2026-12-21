package main

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"time"
	"unicode/utf8"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/jtolio/gitj/internal/diff"
	"github.com/jtolio/gitj/internal/forge"
	"github.com/jtolio/gitj/internal/repo"
)

const (
	// foldContext is the number of unchanged lines kept around a change.
	foldContext = 3
	// minFold is the smallest run of lines worth hiding.
	minFold = 4
	// maxLineBytes is the longest prefix of a line that is drawn.
	maxLineBytes = 4000
)

type filePanel struct {
	path, title string
	notice      string // shown in place of content
	// info is set when the panel shows the details of commits or of the
	// merge request, not a file. infoRows renders them.
	info     bool
	infoRows func(cols int) []*textRow
	// changed is set for a file that the review changed, which can take
	// comments. oldPath and newPath are its paths on each side.
	changed          bool
	oldPath, newPath string
	// threads holds the comment threads on the file by side and line.
	// threadRows renders one as text rows.
	threads    map[[2]int][]placed
	threadRows func(p placed, cols int) []*textRow
	// advance is the width of a character. builtWidth is the row width
	// that the text rows were wrapped for.
	advance    float32
	builtWidth int
	pending    bool // the diff of this file is still being computed

	old, new     []string
	oldHL, newHL [][]span
	rows         []diff.Row
	// plain is set when no row is a change, so one column shows the file.
	plain          bool
	added, removed int
	digits         int // width of a line number column in characters
	// chips describe the moved block that a row belongs to, by side and
	// row. moves says that there is one, which widens the gutter.
	chips [2]map[int]*moveChip
	moves bool

	split bool // side by side instead of combined
	fold  bool // unchanged lines away from a change are folded
	// wrap continues a line that is too long for its column on the rows
	// below it. wrapCols is the number of characters that fit a column.
	wrap     bool
	wrapCols int
	expanded map[int]bool // folds the user opened, by first hidden row
	vrows    []vrow

	toggle     [2]widget.Clickable
	foldToggle [2]widget.Clickable
	wrapToggle [2]widget.Clickable
	// minimap lists the runs of changed list rows, for the overview strip
	// beside the scrollbar. mapTag receives the strip's pointer events.
	minimap []mapRun
	mapTag  bool
	list    widget.List
	// scrollX is the horizontal scroll in pixels, which both sides share.
	// lineCols is the length in characters of the longest line that the
	// rows show, and hbar the scrollbar that moves over it.
	scrollX  int
	lineCols int
	hbar     widget.Scrollbar
	clicks   map[int]*widget.Clickable
	clicked  int // key of the element clicked in this frame, or -1

	sel selection
	// pressedRow and pressedAt are the list row and the time of the last
	// press, to tell a double click.
	pressedRow int
	pressedAt  time.Duration
	rowWidth   int // width of a list row in pixels, as last laid out
	pad        int // space left of the line numbers in pixels
	nav        int // list row that the last jump to a change went to

	// beside is the file that the user opened over one of the sides, or
	// nil.
	beside *besideFile

	// The lines from targetLo up to targetHi on one side are marked as the
	// destination of the last jump, to the other end of a move or to a
	// result of a search.
	targetNew          bool
	targetLo, targetHi int

	// match is the text of the find box, which the lines mark. found
	// lists the list rows that show it, and foundHidden counts the lines
	// with it that folds hide. foundAt is the row of found that the last
	// step went to, or -1.
	match       matcher
	found       []int
	foundHidden int
	foundAt     int
}

// vrow is one row of the list. It shows a fold, or the old side of one
// diff row, the new side of another, or both.
type vrow struct {
	old, new int      // indices into rows, -1 for none
	fold     int      // number of hidden rows starting at row old, or 0
	text     *textRow // set for a row of text between the code rows
	// With wrapping, a long line takes several rows. part is the number
	// of this row among them, and more says that further rows follow.
	part int
	more bool
}

type moveChip struct {
	text  string // such as "moved to file.go:12"
	arrow string // a single character that points to the other end

	move diff.Move
	n    int // lines in the moved block
}

const (
	sideOld = 0
	sideNew = 1
)

// openFile shows a file of the current review: its diff when the review
// changed it, otherwise its content.
func (a *App) openFile(name string) {
	f := &a.file
	if f.path != name {
		f.list.Position = layout.Position{}
		f.scrollX = 0
	}
	*f = filePanel{path: name, title: name, split: f.split, fold: f.fold, wrap: f.wrap,
		toggle: f.toggle, foldToggle: f.foldToggle, wrapToggle: f.wrapToggle, list: f.list, scrollX: f.scrollX, hbar: f.hbar,
		rowWidth: f.rowWidth, advance: a.cell.advance, threadRows: a.placedRows,
		expanded: map[int]bool{}, match: f.match}
	if name == "" || a.rev == nil {
		return
	}
	if name == infoPath {
		a.openInfo()
		return
	}
	if i, ok := a.rev.changeIdx[name]; ok {
		c := a.rev.changes[i]
		if c.OldPath != c.Path {
			f.title = c.OldPath + " → " + c.Path
		}
		if a.rev.diffs == nil {
			f.pending, f.notice = true, "computing diff…"
			return
		}
		f.setDiff(a.rev, i)
		f.threads = a.fileThreads(i)
	} else {
		content, err := a.repo.Content(a.rev.files[name])
		if filepath.IsAbs(name) {
			// A file outside of the repository, which a language server
			// led to, is read from disk.
			var data []byte
			if data, err = os.ReadFile(name); len(data) > repo.MaxBlobSize {
				content.Notice = fmt.Sprintf("file too large to show (%d bytes)", len(data))
			} else {
				content.Text = string(data)
			}
		}
		if err != nil {
			f.notice = err.Error()
		} else {
			f.notice = content.Notice
		}
		f.new = diff.Lines(content.Text)
		f.old, f.newHL = f.new, highlight(name, f.new)
		f.oldHL = f.newHL
		f.rows = make([]diff.Row, len(f.new))
		for i := range f.rows {
			f.rows[i] = diff.Row{Old: i, New: i}
		}
	}
	f.digits = f.ownDigits()
	f.rebuild()
	a.warm()
}

// setDiff fills the panel with the diff of changed file number i of a
// review whose diffs are computed.
func (f *filePanel) setDiff(rev *review, i int) {
	c, d := rev.changes[i], rev.diffs[i]
	f.notice = d.notice
	f.old, f.new, f.rows, f.added, f.removed = d.Old, d.New, d.Rows, d.Added, d.Removed
	f.oldHL, f.newHL = highlight(c.OldPath, f.old), highlight(c.Path, f.new)
	f.chips = moveChips(rev, i, f.rows)
	f.moves = len(f.chips[sideOld])+len(f.chips[sideNew]) > 0
	f.changed, f.oldPath, f.newPath = true, c.OldPath, c.Path
}

// ownDigits returns the width in characters that the line numbers of the
// file need.
func (f *filePanel) ownDigits() int {
	return max(len(strconv.Itoa(max(len(f.old), len(f.new)))), 3)
}

// moveChips describes the moved blocks in the rows of change number
// self. The result is keyed by side and then by row. Every row of a block
// leads to the same description.
func moveChips(rev *review, self int, rows []diff.Row) [2]map[int]*moveChip {
	chips := [2]map[int]*moveChip{{}, {}}
	var block [2]*moveChip // the block being extended on each side
	for i, r := range rows {
		for side, mv := range [2]*diff.Move{r.MovedTo, r.MovedFrom} {
			line := r.Old
			if side == sideNew {
				line = r.New
			}
			if line < 0 {
				continue
			}
			if mv == nil {
				block[side] = nil
				continue
			}
			if c := block[side]; c != nil && c.move.File == mv.File && c.move.Line+c.n == mv.Line {
				c.n++
				chips[side][i] = c
				continue
			}
			// The arrow points to the other end of the move: down or up
			// within the file, or sideways out of it or into it.
			c := &moveChip{move: *mv, n: 1, arrow: "↓"}
			where := fmt.Sprintf("line %d", mv.Line+1)
			switch {
			case mv.File != self && side == sideOld:
				where, c.arrow = fmt.Sprintf("%s:%d", path.Base(rev.changes[mv.File].Path), mv.Line+1), "↗"
			case mv.File != self:
				where, c.arrow = fmt.Sprintf("%s:%d", path.Base(rev.changes[mv.File].OldPath), mv.Line+1), "↙"
			case mv.Line < line:
				c.arrow = "↑"
			}
			c.text = "moved to " + where
			if side == sideNew {
				c.text = "moved from " + where
			}
			block[side], chips[side][i] = c, c
		}
	}
	return chips
}

// rebuild computes the list rows from the diff rows, the view mode and the
// opened folds.
func (f *filePanel) rebuild() {
	defer f.search()
	f.vrows = f.vrows[:0]
	f.clicks = map[int]*widget.Clickable{}
	f.sel = selection{}
	f.builtWidth = f.rowWidth
	// Text is wrapped to the width of the panel, less a margin.
	cols := 100
	if f.advance > 0 && f.rowWidth > 0 {
		cols = max(int(float32(f.rowWidth)/f.advance)-14, 30)
	}
	f.plain = true
	if f.info {
		for _, r := range f.infoRows(cols) {
			f.vrows = append(f.vrows, vrow{old: -1, new: -1, text: r})
		}
		f.minimap = f.minimap[:0]
		return
	}
	// pinned reports whether a line carries a thread, which keeps it out
	// of a fold.
	pinned := func(lo, hi int) bool {
		for k := lo; k < hi && len(f.threads) > 0; k++ {
			r := f.rows[k]
			if len(f.threads[[2]int{sideNew, r.New}]) > 0 || r.Kind != diff.Context && len(f.threads[[2]int{sideOld, r.Old}]) > 0 {
				return true
			}
		}
		return false
	}
	// movedRun returns the end of the rows from i on that moved as one
	// block without an edit.
	movedRun := func(i int) int {
		side := sideOld
		if f.rows[i].Kind == diff.Insert {
			side = sideNew
		}
		chip, j := f.chips[side][i], i
		for chip != nil && j < len(f.rows) && f.chips[side][j] == chip && len(f.rows[j].OldMarks)+len(f.rows[j].NewMarks) == 0 {
			j++
		}
		return j
	}
	for _, r := range f.rows {
		if r.Kind != diff.Context {
			f.plain = false
			break
		}
	}
	rows := f.rows
	for i := 0; i < len(rows); {
		j := i
		if rows[i].Kind == diff.Context {
			for j < len(rows) && rows[j].Kind == diff.Context {
				j++
			}
			lo, hi := i, j
			if i > 0 {
				lo += foldContext
			}
			if j < len(rows) {
				hi -= foldContext
			}
			if f.plain || !f.fold || hi-lo < minFold || f.expanded[lo] || pinned(lo, hi) {
				lo, hi = j, j
			}
			for k := i; k < j; k++ {
				if k == lo {
					f.vrows = append(f.vrows, vrow{old: lo, new: lo, fold: hi - lo})
					k = hi - 1
					continue
				}
				f.vrows = append(f.vrows, vrow{old: k, new: k})
			}
			i = j
			continue
		}
		for j < len(rows) && rows[j].Kind != diff.Context {
			j++
		}
		// The middle of a block that moved without an edit is folded like
		// unchanged lines. folds holds the number of hidden rows by the
		// first of them.
		folds := map[int]int{}
		for k := i; k < j; k++ {
			end := movedRun(k)
			// With a file beside, a moved block is shown whole, so that
			// each of its lines is beside its other end.
			if lo, hi := k+foldContext, end-foldContext; f.fold && f.beside == nil && hi-lo >= minFold && !f.expanded[lo] && !pinned(lo, hi) {
				folds[lo] = hi - lo
			}
			k = max(end-1, k)
		}
		if f.split {
			// A removed line and an added line share a row only when one
			// replaced the other: the removed lines are directly followed
			// by the added lines. A moved line has its other end elsewhere,
			// so it has a row of its own, and so has a fold of moved lines.
			var dels, ins []int
			flush := func() {
				for k := range max(len(dels), len(ins)) {
					v := vrow{old: -1, new: -1}
					if k < len(dels) {
						v.old = dels[k]
					}
					if k < len(ins) {
						v.new = ins[k]
					}
					f.vrows = append(f.vrows, v)
				}
				dels, ins = dels[:0], ins[:0]
			}
			for k := i; k < j; k++ {
				switch n := folds[k]; {
				case n > 0:
					flush()
					f.vrows = append(f.vrows, vrow{old: k, new: k, fold: n})
					k += n - 1
				case rows[k].MovedTo != nil:
					flush()
					f.vrows = append(f.vrows, vrow{old: k, new: -1})
				case rows[k].MovedFrom != nil:
					flush()
					f.vrows = append(f.vrows, vrow{old: -1, new: k})
				case rows[k].Kind == diff.Delete:
					dels = append(dels, k)
				case rows[k].Kind == diff.Insert:
					ins = append(ins, k)
				default:
					flush()
					f.vrows = append(f.vrows, vrow{old: k, new: k})
				}
			}
			flush()
		} else {
			// The old lines of the block come first, then its new lines.
			for side, other := range [2]diff.Kind{diff.Insert, diff.Delete} {
				for k := i; k < j; k++ {
					switch n := folds[k]; {
					case rows[k].Kind == other:
					case n > 0:
						f.vrows = append(f.vrows, vrow{old: k, new: k, fold: n})
						k += n - 1
					case side == sideOld:
						f.vrows = append(f.vrows, vrow{old: k, new: -1})
					default:
						f.vrows = append(f.vrows, vrow{old: -1, new: k})
					}
				}
			}
		}
		i = j
	}
	if f.wrap {
		f.wrapRows()
	}
	// Threads follow the row of the line they are on.
	if len(f.threads) > 0 {
		code := f.vrows
		f.vrows = nil
		shown := map[*forge.Thread]bool{}
		for _, v := range code {
			f.vrows = append(f.vrows, v)
			for _, p := range f.rowThreads(v) {
				if shown[p.thread] {
					continue
				}
				shown[p.thread] = true
				for _, r := range f.threadRows(p, cols) {
					f.vrows = append(f.vrows, vrow{old: -1, new: -1, text: r})
				}
			}
		}
	}
	f.minimap, f.lineCols = f.minimap[:0], 0
	for vi, v := range f.vrows {
		for side := range 2 {
			if text, ok := f.lineText(v, side); ok {
				f.lineCols = max(f.lineCols, utf8.RuneCountInString(text[:min(len(text), maxLineBytes)]))
			}
		}
		old, new := f.mapColors(v)
		if old.A == 0 && new.A == 0 {
			continue
		}
		if n := len(f.minimap); n > 0 && f.minimap[n-1].end == vi && f.minimap[n-1].old == old && f.minimap[n-1].new == new {
			f.minimap[n-1].end++
			continue
		}
		f.minimap = append(f.minimap, mapRun{vi, vi + 1, old, new})
	}
}

// row returns the diff row that the list row shows on a side, or -1.
func (v vrow) row(side int) int {
	return [2]int{v.old, v.new}[side]
}

// vrowAt returns list row number vi, or a row of nothing when there is
// none.
func (f *filePanel) vrowAt(vi int) vrow {
	if vi < 0 || vi >= len(f.vrows) {
		return vrow{old: -1, new: -1}
	}
	return f.vrows[vi]
}

// find returns the list row that shows diff row r on the given side.
func (f *filePanel) find(r, side int) int {
	for vi, v := range f.vrows {
		if v.text != nil {
			continue
		}
		if v.fold > 0 {
			if r >= v.old && r < v.old+v.fold {
				return vi
			}
		} else if side == sideOld && v.old == r || side == sideNew && v.new == r {
			return vi
		}
	}
	return 0
}

// top returns the diff row and side shown at the top of the list.
func (f *filePanel) top() (row, side int) {
	// Rows of text have no diff row, so the first code row from the top
	// of the list counts.
	for i := f.list.Position.First; i < len(f.vrows); i++ {
		if v := f.vrows[i]; v.old >= 0 {
			return v.old, sideOld
		} else if v.new >= 0 {
			return v.new, sideNew
		}
	}
	return 0, sideOld
}

func (f *filePanel) scrollTo(vi int) {
	f.list.ScrollTo(max(vi, 0))
}

// setWrap wraps long lines, or leaves them to be scrolled sideways.
func (f *filePanel) setWrap(wrap bool) {
	row, side := f.top()
	f.wrap, f.scrollX = wrap, 0
	f.rebuild()
	f.scrollTo(f.find(row, side))
}

// codeWidth returns the width in pixels that a row has for the code of
// one side: the width of the side less its line numbers.
func (f *filePanel) codeWidth() float32 {
	width := f.rowWidth
	if f.split && !f.plain {
		width /= 2
	}
	return float32(width) - f.codeX(f.cols(), f.advance)
}

// maxScrollX returns how far the code scrolls sideways: until the end of
// the longest line, and the cell after it that stands for the line break,
// is at the right edge.
func (f *filePanel) maxScrollX() int {
	if f.wrap || f.rowWidth == 0 {
		return 0
	}
	return max(int(float32(f.lineCols+1)*f.advance-f.codeWidth()), 0)
}

// wrapRows gives every code row as many list rows as its lines need at
// the width of a column.
func (f *filePanel) wrapRows() {
	f.wrapCols = 80
	if f.advance > 0 && f.rowWidth > 0 {
		f.wrapCols = max(int(f.codeWidth()/f.advance)-1, 20)
	}
	code := f.vrows
	f.vrows = nil
	for _, v := range code {
		// Each side breaks at its own spaces. The row takes as many list
		// rows as the side that needs more.
		parts := 1
		for side := range 2 {
			if text, ok := f.lineText(v, side); ok && v.fold == 0 {
				parts = max(parts, len(wrapParts(text, f.wrapCols)))
			}
		}
		for part := range parts {
			v.part, v.more = part, part < parts-1
			f.vrows = append(f.vrows, v)
		}
	}
}

func (f *filePanel) setSplit(split bool) {
	row, side := f.top()
	f.split = split
	f.rebuild()
	f.scrollTo(f.find(row, side))
}

// setFold folds the unchanged lines away from changes, or shows them all.
func (f *filePanel) setFold(fold bool) {
	row, side := f.top()
	f.fold = fold
	f.rebuild()
	f.scrollTo(f.find(row, side))
}

// mapRun is a run of list rows that the minimap draws in one color per
// side. A zero color leaves that side empty.
type mapRun struct {
	start, end int // list rows, end exclusive
	old, new   color.NRGBA
}

// mapColors returns the minimap colors of one list row.
func (f *filePanel) mapColors(v vrow) (old, new color.NRGBA) {
	if v.text != nil {
		return v.text.bar, v.text.bar // a comment thread
	}
	// A fold of moved lines counts for the side that the lines are on.
	switch {
	case v.fold > 0 && f.rows[v.old].Kind == diff.Context:
		return
	case v.fold > 0 && f.rows[v.old].Kind == diff.Insert:
		v.old = -1
	case v.fold > 0:
		v.new = -1
	}
	side := func(row, side int) color.NRGBA {
		if row < 0 {
			return color.NRGBA{}
		}
		switch r := f.rows[row]; {
		case side == sideOld && r.MovedTo != nil, side == sideNew && r.MovedFrom != nil:
			return colMapMoved[side]
		case r.Kind == diff.Change:
			return colModified
		case r.Kind == diff.Delete:
			return colDeleted
		case r.Kind == diff.Insert:
			return colAdded
		}
		return color.NRGBA{}
	}
	old, new = side(v.old, sideOld), side(v.new, sideNew)
	if !f.split {
		// The combined view has one column, so the strip has one too.
		if old.A == 0 {
			old = new
		}
		new = old
	}
	return old, new
}

// layoutMinimap draws a narrow overview of the whole file beside the
// scrollbar: where its changes and the matches of the find box are, and
// which part is on screen. In the
// side-by-side view its left half stands for the old side and its right
// half for the new side. A click or drag scrolls there.
func (a *App) layoutMinimap(gtx C) D {
	f := &a.file
	size := image.Pt(gtx.Dp(18), gtx.Constraints.Max.Y)
	defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
	fillRect(gtx, image.Rectangle{Max: size}, colRowAbsent)
	if len(f.vrows) == 0 {
		return D{Size: size}
	}
	// A short file is drawn at its real row height, a long one is scaled
	// to fit.
	unit := min(float32(size.Y)/float32(len(f.vrows)), float32(a.cell.height))
	pointer.CursorPointer.Add(gtx.Ops)
	event.Op(gtx.Ops, &f.mapTag)
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: &f.mapTag, Kinds: pointer.Press | pointer.Drag})
		if !ok {
			break
		}
		if e, ok := ev.(pointer.Event); ok {
			a.focus = panelFile
			f.scrollTo(min(int(e.Position.Y/unit), len(f.vrows)-1) - f.list.Position.Count/2)
			gtx.Execute(op.InvalidateCmd{})
		}
	}
	span := func(start, end int) (y0, y1 int) {
		y0 = int(float32(start) * unit)
		return y0, max(int(float32(end)*unit), y0+gtx.Dp(2))
	}
	half := size.X / 2
	for _, r := range f.minimap {
		y0, y1 := span(r.start, r.end)
		if r.old.A != 0 {
			fillRect(gtx, image.Rect(gtx.Dp(2), y0, half, y1), r.old)
		}
		if r.new.A != 0 {
			fillRect(gtx, image.Rect(half, y0, size.X-gtx.Dp(2), y1), r.new)
		}
	}
	for _, vi := range f.found {
		y0, y1 := span(vi, vi+1)
		fillRect(gtx, image.Rect(0, y0, size.X, y1), colFoundMap)
	}
	p := f.list.Position
	y0, y1 := span(p.First, p.First+p.Count)
	y1 = max(y1, y0+gtx.Dp(6)) // keep the screen marker visible in a long file
	fillRect(gtx, image.Rect(0, y0, size.X, y1), color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0x30})
	return D{Size: size}
}

func (f *filePanel) isChange(vi int) bool {
	v := f.vrows[vi]
	return v.fold == 0 && v.text == nil && (v.old < 0 || v.new < 0 || f.rows[v.old].Kind != diff.Context)
}

// nextChange scrolls to the next or previous block of changed lines.
func (f *filePanel) nextChange(dir int) {
	p := f.list.Position
	from := f.nav
	if from < p.First || from >= p.First+p.Count {
		from = p.First
	}
	for vi := from + dir; vi >= 0 && vi < len(f.vrows); vi += dir {
		if f.isChange(vi) && (vi == 0 || !f.isChange(vi-1)) {
			f.nav = vi
			f.scrollTo(vi - foldContext)
			return
		}
	}
}

func (f *filePanel) key(name key.Name, cell cellMetrics) {
	page := max(f.list.Position.Count-2, 1)
	switch name {
	case key.NameLeftArrow, "H":
		f.scrollX = max(f.scrollX-int(8*cell.advance), 0)
	case key.NameRightArrow, "L":
		f.scrollX = min(f.scrollX+int(8*cell.advance), f.maxScrollX())
	case key.NameHome:
		f.scrollTo(0)
	case key.NameEnd:
		f.scrollTo(len(f.vrows) - 1)
	default:
		if delta, ok := motion(name, page); ok {
			if delta == 1 || delta == -1 {
				delta *= 3
			}
			f.list.ScrollBy(float32(delta))
		}
	}
}

// jump opens the other end of a moved block and marks it.
func (a *App) jump(c moveChip, fromSide int) {
	f := &a.file
	if name := a.rev.changes[c.move.File].Path; name != f.path {
		a.openFile(name)
		a.tree.reveal(name)
	}
	side := 1 - fromSide
	f.mark(side, c)
	f.scrollTo(f.lineRow(side, c.move.Line) - foldContext)
}

// mark marks the lines on a side that are the other end of a moved block.
func (f *filePanel) mark(side int, c moveChip) {
	f.targetNew, f.targetLo, f.targetHi = side == sideNew, c.move.Line, c.move.Line+c.n
}

// lineRow returns the list row that shows a line of a side, or 0 if none
// does.
func (f *filePanel) lineRow(side, line int) int {
	for i, r := range f.rows {
		if [2]int{r.Old, r.New}[side] == line {
			return f.find(i, side)
		}
	}
	return 0
}

// movedLine returns the other end of the moved line that diff row number
// row has on a side, or nil.
func (f *filePanel) movedLine(row, side int) *diff.Move {
	switch {
	case row < 0:
		return nil
	case side == sideOld:
		return f.rows[row].MovedTo
	}
	return f.rows[row].MovedFrom
}

// Keys of filePanel.clicks: the list row times clickKinds plus one of
// these. clickAction and the kinds after it are the links of a text row,
// in order.
const (
	clickFold = iota
	clickChipOld
	clickChipNew
	clickAction
	clickKinds = 16
)

// click returns the clickable for one element of a list row, and notes
// in f.clicked when it was clicked.
func (f *filePanel) click(gtx C, vi, kind int) *widget.Clickable {
	k := vi*clickKinds + kind
	c := f.clicks[k]
	if c == nil {
		c = new(widget.Clickable)
		f.clicks[k] = c
	}
	if c.Clicked(gtx) {
		f.clicked = k
	}
	return c
}

func (a *App) layoutFile(gtx C) D {
	f := &a.file
	f.clicked = -1
	d := a.layoutFilePanel(gtx)
	// A click is noted while the visible rows are laid out and applied
	// afterwards, because it changes the rows.
	if k := f.clicked; k >= 0 {
		a.focus = panelFile
		v := f.vrows[k/clickKinds]
		switch kind := k % clickKinds; kind {
		default:
			v.text.segs[kind-clickAction].action()
		case clickFold:
			row, side := f.top()
			f.expanded[v.old] = true
			f.rebuild()
			f.scrollTo(f.find(row, side))
		case clickChipOld, clickChipNew:
			side := kind - clickChipOld
			row := v.row(side)
			if f.split {
				// Side by side, the arrow shows the other end beside the
				// line. With a file beside already, that aligns it at
				// this line, or shows another file.
				a.showBeside(row, 1-side)
				break
			}
			a.jump(*f.chips[side][row], side)
		}
		gtx.Execute(op.InvalidateCmd{})
	}
	return d
}

func (a *App) layoutFilePanel(gtx C) D {
	f := &a.file
	// Text rows are wrapped to the width of the panel.
	if f.rowWidth != f.builtWidth && (f.info || f.wrap || len(f.threads) > 0) {
		f.advance = a.cell.advance
		a.redrawThreads()
	}
	return panel(gtx, a.focus == panelFile,
		func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle, Spacing: layout.SpaceBetween}.Layout(gtx,
				layout.Rigid(func(gtx C) D {
					b := f.beside
					if b == nil || !f.split {
						return D{}
					}
					if b.close.Clicked(gtx) {
						a.closeBeside()
						return D{}
					}
					return layout.Inset{Right: 12}.Layout(gtx, func(gtx C) D {
						return a.button(gtx, &b.close, "Close "+path.Base([2]string{b.oldPath, b.newPath}[b.side]), false)
					})
				}),
				layout.Flexed(1, a.code(f.title, colFg).Layout),
				layout.Rigid(func(gtx C) D {
					label, col := a.serverLabel()
					if label == "" {
						return D{}
					}
					return layout.Inset{Right: 12}.Layout(gtx, a.label(label, col).Layout)
				}),
				layout.Rigid(func(gtx C) D {
					if f.added+f.removed == 0 {
						return D{}
					}
					return layout.Inset{Right: 12}.Layout(gtx, func(gtx C) D {
						return layout.Flex{}.Layout(gtx,
							layout.Rigid(a.code(fmt.Sprintf("+%d ", f.added), colAdded).Layout),
							layout.Rigid(a.code(fmt.Sprintf("-%d", f.removed), colDeleted).Layout))
					})
				}),
				layout.Rigid(func(gtx C) D {
					if f.plain {
						return D{}
					}
					return layout.Inset{Right: 12}.Layout(gtx, func(gtx C) D {
						return a.toggle(gtx, &f.foldToggle, &f.fold, f.setFold)
					})
				}),
				layout.Rigid(func(gtx C) D {
					if f.info {
						return D{}
					}
					return layout.Inset{Right: 12}.Layout(gtx, func(gtx C) D {
						return a.toggle(gtx, &f.wrapToggle, &f.wrap, f.setWrap)
					})
				}),
				layout.Rigid(func(gtx C) D {
					return a.toggle(gtx, &f.toggle, &f.split, f.setSplit)
				}),
			)
		},
		func(gtx C) D {
			if a.compose != nil {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
					layout.Flexed(1, a.layoutFileBody), layout.Rigid(a.layoutComposer))
			}
			return a.layoutFileBody(gtx)
		},
	)
}

func (a *App) layoutFileBody(gtx C) D {
	f := &a.file
	{
		{
			message := f.notice
			if f.path == "" {
				message = "Select a file in the tree. Press ? for the list of controls."
			}
			if message != "" {
				return layout.Center.Layout(gtx, a.label(message, colDim).Layout)
			}
			list := func(gtx C) D {
				// The list takes vertical scrolling. Horizontal scrolling,
				// which a wheel sends while shift is held, moves the code.
				// Presses and drags select code.
				size := gtx.Constraints.Max
				defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
				pointer.CursorText.Add(gtx.Ops)
				event.Op(gtx.Ops, f)
				for {
					ev, ok := gtx.Event(pointer.Filter{Target: f,
						Kinds:   pointer.Scroll | pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel | pointer.Move | pointer.Leave,
						ScrollX: pointer.ScrollRange{Min: -f.scrollX, Max: f.maxScrollX() - f.scrollX}})
					if !ok {
						break
					}
					if e, ok := ev.(pointer.Event); ok {
						// The file beside takes no presses, and it hides
						// the lines that would take them.
						hidden := f.covered(e.Position.X)
						if !hidden {
							a.hoverEvent(gtx, e)
						}
						switch {
						case e.Kind == pointer.Scroll:
							f.scrollX += int(e.Scroll.X)
						case e.Kind == pointer.Move, e.Kind == pointer.Leave, e.Kind == pointer.Press && hidden:
						default:
							a.selectionEvent(gtx, e)
						}
					}
				}
				a.scrollSelection(gtx, size)
				// A narrower panel or shorter lines leave less to scroll over.
				f.scrollX = min(max(f.scrollX, 0), f.maxScrollX())
				d := material.List(a.th, &f.list).Layout(gtx, len(f.vrows), a.fileRow)
				a.layoutBeside(gtx, size)
				a.layoutHover(gtx, size)
				return d
			}
			// One scrollbar below the code scrolls it sideways, in the
			// side-by-side view both sides together. Flex lays it out
			// before the list, which then shows the position it was
			// dragged to.
			hbar := func(gtx C) D {
				if f.maxScrollX() == 0 {
					return D{}
				}
				content := float32(f.maxScrollX()) + f.codeWidth()
				start := float32(f.scrollX) / content
				d := material.Scrollbar(a.th, &f.hbar).Layout(gtx, layout.Horizontal, start, start+f.codeWidth()/content)
				f.scrollX += int(f.hbar.ScrollDistance() * content)
				return d
			}
			code := func(gtx C) D {
				return layout.Flex{Axis: layout.Vertical}.Layout(gtx, layout.Flexed(1, list), layout.Rigid(hbar))
			}
			if f.plain && len(f.found) == 0 {
				return code(gtx)
			}
			return layout.Flex{}.Layout(gtx, layout.Flexed(1, code), layout.Rigid(a.layoutMinimap))
		}
	}
}

func (a *App) fileRow(gtx C, vi int) D {
	f := &a.file
	v := f.vrows[vi]
	size := image.Pt(gtx.Constraints.Max.X, a.cell.height)
	gtx.Constraints = layout.Exact(size)
	f.rowWidth, f.pad = size.X, gtx.Dp(6)
	if f.moves {
		f.pad += int(1.5 * a.cell.advance) // room for the arrows of moved lines
	}
	switch {
	case v.text != nil:
		a.drawTextRow(gtx, vi, size.X, v.text)
	case v.fold > 0:
		return f.click(gtx, vi, clickFold).Layout(gtx, func(gtx C) D {
			pointer.CursorPointer.Add(gtx.Ops)
			fillRect(gtx, image.Rectangle{Max: size}, colRowFold)
			text := fmt.Sprintf("⋯ %d unchanged lines ⋯", v.fold)
			switch f.rows[v.old].Kind {
			case diff.Delete:
				text = fmt.Sprintf("⋯ %d unchanged lines %s ⋯", v.fold, f.chips[sideOld][v.old].text)
			case diff.Insert:
				text = fmt.Sprintf("⋯ %d unchanged lines %s ⋯", v.fold, f.chips[sideNew][v.old].text)
			}
			return layout.Center.Layout(gtx, a.label(text, colDim).Layout)
		})
	case f.plain:
		a.drawLine(gtx, f, vi, size.X, f.lineSpec(v.new, sideNew, 1))
	case f.split:
		half := size.X / 2
		a.drawLine(gtx, f, vi, half, f.lineSpec(v.old, sideOld, 1))
		fillRect(gtx, image.Rect(half, 0, half+1, size.Y), colHandle)
		defer op.Offset(image.Pt(half+1, 0)).Push(gtx.Ops).Pop()
		a.drawLine(gtx, f, vi, size.X-half-1, f.lineSpec(v.new, sideNew, 1))
	case v.old >= 0 && v.new >= 0:
		s := f.lineSpec(v.new, sideNew, 2)
		s.nums = [2]int{f.rows[v.old].Old + 1, s.nums[0]}
		a.drawLine(gtx, f, vi, size.X, s)
	case v.old >= 0:
		s := f.lineSpec(v.old, sideOld, 2)
		s.sign = "-"
		a.drawLine(gtx, f, vi, size.X, s)
	default:
		s := f.lineSpec(v.new, sideNew, 2)
		s.nums, s.sign = [2]int{0, s.nums[0]}, "+"
		a.drawLine(gtx, f, vi, size.X, s)
	}
	return D{Size: size}
}

// lineSpec describes one side of a diff row for drawLine.
type lineSpec struct {
	absent bool   // the row has no line on this side
	cols   int    // number of line number columns
	nums   [2]int // line numbers counted from 1, 0 for none
	sign   string
	text   string
	hl     []span
	bg     color.NRGBA
	marks  []diff.Mark
	markBg color.NRGBA
	chip   *moveChip
	side   int
	target bool
}

func (f *filePanel) lineSpec(row, side, cols int) lineSpec {
	s := lineSpec{cols: cols, side: side}
	if row < 0 {
		s.absent, s.bg = true, colRowAbsent
		return s
	}
	r := f.rows[row]
	line, lines, hl := r.Old, f.old, f.oldHL
	moved := r.MovedTo != nil
	if side == sideNew {
		line, lines, hl = r.New, f.new, f.newHL
		moved = r.MovedFrom != nil
	}
	s.nums[0], s.text = line+1, lines[line]
	if f.info {
		s.nums[0] = 0 // commit details have no line numbers
	}
	if hl != nil {
		s.hl = hl[line]
	}
	switch {
	case moved && side == sideOld:
		s.bg, s.marks, s.markBg = colRowMoved[side], r.OldMarks, colMarkRemoved
	case moved:
		s.bg, s.marks, s.markBg = colRowMoved[side], r.NewMarks, colMarkAdded
	case r.Kind == diff.Delete:
		s.bg = colRowRemoved
	case r.Kind == diff.Insert:
		s.bg = colRowAdded
	case r.Kind == diff.Change && side == sideOld:
		s.bg, s.marks, s.markBg = colRowEditOld, r.OldMarks, colMarkRemoved
	case r.Kind == diff.Change:
		s.bg, s.marks, s.markBg = colRowEditNew, r.NewMarks, colMarkAdded
	}
	s.chip = f.chips[side][row]
	s.target = f.targetNew == (side == sideNew) && line >= f.targetLo && line < f.targetHi
	return s
}

// drawLine draws line numbers and one line of code of f in a row of the
// given width, starting at the current offset.
func (a *App) drawLine(gtx C, f *filePanel, vi, width int, s lineSpec) {
	adv, h := a.cell.advance, a.cell.height
	defer clip.Rect{Max: image.Pt(width, h)}.Push(gtx.Ops).Pop()
	if s.bg.A != 0 {
		fillRect(gtx, image.Rect(0, 0, width, h), s.bg)
	}
	if s.absent {
		return
	}
	if s.target {
		fillRect(gtx, image.Rect(0, 0, gtx.Dp(3), h), colAccent)
	}
	x := float32(f.pad)
	v := f.vrows[vi]
	for _, n := range s.nums[:s.cols] {
		if n > 0 && v.part == 0 {
			str := strconv.Itoa(n)
			a.drawText(gtx, x+float32(f.digits-len(str))*adv, str, colGutter)
		}
		x += float32(f.digits+1) * adv
	}
	if s.cols > 1 {
		if v.part == 0 {
			a.drawText(gtx, x, s.sign, colGutter)
		}
		x += 2 * adv
	}

	text := s.text
	if len(text) > maxLineBytes {
		cut := maxLineBytes
		for !utf8.RuneStart(text[cut]) {
			cut--
		}
		text = text[:cut]
	}
	ascii := utf8.RuneCountInString(text) == len(text)
	col := func(offset int) float32 {
		offset = min(offset, len(text))
		if !ascii {
			offset = utf8.RuneCountInString(text[:offset])
		}
		return float32(offset) * adv
	}
	codeX := int(x)
	// The row shows the line from the column first on. Without wrapping
	// that is the horizontal scroll position. With wrapping it is where
	// this row's part of the line starts, and nothing past the part is
	// drawn.
	first, right := float32(f.scrollX), width
	length := utf8.RuneCountInString(text)
	end := length + 1 // one cell past the end stands for the line break
	if f.wrap {
		from, to := f.partOf(text, v.part)
		first, end = float32(from)*adv, to-from
		if to == length && !v.more {
			end++
		}
		right = min(width, codeX+int(float32(end)*adv))
	}
	visible := float32(right-codeX) + first
	func() {
		defer clip.Rect{Min: image.Pt(codeX, 0), Max: image.Pt(right, h)}.Push(gtx.Ops).Pop()
		defer op.Offset(image.Pt(codeX-int(first), 0)).Push(gtx.Ops).Pop()
		for _, m := range s.marks {
			fillRect(gtx, image.Rect(int(col(m.Start)), 0, int(col(m.End)), h), s.markBg)
		}
		for _, m := range f.match.marks(text) {
			fillRect(gtx, image.Rect(int(col(m.Start)), 0, int(col(m.End)), h), colFound)
		}
		if from, to, ok := f.selectedCols(vi, s.side); ok {
			// The selection counts columns from the start of the row.
			if from, to = min(from, end), min(to, end); to > from {
				fillRect(gtx, image.Rect(int(first+float32(from)*adv), 0, int(first+float32(to)*adv), h), colTextSelected)
			}
		}
		if s.hl == nil {
			a.drawText(gtx, 0, text, colFg)
			return
		}
		for _, sp := range s.hl {
			if sp.start >= len(text) || col(sp.start) > visible {
				break
			}
			a.drawText(gtx, col(sp.start), text[sp.start:min(sp.end, len(text))], sp.col)
		}
	}()

	if s.chip != nil && v.part == 0 {
		// A moved line has an arrow left of its line number. A click on
		// it goes to the other end of the move, and the pointer over it
		// shows where that is.
		kind := clickChipOld
		if s.side == sideNew {
			kind = clickChipNew
		}
		click := f.click(gtx, vi, kind)
		stack := op.Offset(image.Pt(gtx.Dp(3), 0)).Push(gtx.Ops)
		click.Layout(gtx, func(gtx C) D {
			pointer.CursorPointer.Add(gtx.Ops)
			a.drawText(gtx, 0, s.chip.arrow, colMapMoved[s.side])
			return D{Size: image.Pt(f.pad-gtx.Dp(3), h)}
		})
		stack.Pop()
		if click.Hovered() {
			defer op.Offset(image.Pt(f.pad, 0)).Push(gtx.Ops).Pop()
			layout.Background{}.Layout(unbounded(gtx), fill(colMoveChip), func(gtx C) D {
				return layout.Inset{Left: 6, Right: 6}.Layout(gtx, a.label(s.chip.text, rgb(0xffffff)).Layout)
			})
		}
	}
}

// drawText draws code text at a horizontal offset.
func (a *App) drawText(gtx C, x float32, s string, c color.NRGBA) {
	if s == "" {
		return
	}
	defer op.Offset(image.Pt(int(math.Round(float64(x))), 0)).Push(gtx.Ops).Pop()
	a.code(s, c).Layout(unbounded(gtx))
}

// infoPath is the path of the tree entry that shows the details of the
// reviewed commits. No file can have this path.
const infoPath = "\x00commits"

// openInfo shows the merge request, or the header and the message of
// every reviewed commit.
func (a *App) openInfo() {
	f := &a.file
	f.info, f.infoRows = true, a.infoRows
	switch n := len(a.rev.commits); {
	case a.rev.title(a.mr) != "":
		f.title = a.rev.title(a.mr)
	case n > 1:
		f.title = fmt.Sprintf("%d commit messages", n)
	case n == 0:
		f.title = "No commit selected"
	default:
		f.title = "Commit message"
	}
	f.rebuild()
}
