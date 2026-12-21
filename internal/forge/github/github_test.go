package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/jtolio/gitj/internal/forge"
)

func TestOpen(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "secret")
	remotes := []forge.Remote{
		{Name: "fork", URL: "git@github.com:me/project.git"},
		{Name: "origin", URL: "https://github.com/owner/project"},
	}
	tests := []struct {
		ref               string
		rest, owner, repo string
		number            int
		remote            string
	}{
		{"123", "https://api.github.com", "owner", "project", 123, "origin"},
		{"#7", "https://api.github.com", "owner", "project", 7, "origin"},
		{"https://github.com/me/project/pull/9/files", "https://api.github.com", "me", "project", 9, "fork"},
	}
	for _, tt := range tests {
		f, err := open(forge.Request{Ref: tt.ref, Remotes: remotes})
		if err != nil {
			t.Errorf("open(%q): %v", tt.ref, err)
			continue
		}
		c := f.(*client)
		if c.rest != tt.rest || c.graphql != tt.rest+"/graphql" || c.owner != tt.owner || c.repo != tt.repo ||
			c.number != tt.number || c.remote != tt.remote || c.token != "secret" {
			t.Errorf("open(%q) = %+v", tt.ref, c)
		}
	}
	// A URL of a project that no remote has is refused, except for a
	// repository that was created to hold the pull request. A server
	// other than github.com has its API below /api.
	other := "http://localhost:8080/other/thing/pull/4"
	if _, err := open(forge.Request{Ref: other, Remotes: remotes}); err == nil {
		t.Errorf("open(%q) in a repository of another project did not fail", other)
	}
	f, err := open(forge.Request{Ref: other, Clone: true})
	if err != nil {
		t.Fatal(err)
	}
	if c := f.(*client); c.rest != "http://localhost:8080/api/v3" || c.graphql != "http://localhost:8080/api/graphql" || c.owner != "other" || c.repo != "thing" || c.remote != "" {
		t.Errorf("open(%q) for a new repository = %+v", other, c)
	}
	for _, ref := range []string{"https://example.com/some/page", "!5", "https://gitlab.example.com/group/project/-/merge_requests/9"} {
		if _, err := open(forge.Request{Ref: ref, Remotes: remotes}); err != forge.ErrNotMine {
			t.Errorf("open(%q) = %v, want ErrNotMine", ref, err)
		}
	}
	// A number is a pull request on github.com, on a host with a github
	// section in the config, or after a #.
	elsewhere := []forge.Remote{{Name: "origin", URL: "git@git.example.com:group/project.git"}}
	if _, err := open(forge.Request{Ref: "5", Remotes: elsewhere}); err != forge.ErrNotMine {
		t.Errorf("open of a number on another host = %v, want ErrNotMine", err)
	}
	if _, err := open(forge.Request{Ref: "#5", Remotes: elsewhere}); err != nil {
		t.Errorf("open of #5 on another host: %v", err)
	}
	t.Setenv("GITHUB_TOKEN", "")
	conf := forge.Config{`github "git.example.com"`: {"token": "from-file"}}
	f, err = open(forge.Request{Ref: "5", Remotes: elsewhere, Config: conf})
	if err != nil {
		t.Fatal(err)
	}
	if c := f.(*client); c.token != "from-file" || c.rest != "https://git.example.com/api/v3" {
		t.Errorf("open with config = %+v", c)
	}
	conf[`github "git.example.com"`]["url"] = "http://127.0.0.1:1/"
	if f, err = open(forge.Request{Ref: "5", Remotes: elsewhere, Config: conf}); err != nil {
		t.Fatal(err)
	}
	if c := f.(*client); c.rest != "http://127.0.0.1:1" || c.graphql != "http://127.0.0.1:1/graphql" {
		t.Errorf("open with a url in the config = %+v", c)
	}
	if _, err := open(forge.Request{Ref: "5", Remotes: remotes}); err == nil {
		t.Error("open without a token did not fail")
	}
}

// fake is a GitHub with one pull request. It answers a query with the
// first of its responses whose key the query contains, and for a
// connection with the page that the cursor names. It records the
// mutations as their name and input.
type fake struct {
	t         *testing.T
	responses []response
	mutations []string
	queries   []string
}

type response struct {
	key   string
	pages []string // the data of the response, one per page
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer secret" {
		f.t.Errorf("%s %s: Authorization %q", r.Method, r.URL, r.Header.Get("Authorization"))
	}
	if _, head, ok := strings.Cut(r.URL.Path, "/repos/owner/project/compare/main-tip..."); ok {
		fmt.Fprintf(w, `{"merge_base_commit":{"sha":"base-of-%s"}}`, head)
		return
	}
	var req struct {
		Query     string
		Variables struct {
			After string
			Input map[string]any
		}
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || r.URL.Path != "/graphql" {
		f.t.Errorf("%s %s: %v", r.Method, r.URL, err)
	}
	f.queries = append(f.queries, req.Query)
	if strings.HasPrefix(req.Query, "mutation") {
		name := req.Query[strings.Index(req.Query, "{")+1 : strings.Index(req.Query, "(input:")]
		input, _ := json.Marshal(req.Variables.Input)
		f.mutations = append(f.mutations, name+" "+string(input))
	}
	for _, resp := range f.responses {
		if strings.Contains(req.Query, resp.key) {
			page := 0
			fmt.Sscan(req.Variables.After, &page)
			fmt.Fprintf(w, `{"data":%s}`, resp.pages[page])
			return
		}
	}
	fmt.Fprint(w, `{"errors":[{"message":"the fake has no answer"}]}`)
}

// connect returns a client of a fake.
func connect(t *testing.T, responses ...response) (*client, *fake) {
	f := &fake{t: t, responses: responses}
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	t.Setenv("GITHUB_TOKEN", "secret")
	c, err := open(forge.Request{
		Ref:     "12",
		Remotes: []forge.Remote{{Name: "origin", URL: "git@github.com:owner/project.git"}},
		Config:  forge.Config{`github "github.com"`: {"url": server.URL}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return c.(*client), f
}

// inPR wraps a connection of the pull request in the data of a response.
func inPR(connection string) string {
	return `{"repository":{"pullRequest":{` + connection + `}}}`
}

// The pull request was force pushed once, from old-head to head. Two
// people approved and one asked for changes. The user has a pending
// review with a body and one comment.
var pullRequest = []response{
	{"viewer{", []string{`{"viewer":{"login":"me","name":"Me Myself"},"repository":{"url":"https://github.com/owner/project",
		"pullRequest":{"id":"PR_1","title":"A title","body":"A description","state":"OPEN","isDraft":true,
		"url":"https://github.com/owner/project/pull/12","createdAt":"2026-01-01T00:00:00Z","author":{"login":"ann"},
		"headRefName":"topic","baseRefName":"main","headRefOid":"head","baseRefOid":"main-tip"}}}`}},
	{"timelineItems", []string{inPR(`"timelineItems":{"pageInfo":{"hasNextPage":false},"nodes":[
		{"createdAt":"2026-01-02T00:00:00Z","beforeCommit":{"oid":"old-head"}}]}`)}},
	{"latestOpinionatedReviews", []string{inPR(`"latestOpinionatedReviews":{"pageInfo":{"hasNextPage":false},"nodes":[
		{"id":"PRR_bob","state":"APPROVED","author":{"login":"bob","name":"Bob"}},
		{"id":"PRR_cat","state":"CHANGES_REQUESTED","author":{"login":"cat"}},
		{"id":"PRR_me","state":"APPROVED","author":{"login":"me","name":"Me Myself"}}]}`)}},
	// The threads come in two pages, and the second thread has more
	// comments than its first page holds.
	{"reviewThreads", []string{
		inPR(`"reviewThreads":{"pageInfo":{"hasNextPage":true,"endCursor":"1"},"nodes":[
			{"id":"T1","isResolved":true,"viewerCanUnresolve":true,"path":"a.go","diffSide":"RIGHT","originalLine":7,
			 "comments":{"pageInfo":{"hasNextPage":false},"nodes":[
				{"id":"C1","body":"on head","createdAt":"2026-01-03T00:00:00Z","state":"SUBMITTED","author":{"login":"bob","name":"Bob"},"originalCommit":{"oid":"head"}}]}}]}`),
		inPR(`"reviewThreads":{"pageInfo":{"hasNextPage":false},"nodes":[
			{"id":"T2","viewerCanResolve":true,"path":"b.go","diffSide":"LEFT","startDiffSide":"LEFT","originalLine":5,"originalStartLine":3,
			 "comments":{"pageInfo":{"hasNextPage":true},"nodes":[]}},
			{"id":"T3","path":"c.go","diffSide":"RIGHT","originalLine":1,
			 "comments":{"pageInfo":{"hasNextPage":false},"nodes":[
				{"id":"C4","body":"a draft","state":"PENDING","viewerDidAuthor":true,"author":{"login":"me"},"originalCommit":{"oid":"head"}}]}}]}`),
	}},
	{"node(id:", []string{
		`{"node":{"comments":{"pageInfo":{"hasNextPage":true,"endCursor":"1"},"nodes":[
			{"id":"C2","body":"on the old head","state":"SUBMITTED","author":null,"originalCommit":{"oid":"old-head"}}]}}}`,
		`{"node":{"comments":{"pageInfo":{"hasNextPage":false},"nodes":[
			{"id":"C3","body":"a reply","state":"SUBMITTED","viewerDidAuthor":true,"author":{"login":"me"},"originalCommit":{"oid":"old-head"}}]}}}`,
	}},
	{"reviews(", []string{inPR(`"reviews":{"pageInfo":{"hasNextPage":false},"nodes":[
		{"id":"PRR_bob","body":"","state":"APPROVED","createdAt":"2026-01-05T00:00:00Z","author":{"login":"bob"}},
		{"id":"PRR_cat","body":"Please change this","state":"CHANGES_REQUESTED","createdAt":"2026-01-04T00:00:00Z","author":{"login":"cat"}},
		{"id":"PRR_draft","body":"My summary","state":"PENDING","createdAt":"2026-01-07T00:00:00Z","viewerDidAuthor":true,"author":{"login":"me"}}]}`)}},
	{"comments(", []string{inPR(`"comments":{"pageInfo":{"hasNextPage":false},"nodes":[
		{"id":"IC_1","body":"A general comment","createdAt":"2026-01-06T00:00:00Z","author":{"login":"bob","name":"Bob"}}]}`)}},
}

func TestReview(t *testing.T) {
	c, _ := connect(t, pullRequest...)
	r, err := c.Review(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if r.Kind != "pull request" || r.ID != "#12" || r.Title != "A title" || r.State != "draft" || r.Source != "topic" || r.Target != "main" ||
		r.Base != "base-of-head" || r.Head != "head" || r.Remote != "origin" || r.FetchRef != "refs/pull/12/head" ||
		r.Author != (forge.User{Name: "ann", Username: "ann"}) || r.Me != (forge.User{Name: "Me Myself", Username: "me"}) {
		t.Errorf("review = %+v", r)
	}
	if len(r.Versions) != 2 || r.Versions[0].Head != "old-head" || r.Versions[0].Base != "base-of-old-head" ||
		r.Versions[0].Created.Day() != 1 || r.Versions[1].Head != "head" || r.Versions[1].Created.Day() != 2 {
		t.Errorf("versions = %+v", r.Versions)
	}
	if len(r.Approvers) != 2 || r.Approvers[0].Name != "Bob" || !r.Approved || c.approval != "PRR_me" {
		t.Errorf("approvers = %+v, approved %v by review %q", r.Approvers, r.Approved, c.approval)
	}
	if r.Drafts() != 2 || c.drafts != 2 || c.pending != "PRR_draft" {
		t.Errorf("%d drafts, client has %d in review %q", r.Drafts(), c.drafts, c.pending)
	}
	// The comments on no line come first, by their time.
	var got []string
	for _, th := range r.Threads {
		line := th.ID + ":"
		if a := th.Anchor; a != nil {
			line += fmt.Sprintf(" %s %s..%s old %d-%d new %d-%d", a.NewPath, a.Base, a.Head, a.StartOldLine, a.OldLine, a.StartNewLine, a.NewLine)
		}
		if th.Resolvable {
			line += fmt.Sprintf(" resolved=%v", th.Resolved)
		}
		for _, n := range th.Notes {
			line += fmt.Sprintf(" [%s %s %q draft=%v mine=%v]", n.ID, n.Author.Username, n.Body, n.Draft, n.Mine)
		}
		got = append(got, line)
	}
	want := []string{
		`: [PRR_cat cat "Please change this" draft=false mine=false]`,
		`: [IC_1 bob "A general comment" draft=false mine=false]`,
		`: [PRR_draft me "My summary" draft=true mine=true]`,
		`T1: a.go base-of-head..head old 0-0 new 0-7 resolved=true [C1 bob "on head" draft=false mine=false]`,
		`T2: b.go base-of-old-head..old-head old 3-5 new 0-0 resolved=false [C2 ghost "on the old head" draft=false mine=false] [C3 me "a reply" draft=false mine=true]`,
		`T3: c.go base-of-head..head old 0-0 new 0-1 [C4 me "a draft" draft=true mine=true]`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("threads:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestWrite(t *testing.T) {
	ctx := context.Background()
	line := forge.Target{OldPath: "a.go", NewPath: "a.go", New: true, Line: 9, StartLine: 8}
	thread := &forge.Thread{ID: "T1", Anchor: &forge.Anchor{}}
	answers := []response{
		{"addPullRequestReview(", []string{`{"addPullRequestReview":{"pullRequestReview":{"id":"PRR_new"}}}`}},
		{"addPullRequestReviewThread(", []string{`{"addPullRequestReviewThread":{"thread":{"id":"T9"}}}`}},
		{"mutation", []string{`{}`}},
	}
	tests := []struct {
		name string
		// drafts and pending are the state of the pending review.
		drafts  int
		pending string
		do      func(c *client) error
		fails   bool
		want    []string
	}{
		{"post now", 0, "", func(c *client) error { return c.Comment(ctx, line, "hi", false) }, false, []string{
			`addPullRequestReview {"pullRequestId":"PR_1"}`,
			`addPullRequestReviewThread {"body":"hi","line":9,"path":"a.go","pullRequestReviewId":"PRR_new","side":"RIGHT","startLine":8,"startSide":"RIGHT"}`,
			`submitPullRequestReview {"event":"COMMENT","pullRequestReviewId":"PRR_new"}`,
		}},
		{"post now into an empty pending review", 0, "PRR_old", func(c *client) error { return c.Reply(ctx, thread, "hi", false) }, false, []string{
			`addPullRequestReviewThreadReply {"body":"hi","pullRequestReviewId":"PRR_old","pullRequestReviewThreadId":"T1"}`,
			`submitPullRequestReview {"event":"COMMENT","pullRequestReviewId":"PRR_old"}`,
		}},
		{"post now with drafts", 2, "PRR_old", func(c *client) error { return c.Comment(ctx, line, "hi", false) }, true, nil},
		{"draft on the old side", 2, "PRR_old", func(c *client) error {
			return c.Comment(ctx, forge.Target{OldPath: "a.go", NewPath: "a.go", Line: 4}, "hi", true)
		}, false, []string{
			`addPullRequestReviewThread {"body":"hi","line":4,"path":"a.go","pullRequestReviewId":"PRR_old","side":"LEFT"}`,
		}},
		{"comment on one commit", 0, "", func(c *client) error {
			return c.Comment(ctx, forge.Target{Commit: "head", NewPath: "a.go", New: true, Line: 4}, "hi", true)
		}, true, nil},
		{"general comment", 2, "PRR_old", func(c *client) error { return c.Comment(ctx, forge.Target{}, "hi", false) }, false, []string{
			`addComment {"body":"hi","subjectId":"PR_1"}`,
		}},
		{"general draft", 0, "", func(c *client) error { return c.Comment(ctx, forge.Target{}, "hi", true) }, true, nil},
		{"submit", 2, "PRR_old", func(c *client) error { return c.Submit(ctx, false) }, false, []string{
			`submitPullRequestReview {"event":"COMMENT","pullRequestReviewId":"PRR_old"}`,
		}},
		{"submit and approve", 2, "PRR_old", func(c *client) error { return c.Submit(ctx, true) }, false, []string{
			`submitPullRequestReview {"event":"APPROVE","pullRequestReviewId":"PRR_old"}`,
		}},
		{"approve", 0, "", func(c *client) error { return c.Approve(ctx, true) }, false, []string{
			`addPullRequestReview {"event":"APPROVE","pullRequestId":"PR_1"}`,
		}},
		{"approve with drafts", 2, "PRR_old", func(c *client) error { return c.Approve(ctx, true) }, true, nil},
		{"resolve", 0, "", func(c *client) error { return c.Resolve(ctx, thread, true) }, false, []string{
			`resolveReviewThread {"threadId":"T1"}`,
		}},
		{"edit a comment on a line", 0, "", func(c *client) error { return c.Edit(ctx, thread, &forge.Note{ID: "C1"}, "new") }, false, []string{
			`updatePullRequestReviewComment {"body":"new","pullRequestReviewCommentId":"C1"}`,
		}},
		{"delete a general comment", 0, "", func(c *client) error { return c.Delete(ctx, &forge.Thread{}, &forge.Note{ID: "IC_1"}) }, false, []string{
			`deleteIssueComment {"id":"IC_1"}`,
		}},
		{"delete the comment of a review", 0, "", func(c *client) error {
			return c.Delete(ctx, &forge.Thread{}, &forge.Note{ID: "PRR_old"})
		}, true, nil},
	}
	for _, tt := range tests {
		c, f := connect(t, answers...)
		c.id, c.drafts, c.pending = "PR_1", tt.drafts, tt.pending
		c.summaries = map[string]bool{"PRR_old": true}
		if err := tt.do(c); (err != nil) != tt.fails {
			t.Errorf("%s: error %v", tt.name, err)
		}
		if !reflect.DeepEqual(f.mutations, tt.want) {
			t.Errorf("%s:\n%s\nwant:\n%s", tt.name, strings.Join(f.mutations, "\n"), strings.Join(tt.want, "\n"))
		}
	}
	// GitHub refuses a line without an error. The review that was
	// created for the comment is deleted again, but not a review that
	// was there before.
	c, f := connect(t, answers[0], response{"mutation", []string{`{"addPullRequestReviewThread":{"thread":null}}`}})
	c.id = "PR_1"
	if err := c.Comment(ctx, line, "hi", true); err == nil || !strings.Contains(err.Error(), "line 9 of a.go") {
		t.Errorf("a comment that GitHub answered without a thread: %v", err)
	}
	if last := f.mutations[len(f.mutations)-1]; last != `deletePullRequestReview {"pullRequestReviewId":"PRR_new"}` || c.pending != "" {
		t.Errorf("after a refused comment: %s, pending %q", last, c.pending)
	}
	c, f = connect(t, response{"mutation", []string{`{"addPullRequestReviewThread":{"thread":null}}`}})
	c.pending = "PRR_old"
	if err := c.Comment(ctx, line, "hi", true); err == nil || len(f.mutations) != 1 || c.pending != "PRR_old" {
		t.Errorf("a refused comment with a review at hand: %v, %v, pending %q", err, f.mutations, c.pending)
	}
}
