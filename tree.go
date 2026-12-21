package main

import (
	"fmt"
	"image"
	"image/color"
	"sort"
	"strings"

	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/jtolio/gitj/internal/forge"
)

type node struct {
	name, path string
	dir        bool
	depth      int
	parent     *node
	children   []*node
	status     byte // A, D, R or M for a changed file, otherwise 0
	// tally counts the comments on a file in the shown diff, on the
	// merge request for its entry, or below a directory.
	tally   tally
	changed bool // a changed file, or a directory that contains one
	found   bool // a file that the find box found, or a directory that contains one
	open    bool
	click   widget.Clickable
}

type treePanel struct {
	roots []*node
	// visible is the flattened tree as the list shows it.
	visible     []*node
	changedOnly bool
	changes     int
	changed     []string // paths of the changed files, in the order of the tree
	// found holds the files that the find box found in the tree, which
	// are shown also among the changed files only. foundPaths lists them
	// in the order of the tree.
	found      map[string]bool
	foundPaths []string
	// userOpen records directories that the user opened or closed, by
	// path. Other directories are open when they contain a change or a
	// file that was found.
	userOpen map[string]bool

	toggle    [2]widget.Clickable
	showAll   widget.Clickable // the link that shows all files when none changed
	list      widget.List
	rowHeight int // height of a list row in pixels, as last laid out
	cursor    int // index into visible that the keyboard moves from
}

// build creates the tree for a review: every file at the reviewed commit,
// plus the files that the changes deleted.
func (t *treePanel) build(rev *review, mr *forge.Review) {
	// count adds a thread to the tally of the node with a path.
	tallies := map[string]*tally{}
	count := func(path string, th *forge.Thread) {
		t := tallies[path]
		if t == nil {
			t = &tally{}
			tallies[path] = t
		}
		t.add(th)
	}
	for i, threads := range rev.placed {
		for _, p := range threads {
			count(rev.changes[i].Path, p.thread)
		}
	}
	dirs := map[string]*node{}
	root := &node{dir: true, depth: -1}
	var dirFor func(path string) *node
	dirFor = func(path string) *node {
		if path == "" {
			return root
		}
		if d, ok := dirs[path]; ok {
			return d
		}
		parent := dirFor(dirOf(path))
		d := &node{name: path[len(parent.path):], path: path + "/", dir: true, depth: parent.depth + 1, parent: parent}
		d.name = strings.Trim(d.name, "/")
		parent.children = append(parent.children, d)
		dirs[path] = d
		return d
	}
	add := func(path string, status byte) {
		parent := dirFor(dirOf(path))
		n := &node{name: path[strings.LastIndexByte(path, '/')+1:], path: path, depth: parent.depth + 1, parent: parent,
			status: status}
		if t := tallies[path]; t != nil {
			// The count also shows on the directories above the file.
			for p := n; p != nil; p = p.parent {
				p.tally.open += t.open
				p.tally.drafts += t.drafts
				p.tally.resolved += t.resolved
				p.tally.other += t.other
			}
		}
		parent.children = append(parent.children, n)
		if status != 0 {
			for p := n; p != nil; p = p.parent {
				p.changed = true
			}
		}
	}
	info := "Commit message"
	if name := rev.title(mr); name != "" {
		info = name
	} else if n := len(rev.commits); n > 1 {
		info = fmt.Sprintf("%d commit messages", n)
	} else if n == 0 {
		info = "No commit selected"
	}

	infoNode := &node{name: info, path: infoPath, parent: root}
	if rev.scope == scopeReview {
		// The entry of the merge request shows the comments that are on
		// no line of the shown diff.
		for _, th := range mr.Threads {
			if th.Anchor == nil || rev.placed != nil && !rev.isPlaced(th) {
				count(infoPath, th)
			}
		}
		if t := tallies[infoPath]; t != nil {
			infoNode.tally = *t
		}
	}
	root.children = append(root.children, infoNode)
	for path := range rev.files {
		var status byte
		if i, ok := rev.changeIdx[path]; ok {
			status = rev.changes[i].Status()
		}
		add(path, status)
	}
	for _, c := range rev.changes {
		if c.Status() == 'D' {
			add(c.Path, 'D')
		}
	}
	for _, d := range dirs {
		sortNodes(d.children)
	}
	sortNodes(root.children)
	for _, n := range root.children {
		n.parent = nil
	}
	t.roots, t.changes = root.children, len(rev.changes)
	t.mark()
	t.flatten()
}

// mark flags the files that were found, opens the directories that hold
// one or a change, and lists the changed and the found files in the order
// of the tree, for moving through them with the keys.
func (t *treePanel) mark() {
	t.changed, t.foundPaths = t.changed[:0], t.foundPaths[:0]
	var walk func(nodes []*node) (found bool)
	walk = func(nodes []*node) (found bool) {
		for _, n := range nodes {
			n.found = t.found[n.path]
			switch {
			case n.dir:
				n.found = walk(n.children)
				n.open = n.changed || n.found
				if open, ok := t.userOpen[n.path]; ok {
					n.open = open
				}
			case n.found:
				t.foundPaths = append(t.foundPaths, n.path)
			}
			if !n.dir && n.status != 0 {
				t.changed = append(t.changed, n.path)
			}
			found = found || n.found
		}
		return found
	}
	walk(t.roots)
}

func dirOf(path string) string {
	return path[:max(strings.LastIndexByte(path, '/'), 0)]
}

// sortNodes orders directories before files. Directories go by name, and
// files so that definitions come before implementations and tests last.
func sortNodes(nodes []*node) {
	sort.Slice(nodes, func(i, j int) bool {
		if a, b := nodes[i].path == infoPath, nodes[j].path == infoPath; a != b {
			return a // the commit details come first
		}
		if nodes[i].dir != nodes[j].dir {
			return nodes[i].dir
		}
		if nodes[i].dir {
			return nodes[i].name < nodes[j].name
		}
		return fileBefore(nodes[i].name, nodes[j].name)
	})
}

func (t *treePanel) flatten() {
	t.visible = t.visible[:0]
	var walk func(nodes []*node)
	walk = func(nodes []*node) {
		for _, n := range nodes {
			if t.changedOnly && !n.changed && !n.found && n.path != infoPath {
				continue
			}
			t.visible = append(t.visible, n)
			if n.dir && n.open {
				walk(n.children)
			}
		}
	}
	walk(t.roots)
	t.cursor = min(t.cursor, max(len(t.visible)-1, 0))
}

func (t *treePanel) setChangedOnly(on bool) {
	t.changedOnly = on
	t.flatten()
}

func (t *treePanel) setOpen(n *node, open bool) {
	n.open = open
	t.userOpen[n.path] = open
	t.flatten()
}

// reveal opens the directories above path and moves the cursor to it.
func (t *treePanel) reveal(path string) {
	if path == "" {
		return
	}
	nodes := t.roots
	for {
		var next *node
		for _, n := range nodes {
			if n.path == path {
				t.flatten()
				for i, v := range t.visible {
					if v == n {
						t.cursor = i
						scrollIntoView(&t.list, i)
					}
				}
				return
			}
			if n.dir && strings.HasPrefix(path, n.path) {
				next = n
			}
		}
		if next == nil {
			return
		}
		next.open = true
		nodes = next.children
	}
}

// activate opens a file, or opens or closes a directory.
func (a *App) activate(n *node) {
	if n.dir {
		a.tree.setOpen(n, !n.open)
		return
	}
	a.openFile(n.path)
}

func (a *App) treeKey(name key.Name) {
	t := &a.tree
	if len(t.visible) == 0 {
		return
	}
	n := t.visible[t.cursor]
	move := func(i int) {
		t.cursor = min(max(i, 0), len(t.visible)-1)
		scrollIntoView(&t.list, t.cursor)
		if n := t.visible[t.cursor]; !n.dir {
			a.openFile(n.path)
		}
	}
	switch name {
	case key.NameReturn, key.NameEnter:
		a.activate(n)
	case key.NameRightArrow, "L":
		if n.dir && !n.open {
			t.setOpen(n, true)
		}
	case key.NameLeftArrow, "H":
		if n.dir && n.open {
			t.setOpen(n, false)
		} else if n.parent != nil {
			for i, v := range t.visible {
				if v == n.parent {
					move(i)
				}
			}
		}
	default:
		if delta, ok := motion(name, max(t.list.Position.Count-2, 1)); ok {
			move(t.cursor + delta)
		}
	}
}

var statusColors = map[byte]uint32{'M': 0xe2c08d, 'R': 0xe2c08d, 'A': 0x73c991, 'D': 0xf14c4c}

func (a *App) layoutTree(gtx C) D {
	t := &a.tree
	// A click is noted while the visible rows are laid out and applied
	// afterwards, because it changes the rows.
	clicked := -1
	d := panel(gtx, a.focus == panelTree,
		func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Flexed(1, a.label(fmt.Sprintf("Files, %d changed", t.changes), colDim).Layout),
				layout.Rigid(func(gtx C) D {
					return a.toggle(gtx, &t.toggle, &t.changedOnly, t.setChangedOnly)
				}),
			)
		},
		func(gtx C) D {
			defer clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops).Pop()
			event.Op(gtx.Ops, t)
			if pos, ok := secondaryPress(gtx, t); ok {
				if i := rowAt(&t.list, pos.Y, t.rowHeight); i >= 0 && i < len(t.visible) {
					a.focus = panelTree
					a.treeMenu(t.visible[i])
				}
			}
			// With only changed files shown and none changed, a last row
			// says so and offers all files.
			count := len(t.visible)
			if t.changedOnly && t.changes == 0 {
				count++
			}
			if t.showAll.Clicked(gtx) {
				t.setChangedOnly(false)
			}
			return material.List(a.th, &t.list).Layout(gtx, count, func(gtx C, i int) D {
				if i == len(t.visible) {
					return layout.Inset{Left: 20, Top: 6}.Layout(gtx, func(gtx C) D {
						return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
							layout.Rigid(a.label("No changed files.", colDim).Layout),
							layout.Rigid(func(gtx C) D {
								return t.showAll.Layout(gtx, func(gtx C) D {
									pointer.CursorPointer.Add(gtx.Ops)
									return a.label("Show all files", colAccent).Layout(gtx)
								})
							}),
						)
					})
				}
				if t.visible[i].click.Clicked(gtx) {
					clicked = i
				}
				d := a.treeRow(gtx, i, t.visible[i])
				t.rowHeight = d.Size.Y
				return d
			})
		},
	)
	if clicked >= 0 {
		a.focus = panelTree
		t.cursor = clicked
		a.activate(t.visible[clicked])
		gtx.Execute(op.InvalidateCmd{})
	}
	return d
}

func (a *App) treeRow(gtx C, i int, n *node) D {
	col := colDim
	switch {
	case n.path == infoPath:
		col = colAccent
	case n.status != 0:
		col = rgb(statusColors[n.status])
	case n.changed:
		col = colModified
	case n.dir, n.found:
		col = colFg
	}
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	return material.Clickable(gtx, &n.click, func(gtx C) D {
		return layout.Background{}.Layout(gtx,
			func(gtx C) D {
				size := gtx.Constraints.Min
				switch {
				case !n.dir && n.path == a.file.path:
					fillRect(gtx, image.Rectangle{Max: size}, colSelected)
				case i == a.tree.cursor && a.focus == panelTree:
					fillRect(gtx, image.Rectangle{Max: size}, colCursor)
				}
				return D{Size: size}
			},
			func(gtx C) D {
				return layout.Inset{Left: unit.Dp(6 + 14*n.depth), Right: 14, Top: 2, Bottom: 2}.Layout(gtx, func(gtx C) D {
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
						layout.Rigid(func(gtx C) D { return arrow(gtx, n.dir, n.open) }),
						layout.Flexed(1, bold(a.label(n.name, col), n.found).Layout),
						layout.Rigid(func(gtx C) D { return a.tallyCounters(gtx, n.tally) }),
						layout.Rigid(a.code(string(rune(max(n.status, ' '))), col).Layout),
					)
				})
			},
		)
	})
}

// arrow draws a marker that points down when open and right when closed.
// Without show it only takes up the same space.
func arrow(gtx C, show, open bool) D {
	size := image.Pt(gtx.Dp(14), gtx.Dp(14))
	if show {
		pt := func(x, y float32) f32.Point {
			if !open {
				x, y = y, x
			}
			return f32.Pt(x*gtx.Metric.PxPerDp, y*gtx.Metric.PxPerDp)
		}
		var p clip.Path
		p.Begin(gtx.Ops)
		p.MoveTo(pt(2.5, 5))
		p.LineTo(pt(10.5, 5))
		p.LineTo(pt(6.5, 10))
		p.Close()
		paint.FillShape(gtx.Ops, colDim, clip.Outline{Path: p.End()}.Op())
	}
	return D{Size: size}
}

// tally counts the comment threads at a place by what they still ask
// for.
type tally struct {
	open     int // threads that wait to be resolved
	drafts   int // comments of the user that are not published
	resolved int // threads that are resolved
	other    int // published comments that cannot be resolved
}

// add counts one thread. Its drafts count on their own, and the thread
// itself counts once it has a published comment.
func (t *tally) add(th *forge.Thread) {
	published := false
	for _, n := range th.Notes {
		if n.Draft {
			t.drafts++
		} else if !n.System {
			published = true
		}
	}
	switch {
	case !published:
	case th.Resolved:
		t.resolved++
	case th.Resolvable:
		t.open++
	default:
		t.other++
	}
}

// tallyCounters draws the counters of a tree row: open threads, drafts,
// resolved threads and other comments, each with its own mark and color.
// A counter of zero is left out.
func (a *App) tallyCounters(gtx C, t tally) D {
	var children []layout.FlexChild
	counter := func(mark string, n int, col color.NRGBA) {
		if n > 0 {
			children = append(children, layout.Rigid(func(gtx C) D {
				return layout.Inset{Right: 6}.Layout(gtx, a.code(fmt.Sprintf("%s%d", mark, n), col).Layout)
			}))
		}
	}
	counter("●", t.open, colForge)
	counter("○", t.drafts, colDraft)
	counter("✓", t.resolved, colGutter)
	counter("•", t.other, colGutter)
	if len(children) == 0 {
		return D{}
	}
	// The space keeps the counters apart from a name that is cut short.
	return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D { return layout.Flex{}.Layout(gtx, children...) })
}
