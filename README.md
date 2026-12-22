# gitj

gitj is a desktop code review tool for Git repositories. It shows three panels
at once:

- the commit history as a graph, where you select the commits to review
- the repository tree, with the files that those commits changed marked
- the selected file, with its changes

![gitj showing a merge commit: the commit graph above, the changed files at the left, and a side-by-side diff with edited and moved lines](docs/screenshot.png)

It can also open a GitLab merge request or a GitHub pull request, show its
comment threads beside the code, and write comments back.

gitj is written in Go with [Gio](https://gioui.org) for the interface and
[go-git](https://github.com/go-git/go-git) for reading repositories.

## Build

gitj needs Go 1.26 or newer and a C compiler, because Gio links the system's
windowing and graphics libraries. On Debian or Ubuntu these packages provide
the headers:

```
apt install gcc pkg-config libwayland-dev libx11-dev libx11-xcb-dev \
    libxkbcommon-dev libxkbcommon-x11-dev libxcursor-dev libxfixes-dev \
    libegl1-mesa-dev libvulkan-dev
```

Then:

```
go build -o gitj .
```

The result is one binary. At run time it needs libc, EGL, and the Wayland or
X11 client libraries. It runs on Wayland and on X11. Windows and macOS builds
have not been tried.

## Install

```
./install.sh
```

This builds gitj and installs it for your user: the binary to `~/.local/bin`,
and a desktop entry and an icon below `~/.local/share`, which give the window
its icon and put gitj in the application menu. `./install.sh /usr/local`
installs below another prefix, and `./install.sh --uninstall` removes the
files again.

To build without the GitLab or the GitHub backend, name the tag
`gitlab_disabled`, `github_disabled`, or both:

```
go build -tags gitlab_disabled,github_disabled -o gitj .
```

## Use

```
gitj [flags] [repository path] [revision or merge request]
```

Flags come before the other arguments.

| Command | Shows |
|---|---|
| `gitj` | the repository in the current directory, from HEAD and its uncommitted changes, with the top row selected |
| `gitj path/to/repo` | another repository |
| `gitj HEAD~10` | the history from that commit, with the commit selected |
| `gitj origin/main fork/topic topic` | the history of all three, with the first one selected |
| `gitj -all` | every branch and tag, not only HEAD and the mainline |
| `gitj -n 5000` | 5000 commits instead of 50000, or of the `commits` setting of a [config file](#config-file) |
| `gitj -mr 123` | merge request or pull request 123 of the `origin` remote |

An argument that names a directory is the repository. Any other argument is a
revision, or a merge request if it is a URL, starts with `!` or `#`, or is a
number that is not a commit. The history starts at the first revision, whose
first-parent chain is the mainline. Each further revision adds its history.

A merge request given as a URL needs no repository. Where the current directory
is not one, gitj creates a repository in a temporary directory, fetches into it
the commits of the merge request, its base and its earlier versions, and
removes it on exit. The current directory is not touched. The history then
shows those commits only. In a repository that has no remote for the project of
the URL, gitj refuses and fetches nothing.

`gitj -h` lists every mouse action and key, and the settings of the config
file. The `?` key inside gitj lists the mouse actions and keys.

## The history panel

The history is a graph of commits. The mainline, which is the first-parent
chain of `main`, `master` or the starting commit, is the thick line on the
left.

Merged branches are detached from the commits they forked from. A merged
branch keeps only the link to the merge commit that brought it in, so it hangs
off that merge as a short stub, at any depth of nesting. Branches that are not
merged keep the line to their fork point.

The graph column is at most 16 lanes wide. Where the rows in view have more
lanes, a scrollbar below the graph scrolls it sideways, as do shift and the
wheel. The subjects stay in place.

- Click a commit to select it. A commit is always selected. When a refresh
  finds none of the selected commits, as after the uncommitted changes were
  committed, it selects the top row.
- Shift-click another commit to select every commit between the two, when a
  chain of parent links connects them.
- The header shows the start of the hash of the selected commit, or of the two
  ends of the range that a longer selection is compared over. Selecting
  commits selects this text, as a click on it does, and ctrl-C or "Copy" then
  copies the hashes in full. A drag selects a part.
- The hash is in a box to type in. Type a revision over it, such as a hash, a
  branch, a tag or `HEAD~2`, and press Enter to select its commit. A "Go to"
  button takes the place of "Copy" while the box holds typed text. If the
  history does not show the commit, gitj adds it with the commits that it
  leads to, and opens the merged branches that hide it. While the box has the
  keyboard, the keys type into it. Escape, or a click elsewhere, shows the
  hash of the selection again.
- "Branches | Merges only" hides the commits of merged branches, so that each
  merge is one row. The arrow on a merge row opens that one branch.

### Comparing two selections

To see how one selection differs from another, such as a commit before and
after it was amended, or a branch before and after a rebase:

1. Select the first one, right-click it, and choose "Compare with…". Its
   rows have an orange bar at the left and an amber background from then on.
   It also stays selected, so the comparison starts without a difference.
2. Select the second one. The files show the difference from the first
   selection to the second.

The header then names the two selections, and has "Swap", which exchanges
them, and "End compare", which goes back to the review of one selection. Escape ends the comparison too.
Until then, every selection is compared with the marked one.

Where the two selections start from different commits, "All changes | Author's
changes" chooses what the comparison shows. "All changes" is the difference
between the newest commits of the two, which includes what the other starting
point brought in. "Author's changes" shows the first selection as it would be
on the starting point of the second, and leaves out files that differ only
because of that.

A commit that no branch leads to any longer, as after an amend, is not in the
history. Name it on the command line to have it there: `gitj topic topic@{1}`
shows a branch with what it was before its last change.

The window opens with the 1000 most recent commits. The rest load in the
background, 1000 at a time, up to the number that `-n` sets. The last row says
that they are loading, and afterwards offers to load more.

Each row shows the author with their address, and the date and time the commit
was written. "Refresh", or the `r` or F5 key, reads the commits and refs from
disk again, for example after a commit or a fetch in another terminal. A
refresh only adds commits: those shown before stay in the graph, also after an
amend or a rebase has left them without a branch.

Started without a revision, gitj shows the changes that are not committed as
up to two rows above HEAD:

- "Staged changes" is what `git commit` would commit.
- "Unstaged changes" is the rest of the worktree, with the new files that
  `.gitignore` does not exclude.

gitj reads these changes after the window is up, and the header says so
until the rows are there. With large files that are not committed or ignored,
that takes seconds. A row is there only when it has changes. Select both rows to review everything
since HEAD. While a merge or a rebase has conflicts, one row "Uncommitted
changes" holds both. "Refresh" reads the changes again.

These rows are real commits, which gitj builds with `git add` and `git
commit-tree` from a copy of the index. It keeps them and their files in a
temporary directory, and removes it on exit. The repository, its index and
the worktree are not written to. gitj copies every changed and new file there,
whatever its size.

The selection defines a diff: from the first parent of the oldest selected
commit to the newest selected commit. Selecting a merge commit on the mainline
therefore reviews everything its branch brought in.

## The tree panel

The tree lists the files at the newest selected commit. "All | Changed"
switches between every file and the files that the selection changed. Changed
files carry a letter: `M` modified, `A` added, `D` deleted, `R` renamed.

Within a directory, files that share a name are listed with definitions first
and tests last: `foo.proto`, `foo.h`, `foo.cc`, `foo_test.cc`. The `]` and `[`
keys move through the changed files in that order.

The first entry, "Commit message", shows the hash, parents, author, committer,
dates, refs and message of every selected commit.

Selecting other commits opens the first entry again. A refresh keeps the open
file when the selection still has it.

## The file panel

A changed file is shown as a diff, side by side or combined.

- Added and removed lines have a green or red background.
- A line that was edited is shown once on each side, with the changed words
  marked.
- A block whose indentation alone changed, as when the braces around it were
  removed, stays in place. Each of its lines is an edited line with the
  indentation that it gained or lost marked.
- Lines that moved, within the file or to another changed file, have a magenta
  background where they left and a cyan one where they arrived, and an arrow
  beside the line number. The arrow points to the other
  end of the move. Hover it to see where that is. Click it to see the other end
  beside the line, or in the combined view to go there. "Go to …" in the menu
  of the line goes there in either view.
- A line that was edited while it moved is a moved line with the changed words
  marked. It counts as one when it was removed beside the old place of a moved
  block and added beside the new place, and at least half of its words are the
  same. Indentation is ignored.
- Side by side, click the arrow of a moved line, or right-click the line and
  choose "Show … beside this line", to see the other end of the move. For a line that moved here, the old version
  of the file that it moved from covers the old side. For a line that moved
  away, the new version of the file that it moved to covers the new side. That
  is the whole file in its own order, with its lines marked as in its own diff.
  It scrolls with the open file, placed so that the line you chose is beside
  its other end. The rest of its moved block is then beside its other end too,
  and the lines further away are as long as both sides have the same number of
  lines. Click the arrow of another moved line to align the sides at that line.
  "Close …" in the header, or Escape, shows both sides of the open file again.
- Unchanged lines away from a change are folded, and so is the middle of a
  block that moved without an edit. Click a fold to open it, or use "All lines
  | Changes" to open them all.
- Side by side, a removed line and an added line share a row only when the
  added lines directly replaced the removed ones. A moved line has a row of its
  own, with the other side empty, because its other end is elsewhere.
- A line too long for its column continues on the rows below it. "Scroll |
  Wrap", or the `w` key, switches to one row per line, scrolled sideways with
  the scrollbar below the code, shift and the wheel, or the arrow keys. Side
  by side, both sides scroll together. Scrolling stops at the end of the
  longest line.
- The strip beside the scrollbar shows where the changes are in the file. Click
  or drag in it to scroll.
- Drag over code to select it, and ctrl-C to copy. In the side-by-side view a
  selection stays on the side where it started.
- A selection, in the code or in the hash in the history header, is also
  offered as the primary selection, which a middle click pastes in other
  programs. This needs `wl-copy` (from wl-clipboard) on Wayland, or `xclip` or
  `xsel` on X11.
- Right-click for a menu to copy, to select all, or to copy the file path.

Files are colored by language where [chroma](https://github.com/alecthomas/chroma)
knows it.

## The find box

Ctrl-F or `/` opens the find box below the history, and gives it the
keyboard. Two buttons beside the text choose where it looks and how it reads
the text.

| Scope | Finds |
|---|---|
| Messages | the commits whose message contains the text |
| Authors | the commits whose author has the text in their name or address |
| Changed paths | the commits that changed a file with the text in its path |
| Changed content | the commits that added or removed a line with the text |
| Open tree | the files of the newest selected commit that contain the text |
| Open file | the lines of the open file that the file panel shows |

| Mode | Reads the text |
|---|---|
| Case insensitive | as it is, whatever the case of the letters |
| Case sensitive | as it is |
| Regex | as a regular expression, in which the case of the letters counts |

The mode applies to every scope.

- The commits that a search finds are in bold in the history. Enter or "Next"
  selects the next one below the selected commit, and "Previous" the one
  above. A found commit of a merged branch that is hidden is shown.
- The files that "Open tree" finds are in bold in the tree, as are the
  directories around them. They are listed also while the tree shows the
  changed files only. Enter or "Next" opens the next one at its first line
  with the text.
- The file panel marks the text in its lines, and in the strip beside the
  scrollbar, for "Open file", "Open tree" and "Changed content". For "Open
  file", Enter or "Next" goes to the next line with it, and after the last
  one to the first.

"Open file" searches what the panel shows. With "Changes" on, those are the
changed lines and the lines around them, and the box says how many more lines
with the text the folds hide. With "All lines" on, it is the whole file. In
the side-by-side view both sides count.

"Messages", "Authors" and "Open file" search while you type. Git runs the
other three, so they start with Enter, or with a choice of a scope or a mode:

- "Changed content" is `git log -G`: a commit counts when a line that it
  added or removed contains the text. That includes a line that it only
  moved or indented.
- "Changed paths" reads the paths that each commit changed from `git log`. A
  renamed file counts with both of its paths.
- "Open tree" is `git grep`. It searches again when another commit is
  selected.

For both searches of changes, a merge commit counts for what its branch
brought in, which is its difference to its first parent. The searches cover
the commits that the history has loaded, and the ones that it loads later.

Git reads a regular expression as a POSIX extended one, and gitj reads it in
the [syntax of Go](https://pkg.go.dev/regexp/syntax) for the messages, the
authors, the paths and the marks in the file panel. Where the two differ,
as for `\d`, "Changed content" and "Open tree" find other lines than the
file panel marks.

F3 and shift-F3 go to the next and the previous match from any panel. Escape
in the box gives the keys back to the panels, and Escape once more closes
the box and ends the search. Escape in an empty box closes it at once.

## Finding text and definitions

gitj searches the files of the commit on the side of the diff that a name is
on. It reads those files from Git, so this works for any commit, also one
that is not checked out. Right-click a name for these entries:

- "Find text X", or the `t` key, lists every line that contains X as a whole
  word, in any file. This is what `git grep -w` finds, so it includes
  comments and strings.
- "Find definitions named X", or the `d` key or a ctrl-click, lists the
  definitions with that name. With one definition, gitj goes there.
- "List definitions in this file", or the `o` key.

The keys act on the name under the pointer, or else on the one where the
selection ends. Rest the pointer on a name to see its definitions without
leaving the line: one definition with the comment above it and its first
lines, several as a list.

The lists open in a table below the file. Click a row, or move to it and
press Enter, to show its line. Escape or "Close" closes the table. Backspace
goes back to where a jump came from, and shift-Backspace forward again.

The entries about definitions are there for the files that gitj has a
[tree-sitter](https://tree-sitter.github.io) parser for: Bash, C, C#, C++,
Dart, Elixir, Go, Java, JavaScript, Kotlin, Lua, PHP, Python, Ruby, Rust,
Scala, Starlark, Swift, TypeScript with TSX, and Zig.
`internal/nav/treesitter.go` lists them, and a language is one more line
there.

A definition is a place where a parser sees a name being declared. "Find
definitions named X" lists, in this order:

- the local variables and parameters named X of the functions and blocks
  around the name
- every other definition named X, in any file and any language

gitj matches names only. It does not know types, imports or namespaces, so it
does not tell which of several definitions a use means. For `x.Close()` it
lists every `Close`, and for a field that shares its name with a parameter it
lists the parameter.

### With a language server

A language server does know types, so with one gitj offers two more entries,
named after the server that answers:

- "Go to definition of X (gopls)", or the `g` key
- "Find references to X (gopls)", or the `u` key

A ctrl-click then goes to the definition that the server names, and resting
the pointer on a name shows what the server says about it. Where the server
has no answer, the box shows the definitions with that name as before. A
definition outside of the repository, such as one of a standard library,
opens in the file panel from disk.

Language servers are off until the config file names one. A section for a
language sets the command that starts its server:

```
[lsp "go"]
    command = gopls
[lsp "cpp"]
    command = clangd
```

gitj then asks the server when both of these hold:

- The files of the newest selected commit are the files on disk. That is the
  top row of uncommitted changes, or HEAD while nothing is uncommitted. A
  server reads files from disk, so it cannot answer for other commits. To
  review a merge request with a server, check out its branch.
- The name is on the new side of the diff.

The server starts when a file of its language opens, and stops when gitj
exits. The header of the file panel shows "LSP ⏳" in orange, beside the
counts of added and removed lines, until the server has read the project,
and "LSP ✓" in green from then on. Until then the menu has no entries for the
server, and the box under the pointer shows the definitions by name. An entry is there only for
what the server says it can answer.

These are the names of the languages for a section, and the commands that
gitj is tested with:

| Section | Command |
|---|---|
| `bash` | `bash-language-server start` |
| `c`, `cpp` | `clangd` |
| `dart` | `dart language-server` |
| `go` | `gopls` |
| `java` | `jdtls` |
| `javascript`, `typescript`, `tsx` | `typescript-language-server --stdio`, or `tsc --lsp --stdio` |
| `lua` | `lua-language-server` |
| `php` | `intelephense --stdio` |
| `python` | `pyright-langserver --stdio`, or `pylsp` |
| `ruby` | `ruby-lsp`, or `solargraph stdio` |
| `rust` | `rust-analyzer` |
| `starlark` | `starpls server` |
| `swift` | `sourcekit-lsp` |
| `zig` | `zls` |

`typescript-language-server` needs the TypeScript of the project to be older
than version 7, and `tsc` is a server from version 7 on. A header file,
`.h`, counts as `cpp`.

A server answers as well as it understands the build. Without a
`compile_commands.json`, clangd lists the references in one file only, and
without a build of the project, sourcekit-lsp lists none.

A server may write files below the directory that it runs in, which is the
worktree: rust-analyzer builds into `target`, clangd keeps an index in
`.cache`, and ruby-lsp installs gems into `.ruby-lsp`.

After files change on disk, "Refresh" reads them again. Until then the lines
that gitj shows and the lines that the server reads can differ.


## Merge requests

With a merge request, gitj loads it from GitLab, fetches its commits with
`git fetch`, and starts the history at its head. A pull request of GitHub
works the same way, and this file calls both a merge request.

A URL names the service. A number is a pull request of GitHub if the remote
is on `github.com`, or on a host that has a `github` section in a config file.
Otherwise it is a merge request of GitLab. `!123` is always GitLab and `#123`
always GitHub. A shell needs the quotes in `gitj '#123'`.

### Access token

gitj needs a GitLab personal access token with the `api` scope. It reads the
token from the `GITLAB_TOKEN` environment variable, from
`$XDG_CONFIG_HOME/gitj/gitj.conf`, where `XDG_CONFIG_HOME` defaults to
`~/.config`, or from a `.gitj.conf` file in your home directory, in the
repository, or in the current directory. Each file overrides the ones before
it:

```
[gitlab "gitlab.example.com"]
    token = glpat-...
```

A `url` setting in the same section replaces `https://gitlab.example.com` as
the address of the API.

For GitHub, gitj needs a personal access token. A fine-grained token needs two
repository permissions on the repository of the pull request:

| Permission | Access | What gitj uses it for |
|---|---|---|
| Pull requests | Read and write | reading the pull request, its reviews and its comments, and writing comments, reviews and approvals |
| Contents | Read-only | asking GitHub for the commit where the pull request branched off |

GitHub adds the Metadata permission by itself. With read-only access to pull
requests, gitj shows a pull request but cannot comment. A classic token needs
the `repo` scope, or `public_repo` if the repository is public. gitj does not
use the token for `git fetch`, which runs with your own Git credentials.

gitj was tested with a token that had every permission on its repository, so
the table follows the permissions that GitHub names for each call and has not
been tried with a token that has only those two.

gitj reads the token from the `GITHUB_TOKEN` environment variable or from the
same files:

```
[github "github.com"]
    token = ghp_...
```

A section for another host makes gitj treat that host as a GitHub Enterprise
server, with its API at `https://github.example.com/api/v3`. A `url` setting
replaces that address, or `https://api.github.com`.

Keep the file out of version control. This repository's `.gitignore` lists it.

### What it shows

- Above the commits, the merge request has a row, and each earlier version of
  it has a row below that. GitLab records a version on every push. Selecting
  the merge request reviews its current version as a whole. Selecting an
  earlier version reviews that one.
- To compare two versions, right-click one, choose "Compare with…", and
  select the other, as for any two selections. A version can be compared with
  commits as well.
- In the graph, labels mark the head of each version and the base of the merge
  request. Commits outside the merge request are dimmed.
- The first tree entry shows the title, state, author, branches, approvals and
  description, and the comments that are on no line.
- Comment threads appear in a box under the line they are on. A resolved
  thread is one row until "show" opens it.

A thread shows in whatever diff is on screen, not only in the one it was
written on. If the diff was written on another version or on a single commit,
gitj finds where the line is now. Such a thread says where it was written,
says when the line has changed since, and has a "go there" link.

Tree rows count the comments on them:

| Mark | Counts |
|---|---|
| `●3` | 3 threads that wait to be resolved |
| `○2` | 2 of your comments that are not published yet |
| `✓4` | 4 resolved threads |
| `•1` | 1 comment that cannot be resolved, such as a general note |

### Writing comments

- Double-click a line, right-click it, or press `m` to comment on it. Select
  several lines first to comment on all of them.
- "Add to review" saves the comment as a draft that only you can see. "Post
  now" publishes it at once.
- "Submit review" in the header publishes all drafts, after asking. It can
  approve the merge request with them.
- A thread has links to reply, to resolve or reopen it, and to edit or delete
  your own comments.
- "Approve" in the header approves the merge request, after asking. Once you
  have approved, the button reads "Approved ✓" and takes the approval back.
- "Refresh", or the `r` or F5 key, reloads the merge request, along with the
  commits and refs on disk.

New comments go on the current version of the merge request, or on one of its
commits when that commit alone is selected. That is what GitLab accepts.

### GitHub

GitHub differs from GitLab in these ways, and gitj offers only what GitHub
has:

- GitHub records no versions. gitj shows the head before each force push as
  an earlier version.
- The drafts are the comments of your pending review, which the GitHub website
  shows too.
- GitHub publishes the comments of a review together. While you have drafts, a
  comment on a line and a reply have no "Post now", and "Approve" opens the
  choice that "Submit review" does.
- A comment on no line has no "Add to review", and it takes no reply. GitHub
  shows the summary of someone's review as such a comment. It can be edited
  but not deleted.
- A comment goes on the diff of the whole pull request. A single commit takes
  none. GitHub also refuses a line that its own diff does not show, which is
  any line further than three lines from a change.
- Taking an approval back dismisses your review, which needs write access to
  the repository.

## Config file

The files that hold the access token also set the side that each switch in a
panel header starts on:

```
[view]
    diff = combined
    long-lines = scroll
```

| Setting | Values, with the default first |
|---|---|
| `history` | `branches`, `merges only` |
| `compare` | `author's changes`, `all changes` |
| `files` | `changed`, `all` |
| `lines` | `changes`, `all lines` |
| `long-lines` | `wrap`, `scroll` |
| `diff` | `side by side`, `combined` |

The values are the labels of the switches. gitj refuses to start on a setting
or a value that it does not know. `gitj -h` prints this list.

The `[history]` section sets the number of commits that gitj loads, which is
50000 without it. The `-n` flag overrides the setting:

```
[history]
    commits = 200000
```

## Code layout

| Path | Holds |
|---|---|
| `main.go` | flags, startup, the review of a selection, keys |
| `history.go`, `tree.go`, `fileview.go` | the three panels |
| `threads.go`, `placement.go`, `review.go` | comment threads and merge requests |
| `rebase.go` | comparing versions without the rebase |
| `selection.go`, `menu.go`, `highlight.go`, `theme.go` | selection, the context menu, syntax colors, shared drawing |
| `internal/repo` | reading history, trees and files with go-git |
| `internal/graph` | the layout of the commit graph |
| `internal/diff` | line and word diffs, moved lines, three-way merge |
| `find.go` | the find box |
| `nav.go` | the results table, the definitions under the pointer, going back |
| `lsp.go` | which language server runs for a file, and what it is asked |
| `internal/nav` | finding text with `git grep` and definitions with tree-sitter |
| `internal/lsp` | the client of a language server |
| `internal/forge` | what a forge backend provides, and the config file |
| `internal/forge/gitlab` | the GitLab backend |
| `internal/forge/github` | the GitHub backend |
| `desktop`, `install.sh` | the desktop entry, the icon, and the script that installs them |
| `docs` | the screenshot in this file |
| `mockups` | the comparison of Gio, egui and GPUI that led to Gio |

A forge backend implements the `Forge` interface in `internal/forge` and
registers itself. It says what its service calls a review, and which ways to
comment the service lacks, so that gitj does not offer them. To add one, write a package like `internal/forge/gitlab` and
import it from a file like `forge_gitlab.go`.

## Tests

```
go test ./...
```

The tests of `internal/repo` and of `rebase.go` create repositories with the
`git` command.

The tests of `internal/diff` include generated ones. Some check that the rows
are well formed for random input: every line is in one row, the two ends of a
move name each other, and so on. Others make an edit whose right answer is
known, such as a function that moved with one line edited, and count the cases
that are shown otherwise. Each of those has a baseline in `baseline_test.go` and
fails when it finds more. The inputs are small and repetitive, so the counts
guard against regressions and do not say how often real diffs are wrong.

```
go test ./internal/diff -run TestTruth -truth.report -v   # show the wrong cases
go test ./internal/diff -run TestTruth -truth.seed 17     # one seed
go test ./internal/diff -fuzz FuzzEdits -fuzztime 1m      # look for new ones
```

The tests of `internal/lsp` ask each language server about a small project,
and skip a server that is not installed. Those of `typescript-language-server`
need a directory with TypeScript 5 or 6 in it:

```
GITJ_TEST_TYPESCRIPT_5=/path/to/node_modules
```

A command is in the table above only once its test has passed.

The GitLab backend has a test against a real merge request. It runs when these
are set:

```
GITLAB_TOKEN=...
GITJ_LIVE_MR=https://gitlab.example.com/group/project/-/merge_requests/123
GITJ_LIVE_REMOTE=git@gitlab.example.com:group/project.git
```

It writes drafts only, which nobody else can see, and deletes them. With
`GITJ_LIVE_PUBLISH=1` it also publishes comments, replies to them, resolves
them and deletes them. Other people can see those while the test runs.

The GitHub backend has the same test, for a pull request that adds two lines
in a row and removes one, on which you have no drafts:

```
GITHUB_TOKEN=...
GITJ_LIVE_PR=https://github.com/owner/project/pull/123
GITJ_LIVE_REMOTE=git@github.com:owner/project.git
```

`testdata/demo-repo.sh` creates a small repository with merged branches, edits
and moved code. `testdata/shot.sh` and `testdata/shot-wayland.sh` run gitj
under a virtual X11 or Wayland display and save a screenshot. The screenshot
at the top of this file is of the demo repository:

```
testdata/demo-repo.sh /tmp/demo
GITJ_FLAGS=-all testdata/shot.sh /tmp/demo docs/screenshot.png mousemove 74 408 click 1
```

## Limits

- Comment text is shown as plain text. Markdown is not rendered.
- GitLab and GitHub are the only forge backends.
- On GitHub, approving, approving with a submitted review, and taking an
  approval back have not run against GitHub itself, because GitHub lets nobody
  approve their own pull request and the test used one account.
- A file whose diff GitLab reports as too large cannot take comments.
- A file larger than 4 MB, or a binary file, is not shown.
- Without a language server, definitions outside of the repository, such as
  those of a standard library, are not found.
- A language server answers only for the commit whose files are on disk.
- A search for text lists the first 5000 lines with the word, and a search
  for definitions looks in the files of those lines.
- The find box does not search the rows of a merge request and its versions,
  and "Authors" does not search committers.
