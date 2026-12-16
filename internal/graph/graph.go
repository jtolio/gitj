// Package graph lays out a commit history as lanes, optionally detaching
// merged branches from the commits they forked from.
package graph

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

// Layout assigns a lane to every commit. The mainline is the first-parent
// chain of the commit at row tip, and it always occupies lane 0.
//
// With detach set, a commit that is merged into the mainline but is not on
// it loses its links to parents that are on the mainline or that were
// themselves merged directly into the mainline. Each merged branch then
// hangs off its merge commit, while unmerged branches keep their fork point.
func Layout(nodes []Node, tip int, detach bool) []Row {
	spine := make([]bool, len(nodes))
	mergedTip := make([]bool, len(nodes))
	merged := make([]bool, len(nodes))
	if tip >= 0 && tip < len(nodes) {
		for i := tip; i >= 0; i = firstParent(nodes[i]) {
			spine[i] = true
			for _, p := range nodes[i].Parents[min(1, len(nodes[i].Parents)):] {
				if p >= 0 {
					mergedTip[p] = true
				}
			}
		}
		// Parents always come after their children, so one forward pass
		// marks every ancestor of the tip.
		merged[tip] = true
		for i := tip; i < len(nodes); i++ {
			if merged[i] {
				for _, p := range nodes[i].Parents {
					if p >= 0 {
						merged[p] = true
					}
				}
			}
		}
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
		r.Mainline = spine[i]
		for j, want := range lanes {
			if want == i {
				r.Up = append(r.Up, Edge{j, colors[j]})
				lanes[j] = -1
			}
		}
		switch {
		case spine[i]:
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
		cut := detach && merged[i] && !spine[i]
		for _, p := range n.Parents {
			if p < 0 || cut && (spine[p] || mergedTip[p]) {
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
