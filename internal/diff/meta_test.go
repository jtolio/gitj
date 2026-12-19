package diff

import (
	"fmt"
	"math/rand"
	"slices"
	"sort"
	"strings"
	"testing"
)

// opNoise makes a small edit at a random place: it deletes lines, inserts
// a statement, changes a word, or repeats a line.
func (w *world) opNoise() bool {
	r := w.g.r
	f := r.Intn(len(w.files))
	lines := w.files[f].new
	if len(lines) < 8 {
		return false
	}
	at := 2 + r.Intn(len(lines)-6)
	switch r.Intn(4) {
	case 0:
		w.files[f].new = slices.Delete(lines, at, at+1+r.Intn(4))
	case 1:
		var add []nline
		for _, l := range w.g.stmt(1 + r.Intn(2)) {
			add = append(add, nline{text: l, src: -1})
		}
		w.files[f].new = slices.Insert(lines, at, add...)
	case 2:
		if text, _, ok := w.g.editWord(lines[at].text); ok {
			lines[at].text, lines[at].edited = text, true
		}
	case 3:
		w.files[f].new = slices.Insert(lines, at, nline{text: lines[at].text, src: -1})
	}
	return true
}

// randomCase builds files with one to four edits of any kind.
func randomCase(r *rand.Rand) *tcase {
	w := newWorld(r, 1+r.Intn(3))
	// The noise comes last: it may delete the lines that the other edits
	// find their places by.
	n, noise := r.Intn(4), 0
	for done := 0; done < n; {
		if r.Intn(3) == 0 {
			noise++
			done++
			continue
		}
		c := truthOps[r.Intn(len(truthOps))]
		if c.nfiles > len(w.fns) {
			continue
		}
		if !c.op(w) {
			return nil
		}
		done++
	}
	if n == noise {
		noise++
	}
	for range noise {
		w.opNoise()
	}
	w.guards = nil
	return w.tcase()
}

// runMeta runs a property on many random inputs. eval returns the kinds
// of violation that an input shows, and a description of the input.
func runMeta(t *testing.T, eval func(s *scen, seed int) (map[string]bool, string)) {
	type hit struct {
		seeds []int
		count int
	}
	hits := map[string]*hit{}
	total, bad := 0, 0
	lo, hi := 0, *truthN
	if *truthSeed >= 0 {
		lo, hi = *truthSeed, *truthSeed+1
	}
	make := func(seed int) *tcase {
		r := rand.New(rand.NewSource(int64(seed)))
		for {
			if tc := randomCase(r); tc != nil {
				return tc
			}
		}
	}
	for seed := lo; seed < hi; seed++ {
		sigs, _ := eval(make(seed).s, seed)
		if sigs == nil {
			continue // the property does not apply to this input
		}
		total++
		if len(sigs) > 0 {
			bad++
		}
		for sig := range sigs {
			if hits[sig] == nil {
				hits[sig] = &hit{}
			}
			hits[sig].count++
			if len(hits[sig].seeds) < 12 {
				hits[sig].seeds = append(hits[sig].seeds, seed)
			}
		}
	}
	t.Logf("%d of %d cases differ", bad, total)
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
		seed := h.seeds[0]
		small := make(seed).s.shrink(func(s *scen) bool {
			sigs, _ := eval(s, seed)
			return sigs[sig]
		})
		_, text := eval(small, seed)
		if seen[text] {
			text = "(same input as above)\n"
		}
		seen[text] = true
		say("%q in %d of %d cases, seeds %v, shrunk:\n%s", sig, h.count, total, h.seeds, text)
	}
}

// lineClass names a line by how much it says about where it belongs.
func lineClass(l string) string {
	switch {
	case strings.TrimSpace(l) == "":
		return "blank line"
	case weight(l) == 0:
		return "brace"
	}
	return "line with text"
}

// Swapping the old and the new version must mirror the result: deleted
// lines become inserted ones, and a line moved to a place becomes a line
// moved from it.
func TestMetaSwap(t *testing.T) {
	runMeta(t, func(s *scen, _ int) (map[string]bool, string) {
		a := s.build()
		b := make([]*File, len(a))
		for i, f := range a {
			b[i] = &File{Old: f.New, New: f.Old}
		}
		diffFiles(a)
		diffFiles(b)
		sigs := map[string]bool{}
		aOld, aNew := actual(a)
		bOld, bNew := actual(b)
		mirror := map[byte]byte{'c': 'c', '~': '~', '-': '+', '+': '-', '<': '>', '>': '<'}
		var notes []string
		cmp := func(f, i int, text string, x, y st) {
			y.kind = mirror[y.kind]
			if x == y {
				return
			}
			sig := fmt.Sprintf("%c becomes %c when swapped, %s", x.kind, mirror[y.kind], lineClass(text))
			if x.kind == y.kind {
				sig = fmt.Sprintf("%c differs in partner or marks when swapped, %s", x.kind, lineClass(text))
			}
			sigs[sig] = true
			notes = append(notes, fmt.Sprintf("  file %d %q: %s, swapped %s (%s)\n", f, text, x, y, sig))
		}
		for f := range a {
			for i, x := range aOld[f] {
				cmp(f, i, a[f].Old[i], x, bNew[f][i])
			}
			for j, x := range aNew[f] {
				cmp(f, j, a[f].New[j], x, bOld[f][j])
			}
		}
		// The marks of a pair must swap sides too.
		for f := range a {
			marks := map[[2]int][2]string{}
			for _, r := range a[f].Rows {
				if r.Kind == Change {
					marks[[2]int{r.Old, r.New}] = [2]string{fmt.Sprint(r.OldMarks), fmt.Sprint(r.NewMarks)}
				}
			}
			for _, r := range b[f].Rows {
				if m, ok := marks[[2]int{r.New, r.Old}]; ok && r.Kind == Change && m != [2]string{fmt.Sprint(r.NewMarks), fmt.Sprint(r.OldMarks)} {
					sigs["marks of an edited pair differ when swapped"] = true
					notes = append(notes, fmt.Sprintf("  file %d %q => %q: marks %v, swapped %v %v\n", f, a[f].Old[r.New], a[f].New[r.Old], m, r.NewMarks, r.OldMarks))
				}
			}
		}
		var text strings.Builder
		for f := range a {
			fmt.Fprintf(&text, "file %d Old: %s\nfile %d New: %s\nfile %d rows:\n%sfile %d rows with Old and New swapped:\n%s", f, genLiteral(a[f].Old), f, genLiteral(a[f].New), f, render(a[f]), f, render(b[f]))
		}
		if len(notes) > 6 {
			notes = notes[:6]
		}
		return sigs, text.String() + strings.Join(notes, "")
	})
}

// rowKeys prints the rows of each file with file and line numbers mapped,
// so that the rows of two calls can be compared. A map returns -2 for a
// line that the other call does not have, and rows of such lines are left
// out. shift is subtracted from the marks.
func rowKeys(files []*File, fileMap []int, oldMap, newMap func(f, i int) int, shift int) [][]string {
	out := make([][]string, len(files))
	for f, file := range files {
		if fileMap[f] < 0 {
			continue
		}
		var keys []string
		for _, r := range file.Rows {
			o, n := -1, -1
			if r.Old >= 0 {
				o = oldMap(f, r.Old)
			}
			if r.New >= 0 {
				n = newMap(f, r.New)
			}
			if o == -2 || n == -2 {
				continue
			}
			text := ""
			if r.New >= 0 {
				text = file.New[r.New]
			} else {
				text = file.Old[r.Old]
			}
			k := fmt.Sprintf("%c old %d new %d", " -+~"[r.Kind], o, n)
			// The part of a mark inside the added indentation is cut off.
			for _, m := range r.OldMarks {
				if m.End > shift {
					k += fmt.Sprintf(" o[%d,%d]", max(m.Start-shift, 0), m.End-shift)
				}
			}
			for _, m := range r.NewMarks {
				if m.End > shift {
					k += fmt.Sprintf(" n[%d,%d]", max(m.Start-shift, 0), m.End-shift)
				}
			}
			if m := r.MovedTo; m != nil {
				k += fmt.Sprintf(" to %d:%d", fileMap[m.File], newMap(m.File, m.Line))
			}
			if m := r.MovedFrom; m != nil {
				k += fmt.Sprintf(" from %d:%d", fileMap[m.File], oldMap(m.File, m.Line))
			}
			keys = append(keys, k+" | "+strings.TrimSpace(text))
		}
		out[fileMap[f]] = keys
	}
	return out
}

// compareRows reports the first row of each file that differs between the
// base call and the variant.
func compareRows(base, variant [][]string, sigs map[string]bool, what string) string {
	var notes strings.Builder
	for f := range base {
		for k := 0; k < len(base[f]) || k < len(variant[f]); k++ {
			x, y := "(no row)", "(no row)"
			if k < len(base[f]) {
				x = base[f][k]
			}
			if k < len(variant[f]) {
				y = variant[f][k]
			}
			if x == y {
				continue
			}
			text := x[strings.Index(x, "|")+1:]
			sig := fmt.Sprintf("%s: a %q row becomes %q, %s", what, x[:1], y[:1], lineClass(text))
			if x[:1] == y[:1] {
				sig = fmt.Sprintf("%s: a %q row changes its partner, move or marks, %s", what, x[:1], lineClass(text))
			}
			sigs[sig] = true
			fmt.Fprintf(&notes, "  file %d row %d: %s\n            variant: %s\n", f, k, x, y)
			break
		}
	}
	return notes.String()
}

func identity(f, i int) int { return i }

func describeFiles(files []*File) string {
	var b strings.Builder
	if *truthBrief {
		return ""
	}
	for f, file := range files {
		fmt.Fprintf(&b, "file %d Old: %s\nfile %d New: %s\nfile %d rows:\n%s", f, genLiteral(file.Old), f, genLiteral(file.New), f, render(file))
	}
	return b.String()
}

func baseRows(s *scen) ([]*File, [][]string) {
	files := s.build()
	diffFiles(files)
	ident := make([]int, len(files))
	for i := range ident {
		ident[i] = i
	}
	return files, rowKeys(files, ident, identity, identity, 0)
}

// The order of the files of a call must not change the rows of any file.
func TestMetaFileOrder(t *testing.T) {
	runMeta(t, func(s *scen, seed int) (map[string]bool, string) {
		sigs := map[string]bool{}
		files, base := baseRows(s)
		if len(files) < 2 {
			return nil, ""
		}
		perm := rand.New(rand.NewSource(int64(seed))).Perm(len(files))
		in := s.build()
		variant := make([]*File, len(files))
		for i, p := range perm {
			variant[p] = in[i]
		}
		diffFiles(variant)
		// File i of the base call is file perm[i] of the variant.
		inv := make([]int, len(perm))
		for i, p := range perm {
			inv[p] = i
		}
		notes := compareRows(base, rowKeys(variant, inv, identity, identity, 0), sigs, "files reordered")
		return sigs, fmt.Sprintf("%svariant order: base file i is at %v\n%s", describeFiles(files), perm, notes)
	})
}

// unrelated returns the old and new version of a file whose names occur
// nowhere else, with one edit.
func unrelated(seed int) *gfile {
	r := rand.New(rand.NewSource(int64(seed) + 7919))
	for {
		w := newWorld(r, 1)
		renumber(w.scen, 100000)
		if truthOps[10+r.Intn(5)].op(w) {
			return w.files[0]
		}
	}
}

// renumber gives every name of the scenario a suffix that no other
// generated file uses.
func renumber(s *scen, base int) {
	fix := func(l string) string {
		var b strings.Builder
		for _, t := range tokens(l) {
			w := l[t.Start:t.End]
			b.WriteString(w)
			if runeClass(rune(w[0])) == 1 && !keywords[strings.ToLower(w)] && w != "err" && w != "log" && w != "Printf" && w != "ctx" && w != "context" && w != "Context" && w != "error" && w != "v" && w != "Close" && w != "_" {
				b.WriteString("Q")
			}
		}
		return b.String()
	}
	for _, f := range s.files {
		for i := range f.old {
			f.old[i].text = fix(f.old[i].text)
		}
		for i := range f.new {
			f.new[i].text = fix(f.new[i].text)
		}
	}
}

// A file that shares no code with the others must not change their rows.
func TestMetaUnrelatedFile(t *testing.T) {
	runMeta(t, func(s *scen, seed int) (map[string]bool, string) {
		sigs := map[string]bool{}
		files, base := baseRows(s)
		extra := &scen{files: []*gfile{unrelated(seed)}}
		in := s.build()
		fileMap := []int{}
		var variant []*File
		if seed%2 == 0 {
			variant = append(extra.build(), in...)
			fileMap = append(fileMap, -1)
		}
		for i := range in {
			fileMap = append(fileMap, i)
		}
		if seed%2 == 1 {
			variant = append(in, extra.build()...)
			fileMap = append(fileMap, -1)
		}
		diffFiles(variant)
		keys := rowKeys(variant, fileMap, identity, identity, 0)[:len(base)]
		notes := compareRows(base, keys, sigs, "unrelated file added")
		return sigs, describeFiles(files) + "unrelated file:\n" + describeFiles(extra.build()) + notes
	})
}

// An unchanged function with names of its own, added at the start or the
// end of a file, must not change the rows of the rest.
func TestMetaUnrelatedFunction(t *testing.T) {
	runMeta(t, func(s *scen, seed int) (map[string]bool, string) {
		sigs := map[string]bool{}
		files, base := baseRows(s)
		g := newGen(rand.New(rand.NewSource(int64(seed) + 104729)))
		g.uniq, g.n = 1, 500000
		fn := g.fn(5, 30)
		var add []string
		add = append(add, fn.head...)
		for _, st := range fn.stmts {
			add = append(add, st...)
		}
		add = append(add, fn.tail...)
		variant := s.build()
		v := variant[0]
		// The function goes to the end of the file, or to its start when
		// the edit reaches the end. A case whose edits reach both is left out.
		rows := files[0].Rows
		calm := func(rows []Row) bool {
			for _, r := range rows {
				if r.Kind != Context {
					return false
				}
			}
			return len(rows) > 0
		}
		atEnd := calm(rows[max(0, len(rows)-8):])
		if !atEnd && !calm(rows[:min(len(rows), 10)]) {
			return nil, ""
		}
		shift := 0
		if atEnd {
			v.Old = append(append(slices.Clone(v.Old), ""), add...)
			v.New = append(append(slices.Clone(v.New), ""), add...)
		} else {
			// After the package line and the blank line under it.
			add = append(add, "")
			shift = len(add)
			v.Old = slices.Insert(slices.Clone(v.Old), 2, add...)
			v.New = slices.Insert(slices.Clone(v.New), 2, add...)
		}
		diffFiles(variant)
		ident := make([]int, len(variant))
		for i := range ident {
			ident[i] = i
		}
		line := func(n int) func(f, i int) int {
			return func(f, i int) int {
				switch {
				case f != 0:
					return i
				case atEnd && i >= n:
					return -2
				case atEnd || i < 2:
					return i
				case i < 2+shift:
					return -2
				}
				return i - shift
			}
		}
		got := rowKeys(variant, ident, line(len(files[0].Old)), line(len(files[0].New)), 0)
		where := "unrelated function added at the start"
		if atEnd {
			where = "unrelated function added at the end"
		}
		notes := compareRows(base, got, sigs, where)
		return sigs, describeFiles(files) + where + ": " + genLiteral(add) + "\n" + notes
	})
}

// Indenting every line of both versions by the same amount must not
// change the rows.
func TestMetaIndent(t *testing.T) {
	runMeta(t, func(s *scen, seed int) (map[string]bool, string) {
		sigs := map[string]bool{}
		files, base := baseRows(s)
		by := []int{2, 4, 8}[seed%3]
		variant := s.build()
		for _, f := range variant {
			for _, lines := range [][]string{f.Old, f.New} {
				for i, l := range lines {
					if l != "" {
						lines[i] = strings.Repeat(" ", by) + l
					}
				}
			}
		}
		diffFiles(variant)
		ident := make([]int, len(variant))
		for i := range ident {
			ident[i] = i
		}
		notes := compareRows(base, rowKeys(variant, ident, identity, identity, by), sigs, "both versions indented")
		// An edited pair whose indentation changed has the whole
		// indentation of both lines marked, with the part that they share.
		for f, file := range variant {
			for _, r := range file.Rows {
				if r.Kind == Change && len(r.OldMarks) > 0 && len(r.NewMarks) > 0 && r.OldMarks[0].Start == 0 && r.NewMarks[0].Start == 0 && r.OldMarks[0].End >= by && r.NewMarks[0].End >= by {
					sigs["both versions indented: the marks of an edited pair cover the indentation that both lines share"] = true
					notes += fmt.Sprintf("  file %d: ~ %s => %s\n", f, bracket(file.Old[r.Old], r.OldMarks), bracket(file.New[r.New], r.NewMarks))
					break
				}
			}
		}
		return sigs, fmt.Sprintf("%sindented by %d:\n%s", describeFiles(files), by, notes)
	})
}
