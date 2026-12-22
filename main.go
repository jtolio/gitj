// Command gitj is a code review tool. It shows a Git history to select a
// range of commits from, the repository tree, and each file with the
// changes that the selected commits made to it.
package main

import (
	"flag"
	"fmt"
	"image"
	"image/color"
	"maps"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"gioui.org/app"
	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
	"gioui.org/x/component"

	"github.com/jtolio/gitj/internal/diff"
	"github.com/jtolio/gitj/internal/forge"
	"github.com/jtolio/gitj/internal/lsp"
	"github.com/jtolio/gitj/internal/nav"
	"github.com/jtolio/gitj/internal/repo"
)

type panelID int

const (
	panelHistory panelID = iota
	panelTree
	panelFile
	panelNav // the results of a search for a name, while they are shown
	panelCount
)

// App holds all state. Each panel has its own file.
type App struct {
	win  *app.Window
	th   *material.Theme
	mono font.Font
	cell cellMetrics

	repo  *repo.Repo
	limit int
	all   bool
	// loader is the history that is shown. loading says that more of its
	// commits are being loaded in the background, and snapshotting that
	// the uncommitted changes are being read. initial says that the
	// selection is the one that gitj started with.
	loader                         *loader
	loading, snapshotting, initial bool
	// forge and mr are the merge request under review, or nil.
	forge  forge.Forge
	mr     *forge.Review
	status string // what the forge is being asked to do right now
	// compose is the open comment box, or nil. submitKey is set by the
	// key that submits it.
	compose   *composer
	submitKey bool
	// threadOpen lists the resolved threads that are shown in full.
	threadOpen map[string]bool
	// confirmDelete is the note whose delete link was clicked once.
	confirmDelete *forge.Note
	// jumpThread is a thread to scroll to once its review has loaded.
	jumpThread *forge.Thread
	// reload asks for the history to be read again once the merge request
	// has been loaded, as a refresh does.
	reload bool
	// reread says that the next review is of the selection that is
	// already under review, read again.
	reread bool
	// excludeRebase leaves out of a comparison of two versions what a
	// rebase between them brought in.
	excludeRebase bool
	// revision is where the history starts, or empty for HEAD. tips are
	// further revisions whose history is shown too.
	revision string
	tips     []string

	// apply carries results from background work to the frame loop.
	apply chan func()
	// gen counts reviews started, so that results of a superseded review
	// are dropped.
	gen int
	err error

	focus          panelID
	vsplit, hsplit component.Resize

	help      bool // the controls overlay is shown
	helpClick widget.Clickable
	menu      contextMenu
	pressed   f32.Point // window position of the last pointer press

	history historyPanel
	tree    treePanel
	file    filePanel
	nav     navPanel
	find    findBar
	rev     *review
}

// review is the comparison that the selected commits define.
type review struct {
	from, to repo.Hash
	// reread says that the selection is the one of the review before,
	// read again.
	reread bool
	// scope says which threads of the merge request belong to the
	// review. commit is set for scopeCommit and version for scopeVersion.
	scope   int
	commit  string
	version int
	// compared names the two selections of a comparison, and is empty
	// for a review of one selection. rebased says that they have
	// different bases.
	compared string
	rebased  bool
	// commentable says that the forge takes new comments on this diff.
	commentable bool
	// rebase is set when two selections with different bases are compared
	// without what the rebase between them brought in. It holds the base
	// of the older and of the newer version. oldContent, parallel to
	// changes, then holds the old side of a file where it is not a file
	// of the repository.
	rebase     *[2]repo.Hash
	oldContent []*repo.Content
	// commits lists the reviewed commits from newest to oldest: the
	// selection, or the history tip when nothing is selected.
	commits []repo.Hash
	files   map[string]repo.File // every file in the tree of to
	// dir is the directory where the files of to are checked out, or
	// empty when they are not. A language server reads them there.
	dir       string
	changes   []repo.Change // sorted by path
	changeIdx map[string]int
	// diffs is parallel to changes. It is nil until the diffs are computed.
	diffs []*fileDiff
	// placed holds the comment threads of the merge request at their
	// lines in this review, by index into changes. It is nil until the
	// diffs are computed.
	placed map[int][]placed
}

// fileDiff is the diff of one changed file, or the reason it has none.
type fileDiff struct {
	diff.File
	notice string
}

func newApp(w *app.Window, r *repo.Repo, conf forge.Config, limit int, all bool, rev string, tips []string, f forge.Forge, mr *forge.Review) (*App, error) {
	a := &App{
		win:      w,
		repo:     r,
		forge:    f,
		mr:       mr,
		limit:    limit,
		all:      all,
		revision: rev,
		tips:     tips,
		apply:    make(chan func(), 16),
		vsplit:   component.Resize{Axis: layout.Vertical, Ratio: 0.3},
		hsplit:   component.Resize{Axis: layout.Horizontal, Ratio: 0.19},
	}
	a.th, a.mono = newTheme()
	a.history.list.Axis = layout.Vertical
	a.history.versionList.Axis = layout.Vertical
	a.history.versionsSplit.Axis = layout.Vertical
	a.tree.list.Axis = layout.Vertical
	a.file.list.Axis = layout.Vertical
	a.nav.list.Axis = layout.Vertical
	a.nav.split = component.Resize{Axis: layout.Vertical, Ratio: 0.7}
	a.tree.userOpen = map[string]bool{}
	a.find.scope = findFile
	a.threadOpen = map[string]bool{}
	if err := a.setView(conf); err != nil {
		return nil, err
	}
	if err := a.loadHistory(); err != nil {
		return nil, err
	}
	switch {
	case mr != nil:
		a.selectVersion(len(mr.Versions) - 1)
		return a, nil
	case rev != "" && a.history.hist.Mainline >= 0:
		// A revision named on the command line is the one to review.
		a.history.setSelection([]int{a.history.hist.Mainline}, a.history.hist.Mainline)
	case len(a.history.hist.Commits) > 0:
		// Otherwise the review starts with the commit at the top.
		a.history.setSelection([]int{0}, 0)
		a.initial = true
	}
	a.startReview()
	return a, nil
}

// viewSwitch is a two-way switch in a panel header. The [view] section of
// the config file names the label that it starts on.
type viewSwitch struct {
	name   string // of the setting
	labels [2]string
	second *bool // whether the switch is on its second label
	start  bool  // second, without a setting
}

func (a *App) switches() []viewSwitch {
	return []viewSwitch{
		{"history", [2]string{"Branches", "Merges only"}, &a.history.collapsed, false},
		{"compare", [2]string{"All changes", "Author's changes"}, &a.excludeRebase, true},
		{"files", [2]string{"All", "Changed"}, &a.tree.changedOnly, true},
		{"lines", [2]string{"All lines", "Changes"}, &a.file.fold, true},
		{"long-lines", [2]string{"Scroll", "Wrap"}, &a.file.wrap, true},
		{"diff", [2]string{"Combined", "Side by side"}, &a.file.split, true},
	}
}

// setView puts every switch on the label that the [view] section of the
// config names for it, whatever the case of the letters, or else on the
// label that it starts on.
func (a *App) setView(conf forge.Config) error {
	view := maps.Clone(conf["view"])
	for _, s := range a.switches() {
		*s.second = s.start
		value, ok := view[s.name]
		if !ok {
			continue
		}
		delete(view, s.name)
		i := slices.IndexFunc(s.labels[:], func(label string) bool { return strings.EqualFold(label, value) })
		if i < 0 {
			return fmt.Errorf("config file: [view] %s = %s must be %q or %q",
				s.name, value, strings.ToLower(s.labels[0]), strings.ToLower(s.labels[1]))
		}
		*s.second = i == 1
	}
	for name := range view {
		return fmt.Errorf("config file: [view] has no setting %q, see gitj -h", name)
	}
	return nil
}

// defaultLimit is the number of commits to load when neither the -n flag
// nor a config file gives one.
const defaultLimit = 50000

// historyLimit returns the number of commits to load: the value of the -n
// flag if it is given, which is when it is not 0, or else the commits
// setting of the [history] section, or else defaultLimit.
func historyLimit(conf forge.Config, flag int) (int, error) {
	history := maps.Clone(conf["history"])
	value, ok := history["commits"]
	delete(history, "commits")
	for name := range history {
		return 0, fmt.Errorf("config file: [history] has no setting %q, see gitj -h", name)
	}
	limit := defaultLimit
	if ok {
		n, err := strconv.Atoi(value)
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("config file: [history] commits = %s must be a number above 0", value)
		}
		limit = n
	}
	if flag < 0 {
		return 0, fmt.Errorf("-n %d must be a number above 0", flag)
	}
	if flag > 0 {
		limit = flag
	}
	return limit, nil
}

// viewHelp lists the settings of the [view] section, one per line.
func viewHelp() string {
	var b strings.Builder
	for _, s := range new(App).switches() {
		start, other := s.labels[0], s.labels[1]
		if s.start {
			start, other = other, start
		}
		fmt.Fprintf(&b, "    %-12s%s, %s\n", s.name, strings.ToLower(start), strings.ToLower(other))
	}
	return b.String()
}

// startReview loads, in the background, the tree and the changes for the
// current commit selection. With no selection it shows the tree at the
// tip of the history.
func (a *App) startReview() {
	h := &a.history
	rev := &review{from: h.hist.Tip, to: h.hist.Tip, reread: a.reread}
	a.reread = false
	if len(h.sel) > 0 {
		rev.to = h.hist.Commits[h.sel[0]].Hash
		rev.from = h.hist.Commits[h.sel[len(h.sel)-1]].FirstParent
		rev.commits = rev.commits[:0]
		for _, i := range h.sel {
			rev.commits = append(rev.commits, h.hist.Commits[i].Hash)
		}
		if len(h.sel) == 1 && a.mr != nil {
			rev.scope, rev.commit = scopeCommit, rev.to.String()
			rev.commentable = h.inMR[h.sel[0]] && !a.mr.Limits.WholeOnly
		}
	}
	if h.version >= 0 {
		// A row of the merge request is selected, which is one version.
		from, to := h.versionRange()
		rev.from, rev.to = repo.ParseHash(from), repo.ParseHash(to)
		rev.scope, rev.version = scopeVersion, h.version
		if h.version == len(a.mr.Versions)-1 {
			rev.scope, rev.commentable = scopeReview, true
		}
		rev.commits = rev.commits[:0]
		for i, c := range h.hist.Commits {
			if h.selected[i] {
				rev.commits = append(rev.commits, c.Hash)
			}
		}
	}
	if p := h.pinned; p != nil {
		// The selection is compared with the one that was pinned: the
		// diff runs from the head of that one to the head of this one.
		// Comments belong to the diff of one selection, so there are none.
		now := h.selectedRange()
		rev.from, rev.to = p.head, now.head
		rev.scope, rev.commit, rev.commentable = scopeNone, "", false
		rev.compared, rev.rebased = p.name+" with "+now.name, p.base != now.base
		if a.excludeRebase && rev.rebased {
			rev.rebase = &[2]repo.Hash{p.base, now.base}
		}
	}
	a.gen++
	gen, mr := a.gen, a.mr
	post := func(f func()) {
		a.apply <- func() {
			if a.gen == gen {
				f()
			}
		}
		a.win.Invalidate()
	}
	go func() {
		files, err := a.repo.Files(rev.to)
		rev.dir = a.repo.Checkout(rev.to)
		if err == nil && rev.from != rev.to {
			rev.changes, err = a.repo.Changes(rev.from, rev.to)
		}
		if err == nil && rev.rebase != nil {
			rev.changes, rev.oldContent = withoutRebase(a.repo, rev.changes, rev.rebase[0], rev.rebase[1])
		}
		if err != nil {
			post(func() { a.err = err })
			return
		}
		rev.files = make(map[string]repo.File, len(files))
		for _, f := range files {
			rev.files[f.Path] = f
		}
		rev.changeIdx = make(map[string]int, len(rev.changes))
		for i, c := range rev.changes {
			rev.changeIdx[c.Path] = i
		}
		post(func() { a.setReview(rev) })
		if len(rev.changes) == 0 {
			return
		}
		diffs := computeDiffs(a.repo, rev.changes, rev.oldContent)
		rev.diffs = diffs
		var threads map[int][]placed
		if mr != nil {
			threads = placeThreads(a.repo, rev, mr)
		}
		post(func() {
			rev.placed = threads
			if mr != nil {
				a.tree.build(rev, a.mr)
				a.openFile(a.file.path)
				a.finishJump()
			} else if a.file.pending {
				a.openFile(a.file.path)
			}
		})
	}()
}

// computeDiffs loads both versions of every changed file and diffs them
// together, so that moves between files are found. oldContent, if not
// nil, holds for each change the old version to use in place of the file,
// or nil.
func computeDiffs(r *repo.Repo, changes []repo.Change, oldContent []*repo.Content) []*fileDiff {
	diffs := make([]*fileDiff, len(changes))
	files := make([]*diff.File, len(changes))
	for i, c := range changes {
		d := &fileDiff{}
		old, err := r.Content(c.Old)
		if oldContent != nil && oldContent[i] != nil {
			old, err = *oldContent[i], nil
		}
		new, err2 := r.Content(c.New)
		switch {
		case err != nil:
			d.notice = err.Error()
		case err2 != nil:
			d.notice = err2.Error()
		case new.Notice != "":
			d.notice = new.Notice
		case old.Notice != "":
			d.notice = old.Notice
		default:
			d.Old, d.New = diff.Lines(old.Text), diff.Lines(new.Text)
		}
		diffs[i], files[i] = d, &d.File
	}
	diff.Files(files)
	return diffs
}

func (a *App) setReview(rev *review) {
	a.rev, a.err = rev, nil
	a.resetNav()
	a.tree.found = nil // of the files of the review before
	a.tree.build(rev, a.mr)
	a.findInTree()
	// A review of another selection starts at the commit details. The
	// open file stays open only when the same selection was read again
	// and still changes it, or has no changes and still has the file.
	path := a.file.path
	_, isFile := rev.files[path]
	_, isChange := rev.changeIdx[path]
	if !rev.reread || !isChange && !(isFile && len(rev.changes) == 0) {
		path = infoPath
	}
	a.openFile(path)
	a.tree.reveal(path)
}

func (a *App) Layout(gtx C) D {
	for more := true; more; {
		select {
		case f := <-a.apply:
			f()
		default:
			more = false
		}
	}
	a.measure(gtx)
	a.handleKeys(gtx)
	paint.Fill(gtx.Ops, colBg)
	defer clip.Rect{Max: gtx.Constraints.Max}.Push(gtx.Ops).Pop()
	a.trackPointer(gtx)
	d := a.vsplit.Layout(gtx,
		func(gtx C) D {
			// The find box, while it is open, is below the history.
			if !a.find.open {
				return a.layoutHistory(gtx)
			}
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx, layout.Flexed(1, a.layoutHistory), layout.Rigid(a.layoutFind))
		},
		func(gtx C) D {
			return a.hsplit.Layout(gtx, a.layoutTree, a.layoutFileColumn, func(gtx C) D {
				return fill(colHandle)(sized(gtx, image.Pt(gtx.Dp(handleSize), gtx.Constraints.Max.Y)))
			})
		},
		rowHandle,
	)
	if a.help {
		a.layoutHelp(gtx)
	}
	if a.menu.open {
		a.layoutMenu(gtx)
	}
	return d
}

// handleSize is the thickness of the handle between two resizable areas.
const handleSize unit.Dp = 4

// rowHandle draws the handle between two areas that are one above the
// other.
func rowHandle(gtx C) D {
	return fill(colHandle)(sized(gtx, image.Pt(gtx.Constraints.Max.X, gtx.Dp(handleSize))))
}

// layoutHelp draws the list of controls over the whole window. A click
// anywhere closes it.
func (a *App) layoutHelp(gtx C) D {
	if a.helpClick.Clicked(gtx) {
		a.help = false
		gtx.Execute(op.InvalidateCmd{})
	}
	gtx.Constraints.Min = gtx.Constraints.Max
	return a.helpClick.Layout(gtx, func(gtx C) D {
		fillRect(gtx, image.Rectangle{Max: gtx.Constraints.Max}, color.NRGBA{A: 0xb0})
		return layout.Center.Layout(gtx, func(gtx C) D {
			return layout.Background{}.Layout(gtx, fill(colPanelHead), func(gtx C) D {
				return layout.UniformInset(20).Layout(gtx, func(gtx C) D {
					var rows []layout.FlexChild
					for _, line := range strings.Split(strings.Trim(keyHelp, "\n"), "\n") {
						col := colFg
						if !strings.HasPrefix(line, " ") {
							col = colAccent // a section heading
						}
						rows = append(rows, layout.Rigid(a.code(line+" ", col).Layout))
					}
					return layout.Flex{Axis: layout.Vertical}.Layout(gtx, rows...)
				})
			})
		})
	})
}

// sized returns gtx constrained to exactly the given size.
func sized(gtx C, size image.Point) C {
	gtx.Constraints = layout.Exact(size)
	return gtx
}

func (a *App) handleKeys(gtx C) {
	filters := []event.Filter{
		key.Filter{Name: key.NameTab, Optional: key.ModShift},
		key.Filter{Name: "C", Required: key.ModShortcut},
		key.Filter{Name: "F", Required: key.ModShortcut},
		key.Filter{Optional: key.ModShift},
	}
	// Typing goes to the comment box, or to the find box or the box of
	// the commit ID while one of them has the keyboard. Only these keys
	// are taken. The find box copies its own text.
	finding := gtx.Focused(&a.find.editor)
	typing := finding || gtx.Focused(&a.history.idText)
	switch {
	case a.compose != nil:
		filters = []event.Filter{
			key.Filter{Name: key.NameEscape},
			key.Filter{Name: key.NameReturn, Required: key.ModShortcut},
			key.Filter{Name: key.NameEnter, Required: key.ModShortcut},
		}
	case finding:
		filters = []event.Filter{
			key.Filter{Name: key.NameEscape},
			key.Filter{Name: "F", Required: key.ModShortcut},
		}
	case typing:
		filters = []event.Filter{
			key.Filter{Name: key.NameEscape},
			key.Filter{Name: "C", Required: key.ModShortcut},
			key.Filter{Name: "F", Required: key.ModShortcut},
		}
	}
	for {
		ev, ok := gtx.Event(filters...)
		if !ok {
			break
		}
		e, ok := ev.(key.Event)
		switch {
		case !ok || e.State != key.Press:
		case a.compose != nil && e.Name == key.NameEscape:
			a.compose = nil
		case a.compose != nil:
			a.submitKey = true
		case e.Modifiers.Contain(key.ModShortcut) && e.Name == "F":
			a.openFind()
		case e.Modifiers.Contain(key.ModShortcut):
			a.copySelection(gtx)
		case typing:
			gtx.Execute(key.FocusCmd{}) // Escape gives the keys back to the panels
			if finding && a.find.match.text == "" {
				a.closeFind()
			}
		default:
			a.key(e.Name, e.Modifiers.Contain(key.ModShift))
		}
	}
}

func (a *App) key(name key.Name, shift bool) {
	if a.help || a.menu.open {
		a.help, a.menu.open = false, false // any key closes an overlay
		return
	}
	if name == "?" || name == "/" && shift {
		a.help = true
		return
	}
	switch name {
	case key.NameTab:
		step := panelID(1)
		if shift {
			step = panelCount - 1
		}
		// The results panel takes the focus only while it is shown.
		for a.focus = (a.focus + step) % panelCount; a.focus == panelNav && !a.nav.open; {
			a.focus = (a.focus + step) % panelCount
		}
	case "V":
		a.file.setSplit(!a.file.split)
	case "R", key.NameF5:
		a.refresh()
	case "M":
		// Comment on the line where the selection ends.
		_, at := a.file.sel.bounds()
		if target, title, ok := a.commentTarget(at.vi, a.file.sel.side); ok && a.file.sel.placed {
			a.commentOn(target, title)
		}
	case "W":
		a.file.setWrap(!a.file.wrap)
	case "F":
		a.file.setFold(!a.file.fold)
	case "C":
		a.tree.setChangedOnly(!a.tree.changedOnly)
	case "B":
		a.history.setCollapsed(!a.history.collapsed)
	case "N":
		a.file.nextChange(1)
	case "P":
		a.file.nextChange(-1)
	case "D":
		if s, ok := a.currentSymbol(); ok && nav.Supported(s.path) {
			a.findDefinitions(s)
		}
	case "G", "U":
		if s, ok := a.currentSymbol(); ok {
			if p, ok := a.precise(s); ok && name == "G" && p.can(lsp.Definitions) {
				a.goToDefinition(p)
			} else if ok && name == "U" && p.can(lsp.References) {
				a.findReferences(p)
			}
		}
	case "T":
		if s, ok := a.currentSymbol(); ok {
			a.findText(s)
		}
	case "O":
		a.showOutline()
	case key.NameDeleteBackward:
		a.goBack(shift)
	case "]":
		a.nextFile(a.tree.changed, 1)
	case "[":
		a.nextFile(a.tree.changed, -1)
	case "/":
		a.openFind()
	case key.NameF3:
		if shift {
			a.findStep(-1)
		} else {
			a.findEnter()
		}
	case key.NameEscape:
		switch {
		case a.nav.open:
			a.resetResults()
		case a.file.beside != nil:
			a.closeBeside()
		case a.find.open:
			a.closeFind()
		case a.history.pinned != nil:
			a.endCompare()
		}
	default:
		switch a.focus {
		case panelHistory:
			a.historyKey(name, shift)
		case panelTree:
			a.treeKey(name)
		case panelFile:
			a.file.key(name, a.cell)
		case panelNav:
			a.navKey(name)
		}
	}
}

// motion converts a navigation key to a number of rows to move by, given
// the number of rows in a page. Home and End yield a move past any list.
func motion(name key.Name, page int) (delta int, ok bool) {
	switch name {
	case key.NameUpArrow, "K":
		return -1, true
	case key.NameDownArrow, "J":
		return 1, true
	case key.NamePageUp:
		return -page, true
	case key.NamePageDown, key.NameSpace:
		return page, true
	case key.NameHome:
		return -1 << 30, true
	case key.NameEnd:
		return 1 << 30, true
	}
	return 0, false
}

// nextFile opens the file after or before the open one among paths,
// which are in the order of the tree. It reports whether there was one.
func (a *App) nextFile(paths []string, step int) bool {
	// From a file that is not among them, it opens the first or the last.
	i := -1
	if step < 0 {
		i = len(paths)
	}
	for k, path := range paths {
		if path == a.file.path {
			i = k
		}
	}
	if i += step; i < 0 || i >= len(paths) {
		return false
	}
	a.openFile(paths[i])
	a.tree.reveal(a.file.path)
	return true
}

const keyHelp = `
Mouse:
  click a commit          select it
  shift-click a commit    select the commits between it and the last clicked one
  click the hash          select all of it, or drag to select a part, then ctrl-C copies.
                          Selecting a commit selects its hash too
  type over the hash      a revision, such as a hash, a branch or HEAD~2. Enter or "Go to"
                          selects its commit, and adds its history if it is not shown.
                          Escape cancels
  click "Copy"            copy the full hash (a range copies as from..to)
  click a move arrow      side by side, show the file at the other end of the move over the
                          other side, with the line beside its other end. Escape closes it.
                          In the combined view, go to the other end (hover shows where)
  click a fold            show the hidden unchanged lines
  click a merge's arrow   show or hide the commits of the branch it merged
  drag over code          select it, then ctrl-C copies it (shift-click extends)
  middle-click elsewhere  paste what was last selected in gitj (needs wl-copy, xclip or xsel)
  right-click             menu to copy the selection, a path, or a commit's hash or subject,
                          and in a merge request to comment on a line or on the selected lines
  right-click a move      also show the other end beside the line, or go to it
  right-click a commit    "Compare with…" also keeps the selection to compare the next one with.
                          "Swap" exchanges the two, and "End compare" reviews one again
  right-click a name      also find the lines with that word, or the definitions with that name,
                          and with a language server go to its definition or list its references
  ctrl-click a name       go to its definition with a language server, or else find the
                          definitions with that name and go there if there is one
  rest on a name          show what a language server says about it, or else the definitions
                          with that name
  click a result          show its line in the file
  click the find scope    choose where the find box looks: the messages or the authors of the
                          commits, the paths or the lines that they changed, every file of
                          the reviewed commit, or the open file
  click the find mode     choose how it reads the text: as it is, in any case of the letters
                          or in the case typed, or as a regular expression
  double-click a line     comment on it (merge request)
  click the minimap       scroll to that part of the file
  shift-wheel             scroll code sideways, or a commit graph that is wider than its column

Comment counters in the tree (merge request):
  ●3                      3 threads that wait to be resolved
  ○2                      2 of your comments that are not published yet
  ✓4                      4 resolved threads
  •1                      1 comment that cannot be resolved, such as a general note

Keys:
  Tab, shift-Tab          move focus between the history, tree and file panels, and the results
  up, down, j, k          move within the focused panel (shift extends the commit range)
  PageUp, PageDown        move by a page
  Home, End               move to the first or last row
  left, right, h, l       close or open a merge's branch or a directory, or scroll code sideways
  Enter                   open a file or toggle a directory
  n, p                    next or previous change in the file
  ], [                    next or previous changed file
  v                       switch between side-by-side and combined
  f                       show all lines of the file, or fold the unchanged ones
  w                       wrap long lines, or scroll them sideways
  c                       switch between all files and changed files
  b                       show or hide the commits of merged branches
  m                       comment on the line where the selection ends (merge request)
  r, F5                   reload the commits and the uncommitted changes from disk, and the
                          merge request and its comments
  t                       list the lines with the word under the pointer, or with the one
                          where the selection ends
  d                       list the definitions with that name, and go there if there is one
  o                       list the definitions in the file
  g                       go to the definition of that name (language server)
  u                       list the references to that name (language server)
  Backspace               go back to where the last jump came from (shift goes forward)
  Enter                   show the line of the result at the cursor
  ctrl-F, /               open the find box below the history and type in it. The open file,
                          the messages and the authors are searched while you type. Enter
                          starts the other searches, and then goes to the next match. Escape
                          gives the keys back to the panels
  F3, shift-F3            go to the next or the previous match
  Escape                  close the results, close the find box or end a comparison
  ?                       show this list, any key or click closes it
`

func main() {
	limitFlag := flag.Int("n", 0, fmt.Sprintf("number of commits to load, instead of the commits setting of a config file or %d", defaultLimit))
	mrFlag := flag.String("mr", "", "merge request or pull request to review, as a number or a URL")
	all := flag.Bool("all", false, "show the history of every branch and tag, not only HEAD and the mainline")
	flag.Usage = func() {
		fmt.Fprint(flag.CommandLine.Output(), `usage: gitj [flags] [repository path] [revision or merge request]...

Shows the repository in the current directory, or at the given path, with
its staged and its unstaged changes as rows above HEAD. With a revision,
such as a hash, a branch name or HEAD~10, the history starts at that commit
and the commit is selected. Further revisions add their history, as in
"gitj origin/main fork/topic topic".

With a merge request of GitLab or a pull request of GitHub, gitj fetches
it and shows its commits, its description and its comment threads, and
comments can be written. It is given with -mr, as a URL, as !123 or
'#123', or as a number that is not a commit. A number is a pull request
if the remote is on github.com or on a host with a github section in a
config file. The access token comes from the GITLAB_TOKEN or the
GITHUB_TOKEN environment variable or from a config file.

A merge request given as a URL needs no repository. Outside of one, gitj
fetches the commits of the merge request into a temporary repository and
removes it on exit. In a repository of another project, gitj refuses.

Flags:
`)
		flag.PrintDefaults()
		fmt.Fprint(flag.CommandLine.Output(), `
Config files:
  gitj reads gitj/gitj.conf in $XDG_CONFIG_HOME, which defaults to
  ~/.config, and then a .gitj.conf file in the home directory, in the
  repository and in the current directory. Each file overrides the ones
  before it. A file can hold these sections:

  [gitlab "gitlab.example.com"]
    token       the access token for that host
    url         the address of its API, instead of https://gitlab.example.com

  [github "github.com"]
    token       the access token for that host
    url         the address of its API, instead of https://api.github.com, or
                of https://github.example.com/api/v3 for another host

  [history]
    commits     the number of commits to load, instead of 50000. The -n
                flag overrides it.

  [view]
    Each setting is the side that a switch in a panel header starts on,
    as in "diff = combined". The first value listed is the one it starts
    on without the setting.
`+viewHelp()+`
  [lsp "go"]
    command     the command that starts the language server for a language.
                Without this setting, gitj runs no server for the language.
                The README lists the commands that gitj is tested with.
                The languages are:
`+lspHelp())
		fmt.Fprint(flag.CommandLine.Output(), keyHelp)
	}
	flag.Parse()
	// An argument that names a directory is the repository. Any other
	// argument is a revision.
	path := "."
	var revs []string
	for _, arg := range flag.Args() {
		if info, err := os.Stat(arg); err == nil && info.IsDir() {
			path = arg
		} else {
			revs = append(revs, arg)
		}
	}
	// temp is the directory of a repository that exists only for this
	// run. Every way out removes it, and the temporary files of the
	// repository.
	temp := ""
	var r *repo.Repo
	exit := func(code int) {
		servers.stop()
		if r != nil {
			r.Close()
		}
		if temp != "" {
			os.RemoveAll(temp)
		}
		os.Exit(code)
	}
	fail := func(err error) {
		fmt.Fprintln(os.Stderr, "gitj:", err)
		exit(1)
	}
	// A merge request is named by the flag, by a URL, by a number after
	// ! or #, or by a number that is not a commit. takeRef makes the first
	// argument that is one the merge request.
	ref := *mrFlag
	takeRef := func(is func(arg string) bool) {
		if i := slices.IndexFunc(revs, is); ref == "" && i >= 0 {
			ref = revs[i]
			revs = slices.Delete(revs, i, i+1)
		}
	}
	takeRef(func(arg string) bool { return strings.Contains(arg, "://") })
	var err error
	r, err = repo.Open(path)
	if err != nil && strings.Contains(ref, "://") {
		// A URL says where the merge request is, so it needs no repository
		// to be at hand. It is fetched into a temporary one.
		fmt.Fprintf(os.Stderr, "gitj: %s is not a repository, using a temporary one\n", path)
		temp, r, err = tempRepo()
	}
	if err != nil {
		fail(err)
	}
	// A mistake in the config file is reported before anything is loaded.
	conf := forge.LoadConfig(configPaths(r.Path())...)
	if err := new(App).setView(conf); err != nil {
		fail(err)
	}
	limit, err := historyLimit(conf, *limitFlag)
	if err != nil {
		fail(err)
	}
	if err := servers.configure(conf); err != nil {
		fail(err)
	}
	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		<-interrupt
		exit(1)
	}()
	takeRef(func(arg string) bool {
		digits := strings.Trim(arg, "0123456789") == ""
		return strings.HasPrefix(arg, "!") || strings.HasPrefix(arg, "#") || digits && !r.Resolves(arg)
	})
	for _, arg := range revs {
		if !r.Resolves(arg) {
			fail(fmt.Errorf("%s is neither a directory nor a revision of the repository", arg))
		}
	}
	// The history starts at the merge request, or else at the first
	// revision. The other revisions add their history.
	rev := ""
	if ref == "" && len(revs) > 0 {
		rev, revs = revs[0], revs[1:]
	}
	var (
		f  forge.Forge
		mr *forge.Review
	)
	if ref != "" {
		fmt.Fprintf(os.Stderr, "gitj: loading %s\n", ref)
		if f, mr, err = openReview(r, conf, ref, temp != ""); err != nil {
			fail(err)
		}
		rev = mr.Head
	}
	// The desktop finds the icon of the window through this name, which
	// is that of the installed desktop entry.
	app.ID = "gitj"
	go func() {
		w := new(app.Window)
		w.Option(app.Title("gitj"), app.Size(1600, 1000))
		a, err := newApp(w, r, conf, limit, *all, rev, revs, f, mr)
		if err == nil {
			err = a.run()
		}
		if err != nil {
			fail(err)
		}
		exit(0)
	}()
	app.Main()
}

func (a *App) run() error {
	var ops op.Ops
	for {
		switch e := a.win.Event().(type) {
		case app.DestroyEvent:
			return e.Err
		case app.FrameEvent:
			gtx := app.NewContext(&ops, e)
			a.Layout(gtx)
			e.Frame(gtx.Ops)
		}
	}
}
