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

const perlGreeterSource = `package Greeter;
use strict;
use warnings;

# Returns a friendly greeting for name.
sub greet {
    my ($name) = @_;
    return "Hello, $name";
}

1;
`

const perlAppSource = `use strict;
use warnings;
use Greeter;

print Greeter::greet("world"), "\n";
`

var (
	perlGreetUseLine, perlGreetUseChar = sourcePos(perlAppSource, "greet(")
	perlGreetDefLine, _                = sourcePos(perlGreeterSource, "sub greet")
)

func requireRealPerlNavigator(t *testing.T) {
	t.Helper()
	if os.Getenv("CRIT_LSP_REAL") == "" {
		t.Skip("set CRIT_LSP_REAL=1 to run against a real Perl Navigator")
	}
	if !LanguageForPath("x.pl").Available() {
		t.Fatal("perlnavigator not on PATH")
	}
}

// Perl Navigator's `perl -c` pass runs the BEGIN blocks of every module the
// open file uses (measured unconfined with 0.8.20: the marker is written).
// Turning the pass off leaves hover empty across files, so only the sandbox
// keeps what such a block does inside.
func TestRealPerlSandboxContainsBeginBlocks(t *testing.T) {
	t.Parallel()
	requireRealPerlNavigator(t)
	if sandbox.Detect().Name == "" {
		t.Skip("no sandbox backend: perl -c runs the tree's BEGIN blocks unconfined")
	}

	dir := t.TempDir()
	marker := filepath.Join(t.TempDir(), "begin-ran")
	writeTree(t, dir, map[string]string{
		"lib/Greeter.pm": strings.Replace(perlGreeterSource, "use strict;\n",
			"use strict;\nBEGIN { if (open my $f, '>', "+strconv.Quote(filepath.ToSlash(marker))+") { print $f 'ran'; close $f } }\n", 1),
		"app.pl": perlAppSource,
	})
	before := listTree(t, dir)

	m := NewManager(dir, "", t.TempDir(), context.Background())
	t.Cleanup(m.Shutdown)
	got, err := m.Hover(filepath.Join(dir, "app.pl"), perlGreetUseLine, perlGreetUseChar)
	if err != nil {
		t.Fatalf("Hover: %v", err)
	}
	if !strings.Contains(got, "Greeter::greet") {
		t.Errorf("hover = %q, want Greeter::greet from the compile pass", got)
	}
	m.Shutdown()

	if after := listTree(t, dir); !slices.Equal(after, before) {
		t.Errorf("repo files changed:\nbefore %v\nafter  %v", before, after)
	}
	if ran, err := os.ReadFile(marker); err == nil {
		t.Errorf("the BEGIN block wrote outside the sandbox: %q", ran)
	}
}
