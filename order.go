package main

import (
	"strings"
	"unicode"
)

// Files of one directory are listed so that what defines things comes
// before what implements them, and tests come last. Files are grouped by
// subject, the name they share, and ordered within a subject by these
// gitj live test B: line one
// gitj live test B: line two
// gitj live test B: line three
	rankSchema      = iota // schemas and interface definitions
	rankDeclaration        // declarations, such as headers
	rankOther              // implementations, configuration and everything else
	rankTest               // tests of the subject
)

// extensionRanks ranks the extensions of files that define things.
// Every other extension has rankOther.
var extensionRanks = map[string]int{
	"proto": rankSchema, "capnp": rankSchema, "thrift": rankSchema,
	"fbs": rankSchema, "idl": rankSchema, "graphql": rankSchema,

	"h": rankDeclaration, "hh": rankDeclaration, "hpp": rankDeclaration, "hxx": rankDeclaration,
	"h++": rankDeclaration, "d.ts": rankDeclaration, "pyi": rankDeclaration, "mli": rankDeclaration,
}

// testSuffixes and testPrefixes mark the stem of a test file. What is
// left of the stem without them is the subject that the file tests.
var (
	testSuffixes = []string{"-test", "_test", "-tests", "_tests", "-spec", "_spec"}
	testPrefixes = []string{"test_", "test-"}
)

// fileOrder splits a file name into what it is ordered by: its subject,
// its rank, and its extension.
//
// The extension starts at the first dot that is not the first character,
// so that foo.d.ts has the subject foo and the extension d.ts.
func fileOrder(name string) (subject string, rank int, ext string) {
	subject = name
	if dot := strings.IndexByte(name[min(1, len(name)):], '.'); dot >= 0 {
		subject, ext = name[:dot+1], name[dot+2:]
	}
	last := ext[strings.LastIndexByte(ext, '.')+1:]
	rank = rankOther
	if r, ok := extensionRanks[ext]; ok {
		rank = r
	} else if r, ok := extensionRanks[last]; ok {
		rank = r // a generated header such as foo.pb.h is still a header
	}
	// A test is named in the extension, as in foo.test.ts, or in the
	// stem, as in foo_test.go, test_foo.py or FooTest.java.
	for _, part := range strings.Split(ext, ".") {
		if part == "test" || part == "spec" {
			return subject, rankTest, ext
		}
	}
	for _, suffix := range testSuffixes {
		if rest, ok := strings.CutSuffix(subject, suffix); ok && rest != "" {
			return rest, rankTest, ext
		}
	}
	for _, prefix := range testPrefixes {
		if rest, ok := strings.CutPrefix(subject, prefix); ok && rest != "" {
			return rest, rankTest, ext
		}
	}
	for _, suffix := range []string{"Tests", "Test"} {
		rest, ok := strings.CutSuffix(subject, suffix)
		if ok && rest != "" && unicode.IsLower(rune(rest[len(rest)-1])) {
			return rest, rankTest, ext
		}
	}
	return subject, rank, ext
}

// fileBefore reports whether the file named a is listed before the file
// named b in the same directory.
func fileBefore(a, b string) bool {
	sa, ra, ea := fileOrder(a)
	sb, rb, eb := fileOrder(b)
	switch {
	case sa != sb:
		return sa < sb
	case ra != rb:
		return ra < rb
	case ea != eb:
		return ea < eb
	}
	return a < b
}
