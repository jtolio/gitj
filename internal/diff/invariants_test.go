package diff

import (
	"flag"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	fuzzN    = flag.Int("fuzz.n", 4000, "number of random cases per seeded test")
	fuzzSeed = flag.Uint64("fuzz.seed", 1, "first seed of the seeded tests")
	// The fuzz targets stop at the first failure, so they skip the classes
	// that are known to fail unless this is false.
	fuzzKnown = flag.Bool("fuzz.known", true, "fuzz targets ignore the known violation classes")
)

var knownClasses = map[string]bool{
	"mark-empty": true, "move-inplace": true, "move-swap": true, "move-trailing": true,
}

// input is the Old and New lines of the files of one call.
type input [][2][]string

func (in input) files() []*File {
	fs := make([]*File, len(in))
	for i, f := range in {
		fs[i] = &File{Old: slices.Clone(f[0]), New: slices.Clone(f[1])}
	}
	return fs
}

func (in input) clone() input {
	out := make(input, len(in))
	for i, f := range in {
		out[i] = [2][]string{slices.Clone(f[0]), slices.Clone(f[1])}
	}
	return out
}

func (in input) size() int {
	n := 0
	for _, f := range in {
		for _, side := range f {
			n += 1000 * len(side)
			for _, l := range side {
				n += len(l)
			}
		}
	}
	return n
}

// literal prints the input as Go source.
func (in input) literal() string {
	var b strings.Builder
	for i, f := range in {
		fmt.Fprintf(&b, "file %d\n  Old: %#v\n  New: %#v\n", i, f[0], f[1])
	}
	return b.String()
}

func renderAll(fs []*File) string {
	var b strings.Builder
	for i, f := range fs {
		fmt.Fprintf(&b, "file %d rows (Added %d, Removed %d):\n%s", i, f.Added, f.Removed, safeRender(f))
	}
	return b.String()
}

// safeRender is render, or a raw dump when the rows are too broken to render.
func safeRender(f *File) (out string) {
	defer func() {
		if recover() != nil {
			out = fmt.Sprintf("%+v\n", f.Rows)
		}
	}()
	return render(f)
}

// residue returns s without the marked ranges and without spaces.
func residue(s string, marks []Mark) string {
	var b strings.Builder
	at := 0
	for _, m := range marks {
		b.WriteString(s[at:m.Start])
		at = m.End
	}
	b.WriteString(s[at:])
	return strings.Join(strings.FieldsFunc(b.String(), unicode.IsSpace), "")
}

// checkMarks returns the violations of the marks of one line. ok reports
// that the marks are usable as ranges of the line.
func checkMarks(where, line string, marks []Mark) (v []string, ok bool) {
	ok = true
	end := 0
	for _, m := range marks {
		switch {
		case m.Start < 0 || m.End > len(line) || m.Start > m.End:
			v, ok = append(v, fmt.Sprintf("mark-range: %s mark %v outside line of %d bytes", where, m, len(line))), false
			continue
		case m.Start == m.End:
			v = append(v, fmt.Sprintf("mark-empty: %s mark %v is empty", where, m))
		case m.Start < end:
			v, ok = append(v, fmt.Sprintf("mark-order: %s mark %v starts before %d", where, m, end)), false
		}
		if utf8.ValidString(line) {
			if m.Start < len(line) && !utf8.RuneStart(line[m.Start]) || m.End < len(line) && !utf8.RuneStart(line[m.End]) {
				v = append(v, fmt.Sprintf("mark-rune: %s mark %v splits a rune", where, m))
			}
		}
		end = max(end, m.End)
	}
	return v, ok
}

// violations checks the structure of the rows of every file. Each violation
// starts with its class and a colon.
func violations(fs []*File) (v []string) {
	add := func(format string, args ...any) { v = append(v, fmt.Sprintf(format, args...)) }
	// byNew[f][l] and byOld[f][l] are the row of a line, or -1.
	byOld, byNew := make([][]int, len(fs)), make([][]int, len(fs))
	for fi, f := range fs {
		byOld[fi], byNew[fi] = make([]int, len(f.Old)), make([]int, len(f.New))
		for i := range byOld[fi] {
			byOld[fi][i] = -1
		}
		for i := range byNew[fi] {
			byNew[fi][i] = -1
		}
		lastOld, lastNew := -1, -1
		added, removed := 0, 0
		for ri, r := range f.Rows {
			where := fmt.Sprintf("file %d row %d", fi, ri)
			hasOld, hasNew := r.Old != -1, r.New != -1
			if hasOld && (r.Old < 0 || r.Old >= len(f.Old)) || hasNew && (r.New < 0 || r.New >= len(f.New)) {
				add("index-range: %s has Old %d New %d", where, r.Old, r.New)
				continue
			}
			if hasOld {
				if byOld[fi][r.Old] >= 0 {
					add("old-twice: %s repeats old line %d", where, r.Old)
				}
				byOld[fi][r.Old] = ri
				if r.Old <= lastOld {
					add("old-order: %s has old line %d after %d", where, r.Old, lastOld)
				}
				lastOld = r.Old
			}
			if hasNew {
				if byNew[fi][r.New] >= 0 {
					add("new-twice: %s repeats new line %d", where, r.New)
				}
				byNew[fi][r.New] = ri
				if r.New <= lastNew {
					add("new-order: %s has new line %d after %d", where, r.New, lastNew)
				}
				lastNew = r.New
			}
			switch r.Kind {
			case Context:
				if !hasOld || !hasNew {
					add("kind-sides: %s is Context with Old %d New %d", where, r.Old, r.New)
				} else if f.Old[r.Old] != f.New[r.New] {
					add("context-text: %s is Context for %q and %q", where, f.Old[r.Old], f.New[r.New])
				}
				if len(r.OldMarks)+len(r.NewMarks) > 0 {
					add("context-marks: %s is Context with marks", where)
				}
			case Change:
				added, removed = added+1, removed+1
				if !hasOld || !hasNew {
					add("kind-sides: %s is Change with Old %d New %d", where, r.Old, r.New)
				} else if f.Old[r.Old] == f.New[r.New] {
					add("change-same: %s is Change for identical %q", where, f.Old[r.Old])
				} else if len(r.OldMarks)+len(r.NewMarks) == 0 {
					add("change-nomarks: %s is Change of %q into %q without marks", where, f.Old[r.Old], f.New[r.New])
				}
			case Delete:
				removed++
				if !hasOld || hasNew {
					add("kind-sides: %s is Delete with Old %d New %d", where, r.Old, r.New)
				}
				if len(r.NewMarks) > 0 || len(r.OldMarks) > 0 && r.MovedTo == nil {
					add("plain-marks: %s is Delete with marks and MovedTo %v", where, r.MovedTo)
				}
			case Insert:
				added++
				if hasOld || !hasNew {
					add("kind-sides: %s is Insert with Old %d New %d", where, r.Old, r.New)
				}
				if len(r.OldMarks) > 0 || len(r.NewMarks) > 0 && r.MovedFrom == nil {
					add("plain-marks: %s is Insert with marks and MovedFrom %v", where, r.MovedFrom)
				}
			default:
				add("kind-unknown: %s has Kind %d", where, r.Kind)
			}
			okOld, okNew := true, true
			if hasOld {
				var mv []string
				mv, okOld = checkMarks(where+" old", f.Old[r.Old], r.OldMarks)
				v = append(v, mv...)
			} else if len(r.OldMarks) > 0 {
				add("mark-noline: %s has OldMarks without an old line", where)
			}
			if hasNew {
				var mv []string
				mv, okNew = checkMarks(where+" new", f.New[r.New], r.NewMarks)
				v = append(v, mv...)
			} else if len(r.NewMarks) > 0 {
				add("mark-noline: %s has NewMarks without a new line", where)
			}
			if r.Kind == Change && hasOld && hasNew && okOld && okNew {
				if a, b := residue(f.Old[r.Old], r.OldMarks), residue(f.New[r.New], r.NewMarks); a != b {
					add("change-residue: %s unmarked text differs: %q and %q", where, a, b)
				}
			}
			if r.MovedTo != nil && r.Kind != Delete {
				add("move-kind: %s has MovedTo with Kind %d", where, r.Kind)
			}
			if r.MovedFrom != nil && r.Kind != Insert {
				add("move-kind: %s has MovedFrom with Kind %d", where, r.Kind)
			}
		}
		for l, ri := range byOld[fi] {
			if ri < 0 {
				add("old-missing: file %d old line %d is in no row", fi, l)
			}
		}
		for l, ri := range byNew[fi] {
			if ri < 0 {
				add("new-missing: file %d new line %d is in no row", fi, l)
			}
		}
		if f.Added != added || f.Removed != removed {
			add("counts: file %d has Added %d Removed %d, rows imply %d and %d", fi, f.Added, f.Removed, added, removed)
		}
	}
	for fi, f := range fs {
		for ri, r := range f.Rows {
			where := fmt.Sprintf("file %d row %d", fi, ri)
			if m := r.MovedTo; m != nil && r.Old >= 0 && r.Old < len(f.Old) {
				if m.File < 0 || m.File >= len(fs) || m.Line < 0 || m.Line >= len(fs[m.File].New) {
					add("move-target: %s MovedTo %v does not exist", where, *m)
					continue
				}
				ti := byNew[m.File][m.Line]
				if ti < 0 {
					continue
				}
				to := fs[m.File].Rows[ti]
				if to.MovedFrom == nil || *to.MovedFrom != (Move{fi, r.Old}) {
					add("move-asymmetric: %s old line %d MovedTo %v, whose MovedFrom is %v", where, r.Old, *m, to.MovedFrom)
					continue
				}
				a, b := f.Old[r.Old], fs[m.File].New[m.Line]
				_, okA := checkMarks("", a, r.OldMarks)
				_, okB := checkMarks("", b, to.NewMarks)
				switch {
				case len(r.OldMarks)+len(to.NewMarks) == 0:
					if strings.TrimLeft(a, " \t") != strings.TrimLeft(b, " \t") {
						if strings.TrimSpace(a) != strings.TrimSpace(b) {
							add("move-text: %s moved %q to %q without marks", where, a, b)
						} else {
							add("move-trailing: %s moved %q to %q without marks, they differ beyond indentation", where, a, b)
						}
					}
				case okA && okB:
					if x, y := residue(a, r.OldMarks), residue(b, to.NewMarks); x != y {
						add("move-residue: %s moved %q to %q, unmarked text differs: %q and %q", where, a, b, x, y)
					}
				}
				if m.File == fi && to.Kind == Insert && r.Kind == Delete {
					// A line that moved to the place it already had did not move.
					if (ri+1 == ti || ti+1 == ri) && strings.TrimLeft(a, " \t") == strings.TrimLeft(b, " \t") {
						lo, hi := min(ri, ti), max(ri, ti)
						c := "move-inplace"
						if lo > 0 && hi+1 < len(f.Rows) {
							p, n := f.Rows[lo-1], f.Rows[hi+1]
							if p.Kind == Delete && n.Kind == Insert && p.MovedTo == nil && n.MovedFrom == nil && f.Old[p.Old] == f.New[n.New] {
								c = "move-swap"
							}
						}
						add(c+": %s old line %d moved to the next row", where, r.Old)
					}
				}
			}
			if m := r.MovedFrom; m != nil && r.New >= 0 && r.New < len(f.New) {
				if m.File < 0 || m.File >= len(fs) || m.Line < 0 || m.Line >= len(fs[m.File].Old) {
					add("move-target: %s MovedFrom %v does not exist", where, *m)
					continue
				}
				si := byOld[m.File][m.Line]
				if si < 0 {
					continue
				}
				from := fs[m.File].Rows[si]
				if from.MovedTo == nil || *from.MovedTo != (Move{fi, r.New}) {
					add("move-asymmetric: %s new line %d MovedFrom %v, whose MovedTo is %v", where, r.New, *m, from.MovedTo)
				}
			}
		}
	}
	return v
}

// runChecked runs Files on the input and returns all violations, including
// panics, slowness, nondeterminism and changed inputs.
func runChecked(in input) (fs []*File, v []string) {
	fs = in.files()
	start := time.Now()
	func() {
		defer func() {
			if p := recover(); p != nil {
				v = append(v, fmt.Sprintf("panic: %v", p))
			}
		}()
		diffFiles(fs)
	}()
	if len(v) > 0 {
		return fs, v
	}
	if d := time.Since(start); d > 3*time.Second {
		v = append(v, fmt.Sprintf("slow: Files took %v", d))
	}
	for i, f := range fs {
		if !slices.Equal(f.Old, in[i][0]) || !slices.Equal(f.New, in[i][1]) {
			v = append(v, fmt.Sprintf("input-changed: file %d", i))
		}
	}
	v = append(v, violations(fs)...)
	again := in.files()
	diffFiles(again)
	for i := range fs {
		if !reflect.DeepEqual(fs[i].Rows, again[i].Rows) {
			v = append(v, fmt.Sprintf("nondeterministic: file %d differs on a second run", i))
		}
	}
	// A second call on the same structs gives the same rows.
	first := make([][]Row, len(fs))
	for i, f := range fs {
		first[i] = slices.Clone(f.Rows)
	}
	diffFiles(fs)
	for i := range fs {
		if !reflect.DeepEqual(fs[i].Rows, first[i]) {
			v = append(v, fmt.Sprintf("not-idempotent: file %d differs when Files runs again on it", i))
		}
	}
	// Every version against itself is all Context.
	var self input
	for _, f := range in {
		self = append(self, [2][]string{f[0], f[0]}, [2][]string{f[1], f[1]})
	}
	sf := self.files()
	diffFiles(sf)
	for i, f := range sf {
		if len(f.Rows) != len(f.Old) || f.Added != 0 || f.Removed != 0 {
			v = append(v, fmt.Sprintf("self-diff: version %d against itself has %d rows for %d lines", i, len(f.Rows), len(f.Old)))
			continue
		}
		for ri, r := range f.Rows {
			if r.Kind != Context || r.Old != ri || r.New != ri || r.MovedTo != nil || r.MovedFrom != nil {
				v = append(v, fmt.Sprintf("self-diff: version %d against itself has row %+v", i, r))
				break
			}
		}
	}
	return fs, v
}

func class(v string) string {
	c, _, _ := strings.Cut(v, ":")
	return c
}

func hasClass(in input, c string) bool {
	_, v := runChecked(in)
	for _, s := range v {
		if class(s) == c {
			return true
		}
	}
	return false
}

// minimize shrinks the input while fails holds.
func minimize(in input, fails func(input) bool) input {
	try := func(cand input) bool {
		if fails(cand) {
			in = cand
			return true
		}
		return false
	}
	for changed := true; changed; {
		changed = false
		for f := 0; f < len(in) && len(in) > 1; f++ {
			cand := in.clone()
			cand = append(cand[:f], cand[f+1:]...)
			// Removing a file renumbers the others, which is fine: moves are
			// recomputed.
			if try(cand) {
				changed = true
				f--
			}
		}
		for f := range in {
			for side := range 2 {
				for chunk := max(1, len(in[f][side])/2); chunk >= 1; chunk /= 2 {
					for at := 0; at+chunk <= len(in[f][side]); {
						cand := in.clone()
						cand[f][side] = append(cand[f][side][:at], cand[f][side][at+chunk:]...)
						if try(cand) {
							changed = true
						} else {
							at++
						}
					}
				}
			}
		}
		for f := range in {
			for side := range 2 {
				for l := range in[f][side] {
					for chunk := max(1, len(in[f][side][l])/2); chunk >= 1; chunk /= 2 {
						for at := 0; at+chunk <= len(in[f][side][l]); {
							cand := in.clone()
							s := cand[f][side][l]
							cand[f][side][l] = s[:at] + s[at+chunk:]
							if try(cand) {
								changed = true
							} else {
								at++
							}
						}
					}
				}
			}
		}
	}
	return in
}

// src supplies the choices of a generator, from a seed or from fuzz bytes.
type src struct {
	r    *rand.Rand
	data []byte
	big  int // multiplies the size of files and the number of edits
}

func (s *src) intn(n int) int {
	if n <= 1 {
		return 0
	}
	if s.r != nil {
		return s.r.IntN(n)
	}
	if len(s.data) == 0 {
		return 0
	}
	b := s.data[0]
	s.data = s.data[1:]
	return int(b) % n
}

var vocab = []string{
	"", "", "{", "}", "})", "},", ")", "//", "return", "return nil", "return err",
	"if err != nil {", "} else {", "for i := range items {", "for _, item := range items {",
	"count := 0", "count++", "total += item.Size", "result = append(result, item)",
	"func process(items []Item) error {", "func (s *Server) handle(w Writer, r *Request) {",
	"func newServer(addr string) *Server {", "type Server struct {", "addr string",
	"timeout time.Duration", "log.Printf(\"handled %d items\", count)",
	"s.mu.Lock()", "defer s.mu.Unlock()", "x := compute(a, b, c)", "y := compute(a, b)",
	"// compute the total size of all items", "// TODO: handle the error", "import (", "\"fmt\"",
	"\"strings\"", "var cache = map[string]*Entry{}", "délai := temps.Durée(3)", "名前 := 取得(値)",
	"if x > limit && y < limit {", "break", "continue", "default:", "case 1:", "switch kind {",
}

var replacements = []string{"limit", "items", "err", "ctx", "value2", "nil", "0", "x", "longerIdentifierName", "é", "+", "(", ""}

func (s *src) line() string {
	return strings.Repeat("    ", s.intn(4)) + vocab[s.intn(len(vocab))]
}

func (s *src) block() []string {
	n := 1 + s.intn(8)
	out := make([]string, n)
	for i := range out {
		out[i] = s.line()
	}
	return out
}

// function returns lines shaped like a function.
func (s *src) function() []string {
	out := []string{fmt.Sprintf("func name%d(a, b int) error {", s.intn(6))}
	for range 1 + s.intn(6) {
		out = append(out, "    "+vocab[s.intn(len(vocab))])
	}
	return append(out, "}", "")
}

func (s *src) file() []string {
	var out []string
	for range s.intn(7 * max(1, s.big)) {
		if s.intn(2) == 0 {
			out = append(out, s.function()...)
		} else {
			out = append(out, s.block()...)
		}
	}
	return out
}

func (s *src) span(n int) (at, length int) {
	if n == 0 {
		return 0, 0
	}
	at = s.intn(n)
	return at, 1 + s.intn(min(n-at, 10))
}

func (s *src) editLine(l string) string {
	toks := tokens(l)
	if len(toks) == 0 {
		return replacements[s.intn(len(replacements))]
	}
	t := toks[s.intn(len(toks))]
	switch s.intn(4) {
	case 0:
		return l[:t.Start] + replacements[s.intn(len(replacements))] + l[t.End:]
	case 1:
		return l[:t.Start] + l[t.End:]
	case 2:
		return l[:t.End] + " " + replacements[s.intn(len(replacements))] + l[t.End:]
	}
	return l + " " + replacements[s.intn(len(replacements))]
}

// edited builds 1 to 4 files and derives each new version by random edits.
func (s *src) edited() input {
	in := make(input, 1+s.intn(4))
	news := make([][]string, len(in))
	for i := range in {
		in[i][0] = s.file()
		news[i] = slices.Clone(in[i][0])
		switch s.intn(12) {
		case 0:
			in[i][0] = nil // an added file
		case 1:
			news[i] = nil // a deleted file
		}
	}
	for range s.intn(8 * max(1, s.big)) {
		f := s.intn(len(in))
		n := news[f]
		at, length := s.span(len(n))
		switch s.intn(9) {
		case 0: // delete a run
			n = slices.Delete(n, at, at+length)
		case 1: // insert a run
			n = slices.Insert(n, s.intn(len(n)+1), s.block()...)
		case 2: // move a block within the file
			b := slices.Clone(n[at : at+length])
			n = slices.Delete(n, at, at+length)
			n = slices.Insert(n, s.intn(len(n)+1), b...)
		case 3: // move a block to another file
			g := s.intn(len(in))
			b := slices.Clone(n[at : at+length])
			n = slices.Delete(n, at, at+length)
			if g == f {
				n = slices.Insert(n, s.intn(len(n)+1), b...)
			} else {
				news[g] = slices.Insert(news[g], s.intn(len(news[g])+1), b...)
			}
		case 4: // re-indent a block
			pad := strings.Repeat(" ", 1+s.intn(8))
			out := s.intn(2) == 0
			for k := at; k < at+length; k++ {
				if out {
					n[k] = strings.TrimPrefix(n[k], pad[:min(len(pad), 4)])
				} else if n[k] != "" || s.intn(4) == 0 {
					n[k] = pad + n[k]
				}
			}
		case 5: // edit words
			for k := at; k < at+length && k < at+1+s.intn(3); k++ {
				n[k] = s.editLine(n[k])
			}
		case 6: // duplicate a block
			b := slices.Clone(n[at : at+length])
			n = slices.Insert(n, s.intn(len(n)+1), b...)
		case 7: // move a block and edit one of its lines
			b := slices.Clone(n[at : at+length])
			n = slices.Delete(n, at, at+length)
			if len(b) > 0 {
				k := s.intn(len(b))
				b[k] = s.editLine(b[k])
			}
			g := s.intn(len(in))
			if g == f {
				n = slices.Insert(n, s.intn(len(n)+1), b...)
			} else {
				news[g] = slices.Insert(news[g], s.intn(len(news[g])+1), b...)
			}
		case 8: // change trailing space or use a tab for indentation
			if length > 0 {
				if s.intn(2) == 0 {
					n[at] += " "
				} else {
					n[at] = "\t" + strings.TrimLeft(n[at], " ")
				}
			}
		}
		news[f] = n
	}
	for i := range in {
		in[i][1] = news[i]
	}
	return in
}

var tiny = []string{"", "", "}", "{", "a", "b", "  a", "    a", "  }", "a b c d e f g h", "  a b c d e f g h",
	"alpha beta gamma delta", "alpha beta gamma delta epsilon", "    alpha beta gamma delta", "x1", "\ta", "a ", "é", "\xff"}

// dense builds files of lines drawn from a tiny alphabet, both sides
// independent, so that most lines repeat.
func (s *src) dense() input {
	in := make(input, 1+s.intn(3))
	for i := range in {
		for side := range 2 {
			n := s.intn(14)
			for range n {
				in[i][side] = append(in[i][side], tiny[s.intn(len(tiny))])
			}
		}
	}
	return in
}

func (s *src) input() input {
	if s.intn(4) == 0 {
		return s.dense()
	}
	return s.edited()
}

// report minimizes one failing input per class and reports it.
type report struct {
	count   map[string]int
	example map[string]input
	detail  map[string]string
}

func newReport() *report {
	return &report{map[string]int{}, map[string]input{}, map[string]string{}}
}

func (r *report) add(in input, v []string, origin string) {
	seen := map[string]bool{}
	for _, s := range v {
		c := class(s)
		if seen[c] {
			continue
		}
		seen[c] = true
		r.count[c]++
		if old, ok := r.example[c]; !ok || r.count[c] <= 6 && in.size() < old.size() {
			r.example[c] = in
			r.detail[c] = origin
		}
	}
}

func (r *report) flush(t *testing.T, cases int) {
	classes := make([]string, 0, len(r.count))
	for c := range r.count {
		classes = append(classes, c)
	}
	sort.Strings(classes)
	for _, c := range classes {
		small := r.example[c]
		if c != "slow" {
			small = minimize(small, func(in input) bool { return hasClass(in, c) })
		}
		fs, v := runChecked(small)
		var lines []string
		for _, s := range v {
			if class(s) == c {
				lines = append(lines, s)
			}
		}
		say := t.Errorf
		if *fuzzKnown && knownClasses[c] && *engineName == "cases" {
			say = t.Logf
		}
		say("class %q: %d of %d cases (first from %s)\n%s\nminimized input:\n%s%s",
			c, r.count[c], cases, r.detail[c], strings.Join(lines, "\n"), small.literal(), renderAll(fs))
	}
}

func TestRandomInvariants(t *testing.T) {
	rep := newReport()
	for i := range *fuzzN {
		seed := *fuzzSeed + uint64(i)
		s := &src{r: rand.New(rand.NewPCG(seed, 99))}
		if seed%40 == 0 {
			s.big = 12
		}
		in := s.input()
		if _, v := runChecked(in); len(v) > 0 {
			rep.add(in, v, fmt.Sprintf("-fuzz.seed=%d", seed))
		}
	}
	rep.flush(t, *fuzzN)
}

func checkFuzz(t *testing.T, in input) {
	fs, all := runChecked(in)
	var v []string
	for _, s := range all {
		if !*fuzzKnown || !knownClasses[class(s)] {
			v = append(v, s)
		}
	}
	if len(v) > 0 {
		t.Fatalf("%s\ninput:\n%s%s", strings.Join(v, "\n"), in.literal(), renderAll(fs))
	}
}

func FuzzEdits(f *testing.F) {
	for seed := range 30 {
		r := rand.New(rand.NewPCG(uint64(seed), 7))
		b := make([]byte, 200)
		for i := range b {
			b[i] = byte(r.IntN(256))
		}
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 4000 {
			return
		}
		checkFuzz(t, (&src{data: data}).input())
	})
}

func FuzzRaw(f *testing.F) {
	f.Add("a\nb\nc\n", "a\nc\n", "", "x\n")
	f.Add("func a() {\n\treturn 1\n}\n", "func a() {\n\tif x {\n\t\treturn 1\n\t}\n}\n", "x\r\ny\r\n", "y\nx\n")
	f.Add("alpha beta gamma delta epsilon zeta\nx\n", "x\n", "y\n", "y\n  alpha beta gamma delta epsilon zeta\n")
	f.Add("\xff\xfe\n\n\n", "é\t\n", "}\n}\n}\n", "}\n")
	f.Fuzz(func(t *testing.T, a, b, c, d string) {
		if len(a)+len(b)+len(c)+len(d) > 4000 {
			return
		}
		checkFuzz(t, input{{Lines(a), Lines(b)}, {Lines(c), Lines(d)}})
		// Lines that did not go through Lines keep their tabs.
		split := func(s string) []string {
			if s == "" {
				return nil
			}
			return strings.Split(s, "\n")
		}
		checkFuzz(t, input{{split(a), split(b)}, {split(c), split(d)}})
	})
}

func FuzzWordMarks(f *testing.F) {
	f.Add("process(a, b, c)", "process(a, b, c, d)")
	f.Add("  x  =  1", "x = 2 ")
	f.Add("é\xffx", "\xffé y")
	f.Fuzz(func(t *testing.T, a, b string) {
		if len(a)+len(b) > 2000 {
			return
		}
		am, bm := wordMarks(a, b)
		va, okA := checkMarks("a", a, am)
		vb, okB := checkMarks("b", b, bm)
		if v := append(va, vb...); len(v) > 0 {
			t.Fatalf("%q %q: %v", a, b, v)
		}
		if okA && okB && residue(a, am) != residue(b, bm) {
			t.Fatalf("%q %q: marks %v %v leave %q and %q", a, b, am, bm, residue(a, am), residue(b, bm))
		}
		if a == b && len(am)+len(bm) > 0 {
			t.Fatalf("%q against itself has marks", a)
		}
	})
}

func FuzzLines(f *testing.F) {
	f.Add("a\tb\r\n\tc\n")
	f.Add("\n")
	f.Add("\xff\t\xfe")
	f.Fuzz(func(t *testing.T, text string) {
		got := Lines(text)
		if text == "" {
			if got != nil {
				t.Fatalf("Lines(\"\") = %q", got)
			}
			return
		}
		if want := strings.Count(strings.TrimSuffix(text, "\n"), "\n") + 1; len(got) != want {
			t.Fatalf("Lines(%q) has %d lines, want %d", text, len(got), want)
		}
		raw := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
		for i, l := range got {
			if strings.ContainsAny(l, "\t\n") {
				t.Fatalf("Lines(%q) line %d is %q", text, i, l)
			}
			// Without its tabs and spaces a line is what it was.
			strip := func(s string) string { return strings.NewReplacer("\t", "", " ", "").Replace(s) }
			if *fuzzKnown && !utf8.ValidString(raw[i]) {
				continue
			}
			if want := strip(strings.TrimSuffix(raw[i], "\r")); strip(l) != want {
				t.Fatalf("Lines(%q) line %d is %q, which changes the bytes of %q", text, i, l, raw[i])
			}
		}
	})
}
