// Package diff compares file versions line by line, pairs edited lines,
// marks the words that changed inside them, and finds blocks of lines that
// moved within a file or between files.
package diff

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/sergi/go-diff/diffmatchpatch"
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
	// OldMarks and NewMarks are the changed words of a Change row.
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

func expandTabs(s string) string {
	const width = 4
	var b strings.Builder
	col := 0
	for _, r := range s {
		if r == '\t' {
			n := width - col%width
			b.WriteString("    "[:n])
			col += n
			continue
		}
		b.WriteRune(r)
		col++
	}
	return b.String()
}

// Files diffs every file. Moves are detected across all of them.
func Files(files []*File) {
	matches := make([]match, len(files))
	for i, f := range files {
		matches[i] = lineDiff(f.Old, f.New)
	}
	movedTo, movedFrom := findMoves(files, matches)
	for i, f := range files {
		f.Rows = buildRows(f, matches[i], movedTo[i], movedFrom[i])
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

// match is the alignment of the unchanged lines of a file. oldTo holds,
// for each old line, the new line it equals, or -1 for a deleted line.
// newFrom is the inverse, with -1 for an inserted line.
type match struct {
	oldTo, newFrom []int
}

func lineDiff(a, b []string) match {
	ids := map[string]rune{}
	intern := func(lines []string) []rune {
		out := make([]rune, len(lines))
		for i, l := range lines {
			id, ok := ids[l]
			if !ok {
				id = rune(len(ids) + 1)
				if id >= 0xD800 {
					id += 0x800 // skip the surrogate range, which strings cannot hold
				}
				ids[l] = id
			}
			out[i] = id
		}
		return out
	}
	m := match{make([]int, len(a)), make([]int, len(b))}
	dmp := diffmatchpatch.New()
	old, new := 0, 0
	for _, d := range dmp.DiffMainRunes(intern(a), intern(b), false) {
		for range utf8.RuneCountInString(d.Text) {
			switch d.Type {
			case diffmatchpatch.DiffEqual:
				m.oldTo[old], m.newFrom[new] = new, old
				old, new = old+1, new+1
			case diffmatchpatch.DiffDelete:
				m.oldTo[old] = -1
				old++
			case diffmatchpatch.DiffInsert:
				m.newFrom[new] = -1
				new++
			}
		}
	}
	return m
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
// A line diff often aligns a brace or a blank line of a moved block with
// an unrelated one nearby, which would cut the block short. A move may
// therefore extend over such lines. It removes them from the alignment in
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
	// extent returns the number of lines that old line i of file f and the
	// candidate have in common from their start.
	extent := func(f, i int, c loc) int {
		n := 0
		for ; i+n < len(oldKey[f]) && c.line+n < len(newKey[c.file]); n++ {
			o, w := i+n, c.line+n
			key := oldKey[f][o]
			if key != newKey[c.file][w] || movedTo[f][o] != nil || movedFrom[c.file][w] != nil {
				break
			}
			aligned := matches[f].oldTo[o] >= 0 || matches[c.file].newFrom[w] >= 0
			if aligned && (n == 0 || weight(key) > 0 || f == c.file && matches[f].oldTo[o] == w) {
				break
			}
		}
		for n > 0 && oldKey[f][i+n-1] == "" {
			n--
		}
		return n
	}
	for f := range files {
		for i := 0; i < len(oldKey[f]); i++ {
			cands := index[oldKey[f][i]]
			if matches[f].oldTo[i] >= 0 || len(cands) == 0 || len(cands) > maxMoveCandidates {
				continue
			}
			var best loc
			bestLen := 0
			for _, c := range cands {
				if n := extent(f, i, c); n > bestLen {
					best, bestLen = c, n
				}
			}
			total := 0
			for _, key := range oldKey[f][i : i+bestLen] {
				total += weight(key)
			}
			if total < minMoveWeight {
				continue
			}
			for k := range bestLen {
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
			i += bestLen - 1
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

func trimAll(lines []string) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = strings.TrimSpace(l)
	}
	return out
}

func buildRows(f *File, m match, movedTo, movedFrom []*Move) []Row {
	var rows []Row
	for i, j := 0, 0; i < len(f.Old) || j < len(f.New); {
		if i < len(f.Old) && m.oldTo[i] == j {
			rows = append(rows, Row{Kind: Context, Old: i, New: j})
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
		for _, p := range pairLines(f, dels, ins, movedTo, movedFrom) {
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
		flush(len(dels), len(ins))
	}
	return rows
}

// Deleted and inserted lines are paired as one edited line when at least
// this share of their words is common.
const minSimilarity = 0.5

// Blocks with more candidate pairs than this are not searched for edits.
const maxPairCells = 40000

// pairLines chooses which deleted lines of a block were edited into which
// inserted lines. It returns index pairs into dels and ins, in order. The
// pairing keeps line order and maximizes total similarity.
func pairLines(f *File, dels, ins []int, movedTo, movedFrom []*Move) [][2]int {
	if len(dels) == 0 || len(ins) == 0 || len(dels)*len(ins) > maxPairCells {
		return nil
	}
	oldTok := make([][]string, len(dels))
	for i, l := range dels {
		if movedTo[l] == nil {
			oldTok[i] = words(f.Old[l])
		}
	}
	newTok := make([][]string, len(ins))
	for j, l := range ins {
		if movedFrom[l] == nil {
			newTok[j] = words(f.New[l])
		}
	}
	w := len(ins) + 1
	sim := make([]float64, len(dels)*len(ins))
	best := make([]float64, (len(dels)+1)*w)
	for i := range dels {
		for j := range ins {
			a, b := oldTok[i], newTok[j]
			s := 0.0
			switch {
			case movedTo[dels[i]] != nil || movedFrom[ins[j]] != nil:
			case f.Old[dels[i]] == f.New[ins[j]]:
				s = 1
			case len(a) > 0 && len(b) > 0:
				s = 2 * float64(lcsLen(a, b)) / float64(len(a)+len(b))
			}
			sim[i*len(ins)+j] = s
			v := max(best[i*w+j+1], best[(i+1)*w+j])
			if s >= minSimilarity {
				v = max(v, best[i*w+j]+s)
			}
			best[(i+1)*w+j+1] = v
		}
	}
	var pairs [][2]int
	for i, j := len(dels), len(ins); i > 0 && j > 0; {
		s := sim[(i-1)*len(ins)+j-1]
		switch {
		case s >= minSimilarity && best[i*w+j] == best[(i-1)*w+j-1]+s:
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

// words returns the tokens of s that are not spaces.
func words(s string) []string {
	var out []string
	for _, t := range tokens(s) {
		if !t.space {
			out = append(out, s[t.Start:t.End])
		}
	}
	return out
}

func lcsLen(a, b []string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for i := range a {
		for j := range b {
			if a[i] == b[j] {
				cur[j+1] = prev[j] + 1
			} else {
				cur[j+1] = max(cur[j], prev[j+1])
			}
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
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
