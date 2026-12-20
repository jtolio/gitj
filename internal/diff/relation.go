package diff

import (
	"cmp"
	"slices"
)

// Files diffs every file. It fills in the rows of each, and finds the
// lines that moved within a file or between the files. It follows four
// rules:
//
//  1. Lines are compared without their indentation. The evidence that two
//     equal lines are one line is the number of their letters and digits.
//     For two different lines it is the weight of the words that they have
//     in common, if that is at least half of their words. Otherwise they
//     are not one line.
//  2. In place, the lines of a file are matched in order. Between the lines
//     that the alignment of the exact lines and the alignment of the lines
//     without indentation agree on, the one with more evidence holds.
//  3. A block of equal lines elsewhere is a move, the block with the most
//     evidence first, if it has more evidence than the matches that it
//     takes the place of. The lines that are then left between matched
//     neighbors are paired by their evidence, in order. Where two pairings
//     want one line, the pair with more evidence holds.
//  4. A line without letters or digits is no evidence. It is matched only
//     at an end of a run of unmatched lines, so that it never decides
//     where the lines around it go.
//
// The rows of a file follow from the matches of its lines.
func Files(files []*File) {
	r := &relation{files: files}
	for _, file := range files {
		r.oldKey, r.newKey = append(r.oldKey, trimAll(file.Old)), append(r.newKey, trimAll(file.New))
		r.to, r.from = append(r.to, make([]*Move, len(file.Old))), append(r.from, make([]*Move, len(file.New)))
		r.moved = append(r.moved, make([]bool, len(file.Old)))
	}
	for f := range files {
		r.alignInPlace(f)
	}
	r.alignLeftovers()
	r.moveBlocks()
	r.pairLeftovers()
	r.matchWeak()
	for f, file := range files {
		file.Rows = r.rows(f)
		file.Added, file.Removed = 0, 0
		for _, row := range file.Rows {
			if row.Kind == Insert || row.Kind == Change {
				file.Added++
			}
			if row.Kind == Delete || row.Kind == Change {
				file.Removed++
			}
		}
	}
}

// relation holds which old line is which new line, across all files.
type relation struct {
	files []*File
	// oldKey and newKey hold the lines without their indentation, by file.
	oldKey, newKey [][]string
	// to holds the new line that each old line is matched with, and from
	// the old line of each new line. A line without a match has nil. moved
	// flags the old lines whose match is not in place. The matches in
	// place of a file are in the same order on both sides.
	to, from [][]*Move
	moved    [][]bool
}

// link matches old line o of file f with new line w of file g. The
// matches that the two lines had are given up.
func (r *relation) link(f, o, g, w int, moved bool) {
	r.unlink(f, o)
	if m := r.from[g][w]; m != nil {
		r.unlink(m.File, m.Line)
	}
	r.to[f][o], r.from[g][w], r.moved[f][o] = &Move{g, w}, &Move{f, o}, moved
}

func (r *relation) unlink(f, o int) {
	if m := r.to[f][o]; m != nil {
		r.to[f][o], r.from[m.File][m.Line], r.moved[f][o] = nil, nil, false
	}
}

// inPlace returns the new line that old line o of file f is in place, or
// -1.
func (r *relation) inPlace(f, o int) int {
	if m := r.to[f][o]; m != nil && !r.moved[f][o] {
		return m.Line
	}
	return -1
}

// movedIn reports whether new line w of file g moved there.
func (r *relation) movedIn(g, w int) bool {
	m := r.from[g][w]
	return m != nil && r.moved[m.File][m.Line]
}

// alignInPlace matches the lines of file f that stayed in place.
func (r *relation) alignInPlace(f int) {
	file, key := r.files[f], r.oldKey[f]
	exact, loose := lineDiff(file.Old, file.New), lineDiff(key, r.newKey[f])
	evidence := func(m match, lo, hi int) int {
		n := 0
		for i := lo; i < hi; i++ {
			if m.oldTo[i] >= 0 {
				n += weight(key[i])
			}
		}
		return n
	}
	// Both alignments keep the order of the lines, so the lines between
	// two that they agree on can take their matches from either.
	for lo := 0; lo <= len(key); {
		hi := lo
		for hi < len(key) && (exact.oldTo[hi] < 0 || exact.oldTo[hi] != loose.oldTo[hi]) {
			hi++
		}
		m := exact
		if evidence(loose, lo, hi) > evidence(exact, lo, hi) {
			m = loose
		}
		for i := lo; i < min(hi+1, len(key)); i++ {
			if m.oldTo[i] >= 0 {
				r.link(f, i, f, m.oldTo[i], false)
			}
		}
		lo = hi + 1
	}
	// The matches without letters or digits at the ends of a run of
	// matches are no evidence, and which of several equal lines they chose
	// is chance. Their lines are matched again at the end, as the fourth
	// rule says.
	for i := 0; i < len(key); {
		j := i
		for j < len(key) && r.to[f][i] != nil && r.to[f][j] != nil && r.to[f][j].Line == r.to[f][i].Line+j-i {
			j++
		}
		lo, hi := i, j
		for lo < j && weight(key[lo]) == 0 {
			lo++
		}
		for hi > lo && weight(key[hi-1]) == 0 {
			hi--
		}
		for k := i; k < j; k++ {
			if k < lo || k >= hi {
				r.unlink(f, k)
			}
		}
		i = max(j, i+1)
	}
}

// alignLeftovers matches, in place and in order, the equal lines with
// letters or digits that are left between the matches in place. The line
// diff counts lines, so it may have matched a line without any where a
// line with some could be matched.
func (r *relation) alignLeftovers() {
	for _, g := range r.gapsInPlace() {
		heavy := func(lines []int, keys []string) (at []int, text []string) {
			for _, l := range lines {
				if weight(keys[l]) > 0 {
					at, text = append(at, l), append(text, keys[l])
				}
			}
			return at, text
		}
		old, oldText := heavy(g.old, r.oldKey[g.oldFile])
		new, newText := heavy(g.new, r.newKey[g.newFile])
		for i, j := range lineDiff(oldText, newText).oldTo {
			if j >= 0 {
				r.link(g.oldFile, old[i], g.newFile, new[j], false)
			}
		}
	}
}

// moveBlocks matches the blocks of equal lines that are not in place.
func (r *relation) moveBlocks() {
	type loc struct{ file, line int }
	index := map[string][]loc{} // the unmatched new lines by their text
	for g, keys := range r.newKey {
		for w, key := range keys {
			if r.from[g][w] == nil && key != "" {
				index[key] = append(index[key], loc{g, w})
			}
		}
	}
	// block describes the lines that old line i of file f and the lines
	// from c on have in common: back lines before them and n lines from
	// them on. gain is the evidence of the lines that have no match, less
	// the evidence of the matches that the block takes the place of, and
	// total the evidence of all of its lines.
	//
	// The block starts and ends at a line that has no match on either side,
	// so that it does not take the lines around a moved block that are
	// equal at both of its places and matched there. Before and after
	// those, it takes the lines without letters or digits, which are no
	// evidence for the match that they have.
	type block struct {
		to                   loc
		back, n, gain, total int
	}
	measure := func(f, i int, c loc) block {
		b := block{to: c}
		gain, loss, total := 0, 0, 0
		same := func(o, w int) (key string, ok bool) {
			if o < 0 || w < 0 || o >= len(r.oldKey[f]) || w >= len(r.newKey[c.file]) {
				return "", false
			}
			key = r.oldKey[f][o]
			t := r.to[f][o]
			inPlace := t != nil && t.File == c.file && t.Line == w
			return key, key == r.newKey[c.file][w] && !r.moved[f][o] && !r.movedIn(c.file, w) && !inPlace
		}
		for k := 0; ; k++ {
			o, w := i+k, c.line+k
			key, ok := same(o, w)
			if !ok {
				break
			}
			matched := 0
			if r.to[f][o] != nil {
				matched++
			}
			if r.from[c.file][w] != nil {
				matched++
			}
			if matched > 0 && k == 0 {
				break
			}
			if matched == 0 {
				gain += weight(key)
			}
			loss += matched * weight(key)
			total += weight(key)
			if (matched == 0 || weight(key) == 0) && (gain > loss || loss == 0) {
				b.n, b.gain, b.total = k+1, gain-loss, total
			}
		}
		// A blank line belongs to neither of the blocks that it is between.
		for b.n > 0 && r.oldKey[f][i+b.n-1] == "" {
			b.n--
		}
		for b.n > 0 {
			key, ok := same(i-b.back-1, c.line-b.back-1)
			if !ok || key == "" || weight(key) > 0 {
				break
			}
			b.back++
		}
		return b
	}
	// best returns the block at old line i of file f with the most
	// evidence, and whether it is a move. Of two with the same evidence
	// it is the one in the same file, and then the nearer one.
	best := func(f, i int) (block, bool) {
		var b block
		// A line without letters or digits starts no block. A block takes
		// those before its first line with some.
		cands := index[r.oldKey[f][i]]
		if r.to[f][i] != nil || len(cands) == 0 || len(cands) > maxMoveCandidates || weight(r.oldKey[f][i]) == 0 {
			return b, false
		}
		rank := func(b block) []int {
			far := 1
			if b.to.file == f {
				far = 0
			}
			return []int{-b.gain, far, max(b.to.line-i, i-b.to.line)}
		}
		for _, c := range cands {
			if m := measure(f, i, c); m.n > 0 && (b.n == 0 || slices.Compare(rank(m), rank(b)) < 0) {
				b = m
			}
		}
		return b, b.total >= minMoveWeight
	}
	claim := func(f, i int) int {
		b, ok := best(f, i)
		if !ok {
			return 0
		}
		for k := -b.back; k < b.n; k++ {
			r.link(f, i+k, b.to.file, b.to.line+k, true)
		}
		return b.n
	}
	type start struct{ file, line, gain int }
	var starts []start
	for f, keys := range r.oldKey {
		for i := 0; i < len(keys); i++ {
			if b, ok := best(f, i); ok {
				starts = append(starts, start{f, i, b.gain})
				i += b.n - 1
			}
		}
	}
	slices.SortStableFunc(starts, func(a, b start) int { return b.gain - a.gain })
	for _, s := range starts {
		claim(s.file, s.line)
	}
	// A block that lost a part of its new place to one with more
	// evidence may still have lines to match.
	for f, keys := range r.oldKey {
		for i := 0; i < len(keys); i++ {
			i += max(claim(f, i), 1) - 1
		}
	}
}

// gap is a run of unmatched old lines of one file and a run of unmatched
// new lines of one file that are between the same matched neighbors, or
// beside the two ends of a moved block.
type gap struct {
	oldFile, newFile int
	old, new         []int
	// moved says that the gap is beside a moved block, and before that
	// its lines are before the block.
	moved, before bool
}

// gapsInPlace returns, for each file, the unmatched lines between its
// lines that are matched in place.
func (r *relation) gapsInPlace() []gap {
	var gaps []gap
	for f := range r.files {
		g := gap{oldFile: f, newFile: f}
		next := 0 // the first new line after the last match
		flush := func(end int) {
			for w := next; w < end; w++ {
				if r.from[f][w] == nil {
					g.new = append(g.new, w)
				}
			}
			if len(g.old) > 0 && len(g.new) > 0 {
				gaps = append(gaps, g)
			}
			g.old, g.new = nil, nil
		}
		for o := range r.to[f] {
			if w := r.inPlace(f, o); w >= 0 {
				flush(w)
				next = w + 1
			} else if r.to[f][o] == nil {
				g.old = append(g.old, o)
			}
		}
		flush(len(r.from[f]))
	}
	return gaps
}

// gapsBesideMoves returns the unmatched lines directly before and after
// each moved block, at its old place and at its new place.
func (r *relation) gapsBesideMoves() []gap {
	var gaps []gap
	for f := range r.files {
		for o, m := range r.to[f] {
			if m == nil || !r.moved[f][o] {
				continue
			}
			for _, dir := range [2]int{-1, 1} {
				// The block goes on in this direction if the next line
				// moved to the next line.
				if n := o + dir; n >= 0 && n < len(r.to[f]) && r.moved[f][n] && *r.to[f][n] == (Move{m.File, m.Line + dir}) {
					continue
				}
				g := gap{oldFile: f, newFile: m.File, moved: true, before: dir < 0}
				for n := o + dir; n >= 0 && n < len(r.to[f]) && r.to[f][n] == nil; n += dir {
					g.old = append(g.old, n)
				}
				for n := m.Line + dir; n >= 0 && n < len(r.from[m.File]) && r.from[m.File][n] == nil; n += dir {
					g.new = append(g.new, n)
				}
				if dir < 0 {
					slices.Reverse(g.old)
					slices.Reverse(g.new)
				}
				if len(g.old) > 0 && len(g.new) > 0 {
					gaps = append(gaps, g)
				}
			}
		}
	}
	return gaps
}

// pairLeftovers pairs the unmatched lines that are one line with an edit.
func (r *relation) pairLeftovers() {
	type pair struct {
		gap      gap
		old, new int
		evidence float64
	}
	var pairs []pair
	for _, g := range append(r.gapsInPlace(), r.gapsBesideMoves()...) {
		old, new := make([]string, len(g.old)), make([]string, len(g.new))
		for i, o := range g.old {
			old[i] = r.oldKey[g.oldFile][o]
		}
		for i, w := range g.new {
			new[i] = r.newKey[g.newFile][w]
		}
		for _, p := range pairLines(old, new) {
			pairs = append(pairs, pair{g, g.old[p[0]], g.new[p[1]], evidence(old[p[0]], new[p[1]])})
		}
	}
	// A pair in place holds against a pair beside a move with the same
	// evidence. The pairs of one gap are in order, so those of them that
	// hold are too.
	slices.SortStableFunc(pairs, func(a, b pair) int {
		if c := cmp.Compare(b.evidence, a.evidence); c != 0 {
			return c
		}
		if a.gap.moved != b.gap.moved {
			if b.gap.moved {
				return -1
			}
			return 1
		}
		return 0
	})
	for _, p := range pairs {
		if r.to[p.gap.oldFile][p.old] == nil && r.from[p.gap.newFile][p.new] == nil {
			r.link(p.gap.oldFile, p.old, p.gap.newFile, p.new, p.gap.moved)
		}
	}
}

// evidence returns the weight of the words that two lines have in common,
// in their order unless the lines have too many words to compare so.
func evidence(a, b string) float64 {
	x, total := words(a)
	y, _ := words(b)
	switch {
	case a == b:
		return total
	case len(x)*len(y) > maxWordCells:
		return unorderedWeight(x, y)
	}
	return commonWeight(x, y)
}

// matchWeak matches the lines without letters or digits that are equal
// and at the ends of the runs of unmatched lines.
func (r *relation) matchWeak() {
	// weak reports whether old line o and new line w of a gap are one line
	// without letters or digits: the same line if exact, and otherwise
	// the same but for its indentation.
	weak := func(g gap, o, w int, exact bool) bool {
		key := r.oldKey[g.oldFile][o]
		same := !exact || r.files[g.oldFile].Old[o] == r.files[g.newFile].New[w]
		return same && weight(key) == 0 && key == r.newKey[g.newFile][w]
	}
	for _, g := range r.gapsInPlace() {
		old, new := g.old, g.new
		// take matches the lines at the given ends of the two runs, if
		// they are one line, and takes them off the runs.
		take := func(oldEnd, newEnd int, exact bool) bool {
			if len(old) == 0 || len(new) == 0 {
				return false
			}
			i, j := oldEnd*(len(old)-1), newEnd*(len(new)-1)
			if !weak(g, old[i], new[j], exact) {
				return false
			}
			r.link(g.oldFile, old[i], g.newFile, new[j], false)
			old, new = slices.Delete(slices.Clone(old), i, i+1), slices.Delete(slices.Clone(new), j, j+1)
			return true
		}
		// The first lines of both runs are at an end, and so are the last
		// lines of both. A line that kept its indentation goes first.
		for take(0, 0, true) || take(1, 1, true) || take(0, 0, false) || take(1, 1, false) {
		}
		// The last deleted line and the first inserted line are at an end
		// too, and so are the first deleted and the last inserted. Between
		// such a pair, no line of the other runs is left to match.
		_ = take(1, 0, true) || take(0, 1, true) || take(1, 0, false) || take(0, 1, false)
	}
	// Beside a moved block, the end is the one at the block.
	for _, g := range r.gapsBesideMoves() {
		old, new := g.old, g.new
		for len(old) > 0 && len(new) > 0 {
			o, w := old[0], new[0]
			if g.before {
				o, w = old[len(old)-1], new[len(new)-1]
			}
			if !weak(g, o, w, false) || r.to[g.oldFile][o] != nil || r.from[g.newFile][w] != nil {
				break
			}
			r.link(g.oldFile, o, g.newFile, w, true)
			if g.before {
				old, new = old[:len(old)-1], new[:len(new)-1]
			} else {
				old, new = old[1:], new[1:]
			}
		}
	}
}

// rows returns the rows of file f: a row for each of its lines that is in
// place, and between those the other old lines and then the other new
// lines.
func (r *relation) rows(f int) []Row {
	file := r.files[f]
	var rows []Row
	o, w := 0, 0 // the first lines without a row
	gap := func(oldEnd, newEnd int) {
		dels := func() {
			for ; o < oldEnd; o++ {
				row := Row{Kind: Delete, Old: o, New: -1, MovedTo: r.to[f][o]}
				if m := row.MovedTo; m != nil {
					row.OldMarks, _ = r.editMarks(f, o, m.File, m.Line)
				}
				rows = append(rows, row)
			}
		}
		// The lines inserted under an edited line continue its edit. They
		// come before the deleted lines, which may be many.
		if len(rows) > 0 && rows[len(rows)-1].Kind == Change {
			defer dels()
		} else {
			dels()
		}
		for ; w < newEnd; w++ {
			row := Row{Kind: Insert, Old: -1, New: w, MovedFrom: r.from[f][w]}
			if m := row.MovedFrom; m != nil {
				_, row.NewMarks = r.editMarks(m.File, m.Line, f, w)
			}
			rows = append(rows, row)
		}
	}
	for i := range file.Old {
		j := r.inPlace(f, i)
		if j < 0 {
			continue
		}
		gap(i, j)
		row := Row{Kind: Context, Old: i, New: j}
		old, new := file.Old[i], file.New[j]
		switch indent, was := len(new)-len(r.newKey[f][j]), len(old)-len(r.oldKey[f][i]); {
		case old == new:
		case r.oldKey[f][i] != r.newKey[f][j]:
			row.Kind = Change
			row.OldMarks, row.NewMarks = wordMarks(old, new)
		case was > indent:
			// Only the indentation changed. The side with more of it
			// has the surplus marked.
			row.Kind, row.OldMarks = Change, []Mark{{indent, was}}
		case was < indent:
			row.Kind, row.NewMarks = Change, []Mark{{was, indent}}
		default:
			// The indentation has other characters of the same length.
			row.Kind, row.OldMarks, row.NewMarks = Change, []Mark{{0, was}}, []Mark{{0, indent}}
		}
		rows = append(rows, row)
		o, w = i+1, j+1
	}
	gap(len(file.Old), len(file.New))
	return rows
}

// editMarks returns the changed words of a line that was edited while it
// moved, counted from the start of each line. A line that changed in
// nothing but its indentation has none.
func (r *relation) editMarks(f, o, g, w int) (old, new []Mark) {
	a, b := r.oldKey[f][o], r.newKey[g][w]
	if a == b {
		return nil, nil
	}
	old, new = wordMarks(a, b)
	shift(old, len(r.files[f].Old[o])-len(a))
	shift(new, len(r.files[g].New[w])-len(b))
	return old, new
}
