// Package diff compares file versions line by line, pairs edited lines,
// marks the words that changed inside them, and finds blocks of lines that
// moved within a file or between files.
package diff

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	zdiff "znkr.io/diff"
	"znkr.io/diff/textdiff"
)

type Kind uint8

const (
	Context Kind = iota // same line on both sides
	Delete              // line exists only on the old side
	Insert              // line exists only on the new side
	Change              // old line edited into the new line
)

// Mark is a byte range of a line.
type Mark struct{ Start, End int }

// Move points at the other end of a moved line.
type Move struct {
	File int // index into the slice passed to Files
	Line int // line number there, counted from 0
}

// Row is one row of a side-by-side diff.
type Row struct {
	Kind     Kind
	Old, New int // line numbers counted from 0, or -1 when the side is absent
	// OldMarks and NewMarks are the changed words of a Change row, or of
	// a line that was edited while it moved.
	OldMarks, NewMarks []Mark
	// MovedTo is set on a deleted line that reappears elsewhere, and
	// MovedFrom on the inserted line where it reappears. MovedTo points
	// into the new version of a file, MovedFrom into the old version.
	MovedTo, MovedFrom *Move
}

// File is one file to compare. Files fills in Rows, Added and Removed.
type File struct {
	Old, New       []string
	Rows           []Row
	Added, Removed int
}

// Lines splits text into lines without their terminators and expands tabs
// to spaces, so that byte offsets map to stable columns.
func Lines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	for i, l := range lines {
		l = strings.TrimSuffix(l, "\r")
		if strings.IndexByte(l, '\t') >= 0 {
			l = expandTabs(l)
		}
		lines[i] = l
	}
	return lines
}

// TabWidth is the distance between the columns that a tab moves to.
const TabWidth = 4

func expandTabs(s string) string {
	const width = TabWidth
	var b strings.Builder
	col := 0
	for i, r := range s {
		if r == '\t' {
			n := width - col%width
			b.WriteString("    "[:n])
			col += n
			continue
		}
		// The bytes are copied as they are, also where they are not
		// valid UTF-8.
		_, size := utf8.DecodeRuneInString(s[i:])
		b.WriteString(s[i : i+size])
		col++
	}
	return b.String()
}

// Engines holds the ways to diff files, by name. Each fills in the rows
// of every file as Files does.
var Engines = map[string]func(files []*File){
	"cases": Files,
}

// Files diffs every file. Moves are detected across all of them.
func Files(files []*File) {
	matches := make([]match, len(files))
	for i, f := range files {
		matches[i] = lineDiff(f.Old, f.New)
		realign(f.Old, f.New, matches[i])
	}
	movedTo, movedFrom := findMoves(files, matches)
	for i, f := range files {
		joinBlocks(f, matches[i])
		f.Rows = buildRows(f, matches[i], movedTo[i], movedFrom[i])
	}
	pairMoved(files, movedFrom)
	for _, f := range files {
		f.Added, f.Removed = 0, 0
		for _, r := range f.Rows {
			if r.Kind == Insert || r.Kind == Change {
				f.Added++
			}
			if r.Kind == Delete || r.Kind == Change {
				f.Removed++
			}
		}
	}
}

// match is the alignment of the lines of a file that stayed in place.
// oldTo holds, for each old line, the new line that it is, or -1 for a
// deleted line. newFrom is the inverse, with -1 for an inserted line. An
// aligned line is unchanged, or changed in its indentation only.
type match struct {
	oldTo, newFrom []int
}

// lineDiff aligns the lines of two versions. Where a change could sit in
// several equivalent places, such as an added function between two others,
// the indentation heuristic puts its boundaries where a reader expects.
func lineDiff(a, b []string) match {
	m := match{make([]int, len(a)), make([]int, len(b))}
	for i := range m.oldTo {
		m.oldTo[i] = -1
	}
	for j := range m.newFrom {
		m.newFrom[j] = -1
	}
	for _, e := range textdiff.Edits(joinLines(a), joinLines(b), textdiff.IndentHeuristic()) {
		if e.Op == zdiff.Match {
			m.oldTo[e.LineNoX], m.newFrom[e.LineNoY] = e.LineNoY, e.LineNoX
		}
	}
	return m
}

// realign aligns the lines of a block whose indentation changed, as when
// the code around it was removed, with the lines that they became.
//
// The line diff aligns equal lines only. In such a block it finds the few
// lines that happen to equal other lines of the block at their new
// indentation, and aligns those, which leaves the lines that they really
// became without a partner. So the lines are aligned a second time
// without their indentation. A run of lines that this pairs and the line
// diff did not replaces what the line diff aligned in its place, when it
// aligns more lines than it undoes. It does not replace the alignment of
// a line with letters or digits outside of the run, because a block that
// passed such a line has moved, which findMoves shows.
func realign(a, b []string, m match) {
	if !slices.Contains(m.oldTo, -1) || !slices.Contains(m.newFrom, -1) {
		return
	}
	loose := make([]int, len(a)) // the alignment without indentation
	for i := range loose {
		loose[i] = -1
	}
	for _, e := range textdiff.Edits(joinLines(trimAll(a)), joinLines(trimAll(b))) {
		if e.Op == zdiff.Match {
			loose[e.LineNoX] = e.LineNoY
		}
	}
	for i := 0; i < len(a); i++ {
		j := loose[i]
		if j < 0 || a[i] == b[j] {
			continue
		}
		// The run goes from this line, whose indentation changed, to the
		// last such line that follows without a gap.
		n := 1
		for k := 1; i+k < len(a) && loose[i+k] == j+k; k++ {
			if a[i+k] != b[j+k] {
				n = k + 1
			}
		}
		// undo lists the old lines whose alignment the run replaces:
		// those of its own lines, and those that cross it. moved says
		// that the run crosses a line with text.
		var undo []int
		gained, changed, moved := 0, 0, false
		for k := range n {
			if m.oldTo[i+k] != j+k {
				gained++
			}
			if a[i+k] != b[j+k] {
				changed += weight(a[i+k])
			}
			if p := m.oldTo[i+k]; p >= 0 && p != j+k {
				undo = append(undo, i+k)
			}
			if p := m.newFrom[j+k]; p >= 0 && p != i+k {
				undo = append(undo, p)
			}
		}
		for x := i - 1; x >= 0; x-- {
			if p := m.oldTo[x]; p >= 0 && p < j {
				break
			} else if p >= j+n {
				undo, moved = append(undo, x), moved || weight(a[x]) > 0
			}
		}
		for x := i + n; x < len(a); x++ {
			if p := m.oldTo[x]; p >= j+n {
				break
			} else if p >= 0 && p < j {
				undo, moved = append(undo, x), moved || weight(a[x]) > 0
			}
		}
		slices.Sort(undo)
		undo = slices.Compact(undo)
		// A run of little text does not undo what the line diff found.
		if !moved && gained > len(undo) && (len(undo) == 0 || changed >= minMoveWeight) {
			for _, x := range undo {
				m.newFrom[m.oldTo[x]], m.oldTo[x] = -1, -1
			}
			for k := range n {
				m.oldTo[i+k], m.newFrom[j+k] = j+k, i+k
			}
		}
		i += n - 1
	}
}

func joinLines(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

// maxJoinGap is the longest run of unchanged lines that joinBlocks removes.
const maxJoinGap = 3

// joinBlocks removes from the alignment the short runs of unchanged lines
// that separate two changes and hold no letters or digits, such as a lone
// brace or a blank line. Such lines say little about which change a line
// belongs to, and keeping them would stop a line above them from being
// paired with its edited version below them. Those of the lines that are
// beside a pair of edited lines afterwards, or at an end of the block of
// changes, are shown as unchanged again.
func joinBlocks(f *File, m match) {
	for i := 0; i < len(f.Old); i++ {
		if m.oldTo[i] < 0 {
			continue
		}
		// The run is old lines i up to j, aligned with new lines n up to n+j-i.
		n := m.oldTo[i]
		j := i + 1
		for j < len(f.Old) && m.oldTo[j] == n+j-i {
			j++
		}
		end := n + j - i
		before := i > 0 && m.oldTo[i-1] < 0 || n > 0 && m.newFrom[n-1] < 0
		after := j < len(f.Old) && m.oldTo[j] < 0 || end < len(f.New) && m.newFrom[end] < 0
		weak := j-i <= maxJoinGap
		for k := i; weak && k < j; k++ {
			weak = weight(f.Old[k]) == 0
		}
		if before && after && weak {
			for k := i; k < j; k++ {
				m.oldTo[k], m.newFrom[n+k-i] = -1, -1
			}
		}
		i = j - 1
	}
}

// A moved block must hold at least this many letters and digits, so that
// lone braces and blank lines do not count as moves.
const minMoveWeight = 20

// A line that was inserted in more places than this does not start a move.
const maxMoveCandidates = 64

// findMoves matches runs of deleted lines against runs of inserted lines
// with the same text, ignoring indentation. Both results are indexed by
// file and then by line.
//
// A line diff often aligns a line of a moved block with an equal line
// near its old or new place, such as a brace or a return statement, which
// would cut the block short. A move may therefore extend over aligned
// lines, as extent describes. It removes them from the alignment in
// matches, so that they count as deleted and inserted.
func findMoves(files []*File, matches []match) (movedTo, movedFrom [][]*Move) {
	type loc struct{ file, line int }
	oldKey := make([][]string, len(files))
	newKey := make([][]string, len(files))
	movedTo = make([][]*Move, len(files))
	movedFrom = make([][]*Move, len(files))
	index := map[string][]loc{}
	for f, file := range files {
		oldKey[f] = trimAll(file.Old)
		newKey[f] = trimAll(file.New)
		movedTo[f] = make([]*Move, len(file.Old))
		movedFrom[f] = make([]*Move, len(file.New))
		for j, from := range matches[f].newFrom {
			if key := newKey[f][j]; from < 0 && key != "" {
				index[key] = append(index[key], loc{f, j})
			}
		}
	}
	// extent returns the number of lines of the block that starts at old
	// line i of file f and at the candidate. The block starts at lines that
	// are aligned with nothing. It extends over equal lines that are
	// aligned with other lines, as a line diff aligns the lines that a
	// moved block has in common with what is near its old or new place,
	// while the lines of the block that are aligned with nothing weigh
	// more than the alignments that it takes the place of.
	extent := func(f, i int, c loc) int {
		// gain is the weight of the lines so far that are aligned with
		// nothing, and loss the weight of the alignments that the move
		// would take the place of.
		n, gain, loss := 0, 0, 0
		for k := 0; i+k < len(oldKey[f]) && c.line+k < len(newKey[c.file]); k++ {
			o, w := i+k, c.line+k
			key := oldKey[f][o]
			if key != newKey[c.file][w] || movedTo[f][o] != nil || movedFrom[c.file][w] != nil {
				break
			}
			if f == c.file && matches[f].oldTo[o] == w {
				break // the line is in place
			}
			aligned := 0
			if matches[f].oldTo[o] >= 0 {
				aligned++
			}
			if matches[c.file].newFrom[w] >= 0 {
				aligned++
			}
			if aligned > 0 && k == 0 {
				break
			}
			if aligned == 0 {
				gain += weight(key)
			}
			loss += aligned * weight(key)
			// The block ends at a line that is aligned with nothing, or
			// that has no letters or digits.
			if (aligned == 0 || weight(key) == 0) && (gain > loss || loss == 0) {
				n = k + 1
			}
		}
		for n > 0 && oldKey[f][i+n-1] == "" {
			n--
		}
		return n
	}
	// block returns the longest unclaimed block that starts at old line i
	// of file f and reappears somewhere, and whether it is a move.
	block := func(f, i int) (best loc, n int, ok bool) {
		cands := index[oldKey[f][i]]
		if matches[f].oldTo[i] >= 0 || len(cands) == 0 || len(cands) > maxMoveCandidates {
			return best, 0, false
		}
		for _, c := range cands {
			if e := extent(f, i, c); e > n {
				best, n = c, e
			}
		}
		total := 0
		for _, key := range oldKey[f][i : i+n] {
			total += weight(key)
		}
		return best, n, total >= minMoveWeight
	}
	// claim marks the block at old line i of file f as moved, if it is a
	// move, and returns its number of lines.
	claim := func(f, i int) int {
		best, n, ok := block(f, i)
		if !ok {
			return 0
		}
		for k := range n {
			o, w := i+k, best.line+k
			if p := matches[f].oldTo[o]; p >= 0 {
				matches[f].oldTo[o], matches[f].newFrom[p] = -1, -1
			}
			if p := matches[best.file].newFrom[w]; p >= 0 {
				matches[best.file].newFrom[w], matches[best.file].oldTo[p] = -1, -1
			}
			movedTo[f][o] = &Move{best.file, w}
			movedFrom[best.file][w] = &Move{f, o}
		}
		return n
	}
	// The longest blocks are claimed first. A short block, such as one
	// line that another file deleted, could otherwise claim the new place
	// of a line inside a long block, and split that block around the line.
	type start struct{ file, line, n int }
	var starts []start
	for f := range files {
		for i := 0; i < len(oldKey[f]); i++ {
			if _, n, ok := block(f, i); ok {
				starts = append(starts, start{f, i, n})
				i += n - 1
			}
		}
	}
	slices.SortStableFunc(starts, func(a, b start) int { return b.n - a.n })
	for _, s := range starts {
		claim(s.file, s.line)
	}
	// A block that lost a part of its new place to a longer one may still
	// have lines to claim.
	for f := range files {
		for i := 0; i < len(oldKey[f]); i++ {
			if movedTo[f][i] == nil {
				i += max(claim(f, i), 1) - 1
			}
		}
	}
	return movedTo, movedFrom
}

// weight counts the letters and digits of s.
func weight(s string) int {
	n := 0
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			n++
		}
	}
	return n
}

// unindent returns a line without its indentation. Two lines are the same
// but for their indentation when this is equal.
func unindent(s string) string {
	return strings.TrimLeft(s, " \t")
}

func trimAll(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = unindent(l)
	}
	return out
}

func buildRows(f *File, m match, movedTo, movedFrom []*Move) []Row {
	var rows []Row
	for i, j := 0, 0; i < len(f.Old) || j < len(f.New); {
		if i < len(f.Old) && m.oldTo[i] == j {
			r := Row{Kind: Context, Old: i, New: j}
			if f.Old[i] != f.New[j] {
				// Only the indentation changed. The side with more of it
				// has the surplus marked.
				r.Kind = Change
				old, new := len(f.Old[i])-len(unindent(f.Old[i])), len(f.New[j])-len(unindent(f.New[j]))
				if old > new {
					r.OldMarks = []Mark{{new, old}}
				} else {
					r.NewMarks = []Mark{{old, new}}
				}
			}
			rows = append(rows, r)
			i, j = i+1, j+1
			continue
		}
		// Gather one block of adjacent deletions and insertions.
		var dels, ins []int
		for ; i < len(f.Old) && m.oldTo[i] < 0; i++ {
			dels = append(dels, i)
		}
		for ; j < len(f.New) && m.newFrom[j] < 0; j++ {
			ins = append(ins, j)
		}
		di, ii := 0, 0
		flush := func(d, n int) {
			for ; di < d; di++ {
				rows = append(rows, Row{Kind: Delete, Old: dels[di], New: -1, MovedTo: movedTo[dels[di]]})
			}
			for ; ii < n; ii++ {
				rows = append(rows, Row{Kind: Insert, Old: -1, New: ins[ii], MovedFrom: movedFrom[ins[ii]]})
			}
		}
		// Moved lines are not paired.
		var dp, ip []int // positions in dels and ins
		var old, new []string
		for k, l := range dels {
			if movedTo[l] == nil {
				dp, old = append(dp, k), append(old, f.Old[l])
			}
		}
		for k, l := range ins {
			if movedFrom[l] == nil {
				ip, new = append(ip, k), append(new, f.New[l])
			}
		}
		pairs := pairLines(old, new, false)
		for n, p := range pairs {
			pairs[n] = [2]int{dp[p[0]], ip[p[1]]}
		}
		// weak reports whether deleted line d and inserted line n of the
		// block are one line without letters or digits that did not move.
		weak := func(d, n int) bool {
			return movedTo[dels[d]] == nil && movedFrom[ins[n]] == nil &&
				f.Old[dels[d]] == f.New[ins[n]] && weight(f.Old[dels[d]]) == 0
		}
		pairs = extendPairs(pairs, len(dels), len(ins), weak)
		for _, p := range pairs {
			flush(p[0], p[1])
			r := Row{Kind: Change, Old: dels[p[0]], New: ins[p[1]]}
			if f.Old[r.Old] == f.New[r.New] {
				r.Kind = Context
			} else {
				r.OldMarks, r.NewMarks = wordMarks(f.Old[r.Old], f.New[r.New])
			}
			rows = append(rows, r)
			di, ii = di+1, ii+1
		}
		if len(rows) > 0 && rows[len(rows)-1].Kind == Change {
			// The lines inserted under an edited line continue its edit.
			// They come before the remaining deleted lines, which may be
			// many.
			flush(di, len(ins))
		}
		flush(len(dels), len(ins))
	}
	return rows
}

// extendPairs adds to the pairs of a block the lines that weak reports as
// pairs too and that are directly above or below a pair or at an end of
// the block, such as the closing brace under an edited line. The block has
// dels deleted and ins inserted lines.
//
// A brace or a blank line says nothing about where it belongs, so it does
// not pair on its own: a pair far from every other pair would split the
// inserted lines around it.
func extendPairs(pairs [][2]int, dels, ins int, weak func(d, n int) bool) [][2]int {
	// The ends of the block count as pairs: the lines beyond them are
	// aligned, or the file ends there.
	anchors := append(append([][2]int{{-1, -1}}, pairs...), [2]int{dels, ins})
	var out [][2]int
	last := anchors[0]
	for k, p := range anchors {
		d, n := p[0], p[1]
		for d-1 > last[0] && n-1 > last[1] && weak(d-1, n-1) {
			d, n = d-1, n-1
		}
		for ; d < p[0]; d, n = d+1, n+1 {
			out = append(out, [2]int{d, n})
		}
		if k == len(anchors)-1 {
			break
		}
		if k > 0 {
			out = append(out, p)
		}
		next := anchors[k+1]
		for d, n = p[0]+1, p[1]+1; d < next[0] && n < next[1] && weak(d, n); d, n = d+1, n+1 {
			out = append(out, [2]int{d, n})
		}
		last = [2]int{d - 1, n - 1}
	}
	return out
}

// Deleted and inserted lines are paired as one edited line when at least
// this share of their weighted words is common.
const minSimilarity = 0.5

// Blocks with more candidate pairs than this are not searched for edits.
const maxPairCells = 40000

// A block whose deleted lines and inserted lines have more words than
// this, as the product of the two numbers, has the words of its lines
// compared without their order. A line of a minified file can have many
// thousands of words.
const maxPairWords = 50_000_000

func countWords(lines [][]word) int {
	n := 0
	for _, l := range lines {
		n += len(l)
	}
	return n
}

// pairLines chooses which deleted lines were edited into which inserted
// lines. It returns index pairs into dels and ins, in order. The pairing
// keeps line order and maximizes the total weight of the words that paired
// lines have in common, so that a pair sharing much text wins over several
// pairs that share little. With lone, identical lines without letters or
// digits pair too.
func pairLines(dels, ins []string, lone bool) [][2]int {
	if len(dels) == 0 || len(ins) == 0 || len(dels)*len(ins) > maxPairCells {
		return nil
	}
	oldWords := make([][]word, len(dels))
	oldTotal := make([]float64, len(dels))
	for i, l := range dels {
		oldWords[i], oldTotal[i] = words(l)
	}
	newWords := make([][]word, len(ins))
	newTotal := make([]float64, len(ins))
	for j, l := range ins {
		newWords[j], newTotal[j] = words(l)
	}
	// Comparing the words of two lines in order takes time in proportion
	// to the product of their numbers. Where that is too much for the
	// block, the words are compared without their order.
	common := commonWeight
	if oldCount, newCount := countWords(oldWords), countWords(newWords); oldCount*newCount > maxPairWords {
		common = unorderedWeight
	}
	w := len(ins) + 1
	score := make([]float64, len(dels)*len(ins)) // 0 for lines that may not pair
	best := make([]float64, (len(dels)+1)*w)
	for i := range dels {
		for j := range ins {
			s := 0.0
			switch {
			case dels[i] == ins[j] && (lone || oldTotal[i] > 0):
				// The small bonus lets identical lines without words,
				// such as braces, pair when nothing better competes.
				s = oldTotal[i] + 0.01
			case oldTotal[i]+newTotal[j] > 0:
				c := common(oldWords[i], newWords[j])
				if 2*c/(oldTotal[i]+newTotal[j]) >= minSimilarity {
					s = c
				}
			}
			score[i*len(ins)+j] = s
			v := max(best[i*w+j+1], best[(i+1)*w+j])
			if s > 0 {
				v = max(v, best[i*w+j]+s)
			}
			best[(i+1)*w+j+1] = v
		}
	}
	var pairs [][2]int
	for i, j := len(dels), len(ins); i > 0 && j > 0; {
		s := score[(i-1)*len(ins)+j-1]
		switch {
		case s > 0 && best[i*w+j] == best[(i-1)*w+j-1]+s:
			pairs = append(pairs, [2]int{i - 1, j - 1})
			i, j = i-1, j-1
		case best[i*w+j] == best[(i-1)*w+j]:
			i--
		default:
			j--
		}
	}
	for l, r := 0, len(pairs)-1; l < r; l, r = l+1, r-1 {
		pairs[l], pairs[r] = pairs[r], pairs[l]
	}
	return pairs
}

// pairMoved finds the lines that were edited on their way to another
// place. Such a line was deleted beside the old place of a moved block and
// inserted beside the new place of that block, on the same side of it. The
// deleted and the inserted lines there are paired like the edited lines of
// one place, ignoring indentation. A paired line becomes a moved line with
// its changed words marked. A line that changed in nothing but its
// indentation, and was too short to count as a move alone, has no marks.
//
// movedFrom holds the moved blocks to look beside. A block of a single
// line is not one of them: it is too easily a coincidence.
func pairMoved(files []*File, movedFrom [][]*Move) {
	// del and ins hold, by file and line, the row of a line that was
	// deleted or inserted without moving, or -1.
	del, ins := make([][]int, len(files)), make([][]int, len(files))
	for f, file := range files {
		del[f], ins[f] = make([]int, len(file.Old)), make([]int, len(file.New))
		for i := range del[f] {
			del[f][i] = -1
		}
		for i := range ins[f] {
			ins[f][i] = -1
		}
		for i, r := range file.Rows {
			switch {
			case r.Kind == Delete && r.MovedTo == nil:
				del[f][r.Old] = i
			case r.Kind == Insert && r.MovedFrom == nil:
				ins[f][r.New] = i
			}
		}
	}
	// block returns the old place of new line j of file f, if the line and
	// its neighbor in direction dir are part of one moved block.
	block := func(f, j, dir int) *Move {
		if min(j, j+dir) < 0 || max(j, j+dir) >= len(movedFrom[f]) {
			return nil
		}
		m, n := movedFrom[f][j], movedFrom[f][j+dir]
		if m == nil || n == nil || n.File != m.File || n.Line != m.Line+dir {
			return nil
		}
		return m
	}
	for f, file := range files {
		for j := 0; j < len(file.New); j++ {
			if ins[f][j] < 0 {
				continue
			}
			k := j
			for k < len(file.New) && ins[f][k] >= 0 {
				k++
			}
			// The candidates are the deleted lines that follow the old
			// place of the block above, and then those that precede the old
			// place of the block below.
			var cands []Move
			if m := block(f, j-1, -1); m != nil {
				for l := m.Line + 1; l < len(del[m.File]) && del[m.File][l] >= 0; l++ {
					cands = append(cands, Move{m.File, l})
				}
			}
			if m := block(f, k, 1); m != nil {
				l := m.Line
				for l > 0 && del[m.File][l-1] >= 0 {
					l--
				}
				for ; l < m.Line; l++ {
					if c := (Move{m.File, l}); !slices.Contains(cands, c) {
						cands = append(cands, c)
					}
				}
			}
			old, new := make([]string, len(cands)), make([]string, k-j)
			for i, c := range cands {
				old[i] = unindent(files[c.File].Old[c.Line])
			}
			for i := range new {
				new[i] = unindent(file.New[j+i])
			}
			for _, p := range pairLines(old, new, true) {
				c, n := cands[p[0]], j+p[1]
				from, to := &files[c.File].Rows[del[c.File][c.Line]], &file.Rows[ins[f][n]]
				from.MovedTo, to.MovedFrom = &Move{f, n}, &Move{c.File, c.Line}
				del[c.File][c.Line] = -1
				if old[p[0]] == new[p[1]] {
					continue
				}
				// The marks count from the start of the whole line.
				from.OldMarks, to.NewMarks = wordMarks(old[p[0]], new[p[1]])
				shift(from.OldMarks, len(files[c.File].Old[c.Line])-len(old[p[0]]))
				shift(to.NewMarks, len(file.New[n])-len(new[p[1]]))
			}
			j = k - 1
		}
	}
}

// shift moves marks n bytes to the right.
func shift(marks []Mark, n int) {
	for i := range marks {
		marks[i].Start, marks[i].End = marks[i].Start+n, marks[i].End+n
	}
}

// word is a token that counts when two lines are compared.
type word struct {
	text   string
	weight float64
}

// keywordWeight is the weight of a keyword relative to any other word.
// Two lines that share only a keyword, such as two return statements, are
// then not taken for one edited line.
const keywordWeight = 0.25

// keywords lists words that are reserved or name built-in types in common
// programming languages.
var keywords = map[string]bool{}

func init() {
	for _, k := range strings.Fields(`
		and as async auto await bool boolean break byte case catch chan char
		class const continue def default defer del do double elif else end
		enum except export extends extern false final finally float fn for
		from func function go goto if impl implements import in int int8
		int16 int32 int64 interface is lambda let long map match mod mut new
		nil none not null or package pass private protected pub public raise
		range return select self short signed sizeof static string struct
		super switch template then this throw true try type typedef uint
		uint8 uint16 uint32 uint64 union unsigned use using var virtual void
		volatile where while with yield`) {
		keywords[k] = true
	}
}

// words returns the words of s with their weights, and the total weight.
// Spaces and punctuation do not count.
func words(s string) (out []word, total float64) {
	for _, t := range tokens(s) {
		text := s[t.Start:t.End]
		if r, _ := utf8.DecodeRuneInString(text); runeClass(r) != 1 {
			continue
		}
		w := 1.0
		if keywords[strings.ToLower(text)] {
			w = keywordWeight
		}
		out = append(out, word{text, w})
		total += w
	}
	return out, total
}

// commonWeight returns the largest total weight of a sequence of words
// that a and b have in common.
func commonWeight(a, b []word) float64 {
	prev := make([]float64, len(b)+1)
	cur := make([]float64, len(b)+1)
	for i := range a {
		for j := range b {
			if a[i].text == b[j].text {
				cur[j+1] = prev[j] + a[i].weight
			} else {
				cur[j+1] = max(cur[j], prev[j+1])
			}
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

// unorderedWeight returns the total weight of the words that a and b have
// in common, whatever their order. It is at least commonWeight.
func unorderedWeight(a, b []word) float64 {
	count := make(map[string]int, len(a))
	for _, w := range a {
		count[w.text]++
	}
	total := 0.0
	for _, w := range b {
		if count[w.text] > 0 {
			count[w.text]--
			total += w.weight
		}
	}
	return total
}

// token is a word, a run of spaces, or a single other character.
type token struct {
	Mark
	space bool
}

func tokens(s string) []token {
	var out []token
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		class := runeClass(r)
		j := i + size
		for class != 0 && j < len(s) {
			r, size = utf8.DecodeRuneInString(s[j:])
			if runeClass(r) != class {
				break
			}
			j += size
		}
		out = append(out, token{Mark{i, j}, class == 2})
		i = j
	}
	return out
}

// runeClass returns 1 for word characters, 2 for spaces and 0 otherwise.
func runeClass(r rune) int {
	switch {
	case r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r):
		return 1
	case unicode.IsSpace(r):
		return 2
	}
	return 0
}

// Lines with more token pairs than this are marked as changed in full.
const maxWordCells = 250000

// wordMarks returns the byte ranges of a and b that are not part of their
// longest common token sequence.
func wordMarks(a, b string) (am, bm []Mark) {
	ta, tb := tokens(a), tokens(b)
	if len(ta)*len(tb) > maxWordCells {
		return []Mark{{0, len(a)}}, []Mark{{0, len(b)}}
	}
	w := len(tb) + 1
	lcs := make([]int, (len(ta)+1)*w) // lcs[i*w+j]: LCS of ta[i:] and tb[j:]
	for i := len(ta) - 1; i >= 0; i-- {
		for j := len(tb) - 1; j >= 0; j-- {
			if a[ta[i].Start:ta[i].End] == b[tb[j].Start:tb[j].End] {
				lcs[i*w+j] = lcs[(i+1)*w+j+1] + 1
			} else {
				lcs[i*w+j] = max(lcs[(i+1)*w+j], lcs[i*w+j+1])
			}
		}
	}
	// Marks separated only by spaces are joined into one.
	add := func(marks []Mark, s string, t token) []Mark {
		if n := len(marks); n > 0 && strings.TrimSpace(s[marks[n-1].End:t.Start]) == "" {
			marks[n-1].End = t.End
			return marks
		}
		return append(marks, t.Mark)
	}
	i, j := 0, 0
	for i < len(ta) && j < len(tb) {
		switch {
		case a[ta[i].Start:ta[i].End] == b[tb[j].Start:tb[j].End]:
			i, j = i+1, j+1
		case lcs[(i+1)*w+j] >= lcs[i*w+j+1]:
			am = add(am, a, ta[i])
			i++
		default:
			bm = add(bm, b, tb[j])
			j++
		}
	}
	for ; i < len(ta); i++ {
		am = add(am, a, ta[i])
	}
	for ; j < len(tb); j++ {
		bm = add(bm, b, tb[j])
	}
	return am, bm
}

// Merge3 applies to ours the changes that lead from base to theirs, as a
// three-way merge does. Where both sides changed the same lines of base
// in different ways, the lines of ours are kept, and conflicts counts
// those places.
func Merge3(base, ours, theirs []string) (merged []string, conflicts int) {
	mo, mt := lineDiff(base, ours), lineDiff(base, theirs)
	// take merges the lines that both sides have in place of one stretch
	// of base.
	take := func(b, o, t []string) {
		switch {
		case slices.Equal(o, b):
			merged = append(merged, t...)
		case slices.Equal(t, b) || slices.Equal(o, t):
			merged = append(merged, o...)
		default:
			merged = append(merged, o...)
			conflicts++
		}
	}
	i, io, it := 0, 0, 0
	for b := range base {
		// A line of base that both sides kept ends a stretch.
		if mo.oldTo[b] < 0 || mt.oldTo[b] < 0 {
			continue
		}
		take(base[i:b], ours[io:mo.oldTo[b]], theirs[it:mt.oldTo[b]])
		merged = append(merged, base[b])
		i, io, it = b+1, mo.oldTo[b]+1, mt.oldTo[b]+1
	}
	take(base[i:], ours[io:], theirs[it:])
	return merged, conflicts
}
