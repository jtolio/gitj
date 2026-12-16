package gitlab

import (
	"context"
	"os"
	"testing"

	"github.com/jtolio/gitj/internal/forge"
)

// TestLive exercises the backend against a real merge request. It writes
// only drafts, which nobody else can see, and deletes them again.
//
// It runs when GITJ_LIVE_MR holds the URL of a merge request with changed
// lines, GITJ_LIVE_REMOTE the URL of the repository's remote, and
// GITLAB_TOKEN a token with the api scope.
func TestLive(t *testing.T) {
	ref, remote := os.Getenv("GITJ_LIVE_MR"), os.Getenv("GITJ_LIVE_REMOTE")
	if ref == "" || remote == "" {
		t.Skip("GITJ_LIVE_MR and GITJ_LIVE_REMOTE are not set")
	}
	f, err := open(forge.Request{Ref: ref, Remotes: []forge.Remote{{Name: "origin", URL: remote}}})
	if err != nil {
		t.Fatal(err)
	}
	c := f.(*client)
	ctx := context.Background()
	mr, err := c.Review(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s %q: base %.10s head %.10s, %d threads, %d drafts", mr.ID, mr.Title, mr.Base, mr.Head, len(mr.Threads), mr.Drafts())
	before := mr.Drafts()

	// pick finds, in GitLab's diff of the whole merge request or of one
	// commit, a file with the lines that the cases below need.
	type picked struct {
		file                          *fileLines
		added, removed, context, pair diffLine // pair is an added line that follows another
	}
	pick := func(commit string) picked {
		// Loading a position fills the cache of GitLab's diff.
		if _, err := c.position(ctx, forge.Target{Commit: commit, NewPath: "\x00"}); err == nil {
			t.Fatal("position of a missing file did not fail")
		}
		var best picked
		for _, fl := range c.lines[commit] {
			p := picked{file: fl}
			for i, l := range fl.lines {
				switch {
				case l.kind == '+' && p.added.kind == 0:
					p.added = l
				case l.kind == '+' && p.pair.kind == 0 && i > 0 && fl.lines[i-1].kind == '+':
					p.pair = l
				case l.kind == '-' && p.removed.kind == 0:
					p.removed = l
				case l.kind == ' ' && p.context.kind == 0:
					p.context = l
				}
			}
			if p.added.kind != 0 && (best.file == nil || p.removed.kind != 0 && p.pair.kind != 0) {
				best = p
			}
		}
		if best.file == nil {
			t.Fatalf("no file with an added line in the diff of %q", commit)
		}
		return best
	}

	type want struct {
		name             string
		target           forge.Target
		commit           string
		oldLine, newLine int
		startNew         int
	}
	var wants []want
	whole := pick("")
	path := func(p picked, t forge.Target) forge.Target {
		t.OldPath, t.NewPath = p.file.oldPath, p.file.newPath
		return t
	}
	wants = append(wants,
		want{"general", forge.Target{}, "", 0, 0, 0},
		want{"added line", path(whole, forge.Target{New: true, Line: whole.added.newPos}), "", 0, whole.added.newPos, 0},
		want{"unchanged line from the new side", path(whole, forge.Target{New: true, Line: whole.context.newPos}), "", whole.context.oldPos, whole.context.newPos, 0},
		want{"unchanged line from the old side", path(whole, forge.Target{Line: whole.context.oldPos}), "", whole.context.oldPos, whole.context.newPos, 0},
		// A line far below every hunk is unchanged and outside the diff text.
	)
	if whole.removed.kind != 0 {
		wants = append(wants, want{"removed line", path(whole, forge.Target{Line: whole.removed.oldPos}), "", whole.removed.oldPos, 0, 0})
	}
	if whole.pair.kind != 0 {
		wants = append(wants, want{"two added lines", path(whole, forge.Target{New: true, Line: whole.pair.newPos, StartLine: whole.pair.newPos - 1}),
			"", 0, whole.pair.newPos, whole.pair.newPos - 1})
	}
	one := pick(mr.Head)
	wants = append(wants, want{"added line of the head commit", path(one, forge.Target{Commit: mr.Head, New: true, Line: one.added.newPos}),
		mr.Head, 0, one.added.newPos, 0})

	for _, w := range wants {
		if err := c.Comment(ctx, w.target, "gitj live test: "+w.name, true); err != nil {
			t.Errorf("%s: %v", w.name, err)
		}
	}

	mr, err = c.Review(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, th := range mr.Threads {
		for _, n := range th.Notes {
			if !n.Draft || len(n.Body) < 16 || n.Body[:16] != "gitj live test: " {
				continue
			}
			name := n.Body[16:]
			found[name] = true
			for _, w := range wants {
				if w.name != name {
					continue
				}
				a := th.Anchor
				switch {
				case w.target.NewPath == "" && a != nil:
					t.Errorf("%s: anchor %+v, want none", name, a)
				case w.target.NewPath == "":
				case a == nil:
					t.Errorf("%s: no anchor", name)
				case a.Commit != w.commit || a.OldLine != w.oldLine || a.NewLine != w.newLine || a.StartNewLine != w.startNew || a.NewPath != w.target.NewPath:
					t.Errorf("%s: anchor %+v, want commit %q old %d new %d start %d", name, *a, w.commit, w.oldLine, w.newLine, w.startNew)
				default:
					t.Logf("%s: commit %.10s old %d new %d start %d", name, a.Commit, a.OldLine, a.NewLine, a.StartNewLine)
				}
			}
			if err := c.Edit(ctx, th, n, n.Body+" (edited)"); err != nil {
				t.Errorf("edit %s: %v", name, err)
			}
		}
	}
	for _, w := range wants {
		if !found[w.name] {
			t.Errorf("%s: draft not found after reload", w.name)
		}
	}

	// An edit must keep the position. Then every test draft is deleted.
	mr, err = c.Review(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, th := range mr.Threads {
		for _, n := range th.Notes {
			if !n.Draft || len(n.Body) < 16 || n.Body[:16] != "gitj live test: " {
				continue
			}
			if th.ID == "" && (th.Anchor == nil) != (n.Body == "gitj live test: general (edited)") {
				t.Errorf("after edit, %q has anchor %v", n.Body, th.Anchor)
			}
			if err := c.Delete(ctx, th, n); err != nil {
				t.Errorf("delete %q: %v", n.Body, err)
			}
		}
	}
	mr, err = c.Review(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if mr.Drafts() != before {
		t.Errorf("%d drafts remain, want %d", mr.Drafts(), before)
	}

	// With GITJ_LIVE_PUBLISH set, the cases with the strictest positions
	// are also published, which others can see, then resolved and deleted.
	if os.Getenv("GITJ_LIVE_PUBLISH") == "" {
		return
	}
	for _, w := range wants {
		if w.startNew > 0 || w.commit != "" || w.oldLine > 0 && w.newLine == 0 {
			if err := c.Comment(ctx, w.target, "gitj live test: "+w.name, false); err != nil {
				t.Errorf("publish %s: %v", w.name, err)
			}
		}
	}
	if mr, err = c.Review(ctx); err != nil {
		t.Fatal(err)
	}
	for _, th := range mr.Threads {
		n := th.Notes[0]
		if n.Draft || !n.Mine || len(n.Body) < 16 || n.Body[:16] != "gitj live test: " {
			continue
		}
		a := th.Anchor
		t.Logf("published %s: commit %.10s old %d new %d start %d, resolvable %v", n.Body[16:], a.Commit, a.OldLine, a.NewLine, a.StartNewLine, th.Resolvable)
		for _, w := range wants {
			if w.name == n.Body[16:] && (a.Commit != w.commit || a.OldLine != w.oldLine || a.NewLine != w.newLine || a.StartNewLine != w.startNew) {
				t.Errorf("published %s: anchor %+v", w.name, *a)
			}
		}
		if err := c.Reply(ctx, th, "gitj live test: reply", false); err != nil {
			t.Errorf("reply: %v", err)
		}
		if err := c.Resolve(ctx, th, true); err != nil {
			t.Errorf("resolve: %v", err)
		}
		if err := c.Resolve(ctx, th, false); err != nil {
			t.Errorf("reopen: %v", err)
		}
	}
	if mr, err = c.Review(ctx); err != nil {
		t.Fatal(err)
	}
	for _, th := range mr.Threads {
		for _, n := range th.Notes {
			if n.Mine && !n.Draft && len(n.Body) >= 16 && n.Body[:16] == "gitj live test: " {
				if err := c.Delete(ctx, th, n); err != nil {
					t.Errorf("delete published %q: %v", n.Body, err)
				}
			}
		}
	}
}
