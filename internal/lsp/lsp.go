// Package lsp asks a language server about the files of a directory.
//
// It speaks the Language Server Protocol over the standard input and
// output of a server that it starts, and covers what a reader of code
// asks: where a name is defined, where it is used, and what it is.
package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Location is a position in a file.
type Location struct {
	Path string // absolute
	// Line and Char count from 0. Char counts UTF-16 code units, as the
	// protocol does.
	Line, Char int
}

// Server is a running language server. Its methods can be called from
// several goroutines.
type Server struct {
	// Name is the name of the program, for messages.
	Name string

	cmd   *exec.Cmd
	in    io.WriteCloser
	write sync.Mutex // held while a message is written

	mu      sync.Mutex
	next    int
	pending map[int]chan reply
	// sent holds the text of each file that the server was given, by
	// path, with the version that the text has there.
	sent map[string]document
	err  error // set once the server is gone
	// working holds the tasks that the server says it is busy with, such
	// as reading the project, and worked is when it last said so.
	working map[string]bool
	worked  time.Time
	dir     string

	// warmed is closed once the server has read the project, or has
	// failed to, with the reason in warmErr.
	warm    sync.Once
	warmed  chan struct{}
	warmErr error
	// provides holds what the server says it can answer, by the name
	// that the protocol has for it, such as "referencesProvider".
	provides map[string]json.RawMessage
}

type document struct {
	text    string
	version int
}

type reply struct {
	result json.RawMessage
	err    error
}

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// Start runs a language server for the files below dir.
func Start(dir string, command []string) (*Server, error) {
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Dir = dir
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	s := &Server{Name: filepath.Base(command[0]), cmd: cmd, in: in, dir: dir,
		pending: map[int]chan reply{}, sent: map[string]document{},
		working: map[string]bool{}, warmed: make(chan struct{})}
	go s.read(bufio.NewReader(out))
	return s, nil
}

// Close stops the server.
func (s *Server) Close() {
	s.cmd.Process.Kill()
	s.cmd.Wait()
}

// Ready reports whether the server has read the project, so that it
// answers without a wait.
func (s *Server) Ready() bool {
	select {
	case <-s.warmed:
		return s.warmErr == nil
	default:
		return false
	}
}

// Alive reports whether the server is still running.
func (s *Server) Alive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err == nil
}

func (s *Server) send(m message) error {
	m.JSONRPC = "2.0"
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	s.write.Lock()
	defer s.write.Unlock()
	_, err = fmt.Fprintf(s.in, "Content-Length: %d\r\n\r\n%s", len(body), body)
	return err
}

// read handles what the server sends until it exits.
func (s *Server) read(r *bufio.Reader) {
	var err error
	for {
		length := 0
		for {
			var line string
			if line, err = r.ReadString('\n'); err != nil || strings.TrimSpace(line) == "" {
				break
			}
			if name, value, ok := strings.Cut(line, ":"); ok && strings.EqualFold(name, "Content-Length") {
				length, _ = strconv.Atoi(strings.TrimSpace(value))
			}
		}
		if err != nil {
			break
		}
		body := make([]byte, length)
		if _, err = io.ReadFull(r, body); err != nil {
			break
		}
		var m message
		if json.Unmarshal(body, &m) != nil {
			continue
		}
		switch {
		case m.Method != "" && m.ID != nil:
			// The server asks for something, such as settings. It gets
			// an empty answer, which stands for the defaults. A request
			// for settings wants one answer for each setting.
			result := json.RawMessage("null")
			var params struct {
				Items []json.RawMessage `json:"items"`
			}
			if m.Method == "workspace/configuration" && json.Unmarshal(m.Params, &params) == nil {
				result, _ = json.Marshal(make([]any, len(params.Items)))
			}
			s.send(message{ID: m.ID, Result: result})
		case m.Method == "$/progress":
			// The server reports the start and the end of a task.
			var params struct {
				Token json.RawMessage `json:"token"`
				Value struct {
					Kind string `json:"kind"`
				} `json:"value"`
			}
			if json.Unmarshal(m.Params, &params) == nil {
				s.mu.Lock()
				if s.worked = time.Now(); params.Value.Kind == "end" {
					delete(s.working, string(params.Token))
				} else {
					s.working[string(params.Token)] = true
				}
				s.mu.Unlock()
			}
		case m.ID != nil:
			id, _ := strconv.Atoi(string(m.ID))
			s.mu.Lock()
			ch := s.pending[id]
			delete(s.pending, id)
			s.mu.Unlock()
			if ch == nil {
				continue
			}
			if m.Error != nil {
				ch <- reply{err: fmt.Errorf("%s: %s", s.Name, m.Error.Message)}
			} else {
				ch <- reply{result: m.Result}
			}
		}
	}
	s.mu.Lock()
	s.err = fmt.Errorf("%s has exited", s.Name)
	for id, ch := range s.pending {
		ch <- reply{err: s.err}
		delete(s.pending, id)
	}
	s.mu.Unlock()
}

func (s *Server) notify(method string, params any) error {
	p, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return s.send(message{Method: method, Params: p})
}

// call sends a request and waits for its answer, which it stores in
// result unless that is nil.
func (s *Server) call(ctx context.Context, method string, params, result any) error {
	p, err := json.Marshal(params)
	if err != nil {
		return err
	}
	ch := make(chan reply, 1)
	s.mu.Lock()
	if s.err != nil {
		s.mu.Unlock()
		return s.err
	}
	s.next++
	id := s.next
	s.pending[id] = ch
	s.mu.Unlock()
	if err := s.send(message{ID: json.RawMessage(strconv.Itoa(id)), Method: method, Params: p}); err != nil {
		return err
	}
	select {
	case r := <-ch:
		if r.err != nil || result == nil || len(r.result) == 0 {
			return r.err
		}
		return json.Unmarshal(r.result, result)
	case <-ctx.Done():
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
		s.notify("$/cancelRequest", map[string]any{"id": id})
		return ctx.Err()
	}
}

func uri(path string) string { return (&url.URL{Scheme: "file", Path: path}).String() }

// quiet is how long a server has to report no task before it counts as
// done with reading the project, and maxWarm the longest that takes.
const (
	quiet   = 500 * time.Millisecond
	maxWarm = 10 * time.Minute
)

// Warm waits until the server has read the project that a file is in.
// The first call starts that. A server answers a question before then
// with nothing, or keeps it waiting.
func (s *Server) Warm(ctx context.Context, path, language string) error {
	s.warm.Do(func() {
		go func() {
			s.warmErr = s.prepare(path, language)
			close(s.warmed)
		}()
	})
	select {
	case <-s.warmed:
		return s.warmErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

// prepare introduces gitj to the server, gives it a file, and waits for it
// to answer a question about the file and to finish its tasks.
func (s *Server) prepare(path, language string) error {
	ctx, cancel := context.WithTimeout(context.Background(), maxWarm)
	defer cancel()
	if err := s.start(ctx); err != nil {
		return err
	}
	if err := s.sync(path, language); err != nil {
		return err
	}
	// What the server answers does not matter, only that it does.
	s.call(ctx, "textDocument/hover", map[string]any{
		"textDocument": map[string]any{"uri": uri(path)},
		"position":     map[string]any{"line": 0, "character": 0},
	}, nil)
	s.mu.Lock()
	s.worked = time.Now()
	s.mu.Unlock()
	for ctx.Err() == nil {
		s.mu.Lock()
		err, busy, idle := s.err, len(s.working) > 0, time.Since(s.worked)
		s.mu.Unlock()
		if err != nil || !busy && idle >= quiet {
			return err
		}
		time.Sleep(quiet / 10)
	}
	return nil
}

// start introduces gitj to the server.
func (s *Server) start(ctx context.Context) error {
	var result struct {
		Capabilities map[string]json.RawMessage `json:"capabilities"`
	}
	err := s.call(ctx, "initialize", map[string]any{
		"processId": os.Getpid(),
		"rootUri":   uri(s.dir),
		"workspaceFolders": []any{
			map[string]any{"uri": uri(s.dir), "name": filepath.Base(s.dir)},
		},
		"capabilities": map[string]any{
			"textDocument": map[string]any{
				"hover":      map[string]any{"contentFormat": []string{"plaintext", "markdown"}},
				"definition": map[string]any{},
				"references": map[string]any{},
			},
			"window": map[string]any{"workDoneProgress": true},
		},
	}, &result)
	if err != nil {
		return err
	}
	s.provides = result.Capabilities
	return s.notify("initialized", map[string]any{})
}

// The questions that a server may be able to answer.
const (
	Definitions = "definitionProvider"
	References  = "referencesProvider"
	Hovers      = "hoverProvider"
)

// Can reports whether the server, once it is ready, says that it can
// answer a kind of question.
func (s *Server) Can(question string) bool {
	if !s.Ready() {
		return false
	}
	provider := string(s.provides[question])
	return provider != "" && provider != "false" && provider != "null"
}

// sync gives the server the text of a file as it is on disk now. A
// server answers questions only about files that it was given.
func (s *Server) sync(path, language string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	text := string(data)
	s.mu.Lock()
	doc, known := s.sent[path]
	if known && doc.text == text {
		s.mu.Unlock()
		return nil
	}
	doc = document{text, doc.version + 1}
	s.sent[path] = doc
	s.mu.Unlock()
	if known {
		// Not every server takes a change of the whole text, so the
		// file is given anew.
		if err := s.notify("textDocument/didClose", map[string]any{"textDocument": map[string]any{"uri": uri(path)}}); err != nil {
			return err
		}
	}
	return s.notify("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{"uri": uri(path), "languageId": language, "version": doc.version, "text": text},
	})
}

// ask sends a request about a position in a file of the given language.
func (s *Server) ask(ctx context.Context, method string, at Location, language string, extra map[string]any, result any) error {
	if err := s.Warm(ctx, at.Path, language); err != nil {
		return err
	}
	if err := s.sync(at.Path, language); err != nil {
		return err
	}
	params := map[string]any{
		"textDocument": map[string]any{"uri": uri(at.Path)},
		"position":     map[string]any{"line": at.Line, "character": at.Char},
	}
	for k, v := range extra {
		params[k] = v
	}
	return s.call(ctx, method, params, result)
}

type position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

// location is a place in an answer, in either of the forms that the
// protocol has for it.
type location struct {
	URI   string `json:"uri"`
	Range struct {
		Start position `json:"start"`
	} `json:"range"`
	TargetURI            string `json:"targetUri"`
	TargetSelectionRange struct {
		Start position `json:"start"`
	} `json:"targetSelectionRange"`
}

// locations reads an answer that is one place, a list of places, or
// nothing.
func locations(raw json.RawMessage) ([]Location, error) {
	var list []location
	if len(raw) > 0 && raw[0] == '{' {
		list = make([]location, 1)
		if err := json.Unmarshal(raw, &list[0]); err != nil {
			return nil, err
		}
	} else if len(raw) > 0 && raw[0] == '[' {
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, err
		}
	}
	var out []Location
	for _, l := range list {
		target, start := l.URI, l.Range.Start
		if l.TargetURI != "" {
			target, start = l.TargetURI, l.TargetSelectionRange.Start
		}
		u, err := url.Parse(target)
		if err != nil || u.Scheme != "file" {
			continue // a place that is not a file cannot be shown
		}
		// Some servers name a place twice, with its path in two forms.
		if at := (Location{filepath.Clean(u.Path), start.Line, start.Character}); !slices.Contains(out, at) {
			out = append(out, at)
		}
	}
	return out, nil
}

// Definition returns where the name at a position is defined.
func (s *Server) Definition(ctx context.Context, at Location, language string) ([]Location, error) {
	var raw json.RawMessage
	if err := s.ask(ctx, "textDocument/definition", at, language, nil, &raw); err != nil {
		return nil, err
	}
	return locations(raw)
}

// References returns where the name at a position is used, and where it
// is declared.
func (s *Server) References(ctx context.Context, at Location, language string) ([]Location, error) {
	var raw json.RawMessage
	extra := map[string]any{"context": map[string]any{"includeDeclaration": true}}
	if err := s.ask(ctx, "textDocument/references", at, language, extra, &raw); err != nil {
		return nil, err
	}
	return locations(raw)
}

// Hover returns what the server says about the name at a position, as
// plain text or Markdown, or "".
func (s *Server) Hover(ctx context.Context, at Location, language string) (string, error) {
	var hover struct {
		Contents json.RawMessage `json:"contents"`
	}
	if err := s.ask(ctx, "textDocument/hover", at, language, nil, &hover); err != nil {
		return "", err
	}
	return contents(hover.Contents)
}

// contents reads the text of a hover, which is a string, an object with
// the text as its value, or a list of those.
func contents(raw json.RawMessage) (string, error) {
	switch {
	case len(raw) == 0:
		return "", nil
	case raw[0] == '"':
		var text string
		return text, json.Unmarshal(raw, &text)
	case raw[0] == '{':
		var marked struct {
			Value string `json:"value"`
		}
		return marked.Value, json.Unmarshal(raw, &marked)
	case raw[0] == '[':
		var parts []json.RawMessage
		if err := json.Unmarshal(raw, &parts); err != nil {
			return "", err
		}
		var texts []string
		for _, p := range parts {
			text, err := contents(p)
			if err != nil {
				return "", err
			}
			texts = append(texts, text)
		}
		return strings.Join(texts, "\n\n"), nil
	}
	return "", errors.New("unknown hover contents")
}

// Language says how to run a language server for a language.
type Language struct {
	ID string // the name of the language in the protocol
	// Commands start a server with its default settings. The first one
	// whose program is installed is used.
	Commands [][]string
}

// Languages holds the well-known servers by the name that the nav
// package has for a language. The tests of this package ask each of
// them about a small project, and a server is listed here only once it
// has passed.
var Languages = map[string]Language{
	"bash":       {"shellscript", [][]string{{"bash-language-server", "start"}}},
	"c":          {"c", [][]string{{"clangd"}}},
	"cpp":        {"cpp", [][]string{{"clangd"}}},
	"dart":       {"dart", [][]string{{"dart", "language-server"}}},
	"go":         {"go", [][]string{{"gopls"}}},
	"java":       {"java", [][]string{{"jdtls"}}},
	"javascript": {"javascript", typescript},
	"lua":        {"lua", [][]string{{"lua-language-server"}}},
	"php":        {"php", [][]string{{"intelephense", "--stdio"}}},
	"python":     {"python", [][]string{{"pyright-langserver", "--stdio"}, {"pylsp"}}},
	"ruby":       {"ruby", [][]string{{"ruby-lsp"}, {"solargraph", "stdio"}}},
	"rust":       {"rust", [][]string{{"rust-analyzer"}}},
	"starlark":   {"starlark", [][]string{{"starpls", "server"}}},
	"swift":      {"swift", [][]string{{"sourcekit-lsp"}}},
	"tsx":        {"typescriptreact", typescript},
	"typescript": {"typescript", typescript},
	"zig":        {"zig", [][]string{{"zls"}}},
}

// typescript-language-server works with the TypeScript of a project up
// to version 6. From version 7 on, the compiler is a server itself.
var typescript = [][]string{{"typescript-language-server", "--stdio"}, {"tsc", "--lsp", "--stdio"}}
