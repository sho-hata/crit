package lsp

import (
	"path/filepath"
	"strings"
)

// rubyEnv sets BUNDLE_GEMFILE, which makes exe/ruby-lsp skip its bundle
// setup: without it the server evaluates the tree's Gemfile, runs bundle
// install and writes .ruby-lsp/ into the tree.
func rubyEnv(ws Workspace) []string {
	return []string{"BUNDLE_GEMFILE=" + filepath.Join(ws.Scratch, "Gemfile")}
}

// rubyInitOptions keeps the server from running RuboCop, which loads the
// plugins a tree's .rubocop.yml requires.
func rubyInitOptions(Workspace, string) map[string]any {
	return map[string]any{"formatter": "none", "linters": []string{}}
}

const rubyEnvScript = `puts RbConfig::CONFIG["rubylibdir"]; puts Gem.path`

// rubyExtraRoots: the stdlib, and every gem directory, where ruby-lsp's
// own RBS signatures for core classes live.
func rubyExtraRoots(_ string, run Run) []PeekRoot {
	out, err := run("ruby", "-e", rubyEnvScript)
	if err != nil {
		return nil
	}
	var roots []PeekRoot
	for i, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		dir := strings.TrimSpace(line)
		if dir == "" || !isDir(dir) {
			continue
		}
		if i == 0 {
			roots = append(roots, PeekRoot{Path: dir, Label: "$RUBY_LIB"})
		} else {
			roots = append(roots, PeekRoot{Path: dir, Label: "$GEM_PATH", LocalEnv: true})
		}
	}
	if len(roots) == 0 {
		return nil
	}
	return roots
}
