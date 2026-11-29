package lsp

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRustInitOptionsRunNothingFromTheTree(t *testing.T) {
	t.Parallel()
	opts := rustInitOptions(Workspace{}, "")
	for _, path := range []string{"cargo.buildScripts.enable", "procMacro.enable", "checkOnSave"} {
		if v := lookupSection(opts, path); v != false {
			t.Errorf("%s = %v, want false", path, v)
		}
	}
}

func TestRustEnvKeepsBuildOutputInScratch(t *testing.T) {
	t.Parallel()
	ws := Workspace{Root: "/repo", Scratch: "/scratch/rust"}
	env := rustEnv(ws)
	want := "CARGO_TARGET_DIR=" + filepath.Join(ws.Scratch, "target")
	if len(env) == 0 || env[0] != want {
		t.Errorf("rustEnv = %v, want %q first", env, want)
	}
}

func TestCargoRegistrySrcFollowsCargoHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CARGO_HOME", home)
	if got := cargoRegistrySrc(); got != "" {
		t.Errorf("cargoRegistrySrc() = %q before the registry exists, want \"\"", got)
	}
	src := filepath.Join(home, "registry", "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := cargoRegistrySrc(); got != src {
		t.Errorf("cargoRegistrySrc() = %q, want %q", got, src)
	}
}
