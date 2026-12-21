package main

import (
	"reflect"
	"testing"

	"github.com/jtolio/gitj/internal/diff"
	"github.com/jtolio/gitj/internal/forge"
)

func TestWrap(t *testing.T) {
	tests := []struct {
		text string
		cols int
		want []string
	}{
		{"short", 10, []string{"short"}},
		{"one two three four", 9, []string{"one two", "three", "four"}},
		{"first\n\nsecond\n", 20, []string{"first", "", "second"}},
		{"abcdefghijklmnop", 6, []string{"abcdef", "ghijkl", "mnop"}}, // no space to break at
		{"a\tb", 20, []string{"a    b"}},
	}
	for _, tt := range tests {
		if got := wrap(tt.text, tt.cols); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("wrap(%q, %d) = %q, want %q", tt.text, tt.cols, got, tt.want)
		}
	}
}

// A thread is native to the diff it was written on: the current version
// of the merge request, an earlier version, or one commit.
func TestNative(t *testing.T) {
	onLine := func(commit, head string) *forge.Thread {
		return &forge.Thread{Anchor: &forge.Anchor{Commit: commit, Head: head, NewPath: "a.go", NewLine: 3}}
	}
	current, earlier, onCommit := onLine("", "head"), onLine("", "old-head"), onLine("c1", "c1")
	mr := &forge.Review{Kind: "merge request", Head: "head", Versions: []forge.Version{{Head: "old-head"}, {Head: "head"}}}
	tests := []struct {
		rev  review
		want []*forge.Thread
	}{
		{review{scope: scopeReview}, []*forge.Thread{current}},
		{review{scope: scopeVersion, version: 0}, []*forge.Thread{earlier}},
		{review{scope: scopeCommit, commit: "c1"}, []*forge.Thread{onCommit}},
		{review{scope: scopeCommit, commit: "c2"}, nil},
		{review{scope: scopeNone}, nil},
	}
	for _, tt := range tests {
		var got []*forge.Thread
		for _, th := range []*forge.Thread{current, earlier, onCommit} {
			if tt.rev.native(mr, th) {
				got = append(got, th)
			}
		}
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("native threads of scope %d = %v, want %v", tt.rev.scope, got, tt.want)
		}
	}
	for th, want := range map[*forge.Thread]string{current: "the whole merge request", earlier: "version 1", onCommit: "commit c1"} {
		if got, _, _ := origin(mr, th); got != want {
			t.Errorf("origin = %q, want %q", got, want)
		}
	}
}

// A line of an earlier state of a file is followed to the current state.
func TestFollow(t *testing.T) {
	earlier := &diff.File{
		Old: []string{"keep", "edit me a little", "drop this line entirely", "keep too", "tail"},
		New: []string{"new first", "keep", "edit me a little bit", "keep too", "tail"},
	}
	diff.Files([]*diff.File{earlier})
	tests := []struct {
		line  int
		want  int
		exact bool
	}{
		{0, 1, true},  // unchanged, shifted down by the added line
		{1, 2, false}, // edited
		{2, 3, false}, // deleted: the next remaining line stands in
		{4, 4, true},
	}
	for _, tt := range tests {
		p, ok := follow(earlier.Rows, tt.line)
		if !ok || p.side != sideNew || p.line != tt.want || p.exact != tt.exact {
			t.Errorf("follow(%d) = %+v, %v, want line %d exact %v", tt.line, p, ok, tt.want, tt.exact)
		}
	}
	if _, ok := follow(earlier.Rows, 99); ok {
		t.Error("follow of a line that does not exist succeeded")
	}
}

func TestTally(t *testing.T) {
	note := func(draft bool) *forge.Note { return &forge.Note{Draft: draft} }
	threads := []*forge.Thread{
		{Resolvable: true, Notes: []*forge.Note{note(false), note(false)}},    // open
		{Resolvable: true, Notes: []*forge.Note{note(false), note(true)}},     // open, with a draft reply
		{Resolvable: true, Resolved: true, Notes: []*forge.Note{note(false)}}, // resolved
		{Notes: []*forge.Note{note(false)}},                                   // a general note
		{Notes: []*forge.Note{note(true)}},                                    // a new thread that is a draft
		{Notes: []*forge.Note{{System: true}}},                                // written by the forge
	}
	var got tally
	for _, th := range threads {
		got.add(th)
	}
	if want := (tally{open: 2, drafts: 2, resolved: 1, other: 1}); got != want {
		t.Errorf("tally = %+v, want %+v", got, want)
	}
}
