package main

import (
	"fmt"
	"slices"
	"testing"

	"github.com/jtolio/gitj/internal/forge"
	"github.com/jtolio/gitj/internal/repo"
)

// linearHistory returns the newest n commits of a chain of total commits.
func linearHistory(n, total int) *repo.History {
	hash := func(i int) repo.Hash { return repo.ParseHash(fmt.Sprintf("%040x", i+1)) }
	hist := &repo.History{Tip: hash(0), Truncated: n < total}
	for i := range n {
		c := &repo.Commit{Hash: hash(i), Parents: []int{i + 1}, FirstParent: hash(i + 1)}
		if i == n-1 {
			c.Parents[0] = -1
		}
		hist.Commits = append(hist.Commits, c)
	}
	return hist
}

func TestVersionStaysSelectedAsHistoryGrows(t *testing.T) {
	short, long := linearHistory(4, 8), linearHistory(8, 8)
	// The merge request holds the two newest commits.
	mr := &forge.Review{Base: long.Commits[2].Hash.String(), Head: long.Commits[0].Hash.String()}
	mr.Versions = []forge.Version{{Base: mr.Base, Head: mr.Head}}
	a := &App{mr: mr}
	h := &a.history
	a.showHistory(short)
	h.mr = mr
	h.setVersion(0)

	a.showHistory(long)
	if h.version != 0 || h.cursor != -1 {
		t.Errorf("version %d and cursor %d, want 0 and -1", h.version, h.cursor)
	}
	want := []bool{true, true, false, false, false, false, false, false}
	if !slices.Equal(h.selected, want) {
		t.Errorf("selected rows %v, want %v", h.selected, want)
	}
}

func TestRevealOpensTheBranchesThatHideACommit(t *testing.T) {
	// Commit 0 merges a branch, whose commit 1 merges another branch
	// with the one commit 2. Commits 3 and 4 are the mainline.
	hash := func(i int) repo.Hash { return repo.ParseHash(fmt.Sprintf("%040x", i+1)) }
	hist := &repo.History{Tip: hash(0)}
	for i, parents := range [][]int{{3, 1}, {4, 2}, {4}, {4}, {}} {
		c := &repo.Commit{Hash: hash(i), Parents: parents}
		if len(parents) > 0 {
			c.FirstParent = hash(parents[0])
		}
		hist.Commits = append(hist.Commits, c)
	}
	a := &App{}
	h := &a.history
	a.showHistory(hist)
	h.setCollapsed(true)
	if want := []int{0, -1, -1, 1, 2}; !slices.Equal(h.pos, want) {
		t.Fatalf("rows of the commits %v, want %v", h.pos, want)
	}
	h.reveal(2)
	if want := []int{0, 1, 2, 3, 4}; !slices.Equal(h.pos, want) {
		t.Errorf("rows of the commits %v after reveal, want %v", h.pos, want)
	}
}

func TestTopIsSelectedWhenSelectionIsGone(t *testing.T) {
	a := &App{}
	h := &a.history
	a.showHistory(linearHistory(4, 4))
	h.setSelection([]int{2, 3}, 3)

	// The next history has other commits, so the selected ones are gone.
	next := linearHistory(4, 4)
	for i, c := range next.Commits {
		c.Hash = repo.ParseHash(fmt.Sprintf("%040x", i+101))
	}
	a.showHistory(next)
	if !slices.Equal(h.sel, []int{0}) || h.anchor != 0 || h.cursor != 0 {
		t.Errorf("selection %v, anchor %d and cursor %d, want the top commit", h.sel, h.anchor, h.cursor)
	}
}

// A history that grows while it is shown leaves alone what the pointer
// and the keyboard are doing in it.
func TestGrowingHistoryKeepsInteraction(t *testing.T) {
	short, long := linearHistory(4, 8), linearHistory(8, 8)
	a := &App{}
	h := &a.history
	a.showHistory(short)
	h.setSelection([]int{1}, 1)
	hash := short.Commits[1].Hash
	row, arrow := h.clicks.of(hash), h.arrows.of(hash)
	// Part of the ID is selected, as after a drag over it.
	h.idSelect = false
	h.idText.SetText(hash.String()[:12])
	h.idText.SetCaret(2, 5)

	a.showHistory(long)
	if h.clicks.of(hash) != row || h.arrows.of(hash) != arrow {
		t.Error("the row of a commit lost its pointer state")
	}
	if start, end := h.idText.Selection(); start != 2 || end != 5 || h.idSelect {
		t.Errorf("selection in the ID is %d to %d, to be replaced %v, want 2 to 5 and false", start, end, h.idSelect)
	}
}
