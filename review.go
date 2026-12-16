package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"gitj/internal/forge"
	"gitj/internal/repo"
)

// forgeTimeout bounds one exchange with the forge.
const forgeTimeout = 2 * time.Minute

// openReview connects to the merge request that ref names, loads it, and
// fetches its head commit into the repository.
func openReview(r *repo.Repo, ref string) (forge.Forge, *forge.Review, error) {
	var paths []string
	if home, err := os.UserHomeDir(); err == nil {
		paths = append(paths, filepath.Join(home, ".gitj.conf"))
	}
	paths = append(paths, filepath.Join(r.Path(), ".gitj.conf"), ".gitj.conf")
	req := forge.Request{Ref: ref, Config: forge.LoadConfig(paths...)}
	for _, remote := range r.Remotes() {
		req.Remotes = append(req.Remotes, forge.Remote{Name: remote.Name, URL: remote.URL})
	}
	f, err := forge.Open(req)
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), forgeTimeout)
	defer cancel()
	mr, err := f.Review(ctx)
	if err != nil {
		return nil, nil, err
	}
	if err := fetchReview(r, mr); err != nil {
		return nil, nil, err
	}
	return f, mr, nil
}

// fetchReview makes sure the head commit of a review is in the
// repository. It runs git, so that the fetch uses the user's own
// credentials and SSH setup.
func fetchReview(r *repo.Repo, mr *forge.Review) error {
	if r.Resolves(mr.Head) {
		return nil
	}
	cmd := exec.Command("git", "-C", r.Path(), "fetch", "--quiet", mr.Remote, mr.FetchRef)
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git fetch %s %s: %w", mr.Remote, mr.FetchRef, err)
	}
	if !r.Resolves(mr.Head) {
		return fmt.Errorf("fetched %s, but it does not contain commit %s that %s reports as its head", mr.FetchRef, mr.Head, mr.ID)
	}
	return nil
}

// Scopes of a review, which decide the threads that belong to it.
const (
	scopeNone   = iota // several commits, or commits outside the merge request
	scopeReview        // the whole merge request
	scopeCommit        // one commit of the merge request
)

// threads returns the threads that are attached to lines of the diff
// that the review shows.
func (rev *review) threads(mr *forge.Review) []*forge.Thread {
	if mr == nil || rev.scope == scopeNone {
		return nil
	}
	var out []*forge.Thread
	for _, t := range mr.Threads {
		a := t.Anchor
		if a == nil || a.NewPath == "" {
			continue
		}
		if rev.scope == scopeCommit && a.Commit == rev.commit ||
			rev.scope == scopeReview && a.Commit == "" && a.Head == mr.Head {
			out = append(out, t)
		}
	}
	return out
}

// forgeDo runs an action on the forge in the background, then reloads the
// merge request and shows the result.
func (a *App) forgeDo(label string, action func(ctx context.Context) error) {
	a.status = label + "…"
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), forgeTimeout)
		defer cancel()
		err := action(ctx)
		var mr *forge.Review
		if err == nil {
			if mr, err = a.forge.Review(ctx); err == nil {
				err = fetchReview(a.repo, mr)
			}
		}
		a.apply <- func() {
			a.status = ""
			if err != nil {
				a.err = fmt.Errorf("%s: %w", strings.ToLower(label), err)
				return
			}
			a.setMR(mr)
		}
		a.win.Invalidate()
	}()
}

// setMR shows a reloaded merge request. New commits reload the history.
func (a *App) setMR(mr *forge.Review) {
	moved := a.mr.Head != mr.Head
	a.mr, a.err = mr, nil
	if moved {
		a.revision = mr.Head
		if err := a.loadHistory(); err != nil {
			a.err = err
			return
		}
		a.selectMR()
		return
	}
	a.showThreads()
}

// showThreads redraws the tree and the open file after the threads of the
// merge request changed.
func (a *App) showThreads() {
	if a.rev == nil {
		return
	}
	a.tree.build(a.rev, a.mr)
	a.openFile(a.file.path)
	a.tree.reveal(a.file.path)
}
