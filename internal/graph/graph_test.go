package graph

import (
	"reflect"
	"testing"
)

// history is the mockup history: two merged branches and one unmerged one.
//
//	0 M1 (tip)   parents 4, 1
//	1 b3         parent 2
//	2 b2         parent 3
//	3 b1         parent 4      forked from M2
//	4 M2         parents 7, 5
//	5 c2         parent 6
//	6 c1         parent 7      forked from s3
//	7 s3         parent 9
//	8 wip        parent 9      unmerged branch
//	9 s2         parent 10
//	10 s1        root
var history = []Node{
	{[]int{4, 1}}, {[]int{2}}, {[]int{3}}, {[]int{4}},
	{[]int{7, 5}}, {[]int{6}}, {[]int{7}},
	{[]int{9}}, {[]int{9}}, {[]int{10}}, {nil},
}

func layout(nodes []Node, tip int) []Row {
	chain, owner := Chains(nodes, tip)
	return Layout(nodes, chain, owner)
}

// shape is a Row without colors.
type shape struct {
	Lane           int
	Mainline, Stub bool
	Up, Pass, Down []int
}

func shapeOf(r Row) shape {
	lanes := func(edges []Edge) []int {
		var out []int
		for _, e := range edges {
			out = append(out, e.Lane)
		}
		return out
	}
	return shape{r.Lane, r.Mainline, r.Stub, lanes(r.Up), lanes(r.Pass), lanes(r.Down)}
}

func TestLayoutDetached(t *testing.T) {
	rows := layout(history, 0)
	want := []shape{
		{Lane: 0, Mainline: true, Down: []int{0, 1}},
		{Lane: 1, Up: []int{1}, Pass: []int{0}, Down: []int{1}},
		{Lane: 1, Up: []int{1}, Pass: []int{0}, Down: []int{1}},
		{Lane: 1, Up: []int{1}, Pass: []int{0}, Stub: true},
		{Lane: 0, Mainline: true, Up: []int{0}, Down: []int{0, 1}},
		{Lane: 1, Up: []int{1}, Pass: []int{0}, Down: []int{1}},
		{Lane: 1, Up: []int{1}, Pass: []int{0}, Stub: true},
		{Lane: 0, Mainline: true, Up: []int{0}, Down: []int{0}},
		{Lane: 1, Pass: []int{0}, Down: []int{1}},
		{Lane: 0, Mainline: true, Up: []int{0, 1}, Down: []int{0}},
		{Lane: 0, Mainline: true, Up: []int{0}},
	}
	for i := range want {
		if got := shapeOf(rows[i]); !reflect.DeepEqual(got, want[i]) {
			t.Errorf("row %d = %+v, want %+v", i, got, want[i])
		}
	}
	// The three branches reuse lane 1 but each has its own color, and
	// the mainline has color 0.
	colors := []int{0, 1, 1, 1, 0, 2, 2, 0, 3, 0, 0}
	for i, want := range colors {
		if rows[i].Color != want {
			t.Errorf("row %d color = %d, want %d", i, rows[i].Color, want)
		}
	}
	if e := rows[9].Up[1]; e != (Edge{1, 3}) {
		t.Errorf("line joining s2 = %+v, want lane 1 in color 3", e)
	}
}

// A branch merged twice: the second round continues from a tip that the
// first merge already brought into the mainline.
//
//	0 M2 parents 2, 1
//	1 b3 parent 3
//	2 M1 parents 5, 3
//	3 b2 parent 4
//	4 b1 parent 5
//	5 s1 root
func TestLayoutDetachesFromMergedTip(t *testing.T) {
	nodes := []Node{{[]int{2, 1}}, {[]int{3}}, {[]int{5, 3}}, {[]int{4}}, {[]int{5}}, {nil}}
	rows := layout(nodes, 0)
	if !rows[1].Stub {
		t.Errorf("b3 = %+v, want a stub because b2 was already merged", rows[1])
	}
	if rows[3].Stub || !rows[4].Stub {
		t.Errorf("b2 = %+v, b1 = %+v, want b2 linked to b1 and b1 a stub", rows[3], rows[4])
	}
}

// A branch that has a branch of its own merged into it, and that also
// merged the mainline into itself.
//
//	0 M   parents 7, 1      mainline merges topic
//	1 t3  parent 2
//	2 tm  parents 5, 3      topic merges sub
//	3 u2  parent 4
//	4 u1  parent 5          sub forked from t1
//	5 t1  parents 6, 7      topic merged the mainline into itself
//	6 t0  parent 8          topic forked from s0
//	7 s1  parent 8
//	8 s0  root
func TestLayoutNested(t *testing.T) {
	nodes := []Node{
		{[]int{7, 1}}, {[]int{2}}, {[]int{5, 3}}, {[]int{4}}, {[]int{5}},
		{[]int{6, 7}}, {[]int{8}}, {[]int{8}}, {nil},
	}
	chain, owner := Chains(nodes, 0)
	if want := []int{0, 1, 1, 2, 2, 1, 1, 0, 0}; !reflect.DeepEqual(chain, want) {
		t.Errorf("chain = %v, want %v", chain, want)
	}
	if want := []int{-1, 0, 2}; !reflect.DeepEqual(owner, want) {
		t.Errorf("owner = %v, want %v", owner, want)
	}
	rows := Layout(nodes, chain, owner)
	want := []shape{
		{Lane: 0, Mainline: true, Down: []int{0, 1}},
		{Lane: 1, Up: []int{1}, Pass: []int{0}, Down: []int{1}},
		{Lane: 1, Up: []int{1}, Pass: []int{0}, Down: []int{1, 2}},
		{Lane: 2, Up: []int{2}, Pass: []int{0, 1}, Down: []int{2}},
		{Lane: 2, Up: []int{2}, Pass: []int{0, 1}, Stub: true},
		{Lane: 1, Up: []int{1}, Pass: []int{0}, Down: []int{1}},
		{Lane: 1, Up: []int{1}, Pass: []int{0}, Stub: true},
		{Lane: 0, Mainline: true, Up: []int{0}, Down: []int{0}},
		{Lane: 0, Mainline: true, Up: []int{0}},
	}
	for i := range want {
		if got := shapeOf(rows[i]); !reflect.DeepEqual(got, want[i]) {
			t.Errorf("row %d = %+v, want %+v", i, got, want[i])
		}
	}
}

// A commit that is not an ancestor of the tip keeps its links.
func TestLayoutUnmergedKeepsLinks(t *testing.T) {
	rows := layout(history, 0)
	if got := shapeOf(rows[8]); got.Stub || !reflect.DeepEqual(got.Down, []int{1}) {
		t.Errorf("wip = %+v, want a line down to its fork point", got)
	}
}

func TestLayoutMissingParent(t *testing.T) {
	rows := layout([]Node{{[]int{1}}, {[]int{-1}}}, 0)
	if !rows[1].Stub || !rows[1].Mainline {
		t.Errorf("row 1 = %+v, want a mainline stub", rows[1])
	}
}

func TestPath(t *testing.T) {
	tests := []struct {
		newer, older int
		want         []int
	}{
		{1, 3, []int{1, 2, 3}},
		{0, 7, []int{0, 4, 7}},
		{0, 2, []int{0, 1, 2}},
		{8, 10, []int{8, 9, 10}},
		{5, 5, []int{5}},
		{1, 5, []int{1, 2, 3, 4, 5}},
		{5, 8, nil},
		{7, 8, nil},
	}
	for _, tt := range tests {
		if got := Path(history, tt.newer, tt.older); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("Path(%d, %d) = %v, want %v", tt.newer, tt.older, got, tt.want)
		}
	}
}
