package diff

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// mergeViolations checks what Merge3 promises for any input.
func mergeViolations(base, ours, theirs []string) (v []string) {
	add := func(format string, args ...any) { v = append(v, fmt.Sprintf(format, args...)) }
	merge := func(b, o, t []string) (m []string, c int, ok bool) {
		defer func() {
			if p := recover(); p != nil {
				add("merge-panic: %v", p)
			}
		}()
		m, c = Merge3(slices.Clone(b), slices.Clone(o), slices.Clone(t))
		return m, c, true
	}
	if m, c, ok := merge(base, ours, base); ok && (c != 0 || !slices.Equal(m, ours)) {
		add("merge-theirs-unchanged: got %q with %d conflicts, want ours", m, c)
	}
	if m, c, ok := merge(base, base, theirs); ok && (c != 0 || !slices.Equal(m, theirs)) {
		add("merge-ours-unchanged: got %q with %d conflicts, want theirs", m, c)
	}
	if m, c, ok := merge(base, ours, ours); ok && (c != 0 || !slices.Equal(m, ours)) {
		add("merge-same-change: got %q with %d conflicts, want ours", m, c)
	}
	m, c, ok := merge(base, ours, theirs)
	if !ok {
		return v
	}
	m2, c2, _ := merge(base, ours, theirs)
	if c != c2 || !slices.Equal(m, m2) {
		add("merge-nondeterministic: %q and %q", m, m2)
	}
	r, rc, ok := merge(base, theirs, ours)
	if ok && rc != c {
		add("merge-conflict-count: %d conflicts, %d with the sides swapped", c, rc)
	}
	if ok && c == 0 && rc == 0 && !slices.Equal(m, r) {
		add("merge-asymmetric: %q, and %q with the sides swapped, both without conflicts", m, r)
	}
	// Every merged line comes from one of the three versions.
	for _, l := range m {
		if !slices.Contains(base, l) && !slices.Contains(ours, l) && !slices.Contains(theirs, l) {
			add("merge-invented: line %q", l)
		}
	}
	count := func(s []string, l string) int {
		n := 0
		for _, x := range s {
			if x == l {
				n++
			}
		}
		return n
	}
	// Without a conflict, a line that only one side added is there once.
	if c == 0 {
		for _, l := range ours {
			if count(ours, l) == 1 && count(base, l) == 0 && count(theirs, l) == 0 && count(m, l) != 1 {
				add("merge-lost-ours: ours added %q, the merge has it %d times, without conflict", l, count(m, l))
			}
		}
		for _, l := range theirs {
			if count(theirs, l) == 1 && count(base, l) == 0 && count(ours, l) == 0 && count(m, l) != 1 {
				add("merge-lost-theirs: theirs added %q, the merge has it %d times, without conflict", l, count(m, l))
			}
		}
	}
	return v
}

func minimizeMerge(b, o, t []string, c string) (_, _, _ []string) {
	in := input{{b, o}, {t, nil}}
	in = minimize(in, func(in input) bool {
		if len(in) != 2 || len(in[1][1]) != 0 {
			return false
		}
		for _, s := range mergeViolations(in[0][0], in[0][1], in[1][0]) {
			if class(s) == c {
				return true
			}
		}
		return false
	})
	return in[0][0], in[0][1], in[1][0]
}

func TestRandomMerge(t *testing.T) {
	count := map[string]int{}
	example := map[string][3][]string{}
	for i := range *fuzzN {
		seed := *fuzzSeed + uint64(i)
		s := &src{r: rand.New(rand.NewPCG(seed, 5))}
		var base, ours, theirs []string
		if s.intn(3) == 0 {
			for _, side := range []*[]string{&base, &ours, &theirs} {
				for range s.intn(10) {
					*side = append(*side, tiny[s.intn(len(tiny))])
				}
			}
		} else {
			a, b := s.edited(), s.edited()
			base = a[0][0]
			ours = a[0][1]
			// theirs is another set of edits of the same base.
			s2 := &src{r: rand.New(rand.NewPCG(seed, 6))}
			theirs = slices.Clone(base)
			for range s2.intn(4) {
				at, n := s2.span(len(theirs))
				switch s2.intn(3) {
				case 0:
					theirs = slices.Delete(theirs, at, at+n)
				case 1:
					theirs = slices.Insert(theirs, s2.intn(len(theirs)+1), s2.block()...)
				case 2:
					if n > 0 {
						theirs[at] = s2.editLine(theirs[at])
					}
				}
			}
			_ = b
		}
		seen := map[string]bool{}
		for _, v := range mergeViolations(base, ours, theirs) {
			c := class(v)
			if seen[c] {
				continue
			}
			seen[c] = true
			count[c]++
			if _, ok := example[c]; !ok {
				example[c] = [3][]string{base, ours, theirs}
			}
		}
	}
	for c, n := range count {
		e := example[c]
		b, o, th := minimizeMerge(e[0], e[1], e[2], c)
		m, conflicts := Merge3(b, o, th)
		var lines []string
		for _, s := range mergeViolations(b, o, th) {
			if class(s) == c {
				lines = append(lines, s)
			}
		}
		t.Errorf("class %q: %d of %d cases\n%s\nbase:   %#v\nours:   %#v\ntheirs: %#v\nmerged: %#v, %d conflicts",
			c, n, *fuzzN, strings.Join(lines, "\n"), b, o, th, m, conflicts)
	}
}

func FuzzMerge3(f *testing.F) {
	f.Add("a\nb\nc\n", "a\nx\nc\n", "a\nb\ny\n")
	f.Add("a\n", "", "a\nb\n")
	f.Add("}\n}\n}\n", "}\n}\n", "}\n")
	f.Fuzz(func(t *testing.T, base, ours, theirs string) {
		if len(base)+len(ours)+len(theirs) > 3000 {
			return
		}
		b, o, th := Lines(base), Lines(ours), Lines(theirs)
		if v := mergeViolations(b, o, th); len(v) > 0 {
			m, c := Merge3(b, o, th)
			t.Fatalf("%s\nbase:   %#v\nours:   %#v\ntheirs: %#v\nmerged: %#v, %d conflicts", strings.Join(v, "\n"), b, o, th, m, c)
		}
	})
}
