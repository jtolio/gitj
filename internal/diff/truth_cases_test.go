package diff

import "testing"

// These are the smallest inputs found for the wrong results that the
// generated tests report. Each expects what a reader of the diff expects,
// and fails for as long as the result is wrong.

const totalFn = "func total(values []int, scale int) int {\n    sum := startAll(values)\n    total := computeTotal(values, scale)\n    return finish(sum, total)\n}\n"

// A function moves from file b to file c. Another file deletes one line
// that equals a line of the function. When that file comes first in the
// call, its line claims the line of the function in c, and the line of
// the function in b counts as deleted.
func TestCaseDeletedLineElsewhereClaimsMovedLine(t *testing.T) {
	a := &File{Old: Lines("keep\n    total := computeTotal(values, scale)\nrest\n"), New: Lines("keep\nrest\n")}
	b := &File{Old: Lines("package b\n\n" + totalFn), New: Lines("package b\n")}
	c := &File{Old: Lines("package c\n"), New: Lines("package c\n\n" + totalFn)}
	diffFiles([]*File{a, b, c})
	check(t, a, `
  keep
-     total := computeTotal(values, scale)
  rest
`)
	check(t, b, `
  package b
<  @2:1
< func total(values []int, scale int) int { @2:2
<     sum := startAll(values) @2:3
<     total := computeTotal(values, scale) @2:4
<     return finish(sum, total) @2:5
< } @2:6
`)
	check(t, c, `
  package c
>  @1:1
> func total(values []int, scale int) int { @1:2
>     sum := startAll(values) @1:3
>     total := computeTotal(values, scale) @1:4
>     return finish(sum, total) @1:5
> } @1:6
`)
}

// The same with the deleted line in the file that the function leaves,
// above the function.
func TestCaseDeletedLineAboveClaimsMovedLine(t *testing.T) {
	b := &File{
		Old: Lines("package b\n\nfunc first() {\n    total := computeTotal(values, scale)\n    other()\n}\n\n" + totalFn),
		New: Lines("package b\n\nfunc first() {\n    other()\n}\n"),
	}
	c := &File{Old: Lines("package c\n"), New: Lines("package c\n\n" + totalFn)}
	diffFiles([]*File{b, c})
	check(t, b, `
  package b

  func first() {
-     total := computeTotal(values, scale)
      other()
  }
<  @1:1
< func total(values []int, scale int) int { @1:2
<     sum := startAll(values) @1:3
<     total := computeTotal(values, scale) @1:4
<     return finish(sum, total) @1:5
< } @1:6
`)
}

// A function moves to another file with its first and its third line
// edited. The second line is a moved block of one line, which pairMoved
// does not look beside, so the first line counts as deleted and inserted.
func TestCaseEditedLineBesideSingleMovedLine(t *testing.T) {
	knownWrong(t, "cases")
	old := "func total(values []int, scale int) int {\n    sum := startAll(values, scale)\n    count := length(values, scale)\n    return finish(sum, count)\n}\n"
	new := "func total(values []int, factor int) int {\n    sum := startAll(values, scale)\n    count := length(values, factor)\n    return finish(sum, count)\n}\n"
	a := &File{Old: Lines("package a\n\n" + old), New: Lines("package a\n")}
	b := &File{Old: Lines("package b\n"), New: Lines("package b\n\n" + new)}
	diffFiles([]*File{a, b})
	check(t, a, `
  package a
<  @1:1
< func total(values []int, [scale] int) int { @1:2
<     sum := startAll(values, scale) @1:3
<     count := length(values, [scale]) @1:4
<     return finish(sum, count) @1:5
< } @1:6
`)
	check(t, b, `
  package b
>  @0:1
> func total(values []int, [factor] int) int { @0:2
>     sum := startAll(values, scale) @0:3
>     count := length(values, [factor]) @0:4
>     return finish(sum, count) @0:5
> } @0:6
`)
}

// A function moves to another file, and a new function is written where
// it was. The line diff aligns the lines that both functions have, such
// as "return nil", and the move stops at them.
func TestCaseMovedFunctionReplacedByAnother(t *testing.T) {
	load := "func load(path string) error {\n    data := readAll(path)\n    if data == nil {\n        return nil\n    }\n    store(data, path)\n    return nil\n}\n"
	chk := "func check(name string) error {\n    if name == \"\" {\n        return nil\n    }\n    report(name)\n    return nil\n}\n"
	a := &File{Old: Lines("package a\n\n" + load + "\nfunc last() {}\n"), New: Lines("package a\n\n" + chk + "\nfunc last() {}\n")}
	b := &File{Old: Lines("package b\n"), New: Lines("package b\n\n" + load)}
	diffFiles([]*File{a, b})
	check(t, a, `
  package a

< func load(path string) error { @1:2
<     data := readAll(path) @1:3
<     if data == nil { @1:4
<         return nil @1:5
<     } @1:6
<     store(data, path) @1:7
<     return nil @1:8
< } @1:9
+ func check(name string) error {
+     if name == "" {
+         return nil
+     }
+     report(name)
+     return nil
+ }

  func last() {}
`)
	check(t, b, `
  package b
+
> func load(path string) error { @0:2
>     data := readAll(path) @0:3
>     if data == nil { @0:4
>         return nil @0:5
>     } @0:6
>     store(data, path) @0:7
>     return nil @0:8
> } @0:9
`)
}

// Two log calls that share nothing but the call itself count as one
// edited line, which splits the new block around it. The marks cover the
// whole indentation of both lines, with the four spaces that they share.
func TestCaseUnrelatedCallsPair(t *testing.T) {
	knownWrong(t, "cases")
	f := &File{
		Old: Lines("start\n    defer user.Close()\n    log.Printf(\"drain event: %v\", cursor)\nend\n"),
		New: Lines("start\n    if cache > limit {\n        index := alignBuffer(policy, cursor)\n        log.Printf(\"align policy: %v\", record)\n        bucket.Reset(packet)\n    }\n    block := resetServer(batch, frame)\nend\n"),
	}
	diffFiles([]*File{f})
	check(t, f, `
  start
-     defer user.Close()
-     log.Printf("drain event: %v", cursor)
+     if cache > limit {
+         index := alignBuffer(policy, cursor)
+         log.Printf("align policy: %v", record)
+         bucket.Reset(packet)
+     }
+     block := resetServer(batch, frame)
  end
`)
}
