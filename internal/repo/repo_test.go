package repo

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jtolio/gitj/internal/graph"
)

// script runs shell commands in a new repository and returns its path.
func script(t *testing.T, cmds string) string {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.Command("sh", "-ec", `
git init -q -b main .
git config user.name T
git config user.email t@example.com
n=0
commit() { n=$((n+1)); echo "$1" >> "${2:-file}"; git add -A; GIT_COMMITTER_DATE="2026-01-01T00:00:$(printf %02d $n)Z" git commit -q -m "$1"; }
merge() { n=$((n+1)); GIT_COMMITTER_DATE="2026-01-01T00:00:$(printf %02d $n)Z" git merge -q --no-ff -m "$1" "$2"; }
`+cmds)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("script: %v\n%s", err, out)
	}
	return dir
}

// Log loads the limit most recent commits of a history at once, with the
// uncommitted changes as they are now.
func (r *Repo) Log(limit int, all bool, rev string, extra ...string) (*History, error) {
	w, err := r.Walk(all, rev, extra...)
	if err == nil {
		err = w.Snapshot()
	}
	if err != nil {
		return nil, err
	}
	return w.Load(limit)
}

func subjects(h *History) string {
	var s []string
	for _, c := range h.Commits {
		s = append(s, c.Subject)
	}
	return strings.Join(s, " ")
}

const branchy = `
commit s1
commit s2
git checkout -q -b topic
commit t1 other
commit t2 other
git checkout -q main
commit s3
merge M1 topic
git checkout -q -b wip
commit w1 third
git checkout -q main
commit s4
git tag -a v1 -m v1
`

func TestLog(t *testing.T) {
	r, err := Open(script(t, branchy))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	h, err := r.Log(100, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := subjects(h), "s4 w1 M1 t2 t1 s3 s2 s1"; got != want {
		t.Fatalf("order = %q, want %q", got, want)
	}
	if h.Mainline != 0 || h.Truncated {
		t.Errorf("Mainline = %d, Truncated = %v", h.Mainline, h.Truncated)
	}
	var names []string
	for _, ref := range h.Commits[0].Refs {
		names = append(names, ref.Name)
	}
	if got := strings.Join(names, " "); got != "HEAD main v1" {
		t.Errorf("refs of s4 = %q", got)
	}

	nodes := make([]graph.Node, len(h.Commits))
	for i, c := range h.Commits {
		nodes[i].Parents = c.Parents
	}
	chain, owner := graph.Chains(nodes, h.Mainline)
	rows := graph.Layout(nodes, chain, owner)
	if !rows[4].Stub || rows[1].Stub {
		t.Errorf("t1 = %+v, w1 = %+v, want t1 detached and w1 attached", rows[4], rows[1])
	}

	h, err = r.Log(100, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := subjects(h), "s4 M1 t2 t1 s3 s2 s1"; got != want {
		t.Errorf("order from HEAD = %q, want %q", got, want)
	}

	d, err := r.Detail(h.Commits[1].Hash)
	if err != nil {
		t.Fatal(err)
	}
	if d.Message != "M1\n" || len(d.Parents) != 2 || d.Author.Name != "T" || d.Author.Email != "t@example.com" ||
		d.Committer.When.UTC().Format("15:04:05") != "00:00:06" {
		t.Errorf("detail of M1 = %+v", d)
	}

	h, err = r.Log(100, false, "HEAD~1^2")
	if err != nil {
		t.Fatal(err)
	}
	if got := subjects(h); got != "t2 t1 s2 s1" || h.Mainline != 0 || h.Tip != h.Commits[0].Hash {
		t.Errorf("history of topic tip = %q, mainline %d", got, h.Mainline)
	}
	if _, err := r.Log(100, false, "no-such-rev"); err == nil {
		t.Error("unknown revision did not fail")
	}
	// Further revisions add their history. One that does not exist is
	// left out.
	h, err = r.Log(100, false, "HEAD~1^2", "wip", "no-such-rev")
	if err != nil {
		t.Fatal(err)
	}
	if got := subjects(h); got != "w1 M1 t2 t1 s3 s2 s1" || h.Tip != h.Commits[2].Hash {
		t.Errorf("history of topic tip and wip = %q, tip %s", got, h.Tip)
	}

	h, err = r.Log(3, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := subjects(h); got != "s4 M1 s3" || !h.Truncated {
		t.Errorf("limited = %q, truncated %v", got, h.Truncated)
	}
	if p := h.Commits[1].Parents; len(p) != 2 || p[0] != 2 || p[1] != -1 {
		t.Errorf("M1 parents = %v, want [2 -1]", p)
	}
}

func TestChangesAndContent(t *testing.T) {
	dir := script(t, `
mkdir d
printf 'one\ntwo\nthree\nfour\nfive\nsix\n' > d/keep
echo gone > gone
printf 'a\000b' > bin
commit base
git mv d/keep d/renamed
rm gone
echo new > added
echo more >> file
commit change
`)
	r, err := Open(filepath.Join(dir, "d"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	h, err := r.Log(10, false, "")
	if err != nil {
		t.Fatal(err)
	}
	head, base := h.Commits[0], h.Commits[1]
	changes, err := r.Changes(head.FirstParent, head.Hash)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range changes {
		got = append(got, string(c.Status())+" "+c.Path)
	}
	if s := strings.Join(got, ", "); s != "A added, R d/renamed, M file, D gone" {
		t.Errorf("changes = %s", s)
	}
	if changes[1].OldPath != "d/keep" {
		t.Errorf("rename OldPath = %q", changes[1].OldPath)
	}

	all, err := r.Changes(base.FirstParent, base.Hash)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 4 || all[0].Status() != 'A' {
		t.Errorf("root commit changes = %+v", all)
	}

	files, err := r.Files(base.Hash)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range files {
		paths = append(paths, f.Path)
	}
	if s := strings.Join(paths, " "); s != "bin d/keep file gone" {
		t.Errorf("files = %s", s)
	}
	c, err := r.Content(files[0])
	if err != nil || c.Notice != "binary file (3 bytes)" {
		t.Errorf("bin content = %+v, %v", c, err)
	}
	c, err = r.Content(files[3])
	if err != nil || c.Text != "gone\n" {
		t.Errorf("gone content = %+v, %v", c, err)
	}
}

// A repository may be opened from a subdirectory, as a bare repository,
// and as a linked worktree, also when it uses extensions that do not
// matter for reading history.
func TestOpenLayouts(t *testing.T) {
	dir := script(t, `
mkdir -p sub/dir
commit one sub/dir/file
commit two
git config extensions.worktreeConfig true
git config extensions.preciousObjects true
git worktree add -q ../linked -b other
git clone -q --bare . ../bare.git
(cd ../linked && commit three)
`)
	parent := filepath.Dir(dir)
	t.Cleanup(func() { os.RemoveAll(filepath.Join(parent, "linked")); os.RemoveAll(filepath.Join(parent, "bare.git")) })
	tests := []struct{ path, want string }{
		{dir, "two one"},
		{filepath.Join(dir, "sub", "dir"), "two one"},
		{filepath.Join(parent, "bare.git"), "two one"},
		{filepath.Join(parent, "linked"), "three two one"},
	}
	for _, tt := range tests {
		r, err := Open(tt.path)
		if err != nil {
			t.Errorf("Open(%s): %v", tt.path, err)
			continue
		}
		h, err := r.Log(10, false, "")
		r.Close()
		if err != nil {
			t.Errorf("Log in %s: %v", tt.path, err)
			continue
		}
		if got := subjects(h); got != tt.want {
			t.Errorf("history of %s = %q, want %q", tt.path, got, tt.want)
		}
	}
	if _, err := Open(t.TempDir()); err == nil {
		t.Error("Open of a directory outside any repository did not fail")
	}

	// An extension that changes the object format is still refused.
	sha256 := script(t, "commit one\ngit config core.repositoryformatversion 1\ngit config extensions.objectFormat sha256\n")
	if _, err := Open(sha256); err == nil {
		t.Error("Open of a repository with another object format did not fail")
	}
}

// A commit that arrives in a new pack while the repository is open is
// found.
func TestResolvesAfterFetch(t *testing.T) {
	dir := script(t, `
commit one
git clone -q --bare . ../origin.git
git remote add origin ../origin.git
`)
	parent := filepath.Dir(dir)
	t.Cleanup(func() {
		os.RemoveAll(filepath.Join(parent, "origin.git"))
		os.RemoveAll(filepath.Join(parent, "other"))
	})
	r, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	// Another clone adds commits to the origin, which are then fetched
	// as a pack, not as loose objects.
	out, err := exec.Command("sh", "-ec", `
cd "$1/.."
git clone -q origin.git other
cd other
git config user.name T
git config user.email t@example.com
for i in 1 2 3; do echo $i >> file; git commit -q -am "more $i"; done
git push -q origin HEAD:refs/heads/more
git rev-parse HEAD
`, "sh", dir).Output()
	if err != nil {
		t.Fatalf("script: %v", err)
	}
	hash := strings.TrimSpace(string(out))
	if r.Resolves(hash) {
		t.Fatal("the commit resolves before it is fetched")
	}
	fetch := exec.Command("git", "-C", dir, "-c", "fetch.unpackLimit=1", "fetch", "-q", "origin", "refs/heads/more")
	if out, err := fetch.CombinedOutput(); err != nil {
		t.Fatalf("fetch: %v\n%s", err, out)
	}
	if !r.Resolves(hash) {
		t.Error("the commit does not resolve after it is fetched")
	}
}

// A branch whose name is also the start of the hash of another commit
// resolves to the branch, as in git.
func TestResolvePrefersRefToHashPrefix(t *testing.T) {
	dir := script(t, `
commit one
name=$(git rev-parse HEAD | cut -c1-4)
commit two
commit three
git branch "$name"
git tag -a -m annotated v1 HEAD~1
echo "$name" > ../name
`)
	t.Cleanup(func() { os.Remove(filepath.Join(filepath.Dir(dir), "name")) })
	name, err := os.ReadFile(filepath.Join(filepath.Dir(dir), "name"))
	if err != nil {
		t.Fatal(err)
	}
	branch := strings.TrimSpace(string(name))
	r, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for rev, want := range map[string]string{
		branch:        "HEAD",
		branch + "~1": "HEAD~1",
		"v1":          "HEAD~1",
		"main~2":      "HEAD~2",
	} {
		out, err := exec.Command("git", "-C", dir, "rev-parse", want+"^{commit}").Output()
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := r.Resolve(rev); !ok || got.String() != strings.TrimSpace(string(out)) {
			t.Errorf("Resolve(%q) = %s, %v, want %s", rev, got, ok, want)
		}
	}
	// The history that starts at the branch starts at its commit.
	hist, err := r.Log(10, false, branch)
	if err != nil {
		t.Fatal(err)
	}
	if got := subjects(hist); !strings.HasPrefix(got, "three") {
		t.Errorf("history of the branch is %q, want it to start at three", got)
	}
}

// A shallow repository lacks the parents of the commits where its history
// was cut off. The history ends there.
func TestLogOfShallowRepository(t *testing.T) {
	dir := t.TempDir()
	out, err := exec.Command("sh", "-ec", `
		cd "$1"
		git init -q -b main origin
		cd origin
		git config user.name T
		git config user.email t@example.com
		for n in 1 2 3 4; do
			git commit -q --allow-empty -m "commit $n"
		done
		cd ..
		git clone -q --depth=2 "file://$1/origin" shallow
	`, "sh", dir).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	r, err := Open(dir + "/shallow")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if !r.Shallow() {
		t.Error("the repository does not count as shallow")
	}
	hist, err := r.Log(100, false, "")
	if err != nil {
		t.Fatal(err)
	}
	var subjects []string
	for _, c := range hist.Commits {
		subjects = append(subjects, c.Subject)
	}
	if got := strings.Join(subjects, ", "); got != "commit 4, commit 3" {
		t.Errorf("commits: %s, want commit 4, commit 3", got)
	}
}

// objectFiles lists the files below the object directory of a repository.
func objectFiles(t *testing.T, dir string) string {
	t.Helper()
	var names []string
	err := filepath.WalkDir(filepath.Join(dir, ".git", "objects"), func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			names = append(names, path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(names, "\n")
}

// The staged and the unstaged changes are commits above HEAD, which exist
// outside of the repository.
func TestLogShowsUncommittedChanges(t *testing.T) {
	dir := script(t, `
echo '*.log' > .gitignore
commit one
commit two other
echo staged >> file
git add file
echo unstaged >> file
echo new > untracked
echo junk > build.log
rm other
`)
	index, err := os.ReadFile(filepath.Join(dir, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	objects := objectFiles(t, dir)
	r, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	h, err := r.Log(2, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := subjects(h), "Unstaged changes Staged changes two one"; got != want {
		t.Fatalf("history = %q, want %q", got, want)
	}
	unstaged, staged, head := h.Commits[0], h.Commits[1], h.Commits[2]
	if !unstaged.Uncommitted || !staged.Uncommitted || head.Uncommitted || h.Mainline != 0 || h.Tip != head.Hash {
		t.Errorf("history = %+v", h)
	}
	paths := func(from, to Hash) string {
		changes, err := r.Changes(from, to)
		if err != nil {
			t.Fatal(err)
		}
		var s []string
		for _, c := range changes {
			s = append(s, string(c.Status())+" "+c.Path)
		}
		return strings.Join(s, ", ")
	}
	if got := paths(head.Hash, staged.Hash); got != "M file" {
		t.Errorf("staged changes = %s", got)
	}
	if got := paths(staged.Hash, unstaged.Hash); got != "M file, D other, A untracked" {
		t.Errorf("unstaged changes = %s", got)
	}
	f, _ := r.FileAt(unstaged.Hash, "file")
	if c, err := r.Content(f); err != nil || c.Text != "one\nstaged\nunstaged\n" {
		t.Errorf("file with unstaged changes = %q, %v", c.Text, err)
	}

	// A new walk starts with the changes as they were last read.
	w, err := r.Walk(false, "")
	if err != nil {
		t.Fatal(err)
	}
	if h, err := w.Load(2); err != nil || subjects(h) != "Unstaged changes Staged changes two one" || h.Mainline != 0 {
		t.Errorf("history before a snapshot = %q, %v", subjects(h), err)
	}

	// The same changes are the same commits. Changes that have gone leave
	// no commit.
	again, err := r.Log(2, false, "")
	if err != nil || again.Commits[0].Hash != unstaged.Hash {
		t.Errorf("second history = %v, %v", subjects(again), err)
	}
	if out, err := exec.Command("git", "-C", dir, "add", "-A").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	index, _ = os.ReadFile(filepath.Join(dir, ".git", "index"))
	objects = objectFiles(t, dir)
	if h, err = r.Log(2, false, ""); err != nil || subjects(h) != "Staged changes two one" {
		t.Errorf("history with all staged = %q, %v", subjects(h), err)
	}
	if h, err = r.Log(2, false, "HEAD"); err != nil || subjects(h) != "two one" {
		t.Errorf("history of a revision = %q, %v", subjects(h), err)
	}

	if now, _ := os.ReadFile(filepath.Join(dir, ".git", "index")); string(now) != string(index) {
		t.Error("the index was written")
	}
	if now := objectFiles(t, dir); now != objects {
		t.Errorf("objects were written to the repository:\n%s\nbefore:\n%s", now, objects)
	}
	scratch := r.scratch
	r.Close()
	if _, err := os.Stat(scratch); !os.IsNotExist(err) {
		t.Errorf("the scratch directory %s was not removed: %v", scratch, err)
	}
}

func TestLogOfCleanAndConflictedWorktree(t *testing.T) {
	dir := script(t, `
commit base
git checkout -q -b topic
commit theirs
git checkout -q main
commit ours
`)
	r, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if h, err := r.Log(10, false, ""); err != nil || subjects(h) != "ours base" {
		t.Errorf("clean history = %q, %v", subjects(h), err)
	}
	// A conflict leaves an index that is not a tree.
	exec.Command("git", "-C", dir, "merge", "-q", "topic").Run()
	h, err := r.Log(10, false, "")
	if err != nil || subjects(h) != "Uncommitted changes ours base" {
		t.Fatalf("conflicted history = %q, %v", subjects(h), err)
	}
	f, _ := r.FileAt(h.Commits[0].Hash, "file")
	if c, _ := r.Content(f); !strings.Contains(c.Text, "<<<<<<<") {
		t.Errorf("conflicted file = %q", c.Text)
	}
}

// A history that is loaded in steps ends up as one that is loaded at once.
func TestWalkInSteps(t *testing.T) {
	r, err := Open(script(t, branchy))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	want, err := r.Log(100, true, "")
	if err != nil {
		t.Fatal(err)
	}
	// The oldest commit is asked for by name, so it is there from the start.
	oldest := want.Commits[len(want.Commits)-1]
	w, err := r.Walk(true, "", oldest.Hash.String())
	if err != nil {
		t.Fatal(err)
	}
	h, err := w.Load(2)
	if err != nil {
		t.Fatal(err)
	}
	if got := subjects(h); got != "s4 w1 s1" || !h.Truncated {
		t.Errorf("first step = %q, truncated %v", got, h.Truncated)
	}
	for steps := 1; h.Truncated; steps++ {
		if h, err = w.Load(2); err != nil || steps > 10 {
			t.Fatal(err, steps)
		}
	}
	if got := subjects(h); got != subjects(want) {
		t.Errorf("history in steps = %q, want %q", got, subjects(want))
	}
	for i, c := range h.Commits {
		if fmt.Sprint(c.Parents) != fmt.Sprint(want.Commits[i].Parents) {
			t.Errorf("parents of %s = %v, want %v", c.Subject, c.Parents, want.Commits[i].Parents)
		}
	}
}

// A packed tag is on the commit that its tag object points at.
func TestLogWithPackedTags(t *testing.T) {
	r, err := Open(script(t, branchy+"git tag light HEAD~1\ngit pack-refs --all\n"))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	for _, all := range []bool{false, true} {
		h, err := r.Log(100, all, "")
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, c := range h.Commits {
			if c.Subject == "s4" || c.Subject == "M1" {
				got = append(got, fmt.Sprint(c.Refs))
			}
		}
		if want := "[{HEAD 0} {main 1} {v1 3}] [{light 3}]"; strings.Join(got, " ") != want {
			t.Errorf("refs with all = %v: %s, want %s", all, got, want)
		}
	}
}

func TestGrep(t *testing.T) {
	dir := script(t, `
mkdir d
printf 'open\nreopen\nto open it\n' > d/a
printf 'a\000open' > bin
commit base
printf 'open again\n' > d/b
`)
	r, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	h, err := r.Log(10, false, "")
	if err != nil {
		t.Fatal(err)
	}
	// The first commit holds the file that is not committed, the last
	// one does not. A word inside another word and a binary file do not
	// count.
	for i, want := range []string{"map[d/a:[0 2] d/b:[0]] false", "map[d/a:[0 2]] false"} {
		lines, more, err := r.Grep(context.Background(), h.Commits[i].Hash, "open", 10)
		if got := fmt.Sprint(lines, more); err != nil || got != want {
			t.Errorf("commit %d: got %s, %v, want %s", i, got, err, want)
		}
	}
	lines, more, err := r.Grep(context.Background(), h.Commits[1].Hash, "open", 1)
	if got, want := fmt.Sprint(lines, more), "map[d/a:[0]] true"; err != nil || got != want {
		t.Errorf("with a limit: got %s, %v, want %s", got, err, want)
	}
	lines, more, err = r.Grep(context.Background(), h.Commits[1].Hash, "absent", 10)
	if len(lines) != 0 || more || err != nil {
		t.Errorf("without a match: got %v, %v, %v", lines, more, err)
	}
}

func TestGrepFilesAndChanging(t *testing.T) {
	dir := script(t, `
mkdir d
printf 'Open\n' > d/a
printf 'shut\n' > b
commit base
git checkout -q -b topic
printf 'open wide\n' > d/c.txt
commit topic tfile
git checkout -q main
commit main
merge merged topic
printf 'Open\nmore\n' > d/a
commit edit
`)
	r, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	h, err := r.Log(10, false, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, c := range []struct {
		p    Pattern
		want string
	}{
		{Pattern{Text: "open", Fold: true}, "[d/a d/c.txt]"},
		{Pattern{Text: "open"}, "[d/c.txt]"},
		{Pattern{Text: "o.en"}, "[]"},
		{Pattern{Text: "^o.en w", Regexp: true}, "[d/c.txt]"},
		{Pattern{Text: "^o.EN", Regexp: true, Fold: true}, "[d/a d/c.txt]"},
		{Pattern{Text: "absent", Fold: true}, "[]"},
	} {
		paths, err := r.GrepFiles(ctx, h.Commits[0].Hash, c.p)
		if got := fmt.Sprint(paths); err != nil || got != c.want {
			t.Errorf("files with %+v: got %s, %v, want %s", c.p, got, err, c.want)
		}
	}
	var all []Hash
	for _, c := range h.Commits {
		all = append(all, c.Hash)
	}
	subjects := func(found []Hash) string {
		is := map[Hash]bool{}
		for _, h := range found {
			is[h] = true
		}
		var got []string
		for _, commit := range h.Commits {
			if is[commit.Hash] {
				got = append(got, commit.Subject)
			}
		}
		return strings.Join(got, " ")
	}
	for _, c := range []struct {
		p    Pattern
		want string
	}{
		// A merge counts for what its branch brought in. The commit
		// that added a line below "Open" did not change that line.
		{Pattern{Text: "open", Fold: true}, "merged topic base"},
		{Pattern{Text: "open"}, "merged topic"},
		{Pattern{Text: "o.en", Fold: true}, ""},
		{Pattern{Text: "o.en$", Regexp: true, Fold: true}, "base"},
		{Pattern{Text: "(wide|more)$", Regexp: true}, "edit merged topic"},
	} {
		found, err := r.ChangingLines(ctx, all, c.p)
		if got := subjects(found); err != nil || got != c.want {
			t.Errorf("commits with lines of %+v: got %q, %v, want %q", c.p, got, err, c.want)
		}
	}
	for text, want := range map[string]string{"d/c": "merged topic", "D/C": "", "file": "edit merged topic main base", "": "edit merged topic main base"} {
		found, err := r.ChangingPaths(ctx, all, func(path string) bool { return strings.Contains(path, text) })
		if got := subjects(found); err != nil || got != want {
			t.Errorf("commits with paths of %q: got %q, %v, want %q", text, got, err, want)
		}
	}
}

func TestCheckout(t *testing.T) {
	dir := script(t, `
commit one
commit two
`)
	r, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	h, err := r.Log(10, false, "")
	if err != nil {
		t.Fatal(err)
	}
	// With nothing uncommitted, the files are those of HEAD.
	if got := r.Checkout(h.Commits[0].Hash); got != dir {
		t.Errorf("HEAD: got %q, want %q", got, dir)
	}
	if got := r.Checkout(h.Commits[1].Hash); got != "" {
		t.Errorf("the parent of HEAD: got %q, want none", got)
	}
	// With a change, they are those of the commit that stands for it.
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := r.Checkout(h.Commits[0].Hash); got != "" {
		t.Errorf("HEAD with a change: got %q, want none", got)
	}
	if h, err = r.Log(10, false, ""); err != nil {
		t.Fatal(err)
	}
	if got := r.Checkout(h.Commits[0].Hash); got != dir || !h.Commits[0].Uncommitted {
		t.Errorf("the uncommitted changes: got %q, want %q", got, dir)
	}
	if got := r.Checkout(h.Commits[1].Hash); got != "" {
		t.Errorf("HEAD below uncommitted changes: got %q, want none", got)
	}
}
