package diff

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

// wfn is a function of a world, by the ids of its old lines.
type wfn struct {
	ids   []int   // every line, from the comment to the closing brace
	stmts [][]int // the top-level statements
	sep   int     // the blank line after it, or -1
	gone  bool    // moved away or deleted
	used  bool    // an edit touched it
}

// world is a scenario made of files of functions, with the edits applied
// to it so far.
type world struct {
	*scen
	g          *gen
	fns        [][]wfn
	contiguous bool
}

func newWorld(r *rand.Rand, nfiles int) *world {
	w := &world{scen: &scen{wildOld: map[int]bool{}}, g: newGen(r)}
	clone := []float64{0, 0, 0.3}[r.Intn(3)]
	if *truthNoClone {
		clone = 0
	}
	var all []gfn
	for f := range nfiles {
		w.files = append(w.files, &gfile{})
		w.fns = append(w.fns, nil)
		w.addOld(f, fmt.Sprintf("package p%d", f))
		w.addOld(f, "")
		n := 5 + r.Intn(5)
		for i := range n {
			var fn gfn
			switch {
			case len(all) > 0 && r.Float64() < clone:
				fn = w.g.cloneFn(all[r.Intn(len(all))])
			case r.Intn(5) < 3:
				fn = w.g.fn(5, 20)
			default:
				fn = w.g.fn(10, 80)
			}
			all = append(all, fn)
			x := wfn{sep: -1}
			for _, l := range fn.head {
				x.ids = append(x.ids, w.addOld(f, l))
			}
			for _, st := range fn.stmts {
				var ids []int
				for _, l := range st {
					ids = append(ids, w.addOld(f, l))
				}
				x.stmts = append(x.stmts, ids)
				x.ids = append(x.ids, ids...)
			}
			for _, l := range fn.tail {
				x.ids = append(x.ids, w.addOld(f, l))
			}
			if i < n-1 {
				x.sep = w.addOld(f, "")
			}
			w.fns[f] = append(w.fns[f], x)
		}
	}
	return w
}

// cloneFn copies a function under a new name with a few words changed, as
// copied and adapted code looks.
func (g *gen) cloneFn(f gfn) gfn {
	c := g.fn(5, 5)
	name := strings.Fields(c.head[0])[1]
	old := strings.Fields(f.head[0])[1]
	out := gfn{tail: f.tail}
	for _, l := range f.head {
		out.head = append(out.head, strings.ReplaceAll(l, old, name))
	}
	for _, st := range f.stmts {
		st = append([]string{}, st...)
		for i := range st {
			if g.r.Intn(8) == 0 {
				st[i], _, _ = g.editWord(st[i])
			}
		}
		out.stmts = append(out.stmts, st)
	}
	return out
}

// editable reports whether a line has enough words that it still pairs
// with itself after one of them changed.
func editable(l string) bool {
	n := 0
	for _, t := range tokens(l) {
		if w := l[t.Start:t.End]; runeClass(rune(w[0])) == 1 && !keywords[strings.ToLower(w)] {
			n++
		}
	}
	return n >= 3
}

// editWord replaces one word of the line by a word that occurs nowhere
// else, and returns the new line, the new word and whether it could.
func (g *gen) editWord(l string) (string, string, bool) {
	if !editable(l) {
		return l, "", false
	}
	var cands []token
	for _, t := range tokens(l) {
		if w := l[t.Start:t.End]; runeClass(rune(w[0])) == 1 && !keywords[strings.ToLower(w)] {
			cands = append(cands, t)
		}
	}
	t := cands[g.r.Intn(len(cands))]
	word := g.fresh()
	return l[:t.Start] + word + l[t.End:], word, true
}

// pickFn returns a random function of file f, or of any file when f is
// negative, that no edit touched and that ok accepts.
func (w *world) pickFn(f int, ok func(f, i int) bool) (int, int, bool) {
	var cands [][2]int
	for ff := range w.fns {
		for i, x := range w.fns[ff] {
			if (f < 0 || f == ff) && !x.used && !x.gone && (ok == nil || ok(ff, i)) {
				cands = append(cands, [2]int{ff, i})
			}
		}
	}
	if len(cands) == 0 {
		return 0, 0, false
	}
	c := cands[w.g.r.Intn(len(cands))]
	return c[0], c[1], true
}

// take removes function i of file f, with one blank line beside it, from
// the new version.
func (w *world) take(f, i int) (lines, blank []nline) {
	x := &w.fns[f][i]
	lines = w.cut(f, x.ids)
	if x.sep >= 0 {
		blank = w.cut(f, []int{x.sep})
	} else if i > 0 {
		blank = w.cut(f, []int{w.fns[f][i-1].sep})
	}
	x.gone, x.used = true, true
	return lines, blank
}

// place puts lines before function k of file f, or at the end of the file
// when k is the number of its functions.
func (w *world) place(f, k int, lines []nline) {
	blank := []nline{{text: "", src: -1}}
	if k == len(w.fns[f]) {
		w.put(f, -1, append(blank, lines...))
		return
	}
	w.put(f, w.fns[f][k].ids[0], append(lines, blank...))
}

type moveOpts struct {
	across bool // to another file
	edits  int  // lines to edit in the moved function
	indent bool // wrap the function in a block
	swap   bool // move the function after it too, and put it first
}

func (w *world) opMove(o moveOpts) bool {
	r := w.g.r
	f, i, ok := w.pickFn(-1, func(f, i int) bool {
		if n := len(w.fns[f][i].ids); n < 10 || n > 80 {
			return false
		}
		return !o.swap || i+1 < len(w.fns[f]) && !w.fns[f][i+1].used
	})
	if !ok {
		return false
	}
	n := 1
	if o.swap {
		n = 2
	}
	tf := f
	if o.across {
		if len(w.fns) < 2 {
			return false
		}
		tf = (f + 1 + r.Intn(len(w.fns)-1)) % len(w.fns)
	}
	var dests []int
	for k := 0; k <= len(w.fns[tf]); k++ {
		if tf == f && k >= i && k <= i+n {
			continue
		}
		// The functions on both sides of the new place stay where they are.
		if k < len(w.fns[tf]) && w.fns[tf][k].gone || k > 0 && w.fns[tf][k-1].gone {
			continue
		}
		dests = append(dests, k)
	}
	if len(dests) == 0 {
		return false
	}
	k := dests[r.Intn(len(dests))]
	var blocks [][]nline
	var movedIDs []int
	for x := i; x < i+n; x++ {
		movedIDs = append(movedIDs, w.fns[f][x].ids...)
		lines, _ := w.take(f, x)
		for l := range lines {
			lines[l].moved = true
		}
		for e := 0; e < o.edits; e++ {
			for range 50 {
				l := &lines[r.Intn(len(lines))]
				if text, word, ok := w.g.editWord(l.text); ok && !l.edited {
					l.text, l.word, l.edited = text, word, true
					break
				}
			}
		}
		if o.indent {
			by := []string{"  ", "    ", "    ", "        "}[r.Intn(4)]
			for l := range lines {
				if lines[l].text != "" {
					lines[l].text, lines[l].indented = by+lines[l].text, true
				}
			}
			open := fmt.Sprintf([]string{"namespace %s {", "class %s {", "impl %s {"}[r.Intn(3)], w.g.fresh())
			lines = append(append([]nline{{text: open, src: -1}}, lines...), nline{text: "}", src: -1})
		}
		blocks = append(blocks, lines)
	}
	if tf == f {
		g := guard{moved: movedIDs}
		lo, hi := i+n, k
		if k < i {
			lo, hi = k, i
		}
		for x := lo; x < hi; x++ {
			g.jumped = append(g.jumped, w.fns[f][x].ids...)
		}
		w.guards = append(w.guards, g)
	}
	for b := range blocks {
		// Each block goes before the one placed earlier, which swaps them.
		if b == 0 {
			w.place(tf, k, blocks[b])
		} else {
			at := w.pos(tf, blocks[0][0].src)
			if o.indent {
				at = w.pos(tf, blocks[0][1].src) - 1
			}
			w.files[tf].new = append(w.files[tf].new[:at:at], append(append(blocks[b], nline{text: "", src: -1}), w.files[tf].new[at:]...)...)
		}
	}
	return true
}

// opExchange makes two functions with others between them trade places.
func (w *world) opExchange() bool {
	r := w.g.r
	size := func(f, i int) bool { n := len(w.fns[f][i].ids); return n >= 10 && n <= 80 }
	f, i, ok := w.pickFn(-1, func(f, i int) bool {
		return size(f, i) && i+2 < len(w.fns[f]) && !w.fns[f][i+1].gone
	})
	if !ok {
		return false
	}
	var others []int
	for j := i + 2; j < len(w.fns[f]); j++ {
		if x := w.fns[f][j]; size(f, j) && !x.used && !x.gone && !w.fns[f][j-1].gone && (j+1 == len(w.fns[f]) || !w.fns[f][j+1].gone) {
			others = append(others, j)
		}
	}
	if len(others) == 0 {
		return false
	}
	j := others[r.Intn(len(others))]
	var mid []int
	for x := i + 1; x < j; x++ {
		mid = append(mid, w.fns[f][x].ids...)
	}
	w.guards = append(w.guards, guard{w.fns[f][i].ids, mid}, guard{w.fns[f][j].ids, mid})
	first, _ := w.take(f, i)
	second, _ := w.take(f, j)
	for _, lines := range [][]nline{first, second} {
		for l := range lines {
			lines[l].moved = true
		}
	}
	w.place(f, i+1, second)
	w.place(f, j+1, first)
	return true
}

// opMoveReplace moves a function to another file and writes a new
// function where it was.
func (w *world) opMoveReplace() bool {
	if len(w.fns) < 2 {
		return false
	}
	f, i, ok := w.pickFn(-1, func(f, i int) bool {
		n := len(w.fns[f][i].ids)
		return n >= 10 && n <= 80 && i+1 < len(w.fns[f]) && !w.fns[f][i+1].gone
	})
	if !ok {
		return false
	}
	tf := (f + 1 + w.g.r.Intn(len(w.fns)-1)) % len(w.fns)
	var dests []int
	for k := 0; k <= len(w.fns[tf]); k++ {
		if !(k < len(w.fns[tf]) && w.fns[tf][k].gone || k > 0 && w.fns[tf][k-1].gone) {
			dests = append(dests, k)
		}
	}
	if len(dests) == 0 {
		return false
	}
	lines, _ := w.take(f, i)
	for l := range lines {
		lines[l].moved = true
	}
	w.place(tf, dests[w.g.r.Intn(len(dests))], lines)
	var fresh []nline
	fn := w.g.fn(5, 40)
	for _, l := range fn.head {
		fresh = append(fresh, nline{text: l, src: -1})
	}
	for _, st := range fn.stmts {
		for _, l := range st {
			fresh = append(fresh, nline{text: l, src: -1})
		}
	}
	for _, l := range fn.tail {
		fresh = append(fresh, nline{text: l, src: -1})
	}
	w.place(f, i+1, fresh)
	return true
}

// between reports whether function i of file f has a function on each
// side that is still in place.
func (w *world) between(f, i int) bool {
	return i > 0 && i < len(w.fns[f])-1 && !w.fns[f][i-1].gone && !w.fns[f][i+1].gone
}

func (w *world) opDeleteFn() bool {
	f, i, ok := w.pickFn(-1, w.between)
	if !ok {
		return false
	}
	w.take(f, i)
	return true
}

func (w *world) opInsertFn() bool {
	f := w.g.r.Intn(len(w.fns))
	var dests []int
	for k := 1; k < len(w.fns[f]); k++ {
		if !w.fns[f][k].gone && !w.fns[f][k-1].gone {
			dests = append(dests, k)
		}
	}
	if len(dests) == 0 {
		return false
	}
	var lines []nline
	fn := w.g.fn(5, 40)
	for _, l := range fn.head {
		lines = append(lines, nline{text: l, src: -1})
	}
	for _, st := range fn.stmts {
		for _, l := range st {
			lines = append(lines, nline{text: l, src: -1})
		}
	}
	for _, l := range fn.tail {
		lines = append(lines, nline{text: l, src: -1})
	}
	w.place(f, dests[w.g.r.Intn(len(dests))], lines)
	return true
}

// opReplaceBody replaces the statements of a long function by a few new
// ones. The lines of both bodies are wild: a line of the new body may
// equal one of the old body, so that the true edit is not known by line.
func (w *world) opReplaceBody() bool {
	f, i, ok := w.pickFn(-1, func(f, i int) bool { return len(w.fns[f][i].ids) >= 15 })
	if !ok {
		return false
	}
	x := &w.fns[f][i]
	x.used = true
	var body []int
	for _, st := range x.stmts {
		body = append(body, st...)
	}
	at := w.pos(f, body[0])
	w.cut(f, body)
	for _, id := range body {
		w.wildOld[id] = true
	}
	var lines []nline
	for len(lines) == 0 || len(lines) < len(body)/4 && w.g.r.Intn(2) == 0 {
		for _, l := range w.g.stmt(1) {
			lines = append(lines, nline{text: l, src: -1, wild: true})
		}
	}
	if len(lines)*2 > len(body) {
		return false
	}
	w.files[f].new = append(w.files[f].new[:at:at], append(lines, w.files[f].new[at:]...)...)
	w.contiguous = true
	return true
}

// opReindent wraps some statements of a function in a block.
func (w *world) opReindent() bool {
	r := w.g.r
	f, i, ok := w.pickFn(-1, func(f, i int) bool { return len(w.fns[f][i].stmts) >= 2 })
	if !ok {
		return false
	}
	x := &w.fns[f][i]
	a := r.Intn(len(x.stmts))
	b := a + r.Intn(len(x.stmts)-a)
	text := func(id int) string { return w.files[f].new[w.pos(f, id)].text }
	for a < b && text(x.stmts[a][0]) == "" {
		a++
	}
	for a < b && text(x.stmts[b][0]) == "" {
		b--
	}
	if text(x.stmts[a][0]) == "" {
		return false
	}
	x.used = true
	lo, hi := w.pos(f, x.stmts[a][0]), w.pos(f, x.stmts[b][len(x.stmts[b])-1])
	lines := w.files[f].new
	for p := lo; p <= hi; p++ {
		if lines[p].text != "" {
			lines[p].text, lines[p].indented = "    "+lines[p].text, true
		}
	}
	wrap := [][2]string{
		{fmt.Sprintf("    if %s != nil {", w.g.fresh()), "    }"},
		{fmt.Sprintf("    for _, %s := range %s {", w.g.fresh(), w.g.v()), "    }"},
		{"    func() {", "    }()"},
	}[r.Intn(3)]
	out := append([]nline{}, lines[:lo]...)
	out = append(out, nline{text: wrap[0], src: -1})
	out = append(out, lines[lo:hi+1]...)
	// The braces that end the block look like the line that closes the
	// wrapper. Which of them is the new one is a matter of taste.
	for p := len(out) - 1; p > lo && weight(out[p].text) == 0; p-- {
		out[p].wild = true
		w.wildOld[out[p].src] = true
	}
	out = append(out, nline{text: wrap[1], src: -1, wild: true})
	w.files[f].new = append(out, lines[hi+1:]...)
	return true
}

// opEditAdjacent changes one word in each of some adjacent lines.
func (w *world) opEditAdjacent() bool {
	r := w.g.r
	type run struct{ f, at, n int }
	var runs []run
	f, i, ok := w.pickFn(-1, nil)
	if !ok {
		return false
	}
	x := &w.fns[f][i]
	lo, hi := w.pos(f, x.ids[0]), w.pos(f, x.ids[len(x.ids)-1])
	lines := w.files[f].new
	for p := lo; p <= hi; p++ {
		n := 0
		for p+n <= hi && editable(lines[p+n].text) {
			n++
		}
		if n >= 2 {
			runs = append(runs, run{f, p, n})
		}
		p += n
	}
	if len(runs) == 0 {
		return false
	}
	x.used = true
	c := runs[r.Intn(len(runs))]
	n := 2 + r.Intn(min(c.n-1, 4))
	at := c.at + r.Intn(c.n-n+1)
	for p := at; p < at+n; p++ {
		lines[p].text, lines[p].word, _ = w.g.editWord(lines[p].text)
		lines[p].edited = true
	}
	return true
}

func (w *world) tcase() *tcase { return &tcase{s: w.scen, contiguous: w.contiguous} }

// one builds a scenario with a single edit.
func one(nfiles int, op func(w *world) bool) func(r *rand.Rand) *tcase {
	return func(r *rand.Rand) *tcase {
		w := newWorld(r, nfiles)
		if !op(w) {
			return nil
		}
		return w.tcase()
	}
}

var truthOps = []struct {
	name   string
	nfiles int
	op     func(w *world) bool
}{
	{"MoveWithin", 1, func(w *world) bool { return w.opMove(moveOpts{}) }},
	{"MoveAcross", 2, func(w *world) bool { return w.opMove(moveOpts{across: true}) }},
	{"MoveWithinEdit", 1, func(w *world) bool { return w.opMove(moveOpts{edits: 1 + w.g.r.Intn(2)}) }},
	{"MoveAcrossEdit", 2, func(w *world) bool { return w.opMove(moveOpts{across: true, edits: 1 + w.g.r.Intn(2)}) }},
	{"MoveWithinIndent", 1, func(w *world) bool { return w.opMove(moveOpts{indent: true}) }},
	{"MoveAcrossIndent", 2, func(w *world) bool { return w.opMove(moveOpts{across: true, indent: true}) }},
	{"MoveWithinSwap", 1, func(w *world) bool { return w.opMove(moveOpts{swap: true}) }},
	{"MoveAcrossSwap", 2, func(w *world) bool { return w.opMove(moveOpts{across: true, swap: true}) }},
	{"Exchange", 1, (*world).opExchange},
	{"MoveAcrossAndReplace", 2, (*world).opMoveReplace},
	{"ReplaceBody", 1, (*world).opReplaceBody},
	{"DeleteFn", 1, (*world).opDeleteFn},
	{"InsertFn", 1, (*world).opInsertFn},
	{"Reindent", 1, (*world).opReindent},
	{"EditAdjacent", 1, (*world).opEditAdjacent},
}

func TestTruth(t *testing.T) {
	for _, c := range truthOps {
		t.Run(c.name, func(t *testing.T) { runTruth(t, one(c.nfiles, c.op)) })
	}
}

// combo builds a scenario with two or three edits to different functions.
// With sound, it uses only the edits that are shown right on their own.
func combo(sound bool) func(r *rand.Rand) *tcase {
	return func(r *rand.Rand) *tcase {
		w := newWorld(r, 1+r.Intn(3))
		n := 2 + r.Intn(2)
		for done := 0; done < n; {
			c := truthOps[r.Intn(len(truthOps))]
			if c.nfiles > len(w.fns) || sound && unsoundOps[c.name] {
				continue
			}
			if !c.op(w) {
				return nil
			}
			done++
		}
		return w.tcase()
	}
}

// unsoundOps names the single edits that TestTruth reports wrong results
// for.
var unsoundOps = map[string]bool{
	"MoveWithinEdit": true, "MoveAcrossEdit": true, "Exchange": true, "MoveAcrossAndReplace": true, "ReplaceBody": true,
}

func TestTruthCombined(t *testing.T) { runTruth(t, combo(false)) }

// TestTruthCombinedSound shows what goes wrong only when edits meet.
func TestTruthCombinedSound(t *testing.T) { runTruth(t, combo(true)) }

// interfere moves a function from file 0 to file 1 while another place
// deletes or adds lines equal to some of its lines. where is the file of
// that place, add says that the lines are added, and perm is the order of
// the three files in the call.
func interfere(where int, add bool, perm [3]int) func(r *rand.Rand) *tcase {
	return func(r *rand.Rand) *tcase {
		w := newWorld(r, 3)
		f, i, ok := w.pickFn(0, func(f, i int) bool { n := len(w.fns[f][i].ids); return n >= 10 && n <= 80 })
		if !ok {
			return nil
		}
		ids := w.fns[f][i].ids
		lines, _ := w.take(f, i)
		for l := range lines {
			lines[l].moved = true
		}
		var dests []int
		for k := 0; k <= len(w.fns[1]); k++ {
			dests = append(dests, k)
		}
		w.place(1, dests[r.Intn(len(dests))], lines)

		// The copied lines go into a function that stays in place.
		n := 1 + r.Intn(3)
		at := r.Intn(len(ids) - n + 1)
		var copied []string
		for _, l := range lines[at : at+n] {
			copied = append(copied, l.text)
		}
		if strings.TrimSpace(copied[0]) == "" || strings.TrimSpace(copied[n-1]) == "" {
			return nil
		}
		_, hi, ok := w.pickFn(where, nil)
		if !ok {
			return nil
		}
		host := w.fns[where][hi]
		anchor := host.ids[2+r.Intn(len(host.ids)-2)]
		// A copy that could slide along equal lines has no single true place.
		var oldAt int
		old := w.files[where].old
		for p, l := range old {
			if l.id == anchor {
				oldAt = p
			}
		}
		trim := strings.TrimSpace
		if trim(old[oldAt].text) == trim(copied[0]) || trim(old[oldAt-1].text) == trim(copied[n-1]) {
			return nil
		}
		for p := 0; p < n; p++ {
			if add {
				w.files[where].new = append(w.files[where].new, nline{})
				q := w.pos(where, anchor)
				copy(w.files[where].new[q+1:], w.files[where].new[q:])
				w.files[where].new[q] = nline{text: copied[p], src: -1}
			} else {
				id := w.nextID
				w.nextID++
				w.files[where].old = append(w.files[where].old, oline{})
				copy(w.files[where].old[oldAt+p+1:], w.files[where].old[oldAt+p:])
				w.files[where].old[oldAt+p] = oline{id, copied[p]}
			}
		}
		s := *w.scen
		s.files = []*gfile{w.files[perm[0]], w.files[perm[1]], w.files[perm[2]]}
		return &tcase{s: &s}
	}
}

func TestTruthInterference(t *testing.T) {
	perms := [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	for where, name := range []string{"InSource", "InDest", "InThird"} {
		for _, add := range []bool{false, true} {
			for _, perm := range perms {
				kind := "Deletes"
				if add {
					kind = "Adds"
				}
				t.Run(fmt.Sprintf("%s%s/%v", name, kind, perm), func(t *testing.T) {
					runTruth(t, interfere(where, add, perm))
				})
			}
		}
	}
}
