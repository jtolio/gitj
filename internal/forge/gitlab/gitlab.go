// Package gitlab is the forge backend for GitLab merge requests.
package gitlab

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jtolio/gitj/internal/forge"
)

func init() {
	forge.Register("gitlab", open)
}

type client struct {
	api     string // such as https://gitlab.example.com/api/v4
	project string // path with namespace, such as group/project
	iid     string // number of the merge request within the project
	remote  string // name of the remote to fetch from
	token   string
	http    *http.Client

	// refs holds the commits that the diff of the merge request runs
	// between, as of the last Review call.
	refs diffRefs
	// lines caches the diffs that GitLab reports, by commit, or by "" for
	// the whole merge request.
	lines map[string]map[string]*fileLines
	// draftPositions holds the position of each draft by its ID, to send
	// along when the draft is edited.
	draftPositions map[string]*apiPosition
}

var (
	urlPattern = regexp.MustCompile(`^(https?://[^/]+)/(.+?)(?:/-)?/merge_requests/(\d+)`)
	numPattern = regexp.MustCompile(`^!?(\d+)$`)
)

// open accepts a merge request URL, or a number with or without the !
// that GitLab writes before one. A number refers to the project of the
// remote named origin, or of the only remote.
func open(req forge.Request) (forge.Forge, error) {
	c := &client{http: &http.Client{Timeout: 30 * time.Second}}
	var base, host string
	if m := urlPattern.FindStringSubmatch(req.Ref); m != nil {
		base, c.project, c.iid = m[1], m[2], m[3]
		host = strings.SplitN(base, "//", 2)[1]
		for _, r := range req.Remotes {
			if _, path := splitRemote(r.URL); path == c.project {
				c.remote = r.Name
			}
		}
		if c.remote == "" && !req.Clone {
			return nil, fmt.Errorf("no remote of the repository is the project %s of merge request %s. Outside of a repository, gitj fetches a merge request given as a URL into a temporary one", c.project, c.iid)
		}
	} else if m := numPattern.FindStringSubmatch(req.Ref); m != nil {
		c.iid = m[1]
		for _, r := range req.Remotes {
			if r.Name == "origin" || len(req.Remotes) == 1 {
				c.remote = r.Name
				host, c.project = splitRemote(r.URL)
			}
		}
		if host == "" {
			return nil, fmt.Errorf("cannot tell the GitLab project of merge request %s: the repository has no remote named origin with a host", req.Ref)
		}
		base = "https://" + host
	} else {
		return nil, forge.ErrNotMine
	}
	if c.remote == "" && !req.Clone {
		return nil, fmt.Errorf("the repository has no remote to fetch merge request %s from", req.Ref)
	}
	if u := req.Config.Get("gitlab", host, "url"); u != "" {
		base = strings.TrimSuffix(u, "/")
	}
	c.api = base + "/api/v4"
	c.token = os.Getenv("GITLAB_TOKEN")
	if c.token == "" {
		c.token = req.Config.Get("gitlab", host, "token")
	}
	if c.token == "" {
		return nil, fmt.Errorf("no access token for %s: set GITLAB_TOKEN, or add this to ~/.config/gitj/gitj.conf or to .gitj.conf in the repository:\n\n[gitlab %q]\n\ttoken = ...", host, host)
	}
	return c, nil
}

// splitRemote returns the host and the project path of a remote URL, in
// either the URL form or the form user@host:path.
func splitRemote(remote string) (host, path string) {
	if u, err := url.Parse(remote); err == nil && u.Host != "" {
		host, path = u.Hostname(), u.Path
	} else if at := strings.IndexByte(remote, '@'); at >= 0 {
		host, path, _ = strings.Cut(remote[at+1:], ":")
	}
	return host, strings.TrimSuffix(strings.Trim(path, "/"), ".git")
}

// call makes one API request. A path that starts with / is relative to
// the project, any other path to the merge request.
func (c *client) call(ctx context.Context, method, path string, body, out any) (http.Header, error) {
	u := c.api + "/projects/" + url.PathEscape(c.project)
	if strings.HasPrefix(path, "/") {
		u += strings.TrimSuffix(path, "/") // "/" is the project itself
	} else if path == "user" {
		u = c.api + "/user"
	} else {
		u += "/merge_requests/" + c.iid + strings.TrimSuffix("/"+path, "/")
	}
	var payload io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		payload = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, payload)
	if err != nil {
		return nil, err
	}
	req.Header.Set("PRIVATE-TOKEN", c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%s %s: %s: %s", method, path, resp.Status, strings.TrimSpace(string(data)))
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return nil, fmt.Errorf("%s %s: %w", method, path, err)
		}
	}
	return resp.Header, nil
}

// list reads every page of a list endpoint into out. GitLab names the
// next page in a response header. An endpoint that is not paginated sends
// no such header, and would return the same items for any page number.
func list[T any](ctx context.Context, c *client, path string, out *[]T) error {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	for page := "1"; page != ""; {
		var items []T
		header, err := c.call(ctx, "GET", path+sep+"per_page=100&page="+page, nil, &items)
		if err != nil {
			return err
		}
		*out = append(*out, items...)
		page = header.Get("X-Next-Page")
		if len(items) == 0 {
			break
		}
	}
	return nil
}

type apiUser struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Username string `json:"username"`
}

func (u apiUser) user() forge.User {
	return forge.User{Name: u.Name, Username: u.Username}
}

type diffRefs struct {
	Base  string `json:"base_sha"`
	Start string `json:"start_sha"`
	Head  string `json:"head_sha"`
}

type apiPosition struct {
	diffRefs
	Type      string     `json:"position_type"`
	OldPath   string     `json:"old_path"`
	NewPath   string     `json:"new_path"`
	OldLine   *int       `json:"old_line,omitempty"`
	NewLine   *int       `json:"new_line,omitempty"`
	LineRange *lineRange `json:"line_range,omitempty"`
}

type lineRange struct {
	Start rangeEnd `json:"start"`
	End   rangeEnd `json:"end"`
}

type rangeEnd struct {
	LineCode string `json:"line_code"`
	Type     string `json:"type,omitempty"`
	OldLine  *int   `json:"old_line,omitempty"`
	NewLine  *int   `json:"new_line,omitempty"`
}

type apiNote struct {
	ID         int          `json:"id"`
	Type       string       `json:"type"`
	Body       string       `json:"body"`
	Author     apiUser      `json:"author"`
	Created    time.Time    `json:"created_at"`
	System     bool         `json:"system"`
	Resolvable bool         `json:"resolvable"`
	Resolved   bool         `json:"resolved"`
	CommitID   string       `json:"commit_id"`
	Position   *apiPosition `json:"position"`
}

type apiDraft struct {
	ID           int          `json:"id"`
	DiscussionID string       `json:"discussion_id"`
	Note         string       `json:"note"`
	CommitID     string       `json:"commit_id"`
	Position     *apiPosition `json:"position"`
}

func deref(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

// anchor converts a position. A draft without a position still carries a
// position object, with empty fields.
func anchor(p *apiPosition, commit string) *forge.Anchor {
	if p == nil || p.Head == "" || p.Type != "text" {
		if commit == "" {
			return nil
		}
		return &forge.Anchor{Commit: commit, Head: commit}
	}
	a := &forge.Anchor{
		Commit: commit, Base: p.Base, Head: p.Head,
		OldPath: p.OldPath, NewPath: p.NewPath,
		OldLine: deref(p.OldLine), NewLine: deref(p.NewLine),
	}
	if r := p.LineRange; r != nil {
		a.StartOldLine, a.StartNewLine = deref(r.Start.OldLine), deref(r.Start.NewLine)
		if a.StartOldLine == a.OldLine && a.StartNewLine == a.NewLine {
			a.StartOldLine, a.StartNewLine = 0, 0
		}
	}
	return a
}

func (c *client) Review(ctx context.Context) (*forge.Review, error) {
	var me apiUser
	if _, err := c.call(ctx, "GET", "user", nil, &me); err != nil {
		return nil, err
	}
	var mr struct {
		Title        string   `json:"title"`
		Description  string   `json:"description"`
		State        string   `json:"state"`
		URL          string   `json:"web_url"`
		Author       apiUser  `json:"author"`
		SourceBranch string   `json:"source_branch"`
		TargetBranch string   `json:"target_branch"`
		DiffRefs     diffRefs `json:"diff_refs"`
	}
	if _, err := c.call(ctx, "GET", "", nil, &mr); err != nil {
		return nil, err
	}
	// The newest version of the merge request has the commits that new
	// comments must refer to. It is listed first.
	var versions []struct {
		Base    string    `json:"base_commit_sha"`
		Start   string    `json:"start_commit_sha"`
		Head    string    `json:"head_commit_sha"`
		Created time.Time `json:"created_at"`
	}
	if err := list(ctx, c, "versions", &versions); err != nil {
		return nil, err
	}
	c.refs = mr.DiffRefs
	if len(versions) > 0 {
		c.refs = diffRefs{versions[0].Base, versions[0].Start, versions[0].Head}
	}
	if c.refs.Head == "" {
		return nil, fmt.Errorf("merge request !%s has no commits", c.iid)
	}
	c.lines = map[string]map[string]*fileLines{}
	// A repository without a remote for the project fetches from the URL
	// of the project.
	if c.remote == "" {
		var project struct {
			URL string `json:"ssh_url_to_repo"`
		}
		if _, err := c.call(ctx, "GET", "/", nil, &project); err != nil {
			return nil, err
		}
		c.remote = project.URL
	}

	r := &forge.Review{
		ID: "!" + c.iid, Title: mr.Title, Description: mr.Description, State: mr.State, URL: mr.URL,
		Author: mr.Author.user(), Source: mr.SourceBranch, Target: mr.TargetBranch,
		Base: c.refs.Base, Head: c.refs.Head,
		Remote: c.remote, FetchRef: "refs/merge-requests/" + c.iid + "/head",
		Me: me.user(),
	}

	for i := len(versions) - 1; i >= 0; i-- {
		v := versions[i]
		if v.Head != "" && v.Base != "" {
			r.Versions = append(r.Versions, forge.Version{Base: v.Base, Head: v.Head, Created: v.Created})
		}
	}
	if n := len(r.Versions); n == 0 || r.Versions[n-1].Head != r.Head {
		r.Versions = append(r.Versions, forge.Version{Base: r.Base, Head: r.Head})
	}

	var approvals struct {
		ApprovedBy []struct {
			User apiUser `json:"user"`
		} `json:"approved_by"`
	}
	if _, err := c.call(ctx, "GET", "approvals", nil, &approvals); err != nil {
		return nil, err
	}
	for _, a := range approvals.ApprovedBy {
		r.Approvers = append(r.Approvers, a.User.user())
		r.Approved = r.Approved || a.User.ID == me.ID
	}

	var discussions []struct {
		ID    string    `json:"id"`
		Notes []apiNote `json:"notes"`
	}
	if err := list(ctx, c, "discussions", &discussions); err != nil {
		return nil, err
	}
	byID := map[string]*forge.Thread{}
	for _, d := range discussions {
		if len(d.Notes) == 0 {
			continue
		}
		first := d.Notes[0]
		t := &forge.Thread{ID: d.ID, Anchor: anchor(first.Position, first.CommitID),
			Resolvable: first.Resolvable, Resolved: first.Resolved}
		for _, n := range d.Notes {
			t.Notes = append(t.Notes, &forge.Note{
				ID: strconv.Itoa(n.ID), Author: n.Author.user(), Body: n.Body, Created: n.Created,
				Mine: n.Author.ID == me.ID, System: n.System,
			})
		}
		byID[t.ID] = t
		r.Threads = append(r.Threads, t)
	}

	var drafts []apiDraft
	if err := list(ctx, c, "draft_notes", &drafts); err != nil {
		return nil, err
	}
	c.draftPositions = map[string]*apiPosition{}
	for _, d := range drafts {
		note := &forge.Note{ID: strconv.Itoa(d.ID), Author: me.user(), Body: d.Note, Draft: true, Mine: true}
		if d.Position != nil && d.Position.Head != "" {
			c.draftPositions[note.ID] = d.Position
		}
		if t := byID[d.DiscussionID]; t != nil {
			t.Notes = append(t.Notes, note)
			continue
		}
		r.Threads = append(r.Threads, &forge.Thread{Anchor: anchor(d.Position, d.CommitID), Notes: []*forge.Note{note}})
	}
	return r, nil
}

// position builds the position of a new thread from GitLab's own diff,
// because GitLab rejects a line that it classifies differently, for
// example as added where another diff calls it unchanged.
func (c *client) position(ctx context.Context, t forge.Target) (*apiPosition, error) {
	refs := c.refs
	if t.Commit != "" {
		var commit struct {
			Parents []string `json:"parent_ids"`
		}
		if _, err := c.call(ctx, "GET", "/repository/commits/"+t.Commit, nil, &commit); err != nil {
			return nil, err
		}
		if len(commit.Parents) == 0 {
			return nil, fmt.Errorf("commit %s has no parent to compare with", t.Commit)
		}
		refs = diffRefs{commit.Parents[0], commit.Parents[0], t.Commit}
	}
	files, ok := c.lines[t.Commit]
	if !ok {
		var diffs []apiDiff
		path := "diffs"
		if t.Commit != "" {
			path = "/repository/commits/" + t.Commit + "/diff"
		}
		if err := list(ctx, c, path, &diffs); err != nil {
			return nil, err
		}
		files = map[string]*fileLines{}
		for _, d := range diffs {
			files[d.NewPath] = parseDiff(d)
		}
		c.lines[t.Commit] = files
	}
	f := files[t.NewPath]
	if f == nil || f.missing {
		return nil, fmt.Errorf("GitLab reports no diff for %s, so it cannot take a comment there", t.NewPath)
	}
	p := &apiPosition{diffRefs: refs, Type: "text", OldPath: f.oldPath, NewPath: f.newPath}
	end, err := f.locate(t.New, t.Line)
	if err != nil {
		return nil, err
	}
	p.OldLine, p.NewLine = end.old(), end.new()
	if t.StartLine > 0 && t.StartLine != t.Line {
		start, err := f.locate(t.New, t.StartLine)
		if err != nil {
			return nil, err
		}
		p.LineRange = &lineRange{f.rangeEnd(start), f.rangeEnd(end)}
	}
	return p, nil
}

func (c *client) Comment(ctx context.Context, t forge.Target, body string, draft bool) error {
	var pos *apiPosition
	if t.NewPath != "" {
		var err error
		if pos, err = c.position(ctx, t); err != nil {
			return err
		}
	}
	if draft {
		_, err := c.call(ctx, "POST", "draft_notes", map[string]any{"note": body, "commit_id": nullable(t.Commit), "position": pos}, nil)
		return err
	}
	_, err := c.call(ctx, "POST", "discussions", map[string]any{"body": body, "commit_id": nullable(t.Commit), "position": pos}, nil)
	return err
}

// nullable returns nil for an empty string, so that it is sent as null.
func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (c *client) Reply(ctx context.Context, thread *forge.Thread, body string, draft bool) error {
	if draft {
		_, err := c.call(ctx, "POST", "draft_notes", map[string]any{"note": body, "in_reply_to_discussion_id": thread.ID}, nil)
		return err
	}
	_, err := c.call(ctx, "POST", "discussions/"+thread.ID+"/notes", map[string]any{"body": body}, nil)
	return err
}

func (c *client) Edit(ctx context.Context, thread *forge.Thread, note *forge.Note, body string) error {
	if note.Draft {
		// GitLab drops the position of a draft that is updated without
		// one, so the position is sent again.
		update := map[string]any{"note": body}
		if pos := c.draftPositions[note.ID]; pos != nil {
			update["position"] = pos
		}
		_, err := c.call(ctx, "PUT", "draft_notes/"+note.ID, update, nil)
		return err
	}
	_, err := c.call(ctx, "PUT", "discussions/"+thread.ID+"/notes/"+note.ID, map[string]any{"body": body}, nil)
	return err
}

func (c *client) Delete(ctx context.Context, thread *forge.Thread, note *forge.Note) error {
	path := "discussions/" + thread.ID + "/notes/" + note.ID
	if note.Draft {
		path = "draft_notes/" + note.ID
	}
	_, err := c.call(ctx, "DELETE", path, nil, nil)
	return err
}

func (c *client) Resolve(ctx context.Context, thread *forge.Thread, resolved bool) error {
	_, err := c.call(ctx, "PUT", "discussions/"+thread.ID, map[string]any{"resolved": resolved}, nil)
	return err
}

func (c *client) Submit(ctx context.Context) error {
	_, err := c.call(ctx, "POST", "draft_notes/bulk_publish", nil, nil)
	return err
}

func (c *client) Approve(ctx context.Context, approve bool) error {
	path := "approve"
	if !approve {
		path = "unapprove"
	}
	_, err := c.call(ctx, "POST", path, nil, nil)
	return err
}

type apiDiff struct {
	OldPath   string `json:"old_path"`
	NewPath   string `json:"new_path"`
	Diff      string `json:"diff"`
	TooLarge  bool   `json:"too_large"`
	Collapsed bool   `json:"collapsed"`
}

// fileLines is the diff of one file as GitLab sees it.
type fileLines struct {
	oldPath, newPath string
	missing          bool // GitLab left the diff out, for example for its size
	lines            []diffLine
}

// diffLine is a line inside a hunk. oldPos and newPos are the line
// numbers on each side. For a line that exists on one side only, the
// other is the number that the next line on that side will have.
type diffLine struct {
	kind           byte // ' ', '+' or '-'
	oldPos, newPos int
}

func (l diffLine) old() *int {
	if l.kind == '+' {
		return nil
	}
	return &l.oldPos
}

func (l diffLine) new() *int {
	if l.kind == '-' {
		return nil
	}
	return &l.newPos
}

var hunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@`)

func parseDiff(d apiDiff) *fileLines {
	f := &fileLines{oldPath: d.OldPath, newPath: d.NewPath, missing: d.TooLarge || d.Collapsed}
	old, new := 0, 0
	for _, line := range strings.Split(d.Diff, "\n") {
		if m := hunkHeader.FindStringSubmatch(line); m != nil {
			old, _ = strconv.Atoi(m[1])
			new, _ = strconv.Atoi(m[2])
			continue
		}
		if line == "" || old == 0 && new == 0 {
			continue
		}
		switch line[0] {
		case ' ':
			f.lines = append(f.lines, diffLine{' ', old, new})
			old, new = old+1, new+1
		case '-':
			f.lines = append(f.lines, diffLine{'-', old, new})
			old++
		case '+':
			f.lines = append(f.lines, diffLine{'+', old, new})
			new++
		}
	}
	return f
}

// locate finds a line of one side in the diff. A line outside every hunk
// is unchanged, and its number on the other side follows from the hunks
// before it.
func (f *fileLines) locate(new bool, line int) (diffLine, error) {
	shift := 0 // new line number minus old line number, after the hunks so far
	for _, l := range f.lines {
		pos := l.oldPos
		if new {
			pos = l.newPos
		}
		onSide := l.kind == ' ' || new == (l.kind == '+')
		if onSide && pos == line {
			return l, nil
		}
		if pos > line {
			break
		}
		switch l.kind {
		case '+':
			shift = l.newPos + 1 - l.oldPos
		case '-':
			shift = l.newPos - (l.oldPos + 1)
		default:
			shift = l.newPos - l.oldPos
		}
	}
	if new {
		return diffLine{' ', line - shift, line}, nil
	}
	return diffLine{' ', line, line + shift}, nil
}

// rangeEnd describes one end of a comment on several lines.
func (f *fileLines) rangeEnd(l diffLine) rangeEnd {
	e := rangeEnd{
		LineCode: fmt.Sprintf("%x_%d_%d", sha1.Sum([]byte(f.newPath)), l.oldPos, l.newPos),
		OldLine:  l.old(), NewLine: l.new(),
	}
	switch l.kind {
	case '+':
		e.Type = "new"
	case '-':
		e.Type = "old"
	}
	return e
}
