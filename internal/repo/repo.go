// Package repo reads commit history, trees and file contents from a Git
// repository.
package repo

import (
	"bufio"
	"bytes"
	"container/heap"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/osfs"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/cache"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage/filesystem"
	"github.com/go-git/go-git/v5/storage/filesystem/dotgit"
)

// MaxBlobSize is the largest file the app loads for display.
const MaxBlobSize = 4 << 20

type Hash = plumbing.Hash

type RefKind int

const (
	RefHead RefKind = iota
	RefBranch
	RefRemote
	RefTag
	// RefForge is a label that a forge backend adds, such as the base of
	// a merge request. It is not a ref of the repository.
	RefForge
)

type Ref struct {
	Name string
	Kind RefKind
}

type Commit struct {
	Hash Hash
	// Parents holds the row of each parent in the loaded history, or -1
	// for a parent beyond the load limit.
	Parents []int
	// FirstParent is the hash of the first parent, or the zero hash for a
	// root commit. It is set even when that parent is not loaded.
	FirstParent Hash
	Subject     string
	Message     string // the whole message, which starts with the subject
	Author      string
	Email       string // of the author
	When        time.Time
	Refs        []Ref
	// Uncommitted marks a commit that stands for changes of the worktree.
	// It exists only while the repository is open.
	Uncommitted bool
}

// History is a commit list in display order, children before parents.
type History struct {
	Commits []*Commit
	// Tip is the commit that the history starts from: the requested
	// revision, or the commit that HEAD points at.
	Tip Hash
	// Mainline is the row of the commit whose first-parent chain is the
	// mainline, or -1.
	Mainline int
	// Truncated reports that older commits exist beyond the load limit.
	Truncated bool
}

// Repo is safe for use by several goroutines. Calls run one at a time.
type Repo struct {
	mu   sync.Mutex
	r    *git.Repository
	st   *storage
	path string
	// worktree is the directory of the checked out files, or empty for a
	// bare repository. gitDir holds its index, and objects is the object
	// directory of the repository.
	worktree, gitDir, objects string
	// scratch is a temporary directory for the commits that stand for
	// uncommitted changes, or empty before the first of them. snapshot
	// holds the most recent of these commits, newest first. snapshots is
	// held while they are written.
	scratch   string
	snapshot  []Hash
	snapshots sync.Mutex
}

// Close removes the temporary files of the repository.
func (r *Repo) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.scratch != "" {
		os.RemoveAll(r.scratch)
	}
}

// Path returns the path that the repository was opened with.
func (r *Repo) Path() string {
	return r.path
}

// Refresh makes commits visible that were added to the repository on disk
// since it was opened, for example by a fetch or a commit.
func (r *Repo) Refresh() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.st.Reindex()
}

// Remote is a configured remote and its first URL.
type Remote struct {
	Name, URL string
}

func (r *Repo) Remotes() []Remote {
	remotes, err := r.r.Remotes()
	if err != nil {
		return nil
	}
	var out []Remote
	for _, remote := range remotes {
		if c := remote.Config(); len(c.URLs) > 0 {
			out = append(out, Remote{c.Name, c.URLs[0]})
		}
	}
	return out
}

// Shallow reports whether the repository holds only a part of its
// history, as after a fetch with a depth.
func (r *Repo) Shallow() bool {
	cut, err := r.st.Shallow()
	return err == nil && len(cut) > 0
}

// ParseHash converts the hexadecimal form of a hash.
func ParseHash(s string) Hash {
	return plumbing.NewHash(s)
}

// Resolve returns the commit that rev names, as a hash, a ref name or an
// expression such as HEAD~2.
func (r *Repo) Resolve(rev string) (Hash, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	resolve := func() (Hash, bool) {
		h, err := r.revision(rev)
		if err != nil {
			return Hash{}, false
		}
		_, err = r.r.CommitObject(*h)
		return *h, err == nil
	}
	if h, ok := resolve(); ok {
		return h, true
	}
	// The commit may be in a pack that a fetch added since the packs
	// were last listed.
	r.st.Reindex()
	return resolve()
}

// revision returns the object that rev names. A name that is both a ref
// and the start of a hash is the ref, as in git, also before a suffix such
// as ~2. The library alone takes the hash.
func (r *Repo) revision(rev string) (*plumbing.Hash, error) {
	name := rev
	if i := strings.IndexAny(rev, "^~@:"); i > 0 {
		name = rev[:i]
	}
	for _, rule := range plumbing.RefRevParseRules {
		full := fmt.Sprintf(rule, name)
		if _, err := r.r.Reference(plumbing.ReferenceName(full), true); err == nil {
			rev = full + rev[len(name):]
			break
		}
	}
	return r.r.ResolveRevision(plumbing.Revision(rev))
}

// Resolves reports whether rev names a commit.
func (r *Repo) Resolves(rev string) bool {
	_, ok := r.Resolve(rev)
	return ok
}

func Open(path string) (*Repo, error) {
	worktree, gitDir, commonDir, err := findGitDir(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	var fs billy.Filesystem = osfs.New(gitDir)
	objects := filepath.Join(gitDir, "objects")
	if commonDir != "" {
		// A linked worktree keeps HEAD in its own directory and the
		// objects and branches in the directory of the main repository.
		fs = dotgit.NewRepositoryFilesystem(fs, osfs.New(commonDir))
		objects = filepath.Join(commonDir, "objects")
	}
	st := &storage{Storage: filesystem.NewStorage(fs, cache.NewObjectLRUDefault())}
	// The worktree is not passed on, because only history is read.
	r, err := git.Open(st, nil)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return &Repo{r: r, st: st, path: path, worktree: worktree, gitDir: gitDir, objects: objects}, nil
}

// findGitDir returns the Git directory of the repository that path is
// in: path itself for a bare repository, or the .git of path or of the
// nearest directory above it. worktree is the directory that holds the
// .git, or empty for a bare repository. For a linked worktree, commonDir
// is the Git directory of the main repository, and otherwise it is empty.
func findGitDir(path string) (worktree, gitDir, commonDir string, err error) {
	dir, err := filepath.Abs(path)
	if err != nil {
		return "", "", "", err
	}
	for {
		dot := filepath.Join(dir, ".git")
		if info, err := os.Stat(dot); err == nil && info.IsDir() {
			gitDir, worktree = dot, dir
		} else if err == nil {
			// A worktree or a submodule has a file that names the directory.
			data, err := os.ReadFile(dot)
			if err != nil {
				return "", "", "", err
			}
			target, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: ")
			if !ok {
				return "", "", "", fmt.Errorf("%s does not name a Git directory", dot)
			}
			gitDir = absFrom(dir, target)
			worktree = dir
		} else if isGitDir(dir) {
			gitDir = dir
		}
		if gitDir != "" {
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", "", "", git.ErrRepositoryNotExists
		}
		dir = parent
	}
	if data, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
		commonDir = absFrom(gitDir, strings.TrimSpace(string(data)))
	}
	return worktree, gitDir, commonDir, nil
}

// absFrom resolves a path that may be relative to dir.
func absFrom(dir, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(dir, path)
}

// isGitDir reports whether dir looks like a Git directory, as a bare
// repository is.
func isGitDir(dir string) bool {
	for _, name := range []string{"HEAD", "objects", "refs"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			return false
		}
	}
	return true
}

// ignoredExtensions are repository extensions that do not change how
// history is read. go-git refuses a repository with any extension it does
// not implement, so these are hidden from it.
//
// worktreeConfig adds a configuration file per worktree. preciousObjects
// forbids pruning. partialClone names the remote that holds objects left
// out of the clone, and reading such an object fails where it is needed.
var ignoredExtensions = []string{"worktreeConfig", "preciousObjects", "partialClone"}

// storage is a repository on disk whose configuration leaves out the
// ignored extensions.
type storage struct {
	*filesystem.Storage
	// scratch holds objects that are not written to the repository, or
	// is nil.
	scratch *filesystem.ObjectStorage
}

func (s *storage) EncodedObject(t plumbing.ObjectType, h plumbing.Hash) (plumbing.EncodedObject, error) {
	obj, err := s.Storage.EncodedObject(t, h)
	if err == plumbing.ErrObjectNotFound && s.scratch != nil {
		return s.scratch.EncodedObject(t, h)
	}
	return obj, err
}

// uncommitted writes the changes of the worktree as commits and returns
// them, newest first: the unstaged changes, with the untracked files that
// are not ignored, on top of the staged changes on top of head. A part
// without changes has no commit. While the index holds a conflict, the
// staged changes are not a tree, and one commit holds all changes.
//
// The commits and their files go to the scratch directory, and the index
// is read from a copy, so the repository is not written to. A commit
// depends on its content and on head only, so it keeps its hash for as
// long as the changes stay the same.
//
// This can take seconds where large files are not committed, and the
// repository can be read meanwhile.
func (r *Repo) uncommitted(head *object.Commit) ([]Hash, error) {
	if r.worktree == "" {
		return nil, nil
	}
	r.snapshots.Lock()
	defer r.snapshots.Unlock()
	r.mu.Lock()
	if r.scratch == "" {
		dir, err := os.MkdirTemp("", "gitj-")
		if err == nil {
			err = os.Mkdir(filepath.Join(dir, "objects"), 0o700)
		}
		if err != nil {
			r.mu.Unlock()
			return nil, err
		}
		r.scratch = dir
		// A file that is too large to show is not read into memory.
		r.st.scratch = filesystem.NewObjectStorageWithOptions(dotgit.New(osfs.New(dir)), cache.NewObjectLRUDefault(),
			filesystem.Options{LargeObjectThreshold: MaxBlobSize})
	}
	scratch := r.scratch
	r.mu.Unlock()
	index := filepath.Join(scratch, "index")
	switch data, err := os.ReadFile(filepath.Join(r.gitDir, "index")); {
	case errors.Is(err, os.ErrNotExist):
		os.Remove(index)
	case err != nil:
		return nil, err
	default:
		if err := os.WriteFile(index, data, 0o600); err != nil {
			return nil, err
		}
	}
	date := fmt.Sprintf("@%d +0000", head.Committer.When.Unix())
	run := func(args ...string) (string, error) {
		cmd := exec.Command("git", args...)
		cmd.Dir = r.worktree
		cmd.Env = append(os.Environ(),
			"GIT_INDEX_FILE="+index,
			"GIT_OBJECT_DIRECTORY="+filepath.Join(scratch, "objects"),
			"GIT_ALTERNATE_OBJECT_DIRECTORIES="+r.objects,
			"GIT_AUTHOR_NAME=gitj", "GIT_AUTHOR_EMAIL=gitj", "GIT_AUTHOR_DATE="+date,
			"GIT_COMMITTER_NAME=gitj", "GIT_COMMITTER_EMAIL=gitj", "GIT_COMMITTER_DATE="+date)
		out, err := cmd.Output()
		if err != nil {
			var exit *exec.ExitError
			errors.As(err, &exit)
			if exit != nil {
				err = fmt.Errorf("%w: %s", err, bytes.TrimSpace(exit.Stderr))
			}
			return "", fmt.Errorf("git %s: %w", args[0], err)
		}
		return strings.TrimSpace(string(out)), nil
	}
	var commits []Hash
	parent, parentTree := head.Hash, head.TreeHash.String()
	commit := func(tree, subject string) error {
		if tree == parentTree {
			return nil
		}
		out, err := run("commit-tree", tree, "-p", parent.String(), "-m", subject)
		if err != nil {
			return err
		}
		parent, parentTree = plumbing.NewHash(out), tree
		commits = append([]Hash{parent}, commits...)
		return nil
	}
	subject := "Uncommitted changes"
	// An index with a conflict cannot be written as a tree.
	if tree, err := run("write-tree"); err == nil {
		subject = "Unstaged changes"
		if err := commit(tree, "Staged changes"); err != nil {
			return nil, err
		}
	}
	if _, err := run("add", "--all"); err != nil {
		return nil, err
	}
	tree, err := run("write-tree")
	if err != nil {
		return nil, err
	}
	return commits, commit(tree, subject)
}

func (s *storage) Config() (*config.Config, error) {
	c, err := s.Storage.Config()
	if err != nil || c.Raw == nil || !c.Raw.HasSection("extensions") {
		return c, err
	}
	section := c.Raw.Section("extensions")
	for _, name := range ignoredExtensions {
		// Option names are matched without regard to case.
		for _, o := range section.Options {
			if strings.EqualFold(o.Key, name) {
				section.RemoveOption(o.Key)
				break
			}
		}
	}
	if len(section.Options) == 0 {
		c.Raw.RemoveSection("extensions")
	}
	return c, nil
}

// Walk is a history that is loaded in steps, the most recent commits
// first. It is for use by one goroutine at a time.
type Walk struct {
	r             *Repo
	tip, mainline Hash
	// head is the commit that the uncommitted changes are shown above, or
	// zero for a walk without them. headIsMainline says that it is the
	// tip of the mainline.
	head           Hash
	headIsMainline bool
	refs           map[Hash][]Ref
	// shallow holds the commits where the history of a shallow repository
	// was cut off, which lack their parents.
	shallow map[Hash]bool
	// uncommitted flags the commits that stand for uncommitted changes,
	// which are the first of picked.
	uncommitted map[Hash]bool
	// loaded holds every commit that was read, queue those that wait to
	// be picked, newest first, and picked those of the history.
	loaded map[Hash]*object.Commit
	queue  commitHeap
	picked []*object.Commit
	inSet  map[Hash]bool
	// forced are commits to show even when they are older than the
	// number of commits asked for allows.
	forced []Hash
}

// Walk starts a history. With an empty rev it starts at HEAD and the
// mainline branch (main or master), and the mainline is that branch. The
// uncommitted changes of the worktree are then commits above HEAD, as
// Snapshot last found them. Otherwise it starts at the revision rev, such as a hash or
// HEAD~10, and the mainline is its first-parent chain. With all set, every
// ref is a starting point too. So is every commit that extra names, as a
// hash or as another revision, and that the repository has.
func (r *Repo) Walk(all bool, rev string, extra ...string) (*Walk, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	w := &Walk{
		r:           r,
		refs:        map[Hash][]Ref{},
		shallow:     map[Hash]bool{},
		uncommitted: map[Hash]bool{},
		loaded:      map[Hash]*object.Commit{},
		inSet:       map[Hash]bool{},
	}
	head, err := r.r.Head()
	if err != nil {
		return nil, fmt.Errorf("read HEAD: %w", err)
	}
	w.refs[head.Hash()] = append(w.refs[head.Hash()], Ref{"HEAD", RefHead})
	w.tip = head.Hash()
	if rev != "" {
		h, err := r.revision(rev)
		if err != nil {
			return nil, fmt.Errorf("resolve revision %q: %w", rev, err)
		}
		w.tip = *h
	}
	tips := []Hash{w.tip}
	w.mainline = w.tip
	for _, name := range extra {
		h := plumbing.NewHash(name)
		if !plumbing.IsHash(name) {
			resolved, err := r.revision(name)
			if err != nil {
				continue
			}
			h = *resolved
		}
		if _, err := r.r.CommitObject(h); err == nil {
			tips = append(tips, h)
			w.forced = append(w.forced, h)
		}
	}

	iter, err := r.r.References()
	if err != nil {
		return nil, err
	}
	branches := map[string]Hash{}
	peeled := r.packedTags()
	err = iter.ForEach(func(ref *plumbing.Reference) error {
		if ref.Type() != plumbing.HashReference {
			return nil
		}
		name := ref.Name()
		var kind RefKind
		switch {
		case name.IsBranch():
			kind = RefBranch
		case name.IsRemote():
			kind = RefRemote
		case name.IsTag():
			kind = RefTag
		default:
			return nil
		}
		// A branch points at a commit. Only a tag may point at a tag
		// object, and reading the object of every ref takes long in a
		// repository with many of them.
		h := ref.Hash()
		if p, ok := peeled[h]; ok && !all {
			h = p
		} else if kind == RefTag {
			if h = r.peel(h); h.IsZero() {
				return nil
			}
		}
		w.refs[h] = append(w.refs[h], Ref{name.Short(), kind})
		if kind == RefBranch {
			branches[name.Short()] = h
		}
		if all {
			tips = append(tips, h)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, name := range []string{"master", "main"} {
		if h, ok := branches[name]; ok && rev == "" {
			w.mainline = h
		}
	}
	tips = append(tips, w.mainline)
	if cut, err := r.st.Shallow(); err == nil {
		for _, h := range cut {
			w.shallow[h] = true
		}
	}
	for _, h := range tips {
		if err := w.push(h); err != nil {
			return nil, err
		}
	}
	if rev == "" {
		w.head, w.headIsMainline = head.Hash(), w.mainline == head.Hash()
		if err := w.setUncommitted(r.snapshot); err != nil {
			return nil, err
		}
	}
	return w, nil
}

// Snapshot reads the uncommitted changes of the worktree again, see
// uncommitted. The next Load returns a history with them. Another
// goroutine may call Load meanwhile.
func (w *Walk) Snapshot() error {
	if w.head.IsZero() {
		return nil
	}
	w.r.mu.Lock()
	head := w.loaded[w.head]
	w.r.mu.Unlock()
	hashes, err := w.r.uncommitted(head)
	w.r.mu.Lock()
	defer w.r.mu.Unlock()
	w.r.snapshot = hashes
	return errors.Join(err, w.setUncommitted(hashes))
}

// setUncommitted replaces the commits that stand for uncommitted changes.
// They are the top of the history, and of the mainline when HEAD is its
// tip.
func (w *Walk) setUncommitted(hashes []Hash) error {
	w.picked = w.picked[len(w.uncommitted):]
	for h := range w.uncommitted {
		delete(w.inSet, h)
		delete(w.loaded, h)
	}
	clear(w.uncommitted)
	if w.headIsMainline {
		w.mainline = w.head
	}
	commits := make([]*object.Commit, 0, len(hashes)+len(w.picked))
	for _, h := range hashes {
		c, err := w.r.r.CommitObject(h)
		if err != nil {
			return fmt.Errorf("read commit %s: %w", h, err)
		}
		w.loaded[h], w.uncommitted[h], w.inSet[h] = c, true, true
		commits = append(commits, c)
	}
	w.picked = append(commits, w.picked...)
	if w.headIsMainline && len(hashes) > 0 {
		w.mainline = hashes[0]
	}
	return nil
}

// push reads a commit and queues it, unless it was read before.
func (w *Walk) push(h Hash) error {
	if _, ok := w.loaded[h]; ok {
		return nil
	}
	c, err := w.r.r.CommitObject(h)
	if err != nil {
		return fmt.Errorf("read commit %s: %w", h, err)
	}
	w.loaded[h] = c
	heap.Push(&w.queue, c)
	return nil
}

// Load adds the n most recent commits by committer date that the walk
// has not loaded yet, and returns the history of all that it has loaded.
// The uncommitted changes do not count.
func (w *Walk) Load(n int) (*History, error) {
	w.r.mu.Lock()
	defer w.r.mu.Unlock()
	for w.queue.Len() > 0 && n > 0 {
		c := heap.Pop(&w.queue).(*object.Commit)
		if !w.inSet[c.Hash] {
			w.inSet[c.Hash] = true
			w.picked = append(w.picked, c)
			n--
		}
		for _, p := range c.ParentHashes {
			if err := w.push(p); err != nil && !(w.shallow[c.Hash] && errors.Is(err, plumbing.ErrObjectNotFound)) {
				return nil, err
			}
		}
	}
	for _, h := range w.forced {
		if !w.inSet[h] {
			w.inSet[h] = true
			w.picked = append(w.picked, w.loaded[h])
		}
	}
	// A forced commit stays in the queue until its parents are due.
	truncated := false
	for _, c := range w.queue {
		truncated = truncated || !w.inSet[c.Hash]
	}

	// Order children before parents. Taking the most recently unblocked
	// commit first keeps each branch contiguous below its merge commit.
	children := make(map[Hash]int, len(w.picked))
	for _, c := range w.picked {
		for _, p := range c.ParentHashes {
			if w.inSet[p] {
				children[p]++
			}
		}
	}
	var stack []*object.Commit
	for i := len(w.picked) - 1; i >= 0; i-- {
		if children[w.picked[i].Hash] == 0 {
			stack = append(stack, w.picked[i])
		}
	}
	hist := &History{Tip: w.tip, Mainline: -1, Truncated: truncated}
	row := make(map[Hash]int, len(w.picked))
	for len(stack) > 0 {
		c := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		row[c.Hash] = len(hist.Commits)
		out := &Commit{
			Hash:        c.Hash,
			Subject:     subject(c.Message),
			Message:     c.Message,
			Author:      c.Author.Name,
			Email:       c.Author.Email,
			When:        c.Author.When,
			Refs:        slices.Clone(w.refs[c.Hash]),
			Uncommitted: w.uncommitted[c.Hash],
		}
		if len(c.ParentHashes) > 0 {
			out.FirstParent = c.ParentHashes[0]
		}
		sort.SliceStable(out.Refs, func(i, j int) bool { return out.Refs[i].Kind < out.Refs[j].Kind })
		hist.Commits = append(hist.Commits, out)
		for _, p := range c.ParentHashes {
			if !w.inSet[p] {
				continue
			}
			if children[p]--; children[p] == 0 {
				stack = append(stack, w.loaded[p])
			}
		}
	}
	for i, c := range hist.Commits {
		for _, p := range w.loaded[c.Hash].ParentHashes {
			if j, ok := row[p]; ok {
				c.Parents = append(c.Parents, j)
			} else {
				c.Parents = append(c.Parents, -1)
			}
		}
		if c.Hash == w.mainline {
			hist.Mainline = i
		}
	}
	return hist, nil
}

// Signature is who wrote or committed a commit, and when.
type Signature struct {
	Name, Email string
	When        time.Time
}

// Detail is the header and the message of a commit.
type Detail struct {
	Hash              Hash
	Parents           []Hash
	Author, Committer Signature
	Message           string
}

// Detail loads the header and the message of a commit.
func (r *Repo) Detail(h Hash) (Detail, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, err := r.r.CommitObject(h)
	if err != nil {
		return Detail{}, fmt.Errorf("read commit %s: %w", h, err)
	}
	return Detail{
		Hash:      c.Hash,
		Parents:   c.ParentHashes,
		Author:    Signature{c.Author.Name, c.Author.Email, c.Author.When},
		Committer: Signature{c.Committer.Name, c.Committer.Email, c.Committer.When},
		Message:   c.Message,
	}, nil
}

// packedTags reads from the packed-refs file what the tag objects of the
// packed tags point at. With all set, a starting point has to be a commit,
// which the file does not say, so the object is read then.
func (r *Repo) packedTags() map[Hash]Hash {
	data, _ := os.ReadFile(filepath.Join(filepath.Dir(r.objects), "packed-refs"))
	peeled := map[Hash]Hash{}
	var tag Hash
	for line := range strings.Lines(string(data)) {
		// A line that starts with ^ holds the target of the line before.
		if target, ok := strings.CutPrefix(line, "^"); ok {
			peeled[tag] = plumbing.NewHash(strings.TrimSpace(target))
		} else if hash, _, ok := strings.Cut(line, " "); ok {
			tag = plumbing.NewHash(hash)
		}
	}
	return peeled
}

// peel resolves an annotated tag to the commit it points at. It returns
// the zero hash when h does not lead to a commit.
func (r *Repo) peel(h Hash) Hash {
	for range 8 {
		if _, err := r.r.CommitObject(h); err == nil {
			return h
		}
		tag, err := r.r.TagObject(h)
		if err != nil {
			return plumbing.ZeroHash
		}
		h = tag.Target
	}
	return plumbing.ZeroHash
}

func subject(msg string) string {
	s, _, _ := strings.Cut(strings.TrimLeft(msg, "\n"), "\n")
	return strings.TrimSpace(s)
}

// commitHeap orders commits newest first.
type commitHeap []*object.Commit

func (h commitHeap) Len() int      { return len(h) }
func (h commitHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h commitHeap) Less(i, j int) bool {
	return h[i].Committer.When.After(h[j].Committer.When)
}
func (h *commitHeap) Push(x any) { *h = append(*h, x.(*object.Commit)) }
func (h *commitHeap) Pop() any {
	old := *h
	x := old[len(old)-1]
	*h = old[:len(old)-1]
	return x
}

// File is one entry of a commit's tree.
type File struct {
	Path string
	Blob Hash
	Mode filemode.FileMode
}

// Files lists every file in the tree of the given commit, sorted by path.
func (r *Repo) Files(commit Hash) ([]File, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	tree, err := r.tree(commit)
	if err != nil || tree == nil {
		return nil, err
	}
	var files []File
	w := object.NewTreeWalker(tree, true, nil)
	defer w.Close()
	for {
		name, e, err := w.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if e.Mode != filemode.Dir {
			files = append(files, File{name, e.Hash, e.Mode})
		}
	}
	return files, nil
}

// Change is one file that differs between two commits. Old is zero for an
// added file and New is zero for a deleted one. A rename has OldPath
// different from Path.
type Change struct {
	Path, OldPath string
	Old, New      File
}

// Status returns A, D, R or M.
func (c Change) Status() byte {
	switch {
	case c.Old.Blob.IsZero():
		return 'A'
	case c.New.Blob.IsZero():
		return 'D'
	case c.OldPath != c.Path:
		return 'R'
	}
	return 'M'
}

// Changes lists the files that differ between two commits, sorted by path.
// A zero from hash stands for the empty tree.
func (r *Repo) Changes(from, to Hash) ([]Change, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, err := r.tree(from)
	if err != nil {
		return nil, err
	}
	b, err := r.tree(to)
	if err != nil {
		return nil, err
	}
	diff, err := object.DiffTreeWithOptions(context.Background(), a, b, object.DefaultDiffTreeOptions)
	if err != nil {
		return nil, err
	}
	changes := make([]Change, 0, len(diff))
	for _, d := range diff {
		c := Change{Path: d.To.Name, OldPath: d.From.Name}
		if d.From.Name != "" {
			c.Old = File{d.From.Name, d.From.TreeEntry.Hash, d.From.TreeEntry.Mode}
		}
		if d.To.Name != "" {
			c.New = File{d.To.Name, d.To.TreeEntry.Hash, d.To.TreeEntry.Mode}
		} else {
			c.Path = d.From.Name
		}
		if c.OldPath == "" {
			c.OldPath = c.Path
		}
		changes = append(changes, c)
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].Path < changes[j].Path })
	return changes, nil
}

func (r *Repo) tree(commit Hash) (*object.Tree, error) {
	if commit.IsZero() {
		return nil, nil
	}
	c, err := r.r.CommitObject(commit)
	if err != nil {
		return nil, fmt.Errorf("read commit %s: %w", commit, err)
	}
	return c.Tree()
}

// FileAt finds a file in the tree of a commit. It reports false when the
// commit or the file does not exist.
func (r *Repo) FileAt(commit Hash, path string) (File, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	tree, err := r.tree(commit)
	if err != nil || tree == nil {
		return File{}, false
	}
	e, err := tree.FindEntry(path)
	if err != nil || e.Mode == filemode.Dir {
		return File{}, false
	}
	return File{path, e.Hash, e.Mode}, true
}

// Content is the text of a file, or the reason it cannot be shown.
type Content struct {
	Text   string
	Notice string // set instead of Text for binary, oversized and non-file entries
}

// Content loads a file. A zero blob hash yields empty content.
func (r *Repo) Content(f File) (Content, error) {
	if f.Blob.IsZero() {
		return Content{}, nil
	}
	if f.Mode == filemode.Submodule {
		return Content{Notice: "submodule at " + f.Blob.String()}, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	blob, err := r.r.BlobObject(f.Blob)
	if err != nil {
		return Content{}, fmt.Errorf("read %s: %w", f.Path, err)
	}
	if blob.Size > MaxBlobSize {
		return Content{Notice: fmt.Sprintf("file too large to show (%d bytes)", blob.Size)}, nil
	}
	rd, err := blob.Reader()
	if err != nil {
		return Content{}, err
	}
	defer rd.Close()
	data, err := io.ReadAll(rd)
	if err != nil {
		return Content{}, err
	}
	if bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0 {
		return Content{Notice: fmt.Sprintf("binary file (%d bytes)", len(data))}, nil
	}
	return Content{Text: string(data)}, nil
}

// git returns a command of Git on the repository. It reads the commits
// that stand for uncommitted changes as well.
func (r *Repo) git(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--git-dir", r.gitDir}, args...)...)
	// A partial clone would otherwise download every file that it lacks.
	cmd.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1")
	r.mu.Lock()
	if r.scratch != "" {
		// The commits that stand for uncommitted changes are stored here.
		cmd.Env = append(cmd.Env, "GIT_ALTERNATE_OBJECT_DIRECTORIES="+filepath.Join(r.scratch, "objects"))
	}
	r.mu.Unlock()
	return cmd
}

// finish waits for a command of Git that searches. Finding nothing, which
// Git reports as exit code 1, is not an error.
func finish(ctx context.Context, cmd *exec.Cmd, stderr *bytes.Buffer) error {
	err := cmd.Wait()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.As(err, &exit) && exit.ExitCode() == 1 && stderr.Len() == 0:
		return nil
	}
	return fmt.Errorf("git: %w: %s", err, bytes.TrimSpace(stderr.Bytes()))
}

// Grep finds the lines of the files of a commit that contain word as a
// whole word. The result holds the numbers of those lines, counted from
// 0, by path. After limit lines it stops and reports that there are more.
func (r *Repo) Grep(ctx context.Context, commit Hash, word string, limit int) (lines map[string][]int, more bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	rev := commit.String()
	cmd := r.git(ctx, "grep", "-n", "-I", "-w", "-F", "-z", "--no-color", "-e", word, rev, "--")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	lines = map[string][]int{}
	// A record is "commit:path", the line number and the line, with a zero
	// byte after each of the first two.
	rd := bufio.NewReader(out)
	for n := 0; ; n++ {
		record, err := rd.ReadString('\n')
		if err != nil {
			break
		}
		parts := strings.SplitN(record, "\x00", 3)
		if len(parts) < 3 {
			continue
		}
		if n == limit {
			more = true
			cancel()
			break
		}
		path := strings.TrimPrefix(parts[0], rev+":")
		if line, err := strconv.Atoi(parts[1]); err == nil {
			lines[path] = append(lines[path], line-1)
		}
	}
	if err := finish(ctx, cmd, &stderr); err != nil && !more {
		return nil, false, err
	}
	return lines, more, nil
}

// Pattern is a text to search for. With Fold, the case of letters does
// not matter. With Regexp, the text is a POSIX extended regular
// expression, and otherwise it is found as it is.
type Pattern struct {
	Text         string
	Fold, Regexp bool
}

// output runs a command of Git that searches, with input, and returns
// what it wrote.
func output(ctx context.Context, cmd *exec.Cmd, input string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(input), &stdout, &stderr
	if err := cmd.Start(); err != nil {
		return "", err
	}
	err := finish(ctx, cmd, &stderr)
	return stdout.String(), err
}

// revisions lists commits for the input of git log --stdin.
func revisions(commits []Hash) string {
	var b strings.Builder
	for _, h := range commits {
		b.WriteString(h.String() + "\n")
	}
	return b.String()
}

// GrepFiles returns the paths of the files of a commit that contain a
// pattern.
func (r *Repo) GrepFiles(ctx context.Context, commit Hash, p Pattern) ([]string, error) {
	rev := commit.String()
	args := []string{"grep", "-l", "-I", "-z", "--no-color", "-F"}
	if p.Regexp {
		args[len(args)-1] = "-E"
	}
	if p.Fold {
		args = append(args, "-i")
	}
	out, err := output(ctx, r.git(ctx, append(args, "-e", p.Text, rev, "--")...), "")
	if err != nil {
		return nil, err
	}
	var paths []string
	for name := range strings.SplitSeq(out, "\x00") {
		if name != "" {
			paths = append(paths, strings.TrimPrefix(name, rev+":"))
		}
	}
	return paths, nil
}

// The searches of the changes of commits take the changes of a merge to
// be those to its first parent, which are what its branch brought in.
var logChanges = []string{"log", "--no-walk", "--stdin", "--diff-merges=first-parent"}

// ChangingLines returns those of the commits that added or removed a
// line with a pattern.
func (r *Repo) ChangingLines(ctx context.Context, commits []Hash, p Pattern) ([]Hash, error) {
	args := append(slices.Clone(logChanges), "--format=%H", "--no-patch")
	if p.Fold {
		args = append(args, "-i")
	}
	if !p.Regexp {
		p.Text = regexp.QuoteMeta(p.Text)
	}
	out, err := output(ctx, r.git(ctx, append(args, "-G"+p.Text)...), revisions(commits))
	if err != nil {
		return nil, err
	}
	var found []Hash
	for line := range strings.FieldsSeq(out) {
		found = append(found, ParseHash(line))
	}
	return found, nil
}

// ChangingPaths returns those of the commits that changed a file whose
// path matches. A renamed file counts with both of its paths.
func (r *Repo) ChangingPaths(ctx context.Context, commits []Hash, match func(path string) bool) ([]Hash, error) {
	// A commit is a line with its hash after a colon, which no path
	// starts with here, and then a line for each path.
	args := append([]string{"-c", "core.quotePath=false"}, logChanges...)
	args = append(args, "--format=:%H", "--name-only", "--no-renames")
	out, err := output(ctx, r.git(ctx, args...), revisions(commits))
	if err != nil {
		return nil, err
	}
	var found []Hash
	var commit string
	for line := range strings.Lines(out) {
		line = strings.TrimSuffix(line, "\n")
		if hash, ok := strings.CutPrefix(line, ":"); ok {
			commit = hash
		} else if commit != "" && line != "" && match(line) {
			found = append(found, ParseHash(commit))
			commit = ""
		}
	}
	return found, nil
}

// Checkout returns the directory of the checked out files when they are
// the files of a commit, and "" otherwise. They are those of the newest
// commit that stands for uncommitted changes, as last read, or else
// those of HEAD while nothing is uncommitted.
func (r *Repo) Checkout(commit Hash) string {
	r.mu.Lock()
	worktree, snapshot := r.worktree, r.snapshot
	head, err := r.r.Head()
	r.mu.Unlock()
	switch {
	case worktree == "" || commit.IsZero():
		return ""
	case len(snapshot) > 0:
		if snapshot[0] != commit {
			return ""
		}
		return worktree
	case err != nil || head.Hash() != commit:
		return ""
	}
	// The uncommitted changes may not have been read, so Git is asked.
	if out, err := exec.Command("git", "-C", worktree, "status", "--porcelain").Output(); err != nil || len(out) > 0 {
		return ""
	}
	return worktree
}
