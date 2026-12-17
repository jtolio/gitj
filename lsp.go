package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/jtolio/gitj/internal/diff"
	"github.com/jtolio/gitj/internal/forge"
	"github.com/jtolio/gitj/internal/lsp"
	"github.com/jtolio/gitj/internal/nav"
)

// languageServer says how to run a language server for a language.
type languageServer struct {
	id string // the name of the language in the protocol
	// commands start a server with its default settings. The first one
	// whose program is installed is used.
	commands [][]string
}

// languageServers holds the well-known servers by the name that the nav
// package has for a language.
var languageServers = map[string]languageServer{
	"bash":       {"shellscript", [][]string{{"bash-language-server", "start"}}},
	"c":          {"c", [][]string{{"clangd"}}},
	"c_sharp":    {"csharp", [][]string{{"csharp-ls"}}},
	"cpp":        {"cpp", [][]string{{"clangd"}}},
	"dart":       {"dart", [][]string{{"dart", "language-server"}}},
	"elixir":     {"elixir", [][]string{{"elixir-ls"}}},
	"go":         {"go", [][]string{{"gopls"}}},
	"java":       {"java", [][]string{{"jdtls"}}},
	"javascript": {"javascript", [][]string{{"typescript-language-server", "--stdio"}}},
	"kotlin":     {"kotlin", [][]string{{"kotlin-language-server"}}},
	"lua":        {"lua", [][]string{{"lua-language-server"}}},
	"php":        {"php", [][]string{{"intelephense", "--stdio"}}},
	"python":     {"python", [][]string{{"pyright-langserver", "--stdio"}, {"pylsp"}}},
	"ruby":       {"ruby", [][]string{{"ruby-lsp"}, {"solargraph", "stdio"}}},
	"rust":       {"rust", [][]string{{"rust-analyzer"}}},
	"scala":      {"scala", [][]string{{"metals"}}},
	"starlark":   {"starlark", [][]string{{"starpls", "server"}}},
	"swift":      {"swift", [][]string{{"sourcekit-lsp"}}},
	"tsx":        {"typescriptreact", [][]string{{"typescript-language-server", "--stdio"}}},
	"typescript": {"typescript", [][]string{{"typescript-language-server", "--stdio"}}},
	"zig":        {"zig", [][]string{{"zls"}}},
}

// serverSet holds the language servers of this run.
type serverSet struct {
	mu sync.Mutex
	// commands holds the command for each language that was asked for,
	// or nil for a language without an installed server.
	commands map[string][]string
	// configured holds the commands that the config file sets, by
	// language. An empty one turns the server of a language off.
	configured map[string][]string
	running    map[string]*lsp.Server // by command and directory
	warming    map[string]bool        // servers that are being started
}

var servers = serverSet{commands: map[string][]string{}, running: map[string]*lsp.Server{}, warming: map[string]bool{}}

// configure takes the [lsp "language"] sections of the config file. The
// command of a section replaces the default one, and an empty command
// turns the server off.
func (s *serverSet) configure(conf forge.Config) error {
	s.configured = map[string][]string{}
	for section, settings := range conf {
		language, ok := strings.CutPrefix(section, "lsp ")
		if !ok {
			continue
		}
		language = strings.Trim(language, `"`)
		if _, known := languageServers[language]; !known {
			return fmt.Errorf("config file: [%s] names no language that gitj knows, see gitj -h", section)
		}
		for name, value := range settings {
			if name != "command" {
				return fmt.Errorf("config file: [%s] has no setting %q, see gitj -h", section, name)
			}
			s.configured[language] = strings.Fields(value)
		}
	}
	return nil
}

// command returns the command that starts the server of a language, or
// nil when there is none to run.
func (s *serverSet) command(language string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if command, ok := s.commands[language]; ok {
		return command
	}
	candidates := languageServers[language].commands
	if command, ok := s.configured[language]; ok {
		candidates = [][]string{command}
	}
	var found []string
	for _, c := range candidates {
		if len(c) > 0 && found == nil {
			if _, err := exec.LookPath(c[0]); err == nil {
				found = c
			}
		}
	}
	s.commands[language] = found
	return found
}

func serverKey(command []string, dir string) string { return strings.Join(command, " ") + "\x00" + dir }

// ready reports whether the server for a command in a directory runs
// and has read its project, so that it answers without a wait.
func (s *serverSet) ready(command []string, dir string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	srv := s.running[serverKey(command, dir)]
	return srv != nil && srv.Alive() && srv.Ready()
}

// server returns the running server for a command in a directory, and
// starts it first if need be.
func (s *serverSet) server(command []string, dir string) (*lsp.Server, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := serverKey(command, dir)
	if srv := s.running[key]; srv != nil && srv.Alive() {
		return srv, nil
	}
	srv, err := lsp.Start(dir, command)
	if err != nil {
		return nil, err
	}
	s.running[key] = srv
	return srv, nil
}

// stop ends every server.
func (s *serverSet) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, srv := range s.running {
		srv.Close()
	}
}

// lspHelp lists the servers for gitj -h.
func lspHelp() string {
	var b strings.Builder
	for _, language := range slices.Sorted(func(yield func(string) bool) {
		for l := range languageServers {
			if !yield(l) {
				return
			}
		}
	}) {
		var commands []string
		for _, c := range languageServers[language].commands {
			commands = append(commands, strings.Join(c, " "))
		}
		fmt.Fprintf(&b, "    %-12s%s\n", language, strings.Join(commands, ", or "))
	}
	return b.String()
}

// precise is a question about a name that a language server can answer:
// the name is in a file on disk that is the file of the review.
type precise struct {
	symbol
	dir      string // of the checked out files
	file     string // absolute path of the file
	language string // in the protocol
	command  []string
}

// name returns the name of the server, for the labels of what it offers.
func (p precise) name() string { return filepath.Base(p.command[0]) }

// precise reports whether a language server can be asked about a name,
// and how. It can for the new side of a review whose files are the ones
// checked out, in a language whose server is installed.
func (a *App) precise(s symbol) (precise, bool) {
	if a.rev == nil || a.rev.dir == "" || s.old {
		return precise{}, false
	}
	language := nav.Language(s.path)
	command := servers.command(language)
	if command == nil {
		return precise{}, false
	}
	file := s.path
	if !filepath.IsAbs(file) {
		file = filepath.Join(a.rev.dir, file)
	}
	return precise{s, a.rev.dir, file, languageServers[language].id, command}, true
}

// ask starts the server if need be and finds the position of the name
// as the protocol counts it. The symbol counts bytes of the line with its
// tabs expanded, and the protocol UTF-16 units of the line as it is.
func (p precise) ask() (*lsp.Server, lsp.Location, error) {
	at := lsp.Location{Path: p.file, Line: p.line}
	data, err := os.ReadFile(p.file)
	if err != nil {
		return nil, at, err
	}
	lines := strings.Split(string(data), "\n")
	if p.line >= len(lines) {
		return nil, at, fmt.Errorf("%s has changed on disk, refresh to read it again", p.path)
	}
	col, expanded := 0, 0 // characters and bytes of the expanded line so far
	for _, r := range lines[p.line] {
		if expanded >= p.col {
			break
		}
		if r == '\t' {
			n := diff.TabWidth - col%diff.TabWidth
			col, expanded = col+n, expanded+n
			at.Char++
			continue
		}
		col, expanded = col+1, expanded+utf8.RuneLen(r)
		at.Char += utf16.RuneLen(r)
	}
	srv, err := servers.server(p.command, p.dir)
	return srv, at, err
}

// results turns the places of an answer into rows for the results panel.
// A file of the review has its path there, and any other file its
// absolute path.
func (p precise) results(locs []lsp.Location) []nav.Result {
	files := map[string][]string{}
	var out []nav.Result
	for _, l := range locs {
		lines, ok := files[l.Path]
		if !ok {
			data, _ := os.ReadFile(l.Path)
			lines = diff.Lines(string(data))
			files[l.Path] = lines
		}
		r := nav.Result{Path: l.Path, Line: l.Line}
		if rel, err := filepath.Rel(p.dir, l.Path); err == nil && filepath.IsLocal(rel) {
			r.Path = filepath.ToSlash(rel)
		}
		if l.Line < len(lines) {
			r.Text = lines[l.Line]
		}
		out = append(out, r)
	}
	return out
}

// ready reports whether the server answers without a wait.
func (p precise) ready() bool { return servers.ready(p.command, p.dir) }

// warm starts the language server for the open file, if there is one
// and it does not run yet, so that it has read the project by the time
// it is asked. The history header says so meanwhile.
func (a *App) warm() {
	f := &a.file
	path := f.path
	if f.changed {
		path = f.newPath
	}
	p, ok := a.precise(symbol{path: path})
	if !ok || f.info || p.ready() {
		return
	}
	key := serverKey(p.command, p.dir)
	servers.mu.Lock()
	warming := servers.warming[key]
	servers.warming[key] = true
	servers.mu.Unlock()
	if warming {
		return
	}
	status := "starting " + p.name() + "…"
	a.status = status
	go func() {
		srv, err := servers.server(p.command, p.dir)
		if err == nil {
			err = srv.Warm(context.Background(), p.file, p.language)
		}
		servers.mu.Lock()
		delete(servers.warming, key)
		servers.mu.Unlock()
		a.apply <- func() {
			if a.status == status {
				a.status = ""
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "gitj: %s: %v\n", p.name(), err)
			}
		}
		a.win.Invalidate()
	}()
}

// working shows in the history header that a server is being asked,
// until done is called.
func (a *App) working(p precise) (done func()) {
	status := "asking " + p.name() + "…"
	a.status = status
	return func() {
		if a.status == status {
			a.status = ""
		}
	}
}

// goToDefinition asks the language server where a name is defined, and
// goes there. Several places are listed.
func (a *App) goToDefinition(p precise) {
	ctx, post := a.start(&a.nav.search)
	done := a.working(p)
	title := fmt.Sprintf("Definition of %s, from %s", p.word, p.name())
	go func() {
		srv, at, err := p.ask()
		var locs []lsp.Location
		if err == nil {
			locs, err = srv.Definition(ctx, at, p.language)
		}
		rows := p.results(locs)
		post(func() {
			done()
			switch {
			case err != nil:
				a.failed(title, err)
			case len(rows) == 1:
				a.goTo(rows[0], false)
			default:
				a.showResults(title, rows, false, false)
			}
		})
	}()
}

// findReferences asks the language server where a name is used.
func (a *App) findReferences(p precise) {
	ctx, post := a.start(&a.nav.search)
	done := a.working(p)
	title := fmt.Sprintf("References to %s, from %s", p.word, p.name())
	go func() {
		srv, at, err := p.ask()
		var locs []lsp.Location
		if err == nil {
			locs, err = srv.References(ctx, at, p.language)
		}
		rows := p.results(locs)
		post(func() {
			done()
			if err != nil {
				a.failed(title, err)
				return
			}
			a.showResults(title, rows, false, false)
		})
	}()
}

// hover asks the language server what a name is, and returns its answer
// as lines under the name of the server, or nil without an answer.
func (p precise) hover(ctx context.Context) []string {
	srv, at, err := p.ask()
	if err != nil {
		return nil
	}
	text, err := srv.Hover(ctx, at, p.language)
	if err != nil || strings.TrimSpace(text) == "" {
		return nil
	}
	lines := []string{p.name()}
	for _, l := range diff.Lines(strings.TrimSpace(text)) {
		// The answer may be Markdown, whose code fences say nothing.
		if !strings.HasPrefix(strings.TrimSpace(l), "```") {
			lines = append(lines, l)
		}
	}
	return lines
}
