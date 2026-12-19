package diff

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestLargeInputs runs inputs that are large in one dimension each, checks
// their structure and reports the time of Files.
func TestLargeInputs(t *testing.T) {
	rep := func(n int, f func(i int) string) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = f(i)
		}
		return out
	}
	same := func(s string) func(int) string { return func(int) string { return s } }
	long := func(tag string, words int) func(int) string {
		return func(i int) string {
			var b strings.Builder
			for w := range words {
				fmt.Fprintf(&b, "%s%d_%d ", tag, i, w)
			}
			return b.String()
		}
	}
	punct := []string{"{", "}", "(", ")", "[", "]", "--", "++", "**", "//", "==", "!=", "<=", ">=", "&&", "||", "::", "->", "=>", "..", "{}", "()", "[]"}
	// seq is n lines without letters that do not repeat nearby.
	seq := func(n int) []string {
		return rep(n, func(i int) string {
			return punct[i%len(punct)] + punct[(i/len(punct))%len(punct)] + punct[(i/len(punct)/len(punct))%len(punct)]
		})
	}
	var manyCopies []string
	for range 60 {
		manyCopies = append(manyCopies, seq(3000)...)
		manyCopies = append(manyCopies, "separator line number one")
	}
	cases := []struct {
		name string
		in   input
	}{
		{"both empty", input{{nil, nil}}},
		{"5000 identical lines to 4000", input{{rep(5000, same("    return nil")), rep(4000, same("    return nil"))}}},
		{"5000 identical lines deleted", input{{rep(5000, same("x := compute(a, b)")), nil}}},
		{"5000 braces to 5000 blank lines", input{{rep(5000, same("}")), rep(5000, same(""))}}},
		{"20000 unique lines rewritten", input{{rep(20000, long("a", 3)), rep(20000, long("b", 3))}}},
		{"20000 unique lines reversed", input{{rep(20000, long("a", 3)), rep(20000, func(i int) string { return long("a", 3)(19999 - i) })}}},
		{"20000 unique lines moved to another file", input{{rep(20000, long("a", 3)), nil}, {nil, rep(20000, long("a", 3))}}},
		{"one line of 1MB edited", input{{[]string{strings.Repeat("x", 1<<20)}, []string{strings.Repeat("x", 1<<20) + "y"}}}},
		{"one line of 30000 words edited", input{{[]string{long("a", 30000)(0)}, []string{long("a", 30000)(0) + "y"}}}},
		{"one line of 499 words rewritten", input{{[]string{long("a", 499)(0)}, []string{long("b", 499)(0)}}}},
		{"200 by 200 block of 150 word lines", input{{rep(200, long("a", 150)), rep(200, long("b", 150))}}},
		{"200 by 200 block of 150 shared word lines", input{{
			rep(200, func(i int) string { return long("a", 150)(0) + fmt.Sprint(i) }),
			rep(200, func(i int) string { return long("a", 150)(0) + fmt.Sprint(-i-1) })}}},
		{"3000 lines without letters deleted, 60 copies inserted", input{{append([]string{"header line number one"}, seq(3000)...), manyCopies}}},
		{"10000 lines indented", input{{rep(10000, long("a", 3)), rep(10000, func(i int) string { return "    " + long("a", 3)(i) })}}},
		{"10000 lines, every second one indented", input{{rep(10000, long("a", 3)), rep(10000, func(i int) string { return strings.Repeat(" ", i%2*4) + long("a", 3)(i) })}}},
		{"invalid UTF-8", input{{
			[]string{"\xff\xfe\xfd abc \xc3", "\xc3\x28 word word word word word"},
			[]string{"\xff\xfe abc \xc3", "x", "  \xc3\x28 word word word word word"}}}},
	}
	for _, c := range cases {
		start := time.Now()
		fs := c.in.files()
		diffFiles(fs)
		d := time.Since(start)
		v := violations(fs)
		if len(v) > 5 {
			v = v[:5]
		}
		t.Logf("%-60s %v", c.name, d.Round(time.Millisecond))
		if d > 2*time.Second {
			t.Errorf("%s: Files took %v", c.name, d)
		}
		if len(v) > 0 {
			t.Errorf("%s: %s", c.name, strings.Join(v, "\n"))
		}
	}
}
