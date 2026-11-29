package lsp

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRubyEnvPointsBundlerAtTheScratch(t *testing.T) {
	t.Parallel()
	ws := Workspace{Root: "/repo", Scratch: "/scratch/ruby"}
	want := "BUNDLE_GEMFILE=" + filepath.Join(ws.Scratch, "Gemfile")
	if env := rubyEnv(ws); !slices.Contains(env, want) {
		t.Errorf("rubyEnv = %v, want %q", env, want)
	}
}

func TestRubyExtraRoots(t *testing.T) {
	t.Parallel()
	lib, gems, missing := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "gone")
	run := func(argv ...string) ([]byte, error) {
		return []byte(strings.Join([]string{lib, gems, missing}, "\n") + "\n"), nil
	}
	got := rubyExtraRoots("/repo", run)
	want := []PeekRoot{
		{Path: lib, Label: "$RUBY_LIB"},
		{Path: gems, Label: "$GEM_PATH", LocalEnv: true},
	}
	if !slices.Equal(got, want) {
		t.Errorf("rubyExtraRoots = %+v, want %+v", got, want)
	}

	failing := func(...string) ([]byte, error) { return nil, errors.New("no ruby") }
	if got := rubyExtraRoots("/repo", failing); got != nil {
		t.Errorf("rubyExtraRoots with no ruby = %+v, want nil", got)
	}
}
