package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jtolio/gitj/internal/forge"
	"github.com/jtolio/gitj/internal/repo"
)

// forgeTimeout bounds one exchange with the forge.
const forgeTimeout = 2 * time.Minute

// openReview connects to the merge request that ref names, loads it, and
// fetches its head commit into the repository. With clone, the repository
// was created to hold the merge request.
func openReview(r *repo.Repo, ref string, clone bool) (forge.Forge, *forge.Review, error) {
	req := forge.Request{Ref: ref, Config: forge.LoadConfig(configPaths(r.Path())...), Clone: clone}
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
	if err := fetchReview(r, mr, clone); err != nil {
		return nil, nil, err
	}
	if clone {
		// The history is read from HEAD, which a new repository lacks.
		if out, err := exec.Command("git", "-C", r.Path(), "update-ref", "--no-deref", "HEAD", mr.Head).CombinedOutput(); err != nil {
			return nil, nil, fmt.Errorf("git update-ref HEAD %s: %w\n%s", mr.Head, err, out)
		}
	}
	fetchVersions(r, mr)
	return f, mr, nil
}

// configPaths lists the configuration files of a repository, each
// overriding the ones before it: gitj/gitj.conf in $XDG_CONFIG_HOME, which
// defaults to ~/.config, and then .gitj.conf in the home directory, in the
// repository and in the current directory.
func configPaths(repoPath string) []string {
	var paths []string
	home, err := os.UserHomeDir()
	xdg := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(xdg) && err == nil {
		// The XDG specification ignores a relative path.
		xdg = filepath.Join(home, ".config")
	}
	if filepath.IsAbs(xdg) {
		paths = append(paths, filepath.Join(xdg, "gitj", "gitj.conf"))
	}
	if err == nil {
		paths = append(paths, filepath.Join(home, ".gitj.conf"))
	}
	return append(paths, filepath.Join(repoPath, ".gitj.conf"), ".gitj.conf")
}

// tempRepo creates an empty repository in a new temporary directory.
func tempRepo() (dir string, r *repo.Repo, err error) {
	if dir, err = os.MkdirTemp("", "gitj-"); err != nil {
		return "", nil, err
	}
	if out, err := exec.Command("git", "init", "--quiet", "--bare", dir).CombinedOutput(); err != nil {
		os.RemoveAll(dir)
		return "", nil, fmt.Errorf("git init %s: %w\n%s", dir, err, out)
	}
	r, err = repo.Open(dir)
	return dir, r, err
}

// fetchReview makes sure the head commit of a review is in the
// repository. It runs git, so that the fetch uses the user's own
// credentials and SSH setup.
//
// The ref of the review is fetched first. Where it does not hold the
// head, as can be after a merge, the head is fetched by its hash.
//
// A shallow repository, or one that is to become shallow, takes only the
// commits of the review: those that the target branch does not have. A
// merged review has no such commits, and then the head commit alone is
// fetched.
func fetchReview(r *repo.Repo, mr *forge.Review, shallow bool) error {
	limits := []string{""}
	if shallow || r.Shallow() {
		limits = []string{"--shallow-exclude=" + mr.Target, "--depth=1"}
	}
	// What git reports is shown only when no fetch brings the head, since
	// the first one fails for a merge request whose ref is gone.
	var failure error
	var output bytes.Buffer
	for _, limit := range limits {
		for _, what := range []string{mr.FetchRef, mr.Head} {
			if r.Resolves(mr.Head) {
				return nil
			}
			args := []string{"-C", r.Path(), "fetch", "--quiet", mr.Remote, what}
			if limit != "" {
				args = append(args, limit)
			}
			cmd := exec.Command("git", args...)
			cmd.Stderr = &output
			if err := cmd.Run(); err != nil {
				failure = fmt.Errorf("git %s: %w", strings.Join(args[2:], " "), err)
			}
		}
	}
	if r.Resolves(mr.Head) {
		return nil
	}
	os.Stderr.Write(output.Bytes())
	if failure == nil {
		failure = fmt.Errorf("commit %s, the head of %s, is not in %s", mr.Head, mr.ID, mr.FetchRef)
	}
	return failure
}

// addThreadVersions makes sure that every state of the review that a
// thread was written on is one of its versions. A forge may leave such a
// state out of its list of versions. It goes before the listed ones,
// since its date is not known.
func addThreadVersions(mr *forge.Review) {
	known := map[string]bool{}
	for _, v := range mr.Versions {
		known[v.Head] = true
	}
	var extra []forge.Version
	for _, t := range mr.Threads {
		if an := t.Anchor; an != nil && an.Commit == "" && an.Head != "" && an.Base != "" && !known[an.Head] {
			known[an.Head] = true
			extra = append(extra, forge.Version{Base: an.Base, Head: an.Head})
		}
	}
	mr.Versions = append(extra, mr.Versions...)
}

// threadCommits returns the commits that threads on single commits were
// written on.
func threadCommits(mr *forge.Review) []string {
	var out []string
	seen := map[string]bool{}
	for _, t := range mr.Threads {
		if an := t.Anchor; an != nil && an.Commit != "" && !seen[an.Commit] {
			seen[an.Commit] = true
			out = append(out, an.Commit)
		}
	}
	return out
}

// fetchVersions fetches, by their hashes, the earlier versions of a
// review and the commits that its threads were written on. It drops the
// versions that the remote does not give out.
func fetchVersions(r *repo.Repo, mr *forge.Review) {
	addThreadVersions(mr)
	var missing []string
	for _, v := range mr.Versions {
		for _, hash := range []string{v.Head, v.Base} {
			if !r.Resolves(hash) {
				missing = append(missing, hash)
			}
		}
	}
	for _, hash := range threadCommits(mr) {
		if !r.Resolves(hash) {
			missing = append(missing, hash)
		}
	}
	// A shallow repository takes the commits without their history.
	args := []string{"-C", r.Path(), "fetch", "--quiet", mr.Remote}
	if r.Shallow() {
		args = append(args, "--depth=1")
	}
	// One fetch brings them all. One hash that the remote refuses fails
	// that fetch, and then each is fetched on its own.
	if len(missing) > 1 {
		exec.Command("git", append(args, missing...)...).Run()
	}
	for _, hash := range missing {
		if r.Resolves(hash) {
			continue
		}
		if err := exec.Command("git", append(args, hash)...).Run(); err != nil {
			fmt.Fprintf(os.Stderr, "gitj: commit %.12s of %s could not be fetched: %v\n", hash, mr.ID, err)
		}
	}
	kept := mr.Versions[:0]
	for _, v := range mr.Versions {
		if r.Resolves(v.Head) && r.Resolves(v.Base) {
			kept = append(kept, v)
		}
	}
	mr.Versions = kept
}

// Scopes of a review, which decide the threads that belong to it.
const (
	scopeNone    = iota // several commits, or two versions compared
	scopeReview         // the whole merge request in its current version
	scopeVersion        // the whole merge request in an earlier version
	scopeCommit         // one commit
)

// title names a review of the merge request as a whole: its current
// version, an earlier one, or two versions compared. It is empty for a
// review of commits.
func (rev *review) title(mr *forge.Review) string {
	switch {
	case rev.compare != [2]int{}:
		return fmt.Sprintf("%s version %d to version %d", mr.ID, rev.compare[0], rev.compare[1])
	case rev.scope == scopeReview:
		return "Merge request " + mr.ID
	case rev.scope == scopeVersion:
		return fmt.Sprintf("%s version %d", mr.ID, rev.version+1)
	}
	return ""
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
				if err = fetchReview(a.repo, mr, false); err == nil {
					fetchVersions(a.repo, mr)
				}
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
	// A selection of the current version follows the merge request to
	// its new current version.
	current := a.history.version == len(a.mr.Versions)-1
	a.mr, a.err = mr, nil
	if moved || a.reload {
		a.reload = false
		a.revision = mr.Head
		if current {
			a.history.version, a.history.compare = len(mr.Versions)-1, -1
		}
		a.reloadHistory()
		return
	}
	a.showThreads()
}

// refresh reloads what gitj shows: the commits and refs from the
// repository on disk, and the merge request from the forge.
func (a *App) refresh() {
	a.repo.Refresh()
	if a.forge != nil {
		a.reload = true
		a.forgeDo("Refreshing", func(context.Context) error { return nil })
		return
	}
	a.reloadHistory()
}

// reloadHistory reads the history again and reviews the same selection,
// as far as its commits are still there.
func (a *App) reloadHistory() {
	h := &a.history
	version, compare := h.version, h.compare
	if err := a.loadHistory(); err != nil {
		a.err = err
		return
	}
	if a.mr != nil && version >= 0 {
		if n := len(a.mr.Versions); version >= n || compare >= n {
			version, compare = n-1, -1
		}
		if compare >= 0 {
			h.version = compare
		}
		a.selectVersion(version, compare >= 0)
		return
	}
	a.startReview()
}

// showThreads redraws the tree and the open file after the threads of the
// merge request changed.
func (a *App) showThreads() {
	if a.rev == nil {
		return
	}
	if a.rev.diffs != nil && a.mr != nil {
		a.rev.placed = placeThreads(a.repo, a.rev, a.mr)
	}
	a.tree.build(a.rev, a.mr)
	a.openFile(a.file.path)
	a.tree.reveal(a.file.path)
}

// canGoTo reports whether the diff that a thread was written on can be
// shown: its version of the merge request or its commit is loaded.
func (a *App) canGoTo(t *forge.Thread) bool {
	_, version, commit := origin(a.mr, t)
	_, loaded := a.history.rowOf[repo.ParseHash(commit)]
	return version >= 0 || commit != "" && loaded
}

// goToThread shows a thread where it was written: it selects the version
// of the merge request or the commit, and opens the file at the thread
// once that review has loaded.
func (a *App) goToThread(t *forge.Thread) {
	_, version, commit := origin(a.mr, t)
	a.jumpThread = t
	if row, ok := a.history.rowOf[repo.ParseHash(commit)]; commit != "" && ok {
		a.pickCommit(row, false, false)
	} else if version >= 0 {
		a.selectVersion(version, false)
	} else {
		a.jumpThread = nil
	}
}

// finishJump opens the file of the thread that goToThread asked for and
// scrolls to it.
func (a *App) finishJump() {
	t := a.jumpThread
	a.jumpThread = nil
	if t == nil {
		return
	}
	for i, threads := range a.rev.placed {
		for _, p := range threads {
			if p.thread != t {
				continue
			}
			a.openFile(a.rev.changes[i].Path)
			a.tree.reveal(a.file.path)
			f := &a.file
			for vi, v := range f.vrows {
				for _, q := range f.rowThreads(v) {
					if q.thread == t {
						f.scrollTo(vi - foldContext)
						return
					}
				}
			}
			return
		}
	}
}
