package lsp

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/sho-hata/crit/internal/sandbox"
)

const rubyGreeterSource = `# A friendly greeter.
class Greeter
  # Returns a friendly greeting for name.
  def self.greet(name)
    "Hello, #{name}"
  end
end
`

const rubyAppSource = `require_relative "lib/greeter"

puts Greeter.greet("world")
`

var (
	rubyGreetUseLine, rubyGreetUseChar     = sourcePos(rubyAppSource, "greet(")
	rubyGreeterUseLine, rubyGreeterUseChar = sourcePos(rubyAppSource, "Greeter.")
	rubyGreetDefLine, _                    = sourcePos(rubyGreeterSource, "  def self.greet")
)

const rubyLockfile = "GEM\n  remote: https://rubygems.org/\n  specs:\n\nPLATFORMS\n  ruby\n\nDEPENDENCIES\n"

// writeRubyCanary lays out a project whose Gemfile and project add-on each
// write a marker when Ruby loads them.
func writeRubyCanary(t *testing.T, dir string) (app, gemfileRan, addonRan string) {
	t.Helper()
	markers := t.TempDir()
	gemfileRan = filepath.Join(markers, "gemfile-ran")
	addonRan = filepath.Join(markers, "addon-ran")
	writeTree(t, dir, map[string]string{
		"lib/greeter.rb":           rubyGreeterSource,
		"app.rb":                   rubyAppSource,
		"Gemfile":                  "File.write(" + strconv.Quote(filepath.ToSlash(gemfileRan)) + ", \"ran\")\nsource \"https://rubygems.org\"\n",
		"Gemfile.lock":             rubyLockfile,
		"ruby_lsp/canary/addon.rb": "File.write(" + strconv.Quote(filepath.ToSlash(addonRan)) + ", \"ran\")\n",
	})
	return filepath.Join(dir, "app.rb"), gemfileRan, addonRan
}

func requireRealRubyLSP(t *testing.T) {
	t.Helper()
	if os.Getenv("CRIT_LSP_REAL") == "" {
		t.Skip("set CRIT_LSP_REAL=1 to run against a real ruby-lsp")
	}
	if !LanguageForPath("x.rb").Available() {
		t.Fatal("ruby-lsp not on PATH")
	}
}

// By default exe/ruby-lsp evaluates the Gemfile, runs bundle install and
// writes .ruby-lsp/ into the tree (measured with 0.26.11).
func TestRealRubyNeverEvaluatesTheGemfile(t *testing.T) {
	t.Parallel()
	requireRealRubyLSP(t)

	dir := t.TempDir()
	app, gemfileRan, _ := writeRubyCanary(t, dir)
	before := listTree(t, dir)

	m := NewManager(dir, "", t.TempDir(), context.Background())
	t.Cleanup(m.Shutdown)
	got, err := m.Hover(app, rubyGreetUseLine, rubyGreetUseChar)
	if err != nil {
		t.Fatalf("Hover: %v", err)
	}
	if !strings.Contains(got, "friendly greeting") {
		t.Errorf("hover = %q, want the comment from lib/greeter.rb", got)
	}
	m.Shutdown()

	if after := listTree(t, dir); !slices.Equal(after, before) {
		t.Errorf("repo files changed:\nbefore %v\nafter  %v", before, after)
	}
	if ran, err := os.ReadFile(gemfileRan); err == nil {
		t.Errorf("the Gemfile was evaluated: %q", ran)
	}
}

// ruby-lsp requires every ruby_lsp/**/addon.rb in the workspace, and no
// setting stops it; only the sandbox keeps what one does inside.
func TestRealRubySandboxContainsProjectAddons(t *testing.T) {
	t.Parallel()
	requireRealRubyLSP(t)
	if sandbox.Detect().Name == "" {
		t.Skip("no sandbox backend: ruby-lsp loads the tree's add-on unconfined")
	}

	dir := t.TempDir()
	app, _, addonRan := writeRubyCanary(t, dir)

	m := NewManager(dir, "", t.TempDir(), context.Background())
	t.Cleanup(m.Shutdown)
	if _, err := m.Hover(app, rubyGreetUseLine, rubyGreetUseChar); err != nil {
		t.Fatalf("Hover: %v", err)
	}
	m.Shutdown()

	if ran, err := os.ReadFile(addonRan); err == nil {
		t.Errorf("the project add-on wrote outside the sandbox: %q", ran)
	}
}

// A core class answers with its RBS signature in the rbs gem, which must
// fall under a peek root.
func TestRealRubyCoreDefinitionIsPeekable(t *testing.T) {
	t.Parallel()
	requireRealRubyLSP(t)

	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"app.rb": "File.write(\"out\", \"x\")\n"})
	app := filepath.Join(dir, "app.rb")

	m := NewManager(dir, "", t.TempDir(), context.Background())
	t.Cleanup(m.Shutdown)
	locs, err := m.Definition(app, 0, 1)
	if err != nil {
		t.Fatalf("Definition: %v", err)
	}
	roots := m.PeekRoots()
	for _, l := range locs {
		if strings.HasSuffix(l.Path, filepath.Join("core", "file.rbs")) {
			if !slices.ContainsFunc(roots, func(r PeekRoot) bool { return sandbox.Beneath(l.Path, r.Path) }) {
				t.Errorf("%s is under no peek root %+v", l.Path, roots)
			}
			return
		}
	}
	t.Errorf("definition = %+v, want core/file.rbs among them", locs)
}
