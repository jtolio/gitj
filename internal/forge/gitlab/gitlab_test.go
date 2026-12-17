package gitlab

import (
	"testing"

	"github.com/jtolio/gitj/internal/forge"
)

func TestSplitRemote(t *testing.T) {
	tests := []struct{ remote, host, path string }{
		{"git@gitlab.example.com:group/sub/project.git", "gitlab.example.com", "group/sub/project"},
		{"ssh://git@gitlab.example.com:2222/group/project.git", "gitlab.example.com", "group/project"},
		{"https://gitlab.example.com/group/project", "gitlab.example.com", "group/project"},
		{"/srv/git/project.git", "", ""}, // a local path has no host
	}
	for _, tt := range tests {
		if host, path := splitRemote(tt.remote); host != tt.host || path != tt.path {
			t.Errorf("splitRemote(%q) = %q, %q, want %q, %q", tt.remote, host, path, tt.host, tt.path)
		}
	}
}

func TestOpen(t *testing.T) {
	t.Setenv("GITLAB_TOKEN", "secret")
	remotes := []forge.Remote{
		{Name: "fork", URL: "git@gitlab.example.com:me/project.git"},
		{Name: "origin", URL: "git@gitlab.example.com:group/project.git"},
	}
	tests := []struct{ ref, api, project, iid, remote string }{
		{"123", "https://gitlab.example.com/api/v4", "group/project", "123", "origin"},
		{"!7", "https://gitlab.example.com/api/v4", "group/project", "7", "origin"},
		{"https://gitlab.example.com/me/project/-/merge_requests/9/diffs", "https://gitlab.example.com/api/v4", "me/project", "9", "fork"},
	}
	for _, tt := range tests {
		f, err := open(forge.Request{Ref: tt.ref, Remotes: remotes})
		if err != nil {
			t.Errorf("open(%q): %v", tt.ref, err)
			continue
		}
		if c := f.(*client); c.api != tt.api || c.project != tt.project || c.iid != tt.iid || c.remote != tt.remote || c.token != "secret" {
			t.Errorf("open(%q) = %+v", tt.ref, c)
		}
	}
	// A URL of a project that no remote has is refused, except for a
	// repository that was created to hold the merge request.
	other := "http://localhost:8080/other/thing/merge_requests/4"
	if _, err := open(forge.Request{Ref: other, Remotes: remotes}); err == nil {
		t.Errorf("open(%q) in a repository of another project did not fail", other)
	}
	f, err := open(forge.Request{Ref: other, Clone: true})
	if err != nil {
		t.Fatal(err)
	}
	if c := f.(*client); c.api != "http://localhost:8080/api/v4" || c.project != "other/thing" || c.iid != "4" || c.remote != "" {
		t.Errorf("open(%q) for a new repository = %+v", other, c)
	}
	if _, err := open(forge.Request{Ref: "https://example.com/some/page", Remotes: remotes}); err != forge.ErrNotMine {
		t.Errorf("open of a foreign URL = %v, want ErrNotMine", err)
	}
	t.Setenv("GITLAB_TOKEN", "")
	conf := forge.Config{`gitlab "gitlab.example.com"`: {"token": "from-file", "url": "http://127.0.0.1:1/"}}
	f, err = open(forge.Request{Ref: "5", Remotes: remotes, Config: conf})
	if err != nil {
		t.Fatal(err)
	}
	if c := f.(*client); c.token != "from-file" || c.api != "http://127.0.0.1:1/api/v4" {
		t.Errorf("open with config = %+v", c)
	}
	if _, err := open(forge.Request{Ref: "5", Remotes: remotes}); err == nil {
		t.Error("open without a token did not fail")
	}
}

// The diff has two hunks. Old line 3 is replaced by two lines, and old
// line 12 is deleted:
//
//	old  new
//	 2    2    context
//	 3         removed
//	      3    added
//	      4    added
//	 4    5    context
//	...
//	11   12    context
//	12         removed
//	13   13    context
const twoHunks = "@@ -2,3 +2,4 @@\n ctx\n-old three\n+new three\n+new four\n ctx\n@@ -11,3 +12,2 @@ func\n ctx\n-old twelve\n ctx\n"

func TestLocate(t *testing.T) {
	f := parseDiff(apiDiff{OldPath: "a.go", NewPath: "a.go", Diff: twoHunks})
	tests := []struct {
		new      bool
		line     int
		kind     byte
		old, pos int
	}{
		{true, 1, ' ', 1, 1}, // before the first hunk
		{true, 2, ' ', 2, 2}, // context in a hunk
		{true, 3, '+', 4, 3}, // added: the old number is that of the next old line
		{true, 4, '+', 4, 4},
		{true, 5, ' ', 4, 5},
		{true, 8, ' ', 7, 8},    // between the hunks, shifted by one
		{true, 13, ' ', 13, 13}, // after the deletion the shift is gone
		{true, 40, ' ', 40, 40},
		{false, 3, '-', 3, 3},
		{false, 4, ' ', 4, 5},
		{false, 7, ' ', 7, 8},
		{false, 12, '-', 12, 13},
		{false, 13, ' ', 13, 13},
		{false, 40, ' ', 40, 40},
	}
	for _, tt := range tests {
		l, err := f.locate(tt.new, tt.line)
		if err != nil || l.kind != tt.kind || l.oldPos != tt.old || l.newPos != tt.pos {
			t.Errorf("locate(new=%v, %d) = %c old %d new %d, %v, want %c old %d new %d",
				tt.new, tt.line, l.kind, l.oldPos, l.newPos, err, tt.kind, tt.old, tt.pos)
		}
	}
	added, _ := f.locate(true, 3)
	if added.old() != nil || *added.new() != 3 {
		t.Errorf("added line sends old %v new %v, want only new 3", added.old(), added.new())
	}
	e := f.rangeEnd(added)
	// The line code is the SHA-1 of the path, then both positions.
	if want := "8e8d2d9d6a9c6e1a0e9dd7b3a1f0a3e6a1e9d8f1"; len(e.LineCode) != len(want)+4 || e.LineCode[40:] != "_4_3" || e.Type != "new" {
		t.Errorf("range end = %+v", e)
	}
}
