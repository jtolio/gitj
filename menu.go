package main

import (
	"fmt"
	"image"
	"io"
	"math"
	"path"
	"strings"

	"gioui.org/f32"
	"gioui.org/io/clipboard"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/widget"

	"github.com/jtolio/gitj/internal/lsp"
	"github.com/jtolio/gitj/internal/nav"
)

// menuItem is one entry of the context menu. An item without an action
// is shown dimmed.
type menuItem struct {
	label string
	do    func(gtx C)
}

// contextMenu is the menu that a right-click opens.
type contextMenu struct {
	open   bool
	pos    image.Point // window position of its top left corner
	items  []menuItem
	clicks []widget.Clickable
	scrim  widget.Clickable // the rest of the window, which closes the menu
}

// trackPointer records where in the window the pointer was last pressed.
// Panels learn of presses in their own coordinates, and the menu needs
// the window position to open at.
func (a *App) trackPointer(gtx C) {
	event.Op(gtx.Ops, a)
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: a, Kinds: pointer.Press})
		if !ok {
			break
		}
		if e, ok := ev.(pointer.Event); ok {
			a.pressed = e.Position
			a.history.idLeave, a.find.leave = true, true
		}
	}
}

// openMenu shows a context menu at the last pressed position.
func (a *App) openMenu(items ...menuItem) {
	a.menu = contextMenu{open: true, pos: a.pressed.Round(), items: items, clicks: make([]widget.Clickable, len(items))}
}

func (a *App) copyText(gtx C, text string) {
	gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(text))})
}

// secondaryPress reports the position of a right-click in the area that
// tag was registered for.
func secondaryPress(gtx C, tag event.Tag) (pos f32.Point, ok bool) {
	for {
		ev, more := gtx.Event(pointer.Filter{Target: tag, Kinds: pointer.Press})
		if !more {
			return pos, ok
		}
		if e, isPointer := ev.(pointer.Event); isPointer && e.Buttons == pointer.ButtonSecondary {
			pos, ok = e.Position, true
		}
	}
}

// rowAt returns the index of the list row at vertical position y, for a
// list whose rows all have the given height.
func rowAt(l *widget.List, y float32, rowHeight int) int {
	if rowHeight <= 0 {
		return -1
	}
	return l.Position.First + int(math.Floor(float64(y+float32(l.Position.Offset))/float64(rowHeight)))
}

func (a *App) commitMenu(i int) {
	c := a.history.hist.Commits[i]
	items := []menuItem{
		{"Copy hash", func(gtx C) { a.copyText(gtx, c.Hash.String()) }},
		{"Copy subject", func(gtx C) { a.copyText(gtx, c.Subject) }},
	}
	// The commit may be in another row when the item is chosen, because
	// the history grows while the menu is open.
	pick := func() {
		if i, ok := a.history.rowOf[c.Hash]; ok {
			a.pickCommit(i, false)
		}
	}
	a.openMenu(append(items, a.compareItems(a.history.selected[i], pick)...)...)
}

// versionMenu opens the menu of the row of a version of the merge request.
func (a *App) versionMenu(v int) {
	a.openMenu(a.compareItems(v == a.history.version, func() { a.selectVersion(v) })...)
}

// compareItems returns the menu items of a row of the history that start
// a comparison, or act on the one under way. A row that is not selected
// is selected first, with pick.
func (a *App) compareItems(selected bool, pick func()) []menuItem {
	if a.history.pinned != nil {
		return []menuItem{
			{"Swap", func(C) { a.swapCompare() }},
			{"End compare", func(C) { a.endCompare() }},
		}
	}
	return []menuItem{{"Compare with…", func(C) {
		if !selected {
			pick()
		}
		a.compareWith()
	}}}
}

func (a *App) treeMenu(n *node) {
	if n.path == infoPath {
		return
	}
	a.openMenu(menuItem{"Copy path", func(gtx C) { a.copyText(gtx, strings.TrimSuffix(n.path, "/")) }})
}

// fileMenu opens the menu for a right-click at pos in the code list.
func (a *App) fileMenu(pos f32.Point) {
	f := &a.file
	copy := menuItem{label: "Copy"}
	if !f.sel.empty() {
		copy.do = a.copySelection
	}
	_, at := f.locate(pos, a.cell, -2)
	side, _ := f.locate(pos, a.cell, -2)
	if target, title, ok := a.commentTarget(at.vi, side); ok {
		defer func() {
			a.menu.items = append([]menuItem{{title, func(C) { a.commentOn(target, title) }}}, a.menu.items...)
			a.menu.clicks = make([]widget.Clickable, len(a.menu.items))
		}()
	}
	// A moved line leads to its other end: side by side the file there
	// can be shown beside the line, and in any view it can be opened. The
	// line is the one on the side under the pointer, or else the one on
	// the other side of the row.
	if v := f.vrowAt(at.vi); v.fold == 0 && v.text == nil {
		for _, s := range [2]int{max(side, 0), 1 - max(side, 0)} {
			row := v.row(s)
			mv := f.movedLine(row, s)
			if mv == nil {
				continue
			}
			c := a.rev.changes[mv.File]
			name := path.Base([2]string{c.Path, c.OldPath}[s])
			items := []menuItem{{fmt.Sprintf("Go to %s line %d", name, mv.Line+1), func(C) { a.jump(*f.chips[s][row], s) }}}
			if f.split {
				items = append([]menuItem{{"Show " + name + " beside this line", func(C) { a.showBeside(row, 1-s) }}}, items...)
			}
			defer func() {
				a.menu.items = append(items, a.menu.items...)
				a.menu.clicks = make([]widget.Clickable, len(a.menu.items))
			}()
			break
		}
	}
	a.openMenu(
		copy,
		menuItem{"Select all", func(C) {
			if len(f.vrows) == 0 {
				return
			}
			side, _ := f.locate(pos, a.cell, -2)
			f.sel = selection{side: side, placed: true, head: textPos{len(f.vrows) - 1, math.MaxInt32}}
			setPrimary(f.selectedText())
		}},
	)
	if !f.info {
		a.menu.items = append(a.menu.items, menuItem{"Copy path", func(gtx C) { a.copyText(gtx, f.path) }})
		// Any file can be searched for a word. The entries about
		// definitions need a parser for the language of the file.
		sym, ok := a.symbolUnder(pos)
		if ok {
			a.menu.items = append(a.menu.items, menuItem{"Find text " + sym.word, func(C) { a.findText(sym) }})
		}
		if ok && nav.Supported(sym.path) {
			a.menu.items = append(a.menu.items, menuItem{"Find definitions named " + sym.word, func(C) { a.findDefinitions(sym) }})
		}
		if nav.Supported(f.path) {
			a.menu.items = append(a.menu.items, menuItem{"List definitions in this file", func(C) { a.showOutline() }})
		}
		// A language server knows which definition a name means. It
		// is offered once it is ready, for what it says it can answer.
		if p, precise := a.precise(sym); ok && precise {
			if p.can(lsp.Definitions) {
				a.menu.items = append(a.menu.items, menuItem{fmt.Sprintf("Go to definition of %s (%s)", sym.word, p.name()), func(C) { a.goToDefinition(p) }})
			}
			if p.can(lsp.References) {
				a.menu.items = append(a.menu.items, menuItem{fmt.Sprintf("Find references to %s (%s)", sym.word, p.name()), func(C) { a.findReferences(p) }})
			}
		}
		if len(a.nav.back) > 0 {
			a.menu.items = append(a.menu.items, menuItem{"Back", func(C) { a.goBack(false) }})
		}
		if len(a.nav.forward) > 0 {
			a.menu.items = append(a.menu.items, menuItem{"Forward", func(C) { a.goBack(true) }})
		}
		a.menu.clicks = make([]widget.Clickable, len(a.menu.items))
	}
}

// layoutMenu draws the open context menu over the window. Choosing an
// item or clicking elsewhere closes it.
func (a *App) layoutMenu(gtx C) {
	m := &a.menu
	closed := m.scrim.Clicked(gtx)
	for i := range m.items {
		if m.clicks[i].Clicked(gtx) && m.items[i].do != nil {
			m.items[i].do(gtx)
			closed = true
		}
	}
	if closed {
		m.open = false
		gtx.Execute(op.InvalidateCmd{})
		return
	}
	window := gtx.Constraints.Max
	m.scrim.Layout(gtx, func(gtx C) D { return D{Size: window} })

	// Every item is as wide as the widest label, so that their
	// backgrounds line up.
	width := gtx.Dp(150)
	for _, item := range m.items {
		measure := op.Record(gtx.Ops)
		width = max(width, a.label(item.label, colFg).Layout(unbounded(gtx)).Size.X+gtx.Dp(24))
		measure.Stop()
	}
	rec := op.Record(gtx.Ops)
	d := layout.Background{}.Layout(unbounded(gtx), fill(colHover), func(gtx C) D {
		return layout.UniformInset(1).Layout(gtx, func(gtx C) D {
			rows := make([]layout.FlexChild, len(m.items))
			for i, item := range m.items {
				rows[i] = layout.Rigid(func(gtx C) D {
					gtx.Constraints.Min.X = width
					return m.clicks[i].Layout(gtx, func(gtx C) D {
						bg, fg := colPanelHead, colFg
						switch {
						case item.do == nil:
							fg = colGutter
						case m.clicks[i].Hovered():
							bg = colSelected
						}
						return layout.Background{}.Layout(gtx, fill(bg), func(gtx C) D {
							return layout.Inset{Left: 12, Right: 12, Top: 4, Bottom: 4}.Layout(gtx, a.label(item.label, fg).Layout)
						})
					})
				})
			}
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
		})
	})
	call := rec.Stop()
	// Keep the menu inside the window.
	pos := image.Pt(min(m.pos.X, window.X-d.Size.X), min(m.pos.Y, window.Y-d.Size.Y))
	defer op.Offset(pos).Push(gtx.Ops).Pop()
	defer clip.Rect{Max: d.Size}.Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
}
