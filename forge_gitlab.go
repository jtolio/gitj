//go:build !gitlab_disabled

package main

// The GitLab backend registers itself when it is linked in. Building with
// the gitlab_disabled tag leaves it out.
import _ "gitj/internal/forge/gitlab"
