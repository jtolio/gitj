// Package forge defines what gitj needs from a hosted Git service, such as
// GitLab, GitHub or Gerrit, to review one of its merge requests: the
// request itself, its comment threads, and the actions a reviewer takes.
//
// Each service is a backend that registers itself with Register. A build
// may include any number of backends, or none.
package forge

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
)

// ErrNotMine is returned by an Opener for a reference that belongs to
// another backend.
var ErrNotMine = errors.New("reference is not for this forge")

// Remote is a remote of the local repository.
type Remote struct {
	Name, URL string
}

// SplitRemote returns the host and the project path of a remote URL, in
// either the URL form or the form user@host:path.
func SplitRemote(remote string) (host, path string) {
	if u, err := url.Parse(remote); err == nil && u.Host != "" {
		host, path = u.Hostname(), u.Path
	} else if at := strings.IndexByte(remote, '@'); at >= 0 {
		host, path, _ = strings.Cut(remote[at+1:], ":")
	}
	return host, strings.TrimSuffix(strings.Trim(path, "/"), ".git")
}

// Request names a review to open.
type Request struct {
	// Ref is the reference as the user gave it: a number, a number with
	// the notation of the service such as !123 or #123, or a URL.
	Ref     string
	Remotes []Remote
	Config  Config
	// Clone is set when the repository was created to hold this review.
	// It has no remotes, so the backend says where to fetch from.
	Clone bool
}

// Opener connects to the review that a request names.
type Opener func(Request) (Forge, error)

var openers = map[string]Opener{}

// Register adds a backend. Backends call it from an init function.
func Register(name string, open Opener) {
	openers[name] = open
}

// Backends returns the names of the registered backends.
func Backends() []string {
	var names []string
	for name := range openers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Open asks each backend for the review that a request names.
func Open(req Request) (Forge, error) {
	if len(openers) == 0 {
		return nil, errors.New("this build of gitj has no forge backends")
	}
	for _, name := range Backends() {
		f, err := openers[name](req)
		if errors.Is(err, ErrNotMine) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		return f, nil
	}
	return nil, fmt.Errorf("no forge backend understands %q", req.Ref)
}

type User struct {
	Name, Username string
}

// Review is a merge request, pull request or change.
type Review struct {
	// Kind is what the service calls a review, such as "merge request".
	Kind               string
	ID                 string // as the service writes it, such as !123
	Title, Description string
	State              string
	URL                string
	Author             User
	Source, Target     string // branch names

	// Base and Head are the commits that the diff of the review runs
	// between: the merge base with the target branch, and the tip of the
	// source branch.
	Base, Head string
	// Remote and FetchRef name where the head commit can be fetched from.
	// Remote is a remote of the repository, or a URL for a repository
	// that was created to hold the review.
	Remote, FetchRef string

	// Versions lists the states that the review went through, one per
	// push, from oldest to newest. The last one is the current state,
	// with the same Base and Head as the review.
	Versions []Version

	Me        User
	Approvers []User
	Approved  bool // by Me

	Threads []*Thread

	// Limits says which ways to comment the service lacks, so that they
	// are not offered.
	Limits Limits
}

// Limits are the ways to comment that a service does not have.
type Limits struct {
	// WholeOnly says that a thread starts on the diff of the whole
	// review only, not on the diff of one of its commits.
	WholeOnly bool
	// NoGeneralDrafts says that a comment on no line cannot be a draft.
	NoGeneralDrafts bool
	// DraftsTogether says that a user with drafts cannot publish a
	// comment on a line or a reply on its own. It can only be one more
	// draft. The service also cannot approve apart from the drafts, only
	// as it publishes them.
	DraftsTogether bool
}

// Version is the state of a review after one push.
type Version struct {
	Base, Head string
	Created    time.Time
}

// Drafts counts the unpublished notes of the current user.
func (r *Review) Drafts() int {
	n := 0
	for _, t := range r.Threads {
		for _, note := range t.Notes {
			if note.Draft {
				n++
			}
		}
	}
	return n
}

// Thread is a comment and the replies to it.
type Thread struct {
	// ID is empty for a thread that takes no reply, such as one that so
	// far consists of one draft.
	ID string
	// Anchor is where the thread is attached, or nil for a general
	// comment on the review.
	Anchor               *Anchor
	Resolvable, Resolved bool
	Notes                []*Note
}

// Anchor attaches a thread to lines of a diff.
type Anchor struct {
	// Commit is set when the thread belongs to the diff of one commit of
	// the review. Otherwise it belongs to the diff of the whole review.
	Commit string
	// Base and Head are the commits of the diff that the thread was
	// written on. The new side of that diff is the tree of Head and the
	// old side the tree of Base.
	Base, Head       string
	OldPath, NewPath string
	// OldLine and NewLine are the line of the thread on each side,
	// counted from 1, or 0 for a side on which the line does not exist.
	// For a thread on several lines they are its last line.
	OldLine, NewLine int
	// StartOldLine and StartNewLine are the first line of a thread on
	// several lines, and 0 otherwise.
	StartOldLine, StartNewLine int
}

type Note struct {
	ID      string
	Author  User
	Body    string
	Created time.Time
	Draft   bool // written by the current user and not yet published
	Mine    bool
	System  bool // written by the service, such as "added 2 commits"
}

// Target is where a new thread goes.
type Target struct {
	// Commit selects the diff of one commit of the review. It is empty
	// for the diff of the whole review.
	Commit string
	// OldPath and NewPath name the file. Both are empty for a general
	// comment.
	OldPath, NewPath string
	// New selects the new side of the diff. Line and StartLine count
	// from 1 on that side. StartLine is the first line of a comment on
	// several lines, and 0 otherwise.
	New             bool
	Line, StartLine int
}

// Forge is a connection to one review.
type Forge interface {
	// Review loads the review and its threads.
	Review(ctx context.Context) (*Review, error)
	// Comment starts a thread. A draft stays invisible to others until
	// Submit.
	Comment(ctx context.Context, t Target, body string, draft bool) error
	Reply(ctx context.Context, thread *Thread, body string, draft bool) error
	Edit(ctx context.Context, thread *Thread, note *Note, body string) error
	Delete(ctx context.Context, thread *Thread, note *Note) error
	Resolve(ctx context.Context, thread *Thread, resolved bool) error
	// Submit publishes every draft of the current user, and with approve
	// also approves the review.
	Submit(ctx context.Context, approve bool) error
	Approve(ctx context.Context, approve bool) error
}
