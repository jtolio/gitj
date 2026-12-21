package forge

import "testing"

func TestSplitRemote(t *testing.T) {
	tests := []struct{ remote, host, path string }{
		{"git@gitlab.example.com:group/sub/project.git", "gitlab.example.com", "group/sub/project"},
		{"ssh://git@gitlab.example.com:2222/group/project.git", "gitlab.example.com", "group/project"},
		{"https://gitlab.example.com/group/project", "gitlab.example.com", "group/project"},
		{"/srv/git/project.git", "", ""}, // a local path has no host
	}
	for _, tt := range tests {
		if host, path := SplitRemote(tt.remote); host != tt.host || path != tt.path {
			t.Errorf("SplitRemote(%q) = %q, %q, want %q, %q", tt.remote, host, path, tt.host, tt.path)
		}
	}
}
