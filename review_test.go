package main

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/jtolio/gitj/internal/forge"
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

func TestHistoryLimit(t *testing.T) {
	commits := forge.Config{"history": {"commits": "200"}}
	for _, test := range []struct {
		conf forge.Config
		flag int
		want int
	}{
		{forge.Config{}, 0, defaultLimit},
		{commits, 0, 200},
		{commits, 30, 30},
		{forge.Config{}, 30, 30},
	} {
		if got, err := historyLimit(test.conf, test.flag); err != nil || got != test.want {
			t.Errorf("%v with -n %d: got %d and %v, want %d", test.conf, test.flag, got, err, test.want)
		}
	}
	for _, history := range []map[string]string{{"commits": "many"}, {"commits": "0"}, {"comits": "200"}} {
		if _, err := historyLimit(forge.Config{"history": history}, 0); err == nil {
			t.Errorf("%v: no error", history)
		}
	}
	if _, err := historyLimit(forge.Config{}, -1); err == nil {
		t.Error("-n -1: no error")
	}
}

func TestSetView(t *testing.T) {
	a := new(App)
	if err := a.setView(forge.Config{"view": {"diff": "Combined", "history": "merges only"}}); err != nil {
		t.Fatal(err)
	}
	// Named settings apply, and the others keep the side they start on.
	if a.file.split || !a.history.collapsed || !a.file.wrap || !a.file.fold || !a.tree.changedOnly || !a.excludeRebase {
		t.Errorf("split %v, collapsed %v, wrap %v, fold %v, changedOnly %v, excludeRebase %v",
			a.file.split, a.history.collapsed, a.file.wrap, a.file.fold, a.tree.changedOnly, a.excludeRebase)
	}
	for _, view := range []map[string]string{{"diff": "unified"}, {"dif": "combined"}} {
		if err := a.setView(forge.Config{"view": view}); err == nil {
			t.Errorf("%v: no error", view)
		}
	}
}
