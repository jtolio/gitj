package main

import (
	"fmt"
	"image"
	"image/color"
	"io"
	"math"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"gioui.org/f32"
	"gioui.org/io/clipboard"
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
	"gioui.org/x/component"

	"github.com/jtolio/gitj/internal/forge"
	"github.com/jtolio/gitj/internal/graph"
	"github.com/jtolio/gitj/internal/repo"
)

// batch is the number of commits that the history grows by at a time
// while it loads.
const batch = 1000

const (
	laneSpacing unit.Dp = 14
	maxLanes            = 16 // lanes of the graph in view at a time
	authorWidth unit.Dp = 290
	dateWidth   unit.Dp = 150
)

type historyPanel struct {
	hist *repo.History
	// nodes, chain and owns have one entry per loaded commit. chain and
	// owner are the first-parent chains of the history, see graph.Chains.
	nodes        []graph.Node
	chain, owner []int
	owns         []bool // the commit is a merge that brought in a branch
	// inMR flags the commits of the current version of the merge request
	// under review. rowOf finds the row of a commit.
	inMR  []bool
	rowOf map[repo.Hash]int
	// The merge request has rows of its own above the commits: one for
	// its current version, then one for each earlier version, newest
	// first. version is the index of the selected version in the
	// versions of the merge request, or -1.
	version int
	// pinned is the selection that the current one is compared with, or
	// nil. pinnedRows flags its commits. swap and endCompare are the
	// buttons that the comparison has in the header.
	pinned           *commitRange
	pinnedRows       []bool
	swap, endCompare widget.Clickable
	rebaseToggle     [2]widget.Clickable
	versionList      widget.List
	versionHeight    int // height of a row of a version in pixels, as last laid out
	// versionsSplit divides the panel between the rows of the merge
	// request and the commits. Until its handle is dragged, the rows of
	// the merge request get the height of up to five of them.
	versionsSplit   component.Resize
	versionsDragged bool
	versionClicks   []widget.Clickable // one per version
	versionsHidden  bool               // the rows of earlier versions are hidden
	versionsArrow   widget.Clickable

	// collapsed hides the commits of merged branches, so that each merge
	// is a single row. override lists the merges whose branch the user
	// opened or closed against that setting.
	collapsed bool
	override  map[repo.Hash]bool

	// display lists the commits that are shown, as indices into
	// hist.Commits. rows and lanes are parallel to it, and pos is its
	// inverse, with -1 for a hidden commit.
	display []int
	pos     []int
	rows    []graph.Row
	// lanes is the number of lanes that the graph occupies in each row.
	// The text of a row starts right after its own part of the graph.
	lanes []int
	// The graph of a row shows maxLanes lanes. graphScroll is how far it
	// is scrolled sideways over the others, in pixels, and graphBar is
	// the scrollbar that scrolls it.
	graphScroll int
	graphBar    widget.Scrollbar

	list      widget.List
	rowHeight int          // height of a list row in pixels, as last laid out
	clicks    commitClicks // the rows
	arrows    commitClicks // the arrows of the merges that own a branch
	more      widget.Clickable
	// idText is the box in the header that shows the ID of the selection.
	// A revision typed into it is selected with Enter.
	idText    widget.Editor
	idPrimary primaryText // the selection in the commit ID, for the primary selection
	// idSelect asks the next frame to select the whole commit ID. The
	// ID can only be selected once its text is laid out.
	idSelect bool
	// idTag receives the clicks on the commit ID, and idPress is where
	// the pointer went down. idLeave says that the pointer went down
	// somewhere, which ends the typing unless it was on the ID.
	idTag   bool
	idPress f32.Point
	idLeave bool
	copyID  widget.Clickable // the button that copies the commit ID
	goID    widget.Clickable // the button that goes to a typed revision, in place of copyID
	copied  time.Time        // when the commit ID was last copied
	// refresh and submit are the buttons that act on the merge request.
	refresh, submit, approve widget.Clickable
	dismiss                  widget.Clickable // the error message, which a click removes
	toggle                   [2]widget.Clickable

	// sel is the selected commits from newest to oldest, connected by
	// parent links. selected flags the same commits.
	sel      []int
	selected []bool
	mr       *forge.Review // the merge request under review, or nil
	anchor   int           // commit that a range selection extends from, or -1
	cursor   int           // commit that the keyboard moves from
}

// commitClicks holds the pointer state of the rows that were laid out,
// by commit. A row keeps its state when the history grows, so the row
// under the pointer stays highlighted and a press that is down still
// becomes a click.
type commitClicks map[repo.Hash]*widget.Clickable

// of returns the state of the row of a commit.
func (m *commitClicks) of(hash repo.Hash) *widget.Clickable {
	if *m == nil {
		*m = commitClicks{}
	}
	c := (*m)[hash]
	if c == nil {
		c = new(widget.Clickable)
		(*m)[hash] = c
	}
	return c
}

// loadHistory reads the most recent commits and shows them, and starts
// loading the rest. It keeps the commits that are listed already.
func (a *App) loadHistory() error {
	// Besides the commits that the starting point leads to, the history
	// holds the heads of the versions of the merge request and the commits
	// that comments were written on.
	extra := append([]string(nil), a.tips...)
	if a.mr != nil {
		for _, v := range a.mr.Versions {
			extra = append(extra, v.Head)
		}
		extra = append(extra, threadCommits(a.mr)...)
	}
	// A reload only adds commits. Those shown before stay, also when no
	// branch leads to them any longer, as after an amend or a rebase.
	// The uncommitted changes are replaced by what they are now.
	if a.history.hist != nil {
		for _, c := range a.history.hist.Commits {
			if !c.Uncommitted {
				extra = append(extra, c.Hash.String())
			}
		}
	}
	walk, err := a.repo.Walk(a.all, a.revision, extra...)
	if err != nil {
		return err
	}
	hist, err := walk.Load(min(batch, a.limit))
	if err != nil {
		return err
	}
	l := &loader{walk: walk}
	a.loader = l
	a.showHistory(hist)
	a.loadRest()
	if a.revision != "" {
		return nil
	}
	// Reading the uncommitted changes can take seconds, so their rows
	// are added once they are read.
	a.snapshotting = true
	go func() {
		if err := walk.Snapshot(); err != nil {
			fmt.Fprintln(os.Stderr, "gitj: uncommitted changes are not shown:", err)
		}
		a.load(l, 0)
		a.apply <- func() {
			if a.loader != l {
				return
			}
			a.snapshotting = false
			// The review starts with the top row, unless the user has
			// selected something meanwhile.
			// A selected row of uncommitted changes is the newest of
			// the selection, and may hold other changes now.
			switch h := &a.history; {
			case a.initial && h.hist.Commits[0].Uncommitted:
				h.cursor = 0
				a.selectCommits([]int{0}, 0)
			case len(h.sel) > 0 && h.hist.Commits[h.sel[0]].Uncommitted:
				a.reread = true
				a.startReview()
			}
			a.initial = false
		}
		a.win.Invalidate()
	}()
	return nil
}

// loader is a history that goroutines load in the background.
type loader struct {
	walk *repo.Walk
	// mu is held while the walk is loaded and latest is set, so that
	// latest is the newest history.
	mu sync.Mutex
	// latest is the history to show next. A frame may take longer than
	// it takes to load a batch, and then only the last one is shown.
	latest atomic.Pointer[repo.History]
	stop   atomic.Bool // another history has replaced this one
}

// load adds n commits to the history of l and has the frame loop show it.
// A background goroutine calls it.
func (a *App) load(l *loader, n int) (*repo.History, error) {
	l.mu.Lock()
	hist, err := l.walk.Load(n)
	if err == nil {
		l.latest.Store(hist)
	}
	l.mu.Unlock()
	a.apply <- func() {
		if a.loader != l {
			l.stop.Store(true)
			return
		}
		if err != nil {
			a.err = err
		}
		if hist := l.latest.Swap(nil); hist != nil {
			a.showHistory(hist)
		}
	}
	a.win.Invalidate()
	return hist, err
}

// loadRest loads the history up to the limit in the background, a batch
// of commits at a time, and shows what is loaded so far.
func (a *App) loadRest() {
	l, limit, n := a.loader, a.limit, len(a.history.hist.Commits)
	a.loading = a.history.hist.Truncated && n < limit
	if !a.loading {
		return
	}
	go func() {
		for more := true; more && !l.stop.Load(); {
			hist, err := a.load(l, min(batch, limit-n))
			if err == nil {
				n = len(hist.Commits)
			}
			more = err == nil && hist.Truncated && n < limit
			a.apply <- func() {
				if a.loader == l {
					a.loading = more
				}
			}
		}
	}()
}

// showHistory lays out the graph of a history that holds the commits of
// the one shown before. It keeps the selection, and the scroll position
// when the list is scrolled.
func (a *App) showHistory(hist *repo.History) {
	h := &a.history
	old := h.hist
	top := -1
	if first := h.list.Position.First; first > 0 && first < len(h.display) {
		top = h.display[first]
	}
	rowOf := make(map[repo.Hash]int, len(hist.Commits))
	// uncommitted finds the row of uncommitted changes by its subject,
	// which says whether they are staged.
	uncommitted := map[string]int{}
	for i, c := range hist.Commits {
		rowOf[c.Hash] = i
		if c.Uncommitted {
			uncommitted[c.Subject] = i
		}
	}
	remap := func(i int) int {
		if old == nil || i < 0 {
			return -1
		}
		c := old.Commits[i]
		if j, ok := rowOf[c.Hash]; ok {
			return j
		}
		if j, ok := uncommitted[c.Subject]; ok && c.Uncommitted {
			return j
		}
		return -1
	}
	var sel []int
	for _, i := range h.sel {
		if j := remap(i); j >= 0 {
			sel = append(sel, j)
		}
	}
	anchor, cursor := remap(h.anchor), max(remap(h.cursor), 0)
	if h.cursor < 0 {
		cursor = -1 // the row of the merge request
	}
	// Before the first history is shown, nothing is selected.
	version := -1
	if old != nil {
		version = h.version
	}

	h.hist = hist
	h.nodes = make([]graph.Node, len(hist.Commits))
	for i, c := range hist.Commits {
		h.nodes[i].Parents = c.Parents
	}
	h.inMR = make([]bool, len(h.nodes))
	h.rowOf = rowOf
	if a.mr != nil {
		h.markMR(a.mr)
		// A press on a version that is still down keeps its state.
		if len(h.versionClicks) != len(a.mr.Versions) {
			h.versionClicks = make([]widget.Clickable, len(a.mr.Versions))
		}
	}
	h.chain, h.owner = graph.Chains(h.nodes, hist.Mainline)
	h.owns = make([]bool, len(h.nodes))
	for _, merge := range h.owner {
		if merge >= 0 {
			h.owns[merge] = true
		}
	}
	if h.override == nil {
		h.override = map[repo.Hash]bool{}
	}
	h.cursor = cursor
	// The text selected in the ID stays as it is. If the history lost
	// the selected commits, the box takes the new ID and selects it.
	idSelect := h.idSelect
	idStart, idEnd := h.idText.Selection()
	h.setSelection(sel, anchor)
	if version >= 0 {
		// A selected version stays selected, or the current version if
		// the merge request has fewer versions now.
		h.mr = a.mr
		h.setVersion(min(version, len(a.mr.Versions)-1))
	}
	h.idSelect = idSelect
	h.idText.SetCaret(idStart, idEnd)
	h.markPinned()
	h.arrange()
	if top = remap(top); top >= 0 && h.pos[top] >= 0 {
		h.list.Position.First = h.pos[top]
	}
	a.findCommits()
}

// goToRevision selects the commit that a revision names, such as a hash,
// a branch or HEAD~2, and shows its row. A commit that the history lacks
// is added to it, with the commits that it leads to.
func (a *App) goToRevision(rev string) {
	hash, ok := a.repo.Resolve(rev)
	if !ok {
		a.err = fmt.Errorf("%s is not a revision of the repository", rev)
		return
	}
	h := &a.history
	if _, ok := h.rowOf[hash]; !ok {
		// A history shows the commits that it starts at, however old
		// they are.
		a.tips = append(a.tips, hash.String())
		if err := a.loadHistory(); err != nil {
			a.err = err
			return
		}
	}
	a.goToCommit(h.rowOf[hash])
}

// goToCommit selects commit i and shows its row.
func (a *App) goToCommit(i int) {
	h := &a.history
	h.reveal(i)
	a.focus = panelHistory
	a.pickCommit(i, false)
	scrollIntoView(&h.list, h.pos[i])
}

// reveal opens the merged branches that hide commit i.
func (h *historyPanel) reveal(i int) {
	for merge := i; h.chain[merge] > 0; {
		merge = h.owner[h.chain[merge]]
		h.setOpen(merge, true)
	}
}

// ancestors flags the row of a commit and every row reachable from it.
// Parents come after their children, so one pass is enough.
func (h *historyPanel) ancestors(hash string) []bool {
	flags := make([]bool, len(h.nodes))
	i, ok := h.rowOf[repo.ParseHash(hash)]
	if !ok {
		return flags
	}
	flags[i] = true
	for ; i < len(h.nodes); i++ {
		for _, p := range h.nodes[i].Parents {
			if flags[i] && p >= 0 {
				flags[p] = true
			}
		}
	}
	return flags
}

// between flags the commits that are ancestors of to and not of from.
func (h *historyPanel) between(from, to string) []bool {
	a, b := h.ancestors(from), h.ancestors(to)
	for i := range b {
		b[i] = b[i] && !a[i]
	}
	return b
}

// markMR flags the commits of the current version of a merge request,
// and labels its base and the head of each version in the history.
func (h *historyPanel) markMR(mr *forge.Review) {
	h.inMR = h.between(mr.Base, mr.Head)
	label := func(hash, name string) {
		if i, ok := h.rowOf[repo.ParseHash(hash)]; ok {
			c := h.hist.Commits[i]
			c.Refs = append([]repo.Ref{{Name: name, Kind: repo.RefForge}}, c.Refs...)
		}
	}
	for i, v := range mr.Versions[:len(mr.Versions)-1] {
		label(v.Head, fmt.Sprintf("%s v%d", mr.ID, i+1))
	}
	label(mr.Head, mr.ID)
	label(mr.Base, fmt.Sprintf("%s base on %s", mr.ID, mr.Target))
}

// versionRange returns the commits that the diff of the selected version
// runs between.
func (h *historyPanel) versionRange() (from, to string) {
	v := h.mr.Versions[h.version]
	return v.Base, v.Head
}

// commitRange is a selection as the commits after base up to head.
type commitRange struct {
	base, head repo.Hash
	name       string      // for a title, such as "version 2" or a hash
	version    int         // the version of the merge request that it is, or -1
	commits    []repo.Hash // the selected commits otherwise, newest first
}

// selectedRange returns the current selection. With nothing selected, it
// is the tip of the history and holds no commits.
func (h *historyPanel) selectedRange() commitRange {
	s := commitRange{base: h.hist.Tip, head: h.hist.Tip, version: h.version}
	switch {
	case h.version >= 0:
		from, to := h.versionRange()
		s.base, s.head = repo.ParseHash(from), repo.ParseHash(to)
	case len(h.sel) > 0:
		s.base, s.head = h.hist.Commits[h.sel[len(h.sel)-1]].FirstParent, h.hist.Commits[h.sel[0]].Hash
		for _, i := range h.sel {
			s.commits = append(s.commits, h.hist.Commits[i].Hash)
		}
	}
	// The name is short, because the header shows two of them.
	switch short := func(hash repo.Hash) string { return hash.String()[:8] }; {
	case h.version >= 0:
		s.name = fmt.Sprintf("version %d", h.version+1)
	case len(h.sel) > 1:
		s.name = short(s.base) + ".." + short(s.head)
	default:
		s.name = short(s.head)
	}
	return s
}

// markPinned flags the commits of the selection that the current one is
// compared with.
func (h *historyPanel) markPinned() {
	h.pinnedRows = make([]bool, len(h.hist.Commits))
	switch p := h.pinned; {
	case p == nil:
	case p.version >= 0:
		h.pinnedRows = h.between(p.base.String(), p.head.String())
	default:
		for _, c := range p.commits {
			if i, ok := h.rowOf[c]; ok {
				h.pinnedRows[i] = true
			}
		}
	}
}

// compareWith starts a comparison: the current selection is the one
// that every selection from now on is compared with. It stays selected,
// so the comparison starts without a difference.
func (a *App) compareWith() {
	h := &a.history
	pinned := h.selectedRange()
	h.pinned = &pinned
	h.markPinned()
	a.startReview()
}

// endCompare ends the comparison and reviews the current selection.
func (a *App) endCompare() {
	a.history.pinned = nil
	a.history.markPinned()
	a.startReview()
}

// swapCompare exchanges the two sides of the comparison: the current
// selection becomes the one to compare with, and that one is selected.
func (a *App) swapCompare() {
	h := &a.history
	old, pinned := *h.pinned, h.selectedRange()
	if old.version >= 0 {
		h.setVersion(old.version)
	} else {
		var sel []int
		for _, c := range old.commits {
			if i, ok := h.rowOf[c]; ok {
				sel = append(sel, i)
			}
		}
		anchor := -1
		if len(sel) > 0 {
			anchor = sel[len(sel)-1]
		}
		h.setSelection(sel, anchor)
	}
	h.pinned = &pinned
	h.markPinned()
	a.startReview()
}

// extraRows returns the number of rows that the merge request has above
// the commits.
func (h *historyPanel) extraRows(mr *forge.Review) int {
	switch {
	case mr == nil:
		return 0
	case h.versionsHidden:
		return 1
	}
	return len(mr.Versions)
}

// selectVersion selects the row of a version of the merge request, which
// reviews all of its commits together.
func (a *App) selectVersion(v int) {
	h := &a.history
	h.mr = a.mr
	h.setVersion(v)
	// The commits scroll to the first one of the selection.
	for i, selected := range h.selected {
		if selected && h.pos[i] >= 0 {
			h.list.ScrollTo(max(h.pos[i]-1, 0))
			break
		}
	}
	a.startReview()
}

// setVersion makes a version of the merge request the selection.
func (h *historyPanel) setVersion(v int) {
	h.sel, h.anchor, h.version = nil, -1, v
	h.idText.ClearSelection()
	h.idSelect = true
	h.cursor = -(len(h.mr.Versions) - v) // the row of the version
	h.selected = h.between(h.versionRange())
}

// open reports whether the branch that merge commit i brought in is shown.
func (h *historyPanel) open(i int) bool {
	if open, ok := h.override[h.hist.Commits[i].Hash]; ok {
		return open
	}
	return !h.collapsed
}

// arrange chooses the commits to show and lays out their graph.
func (h *historyPanel) arrange() {
	shown := make([]bool, len(h.owner)) // by chain
	visible := func(i int) bool { return h.chain[i] < 0 || shown[h.chain[i]] }
	// The merge that owns a chain is in a chain with a lower number.
	for id, merge := range h.owner {
		shown[id] = id == 0 || visible(merge) && h.open(merge)
	}
	h.display = h.display[:0]
	h.pos = make([]int, len(h.nodes))
	for i := range h.nodes {
		h.pos[i] = -1
		if visible(i) {
			h.pos[i] = len(h.display)
			h.display = append(h.display, i)
		}
	}
	nodes := make([]graph.Node, len(h.display))
	chain := make([]int, len(h.display))
	for k, i := range h.display {
		chain[k] = h.chain[i]
		nodes[k].Parents = make([]int, len(h.nodes[i].Parents))
		for j, p := range h.nodes[i].Parents {
			nodes[k].Parents[j] = -1
			if p >= 0 {
				nodes[k].Parents[j] = h.pos[p]
			}
		}
	}
	owner := make([]int, len(h.owner))
	for id, merge := range h.owner {
		owner[id] = -1
		if merge >= 0 {
			owner[id] = h.pos[merge]
		}
	}
	h.rows = graph.Layout(nodes, chain, owner)
	h.lanes = make([]int, len(h.rows))
	for k, r := range h.rows {
		n := r.Lane
		for _, edges := range [][]graph.Edge{r.Up, r.Pass, r.Down} {
			for _, e := range edges {
				n = max(n, e.Lane)
			}
		}
		h.lanes[k] = n + 1
	}
	// A hidden cursor moves to the merge that hides it.
	for h.cursor >= 0 && len(h.pos) > 0 && h.pos[h.cursor] < 0 {
		h.cursor = h.owner[h.chain[h.cursor]]
	}
}

// setCollapsed shows or hides the commits of all merged branches.
func (h *historyPanel) setCollapsed(collapsed bool) {
	h.collapsed = collapsed
	h.override = map[repo.Hash]bool{}
	h.arrange()
	if len(h.pos) > 0 && h.cursor >= 0 {
		scrollIntoView(&h.list, h.pos[h.cursor])
	}
}

// setOpen shows or hides the branch that merge commit i brought in.
func (h *historyPanel) setOpen(i int, open bool) {
	if !h.owns[i] || h.open(i) == open {
		return
	}
	h.override[h.hist.Commits[i].Hash] = open
	h.arrange()
}

// setSelection makes the given commits the selection, or the top commit
// when there are none: only a history without commits has no selection.
// Their ID in the header becomes selected text, which ctrl-C copies and
// a click of the middle button pastes.
func (h *historyPanel) setSelection(sel []int, anchor int) {
	if len(sel) == 0 && len(h.hist.Commits) > 0 {
		sel, anchor, h.cursor = []int{0}, 0, 0
	}
	h.sel, h.anchor, h.version = sel, anchor, -1
	h.idText.ClearSelection()
	h.idSelect = len(sel) > 0
	h.selected = make([]bool, len(h.hist.Commits))
	for _, i := range sel {
		h.selected[i] = true
	}
}

// selectionID names what the file panel shows: the hash of the one
// selected commit, the range that a longer selection is diffed over, or
// the hash of the history tip when nothing is selected. shown has the
// start of each hash, and full all of it, for the clipboard.
func (h *historyPanel) selectionID() (shown, full string) {
	switch len(h.sel) {
	case 0:
		if h.version >= 0 {
			from, to := h.versionRange()
			return from[:12] + ".." + to[:12], from + ".." + to
		}
		return h.hist.Tip.String()[:12], h.hist.Tip.String()
	case 1:
		id := h.hist.Commits[h.sel[0]].Hash.String()
		return id[:12], id
	}
	from := h.hist.Commits[h.sel[len(h.sel)-1]].FirstParent.String()
	to := h.hist.Commits[h.sel[0]].Hash.String()
	return from[:12] + ".." + to[:12], from + ".." + to
}

// selectedID returns the text that is selected in the ID in the header.
// The ID shows the start of each hash. With all of it selected, the
// text is the ID with the whole of each hash.
func (h *historyPanel) selectedID() string {
	text := h.idText.SelectedText()
	if shown, full := h.selectionID(); text == shown {
		return full
	}
	return text
}

// selectCommits replaces the selection and reviews it.
func (a *App) selectCommits(sel []int, anchor int) {
	a.initial = false
	a.history.setSelection(sel, anchor)
	a.startReview()
}

// pickCommit handles a click or a cursor move onto commit i. With extend
// it selects the commits between the anchor and i when a chain of parent
// links connects them.
func (a *App) pickCommit(i int, extend bool) {
	h := &a.history
	h.cursor = i
	if extend && h.anchor >= 0 {
		if path := graph.Path(h.nodes, min(h.anchor, i), max(h.anchor, i)); path != nil {
			a.selectCommits(path, h.anchor)
			return
		}
	}
	a.selectCommits([]int{i}, i)
}

func (a *App) historyKey(name key.Name, shift bool) {
	h := &a.history
	if len(h.display) == 0 {
		return
	}
	// The list starts with the rows of the merge request. The cursor is
	// -1 on the first of them, -2 on the second, and so on.
	extra := h.extraRows(a.mr)
	switch name {
	case key.NameRightArrow, "L":
		if h.cursor >= 0 {
			h.setOpen(h.cursor, true)
		}
	case key.NameLeftArrow, "H":
		if h.cursor >= 0 {
			h.setOpen(h.cursor, false)
		}
	default:
		delta, ok := motion(name, max(h.list.Position.Count-2, 1))
		if !ok {
			return
		}
		at := -h.cursor - 1 // list row of the cursor
		if h.cursor >= 0 {
			at = extra + h.pos[h.cursor]
		}
		at = min(max(at+delta, 0), extra+len(h.display)-1)
		if at < extra {
			a.selectVersion(len(a.mr.Versions) - 1 - at)
		} else {
			a.pickCommit(h.display[at-extra], shift)
		}
		if at < extra {
			scrollIntoView(&h.versionList, at)
		} else {
			scrollIntoView(&h.list, at-extra)
		}
	}
}

func (a *App) loadMore() {
	a.limit *= 2
	a.loadRest()
}

func (a *App) layoutHistory(gtx C) D {
	h := &a.history
	if h.more.Clicked(gtx) && !a.loading {
		a.loadMore()
	}
	h.mr = a.mr
	extra := h.extraRows(a.mr)
	// Clicks are collected while the visible rows are laid out and
	// applied afterwards, because they change what the rows show.
	var apply func()
	commits := func(gtx C) D { return a.layoutCommits(gtx, &apply) }
	d := panel(gtx, a.focus == panelHistory,
		func(gtx C) D {
			title := fmt.Sprintf("%d commits", len(h.nodes))
			if n := len(h.sel); n > 0 {
				title = fmt.Sprintf("%d of %d commits selected", n, len(h.nodes))
			}
			if h.dismiss.Clicked(gtx) {
				a.err = nil
			}
			if a.err != nil {
				return h.dismiss.Layout(gtx, func(gtx C) D {
					pointer.CursorPointer.Add(gtx.Ops)
					return a.label(a.err.Error()+"   (click to dismiss)", colDeleted).Layout(gtx)
				})
			}
			id, full := h.selectionID()
			if h.copyID.Clicked(gtx) {
				gtx.Execute(clipboard.WriteCmd{Type: "application/text", Data: io.NopCloser(strings.NewReader(full))})
				h.copied = gtx.Now
			}
			// The button confirms a copy for a moment.
			copyLabel := "Copy"
			if until := h.copied.Add(1500 * time.Millisecond); gtx.Now.Before(until) {
				copyLabel = "Copied"
				gtx.Execute(op.InvalidateCmd{At: until})
			}
			description := func(gtx C) D {
				return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
					layout.Rigid(a.label(title, colDim).Layout),
					layout.Rigid(func(gtx C) D {
						// A comparison has two selections and so no one ID.
						// Its buttons and their names take the place of the
						// ID, where they stay in view whatever file is open.
						if h.pinned != nil {
							compared := "Comparing " + h.pinned.name + " with " + h.selectedRange().name
							return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D {
								return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
									a.headerButton(&h.swap, "Swap", false, a.swapCompare),
									a.headerButton(&h.endCompare, "End compare", false, a.endCompare),
									layout.Rigid(func(gtx C) D {
										return layout.Inset{Left: 16}.Layout(gtx, a.label(compared, colForge).Layout)
									}))
							})
						}
						// The ID is in a box to type in. Its text can be
						// selected with the mouse and copied with ctrl-C.
						// The ID of a newly selected commit is selected
						// without the keyboard focus.
						e := &h.idText
						e.SingleLine, e.Submit, e.PaintSelectionWhenUnfocused = true, true, true
						// Enter and the "Go to" button go to the revision
						// that was typed, and give the keys back to the
						// panels.
						submit := h.goID.Clicked(gtx)
						for {
							ev, ok := e.Update(gtx)
							if !ok {
								break
							}
							if _, ok := ev.(widget.SubmitEvent); ok {
								submit = true
							}
						}
						if submit {
							if rev := strings.TrimSpace(e.Text()); rev != "" && rev != id {
								apply = func() { a.goToRevision(rev) }
							}
							gtx.Execute(key.FocusCmd{})
						}
						// Without the keyboard focus, the box shows the ID.
						if !gtx.Focused(e) && e.Text() != id {
							e.SetText(id)
							h.idSelect = true
						}
						// The whole ID is selected before the box is drawn,
						// so that no frame shows it without its selection.
						if h.idSelect {
							h.idSelect = false
							e.SetCaret(0, utf8.RuneCountInString(id))
						}
						box := material.Editor(a.th, e, "revision")
						box.Font, box.Color, box.HintColor, box.SelectionColor = a.mono, colFg, colGutter, colSelected
						// A click that is not a drag selects the whole ID.
						// The text handles the pointer itself, so the click
						// is watched from the area around it.
						rec := op.Record(gtx.Ops)
						d := layout.Inset{Left: 16, Right: 8}.Layout(gtx, func(gtx C) D {
							// The box is as wide as its text and the caret
							// after it, and no narrower than one hash. Text
							// longer than the most that it grows to scrolls.
							chars := min(max(utf8.RuneCountInString(e.Text()), 12), 60) + 1
							gtx.Constraints.Min.X = int(float32(chars)*a.cell.advance) + gtx.Dp(8)
							gtx.Constraints.Max.X = gtx.Constraints.Min.X
							return layout.Background{}.Layout(gtx, fill(colBg), func(gtx C) D {
								return layout.Inset{Left: 4, Right: 4, Top: 1, Bottom: 1}.Layout(gtx, box.Layout)
							})
						})
						call := rec.Stop()
						area := clip.Rect{Max: d.Size}.Push(gtx.Ops)
						event.Op(gtx.Ops, &h.idTag)
						call.Add(gtx.Ops)
						area.Pop()
						for {
							ev, ok := gtx.Event(pointer.Filter{Target: &h.idTag, Kinds: pointer.Press | pointer.Release})
							if !ok {
								break
							}
							e, ok := ev.(pointer.Event)
							switch {
							case !ok:
							case e.Kind == pointer.Press:
								h.idPress, h.idLeave = e.Position, false
							case e.Position.Sub(h.idPress) == (f32.Point{}) && h.idText.SelectionLen() == 0 && h.idText.Text() == id:
								// The box is drawn already, so the next
								// frame selects the ID.
								h.idSelect = true
								gtx.Execute(op.InvalidateCmd{})
							}
						}
						if h.idLeave {
							h.idLeave = false
							if gtx.Focused(e) && !h.goID.Pressed() {
								gtx.Execute(key.FocusCmd{})
							}
						}
						// Text selected in the ID is offered for a paste
						// with the middle button. The selection is read
						// after the layout, which applies this frame's
						// clicks to it.
						if due := h.idPrimary.update(h.selectedID(), gtx.Now); !due.IsZero() {
							gtx.Execute(op.InvalidateCmd{At: due})
						}
						return d
					}),
					layout.Rigid(func(gtx C) D {
						if h.pinned != nil {
							return D{}
						}
						// While the box holds a typed revision, the button
						// goes to it.
						if rev := strings.TrimSpace(h.idText.Text()); rev != "" && rev != id {
							return a.button(gtx, &h.goID, "Go to", true)
						}
						return a.button(gtx, &h.copyID, copyLabel, false)
					}),
					// The actions on the merge request stand with the other
					// button, apart from the switches at the right.
					layout.Rigid(func(gtx C) D {
						children := []layout.FlexChild{a.headerButton(&h.refresh, "Refresh", false, a.refresh)}
						if a.mr != nil {
							// The approval button is filled once the user
							// has approved, and then takes the approval back.
							approve := "Approve"
							if a.mr.Approved {
								approve = "Approved ✓"
							}
							children = append(children, a.headerButton(&h.approve, approve, a.mr.Approved, a.toggleApproval))
							if n := a.mr.Drafts(); n > 0 {
								children = append(children, a.headerButton(&h.submit, fmt.Sprintf("Submit review (%d)", n), true, a.submitReview))
							}
						}
						// What the forge is being asked to do shows beside
						// the buttons until it is done.
						status := a.status
						if status == "" && a.snapshotting {
							status = "Reading uncommitted changes…"
						}
						if status != "" {
							children = append(children, layout.Rigid(func(gtx C) D {
								return layout.Inset{Left: 12}.Layout(gtx, a.label(status, colDraft).Layout)
							}))
						}
						return layout.Inset{Left: 16}.Layout(gtx, func(gtx C) D {
							return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
						})
					}),
					layout.Flexed(1, func(gtx C) D { return D{Size: image.Pt(gtx.Constraints.Max.X, 0)} }),
					layout.Rigid(func(gtx C) D {
						// Two selections on different bases can be compared
						// with or without what the newer base brought in.
						if h.pinned == nil || h.pinned.base == h.selectedRange().base {
							return D{}
						}
						return layout.Inset{Right: 16}.Layout(gtx, func(gtx C) D {
							return a.toggle(gtx, &h.rebaseToggle, &a.excludeRebase,
								func(exclude bool) { a.excludeRebase = exclude; a.startReview() })
						})
					}),
					layout.Rigid(func(gtx C) D {
						return layout.Inset{Right: 16}.Layout(gtx, func(gtx C) D {
							return a.toggle(gtx, &h.toggle, &h.collapsed, h.setCollapsed)
						})
					}),
				)
			}
			return a.historyColumns(gtx, 0, description,
				a.label("Author", colDim).Layout, a.label("Date", colDim).Layout)
		},
		func(gtx C) D {
			if a.mr == nil {
				return commits(gtx)
			}
			// The merge request and its versions have a list of their
			// own above the commits, so that the commits can scroll to
			// those of a selected version.
			if !h.versionsDragged {
				rows := min(extra, 5) * max(h.rowHeight, gtx.Dp(20))
				h.versionsSplit.Ratio = min(float32(rows)/float32(max(gtx.Constraints.Max.Y-gtx.Dp(handleSize), 1)), 1)
			}
			ratio := h.versionsSplit.Ratio
			defer func() { h.versionsDragged = h.versionsDragged || h.versionsSplit.Ratio != ratio }()
			return h.versionsSplit.Layout(gtx,
				func(gtx C) D {
					defer clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops).Pop()
					event.Op(gtx.Ops, &h.versionList)
					if pos, ok := secondaryPress(gtx, &h.versionList); ok {
						if k := rowAt(&h.versionList, pos.Y, h.versionHeight); k >= 0 && k < extra {
							a.focus = panelHistory
							a.versionMenu(len(a.mr.Versions) - 1 - k)
						}
					}
					defer slowWheel(gtx, &h.versionList, h.versionHeight)()
					return material.List(a.th, &h.versionList).Layout(gtx, extra, func(gtx C, k int) D {
						v := len(a.mr.Versions) - 1 - k
						if h.versionClicks[v].Clicked(gtx) {
							apply = func() { a.selectVersion(v) }
						}
						if h.versionsArrow.Clicked(gtx) {
							// The rows that are left get their own height again.
							apply = func() { h.versionsHidden, h.versionsDragged = !h.versionsHidden, false }
						}
						d := a.versionRow(gtx, v)
						h.versionHeight = d.Size.Y
						return d
					})
				},
				commits,
				rowHandle,
			)
		},
	)
	if apply != nil {
		a.focus = panelHistory
		apply()
		gtx.Execute(op.InvalidateCmd{})
	}
	return d
}

// layoutCommits lays out the list of commits. A click on a row is passed
// to apply, to run once the rows are laid out.
func (a *App) layoutCommits(gtx C, apply *func()) D {
	h := &a.history
	// The rows are counted here and not before the header is laid out,
	// because a switch in the header changes them.
	count := len(h.display)
	if h.hist.Truncated {
		count++ // the row that loads more commits, or says that they are loading
	}
	defer clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops).Pop()
	event.Op(gtx.Ops, h)
	if pos, ok := secondaryPress(gtx, h); ok {
		if k := rowAt(&h.list, pos.Y, h.rowHeight); k >= 0 && k < len(h.display) {
			a.focus = panelHistory
			a.commitMenu(h.display[k])
		}
	}
	// The graph scrolls sideways as far as the widest row in view. The
	// list takes vertical scrolling. Horizontal scrolling, which a wheel
	// sends while shift is held, moves the graph.
	lanes := 0
	first := min(h.list.Position.First, len(h.lanes))
	for _, n := range h.lanes[first:min(first+h.list.Position.Count, len(h.lanes))] {
		lanes = max(lanes, n)
	}
	view := gtx.Dp(laneSpacing * maxLanes)
	maxScroll := max(gtx.Dp(laneSpacing*unit.Dp(lanes))-view, 0)
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: h, Kinds: pointer.Scroll,
			ScrollX: pointer.ScrollRange{Min: -h.graphScroll, Max: maxScroll - h.graphScroll}})
		if !ok {
			break
		}
		if e, ok := ev.(pointer.Event); ok {
			h.graphScroll += int(e.Scroll.X)
		}
	}
	// The scrollbar lies over the bottom of the graph. It is laid out
	// before the rows, which then show the position it was dragged to.
	bar := op.Record(gtx.Ops)
	barHeight := 0
	if maxScroll > 0 {
		gtx := gtx
		gtx.Constraints.Max.X = view
		content := float32(maxScroll + view)
		start := float32(h.graphScroll) / content
		barHeight = material.Scrollbar(a.th, &h.graphBar).Layout(gtx, layout.Horizontal, start, start+float32(view)/content).Size.Y
		h.graphScroll += int(h.graphBar.ScrollDistance() * content)
	}
	showBar := bar.Stop()
	h.graphScroll = min(max(h.graphScroll, 0), maxScroll)
	defer slowWheel(gtx, &h.list, h.rowHeight)()
	d := material.List(a.th, &h.list).Layout(gtx, count, func(gtx C, k int) D {
		if k == len(h.display) {
			inset := layout.Inset{Left: laneSpacing + 18, Top: 4, Bottom: 4}
			if a.loading {
				return inset.Layout(gtx, a.label("Loading more commits...", colDim).Layout)
			}
			return material.Clickable(gtx, &h.more, func(gtx C) D {
				return inset.Layout(gtx, a.label(fmt.Sprintf("Load %d more commits", a.limit), colAccent).Layout)
			})
		}
		i := h.display[k]
		hash := h.hist.Commits[i].Hash
		for {
			click, ok := h.clicks.of(hash).Update(gtx)
			if !ok {
				break
			}
			extend := click.Modifiers.Contain(key.ModShift)
			*apply = func() { a.pickCommit(i, extend) }
		}
		if h.arrows.of(hash).Clicked(gtx) {
			*apply = func() { h.cursor = i; h.setOpen(i, !h.open(i)) }
		}
		d := a.commitRow(gtx, k)
		h.rowHeight = d.Size.Y
		return d
	})
	defer op.Offset(image.Pt(0, gtx.Constraints.Max.Y-barHeight)).Push(gtx.Ops).Pop()
	showBar.Add(gtx.Ops)
	return d
}

// wheelRows is the most rows that one event of the scroll wheel moves a
// list of the history.
const wheelRows = 3

// slowWheel scrolls a list of rows of the given height for the scroll
// wheel, in place of the list itself, and returns a function to call once
// the list is laid out. One notch of a wheel arrives as a distance of
// several rows, which is most of a list that shows few of them, so an
// event moves the list by wheelRows at most. A touchpad sends shorter
// distances, which pass unchanged.
func slowWheel(gtx C, l *widget.List, rowHeight int) func() {
	tag := &l.Position
	for {
		ev, ok := gtx.Event(pointer.Filter{Target: tag, Kinds: pointer.Scroll,
			ScrollY: pointer.ScrollRange{Min: math.MinInt32, Max: math.MaxInt32}})
		if !ok {
			break
		}
		if e, ok := ev.(pointer.Event); ok && rowHeight > 0 {
			l.ScrollBy(min(max(e.Scroll.Y/float32(rowHeight), -wheelRows), wheelRows))
		}
	}
	// The area is above the rows, so that it is asked first how far it
	// scrolls. Everything else passes through it to the rows.
	size := gtx.Constraints.Max
	return func() {
		defer clip.Rect{Max: size}.Push(gtx.Ops).Pop()
		defer pointer.PassOp{}.Push(gtx.Ops).Pop()
		event.Op(gtx.Ops, tag)
	}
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

// commitRow lays out row k of the history list.
func (a *App) commitRow(gtx C, k int) D {
	h := &a.history
	i := h.display[k]
	c := h.hist.Commits[i]
	graphWidth := laneSpacing*unit.Dp(min(h.lanes[k], maxLanes)) + 10
	found := a.find.commits[c.Hash] // a commit that the find box found is in bold
	return material.Clickable(gtx, h.clicks.of(c.Hash), func(gtx C) D {
		return layout.Background{}.Layout(gtx,
			func(gtx C) D {
				size := gtx.Constraints.Min
				switch {
				case h.selected[i]:
					fillRect(gtx, image.Rectangle{Max: size}, colSelected)
				case h.pinnedRows[i]:
					fillRect(gtx, image.Rectangle{Max: size}, colPinned)
				case i == h.cursor && a.focus == panelHistory:
					fillRect(gtx, image.Rectangle{Max: size}, colCursor)
				}
				if h.pinnedRows[i] {
					pinnedMark(gtx, size.Y)
				}
				defer clip.Rect{Max: image.Pt(gtx.Dp(graphWidth), size.Y)}.Push(gtx.Ops).Pop()
				defer op.Offset(image.Pt(-h.graphScroll, 0)).Push(gtx.Ops).Pop()
				drawGraph(gtx, h.rows[k], size.Y)
				return D{Size: size}
			},
			func(gtx C) D {
				description := func(gtx C) D {
					children := make([]layout.FlexChild, 0, len(c.Refs)+2)
					if h.owns[i] {
						children = append(children, layout.Rigid(func(gtx C) D {
							return h.arrows.of(c.Hash).Layout(gtx, func(gtx C) D { return arrow(gtx, true, h.open(i)) })
						}))
					}
					for _, r := range c.Refs {
						children = append(children, layout.Rigid(func(gtx C) D { return a.refChip(gtx, r) }))
					}
					col := colFg
					switch {
					case a.mr != nil && !h.inMR[i]:
						col = colDim // not part of the merge request
					case c.Subject == "Staged changes" && c.Uncommitted:
						col = colAdded // the colors of git status
					case c.Uncommitted:
						col = colDeleted
					}
					children = append(children, layout.Flexed(1, bold(a.label(c.Subject, col), found).Layout))
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
				}
				if c.Uncommitted {
					// Nobody has written these changes as a commit yet.
					return a.historyColumns(gtx, graphWidth, description, a.label("", colDim).Layout, a.label("", colDim).Layout)
				}
				return a.historyColumns(gtx, graphWidth, description,
					func(gtx C) D {
						// The name, then the address in a dimmer color.
						return layout.Flex{Alignment: layout.Baseline}.Layout(gtx,
							layout.Rigid(bold(a.label(c.Author, colFg), found).Layout),
							layout.Flexed(1, a.label(" <"+c.Email+">", colDim).Layout))
					},
					a.label(c.When.Local().Format("2006-01-02 15:04:05"), colDim).Layout)
			},
		)
	})
}

var refColors = map[repo.RefKind]color.NRGBA{
	repo.RefHead:   colAccent,
	repo.RefBranch: colAdded,
	repo.RefRemote: rgb(0xc586c0),
	repo.RefTag:    colModified,
	repo.RefForge:  rgb(0xff9e64),
}

// versionRow lays out the row of one version of the merge request. The
// current version shows the merge request itself.
func (a *App) versionRow(gtx C, v int) D {
	h := &a.history
	mr := a.mr
	current := v == len(mr.Versions)-1
	return material.Clickable(gtx, &h.versionClicks[v], func(gtx C) D {
		return layout.Background{}.Layout(gtx,
			func(gtx C) D {
				size := gtx.Constraints.Min
				pinned := h.pinned != nil && h.pinned.version == v
				switch {
				case v == h.version:
					fillRect(gtx, image.Rectangle{Max: size}, colSelected)
				case pinned:
					fillRect(gtx, image.Rectangle{Max: size}, colPinned)
				case h.cursor == -(len(mr.Versions)-v) && a.focus == panelHistory:
					fillRect(gtx, image.Rectangle{Max: size}, colCursor)
				}
				if pinned {
					pinnedMark(gtx, size.Y)
				}
				return D{Size: size}
			},
			func(gtx C) D {
				chip := func(name string, kind repo.RefKind) layout.FlexChild {
					return layout.Rigid(func(gtx C) D { return a.refChip(gtx, repo.Ref{Name: name, Kind: kind}) })
				}
				var children []layout.FlexChild
				date := ""
				if when := mr.Versions[v].Created; !when.IsZero() {
					date = when.Local().Format("2006-01-02 15:04:05")
				}
				if current {
					if len(mr.Versions) > 1 {
						children = append(children, layout.Rigid(func(gtx C) D {
							return h.versionsArrow.Layout(gtx, func(gtx C) D { return arrow(gtx, true, !h.versionsHidden) })
						}))
					}
					children = append(children, chip(mr.Kind+" "+mr.ID, repo.RefForge), chip(mr.State, repo.RefBranch))
					if len(mr.Versions) > 1 {
						children = append(children, chip(fmt.Sprintf("version %d", v+1), repo.RefTag))
					}
					children = append(children, layout.Flexed(1, a.label(mr.Title, colFg).Layout))
				} else {
					text := fmt.Sprintf("earlier version of %s, head %.10s", mr.ID, mr.Versions[v].Head)
					// A forge may record a new version without new commits,
					// for example when the target branch moved.
					switch next := mr.Versions[v+1]; {
					case next.Head == mr.Versions[v].Head && next.Base == mr.Versions[v].Base:
						text += fmt.Sprintf(", identical to version %d", v+2)
					case next.Head == mr.Versions[v].Head:
						text += fmt.Sprintf(", same commits as version %d on another base", v+2)
					}
					children = append(children,
						layout.Rigid(func(gtx C) D { return D{Size: image.Pt(gtx.Dp(14), 0)} }),
						chip(fmt.Sprintf("version %d", v+1), repo.RefTag),
						layout.Flexed(1, a.label(text, colDim).Layout))
				}
				description := func(gtx C) D { return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...) }
				author := ""
				if current {
					author = mr.Author.Name
				}
				return a.historyColumns(gtx, 8, description, a.label(author, colFg).Layout, a.label(date, colDim).Layout)
			},
		)
	})
}

// pinnedMark draws the bar at the left of a row of the given height that
// marks it as a part of the selection that the current one is compared
// with. Such a row also has a background of its own, unless it is
// selected too.
func pinnedMark(gtx C, height int) {
	fillRect(gtx, image.Rect(0, 0, gtx.Dp(4), height), colForge)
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

// headerButton lays out a small button that runs an action.
func (a *App) headerButton(click *widget.Clickable, label string, primary bool, action func()) layout.FlexChild {
	return layout.Rigid(func(gtx C) D {
		if click.Clicked(gtx) {
			action()
		}
		return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D { return a.button(gtx, click, label, primary) })
	})
}
