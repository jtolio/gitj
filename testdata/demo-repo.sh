#!/bin/sh
# Creates a small repository with merged branches, an unmerged branch,
# edited lines, and code moved within a file and between files.
# Usage: demo-repo.sh <new directory>
set -e
mkdir -p "$1" && cd "$1"
git init -q -b main .
git config user.name "Demo Author"
git config user.email demo@example.com
n=0
commit() { n=$((n+1)); git add -A; GIT_AUTHOR_DATE="2026-12-01T10:00:$(printf %02d $n)Z" GIT_COMMITTER_DATE="2026-12-01T10:00:$(printf %02d $n)Z" git commit -q -m "$1"; }
merge() { n=$((n+1)); GIT_AUTHOR_DATE="2026-12-01T10:00:$(printf %02d $n)Z" GIT_COMMITTER_DATE="2026-12-01T10:00:$(printf %02d $n)Z" git merge -q --no-ff -m "$1" "$2"; }

mkdir -p cmd internal/retry internal/cache
cat > cmd/main.go <<'GO'
package main

import "fmt"

func main() {
	fmt.Println("hello")
}
GO
cat > internal/retry/policy.go <<'GO'
package retry

import "time"

// Policy describes how often and how long to retry.
//
// Policies are values and are safe to copy.
type Policy struct {
	MaxAttempts int
	Base time.Duration
}

// Default is the policy used when a caller passes none.
var Default = Policy{MaxAttempts: 5, Base: time.Second}

func clamp(d, max time.Duration) time.Duration {
	if d > max {
		return max
	}
	return d
}

// Next returns how long to wait before the given attempt.
func (p Policy) Next(attempt int) time.Duration {
	if attempt > p.MaxAttempts {
		return 0
	}
	d := p.Base << attempt
	return d
}

// Total returns the longest time the policy can spend waiting.
func (p Policy) Total() time.Duration {
	var sum time.Duration
	for i := 0; i < p.MaxAttempts; i++ {
		sum += p.Next(i)
	}
	return sum
}

func describe(p Policy) string {
	return "policy"
}
GO
cat > internal/cache/cache.go <<'GO'
package cache

type Cache struct {
	entries map[string][]byte
}

func (c *Cache) Get(key string) []byte {
	return c.entries[key]
}
GO
printf '# demo\n\nA demo repository.\n' > README.md
printf 'module demo\n\ngo 1.24\n' > go.mod
commit "initial commit"
echo "More text." >> README.md; commit "readme: add text"

git checkout -q -b tree-cache
cat >> internal/cache/cache.go <<'GO'

func (c *Cache) Put(key string, value []byte) {
	c.entries[key] = value
}
GO
commit "cache: add Put"
cat > internal/cache/tree.go <<'GO'
package cache

type Tree struct {
	lookups Cache
}
GO
commit "cache: memoize tree lookups"
git checkout -q main
echo "Even more text." >> README.md; commit "readme: more"
merge "Merge branch 'tree-cache'" tree-cache

git checkout -q -b wip-comments
printf 'package main\n\n// TODO: inline comments\n' > cmd/comments.go
commit "wip: inline comments"
git checkout -q main

git checkout -q -b retry-backoff
python3 - <<'PY'
import re
p='internal/retry/policy.go'; s=open(p).read()
s=s.replace("MaxAttempts int\n\tBase time.Duration","MaxAttempts uint\n\tBase, Cap time.Duration\n\tJitter float64")
open(p,'w').write(s)
PY
commit "retry: extract policy struct"
python3 - <<'PY'
p='internal/retry/policy.go'; s=open(p).read()
clamp='''func clamp(d, max time.Duration) time.Duration {
	if d > max {
		return max
	}
	return d
}

'''
s=s.replace(clamp,'')
s=s.replace('''	if attempt > p.MaxAttempts {
		return 0
	}
	d := p.Base << attempt
	return d
''','''	d := p.Base << uint(attempt)
	if d > p.Cap {
		d = p.Cap
	}
	return p.jitter(d)
''')
s=s.replace('func describe(p Policy) string {', clamp+'func describe(p Policy) string {')
open(p,'w').write(s)
PY
commit "retry: add jitter"
python3 - <<'PY'
p='internal/retry/policy.go'; s=open(p).read()
total='''// Total returns the longest time the policy can spend waiting.
func (p Policy) Total() time.Duration {
	var sum time.Duration
	for i := 0; i < p.MaxAttempts; i++ {
		sum += p.Next(i)
	}
	return sum
}

'''
s=s.replace(total,'')
open(p,'w').write(s)
open('internal/retry/total.go','w').write('package retry\n\nimport "time"\n\n'+total.rstrip()+'\n')
PY
git rm -q README.md 2>/dev/null; git mv go.mod go.mod.tmp && git mv go.mod.tmp go.mod
printf '\000\001binary' > logo.bin
commit "retry: move Total to its own file"
git checkout -q main
git checkout -q README.md 2>/dev/null || true
merge "Merge branch 'retry-backoff'" retry-backoff
git tag v0.3.0
