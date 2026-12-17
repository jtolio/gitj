package main

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestConfigPaths(t *testing.T) {
	home, xdg := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	rest := []string{filepath.Join(home, ".gitj.conf"), filepath.Join("repo", ".gitj.conf"), ".gitj.conf"}
	for _, test := range []struct{ env, want string }{
		{"", filepath.Join(home, ".config", "gitj", "gitj.conf")},
		{"relative", filepath.Join(home, ".config", "gitj", "gitj.conf")},
		{xdg, filepath.Join(xdg, "gitj", "gitj.conf")},
	} {
		t.Setenv("XDG_CONFIG_HOME", test.env)
		if got, want := configPaths("repo"), append([]string{test.want}, rest...); !slices.Equal(got, want) {
			t.Errorf("XDG_CONFIG_HOME=%q: got %q, want %q", test.env, got, want)
		}
	}
}
