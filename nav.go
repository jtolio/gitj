package main

import (
	"context"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gioui.org/f32"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"gioui.org/x/component"

	"github.com/jtolio/gitj/internal/diff"
	"github.com/jtolio/gitj/internal/lsp"
	"github.com/jtolio/gitj/internal/nav"
	"github.com/jtolio/gitj/internal/repo"
)

const (
	// maxNavLines is the number of lines with a name that a search reads.
	maxNavLines = 5000
	// hoverDelay is how long the pointer rests on a name before its
	// definition is shown.
	hoverDelay = 500 * time.Millisecond
	// Limits of the box that shows a definition.
	maxHoverLines = 24
	maxHoverCols  = 110
	// maxLocCols is the width of the widest location in the results.
	maxLocCols = 48
)

// symbol is a name in the code of the file panel.
type symbol struct {
	word string
	// old says that the name is on the old side of a changed file. path,
	// line and col, in bytes, are where it is in the file of that side.
	old       bool
	path      string
	line, col int
}

// place is a position of the file panel to come back to.
type place struct {
	path      string
	row, side int
}

// lookup is a search in the background. A new one replaces the one
// before it.
type lookup struct {
	gen    int
	cancel context.CancelFunc
}

// navPanel holds the results of a search for a name, and the places that
// jumps to results came from.
type navPanel struct {
	open          bool
	title, status string
	old           bool // the results are of the old side of the review
	rows          []nav.Result
	clicks        []widget.Clickable
	list          widget.List
	split         component.Resize // between the file and the results
	close         widget.Clickable
	cursor        int
	search        lookup
	cache         nav.Cache
	back, forward []place

	// hover is the name under the pointer, and hoverAt the pointer. Once
	// the pointer has rested there until hoverDue, hoverText describes
	// the definitions with that name.
	hover     symbol
	hovering  bool
	hoverAt   f32.Point
	hoverDue  time.Time
	hoverWait bool
	hoverText []string
	hoverLook lookup
}

// treeSource provides the files of a commit to a search.
type treeSource struct {
	repo   *repo.Repo
	commit repo.Hash
}

func (s treeSource) Grep(ctx context.Context, word string) (map[string][]int, bool, error) {
	return s.repo.Grep(ctx, s.commit, word, maxNavLines)
}

func (s treeSource) Lines(path string) ([]string, string, bool) {
	if filepath.IsAbs(path) {
		// A file outside of the repository, which a language server led to.
		data, err := os.ReadFile(path)
		return diff.Lines(string(data)), path, err == nil
	}
	f, ok := s.repo.FileAt(s.commit, path)
	if !ok {
		return nil, "", false
	}
	c, err := s.repo.Content(f)
	if err != nil || c.Notice != "" {
		return nil, "", false
	}
	// The lines are those that the file panel shows, so that columns agree.
	return diff.Lines(c.Text), f.Blob.String(), true
}

// navigator searches the commit of one side of the review.
func (a *App) navigator(old bool) nav.Navigator {
	commit := a.rev.to
	if old {
		commit = a.rev.from
	}
	return nav.Navigator{Source: treeSource{a.repo, commit}, Cache: &a.nav.cache}
}

// start begins a search. It returns the context of the search, and a
// function that applies its result in the frame loop, unless another
// search or another review has begun since.
func (a *App) start(l *lookup) (context.Context, func(func())) {
	if l.cancel != nil {
		l.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	l.cancel = cancel
	l.gen++
	gen, rev := l.gen, a.rev
	return ctx, func(f func()) {
		a.apply <- func() {
			if l.gen == gen && a.rev == rev {
				f()
			}
		}
		a.win.Invalidate()
	}
}

// resetNav drops the results and the places of a review that is over.
func (a *App) resetNav() {
	n := &a.nav
	for _, l := range []*lookup{&n.search, &n.hoverLook} {
		if l.cancel != nil {
			l.cancel()
		}
		l.gen++
	}
	n.open, n.rows, n.back, n.forward = false, nil, nil, nil
	a.clearHover()
	if a.focus == panelNav {
		a.focus = panelFile
	}
}

func isNameRune(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

// symbolAt returns the name at a text position of the file panel. side
// is the side of the side-by-side view, or negative where rows hold one
// line each.
func (a *App) symbolAt(side int, at textPos) (symbol, bool) {
	f := &a.file
	if a.rev == nil || f.info || f.notice != "" || at.vi < 0 || at.vi >= len(f.vrows) {
		return symbol{}, false
	}
	v := f.vrows[at.vi]
	if v.text != nil || v.fold > 0 {
		return symbol{}, false
	}
	if side < 0 {
		side = sideNew
		if v.new < 0 {
			side = sideOld
		}
	}
	text, ok := f.lineText(v, side)
	if !ok {
		return symbol{}, false
	}
	col := at.col
	if f.wrap {
		from, _ := f.partOf(text, v.part)
		col += from
	}
	runes := []rune(text)
	if col >= len(runes) || !isNameRune(runes[col]) {
		return symbol{}, false
	}
	start, end := col, col
	for start > 0 && isNameRune(runes[start-1]) {
		start--
	}
	for end < len(runes) && isNameRune(runes[end]) {
		end++
	}
	if unicode.IsDigit(runes[start]) {
		return symbol{}, false
	}
	s := symbol{word: string(runes[start:end]), path: f.path, col: len(string(runes[:start]))}
	if side == sideOld {
		s.line = f.rows[v.old].Old
	} else {
		s.line = f.rows[v.new].New
	}
	if f.changed {
		s.old, s.path = side == sideOld, f.newPath
		if s.old {
			s.path = f.oldPath
		}
	}
	// Without the rebase, the old side of a comparison is not a commit.
	if s.old && a.rev.rebase != nil {
		return symbol{}, false
	}
	return s, true
}

// symbolUnder returns the name under a pointer position in the code list.
func (a *App) symbolUnder(p f32.Point) (symbol, bool) {
	f := &a.file
	if rowAt(&f.list, p.Y, a.cell.height) >= len(f.vrows) {
		return symbol{}, false
	}
	// locate finds the nearest gap between two characters. Half a
	// character to the left of the pointer, that is the start of the
	// character under it.
	p.X -= a.cell.advance / 2
	side, at := f.locate(p, a.cell, -2)
	return a.symbolAt(side, at)
}

// currentSymbol returns the name that a key acts on: the one under the
// pointer, or else the one where the selection ends.
func (a *App) currentSymbol() (symbol, bool) {
	if a.nav.hovering {
		return a.nav.hover, true
	}
	if s := &a.file.sel; s.placed {
		return a.symbolAt(s.side, s.head)
	}
	return symbol{}, false
}

// showResults opens the results panel with the given rows.
func (a *App) showResults(title string, rows []nav.Result, old, more bool) {
	n := &a.nav
	n.open, n.title, n.rows, n.old, n.cursor = true, title, rows, old, 0
	n.clicks = make([]widget.Clickable, len(rows))
	n.list.Position = layout.Position{}
	files := map[string]bool{}
	for _, r := range rows {
		files[r.Path] = true
	}
	n.status = fmt.Sprintf("%d in %d files", len(rows), len(files))
	if len(files) == 1 {
		n.status = fmt.Sprintf("%d", len(rows))
	}
	if more {
		n.status += fmt.Sprintf(", from the first %d lines with the name", maxNavLines)
	}
}

// failed shows that a search did not work.
func (a *App) failed(title string, err error) {
	a.showResults(title, nil, false, false)
	a.nav.status = err.Error()
}

// findDefinitions lists the definitions with a name that the code at
// the name can refer to. A single one is shown in the file panel at once.
func (a *App) findDefinitions(s symbol) {
	ctx, post := a.start(&a.nav.search)
	n := a.navigator(s.old)
	go func() {
		defs, err := n.Definitions(ctx, s.path, s.line, s.col, s.word)
		post(func() {
			switch {
			case err != nil:
				a.failed("Definitions named "+s.word, err)
			case len(defs) == 1:
				a.goTo(defs[0], s.old)
			default:
				a.showResults("Definitions named "+s.word, defs, s.old, false)
			}
		})
	}()
}

// findText lists the lines that contain a name as a word.
func (a *App) findText(s symbol) {
	ctx, post := a.start(&a.nav.search)
	n := a.navigator(s.old)
	go func() {
		lines, more, err := n.Text(ctx, s.word)
		post(func() {
			if err != nil {
				a.failed("Lines with the word "+s.word, err)
				return
			}
			a.showResults("Lines with the word "+s.word, lines, s.old, more)
		})
	}()
}

// showOutline lists the definitions in the open file.
func (a *App) showOutline() {
	f := &a.file
	path := f.path
	if f.changed {
		path = f.newPath
	}
	if a.rev == nil || f.info || !nav.Supported(path) {
		return
	}
	a.start(&a.nav.search) // a search that is under way would replace the outline
	a.showResults("Definitions in "+path, a.navigator(false).Outline(path), false, false)
}

// place returns the position of the file panel.
func (a *App) place() place {
	row, side := a.file.top()
	return place{a.file.path, row, side}
}

func (a *App) open(path string) {
	if a.file.path != path {
		a.openFile(path)
		a.tree.reveal(path)
	}
}

// goTo shows a result in the file panel and marks its line.
func (a *App) goTo(r nav.Result, old bool) {
	n := &a.nav
	n.back, n.forward = append(n.back, a.place()), nil
	a.clearHover() // the name is no longer under the pointer
	path, side := r.Path, sideNew
	if old {
		// The old side of a changed file is shown with the file that it
		// became. A file without a change is the same on both sides.
		for _, c := range a.rev.changes {
			if c.OldPath == r.Path && !c.Old.Blob.IsZero() {
				path, side = c.Path, sideOld
			}
		}
	}
	a.open(path)
	a.focus = panelFile
	f := &a.file
	for i, row := range f.rows {
		if side == sideOld && row.Old != r.Line || side == sideNew && row.New != r.Line {
			continue
		}
		line := r.Line
		if row.Kind == diff.Context {
			side, line = sideNew, row.New // the mark is drawn on the new side
		}
		vi := f.find(i, side)
		if v := f.vrows[vi]; v.fold > 0 {
			f.expanded[v.old] = true
			f.rebuild()
			vi = f.find(i, side)
		}
		f.targetNew, f.targetLo, f.targetHi = side == sideNew, line, line+1
		f.scrollTo(vi - foldContext)
		return
	}
}

// goBack returns to where the last jump came from, and with forward set
// takes that jump again.
func (a *App) goBack(forward bool) {
	n := &a.nav
	from, to := &n.back, &n.forward
	if forward {
		from, to = to, from
	}
	if len(*from) == 0 {
		return
	}
	p := (*from)[len(*from)-1]
	*from = (*from)[:len(*from)-1]
	*to = append(*to, a.place())
	a.clearHover()
	a.open(p.path)
	a.file.scrollTo(a.file.find(p.row, p.side))
}

func (a *App) clearHover() {
	n := &a.nav
	n.hovering, n.hoverWait, n.hoverText = false, false, nil
	if n.hoverLook.cancel != nil {
		n.hoverLook.cancel()
	}
}

// hoverEvent follows the pointer over the code. A scroll or a press puts
// other code under the pointer or starts something else, so the box goes
// away. The pointer rests again where a button is released.
func (a *App) hoverEvent(gtx C, e pointer.Event) {
	n := &a.nav
	if e.Kind != pointer.Move && e.Kind != pointer.Release {
		a.clearHover()
		return
	}
	s, ok := a.symbolUnder(e.Position)
	if ok && n.hovering && s == n.hover {
		return
	}
	a.clearHover()
	if ok {
		n.hover, n.hovering, n.hoverAt = s, true, e.Position
		n.hoverDue, n.hoverWait = gtx.Now.Add(hoverDelay), true
		gtx.Execute(op.InvalidateCmd{At: n.hoverDue})
	}
}

// describe looks up the name under the pointer, to show beside it the
// most exact description that there is: what a language server says about
// it, or else the definitions with that name, one in full or several as a
// list. A server that is still reading its project is not waited for.
func (a *App) describe() {
	s := a.nav.hover
	if !nav.Supported(s.path) {
		return
	}
	ctx, post := a.start(&a.nav.hoverLook)
	n := a.navigator(s.old)
	p, precise := a.precise(s)
	precise = precise && p.can(lsp.Hovers)
	show := func(text []string) {
		post(func() {
			if a.nav.hovering && a.nav.hover == s {
				a.nav.hoverText = text
			}
		})
	}
	go func() {
		if precise {
			if text := p.hover(ctx); text != nil {
				show(text)
				return
			}
		}
		defs, err := n.Definitions(ctx, s.path, s.line, s.col, s.word)
		if err != nil || len(defs) == 0 {
			return
		}
		where := func(r nav.Result) string { return fmt.Sprintf("%s:%d", r.Path, r.Line+1) }
		var text []string
		if len(defs) == 1 {
			text = append([]string{where(defs[0])}, n.Doc(defs[0])...)
		} else {
			text = []string{fmt.Sprintf("%d definitions named %s", len(defs), s.word)}
			for _, r := range defs[:min(len(defs), maxHoverLines-2)] {
				text = append(text, where(r)+"  "+strings.TrimSpace(r.Text))
			}
		}
		show(text)
	}()
}

// layoutHover draws the definitions with the name under the pointer in a
// box below the name, or above it where there is no room below. size is
// that of the code list.
func (a *App) layoutHover(gtx C, size image.Point) {
	n := &a.nav
	switch {
	case !n.hoverWait:
	case gtx.Now.Before(n.hoverDue):
		// A frame can come early, and no other one is due.
		gtx.Execute(op.InvalidateCmd{At: n.hoverDue})
	default:
		n.hoverWait = false
		a.describe()
	}
	text := n.hoverText
	if len(text) == 0 {
		return
	}
	if len(text) > maxHoverLines {
		text = append(text[:maxHoverLines:maxHoverLines], "…")
	}
	cols := 0
	for _, l := range text {
		cols = max(cols, min(utf8.RuneCountInString(l), maxHoverCols))
	}
	h, pad := a.cell.height, gtx.Dp(6)
	box := image.Pt(min(int(float32(cols)*a.cell.advance)+2*pad, size.X), len(text)*h+2*pad)
	row := rowAt(&a.file.list, n.hoverAt.Y, h) - a.file.list.Position.First
	y := (row+1)*h - a.file.list.Position.Offset
	if y+box.Y > size.Y && y-h-box.Y >= 0 {
		y -= h + box.Y
	}
	x := max(min(int(n.hoverAt.X), size.X-box.X), 0)
	defer op.Offset(image.Pt(x, y)).Push(gtx.Ops).Pop()
	defer clip.Rect{Max: box}.Push(gtx.Ops).Pop()
	fillRect(gtx, image.Rectangle{Max: box}, colButtonBorder)
	fillRect(gtx, image.Rectangle{Min: image.Pt(1, 1), Max: box.Sub(image.Pt(1, 1))}, colPanelHead)
	for i, l := range text {
		col := colFg
		if i == 0 {
			col = colAccent // where the definition is
		}
		if r := []rune(l); len(r) > maxHoverCols {
			l = string(r[:maxHoverCols-1]) + "…"
		}
		stack := op.Offset(image.Pt(pad, pad+i*h)).Push(gtx.Ops)
		a.drawText(gtx, 0, l, col)
		stack.Pop()
	}
}

// layoutFileColumn draws the file panel, with the results panel below it
// while that is open.
func (a *App) layoutFileColumn(gtx C) D {
	if !a.nav.open {
		return a.layoutFile(gtx)
	}
	return a.nav.split.Layout(gtx, a.layoutFile, a.layoutNav, rowHandle)
}

// layoutNav draws the results panel: a row for each result with where it
// is, what it defines, and its line.
func (a *App) layoutNav(gtx C) D {
	n := &a.nav
	if n.close.Clicked(gtx) {
		a.resetResults()
		gtx.Execute(op.InvalidateCmd{})
	}
	clicked := -1
	locCols := 0
	where := func(r nav.Result) string { return fmt.Sprintf("%s:%d", r.Path, r.Line+1) }
	kinds := false // a search for text has no column of kinds
	for _, r := range n.rows {
		locCols = max(locCols, min(utf8.RuneCountInString(where(r)), maxLocCols))
		kinds = kinds || r.Def != nil
	}
	d := panel(gtx, a.focus == panelNav,
		func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Flexed(1, a.label(n.title, colFg).Layout),
				layout.Rigid(func(gtx C) D {
					return layout.Inset{Left: 12, Right: 12}.Layout(gtx, a.label(n.status, colDim).Layout)
				}),
				layout.Rigid(func(gtx C) D { return a.button(gtx, &n.close, "Close", false) }),
			)
		},
		func(gtx C) D {
			return material.List(a.th, &n.list).Layout(gtx, len(n.rows), func(gtx C, i int) D {
				r, click := n.rows[i], &n.clicks[i]
				if click.Clicked(gtx) {
					clicked = i
				}
				size := image.Pt(gtx.Constraints.Max.X, a.cell.height)
				gtx.Constraints = layout.Exact(size)
				return click.Layout(gtx, func(gtx C) D {
					defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
					pointer.CursorPointer.Add(gtx.Ops)
					switch {
					case i == n.cursor:
						fillRect(gtx, image.Rectangle{Max: size}, colCursor)
					case click.Hovered():
						fillRect(gtx, image.Rectangle{Max: size}, colHover)
					}
					// A long path keeps its end, which tells files apart.
					loc := []rune(where(r))
					if len(loc) > maxLocCols {
						loc = append([]rune("…"), loc[len(loc)-maxLocCols+1:]...)
					}
					x := float32(gtx.Dp(8))
					a.drawText(gtx, x, string(loc), colAccent)
					x += float32(locCols+2) * a.cell.advance
					if kinds {
						a.drawText(gtx, x, r.Def.Kind, colModified)
						x += 11 * a.cell.advance // the longest kind is "interface"
					}
					a.drawText(gtx, x, strings.TrimSpace(r.Text[:min(len(r.Text), maxLineBytes)]), colFg)
					return D{Size: size}
				})
			})
		},
	)
	if clicked >= 0 {
		n.cursor = clicked
		a.goTo(n.rows[clicked], n.old)
		a.focus = panelNav
		gtx.Execute(op.InvalidateCmd{})
	}
	return d
}

// resetResults closes the results panel.
func (a *App) resetResults() {
	a.nav.open = false
	if a.focus == panelNav {
		a.focus = panelFile
	}
}

func (a *App) navKey(name key.Name) {
	n := &a.nav
	if len(n.rows) == 0 {
		return
	}
	switch name {
	case key.NameReturn, key.NameEnter:
		a.goTo(n.rows[n.cursor], n.old)
		a.focus = panelNav
	default:
		if delta, ok := motion(name, max(n.list.Position.Count-2, 1)); ok {
			n.cursor = min(max(n.cursor+delta, 0), len(n.rows)-1)
			scrollIntoView(&n.list, n.cursor)
		}
	}
}
