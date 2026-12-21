//go:build !github_disabled

package main

// The GitHub backend registers itself when it is linked in. Building with
// the github_disabled tag leaves it out.
import _ "github.com/jtolio/gitj/internal/forge/github"
