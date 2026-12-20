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

func joinLines(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}

// A moved block must hold at least this many letters and digits, so that
// lone braces and blank lines do not count as moves.
const minMoveWeight = 20

// A line that was inserted in more places than this does not start a move.
const maxMoveCandidates = 64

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
// pairs that share little. Lines without letters or digits do not pair.
func pairLines(dels, ins []string) [][2]int {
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
			case dels[i] == ins[j] && oldTotal[i] > 0:
				// The small bonus makes the same line a better partner
				// than a line with the same words.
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
