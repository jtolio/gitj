// Package github is the forge backend for GitHub pull requests.
//
// GitHub keeps the unpublished comments of a user in one pending review
// per pull request. That review holds the drafts of gitj.
package github

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jtolio/gitj/internal/forge"
)

func init() {
	forge.Register("github", open)
}

type client struct {
	rest    string // such as https://api.github.com
	graphql string // such as https://api.github.com/graphql
	owner   string
	repo    string
	number  int
	remote  string // name of the remote to fetch from
	token   string
	http    *http.Client

	// bases caches merge bases by the two commits that they are of.
	bases map[string]string

	// The rest is the state of the pull request as of the last Review
	// call.
	id string // node ID of the pull request
	// pending is the node ID of the pending review of the user, or "",
	// and drafts counts its comments.
	pending string
	drafts  int
	// approval is the node ID of the review with which the user approved.
	approval string
	// summaries holds the IDs of the notes that are bodies of reviews.
	// The ID of such a note is the node ID of its review.
	summaries map[string]bool
}

var (
	urlPattern = regexp.MustCompile(`^(https?)://([^/]+)/([^/]+)/([^/]+)/pull/(\d+)`)
	numPattern = regexp.MustCompile(`^#?(\d+)$`)
)

// open accepts a pull request URL, or a number with or without the #
// that GitHub writes before one. A number refers to the project of the
// remote named origin, or of the only remote. A number without the # is
// a pull request only if the host of that remote is github.com or has a
// github section in the config.
func open(req forge.Request) (forge.Forge, error) {
	c := &client{http: &http.Client{Timeout: 30 * time.Second}, bases: map[string]string{}}
	var host, project string
	scheme := "https"
	if m := urlPattern.FindStringSubmatch(req.Ref); m != nil {
		scheme, host, project = m[1], m[2], m[3]+"/"+m[4]
		c.number, _ = strconv.Atoi(m[5])
		for _, r := range req.Remotes {
			if _, path := forge.SplitRemote(r.URL); path == project {
				c.remote = r.Name
			}
		}
		if c.remote == "" && !req.Clone {
			return nil, fmt.Errorf("no remote of the repository is the project %s of pull request %d. Outside of a repository, gitj fetches a pull request given as a URL into a temporary one", project, c.number)
		}
	} else if m := numPattern.FindStringSubmatch(req.Ref); m != nil {
		c.number, _ = strconv.Atoi(m[1])
		for _, r := range req.Remotes {
			if r.Name == "origin" || len(req.Remotes) == 1 {
				c.remote = r.Name
				host, project = forge.SplitRemote(r.URL)
			}
		}
		if req.Ref[0] != '#' && host != "github.com" && req.Config[`github "`+host+`"`] == nil {
			return nil, forge.ErrNotMine
		}
		if host == "" {
			return nil, fmt.Errorf("cannot tell the GitHub project of pull request %s: the repository has no remote named origin with a host", req.Ref)
		}
	} else {
		return nil, forge.ErrNotMine
	}
	var ok bool
	if c.owner, c.repo, ok = strings.Cut(project, "/"); !ok || strings.Contains(c.repo, "/") {
		return nil, fmt.Errorf("%q is not a GitHub project, which has an owner and a name", project)
	}
	// GitHub itself has its API on a host of its own. A GitHub Enterprise
	// server has it below /api.
	c.rest = scheme + "://" + host + "/api/v3"
	if host == "github.com" {
		c.rest = "https://api.github.com"
	}
	if u := req.Config.Get("github", host, "url"); u != "" {
		c.rest = strings.TrimSuffix(u, "/")
	}
	c.graphql = strings.TrimSuffix(c.rest, "/v3") + "/graphql"
	c.token = os.Getenv("GITHUB_TOKEN")
	if c.token == "" {
		c.token = req.Config.Get("github", host, "token")
	}
	if c.token == "" {
		return nil, fmt.Errorf("no access token for %s: set GITHUB_TOKEN, or add this to ~/.config/gitj/gitj.conf or to .gitj.conf in the repository:\n\n[github %q]\n\ttoken = ...", host, host)
	}
	return c, nil
}

// do makes one HTTP request with a JSON body, if any, and decodes the
// JSON of the response into out.
func (c *client) do(ctx context.Context, method, url string, body, out any) error {
	var payload io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, payload)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s: %s: %s", method, url, resp.Status, strings.TrimSpace(string(data)))
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("%s %s: %w", method, url, err)
	}
	return nil
}

// query runs a GraphQL query or mutation and decodes its data into out.
func (c *client) query(ctx context.Context, query string, vars map[string]any, out any) error {
	var resp struct {
		Data   json.RawMessage
		Errors []struct{ Message string }
	}
	if err := c.do(ctx, "POST", c.graphql, map[string]any{"query": query, "variables": vars}, &resp); err != nil {
		return err
	}
	if len(resp.Errors) > 0 {
		var errs []error
		for _, e := range resp.Errors {
			errs = append(errs, errors.New(e.Message))
		}
		return errors.Join(errs...)
	}
	return json.Unmarshal(resp.Data, out)
}

// mutate runs the mutation of a name, whose input type GitHub names
// after it, and decodes the fields of the selection into out.
func (c *client) mutate(ctx context.Context, name string, input map[string]any, selection string, out any) error {
	query := fmt.Sprintf("mutation($input:%s%sInput!){%s(input:$input){%s}}",
		strings.ToUpper(name[:1]), name[1:], name, cmp.Or(selection, "clientMutationId"))
	var data map[string]json.RawMessage
	if err := c.query(ctx, query, map[string]any{"input": input}, &data); err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data[name], out)
}

// list reads every page of a connection. The query takes the cursor of
// the page as $after. path names the fields that lead from the data of
// the response to the connection, separated by dots.
func list[T any](ctx context.Context, c *client, query string, vars map[string]any, path string) ([]T, error) {
	var all []T
	vars = maps.Clone(vars)
	for {
		var data json.RawMessage
		if err := c.query(ctx, query, vars, &data); err != nil {
			return nil, err
		}
		for _, field := range strings.Split(path, ".") {
			var object map[string]json.RawMessage
			if err := json.Unmarshal(data, &object); err != nil {
				return nil, err
			}
			if data = object[field]; data == nil {
				return nil, fmt.Errorf("the response has no %s", path)
			}
		}
		var page struct {
			Nodes    []T
			PageInfo struct {
				HasNextPage bool
				EndCursor   string
			}
		}
		if err := json.Unmarshal(data, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Nodes...)
		if !page.PageInfo.HasNextPage {
			return all, nil
		}
		vars["after"] = page.PageInfo.EndCursor
	}
}

// listOf reads every node of a connection of the pull request. args are
// further arguments of the connection, each followed by a comma.
func listOf[T any](ctx context.Context, c *client, connection, args, selection string) ([]T, error) {
	query := fmt.Sprintf(`query($owner:String!,$repo:String!,$number:Int!,$after:String){
		repository(owner:$owner,name:$repo){pullRequest(number:$number){
			%s(%sfirst:100,after:$after){pageInfo{hasNextPage endCursor} nodes{%s}}}}}`, connection, args, selection)
	return list[T](ctx, c, query, c.vars(), "repository.pullRequest."+connection)
}

func (c *client) vars() map[string]any {
	return map[string]any{"owner": c.owner, "repo": c.repo, "number": c.number}
}

const userFields = `login ... on User{name}`

// apiUser is an account. A deleted one is null in a response, which
// leaves the fields empty.
type apiUser struct {
	Login, Name string
}

func (u apiUser) user() forge.User {
	login := cmp.Or(u.Login, "ghost")
	return forge.User{Name: cmp.Or(u.Name, login), Username: login}
}

// noteFields are the fields that every kind of comment has. A review and
// a comment on a line also have a state, and the latter has the commit
// that was the head when it was written.
const (
	noteFields    = `id body createdAt viewerDidAuthor author{` + userFields + `}`
	reviewFields  = noteFields + ` state`
	commentFields = reviewFields + ` originalCommit{oid}`
)

// apiComment is a comment of the conversation, a comment on a line, or
// the body of a review. State is PENDING for one that is not published.
type apiComment struct {
	ID              string
	Body            string
	CreatedAt       time.Time
	State           string
	ViewerDidAuthor bool
	Author          apiUser
	OriginalCommit  struct{ OID string }
}

func (n apiComment) note() *forge.Note {
	return &forge.Note{ID: n.ID, Author: n.Author.user(), Body: n.Body, Created: n.CreatedAt,
		Draft: n.State == "PENDING", Mine: n.ViewerDidAuthor}
}

const threadFields = `id isResolved viewerCanResolve viewerCanUnresolve
	path diffSide startDiffSide originalLine originalStartLine
	comments(first:100){pageInfo{hasNextPage} nodes{` + commentFields + `}}`

type apiThread struct {
	ID                 string
	IsResolved         bool
	ViewerCanResolve   bool
	ViewerCanUnresolve bool
	Path               string
	DiffSide           string // LEFT for the old side, RIGHT for the new side
	StartDiffSide      string
	OriginalLine       int
	OriginalStartLine  int
	Comments           struct {
		PageInfo struct{ HasNextPage bool }
		Nodes    []apiComment
	}
}

// anchor places a thread in the diff that it was written on, which ends
// at head. A thread on a file as a whole has no line.
func (t apiThread) anchor(base, head string) *forge.Anchor {
	a := &forge.Anchor{Base: base, Head: head, OldPath: t.Path, NewPath: t.Path}
	if t.DiffSide == "LEFT" {
		a.OldLine = t.OriginalLine
	} else {
		a.NewLine = t.OriginalLine
	}
	if t.OriginalStartLine > 0 && t.OriginalStartLine != t.OriginalLine {
		if cmp.Or(t.StartDiffSide, t.DiffSide) == "LEFT" {
			a.StartOldLine = t.OriginalStartLine
		} else {
			a.StartNewLine = t.OriginalStartLine
		}
	}
	return a
}

// mergeBase returns the commit at which the diff of the pull request
// starts when its head is head: the merge base of head and base, a commit
// of the target branch.
func (c *client) mergeBase(ctx context.Context, base, head string) (string, error) {
	key := base + "..." + head
	if sha, ok := c.bases[key]; ok {
		return sha, nil
	}
	var compare struct {
		MergeBase struct {
			SHA string `json:"sha"`
		} `json:"merge_base_commit"`
	}
	url := fmt.Sprintf("%s/repos/%s/%s/compare/%s?per_page=1", c.rest, c.owner, c.repo, key)
	if err := c.do(ctx, "GET", url, nil, &compare); err != nil {
		return "", err
	}
	if compare.MergeBase.SHA == "" {
		return "", fmt.Errorf("GitHub reports no merge base of %s", key)
	}
	c.bases[key] = compare.MergeBase.SHA
	return compare.MergeBase.SHA, nil
}

func (c *client) Review(ctx context.Context) (*forge.Review, error) {
	var data struct {
		Viewer     apiUser
		Repository struct {
			URL         string
			PullRequest struct {
				ID, Title, Body, State, URL string
				IsDraft                     bool
				CreatedAt                   time.Time
				Author                      apiUser
				HeadRefName, BaseRefName    string
				HeadRefOID, BaseRefOID      string
			}
		}
	}
	err := c.query(ctx, `query($owner:String!,$repo:String!,$number:Int!){
		viewer{`+userFields+`}
		repository(owner:$owner,name:$repo){url pullRequest(number:$number){
			id title body state url isDraft createdAt author{`+userFields+`}
			headRefName baseRefName headRefOid baseRefOid}}}`, c.vars(), &data)
	if err != nil {
		return nil, err
	}
	pr := data.Repository.PullRequest
	base, err := c.mergeBase(ctx, pr.BaseRefOID, pr.HeadRefOID)
	if err != nil {
		return nil, err
	}
	c.id = pr.ID
	c.pending, c.approval, c.summaries = "", "", map[string]bool{}

	r := &forge.Review{
		Kind: "pull request", ID: "#" + strconv.Itoa(c.number), Title: pr.Title, Description: pr.Body, URL: pr.URL,
		State:  strings.ToLower(pr.State),
		Author: pr.Author.user(), Source: pr.HeadRefName, Target: pr.BaseRefName,
		Base: base, Head: pr.HeadRefOID,
		// A repository without a remote for the project fetches from the
		// URL of the project.
		Remote: cmp.Or(c.remote, data.Repository.URL), FetchRef: fmt.Sprintf("refs/pull/%d/head", c.number),
		Me:     data.Viewer.user(),
		Limits: forge.Limits{WholeOnly: true, NoGeneralDrafts: true, DraftsTogether: true},
	}
	if pr.IsDraft && pr.State == "OPEN" {
		r.State = "draft"
	}

	// GitHub records no versions. A force push replaces the commits of
	// the pull request, so the head before each one is an earlier
	// version. It was the version since the force push before it.
	pushes, err := listOf[struct {
		CreatedAt    time.Time
		BeforeCommit struct{ OID string }
	}](ctx, c, "timelineItems", "itemTypes:HEAD_REF_FORCE_PUSHED_EVENT,", `... on HeadRefForcePushedEvent{createdAt beforeCommit{oid}}`)
	if err != nil {
		return nil, err
	}
	since := pr.CreatedAt
	for _, p := range pushes {
		// GitHub may no longer have the commits of an earlier version.
		if before := p.BeforeCommit.OID; before != "" {
			if earlier, err := c.mergeBase(ctx, pr.BaseRefOID, before); err == nil {
				r.Versions = append(r.Versions, forge.Version{Base: earlier, Head: before, Created: since})
			}
		}
		since = p.CreatedAt
	}
	r.Versions = append(r.Versions, forge.Version{Base: r.Base, Head: r.Head, Created: since})

	approvals, err := listOf[struct {
		ID, State string
		Author    apiUser
	}](ctx, c, "latestOpinionatedReviews", "", `id state author{`+userFields+`}`)
	if err != nil {
		return nil, err
	}
	for _, a := range approvals {
		if a.State != "APPROVED" {
			continue
		}
		r.Approvers = append(r.Approvers, a.Author.user())
		if a.Author.Login == data.Viewer.Login {
			r.Approved, c.approval = true, a.ID
		}
	}

	// The comments on no line are those of the conversation and the
	// bodies of the reviews. Nobody can reply to one, so each is a thread
	// without an ID.
	general, err := listOf[apiComment](ctx, c, "comments", "", noteFields)
	if err != nil {
		return nil, err
	}
	reviews, err := listOf[apiComment](ctx, c, "reviews", "", reviewFields)
	if err != nil {
		return nil, err
	}
	for _, review := range reviews {
		// Of the pending reviews, GitHub shows a user only their own.
		if review.State == "PENDING" {
			c.pending = review.ID
		}
		if review.Body != "" {
			c.summaries[review.ID] = true
			general = append(general, review)
		}
	}
	slices.SortStableFunc(general, func(a, b apiComment) int { return a.CreatedAt.Compare(b.CreatedAt) })
	for _, n := range general {
		r.Threads = append(r.Threads, &forge.Thread{Notes: []*forge.Note{n.note()}})
	}

	threads, err := listOf[apiThread](ctx, c, "reviewThreads", "", threadFields)
	if err != nil {
		return nil, err
	}
	for _, t := range threads {
		comments := t.Comments.Nodes
		if t.Comments.PageInfo.HasNextPage {
			comments, err = list[apiComment](ctx, c, `query($id:ID!,$after:String){node(id:$id){... on PullRequestReviewThread{
				comments(first:100,after:$after){pageInfo{hasNextPage endCursor} nodes{`+commentFields+`}}}}}`,
				map[string]any{"id": t.ID}, "node.comments")
			if err != nil {
				return nil, err
			}
		}
		if len(comments) == 0 {
			continue
		}
		// The thread was written on the diff that ended at the head of
		// that time. Without a force push, that diff started where the
		// current one does. After one it may have started elsewhere, and
		// a thread whose start GitHub cannot tell has no base.
		written, on := comments[0].OriginalCommit.OID, r.Base
		if len(pushes) > 0 && written != r.Head {
			on, _ = c.mergeBase(ctx, pr.BaseRefOID, written)
		}
		thread := &forge.Thread{ID: t.ID, Anchor: t.anchor(on, written),
			Resolvable: t.ViewerCanResolve || t.ViewerCanUnresolve, Resolved: t.IsResolved}
		for _, n := range comments {
			thread.Notes = append(thread.Notes, n.note())
		}
		r.Threads = append(r.Threads, thread)
	}
	c.drafts = r.Drafts()
	return r, nil
}

// inReview adds a comment to the pending review of the user, by calling
// add with the ID of that review. A comment that is not a draft is added
// the same way and then published with the review, so it needs a review
// without drafts. A review that is created for a comment that GitHub then
// does not take is deleted again.
func (c *client) inReview(ctx context.Context, draft bool, add func(review string) error) error {
	if !draft && c.drafts > 0 {
		return fmt.Errorf("GitHub publishes the comments of a review together, and yours has %d drafts. Add this comment to the review, or submit the review first", c.drafts)
	}
	created := c.pending == ""
	if created {
		var out struct{ PullRequestReview struct{ ID string } }
		if err := c.mutate(ctx, "addPullRequestReview", map[string]any{"pullRequestId": c.id}, "pullRequestReview{id}", &out); err != nil {
			return err
		}
		c.pending = out.PullRequestReview.ID
	}
	if err := add(c.pending); err != nil {
		if created && c.mutate(ctx, "deletePullRequestReview", map[string]any{"pullRequestReviewId": c.pending}, "", nil) == nil {
			c.pending = ""
		}
		return err
	}
	if draft {
		c.drafts++
		return nil
	}
	return c.publish(ctx, "COMMENT")
}

// publish submits the pending review with an event: COMMENT or APPROVE.
func (c *client) publish(ctx context.Context, event string) error {
	err := c.mutate(ctx, "submitPullRequestReview", map[string]any{"pullRequestReviewId": c.pending, "event": event}, "", nil)
	if err == nil {
		c.pending, c.drafts = "", 0
	}
	return err
}

func (c *client) Comment(ctx context.Context, t forge.Target, body string, draft bool) error {
	path := cmp.Or(t.NewPath, t.OldPath)
	switch {
	case path == "" && draft:
		// The body of a pending review would be such a draft, but GitHub
		// lets it be set only when the review is created.
		return errors.New("GitHub keeps no draft of a comment that is on no line. Post it now instead")
	case path == "":
		return c.mutate(ctx, "addComment", map[string]any{"subjectId": c.id, "body": body}, "", nil)
	case t.Commit != "":
		return errors.New("GitHub takes comments on the diff of the whole pull request only, not on the diff of one commit")
	}
	side := "LEFT"
	if t.New {
		side = "RIGHT"
	}
	input := map[string]any{"path": path, "body": body, "line": t.Line, "side": side}
	if t.StartLine > 0 && t.StartLine != t.Line {
		input["startLine"], input["startSide"] = t.StartLine, side
	}
	return c.inReview(ctx, draft, func(review string) error {
		input["pullRequestReviewId"] = review
		// For a line that it does not take, GitHub answers without an
		// error and without a thread.
		var out struct{ Thread *struct{ ID string } }
		err := c.mutate(ctx, "addPullRequestReviewThread", input, "thread{id}", &out)
		if err == nil && out.Thread == nil {
			err = fmt.Errorf("GitHub took no comment on line %d of %s. It takes comments only on the lines that its diff of the pull request shows: the changed lines and three lines around them", t.Line, path)
		}
		return err
	})
}

func (c *client) Reply(ctx context.Context, thread *forge.Thread, body string, draft bool) error {
	return c.inReview(ctx, draft, func(review string) error {
		input := map[string]any{"pullRequestReviewId": review, "pullRequestReviewThreadId": thread.ID, "body": body}
		return c.mutate(ctx, "addPullRequestReviewThreadReply", input, "", nil)
	})
}

func (c *client) Edit(ctx context.Context, thread *forge.Thread, note *forge.Note, body string) error {
	switch {
	case c.summaries[note.ID]:
		return c.mutate(ctx, "updatePullRequestReview", map[string]any{"pullRequestReviewId": note.ID, "body": body}, "", nil)
	case thread.Anchor == nil:
		return c.mutate(ctx, "updateIssueComment", map[string]any{"id": note.ID, "body": body}, "", nil)
	}
	return c.mutate(ctx, "updatePullRequestReviewComment", map[string]any{"pullRequestReviewCommentId": note.ID, "body": body}, "", nil)
}

func (c *client) Delete(ctx context.Context, thread *forge.Thread, note *forge.Note) error {
	switch {
	case c.summaries[note.ID]:
		return errors.New("GitHub cannot delete the comment of a review. It can be edited")
	case thread.Anchor == nil:
		return c.mutate(ctx, "deleteIssueComment", map[string]any{"id": note.ID}, "", nil)
	}
	return c.mutate(ctx, "deletePullRequestReviewComment", map[string]any{"id": note.ID}, "", nil)
}

func (c *client) Resolve(ctx context.Context, thread *forge.Thread, resolved bool) error {
	name := "unresolveReviewThread"
	if resolved {
		name = "resolveReviewThread"
	}
	return c.mutate(ctx, name, map[string]any{"threadId": thread.ID}, "", nil)
}

func (c *client) Submit(ctx context.Context, approve bool) error {
	if c.pending == "" {
		return errors.New("there are no drafts to publish")
	}
	if approve {
		return c.publish(ctx, "APPROVE")
	}
	return c.publish(ctx, "COMMENT")
}

// Approve approves with a review of its own, so that it publishes no
// draft. GitHub has no way to take an approval back other than to dismiss
// the review, which needs write access to the repository.
func (c *client) Approve(ctx context.Context, approve bool) error {
	switch {
	case !approve:
		return c.mutate(ctx, "dismissPullRequestReview", map[string]any{"pullRequestReviewId": c.approval, "message": "Approval taken back"}, "", nil)
	case c.drafts > 0:
		return fmt.Errorf("GitHub would publish your %d drafts with the approval. Submit the review with the approval instead", c.drafts)
	case c.pending != "":
		return c.publish(ctx, "APPROVE")
	}
	return c.mutate(ctx, "addPullRequestReview", map[string]any{"pullRequestId": c.id, "event": "APPROVE"}, "", nil)
}
