package main

import (
	"slices"
	"strings"

	"github.com/jtolio/gitj/internal/diff"
	"github.com/jtolio/gitj/internal/repo"
)

// withoutRebase prepares the comparison of two versions of a merge
// request so that it leaves out what a rebase between them brought in.
//
// changes are the files that differ between the heads of the versions,
// and oldBase and newBase are the commits that the versions are based
// on. For each file, the old side becomes what the older version would
// hold on the new base: the changes from the old base to the new base
// are merged into it. Files that then equal the new side are dropped.
// The result lists the remaining changes, and for each the old content
// where no file in the repository holds it, or nil.
func withoutRebase(r *repo.Repo, changes []repo.Change, oldBase, newBase repo.Hash) ([]repo.Change, []*repo.Content) {
	var kept []repo.Change
	var contents []*repo.Content
	for _, c := range changes {
		baseOld, _ := r.FileAt(oldBase, c.OldPath)
		baseNew, _ := r.FileAt(newBase, c.Path)
		var merged *repo.Content
		switch {
		case baseOld.Blob == baseNew.Blob:
			// The rebase did not touch the file.
		case c.Old.Blob == baseOld.Blob:
			// The older version did not touch the file, so on the new
			// base it holds the file of that base.
			c.Old = baseNew
		default:
			base, err1 := r.Content(baseOld)
			ours, err2 := r.Content(c.Old)
			theirs, err3 := r.Content(baseNew)
			if err1 != nil || err2 != nil || err3 != nil || base.Notice+ours.Notice+theirs.Notice != "" {
				break // not text, so the file is compared as it is
			}
			lines, _ := diff.Merge3(diff.Lines(base.Text), diff.Lines(ours.Text), diff.Lines(theirs.Text))
			merged = &repo.Content{Text: strings.Join(lines, "\n")}
		}
		if merged == nil && c.Old.Blob == c.New.Blob {
			continue
		}
		if merged != nil {
			if now, err := r.Content(c.New); err == nil && now.Notice == "" && slices.Equal(diff.Lines(merged.Text), diff.Lines(now.Text)) {
				continue
			}
		}
		kept = append(kept, c)
		contents = append(contents, merged)
	}
	return kept, contents
}
