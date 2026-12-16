package main

import (
	"fmt"
	"image"
	"image/color"
	"io"
	"strings"

	"gioui.org/f32"
	"gioui.org/io/clipboard"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"gioui.org/x/component"

	"gitj/internal/graph"
	"gitj/internal/repo"
)

const (
	laneSpacing unit.Dp = 14
	maxLanes            = 16 // lanes beyond this are clipped
	authorWidth unit.Dp = 150
	dateWidth   unit.Dp = 90
)

type historyPanel struct {
	hist  *repo.History
	nodes []graph.Node
	rows  []graph.Row
	// lanes is the number of lanes that the graph occupies in each row.
	// The text of a row starts right after its own part of the graph.
	lanes []int

	list   widget.List
	clicks []widget.Clickable
	more   widget.Clickable
	copyID widget.Clickable // the commit ID in the header, which copies itself

	// sel is the selected commit rows from newest to oldest, connected by
	// parent links. selected flags the same rows.
	sel      []int
	selected []bool
	anchor   int // row that a range selection extends from, or -1
	cursor   int // row that the keyboard moves from
}

// loadHistory reads the commit list and lays out its graph. The selection
// is kept for commits that are still listed.
func (a *App) loadHistory() error {
	hist, err := a.repo.Log(a.limit, a.all, a.revision)
	if err != nil {
		return err
	}
	h := &a.history
	old := h.hist
	rowOf := make(map[repo.Hash]int, len(hist.Commits))
	for i, c := range hist.Commits {
		rowOf[c.Hash] = i
	}
	remap := func(row int) int {
		if old == nil || row < 0 {
			return -1
		}
		if i, ok := rowOf[old.Commits[row].Hash]; ok {
			return i
		}
		return -1
	}
	var sel []int
	for _, row := range h.sel {
		if i := remap(row); i >= 0 {
			sel = append(sel, i)
		}
	}
	anchor, cursor := remap(h.anchor), max(remap(h.cursor), 0)

	h.hist = hist
	h.nodes = make([]graph.Node, len(hist.Commits))
	for i, c := range hist.Commits {
		h.nodes[i].Parents = c.Parents
	}
	h.rows = graph.Layout(h.nodes, hist.Mainline, true)
	h.lanes = make([]int, len(h.rows))
	for i, r := range h.rows {
		n := r.Lane
		for _, edges := range [][]graph.Edge{r.Up, r.Pass, r.Down} {
			for _, e := range edges {
				n = max(n, e.Lane)
			}
		}
		h.lanes[i] = min(n+1, maxLanes)
	}
	h.clicks = make([]widget.Clickable, len(hist.Commits))
	h.cursor = cursor
	h.setSelection(sel, anchor)
	return nil
}

func (h *historyPanel) setSelection(sel []int, anchor int) {
	h.sel, h.anchor = sel, anchor
	h.selected = make([]bool, len(h.rows))
	for _, i := range sel {
		h.selected[i] = true
	}
}

// selectionID names what the file panel shows: the hash of the one
// selected commit, the range that a longer selection is diffed over, or
// the hash of the history tip when nothing is selected. full is the same
// with unabbreviated hashes, for the clipboard.
func (h *historyPanel) selectionID() (shown, full string) {
	switch len(h.sel) {
	case 0:
		return h.hist.Tip.String(), h.hist.Tip.String()
	case 1:
		id := h.hist.Commits[h.sel[0]].Hash.String()
		return id, id
	}
	from := h.hist.Commits[h.sel[len(h.sel)-1]].FirstParent.String()
	to := h.hist.Commits[h.sel[0]].Hash.String()
	return from[:12] + ".." + to[:12], from + ".." + to
}

// selectCommits replaces the selection and reviews it.
func (a *App) selectCommits(sel []int, anchor int) {
	a.history.setSelection(sel, anchor)
	a.startReview()
}

// pickCommit handles a click or a cursor move onto row i. With extend it
// selects the commits between the anchor and i when a chain of parent
// links connects them. With toggle, picking the only selected commit
// clears the selection.
func (a *App) pickCommit(i int, extend, toggle bool) {
	h := &a.history
	h.cursor = i
	if extend && h.anchor >= 0 {
		if path := graph.Path(h.nodes, min(h.anchor, i), max(h.anchor, i)); path != nil {
			a.selectCommits(path, h.anchor)
			return
		}
	}
	if toggle && len(h.sel) == 1 && h.sel[0] == i {
		a.selectCommits(nil, -1)
		return
	}
	a.selectCommits([]int{i}, i)
}

func (a *App) historyKey(name key.Name, shift bool) {
	h := &a.history
	delta, ok := motion(name, max(h.list.Position.Count-2, 1))
	if !ok || len(h.rows) == 0 {
		return
	}
	i := min(max(h.cursor+delta, 0), len(h.rows)-1)
	a.pickCommit(i, shift, false)
	scrollIntoView(&h.list, i)
}

func (a *App) loadMore() {
	a.limit *= 2
	if err := a.loadHistory(); err != nil {
		a.err = err
	}
}

func (a *App) layoutHistory(gtx C) D {
	h := &a.history
	for i := range h.clicks {
		for {
			click, ok := h.clicks[i].Update(gtx)
			if !ok {
				break
			}
			a.focus = panelHistory
			a.pickCommit(i, click.Modifiers.Contain(key.ModShift), true)
		}
	}
	if h.more.Clicked(gtx) {
		a.loadMore()
	}
	count := len(h.rows)
	if h.hist.Truncated {
		count++
	}
	return panel(gtx, a.focus == panelHistory,
		func(gtx C) D {
			title := fmt.Sprintf("%d commits", len(h.rows))
			if n := len(h.sel); n > 0 {
				title = fmt.Sprintf("%d of %d commits selected", n, len(h.rows))
			}
			if a.err != nil {
				return a.label(a.err.Error(), colDeleted).Layout(gtx)
			}
			id, full := h.selectionID()
			if h.copyID.Clicked(gtx) {
				gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(full))})
			}
			description := func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(a.label(title, colDim).Layout),
					layout.Rigid(func(gtx C) D {
						return layout.Inset{Left: 16}.Layout(gtx, func(gtx C) D {
							return h.copyID.Layout(gtx, a.code(id, colFg).Layout)
						})
					}),
				)
			}
			return a.historyColumns(gtx, 0, description,
				a.label("Author", colDim).Layout, a.label("Date", colDim).Layout)
		},
		func(gtx C) D {
			return material.List(a.th, &h.list).Layout(gtx, count, func(gtx C, i int) D {
				if i == len(h.rows) {
					return material.Clickable(gtx, &h.more, func(gtx C) D {
						l := a.label(fmt.Sprintf("Load %d more commits", a.limit), colAccent)
						return layout.Inset{Left: laneSpacing + 18, Top: 4, Bottom: 4}.Layout(gtx, l.Layout)
					})
				}
				return a.commitRow(gtx, i)
			})
		},
	)
}

// historyColumns lays out one history row: a left inset for the graph,
// the description, then the fixed author and date columns.
func (a *App) historyColumns(gtx C, left unit.Dp, description, author, date layout.Widget) D {
	return layout.Inset{Left: left, Top: 2, Bottom: 2}.Layout(gtx, func(gtx C) D {
		gtx.Constraints.Min.X = gtx.Constraints.Max.X
		return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
			layout.Flexed(1, description),
			layout.Rigid(func(gtx C) D {
				return fixedWidth(gtx, authorWidth, func(gtx C) D { return layout.Inset{Right: 10}.Layout(gtx, author) })
			}),
			layout.Rigid(func(gtx C) D { return fixedWidth(gtx, dateWidth, date) }),
		)
	})
}

func (a *App) commitRow(gtx C, i int) D {
	h := &a.history
	graphWidth := laneSpacing*unit.Dp(h.lanes[i]) + 10
	c := h.hist.Commits[i]
	return material.Clickable(gtx, &h.clicks[i], func(gtx C) D {
		return layout.Background{}.Layout(gtx,
			func(gtx C) D {
				size := gtx.Constraints.Min
				switch {
				case h.selected[i]:
					fillRect(gtx, image.Rectangle{Max: size}, colSelected)
				case i == h.cursor && a.focus == panelHistory:
					fillRect(gtx, image.Rectangle{Max: size}, colCursor)
				}
				defer clip.Rect{Max: image.Pt(gtx.Dp(graphWidth), size.Y)}.Push(gtx.Ops).Pop()
				drawGraph(gtx, h.rows[i], size.Y)
				return D{Size: size}
			},
			func(gtx C) D {
				description := func(gtx C) D {
					children := make([]layout.FlexChild, 0, len(c.Refs)+1)
					for _, r := range c.Refs {
						children = append(children, layout.Rigid(func(gtx C) D { return a.refChip(gtx, r) }))
					}
					children = append(children, layout.Flexed(1, a.label(c.Subject, colFg).Layout))
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
				}
				return a.historyColumns(gtx, graphWidth, description,
					a.label(c.Author, colFg).Layout,
					a.label(c.When.Format("2006-01-02"), colDim).Layout)
			},
		)
	})
}

var refColors = map[repo.RefKind]color.NRGBA{
	repo.RefHead:   colAccent,
	repo.RefBranch: colAdded,
	repo.RefRemote: rgb(0xc586c0),
	repo.RefTag:    colModified,
}

// refChip draws a ref name on a rounded tinted background.
func (a *App) refChip(gtx C, r repo.Ref) D {
	col := refColors[r.Kind]
	return layout.Inset{Right: 6}.Layout(gtx, func(gtx C) D {
		return layout.Background{}.Layout(gtx,
			func(gtx C) D {
				rr := clip.UniformRRect(image.Rectangle{Max: gtx.Constraints.Min}, gtx.Dp(3))
				paint.FillShape(gtx.Ops, component.WithAlpha(col, 0x48), rr.Op(gtx.Ops))
				return D{Size: gtx.Constraints.Min}
			},
			func(gtx C) D {
				l := a.label(r.Name, col)
				l.TextSize = a.th.TextSize * 0.85
				return layout.Inset{Left: 5, Right: 5}.Layout(gtx, l.Layout)
			},
		)
	})
}

// drawGraph draws the part of the commit graph that lies in one history
// row of the given height: the lines crossing it, the lines that end or
// start at its commit, and the commit dot.
func drawGraph(gtx C, r graph.Row, height int) {
	laneX := func(lane int) float32 {
		return float32(gtx.Dp(laneSpacing*unit.Dp(lane) + 12))
	}
	dp := float32(gtx.Dp(1))
	top, mid, bottom := float32(0), float32(height)/2, float32(height)
	x := laneX(r.Lane)
	stroke := func(color int, mainline bool, draw func(p *clip.Path)) {
		var p clip.Path
		p.Begin(gtx.Ops)
		draw(&p)
		width := 1.5 * dp
		if mainline {
			width = 2.5 * dp
		}
		paint.FillShape(gtx.Ops, laneColors[color%len(laneColors)], clip.Stroke{Path: p.End(), Width: width}.Op())
	}
	for _, e := range r.Pass {
		xj := laneX(e.Lane)
		stroke(e.Color, e.Lane == 0, func(p *clip.Path) {
			p.MoveTo(f32.Pt(xj, top))
			p.LineTo(f32.Pt(xj, bottom))
		})
	}
	for _, e := range r.Up {
		xj := laneX(e.Lane)
		stroke(e.Color, e.Lane == 0 && r.Mainline, func(p *clip.Path) {
			p.MoveTo(f32.Pt(xj, top))
			if e.Lane == r.Lane {
				p.LineTo(f32.Pt(x, mid))
			} else {
				p.CubeTo(f32.Pt(xj, mid), f32.Pt((xj+x)/2, mid), f32.Pt(x, mid))
			}
		})
	}
	for _, e := range r.Down {
		xj := laneX(e.Lane)
		stroke(e.Color, e.Lane == 0 && r.Mainline, func(p *clip.Path) {
			p.MoveTo(f32.Pt(x, mid))
			if e.Lane == r.Lane {
				p.LineTo(f32.Pt(x, bottom))
			} else {
				p.CubeTo(f32.Pt((x+xj)/2, mid), f32.Pt(xj, mid), f32.Pt(xj, bottom))
			}
		})
	}
	if r.Stub {
		stroke(r.Color, false, func(p *clip.Path) {
			p.MoveTo(f32.Pt(x, mid))
			p.LineTo(f32.Pt(x, mid+(bottom-mid)*0.6))
		})
	}
	radius := gtx.Dp(4)
	center := image.Pt(int(x), height/2)
	dot := image.Rectangle{Min: center.Sub(image.Pt(radius, radius)), Max: center.Add(image.Pt(radius, radius))}
	paint.FillShape(gtx.Ops, laneColors[r.Color%len(laneColors)], clip.Ellipse(dot).Op(gtx.Ops))
}
