package diff

import (
	"flag"
	"fmt"
	"math/rand"
	"slices"
	"sort"
	"strings"
	"testing"
)

// truthN is the number of seeds that each generated test runs.
const defaultTruthN = 300

var truthN = flag.Int("truth.n", defaultTruthN, "seeds per generated diff test")

// truthSeed runs a single seed when it is not negative.
var truthSeed = flag.Int("truth.seed", -1, "run only this seed of the generated diff tests")

var genNouns = strings.Fields(`user order cache token buffer client server config record index
	queue batch event frame block shard lease route stream worker policy bucket cursor digest
	header packet region schema target volume`)

var genVerbs = strings.Fields(`load store fetch parse build check close flush merge apply reset
	visit write drain probe align`)

// truthNoClone leaves out the functions that are adapted copies of others.
var truthNoClone = flag.Bool("truth.noclone", false, "generate no near-copies of functions")

// truthBrief leaves the inputs and rows out of the failure reports.
var truthBrief = flag.Bool("truth.brief", false, "report failures without their inputs")

// gen writes Go-like source text. uniq is the chance that a variable name
// gets a number of its own, so a low uniq gives many repeated lines.
type gen struct {
	r     *rand.Rand
	uniq  float64
	n     int
	names map[string]bool
}

func newGen(r *rand.Rand) *gen {
	return &gen{r: r, uniq: []float64{0, 0.2, 0.5, 1}[r.Intn(4)], names: map[string]bool{}}
}

func (g *gen) pick(s []string) string { return s[g.r.Intn(len(s))] }

func (g *gen) v() string {
	s := g.pick(genNouns)
	if g.r.Float64() < g.uniq {
		g.n++
		s += fmt.Sprint(g.n)
	}
	return s
}

func genTitle(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

func (g *gen) call() string { return g.pick(genVerbs) + genTitle(g.v()) }

// fresh returns a word that occurs nowhere else.
func (g *gen) fresh() string {
	g.n++
	return fmt.Sprintf("zz%s%d", g.pick(genNouns), g.n)
}

func (g *gen) block(d, n int) []string {
	var out []string
	for range n {
		out = append(out, g.stmt(d)...)
	}
	return out
}

func (g *gen) stmt(d int) []string {
	in := strings.Repeat("    ", d)
	k := g.r.Intn(100)
	if d >= 3 && k >= 50 && k < 70 {
		k = 0
	}
	switch {
	case k < 22:
		return []string{in + fmt.Sprintf("%s := %s(%s, %s)", g.v(), g.call(), g.v(), g.v())}
	case k < 34:
		return []string{in + fmt.Sprintf("%s.%s(%s)", g.v(), genTitle(g.pick(genVerbs)), g.v())}
	case k < 42:
		return []string{in + fmt.Sprintf("if err := %s(%s); err != nil {", g.call(), g.v()), in + "    return err", in + "}"}
	case k < 50:
		return []string{in + fmt.Sprintf("%s, err := %s(%s)", g.v(), g.call(), g.v()), in + "if err != nil {", in + "    return err", in + "}"}
	case k < 60:
		out := []string{in + fmt.Sprintf("for _, %s := range %s {", g.v(), g.v())}
		out = append(out, g.block(d+1, 1+g.r.Intn(4))...)
		return append(out, in+"}")
	case k < 70:
		out := []string{in + fmt.Sprintf("if %s > %s {", g.v(), g.v())}
		out = append(out, g.block(d+1, 1+g.r.Intn(3))...)
		if g.r.Intn(3) == 0 {
			out = append(out, in+"} else {")
			out = append(out, g.block(d+1, 1+g.r.Intn(3))...)
		}
		return append(out, in+"}")
	case k < 78:
		form := []string{"// %s the %s of the %s", "// %s %s before %s", "// TODO: %s %s, see %s", "// %s when %s has no %s"}[g.r.Intn(4)]
		return []string{in + fmt.Sprintf(form, g.pick(genVerbs), g.v(), g.v())}
	case k < 86:
		return []string{in + fmt.Sprintf("log.Printf(\"%s %s: %%v\", %s)", g.pick(genVerbs), g.pick(genNouns), g.v())}
	case k < 92:
		return []string{in + fmt.Sprintf("defer %s.Close()", g.v())}
	default:
		return []string{in + fmt.Sprintf("if %s == nil {", g.v()), in + "    return nil", in + "}"}
	}
}

// gfn is a generated function.
type gfn struct {
	head  []string   // comment and signature
	stmts [][]string // top-level statements, a blank line being one of its own
	tail  []string   // the final return and the closing brace
}

func (f gfn) size() int {
	n := len(f.head) + len(f.tail)
	for _, s := range f.stmts {
		n += len(s)
	}
	return n
}

func (g *gen) fn(minL, maxL int) gfn {
	want := minL + g.r.Intn(maxL-minL+1)
	name := g.pick(genVerbs) + genTitle(g.pick(genNouns))
	for g.names[name] {
		g.n++
		name = fmt.Sprintf("%s%s%d", g.pick(genVerbs), genTitle(g.pick(genNouns)), g.n)
	}
	g.names[name] = true
	f := gfn{
		head: []string{
			fmt.Sprintf("// %s does the %s for one %s.", name, g.pick(genVerbs), g.pick(genNouns)),
			fmt.Sprintf("func %s(ctx context.Context, %s *%s) error {", name, g.pick(genNouns), genTitle(g.pick(genNouns))),
		},
		tail: []string{"    return nil", "}"},
	}
	for f.size() < want {
		if len(f.stmts) > 0 && len(f.stmts[len(f.stmts)-1][0]) > 0 && g.r.Intn(5) == 0 {
			f.stmts = append(f.stmts, []string{""})
			continue
		}
		f.stmts = append(f.stmts, g.stmt(1))
	}
	if n := len(f.stmts); n > 0 && f.stmts[n-1][0] == "" {
		f.stmts = f.stmts[:n-1]
	}
	return f
}

// oline is a line of the old version of a generated file.
type oline struct {
	id   int
	text string
}

// nline is a line of the new version, with what is known about it.
type nline struct {
	text     string
	src      int    // id of the old line that it was, or -1 for a new line
	moved    bool   // the line is at another place than its old line
	edited   bool   // a word of it changed
	indented bool   // its indentation changed
	word     string // the word that an edit put in
	wild     bool   // any result is accepted for this line
}

type gfile struct {
	old []oline
	new []nline
}

// guard says that the lines of moved went past the lines of jumped. The
// move is the true edit only while jumped holds clearly more than moved.
type guard struct{ moved, jumped []int }

// scen is a generated input whose true edit is known.
type scen struct {
	files   []*gfile
	wildOld map[int]bool
	guards  []guard
	nextID  int
}

func (s *scen) clone() *scen {
	c := *s
	c.files = make([]*gfile, len(s.files))
	for i, f := range s.files {
		c.files[i] = &gfile{slices.Clone(f.old), slices.Clone(f.new)}
	}
	return &c
}

func (s *scen) addOld(f int, text string) int {
	id := s.nextID
	s.nextID++
	s.files[f].old = append(s.files[f].old, oline{id, text})
	s.files[f].new = append(s.files[f].new, nline{text: text, src: id})
	return id
}

func (s *scen) pos(f, id int) int {
	return slices.IndexFunc(s.files[f].new, func(l nline) bool { return l.src == id })
}

// cut removes the new lines that came from ids and returns them.
func (s *scen) cut(f int, ids []int) []nline {
	var out []nline
	for _, id := range ids {
		if p := s.pos(f, id); p >= 0 {
			out = append(out, s.files[f].new[p])
			s.files[f].new = slices.Delete(s.files[f].new, p, p+1)
		}
	}
	return out
}

// put inserts items before the new line that came from id, or at the end
// of the file when id is negative.
func (s *scen) put(f, id int, items []nline) {
	p := len(s.files[f].new)
	if id >= 0 {
		p = s.pos(f, id)
		if p < 0 {
			panic("anchor is gone")
		}
	}
	s.files[f].new = slices.Insert(s.files[f].new, p, items...)
}

func (s *scen) build() []*File {
	out := make([]*File, len(s.files))
	for i, f := range s.files {
		out[i] = &File{}
		for _, l := range f.old {
			out[i].Old = append(out[i].Old, l.text)
		}
		for _, l := range f.new {
			out[i].New = append(out[i].New, l.text)
		}
	}
	return out
}

// mirror returns the scenario that leads from the new version back to the
// old one.
func (s *scen) mirror() *scen {
	m := &scen{wildOld: map[int]bool{}}
	newID := map[int]int{} // old id to the id of the new line that it became
	at := map[int]*nline{} // old id to that new line
	for _, f := range s.files {
		g := &gfile{}
		for i := range f.new {
			l := &f.new[i]
			id := m.nextID
			m.nextID++
			g.old = append(g.old, oline{id, l.text})
			m.wildOld[id] = l.wild
			if l.src >= 0 {
				newID[l.src], at[l.src] = id, l
			}
		}
		m.files = append(m.files, g)
	}
	for i, f := range s.files {
		for _, l := range f.old {
			n := nline{text: l.text, src: -1, wild: s.wildOld[l.id]}
			if o := at[l.id]; o != nil {
				n.src, n.moved, n.edited, n.indented = newID[l.id], o.moved, o.edited, o.indented
			}
			m.files[i].new = append(m.files[i].new, n)
		}
	}
	return m
}

// st is what a diff says about one line.
type st struct {
	kind  byte // 'c' unchanged, '~' edited in place, '-' '+' deleted or inserted, '<' '>' moved
	file  int  // file and line of the other side, for all kinds but '-' and '+'
	line  int
	marks bool // a moved line has marked words
}

func (s *scen) expect() (old, new [][]st) {
	type loc struct{ f, i int }
	oldAt := map[int]loc{}
	for f, file := range s.files {
		old = append(old, make([]st, len(file.old)))
		new = append(new, make([]st, len(file.new)))
		for i, l := range file.old {
			oldAt[l.id] = loc{f, i}
			old[f][i] = st{kind: '-'}
		}
	}
	for f, file := range s.files {
		for j, l := range file.new {
			if l.src < 0 {
				new[f][j] = st{kind: '+'}
				continue
			}
			o := oldAt[l.src]
			switch {
			case l.moved:
				new[f][j] = st{'>', o.f, o.i, l.edited}
				old[o.f][o.i] = st{'<', f, j, l.edited}
			case l.text == s.files[o.f].old[o.i].text:
				new[f][j], old[o.f][o.i] = st{'c', o.f, o.i, false}, st{'c', f, j, false}
			default:
				new[f][j], old[o.f][o.i] = st{'~', o.f, o.i, false}, st{'~', f, j, false}
			}
		}
	}
	return old, new
}

func actual(files []*File) (old, new [][]st) {
	for f, file := range files {
		old = append(old, make([]st, len(file.Old)))
		new = append(new, make([]st, len(file.New)))
		for _, r := range file.Rows {
			switch r.Kind {
			case Context:
				old[f][r.Old], new[f][r.New] = st{'c', f, r.New, false}, st{'c', f, r.Old, false}
			case Change:
				old[f][r.Old], new[f][r.New] = st{'~', f, r.New, false}, st{'~', f, r.Old, false}
			case Delete:
				old[f][r.Old] = st{kind: '-'}
				if r.MovedTo != nil {
					old[f][r.Old] = st{'<', r.MovedTo.File, r.MovedTo.Line, len(r.OldMarks) > 0}
				}
			case Insert:
				new[f][r.New] = st{kind: '+'}
				if r.MovedFrom != nil {
					new[f][r.New] = st{'>', r.MovedFrom.File, r.MovedFrom.Line, len(r.NewMarks) > 0}
				}
			}
		}
	}
	return old, new
}

// wellFormed checks what must hold for any input.
func wellFormed(files []*File) error {
	for f, file := range files {
		o, n, added, removed := 0, 0, 0, 0
		for i, r := range file.Rows {
			if r.Kind == Insert || r.Kind == Change {
				added++
			}
			if r.Kind == Delete || r.Kind == Change {
				removed++
			}
			if r.Kind != Insert {
				if r.Old != o {
					return fmt.Errorf("file %d row %d: old line %d, want %d", f, i, r.Old, o)
				}
				o++
			} else if r.Old != -1 {
				return fmt.Errorf("file %d row %d: insert with old line", f, i)
			}
			if r.Kind != Delete {
				if r.New != n {
					return fmt.Errorf("file %d row %d: new line %d, want %d", f, i, r.New, n)
				}
				n++
			} else if r.New != -1 {
				return fmt.Errorf("file %d row %d: delete with new line", f, i)
			}
			if r.Kind == Context && file.Old[r.Old] != file.New[r.New] {
				return fmt.Errorf("file %d row %d: context lines differ", f, i)
			}
			if r.Kind == Change && file.Old[r.Old] == file.New[r.New] {
				return fmt.Errorf("file %d row %d: change of equal lines", f, i)
			}
			if (r.MovedTo != nil) != (r.Kind == Delete && r.MovedTo != nil) || (r.MovedFrom != nil) != (r.Kind == Insert && r.MovedFrom != nil) {
				return fmt.Errorf("file %d row %d: move on kind %d", f, i, r.Kind)
			}
			for side, marks := range [][]Mark{r.OldMarks, r.NewMarks} {
				text, end := "", 0
				if side == 0 && r.Old >= 0 {
					text = file.Old[r.Old]
				} else if side == 1 && r.New >= 0 {
					text = file.New[r.New]
				}
				for _, m := range marks {
					if m.Start < end || m.End <= m.Start || m.End > len(text) {
						return fmt.Errorf("file %d row %d: bad marks %v for %q", f, i, marks, text)
					}
					end = m.End
				}
			}
			if m := r.MovedTo; m != nil {
				var back *Row
				for k := range files[m.File].Rows {
					if q := &files[m.File].Rows[k]; q.New == m.Line && q.Kind == Insert {
						back = q
					}
				}
				if back == nil || back.MovedFrom == nil || *back.MovedFrom != (Move{f, r.Old}) {
					return fmt.Errorf("file %d row %d: MovedTo %v has no MovedFrom back", f, i, *m)
				}
				a, b := strings.TrimSpace(file.Old[r.Old]), strings.TrimSpace(files[m.File].New[m.Line])
				if (a != b) != (len(r.OldMarks) > 0 || len(back.NewMarks) > 0) {
					return fmt.Errorf("file %d row %d: moved %q to %q, marks %v %v", f, i, a, b, r.OldMarks, back.NewMarks)
				}
			}
			if m := r.MovedFrom; m != nil {
				ok := false
				for _, q := range files[m.File].Rows {
					ok = ok || q.Old == m.Line && q.Kind == Delete && q.MovedTo != nil && *q.MovedTo == (Move{f, r.New})
				}
				if !ok {
					return fmt.Errorf("file %d row %d: MovedFrom %v has no MovedTo back", f, i, *m)
				}
			}
		}
		if o != len(file.Old) || n != len(file.New) {
			return fmt.Errorf("file %d: rows cover %d old and %d new lines of %d and %d", f, o, n, len(file.Old), len(file.New))
		}
		if added != file.Added || removed != file.Removed {
			return fmt.Errorf("file %d: Added %d Removed %d, rows say %d %d", f, file.Added, file.Removed, added, removed)
		}
	}
	return nil
}

// mismatch is one line whose result is not the true edit.
type mismatch struct {
	sig     string
	file    int
	line    int
	oldSide bool
}

// diffTruth compares the result with the true edit. Blank lines are not
// compared: a blank line between functions belongs to either of them.
func (s *scen) diffTruth(files []*File) []mismatch {
	var out []mismatch
	if err := wellFormed(files); err != nil {
		return []mismatch{{sig: "malformed: " + err.Error()}}
	}
	wantOld, wantNew := s.expect()
	gotOld, gotNew := actual(files)
	cmp := func(side string, want, got st) string {
		switch {
		case want.kind != got.kind:
			return fmt.Sprintf("%s line: want %c got %c", side, want.kind, got.kind)
		case want.kind != '-' && want.kind != '+' && (want.file != got.file || want.line != got.line):
			return fmt.Sprintf("%s line: %c with the wrong partner", side, want.kind)
		case want.marks != got.marks:
			return fmt.Sprintf("%s line: %c marks want %v got %v", side, want.kind, want.marks, got.marks)
		}
		return ""
	}
	for f, file := range s.files {
		for i, l := range file.old {
			if strings.TrimSpace(l.text) == "" || s.wildOld[l.id] {
				continue
			}
			if sig := cmp("old", wantOld[f][i], gotOld[f][i]); sig != "" {
				out = append(out, mismatch{sig, f, i, true})
			}
		}
		for j, l := range file.new {
			if strings.TrimSpace(l.text) == "" || l.wild {
				continue
			}
			if sig := cmp("new", wantNew[f][j], gotNew[f][j]); sig != "" {
				out = append(out, mismatch{sig, f, j, false})
				continue
			}
			// The marks of an edited line are the word that the edit put in.
			if l.edited && l.word != "" {
				for _, r := range files[f].Rows {
					if r.New != j {
						continue
					}
					var got []string
					for _, m := range r.NewMarks {
						got = append(got, l.text[m.Start:m.End])
					}
					if strings.Join(got, "|") != l.word {
						out = append(out, mismatch{fmt.Sprintf("new line: marks are not the edited word"), f, j, false})
					}
				}
			}
		}
	}
	return out
}

// scattered describes how the lines of the short side of a replaced block
// are apart in the rows, or returns "" when they are together. The rows of
// the short side are apart when rows that hold only a line of the long
// side come between them.
func (s *scen) scattered(files []*File) string {
	for f, file := range s.files {
		wildNew, wildOld := map[int]bool{}, map[int]bool{}
		for j, l := range file.new {
			if l.wild {
				wildNew[j] = true
			}
		}
		for i, l := range file.old {
			if s.wildOld[l.id] {
				wildOld[i] = true
			}
		}
		if len(wildNew) == 0 || len(wildOld) == 0 {
			continue
		}
		short := func(r Row) bool {
			if len(wildOld) < len(wildNew) {
				return wildOld[r.Old]
			}
			return wildNew[r.New]
		}
		// The rows of the short side that are unchanged or edited lines
		// are what the long side is split around.
		// Unchanged lines at the start and the end of the block are its
		// common prefix and suffix, and split nothing.
		rows := files[f].Rows
		in := func(r Row) bool { return r.Old >= 0 && wildOld[r.Old] || r.New >= 0 && wildNew[r.New] }
		for len(rows) > 0 && (!in(rows[0]) || rows[0].Kind == Context) {
			rows = rows[1:]
		}
		for len(rows) > 0 && (!in(rows[len(rows)-1]) || rows[len(rows)-1].Kind == Context) {
			rows = rows[:len(rows)-1]
		}
		runs, gap := 0, true
		has := map[string]bool{}
		for _, r := range rows {
			if !short(r) {
				gap = true
				continue
			}
			if gap {
				runs++
			}
			gap = false
			switch {
			case r.Kind == Context && weight(file.new[r.New].text) == 0:
				has["unchanged brace"] = true
			case r.Kind == Context:
				has["unchanged line with text"] = true
			case r.Kind == Change:
				has["edited pair"] = true
			}
		}
		if runs > 1 {
			var keys []string
			for k := range has {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			return "replacement is scattered around: " + strings.Join(keys, ", ")
		}
	}
	return ""
}

func (s *scen) guardsHold() bool {
	inPlace := map[int]bool{}
	for _, f := range s.files {
		for _, l := range f.new {
			if l.src >= 0 && !l.moved && strings.TrimSpace(l.text) != "" {
				inPlace[l.src] = true
			}
		}
	}
	text := map[int]string{}
	for _, f := range s.files {
		for _, l := range f.old {
			text[l.id] = l.text
		}
	}
	for _, g := range s.guards {
		moved, jumped := 0, 0
		for _, id := range g.moved {
			if strings.TrimSpace(text[id]) != "" {
				moved++
			}
		}
		for _, id := range g.jumped {
			if inPlace[id] {
				jumped++
			}
		}
		if 2*jumped < 3*moved+4 {
			return false
		}
	}
	return true
}

// shrink removes unchanged lines from the scenario while bad still holds.
func (s *scen) shrink(bad func(*scen) bool) *scen {
	units := func(s *scen) []int {
		var out []int
		for _, f := range s.files {
			text := map[int]string{}
			for _, l := range f.old {
				text[l.id] = l.text
			}
			for _, l := range f.new {
				if t, ok := text[l.src]; ok && !l.moved && !l.edited && !l.indented && !l.wild && t == l.text {
					out = append(out, l.src)
				}
			}
		}
		return out
	}
	without := func(s *scen, ids []int) *scen {
		c := s.clone()
		for _, f := range c.files {
			f.old = slices.DeleteFunc(f.old, func(l oline) bool { return slices.Contains(ids, l.id) })
			f.new = slices.DeleteFunc(f.new, func(l nline) bool { return slices.Contains(ids, l.src) })
		}
		return c
	}
	for size := len(units(s)) / 2; size >= 1; {
		progress := false
		u := units(s)
		for at := 0; at < len(u); {
			end := min(at+size, len(u))
			if c := without(s, u[at:end]); c.guardsHold() && bad(c) {
				s, progress = c, true
				u = slices.Delete(slices.Clone(u), at, end)
				continue
			}
			at = end
		}
		if size == 1 && !progress {
			break
		}
		if size > 1 {
			size /= 2
		}
	}
	return s
}

// describe prints the inputs as Go string literals with the result.
func (s *scen) describe(files []*File, mm []mismatch, input bool) string {
	var b strings.Builder
	wantOld, wantNew := s.expect()
	gotOld, gotNew := actual(files)
	for f, file := range files {
		if !input || *truthBrief {
			break
		}
		fmt.Fprintf(&b, "file %d Old: %s\nfile %d New: %s\nfile %d rows:\n%s", f, genLiteral(file.Old), f, genLiteral(file.New), f, render(file))
	}
	for _, m := range mm {
		if m.sig[:3] == "mal" {
			continue
		}
		if m.oldSide {
			fmt.Fprintf(&b, "  file %d old line %d %q: want %s, got %s\n", m.file, m.line, files[m.file].Old[m.line], wantOld[m.file][m.line], gotOld[m.file][m.line])
		} else {
			fmt.Fprintf(&b, "  file %d new line %d %q: want %s, got %s\n", m.file, m.line, files[m.file].New[m.line], wantNew[m.file][m.line], gotNew[m.file][m.line])
		}
	}
	return b.String()
}

func (x st) String() string {
	switch x.kind {
	case '-', '+':
		return string(x.kind)
	case '<', '>':
		return fmt.Sprintf("%c@%d:%d marks=%v", x.kind, x.file, x.line, x.marks)
	}
	return fmt.Sprintf("%c with line %d", x.kind, x.line)
}

func genLiteral(lines []string) string {
	return fmt.Sprintf("%q", joinLines(lines))
}

// tcase is a scenario with the checks that apply to it.
type tcase struct {
	s *scen
	// contiguous says that the short side of the replaced block must be
	// together in the rows.
	contiguous bool
}

func (tc *tcase) sigs(s *scen) (map[string]bool, []*File, []mismatch) {
	files := s.build()
	diffFiles(files)
	mm := s.diffTruth(files)
	out := map[string]bool{}
	for _, m := range mm {
		out[m.sig] = true
	}
	if sc := s.scattered(files); tc.contiguous && sc != "" {
		out[sc] = true
	}
	return out, files, mm
}

// runTruth runs a scenario builder on many seeds, forward and mirrored, and
// reports each kind of wrong result with its rate and a shrunk example.
func runTruth(t *testing.T, build func(r *rand.Rand) *tcase) {
	type hit struct {
		seeds  []int
		count  int
		seed   int
		mirror bool
	}
	hits := map[string]*hit{}
	total, bad := 0, 0
	lo, hi := 0, *truthN
	if *truthSeed >= 0 {
		lo, hi = *truthSeed, *truthSeed+1
	}
	make := func(seed int) *tcase {
		r := rand.New(rand.NewSource(int64(seed)))
		for range 200 {
			if tc := build(r); tc != nil && tc.s.guardsHold() {
				return tc
			}
		}
		return nil
	}
	for seed := lo; seed < hi; seed++ {
		tc := make(seed)
		if tc == nil {
			continue
		}
		for _, mirror := range []bool{false, true} {
			s := tc.s
			if mirror {
				s = s.mirror()
			}
			total++
			sigs, _, _ := tc.sigs(s)
			if len(sigs) > 0 {
				bad++
			}
			for sig := range sigs {
				if hits[sig] == nil {
					hits[sig] = &hit{seed: seed, mirror: mirror}
				}
				hits[sig].count++
				if len(hits[sig].seeds) < 12 {
					hits[sig].seeds = append(hits[sig].seeds, seed)
				}
			}
		}
	}
	t.Logf("%d of %d cases wrong", bad, total)
	say := t.Errorf
	if withinBaseline(t, bad) {
		if !*truthReport {
			return
		}
		say = t.Logf
	}
	var keys []string
	for k := range hits {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	seen := map[string]bool{}
	for _, sig := range keys {
		h := hits[sig]
		tc := make(h.seed)
		view := func(s *scen) *scen {
			if h.mirror {
				return s.mirror()
			}
			return s
		}
		small := tc.s.shrink(func(s *scen) bool {
			sigs, _, _ := tc.sigs(view(s))
			return sigs[sig]
		})
		s := view(small)
		_, files, mm := tc.sigs(s)
		mm = slices.DeleteFunc(mm, func(m mismatch) bool { return m.sig != sig })
		if len(mm) > 4 {
			mm = mm[:4]
		}
		text := s.describe(files, nil, true)
		if seen[text] {
			text = "(same input as above)\n"
		}
		seen[text] = true
		say("%q in %d of %d cases, seeds %v, first with mirror %v, shrunk:\n%s%s", sig, h.count, total, h.seeds, h.mirror, text, s.describe(files, mm, false))
	}
}
