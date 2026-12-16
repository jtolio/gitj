// Package graph lays out a commit history as lanes, optionally detaching
// merged branches from the commits they forked from.
package graph

import "sort"

// Node is one commit. Nodes are given in display order, children before
// parents.
type Node struct {
	// Parents holds the row of each parent in parent order, or -1 for a
	// parent that is not part of the displayed history.
	Parents []int
}

// Edge is a line in one lane of a row. Lines that belong to the same run
// of commits share a color number. The mainline has color 0.
type Edge struct {
	Lane, Color int
}

// Row is the layout of one commit.
type Row struct {
	Lane     int
	Color    int
	Mainline bool
	// Stub is set when the commit has parents but none of them is drawn.
	Stub bool
	// Up lists the lines that enter the row from above and end at the
	// commit.
	Up []Edge
	// Pass lists the lines that cross the row.
	Pass []Edge
	// Down lists the lines that leave the commit through the bottom of
	// the row, one per drawn parent.
	Down []Edge
}

// Chains splits the ancestors of the commit at row tip into first-parent
// chains. Chain 0 is the mainline, the first-parent chain of the tip. Every
// other chain is a branch that a merge commit brought in: it starts at a
// later parent of that merge and follows first parents until it reaches a
// commit that already belongs to a chain.
//
// chain holds the chain number of each row, or -1 for a commit that is
// not an ancestor of the tip. owner holds, for each chain, the row of the
// merge that brought it in, or -1 for the mainline.
//
// Chains nearer the mainline are formed first, and among the merges of one
// chain the oldest goes first. A branch that was merged, developed further
// and merged again therefore splits into one chain per merge.
func Chains(nodes []Node, tip int) (chain, owner []int) {
	chain = make([]int, len(nodes))
	for i := range chain {
		chain[i] = -1
	}
	if tip < 0 || tip >= len(nodes) {
		return chain, nil
	}
	// follow assigns the unclaimed first-parent chain from row i.
	follow := func(i, id int) (rows []int) {
		for ; i >= 0 && chain[i] < 0; i = firstParent(nodes[i]) {
			chain[i] = id
			rows = append(rows, i)
		}
		return rows
	}
	owner = []int{-1}
	for level := follow(tip, 0); len(level) > 0; {
		var next []int
		sort.Ints(level)
		for k := len(level) - 1; k >= 0; k-- {
			merge := level[k]
			for _, p := range nodes[merge].Parents[min(1, len(nodes[merge].Parents)):] {
				if p >= 0 && chain[p] < 0 {
					next = append(next, follow(p, len(owner))...)
					owner = append(owner, merge)
				}
			}
		}
		level = next
	}
	return chain, owner
}

// Layout assigns a lane to every commit, given the chains from Chains. The
// mainline always occupies lane 0.
//
// Merged branches are detached from the commits they forked from: a commit
// in a chain keeps the link to its first parent only within the chain, and
// a merge keeps the link to a later parent only when that parent starts
// the chain the merge brought in. Each merged branch then hangs off its
// merge commit, at any depth of nesting. Commits outside every chain are
// unmerged work and keep all their links.
func Layout(nodes []Node, chain, owner []int) []Row {
	// keep reports whether the link from row i to its k-th parent p is drawn.
	keep := func(i, k, p int) bool {
		switch {
		case chain[i] < 0:
			return true
		case k == 0:
			return chain[p] == chain[i]
		}
		return chain[p] > 0 && owner[chain[p]] == i
	}

	rows := make([]Row, len(nodes))
	lanes := []int{-1} // row awaited by each lane, -1 when the lane is free
	colors := []int{0} // color of the line in each lane
	nextColor := 1
	// alloc returns a free lane and gives it a color of its own, so that a
	// lane reused by an unrelated branch does not look like a continuation.
	alloc := func() int {
		j := 1
		for ; j < len(lanes) && lanes[j] >= 0; j++ {
		}
		if j == len(lanes) {
			lanes = append(lanes, -1)
			colors = append(colors, 0)
		}
		colors[j] = nextColor
		nextColor++
		return j
	}
	for i, n := range nodes {
		r := &rows[i]
		r.Mainline = chain[i] == 0
		for j, want := range lanes {
			if want == i {
				r.Up = append(r.Up, Edge{j, colors[j]})
				lanes[j] = -1
			}
		}
		switch {
		case r.Mainline:
			r.Lane = 0
		case len(r.Up) > 0:
			r.Lane = r.Up[0].Lane
		default:
			r.Lane = alloc()
		}
		r.Color = colors[r.Lane]
		for j, want := range lanes {
			if want >= 0 {
				r.Pass = append(r.Pass, Edge{j, colors[j]})
			}
		}
		for k, p := range n.Parents {
			if p < 0 || !keep(i, k, p) {
				continue
			}
			j := r.Lane
			if len(r.Down) > 0 {
				j = awaiting(lanes, p)
				if j < 0 {
					j = alloc()
				}
			}
			lanes[j] = p
			r.Down = append(r.Down, Edge{j, colors[j]})
		}
		r.Stub = len(r.Down) == 0 && len(n.Parents) > 0
	}
	return rows
}

func firstParent(n Node) int {
	if len(n.Parents) == 0 {
		return -1
	}
	return n.Parents[0]
}

// awaiting returns a lane other than the mainline lane that already leads
// to row p, or -1.
func awaiting(lanes []int, p int) int {
	for j := 1; j < len(lanes); j++ {
		if lanes[j] == p {
			return j
		}
	}
	return -1
}

// Path returns the rows from newer down to older, inclusive, connected by
// parent links and preferring first parents. It returns nil when older is
// not an ancestor of newer.
func Path(nodes []Node, newer, older int) []int {
	if newer > older {
		return nil
	}
	reach := make([]bool, older-newer+1) // reach[i-newer]: row i leads to older
	reach[older-newer] = true
	next := func(i int) int {
		for _, p := range nodes[i].Parents {
			if p > i && p <= older && reach[p-newer] {
				return p
			}
		}
		return -1
	}
	for i := older - 1; i >= newer; i-- {
		reach[i-newer] = next(i) >= 0
	}
	if !reach[0] {
		return nil
	}
	path := []int{newer}
	for i := newer; i != older; {
		i = next(i)
		path = append(path, i)
	}
	return path
}
