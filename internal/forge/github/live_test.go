package github

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/jtolio/gitj/internal/forge"
)

const liveMark = "gitj live test: "

// TestLive exercises the backend against a real pull request. It writes
// only drafts, which nobody else can see, and deletes them again.
//
// It runs when GITJ_LIVE_PR holds the URL of a pull request that adds two
// lines in a row and removes one, GITJ_LIVE_REMOTE the URL of the
// repository's remote, and GITHUB_TOKEN a token that can write to the
// pull requests of the repository. The user of the token must have no
// drafts on the pull request.
func TestLive(t *testing.T) {
	ref, remote := os.Getenv("GITJ_LIVE_PR"), os.Getenv("GITJ_LIVE_REMOTE")
	if ref == "" || remote == "" {
		t.Skip("GITJ_LIVE_PR and GITJ_LIVE_REMOTE are not set")
	}
	f, err := open(forge.Request{Ref: ref, Remotes: []forge.Remote{{Name: "origin", URL: remote}}})
	if err != nil {
		t.Fatal(err)
	}
	c := f.(*client)
	ctx := context.Background()
	reload := func() *forge.Review {
		pr, err := c.Review(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return pr
	}
	pr := reload()
	t.Logf("%s %q: base %.10s head %.10s, %d versions, %d threads, %d drafts", pr.ID, pr.Title, pr.Base, pr.Head, len(pr.Versions), len(pr.Threads), pr.Drafts())
	if pr.Drafts() != 0 {
		t.Fatalf("the pull request has %d drafts of the user already", pr.Drafts())
	}

	// The lines for the cases below come from GitHub's diff of the pull
	// request: an added line that follows another, a removed line, and an
	// unchanged line inside a hunk.
	var files []struct{ Filename, Patch string }
	if err := c.do(ctx, "GET", fmt.Sprintf("%s/repos/%s/%s/pulls/%d/files?per_page=100", c.rest, c.owner, c.repo, c.number), nil, &files); err != nil {
		t.Fatal(err)
	}
	path, added, removed, context := "", 0, 0, 0
	hunk := regexp.MustCompile(`^@@ -(\d+)(?:,\d+)? \+(\d+)`)
	for _, file := range files {
		added, removed, context = 0, 0, 0
		old, new, before := 0, 0, byte(0)
		for _, line := range strings.Split(file.Patch, "\n") {
			if m := hunk.FindStringSubmatch(line); m != nil {
				old, _ = strconv.Atoi(m[1])
				new, _ = strconv.Atoi(m[2])
				continue
			}
			if line == "" {
				continue
			}
			switch line[0] {
			case '+':
				if before == '+' && added == 0 {
					added = new
				}
				new++
			case '-':
				removed = old
				old++
			case ' ':
				context = new
				old, new = old+1, new+1
			}
			before = line[0]
		}
		if added > 0 && removed > 0 && context > 0 {
			path = file.Filename
			break
		}
	}
	if path == "" {
		t.Fatal("no file of the pull request adds two lines in a row and removes one")
	}

	type want struct {
		name             string
		target           forge.Target
		oldLine, newLine int
		startNew         int
	}
	on := func(t forge.Target) forge.Target {
		t.OldPath, t.NewPath = path, path
		return t
	}
	wants := []want{
		{"added line", on(forge.Target{New: true, Line: added}), 0, added, 0},
		{"removed line", on(forge.Target{Line: removed}), removed, 0, 0},
		{"unchanged line", on(forge.Target{New: true, Line: context}), 0, context, 0},
		{"two added lines", on(forge.Target{New: true, Line: added, StartLine: added - 1}), 0, added, added - 1},
	}
	for _, w := range wants {
		if err := c.Comment(ctx, w.target, liveMark+w.name, true); err != nil {
			t.Errorf("%s: %v", w.name, err)
		}
	}
	// GitHub takes no draft on no line, no comment on a line far from
	// every change, and none on the diff of one commit. A refused comment
	// leaves the drafts as they are.
	if err := c.Comment(ctx, forge.Target{}, liveMark+"general", true); err == nil {
		t.Error("a draft on no line did not fail")
	}
	if err := c.Comment(ctx, on(forge.Target{New: true, Line: context + 1000}), liveMark+"far away", true); err == nil {
		t.Error("a comment on a line outside the diff did not fail")
	} else {
		t.Logf("outside the diff: %v", err)
	}
	if err := c.Comment(ctx, on(forge.Target{Commit: pr.Head, New: true, Line: added}), liveMark+"one commit", true); err == nil {
		t.Error("a comment on the diff of one commit did not fail")
	}
	// A comment that is not a draft is refused while there are drafts.
	pr = reload()
	if err := c.Comment(ctx, on(forge.Target{New: true, Line: added}), liveMark+"now", false); err == nil {
		t.Error("a comment that is not a draft did not fail while there are drafts")
	}
	if err := c.Approve(ctx, true); err == nil {
		t.Error("an approval did not fail while there are drafts")
	}

	// mine calls do for every note of the test that the user wrote.
	mine := func(pr *forge.Review, draft bool, do func(th *forge.Thread, n *forge.Note, name string)) {
		for _, th := range pr.Threads {
			for _, n := range th.Notes {
				if name, ok := strings.CutPrefix(n.Body, liveMark); ok && n.Mine && n.Draft == draft {
					do(th, n, name)
				}
			}
		}
	}
	found := map[string]bool{}
	mine(pr, true, func(th *forge.Thread, n *forge.Note, name string) {
		found[name] = true
		for _, w := range wants {
			if w.name != name {
				continue
			}
			a := th.Anchor
			switch {
			case a == nil:
				t.Errorf("%s: no anchor", name)
			case a.Commit != "" || a.Base != pr.Base || a.Head != pr.Head || a.NewPath != path ||
				a.OldLine != w.oldLine || a.NewLine != w.newLine || a.StartNewLine != w.startNew:
				t.Errorf("%s: anchor %+v, want old %d new %d start %d", name, *a, w.oldLine, w.newLine, w.startNew)
			default:
				t.Logf("%s: old %d new %d start %d, thread %q", name, a.OldLine, a.NewLine, a.StartNewLine, th.ID)
			}
		}
		if err := c.Edit(ctx, th, n, n.Body+" (edited)"); err != nil {
			t.Errorf("edit %s: %v", name, err)
		}
	})
	for _, w := range wants {
		if !found[w.name] {
			t.Errorf("%s: draft not found after reload", w.name)
		}
	}

	// A draft can be replied to within the review. Then every draft is
	// deleted, and GitHub deletes the review with its last one.
	pr = reload()
	mine(pr, true, func(th *forge.Thread, n *forge.Note, name string) {
		if !strings.HasSuffix(name, " (edited)") {
			t.Errorf("%q was not edited", n.Body)
		}
		if name == "added line (edited)" {
			if err := c.Reply(ctx, th, liveMark+"reply to a draft", true); err != nil {
				t.Errorf("reply to a draft: %v", err)
			}
		}
	})
	pr = reload()
	if n := pr.Drafts(); n != len(wants)+1 {
		t.Errorf("%d drafts, want %d", n, len(wants)+1)
	}
	mine(pr, true, func(th *forge.Thread, n *forge.Note, name string) {
		if err := c.Delete(ctx, th, n); err != nil {
			t.Errorf("delete %q: %v", n.Body, err)
		}
	})
	pr = reload()
	if pr.Drafts() != 0 || c.pending != "" {
		t.Errorf("%d drafts remain in review %q", pr.Drafts(), c.pending)
	}

	// With GITJ_LIVE_PUBLISH set, comments are also published, which
	// others can see, then replied to, resolved and deleted.
	if os.Getenv("GITJ_LIVE_PUBLISH") == "" {
		return
	}
	if err := c.Comment(ctx, wants[3].target, liveMark+"published lines", false); err != nil {
		t.Errorf("publish: %v", err)
	}
	if err := c.Comment(ctx, forge.Target{}, liveMark+"published general", false); err != nil {
		t.Errorf("publish a general comment: %v", err)
	}
	// A draft, published by Submit.
	if err := c.Comment(ctx, wants[1].target, liveMark+"submitted line", true); err != nil {
		t.Errorf("draft: %v", err)
	}
	pr = reload()
	if err := c.Submit(ctx, false); err != nil {
		t.Errorf("submit: %v", err)
	}
	pr = reload()
	if pr.Drafts() != 0 {
		t.Errorf("%d drafts after submit", pr.Drafts())
	}
	published := 0
	mine(pr, false, func(th *forge.Thread, n *forge.Note, name string) {
		published++
		if th.Anchor == nil {
			if th.ID != "" {
				t.Errorf("%s: a comment on no line has the thread %q", name, th.ID)
			}
			if err := c.Edit(ctx, th, n, n.Body+" (edited)"); err != nil {
				t.Errorf("edit %s: %v", name, err)
			}
			return
		}
		t.Logf("published %s: old %d new %d start %d, resolvable %v", name, th.Anchor.OldLine, th.Anchor.NewLine, th.Anchor.StartNewLine, th.Resolvable)
		if err := c.Reply(ctx, th, liveMark+"reply", false); err != nil {
			t.Errorf("reply: %v", err)
		}
		for _, resolved := range []bool{true, false} {
			if err := c.Resolve(ctx, th, resolved); err != nil {
				t.Errorf("resolve %v: %v", resolved, err)
			}
			if pr = reload(); !resolvedIs(pr, th.ID, resolved) {
				t.Errorf("thread of %s: resolved is not %v", name, resolved)
			}
		}
	})
	if published != 3 {
		t.Errorf("%d published comments, want 3", published)
	}
	// Each thread has the reply now, and the general comment its edit.
	pr = reload()
	published = 0
	mine(pr, false, func(th *forge.Thread, n *forge.Note, name string) {
		published++
		if th.Anchor == nil && !strings.HasSuffix(name, " (edited)") {
			t.Errorf("%q was not edited", n.Body)
		}
		if err := c.Delete(ctx, th, n); err != nil {
			t.Errorf("delete published %q: %v", n.Body, err)
		}
	})
	if published != 5 {
		t.Errorf("%d published comments and replies, want 5", published)
	}
	if pr = reload(); len(pr.Threads) != 0 {
		t.Errorf("%d threads remain", len(pr.Threads))
	}
}

func resolvedIs(pr *forge.Review, thread string, resolved bool) bool {
	for _, th := range pr.Threads {
		if th.ID == thread {
			return th.Resolved == resolved
		}
	}
	return false
}
