package lsp

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// project writes files to a new directory and returns it.
func project(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	// A server may refuse a path with a symbolic link in it.
	dir, _ = filepath.EvalSymlinks(dir)
	for name, text := range files {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o700)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// show prints places in order, with paths relative to dir.
func show(dir string, locs []Location) string {
	var out []string
	for _, l := range locs {
		rel, _ := filepath.Rel(dir, l.Path)
		out = append(out, fmt.Sprintf("%s:%d:%d", rel, l.Line+1, l.Char+1))
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

// project is a small project in one language. Its file main has, at
// the position at, a call of a function or a method whose definition is
// in another file. Where the language has methods, another type has a
// method with the same name, which only the types tell apart.
type sample struct {
	command    []string // starts the server
	files      map[string]string
	main       string
	at         Location // of the name in the call
	definition string   // as show prints it
	references string
	hover      string // a part of what the server says about the name
	// modules names a directory with Node packages that the server
	// needs in the project. The environment variable of that name says
	// where it is, and the test is skipped without it.
	modules string
}

// none stands for the references of a server that does not list any.
const none = "none"

// samples holds a project for each server that gitj is tested with, by
// language and program. The README lists their commands.
var samples = map[string]sample{
	"go/gopls": {
		command: []string{"gopls"},
		files: map[string]string{
			"go.mod":  "module example.com/x\n\ngo 1.21\n",
			"a.go":    "package main\n\ntype A struct{}\n\n// Close closes a.\nfunc (A) Close() {}\n",
			"b.go":    "package main\n\ntype B struct{}\n\nfunc (B) Close() {}\n",
			"main.go": "package main\n\nfunc main() {\n\tvar a A\n\ta.Close()\n}\n",
		},
		main: "main.go", at: Location{Line: 4, Char: 3},
		definition: "a.go:6:10", references: "a.go:6:10 main.go:5:4", hover: "Close closes a.",
	},
	"cpp/clangd": {
		command: []string{"clangd"},
		files: map[string]string{
			"a.h":     "struct A {\n  // Close closes a.\n  void Close();\n};\nstruct B {\n  void Close();\n};\n",
			"main.cc": "#include \"a.h\"\nint main() {\n  A a;\n  a.Close();\n}\n",
		},
		main: "main.cc", at: Location{Line: 3, Char: 4},
		// Without an index of the project, clangd lists the uses in the
		// file that it was asked about.
		definition: "a.h:3:8", references: "main.cc:4:5", hover: "Close closes a.",
	},
	"c/clangd": {
		command: []string{"clangd"},
		files: map[string]string{
			"a.h":    "// close_a closes a.\nvoid close_a(void);\n",
			"main.c": "#include \"a.h\"\nint main(void) {\n  close_a();\n}\n",
		},
		main: "main.c", at: Location{Line: 2, Char: 2},
		definition: "a.h:2:6", references: "main.c:3:3", hover: "close_a closes a.",
	},
	"rust/rust-analyzer": {
		command: []string{"rust-analyzer"},
		files: map[string]string{
			"Cargo.toml":  "[package]\nname = \"x\"\nversion = \"0.1.0\"\nedition = \"2021\"\n",
			"src/a.rs":    "pub struct A;\npub struct B;\nimpl A {\n    /// Close closes a.\n    pub fn close(&self) {}\n}\nimpl B {\n    pub fn close(&self) {}\n}\n",
			"src/main.rs": "mod a;\nfn main() {\n    let a = a::A;\n    a.close();\n}\n",
		},
		main: "src/main.rs", at: Location{Line: 3, Char: 6},
		definition: "src/a.rs:5:12", references: "src/a.rs:5:12 src/main.rs:4:7", hover: "Close closes a.",
	},
	"python/pyright-langserver": {
		command: []string{"pyright-langserver", "--stdio"},
		files:   python, main: "main.py", at: Location{Line: 3, Char: 2},
		definition: "a.py:2:9", references: "a.py:2:9 main.py:4:3", hover: "Close closes a.",
	},
	"python/pylsp": {
		command: []string{"pylsp"},
		files:   python, main: "main.py", at: Location{Line: 3, Char: 2},
		definition: "a.py:2:9", references: "a.py:2:9 main.py:4:3", hover: "Close closes a.",
	},
	"javascript/typescript-language-server": {
		command: []string{"typescript-language-server", "--stdio"},
		files: map[string]string{
			"a.js":    "export class A {\n  /** Close closes a. */\n  close() {}\n}\nexport class B {\n  close() {}\n}\n",
			"main.js": "import { A } from './a.js';\nconst a = new A();\na.close();\n",
		},
		main: "main.js", at: Location{Line: 2, Char: 2},
		definition: "a.js:3:3", references: "a.js:3:3 main.js:3:3", hover: "Close closes a.",
		modules: "GITJ_TEST_TYPESCRIPT_5",
	},
	"javascript/tsc": {
		command: []string{"tsc", "--lsp", "--stdio"},
		files: map[string]string{
			"a.js":    "export class A {\n  /** Close closes a. */\n  close() {}\n}\nexport class B {\n  close() {}\n}\n",
			"main.js": "import { A } from './a.js';\nconst a = new A();\na.close();\n",
		},
		main: "main.js", at: Location{Line: 2, Char: 2},
		definition: "a.js:3:3", references: "a.js:3:3 main.js:3:3", hover: "Close closes a.",
	},
	"typescript/typescript-language-server": {
		command: []string{"typescript-language-server", "--stdio"},
		files: map[string]string{
			"a.ts":    "export class A {\n  /** Close closes a. */\n  close() {}\n}\nexport class B {\n  close() {}\n}\n",
			"main.ts": "import { A } from './a';\nconst a = new A();\na.close();\n",
		},
		main: "main.ts", at: Location{Line: 2, Char: 2},
		definition: "a.ts:3:3", references: "a.ts:3:3 main.ts:3:3", hover: "Close closes a.",
		modules: "GITJ_TEST_TYPESCRIPT_5",
	},
	"typescript/tsc": {
		command: []string{"tsc", "--lsp", "--stdio"},
		files: map[string]string{
			"a.ts":    "export class A {\n  /** Close closes a. */\n  close() {}\n}\nexport class B {\n  close() {}\n}\n",
			"main.ts": "import { A } from './a';\nconst a = new A();\na.close();\n",
		},
		main: "main.ts", at: Location{Line: 2, Char: 2},
		definition: "a.ts:3:3", references: "a.ts:3:3 main.ts:3:3", hover: "Close closes a.",
	},
	"tsx/typescript-language-server": {
		command: []string{"typescript-language-server", "--stdio"},
		files: map[string]string{
			"a.ts":     "export class A {\n  /** Close closes a. */\n  close() {}\n}\nexport class B {\n  close() {}\n}\n",
			"main.tsx": "import { A } from './a';\nconst a = new A();\na.close();\n",
		},
		main: "main.tsx", at: Location{Line: 2, Char: 2},
		definition: "a.ts:3:3", references: "a.ts:3:3 main.tsx:3:3", hover: "Close closes a.",
		modules: "GITJ_TEST_TYPESCRIPT_5",
	},
	"tsx/tsc": {
		command: []string{"tsc", "--lsp", "--stdio"},
		files: map[string]string{
			"a.ts":     "export class A {\n  /** Close closes a. */\n  close() {}\n}\nexport class B {\n  close() {}\n}\n",
			"main.tsx": "import { A } from './a';\nconst a = new A();\na.close();\n",
		},
		main: "main.tsx", at: Location{Line: 2, Char: 2},
		definition: "a.ts:3:3", references: "a.ts:3:3 main.tsx:3:3", hover: "Close closes a.",
	},
	"bash/bash-language-server": {
		command: []string{"bash-language-server", "start"},
		files: map[string]string{
			"a.sh":    "# close_a closes a.\nclose_a() {\n  :\n}\n",
			"main.sh": "#!/bin/bash\nsource ./a.sh\nclose_a\n",
		},
		main: "main.sh", at: Location{Line: 2, Char: 0},
		definition: "a.sh:2:1", references: "a.sh:2:1 main.sh:3:1", hover: "close_a closes a.",
	},
	"php/intelephense": {
		command: []string{"intelephense", "--stdio"},
		files: map[string]string{
			"a.php":    "<?php\nclass A {\n    /** Close closes a. */\n    public function close() {}\n}\nclass B {\n    public function close() {}\n}\n",
			"main.php": "<?php\nrequire 'a.php';\n$a = new A();\n$a->close();\n",
		},
		main: "main.php", at: Location{Line: 3, Char: 4},
		// intelephense counts the comment above a method as a part of it.
		definition: "a.php:3:5", references: "a.php:4:21 main.php:4:5", hover: "Close closes a.",
	},
	"ruby/ruby-lsp": {
		command: []string{"ruby-lsp"},
		files:   ruby, main: "main.rb", at: Location{Line: 3, Char: 2},
		// ruby-lsp lists the uses of every method with the name.
		definition: "a.rb:3:7", references: "a.rb:3:7 a.rb:8:7 main.rb:4:3", hover: "Close closes a.",
	},
	"ruby/solargraph": {
		command: []string{"solargraph", "stdio"},
		files:   ruby, main: "main.rb", at: Location{Line: 3, Char: 2},
		definition: "a.rb:3:3", references: "a.rb:3:7 main.rb:4:3", hover: "Close closes a.",
	},
	"swift/sourcekit-lsp": {
		command: []string{"sourcekit-lsp"},
		files: map[string]string{
			"Package.swift":        "// swift-tools-version:5.9\nimport PackageDescription\nlet package = Package(name: \"x\", targets: [.executableTarget(name: \"x\")])\n",
			"Sources/x/a.swift":    "struct A {\n    /// Close closes a.\n    func close() {}\n}\nstruct B {\n    func close() {}\n}\n",
			"Sources/x/main.swift": "let a = A()\na.close()\n",
		},
		main: "Sources/x/main.swift", at: Location{Line: 1, Char: 2},
		// Without an index, which a build of the project writes,
		// sourcekit-lsp lists no uses.
		definition: "Sources/x/a.swift:3:10", references: "", hover: "Close closes a.",
	},
	"lua/lua-language-server": {
		command: []string{"lua-language-server"},
		files: map[string]string{
			"a.lua":    "local A = {}\n--- Close closes a.\nfunction A.close() end\nreturn A\n",
			"main.lua": "local a = require('a')\na.close()\n",
		},
		main: "main.lua", at: Location{Line: 1, Char: 2},
		definition: "a.lua:3:12", references: "a.lua:3:12 main.lua:2:3", hover: "Close closes a.",
	},
	"zig/zls": {
		command: []string{"zls"},
		files: map[string]string{
			"a.zig":    "pub const A = struct {\n    /// Close closes a.\n    pub fn close(self: A) void {\n        _ = self;\n    }\n};\npub const B = struct {\n    pub fn close(self: B) void {\n        _ = self;\n    }\n};\n",
			"main.zig": "const m = @import(\"a.zig\");\npub fn main() void {\n    const a = m.A{};\n    a.close();\n}\n",
		},
		main: "main.zig", at: Location{Line: 3, Char: 6},
		definition: "a.zig:3:12", references: "a.zig:3:12 main.zig:4:7", hover: "Close closes a.",
	},
	"starlark/starpls": {
		command: []string{"starpls", "server"},
		files: map[string]string{
			"WORKSPACE": "",
			"BUILD":     "",
			"a.bzl":     "def close_a():\n    \"\"\"close_a closes a.\"\"\"\n    pass\n",
			"main.bzl":  "load(\":a.bzl\", \"close_a\")\n\ndef run():\n    close_a()\n",
		},
		main: "main.bzl", at: Location{Line: 3, Char: 4},
		// starpls lists no uses of a function that a file loads.
		definition: "a.bzl:1:5", references: "", hover: "close_a closes a.",
	},
	"dart/dart": {
		command: []string{"dart", "language-server"},
		files: map[string]string{
			"pubspec.yaml": "name: x\nenvironment:\n  sdk: ^3.0.0\n",
			"a.dart":       "class A {\n  /// Close closes a.\n  void close() {}\n}\n\nclass B {\n  void close() {}\n}\n",
			"main.dart":    "import 'a.dart';\n\nvoid main() {\n  final a = A();\n  a.close();\n}\n",
		},
		main: "main.dart", at: Location{Line: 4, Char: 4},
		definition: "a.dart:3:8", references: "a.dart:3:8 main.dart:5:5", hover: "Close closes a.",
	},
	"java/jdtls": {
		command: []string{"jdtls"},
		files: map[string]string{
			"A.java":    "public class A {\n    /** Close closes a. */\n    public void close() {}\n}\n",
			"B.java":    "public class B {\n    public void close() {}\n}\n",
			"Main.java": "public class Main {\n    public static void main(String[] args) {\n        A a = new A();\n        a.close();\n    }\n}\n",
		},
		main: "Main.java", at: Location{Line: 3, Char: 10},
		definition: "A.java:3:17", references: "A.java:3:17 Main.java:4:11", hover: "Close closes a.",
	},
}

var ruby = map[string]string{
	"a.rb":    "class A\n  # Close closes a.\n  def close\n  end\nend\n\nclass B\n  def close\n  end\nend\n",
	"main.rb": "require_relative 'a'\n\na = A.new\na.close\n",
}

var python = map[string]string{
	"a.py":    "class A:\n    def close(self):\n        \"\"\"Close closes a.\"\"\"\n\n\nclass B:\n    def close(self):\n        pass\n",
	"main.py": "from a import A\n\na = A()\na.close()\n",
}

// Every server is asked where a name is defined, where it is used and
// what it is, and again after the file has changed on disk. A server
// that is not installed is skipped.
func TestServers(t *testing.T) {
	tested := map[string]bool{}
	for name, c := range samples {
		language, _, _ := strings.Cut(name, "/")
		tested[language] = true
		id, command := Languages[language], c.command
		t.Run(name, func(t *testing.T) {
			if id == "" {
				t.Fatal("the language is not in Languages")
			}
			if _, err := exec.LookPath(command[0]); err != nil {
				t.Skip(err)
			}
			dir := project(t, c.files)
			if c.modules != "" {
				from := os.Getenv(c.modules)
				if from == "" {
					t.Skipf("%s is not set", c.modules)
				}
				if err := os.Symlink(from, filepath.Join(dir, "node_modules")); err != nil {
					t.Fatal(err)
				}
			}
			s, err := Start(dir, command)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			at := c.at
			at.Path = filepath.Join(dir, c.main)
			if err := s.Warm(ctx, at.Path, id); err != nil {
				t.Fatal(err)
			}
			defs, err := s.Definition(ctx, at, id)
			if got := show(dir, defs); err != nil || got != c.definition {
				t.Errorf("definition: got %s, %v, want %s", got, err, c.definition)
			}
			if !s.Can(Definitions) || !s.Can(Hovers) {
				t.Errorf("the server cannot answer: definitions %v, hovers %v", s.Can(Definitions), s.Can(Hovers))
			}
			// A server that does not list references is not asked to.
			if s.Can(References) != (c.references != none) {
				t.Errorf("the server lists references: %v, want %v", s.Can(References), c.references != none)
			}
			refs, err := s.References(ctx, at, id)
			if got := show(dir, refs); s.Can(References) && (err != nil || got != c.references) {
				t.Errorf("references: got %s, %v, want %s", got, err, c.references)
			}
			hover, err := s.Hover(ctx, at, id)
			if err != nil || !strings.Contains(hover, c.hover) {
				t.Errorf("hover: got %q, %v, want it to contain %q", hover, err, c.hover)
			}
			// A file that changes on disk is read again.
			text := strings.Replace(c.files[c.main], "\n", "\n\n", 1)
			if err := os.WriteFile(at.Path, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			at.Line++
			defs, err = s.Definition(ctx, at, id)
			if got := show(dir, defs); err != nil || got != c.definition {
				t.Errorf("definition after a change: got %s, %v, want %s", got, err, c.definition)
			}
		})
	}
	for language := range Languages {
		if !tested[language] {
			t.Errorf("%s has no server with a test", language)
		}
	}
}
