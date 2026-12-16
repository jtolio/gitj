package main

import (
	"reflect"
	"testing"

	"gitj/internal/forge"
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

// Threads belong to the whole merge request, to one of its commits, or,
// when written on an earlier version, to no diff that can be shown.
func TestReviewThreads(t *testing.T) {
	onLine := func(commit, head string) *forge.Thread {
		return &forge.Thread{ID: commit + "/" + head, Anchor: &forge.Anchor{Commit: commit, Head: head, NewPath: "a.go", NewLine: 3}}
	}
	current, outdated, onCommit, general := onLine("", "head"), onLine("", "old-head"), onLine("c1", "c1"), &forge.Thread{ID: "general"}
	mr := &forge.Review{Head: "head", Threads: []*forge.Thread{current, outdated, onCommit, general}}
	tests := []struct {
		rev  review
		want []*forge.Thread
	}{
		{review{scope: scopeReview}, []*forge.Thread{current}},
		{review{scope: scopeCommit, commit: "c1"}, []*forge.Thread{onCommit}},
		{review{scope: scopeCommit, commit: "c2"}, nil},
		{review{scope: scopeNone}, nil},
	}
	for _, tt := range tests {
		if got := tt.rev.threads(mr); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("threads of scope %d commit %q = %v, want %v", tt.rev.scope, tt.rev.commit, got, tt.want)
		}
	}
	if got := (&review{scope: scopeReview}).threads(nil); got != nil {
		t.Errorf("threads without a merge request = %v", got)
	}
}
