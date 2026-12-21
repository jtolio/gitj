package main

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"strings"
	"unicode/utf8"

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

// textRow is a list row of the file panel that holds text other than
// code: a line of a comment thread, of a commit message, or of the
// description of a merge request.
type textRow struct {
	segs []textSeg
	// card is set for a row of a comment thread. The rows of a thread
	// together are drawn as one bordered box, set off from the code.
	// top and bottom mark its first and last row. rule marks an empty
	// row that separates two comments with a line through its middle.
	card              bool
	top, bottom, rule bool
	bar               color.NRGBA // marker at the left edge of the box, or zero
}

// textSeg is a run of text in one color. A segment with an action is a
// link that runs the action on a click.
type textSeg struct {
	text   string
	col    color.NRGBA
	action func()
}

func (r *textRow) String() string {
	var b strings.Builder
	for _, s := range r.segs {
		b.WriteString(s.text)
	}
	return b.String()
}

func row(segs ...textSeg) *textRow { return &textRow{segs: segs} }

func seg(text string, col color.NRGBA) textSeg { return textSeg{text: text, col: col} }

func link(text string, action func()) textSeg {
	return textSeg{text: text, col: colAccent, action: action}
}

var (
	colThread       = rgb(0x2c313c)
	colThreadBorder = rgb(0x5a6377)
	colThreadRule   = rgb(0x3d4453)
	colForge        = rgb(0xff9e64)
	colDraft        = rgb(0xe2c08d)
)

// wrap breaks text into lines of at most cols characters, at spaces
// where it can. Line breaks of the text are kept.
func wrap(text string, cols int) []string {
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(strings.TrimRight(text, "\n"), "\r", ""), "\n") {
		line = strings.ReplaceAll(line, "\t", "    ")
		for utf8.RuneCountInString(line) > cols {
			runes := []rune(line)
			cut := cols
			for i := cols; i > cols/2; i-- {
				if runes[i] == ' ' {
					cut = i
					break
				}
			}
			out = append(out, string(runes[:cut]))
			line = strings.TrimLeft(string(runes[cut:]), " ")
		}
		out = append(out, line)
	}
	return out
}

// drawTextRow draws a text row across the whole width of the list. Its
// text starts where code starts, so that a selection can run through
// text rows and code rows alike.
func (a *App) drawTextRow(gtx C, vi, width int, r *textRow) {
	f := &a.file
	adv, h := a.cell.advance, a.cell.height
	defer clip.Rect{Max: image.Pt(width, h)}.Push(gtx.Ops).Pop()
	x0 := int(f.codeX(f.cols(), adv))
	if r.card {
		// The box starts left of the text and stops short of the edge.
		left, right, line := x0-int(2*adv), width-int(2*adv), gtx.Dp(1)
		fillRect(gtx, image.Rect(left, 0, right, h), colThread)
		fillRect(gtx, image.Rect(left, 0, left+line, h), colThreadBorder)
		fillRect(gtx, image.Rect(right-line, 0, right, h), colThreadBorder)
		if r.top {
			fillRect(gtx, image.Rect(left, 0, right, line), colThreadBorder)
		}
		if r.rule {
			fillRect(gtx, image.Rect(left+line, h/2, right-line, h/2+line), colThreadRule)
		}
		if r.bottom {
			fillRect(gtx, image.Rect(left, h-line, right, h), colThreadBorder)
		}
		if r.bar.A != 0 {
			fillRect(gtx, image.Rect(left+line, 0, left+line+gtx.Dp(3), h), r.bar)
		}
	}
	defer op.Offset(image.Pt(x0-f.scrollX, 0)).Push(gtx.Ops).Pop()
	if from, to, ok := f.selectedCols(vi, -1); ok {
		end := utf8.RuneCountInString(r.String()) + 1
		if from, to = min(from, end), min(to, end); to > from {
			fillRect(gtx, image.Rect(int(float32(from)*adv), 0, int(float32(to)*adv), h), colTextSelected)
		}
	}
	text := r.String()
	for _, m := range f.match.marks(text) {
		from, to := utf8.RuneCountInString(text[:m.Start]), utf8.RuneCountInString(text[:m.End])
		fillRect(gtx, image.Rect(int(float32(from)*adv), 0, int(float32(to)*adv), h), colFound)
	}
	col := 0
	for j, s := range r.segs {
		n := utf8.RuneCountInString(s.text)
		x := float32(col) * adv
		if s.action == nil {
			a.drawText(gtx, x, s.text, s.col)
		} else {
			stack := op.Offset(image.Pt(int(x), 0)).Push(gtx.Ops)
			f.click(gtx, vi, clickAction+j).Layout(gtx, func(gtx C) D {
				pointer.CursorPointer.Add(gtx.Ops)
				a.drawText(gtx, 0, s.text, s.col)
				return D{Size: image.Pt(int(float32(n)*adv), h)}
			})
			stack.Pop()
		}
		col += n
	}
}

// cols returns the number of line number columns that code rows have.
func (f *filePanel) cols() int {
	if f.plain || f.split {
		return 1
	}
	return 2
}

// fileThreads returns the threads on a changed file of the review, keyed
// by side and line counted from 0.
func (a *App) fileThreads(change int) map[[2]int][]placed {
	threads := map[[2]int][]placed{}
	for _, p := range a.rev.placed[change] {
		k := [2]int{p.side, p.line}
		threads[k] = append(threads[k], p)
	}
	return threads
}

// rowThreads returns the threads attached to the lines that a list row
// shows.
func (f *filePanel) rowThreads(v vrow) []placed {
	// A wrapped line carries its threads below its last row.
	if len(f.threads) == 0 || v.fold > 0 || v.text != nil || v.more {
		return nil
	}
	var out []placed
	if v.new >= 0 {
		out = f.threads[[2]int{sideNew, f.rows[v.new].New}]
	}
	if v.old >= 0 && f.rows[v.old].Kind != diff.Context {
		out = append(out[:len(out):len(out)], f.threads[[2]int{sideOld, f.rows[v.old].Old}]...)
	}
	return out
}

// placedRows renders a thread at its line in the diff on screen. A
// thread that was written on another diff says so, and links there.
func (a *App) placedRows(p placed, cols int) []*textRow {
	if a.rev.native(a.mr, p.thread) {
		return a.threadRows(p.thread, cols)
	}
	from, _, _ := origin(a.mr, p.thread)
	lead := []textSeg{seg("written on "+from, colModified)}
	if !p.exact {
		lead = append(lead, seg(", and the line has changed since", colModified))
	}
	if a.canGoTo(p.thread) {
		lead = append(lead, seg("    ", colDim), link("go there", func() { a.goToThread(p.thread) }))
	}
	return a.threadRows(p.thread, cols, lead...)
}

// threadRows renders a thread as text rows of the given width. lead, if
// given, is a line above the first comment.
func (a *App) threadRows(t *forge.Thread, cols int, lead ...textSeg) []*textRow {
	var rows []*textRow
	bar := colForge
	add := func(segs ...textSeg) {
		rows = append(rows, &textRow{segs: segs, card: true, bar: bar})
	}
	if len(lead) > 0 {
		add(lead...)
		add()
		rows[1].rule = true
	}
	// boxed closes the box and puts an empty row above and below it.
	boxed := func() []*textRow {
		rows[0].top, rows[len(rows)-1].bottom = true, true
		return append(append([]*textRow{{}}, rows...), &textRow{})
	}
	var notes []*forge.Note
	for _, n := range t.Notes {
		if !n.System {
			notes = append(notes, n)
		}
	}
	if len(notes) == 0 {
		return nil
	}
	if t.Resolved && !a.threadOpen[t.ID] {
		first := wrap(notes[0].Body, max(cols-40, 20))[0]
		add(seg("✓ resolved  ", colAdded), seg(notes[0].Author.Name+": ", colDim), seg(first, colDim),
			seg(fmt.Sprintf("  (%d)  ", len(notes)), colDim),
			link("show", func() { a.threadOpen[t.ID] = true; a.redrawThreads() }))
		return boxed()
	}
	for i, n := range notes {
		bar = colForge
		if n.Draft {
			bar = colDraft
		}
		head := []textSeg{seg(n.Author.Name, rgb(0xffffff))}
		if i == 0 {
			if an := t.Anchor; an != nil && (an.StartNewLine > 0 || an.StartOldLine > 0) {
				from, to := an.StartNewLine, an.NewLine
				if from == 0 {
					from, to = an.StartOldLine, an.OldLine
				}
				head = append(head, seg(fmt.Sprintf("  lines %d to %d", from, to), colDim))
			}
		}
		if !n.Created.IsZero() {
			head = append(head, seg("  "+n.Created.Local().Format("2006-01-02 15:04"), colDim))
		}
		if n.Draft {
			head = append(head, seg("  draft, not published", colDraft))
		}
		if n.Mine {
			head = append(head, seg("    ", colDim), link("edit", func() { a.editNote(t, n) }), seg("  ", colDim))
			if a.confirmDelete == n {
				head = append(head, link("really delete?", func() { a.deleteNote(t, n) }))
			} else {
				head = append(head, link("delete", func() { a.confirmDelete = n; a.redrawThreads() }))
			}
		}
		if i > 0 {
			add()
			rows[len(rows)-1].rule = true
		}
		add(head...)
		for _, line := range wrap(n.Body, cols-2) {
			add(seg("  "+line, colFg))
		}
	}
	bar = colForge
	var foot []textSeg
	if t.ID != "" {
		foot = append(foot, link("reply", func() { a.replyTo(t) }))
		if t.Resolvable {
			label := "resolve"
			if t.Resolved {
				label = "reopen"
			}
			foot = append(foot, seg("    ", colDim), link(label, func() {
				a.forgeDo("Updating thread", func(ctx context.Context) error { return a.forge.Resolve(ctx, t, !t.Resolved) })
			}))
		}
		if t.Resolved {
			foot = append(foot, seg("    ", colDim), link("hide", func() { delete(a.threadOpen, t.ID); a.redrawThreads() }))
		}
		add()
		rows[len(rows)-1].rule = true
		add(foot...)
	}
	return boxed()
}

// redrawThreads rebuilds the rows of the file panel in place.
func (a *App) redrawThreads() {
	f := &a.file
	if f.info {
		f.rebuild()
		return
	}
	r, side := f.top()
	f.rebuild()
	f.scrollTo(f.find(r, side))
}

// infoRows renders what the first tree entry shows: the merge request
// when the review is of all its commits, otherwise the reviewed commits.
func (a *App) infoRows(cols int) []*textRow {
	var rows []*textRow
	add := func(segs ...textSeg) { rows = append(rows, row(segs...)) }
	field := func(label, value string, more ...textSeg) {
		add(append([]textSeg{seg(fmt.Sprintf("%-11s", label), colDim), seg(value, colFg)}, more...)...)
	}
	heading := func(text string, more ...textSeg) {
		add()
		add(append([]textSeg{seg(text+"  ", colAccent)}, more...)...)
	}
	if a.rev.scope == scopeReview {
		mr := a.mr
		add(seg(mr.Kind+" "+mr.ID, colForge), seg("  "+mr.State, colAdded))
		for _, line := range wrap(mr.Title, cols) {
			add(seg(line, rgb(0xffffff)))
		}
		add()
		field("Author:", fmt.Sprintf("%s (@%s)", mr.Author.Name, mr.Author.Username))
		field("Branches:", mr.Source+" into "+mr.Target)
		field("Link:", mr.URL)
		var names []string
		for _, u := range mr.Approvers {
			names = append(names, u.Name)
		}
		approved := "nobody yet"
		if len(names) > 0 {
			approved = strings.Join(names, ", ")
		}
		field("Approved:", approved)
		if n := mr.Drafts(); n > 0 {
			field("Drafts:", fmt.Sprintf("%d not published    ", n), link("submit review", a.submitReview))
		}
		add()
		for _, line := range wrap(mr.Description, cols-4) {
			add(seg("    "+line, colFg))
		}

		heading("Comments", link("add a comment", func() { a.commentOn(forge.Target{}, "Comment on "+mr.ID) }))
		var activity []*forge.Note
		for _, t := range mr.Threads {
			if t.Anchor == nil {
				if t.Notes[0].System {
					activity = append(activity, t.Notes[0])
				} else {
					rows = append(rows, a.threadRows(t, cols)...)
				}
			}
		}
		// Threads on a line that the files do not show are listed here
		// with the place they were written on.
		first := true
		for _, t := range mr.Threads {
			an := t.Anchor
			if an == nil || a.rev.placed == nil || a.rev.isPlaced(t) {
				continue
			}
			if first {
				heading("Comments on lines that the current version no longer has")
				first = false
			}
			from, _, _ := origin(mr, t)
			where := an.NewPath
			if line := max(an.NewLine, an.OldLine); line > 0 {
				where = fmt.Sprintf("%s:%d", where, line)
			}
			lead := []textSeg{seg(where+", written on "+from+"    ", colModified)}
			if a.canGoTo(t) {
				lead = append(lead, link("go there", func() { a.goToThread(t) }))
			}
			rows = append(rows, a.threadRows(t, cols, lead...)...)
		}
		if len(activity) > 0 {
			heading("Activity")
			for _, n := range activity {
				text := wrap(n.Body, max(cols-40, 20))[0]
				add(seg(n.Created.Local().Format("2006-01-02 15:04")+"  ", colDim), seg(n.Author.Name+" ", colDim), seg(text, colDim))
			}
		}
		return rows
	}

	// An earlier version, or two selections compared, start with a note
	// on what the diff shows.
	if title := a.rev.title(a.mr); title != "" {
		add(seg(title, colForge))
		if a.rev.compared != "" {
			// The note says which of the two comparisons is shown, and
			// points to the switch between them.
			var note string
			switch {
			case a.rev.from == a.rev.to && !a.rev.rebased:
				note = "The two selections end at the same commit on the same base, so there is nothing to show. " +
					"Select other commits to compare them with the ones that are marked with a bar."
			case a.rev.from == a.rev.to:
				note = "The two selections end at the same commit. Only the base that they start from differs, " +
					"so no file differs."
			case !a.rev.rebased:
				note = "The two selections have the same base, so the files show the difference between their heads."
			case a.rev.rebase != nil:
				note = "The two selections have different bases. The files show only what differs between their " +
					"own changes: the first one is shown as it would be on the base of the second. " +
					"The switch \"All changes\" in the header of the history shows the difference between the heads, " +
					"which includes the changes that the other base brought in."
			default:
				note = "The two selections have different bases. The files show the difference between " +
					"their heads, which includes the changes that the other base brought in. The switch \"Author's " +
					"changes\" in the header of the history leaves those out."
			}
			for _, line := range wrap(note, cols) {
				add(seg(line, colDim))
			}
		} else {
			for _, line := range wrap("The files show this earlier version as a whole, with the comments that were written on it.", cols) {
				add(seg(line, colDim))
			}
		}
		add()
	}
	// With no commit selected, the files are those of the tip of the
	// history, and nothing is compared.
	if len(a.rev.commits) == 0 && a.rev.title(a.mr) == "" {
		add(seg("No commit is selected.", colModified))
		add()
		for _, line := range wrap(fmt.Sprintf("The tree shows the files as they are at commit %s, the top of the history, "+
			"with no changes marked. Select a commit above to review what it changed, or several with shift.",
			a.rev.to.String()[:12]), cols) {
			add(seg(line, colFg))
		}
		return rows
	}
	const date = "2006-01-02 15:04:05 -0700"
	for i, hash := range a.rev.commits {
		d, err := a.repo.Detail(hash)
		if err != nil {
			add(seg(err.Error(), colDeleted))
			continue
		}
		if i > 0 {
			add()
		}
		row, ok := a.history.rowOf[hash]
		if ok && a.history.hist.Commits[row].Uncommitted {
			add(seg(strings.TrimSpace(d.Message), colModified))
			add()
			for _, line := range wrap("These changes are not committed. gitj shows them as a commit that it keeps outside of the "+
				"repository until it exits. \"Refresh\" reads them again.", cols) {
				add(seg(line, colFg))
			}
			continue
		}
		add(seg("commit "+d.Hash.String(), colModified))
		for _, p := range d.Parents {
			field("Parent:", p.String())
		}
		field("Author:", fmt.Sprintf("%s <%s>", d.Author.Name, d.Author.Email))
		field("Date:", d.Author.When.Format(date))
		field("Committer:", fmt.Sprintf("%s <%s>", d.Committer.Name, d.Committer.Email))
		field("Committed:", d.Committer.When.Format(date))
		// The branches and tags that point at the commit.
		if ok {
			var refs []string
			for _, ref := range a.history.hist.Commits[row].Refs {
				if ref.Kind != repo.RefForge {
					refs = append(refs, ref.Name)
				}
			}
			if len(refs) > 0 {
				field("Refs:", strings.Join(refs, ", "))
			}
		}
		add()
		for _, line := range diff.Lines(strings.TrimRight(d.Message, "\n")) {
			add(seg("    "+line, colFg))
		}
	}
	return rows
}

// composer is the box in which a comment is written.
type composer struct {
	title   string
	editor  widget.Editor
	labels  []string // one button each, before Cancel
	submit  func(body string, button int)
	buttons []widget.Clickable
	cancel  widget.Clickable
	focused bool
}

func (a *App) openComposer(title, text string, labels []string, submit func(body string, button int)) {
	c := &composer{title: title, labels: labels, submit: submit, buttons: make([]widget.Clickable, len(labels))}
	c.editor.SetText(text)
	a.compose = c
	a.focus = panelFile
}

// postComment opens the composer for a new comment, with a button for each
// way to post it that the forge has: as a draft, or at once. general says
// that the comment is on no line.
func (a *App) postComment(title, doing string, general bool, post func(ctx context.Context, body string, draft bool) error) {
	var labels []string
	var drafts []bool
	if lim := a.mr.Limits; !general || !lim.NoGeneralDrafts {
		labels, drafts = append(labels, "Add to review"), append(drafts, true)
	}
	if lim := a.mr.Limits; general || !lim.DraftsTogether || a.mr.Drafts() == 0 {
		labels, drafts = append(labels, "Post now"), append(drafts, false)
	}
	a.openComposer(title, "", labels, func(body string, button int) {
		a.forgeDo(doing, func(ctx context.Context) error { return post(ctx, body, drafts[button]) })
	})
}

// commentOn opens the composer for a new thread.
func (a *App) commentOn(t forge.Target, title string) {
	a.postComment(title, "Posting comment", t.OldPath == "" && t.NewPath == "", func(ctx context.Context, body string, draft bool) error {
		return a.forge.Comment(ctx, t, body, draft)
	})
}

func (a *App) replyTo(t *forge.Thread) {
	a.postComment("Reply to "+t.Notes[0].Author.Name, "Posting reply", false, func(ctx context.Context, body string, draft bool) error {
		return a.forge.Reply(ctx, t, body, draft)
	})
}

func (a *App) editNote(t *forge.Thread, n *forge.Note) {
	a.openComposer("Edit comment", n.Body, []string{"Save"}, func(body string, _ int) {
		a.forgeDo("Saving comment", func(ctx context.Context) error { return a.forge.Edit(ctx, t, n, body) })
	})
}

func (a *App) deleteNote(t *forge.Thread, n *forge.Note) {
	a.confirmDelete = nil
	a.forgeDo("Deleting comment", func(ctx context.Context) error { return a.forge.Delete(ctx, t, n) })
}

// toggleApproval approves the merge request, or takes the approval of
// the user back. It asks first, because others see an approval and may
// act on it.
func (a *App) toggleApproval() {
	approve := !a.mr.Approved
	if approve && a.mr.Limits.DraftsTogether && a.mr.Drafts() > 0 {
		a.submitReview()
		return
	}
	label, doing := "Approve "+a.mr.ID, "Approving"
	if !approve {
		label, doing = "Take back my approval of "+a.mr.ID, "Taking back the approval"
	}
	a.openMenu(
		menuItem{label, func(C) {
			a.forgeDo(doing, func(ctx context.Context) error { return a.forge.Approve(ctx, approve) })
		}},
		menuItem{"Cancel", func(C) {}},
	)
}

// submitReview asks before it publishes the drafts, because others are
// notified of them and they cannot be taken back. The drafts can be
// published with an approval.
func (a *App) submitReview() {
	n := a.mr.Drafts()
	if n == 0 {
		return
	}
	label := fmt.Sprintf("Publish %d draft comments", n)
	if n == 1 {
		label = "Publish 1 draft comment"
	}
	submit := func(approve bool) func(C) {
		return func(C) {
			a.forgeDo("Submitting review", func(ctx context.Context) error { return a.forge.Submit(ctx, approve) })
		}
	}
	items := []menuItem{{label, submit(false)}}
	if !a.mr.Approved {
		items = append(items, menuItem{label + " and approve " + a.mr.ID, submit(true)})
	}
	a.openMenu(append(items, menuItem{"Cancel", func(C) {}})...)
}

// layoutComposer draws the comment box below the file.
func (a *App) layoutComposer(gtx C) D {
	c := a.compose
	done := -1
	for i := range c.buttons {
		if c.buttons[i].Clicked(gtx) {
			done = i
		}
	}
	if a.submitKey {
		done, a.submitKey = 0, false
	}
	if body := strings.TrimSpace(c.editor.Text()); done >= 0 && body != "" {
		a.compose = nil
		c.submit(body, done)
		gtx.Execute(op.InvalidateCmd{})
	} else if c.cancel.Clicked(gtx) {
		a.compose = nil
		gtx.Execute(op.InvalidateCmd{})
	}
	if !c.focused {
		c.focused = true
		gtx.Execute(key.FocusCmd{Tag: &c.editor})
	}
	button := func(click *widget.Clickable, label string, primary bool) layout.FlexChild {
		return layout.Rigid(func(gtx C) D {
			return layout.Inset{Right: 8}.Layout(gtx, func(gtx C) D { return a.button(gtx, click, label, primary) })
		})
	}
	return layout.Background{}.Layout(gtx, fill(colPanelHead), func(gtx C) D {
		return layout.UniformInset(8).Layout(gtx, func(gtx C) D {
			return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
				layout.Rigid(a.label(c.title, colForge).Layout),
				layout.Rigid(func(gtx C) D {
					return layout.Inset{Top: 6, Bottom: 6}.Layout(gtx, func(gtx C) D {
						gtx.Constraints.Min.X = gtx.Constraints.Max.X
						gtx.Constraints.Min.Y = 7 * a.cell.height
						gtx.Constraints.Max.Y = 7 * a.cell.height
						return layout.Background{}.Layout(gtx, fill(colBg), func(gtx C) D {
							return layout.UniformInset(4).Layout(gtx, func(gtx C) D {
								e := material.Editor(a.th, &c.editor, "Write a comment. ctrl-Enter adds it, Escape cancels.")
								e.Font, e.Color, e.HintColor, e.SelectionColor = a.mono, colFg, colGutter, colSelected
								return e.Layout(gtx)
							})
						})
					})
				}),
				layout.Rigid(func(gtx C) D {
					children := make([]layout.FlexChild, 0, len(c.labels)+2)
					for i, label := range c.labels {
						children = append(children, button(&c.buttons[i], label, i == 0))
					}
					children = append(children, button(&c.cancel, "Cancel", false))
					if a.status != "" {
						children = append(children, layout.Rigid(a.label(a.status, colDim).Layout))
					}
					return layout.Flex{Alignment: layout.Middle}.Layout(gtx, children...)
				}),
			)
		})
	})
}

// commentTarget returns where a comment on the code at a list row would
// go, and a title for the composer. It reports false for a row or a view
// that cannot take comments.
func (a *App) commentTarget(vi, side int) (forge.Target, string, bool) {
	f := &a.file
	if a.forge == nil || a.rev == nil || !a.rev.commentable || !f.changed || vi < 0 || vi >= len(f.vrows) {
		return forge.Target{}, "", false
	}
	// lineOf returns the line of a list row on a side, counted from 1.
	lineOf := func(v vrow, new bool) int {
		switch {
		case v.fold > 0 || v.text != nil:
		case new && v.new >= 0:
			return f.rows[v.new].New + 1
		case !new && v.old >= 0:
			return f.rows[v.old].Old + 1
		}
		return 0
	}
	v := f.vrows[vi]
	new := side == sideNew || side < 0 && v.new >= 0
	t := forge.Target{Commit: a.rev.commit, OldPath: f.oldPath, NewPath: f.newPath, New: new, Line: lineOf(v, new)}
	if t.Line == 0 {
		return forge.Target{}, "", false
	}
	title := fmt.Sprintf("Comment on %s line %d", f.newPath, t.Line)
	// A selection that ends on this row and began on another makes the
	// comment cover those lines.
	if from, to := f.sel.bounds(); !f.sel.empty() && to.vi == vi && from.vi < vi {
		if start := lineOf(f.vrows[from.vi], new); start > 0 && start < t.Line {
			t.StartLine = start
			title = fmt.Sprintf("Comment on %s lines %d to %d", f.newPath, start, t.Line)
		}
	}
	if !new {
		title += " (old version)"
	}
	return t, title, true
}
