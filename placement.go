package main

import (
	"fmt"

	"github.com/jtolio/gitj/internal/diff"
	"github.com/jtolio/gitj/internal/forge"
	"github.com/jtolio/gitj/internal/repo"
)

// placed is a comment thread at a line of the diff on screen.
type placed struct {
	thread *forge.Thread
	side   int // sideOld or sideNew
	line   int // counted from 0
	// exact is false when the line that the thread was written on has
	// changed since, so that the thread stands at the nearest line.
	exact bool
}

// placeThreads finds, for every thread on a line, where that line is in
// the diff of a review. The result is keyed by the index of the changed
// file. A thread whose file the review did not change, or whose line
// cannot be found, is left out.
//
// A thread was written on one version of a file: the file at the head of
// its own diff, or for a removed line at the base. Where that commit is
// one side of the review, the line is the same line. Otherwise the file
// as it was is compared with the file on the new side of the review, and
// the thread goes where its line went.
func placeThreads(r *repo.Repo, rev *review, mr *forge.Review) map[int][]placed {
	out := map[int][]placed{}
	oldPaths := map[string]int{}
	for i, c := range rev.changes {
		oldPaths[c.OldPath] = i
	}
	from, to := rev.from.String(), rev.to.String()
	// mapped caches the comparison of an earlier state of a file with
	// its new side in the review.
	mapped := map[string][]diff.Row{}
	for _, t := range mr.Threads {
		an := t.Anchor
		if an == nil || an.NewPath == "" {
			continue
		}
		home, path, line := an.Head, an.NewPath, an.NewLine-1
		if an.NewLine == 0 {
			home, path, line = an.Base, an.OldPath, an.OldLine-1
		}
		i, ok := rev.changeIdx[path]
		if !ok {
			i, ok = oldPaths[path]
		}
		if !ok || home == "" || line < 0 || rev.diffs[i].notice != "" {
			continue
		}
		source := home // the commit whose file is compared with the new side
		d := rev.diffs[i]
		// Without the rebase, the old side is not the tree of a commit.
		if home == from && rev.rebase != nil {
			home = ""
		}
		switch home {
		case to:
			if line < len(d.New) {
				out[i] = append(out[i], placed{t, sideNew, line, true})
			}
			continue
		case from:
			// An unchanged line is shown once, so the thread goes to
			// its new side.
			for _, row := range d.Rows {
				if row.Old == line {
					p := placed{t, sideOld, line, true}
					if row.Kind == diff.Context {
						p.side, p.line = sideNew, row.New
					}
					out[i] = append(out[i], p)
					break
				}
			}
			continue
		}
		key := source + "\x00" + path
		rows, ok := mapped[key]
		if !ok {
			if file, found := r.FileAt(repo.ParseHash(source), path); found {
				if content, err := r.Content(file); err == nil && content.Notice == "" {
					earlier := &diff.File{Old: diff.Lines(content.Text), New: d.New}
					diff.Files([]*diff.File{earlier})
					rows = earlier.Rows
				}
			}
			mapped[key] = rows
		}
		if p, ok := follow(rows, line); ok {
			p.thread = t
			out[i] = append(out[i], p)
		}
	}
	return out
}

// follow finds where a line of the old side of a comparison is on its
// new side. A line that was edited or deleted leads to the line that
// took its place.
func follow(rows []diff.Row, line int) (placed, bool) {
	for i, r := range rows {
		if r.Old != line {
			continue
		}
		switch {
		case r.Kind == diff.Context:
			return placed{side: sideNew, line: r.New, exact: true}, true
		case r.Kind == diff.Change:
			return placed{side: sideNew, line: r.New}, true
		case r.MovedTo != nil && r.MovedTo.File == 0:
			return placed{side: sideNew, line: r.MovedTo.Line}, true
		}
		// The line is gone: the next line that remains stands in for
		// it, or else the one before.
		for _, next := range rows[i:] {
			if next.New >= 0 {
				return placed{side: sideNew, line: next.New}, true
			}
		}
		for j := i - 1; j >= 0; j-- {
			if rows[j].New >= 0 {
				return placed{side: sideNew, line: rows[j].New}, true
			}
		}
	}
	return placed{}, false
}

// native reports whether a thread was written on the diff that the
// review shows, as opposed to being carried over from another one.
func (rev *review) native(mr *forge.Review, t *forge.Thread) bool {
	an := t.Anchor
	switch rev.scope {
	case scopeCommit:
		return an.Commit == rev.commit
	case scopeReview:
		return an.Commit == "" && an.Head == mr.Head
	case scopeVersion:
		return an.Commit == "" && an.Head == mr.Versions[rev.version].Head
	}
	return false
}

// origin says in words which diff a thread was written on, and returns
// the version of the merge request or the commit that shows it there.
// version is -1 when no version shows it.
func origin(mr *forge.Review, t *forge.Thread) (text string, version int, commit string) {
	an := t.Anchor
	if an.Commit != "" {
		return fmt.Sprintf("commit %.10s", an.Commit), -1, an.Commit
	}
	// Two versions can have the same head, when only the target branch
	// moved between them. The newest one counts.
	for i := len(mr.Versions) - 1; i >= 0; i-- {
		if mr.Versions[i].Head == an.Head {
			if i == len(mr.Versions)-1 {
				return "the whole merge request", i, ""
			}
			return fmt.Sprintf("version %d", i+1), i, ""
		}
	}
	return "an earlier version", -1, ""
}

// isPlaced reports whether the review shows a thread at a line.
func (rev *review) isPlaced(t *forge.Thread) bool {
	for _, threads := range rev.placed {
		for _, p := range threads {
			if p.thread == t {
				return true
			}
		}
	}
	return false
}
