package lsp

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// project writes files to a new directory and returns it.
func project(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func show(dir string, locs []Location) string {
	var out []string
	for _, l := range locs {
		rel, _ := filepath.Rel(dir, l.Path)
		out = append(out, fmt.Sprintf("%s:%d:%d", rel, l.Line+1, l.Char+1))
	}
	return strings.Join(out, " ")
}

// The servers are asked about a call of a method that has the name of
// a method of another type, which only the types tell apart.
func TestServers(t *testing.T) {
	for _, c := range []struct {
		command, language, file string
		files                   map[string]string
		at                      Location // of the call
		definition, references  string
		hover                   string
	}{
		{
			command: "gopls", language: "go", file: "main.go",
			files: map[string]string{
				"go.mod":  "module example.com/x\n\ngo 1.21\n",
				"a.go":    "package main\n\ntype A struct{}\n\n// Close closes a.\nfunc (A) Close() {}\n",
				"b.go":    "package main\n\ntype B struct{}\n\nfunc (B) Close() {}\n",
				"main.go": "package main\n\nfunc main() {\n\tvar a A\n\ta.Close()\n}\n",
			},
			at:         Location{Line: 4, Char: 3},
			definition: "a.go:6:10",
			references: "a.go:6:10 main.go:5:4",
			hover:      "Close closes a.",
		},
		{
			command: "clangd", language: "cpp", file: "main.cc",
			files: map[string]string{
				"a.h":     "struct A {\n  // Close closes a.\n  void Close();\n};\nstruct B {\n  void Close();\n};\n",
				"main.cc": "#include \"a.h\"\nint main() {\n  A a;\n  a.Close();\n}\n",
			},
			at:         Location{Line: 3, Char: 4},
			definition: "a.h:3:8",
			// Without an index of the project, clangd lists the uses in
			// the file that it was asked about.
			references: "main.cc:4:5",
			hover:      "Close closes a.",
		},
	} {
		t.Run(c.command, func(t *testing.T) {
			if _, err := exec.LookPath(c.command); err != nil {
				t.Skip(err)
			}
			dir := project(t, c.files)
			s, err := Start(dir, []string{c.command})
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			at := c.at
			at.Path = filepath.Join(dir, c.file)
			defs, err := s.Definition(ctx, at, c.language)
			if got := show(dir, defs); err != nil || got != c.definition {
				t.Errorf("definition: got %s, %v, want %s", got, err, c.definition)
			}
			refs, err := s.References(ctx, at, c.language)
			if got := show(dir, refs); err != nil || got != c.references {
				t.Errorf("references: got %s, %v, want %s", got, err, c.references)
			}
			hover, err := s.Hover(ctx, at, c.language)
			if err != nil || !strings.Contains(hover, c.hover) {
				t.Errorf("hover: got %q, %v, want it to contain %q", hover, err, c.hover)
			}
			// A file that changes on disk is read again.
			text := strings.Replace(c.files[c.file], "\n", "\n\n", 1)
			if err := os.WriteFile(at.Path, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			at.Line++
			defs, err = s.Definition(ctx, at, c.language)
			if got := show(dir, defs); err != nil || got != c.definition {
				t.Errorf("definition after a change: got %s, %v, want %s", got, err, c.definition)
			}
		})
	}
}
