package main

import (
	"sort"
	"strings"
	"testing"
)

func TestFileOrder(t *testing.T) {
	tests := []struct {
		name    string
		subject string
		rank    int
		ext     string
	}{
		{"colo-rpc.capnp", "colo-rpc", rankSchema, "capnp"},
		{"colo-rpc.h", "colo-rpc", rankDeclaration, "h"},
		{"colo-rpc.c++", "colo-rpc", rankOther, "c++"},
		{"colo-rpc-test.c++", "colo-rpc", rankTest, "c++"},
		{"index.d.ts", "index", rankDeclaration, "d.ts"},
		{"index.test.ts", "index", rankTest, "test.ts"},
		{"service.pb.h", "service", rankDeclaration, "pb.h"},
		{"repo_test.go", "repo", rankTest, "go"},
		{"test_parser.py", "parser", rankTest, "py"},
		{"ParserTest.java", "Parser", rankTest, "java"},
		{"Latest.java", "Latest", rankOther, "java"}, // not a test of "La"
		{"test.go", "test", rankOther, "go"},         // a file named test is not a test of nothing
		{"Makefile", "Makefile", rankOther, ""},
		{".gitignore", ".gitignore", rankOther, ""},
		{".eslintrc.json", ".eslintrc", rankOther, "json"},
		{"BUILD.bazel", "BUILD", rankOther, "bazel"},
	}
	for _, tt := range tests {
		subject, rank, ext := fileOrder(tt.name)
		if subject != tt.subject || rank != tt.rank || ext != tt.ext {
			t.Errorf("fileOrder(%q) = %q, %d, %q, want %q, %d, %q", tt.name, subject, rank, ext, tt.subject, tt.rank, tt.ext)
		}
	}
}

func TestFileBefore(t *testing.T) {
	// The files of each subject go schema, declaration, the rest, tests.
	want := "BUILD.bazel api.proto api.h api.cc api.go api_test.go api_extra.go " +
		"zlib.capnp zlib.h zlib.c++ zlib.rs zlib-test.c++ zlib_stream.rs"
	names := strings.Fields(want)
	shuffled := append([]string{}, names...)
	sort.Strings(shuffled) // plain name order, which differs from the wanted one
	sort.SliceStable(shuffled, func(i, j int) bool { return fileBefore(shuffled[i], shuffled[j]) })
	if got := strings.Join(shuffled, " "); got != want {
		t.Errorf("order:\n got %s\nwant %s", got, want)
	}
}
