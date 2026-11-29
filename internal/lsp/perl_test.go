package lsp

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPerlConfigSettingsRunNoLinters(t *testing.T) {
	t.Parallel()
	settings := perlConfigSettings("/repo", "/repo/app.pl")
	for _, key := range []string{"perlcriticEnabled", "perltidyEnabled", "perlimportsLintEnabled", "perlimportsTidyEnabled"} {
		if v := lookupSection(settings, "perlnavigator."+key); v != false {
			t.Errorf("perlnavigator.%s = %v, want false", key, v)
		}
	}
	if v := lookupSection(settings, "perlnavigator.enableProgress"); v != true {
		t.Errorf("perlnavigator.enableProgress = %v, want true: WaitReady has nothing to wait on without it", v)
	}
}

func TestPerlExtraRoots(t *testing.T) {
	t.Parallel()
	a, b, missing := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "gone")
	run := func(...string) ([]byte, error) {
		return []byte(strings.Join([]string{a, missing, b}, "\n") + "\n"), nil
	}
	want := []PeekRoot{
		{Path: a, Label: "$PERL_INC", LocalEnv: true},
		{Path: b, Label: "$PERL_INC", LocalEnv: true},
	}
	if got := perlExtraRoots("/repo", run); !slices.Equal(got, want) {
		t.Errorf("perlExtraRoots = %+v, want %+v", got, want)
	}
	if got := perlExtraRoots("/repo", func(...string) ([]byte, error) { return nil, errors.New("no perl") }); got != nil {
		t.Errorf("perlExtraRoots with no perl = %+v, want nil", got)
	}
}
