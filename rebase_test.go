package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/jtolio/gitj/internal/diff"
	"github.com/jtolio/gitj/internal/repo"
)

// Two versions of a branch, the second rebased onto a newer base:
//
//	base1: a (5 lines), b, c
//	v1:    base1 + an edit of line 2 of a
//	base2: base1 + an edit of line 5 of a, an edit of b, a new file d
//	v2:    base2 + the edit of line 2 of a, a further edit of line 3, an edit of c
//
// Between the heads, a, b, c and d differ. Without the rebase, only the
// further edit of a and the edit of c remain.
func TestWithoutRebase(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command("sh", "-ec", `
git init -q -b main .
git config user.name T
git config user.email t@example.com
printf 'one\ntwo\nthree\nfour\nfive\n' > a
echo b > b
echo c > c
git add -A; git commit -q -m base1; git tag base1
sed -i 's/two/TWO/' a
git commit -q -am v1; git tag v1
git checkout -q base1
sed -i 's/five/FIVE/' a
echo changed > b
echo d > d
git add -A; git commit -q -m base2; git tag base2
sed -i 's/two/TWO/; s/three/THREE/' a
echo changed > c
git commit -q -am v2; git tag v2
`)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("script: %v\n%s", err, out)
	}
	r, err := repo.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	hash := func(rev string) repo.Hash {
		out, err := exec.Command("git", "-C", dir, "rev-parse", rev).Output()
		if err != nil {
			t.Fatal(err)
		}
		return repo.ParseHash(strings.TrimSpace(string(out)))
	}
	changes, err := r.Changes(hash("v1"), hash("v2"))
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 4 {
		t.Fatalf("%d files differ between the heads, want 4", len(changes))
	}
	kept, contents := withoutRebase(r, changes, hash("base1"), hash("base2"))
	diffs := computeDiffs(r, kept, contents)
	var got []string
	for i, c := range kept {
		for _, row := range diffs[i].Rows {
			if row.Kind != diff.Context && row.Old >= 0 {
				got = append(got, c.Path+" -"+diffs[i].Old[row.Old])
			}
			if row.Kind != diff.Context && row.New >= 0 {
				got = append(got, c.Path+" +"+diffs[i].New[row.New])
			}
		}
	}
	if s := strings.Join(got, ", "); s != "a -three, a +THREE, c -c, c +changed" {
		t.Errorf("without the rebase: %s", s)
	}
}
