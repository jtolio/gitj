package main

import (
	"fmt"
	"image/color"
	"regexp"
	"strings"
	"unicode"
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
	"github.com/jtolio/gitj/internal/repo"
)

// findScope is where the find box looks for its text.
type findScope int

const (
	findMessages findScope = iota // the messages of the commits
	findAuthors                   // their authors, by name and address
	findPaths                     // the paths of the files that a commit changed
	findContent                   // the lines that a commit added or removed
	findTree                      // every file of the reviewed commit
	findFile                      // the open file, as the panel shows it
)

// findScopes holds the label of each scope, in the order of the menu.
var findScopes = [...]string{"Messages", "Authors", "Changed paths", "Changed content", "Open tree", "Open file"}

// commits reports whether the scope finds commits.
func (s findScope) commits() bool { return s <= findContent }

// git reports whether Git does the search, which takes time.
func (s findScope) git() bool { return s == findPaths || s == findContent || s == findTree }

// marksFile reports whether the text is content of files, which the file
// panel then marks.
func (s findScope) marksFile() bool { return s >= findContent }

var (
	colFound    = color.NRGBA{R: 0xe5, G: 0xc0, B: 0x40, A: 0x50}
	colFoundMap = rgb(0xe5c040)
)

// findMode is how the find box reads its text.
type findMode int

const (
	findFold   findMode = iota // as it is, whatever the case of the letters
	findExact                  // as it is
	findRegexp                 // as a regular expression
)

// findModes holds the label of each mode, in the order of the menu.
var findModes = [...]string{"Case insensitive", "Case sensitive", "Regex"}

// matcher finds a text in strings.
type matcher struct {
	text string // as typed, and empty without a search
	mode findMode
	// needle is the text to look for in a string, unless the text is a
	// regular expression. That is re, or err says what is wrong with it.
	needle string
	re     *regexp.Regexp
	err    error
}

func newMatcher(text string, mode findMode) matcher {
	m := matcher{text: text, mode: mode, needle: text}
	switch {
	case text == "":
	case mode == findFold:
		m.needle = lower(text)
	case mode == findRegexp:
		m.re, m.err = regexp.Compile(text)
	}
	return m
}

// pattern returns the text as Git searches for it.
func (m matcher) pattern() repo.Pattern {
	return repo.Pattern{Text: m.text, Fold: m.mode == findFold, Regexp: m.mode == findRegexp}
}

// lower returns s in lower case with every character at the offset that
// it has in s.
func lower(s string) string {
	l := strings.Map(func(r rune) rune {
		if l := unicode.ToLower(r); utf8.RuneLen(l) == utf8.RuneLen(r) {
			return l
		}
		return r
	}, s)
	if len(l) != len(s) {
		return s // text that is not UTF-8
	}
	return l
}

func (m matcher) in(s string) bool { return len(m.marks(s)) > 0 }

// marks returns where the text is in s, in bytes.
func (m matcher) marks(s string) []diff.Mark {
	var marks []diff.Mark
	switch {
	case m.text == "" || m.err != nil:
	case m.mode == findRegexp:
		for _, at := range m.re.FindAllStringIndex(s, -1) {
			if at[1] > at[0] {
				marks = append(marks, diff.Mark{Start: at[0], End: at[1]})
			}
		}
	default:
		if m.mode == findFold {
			s = lower(s)
		}
		for at := 0; ; {
			i := strings.Index(s[at:], m.needle)
			if i < 0 {
				break
			}
			marks = append(marks, diff.Mark{Start: at + i, End: at + i + len(m.needle)})
			at += i + len(m.needle)
		}
	}
	return marks
}

// findBar is the find box below the history, with its scope and mode.
// ctrl-F or / opens it, and Escape closes it.
type findBar struct {
	open                              bool
	editor                            widget.Editor
	scope                             findScope
	scopeClick, modeClick, prev, next widget.Clickable
	// focus asks the next frame to give the keyboard to the box. tag
	// receives the presses on the bar, and leave says that the pointer
	// went down somewhere, which ends the typing unless it was on the bar.
	focus, tag, leave bool

	match matcher // the text of the box
	// stale says that the text has changed since Git last searched for
	// it. Enter starts that search.
	stale bool
	// commits flags the commits that the search found. searched holds the
	// commits that Git has been asked about, and busy says that it is
	// being asked.
	commits  map[repo.Hash]bool
	searched map[repo.Hash]bool
	look     lookup
	busy     bool
}

// openFind shows the find box and gives it the keyboard.
func (a *App) openFind() {
	a.find.open, a.find.focus = true, true
}

// closeFind ends the search and hides the find box.
func (a *App) closeFind() {
	fb := &a.find
	fb.editor.SetText("")
	a.setFind("", fb.scope, fb.match.mode, false)
	fb.open = false
}

// setFind searches for another text, in another scope or in another
// mode. A search that Git does starts only with run, the others at once.
func (a *App) setFind(text string, scope findScope, mode findMode, run bool) {
	fb := &a.find
	if l := &fb.look; l.cancel != nil {
		l.cancel()
		l.gen++
	}
	fb.match, fb.scope = newMatcher(text, mode), scope
	fb.commits, fb.searched, fb.busy = nil, nil, false
	fb.stale = scope.git() && text != ""
	a.setFound(nil)
	a.file.match = matcher{}
	if scope.marksFile() {
		a.file.match = fb.match
	}
	a.file.search()
	if run || !fb.stale {
		a.runFind()
	}
}

// runFind searches for the text of the box.
func (a *App) runFind() {
	fb := &a.find
	fb.stale = false
	fb.commits, fb.searched = map[repo.Hash]bool{}, map[repo.Hash]bool{}
	a.findCommits()
	a.findInTree()
}

// findCommits flags the commits of the history that the search finds.
// Git is asked about the commits that it was not asked about before, so
// that a history that has grown is searched in full.
func (a *App) findCommits() {
	fb, h := &a.find, a.history.hist
	if fb.stale || fb.match.text == "" || fb.match.err != nil || !fb.scope.commits() || h == nil {
		return
	}
	if !fb.scope.git() {
		clear(fb.commits)
		for _, c := range h.Commits {
			text := c.Message
			if fb.scope == findAuthors {
				text = c.Author + " <" + c.Email + ">"
			}
			if fb.match.in(text) {
				fb.commits[c.Hash] = true
			}
		}
		return
	}
	if fb.busy {
		return // the search under way starts the next one
	}
	var todo []repo.Hash
	for _, c := range h.Commits {
		if !fb.searched[c.Hash] {
			todo = append(todo, c.Hash)
		}
	}
	if len(todo) == 0 {
		return
	}
	fb.busy = true
	ctx, post := a.start(&fb.look)
	m, paths := fb.match, fb.scope == findPaths
	go func() {
		var found []repo.Hash
		var err error
		if paths {
			found, err = a.repo.ChangingPaths(ctx, todo, m.in)
		} else {
			found, err = a.repo.ChangingLines(ctx, todo, m.pattern())
		}
		post(func() {
			fb.busy = false
			if err != nil {
				a.err = err
				return
			}
			for _, h := range todo {
				fb.searched[h] = true
			}
			for _, h := range found {
				fb.commits[h] = true
			}
			a.findCommits()
		})
	}()
}

// findInTree marks the files of the reviewed commit that hold the text.
func (a *App) findInTree() {
	fb := &a.find
	if fb.stale || fb.match.text == "" || fb.match.err != nil || fb.scope != findTree || a.rev == nil {
		return
	}
	fb.busy = true
	ctx, post := a.start(&fb.look)
	m, commit := fb.match, a.rev.to
	go func() {
		paths, err := a.repo.GrepFiles(ctx, commit, m.pattern())
		post(func() {
			fb.busy = false
			if err != nil {
				a.err = err
				return
			}
			a.setFound(paths)
		})
	}()
}

// setFound marks the files that a search of the tree found.
func (a *App) setFound(paths []string) {
	t := &a.tree
	if len(paths) == 0 && len(t.found) == 0 {
		return
	}
	t.found = make(map[string]bool, len(paths))
	for _, p := range paths {
		t.found[p] = true
	}
	t.mark()
	t.flatten()
	a.tree.reveal(a.file.path)
}

// findEnter is what Enter in the box does: it starts a search that Git
// does, and otherwise goes to the next match.
func (a *App) findEnter() {
	if a.find.stale {
		a.runFind()
		return
	}
	a.findStep(1)
}

// findStep goes to the next or the previous match: a commit, a file of
// the tree, or a line of the open file.
func (a *App) findStep(dir int) {
	fb, h := &a.find, &a.history
	switch {
	case fb.scope.commits():
		for i := h.cursor + dir; i >= 0 && i < len(h.hist.Commits); i += dir {
			if fb.commits[h.hist.Commits[i].Hash] {
				a.goToCommit(i)
				return
			}
		}
	case fb.scope == findTree:
		if a.nextFile(a.tree.foundPaths, dir) {
			a.file.nextFound(1)
		}
	default:
		a.file.nextFound(dir)
	}
}

// findStatus says what the search has found.
func (a *App) findStatus() string {
	fb, f := &a.find, &a.file
	plural := func(n int, what string) string {
		if n == 1 {
			return "1 " + what
		}
		return fmt.Sprintf("%d %ss", n, what)
	}
	status := ""
	switch {
	case fb.match.text == "":
		return ""
	case fb.match.err != nil:
		return fb.match.err.Error()
	case fb.stale:
		return "Enter searches"
	case fb.scope.commits():
		status = plural(len(fb.commits), "commit")
	case fb.scope == findTree:
		status = plural(len(a.tree.found), "file")
	default:
		status = plural(len(f.found), "line")
		if f.foundHidden > 0 {
			status += fmt.Sprintf(", %d more in folded lines", f.foundHidden)
		}
	}
	if fb.busy {
		status += ", searching…"
	}
	return status
}

// search lists the list rows that show the text of the find box, and
// counts the lines with it that folds hide.
func (f *filePanel) search() {
	f.found, f.foundHidden, f.foundAt = f.found[:0], 0, -1
	if f.match.text == "" {
		return
	}
	for vi, v := range f.vrows {
		switch {
		case v.part > 0:
		case v.text != nil:
			if f.match.in(v.text.String()) {
				f.found = append(f.found, vi)
			}
		case v.fold > 0:
			for _, r := range f.rows[v.old : v.old+v.fold] {
				if r.Old >= 0 && f.match.in(f.old[r.Old]) || r.Kind != diff.Context && r.New >= 0 && f.match.in(f.new[r.New]) {
					f.foundHidden++
				}
			}
		default:
			for side := range 2 {
				if text, ok := f.lineText(v, side); ok && f.match.in(text) {
					f.found = append(f.found, vi)
					break
				}
			}
		}
	}
}

// nextFound scrolls to the next or the previous row with the text of the
// find box, and marks its line. After the last row comes the first.
func (f *filePanel) nextFound(dir int) {
	if len(f.found) == 0 {
		return
	}
	// Without a match on screen that was gone to, the search starts at
	// the edge of the screen.
	p := f.list.Position
	from := f.foundAt
	if from < p.First || from >= p.First+p.Count {
		from = p.First - 1
		if dir < 0 {
			from = p.First + p.Count
		}
	}
	vi := f.found[0]
	if dir < 0 {
		vi = f.found[len(f.found)-1]
	}
	for k := range f.found {
		if dir < 0 {
			k = len(f.found) - 1 - k
		}
		if (f.found[k]-from)*dir > 0 {
			vi = f.found[k]
			break
		}
	}
	f.foundAt = vi
	f.scrollTo(vi - foldContext)
	v := f.vrows[vi]
	for side := range 2 {
		if text, ok := f.lineText(v, side); ok && v.text == nil && f.match.in(text) {
			r := f.rows[v.row(side)]
			line := [2]int{r.Old, r.New}[side]
			f.targetNew, f.targetLo, f.targetHi = side == sideNew, line, line+1
		}
	}
}

// layoutFind draws the find box: the text, the scope and the mode, the
// buttons that go to the matches, and what the search found.
func (a *App) layoutFind(gtx C) D {
	fb := &a.find
	e := &fb.editor
	e.SingleLine, e.Submit = true, true
	for {
		ev, ok := e.Update(gtx)
		if !ok {
			break
		}
		switch ev.(type) {
		case widget.ChangeEvent:
			a.setFind(e.Text(), fb.scope, fb.match.mode, false)
		case widget.SubmitEvent:
			a.findEnter()
		}
	}
	// A choice in a menu searches at once, and the box has the keyboard
	// again.
	choose := func(labels []string, set func(i int)) {
		items := make([]menuItem, len(labels))
		for i, label := range labels {
			items[i] = menuItem{label, func(C) {
				set(i)
				fb.focus = true
			}}
		}
		a.openMenu(items...)
	}
	if fb.scopeClick.Clicked(gtx) {
		choose(findScopes[:], func(i int) { a.setFind(e.Text(), findScope(i), fb.match.mode, true) })
	}
	if fb.modeClick.Clicked(gtx) {
		choose(findModes[:], func(i int) { a.setFind(e.Text(), fb.scope, findMode(i), true) })
	}
	if fb.next.Clicked(gtx) {
		a.findEnter()
	}
	if fb.prev.Clicked(gtx) {
		a.findStep(-1)
	}
	button := func(click *widget.Clickable, label string) layout.FlexChild {
		return layout.Rigid(func(gtx C) D {
			return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D { return a.button(gtx, click, label, false) })
		})
	}
	gtx.Constraints.Min.X = gtx.Constraints.Max.X
	rec := op.Record(gtx.Ops)
	d := layout.Background{}.Layout(gtx, fill(colPanelHead), func(gtx C) D {
		return layout.Inset{Left: 8, Right: 8, Top: 4, Bottom: 4}.Layout(gtx, func(gtx C) D {
			return layout.Flex{Alignment: layout.Middle}.Layout(gtx,
				layout.Rigid(a.label("Find", colDim).Layout),
				layout.Rigid(func(gtx C) D {
					box := material.Editor(a.th, e, "text to find")
					box.Font, box.Color, box.HintColor, box.SelectionColor = a.mono, colFg, colGutter, colSelected
					gtx.Constraints.Min.X = int(48*a.cell.advance) + gtx.Dp(8)
					gtx.Constraints.Max.X = gtx.Constraints.Min.X
					return layout.Inset{Left: 8}.Layout(gtx, func(gtx C) D {
						return layout.Background{}.Layout(gtx, fill(colBg), func(gtx C) D {
							return layout.Inset{Left: 4, Right: 4, Top: 1, Bottom: 1}.Layout(gtx, box.Layout)
						})
					})
				}),
				layout.Rigid(func(gtx C) D { return layout.Inset{Left: 8}.Layout(gtx, a.label("in", colDim).Layout) }),
				button(&fb.scopeClick, findScopes[fb.scope]+" ▾"),
				button(&fb.modeClick, findModes[fb.match.mode]+" ▾"),
				button(&fb.prev, "Previous"),
				button(&fb.next, "Next"),
				layout.Rigid(func(gtx C) D {
					return layout.Inset{Left: 12}.Layout(gtx, a.label(a.findStatus(), colDraft).Layout)
				}),
			)
		})
	})
	call := rec.Stop()
	area := clip.Rect{Max: d.Size}.Push(gtx.Ops)
	event.Op(gtx.Ops, &fb.tag)
	call.Add(gtx.Ops)
	area.Pop()
	for {
		if _, ok := gtx.Event(pointer.Filter{Target: &fb.tag, Kinds: pointer.Press}); !ok {
			break
		}
		fb.leave = false
	}
	if fb.leave {
		fb.leave = false
		if gtx.Focused(e) {
			gtx.Execute(key.FocusCmd{})
		}
	}
	// The box can take the keyboard only once it has been laid out, which
	// it has not been in the frame that opens it.
	if fb.focus {
		if gtx.Focused(e) {
			fb.focus = false
			e.SetCaret(0, e.Len())
		} else {
			gtx.Execute(key.FocusCmd{Tag: e})
		}
		gtx.Execute(op.InvalidateCmd{})
	}
	return d
}
