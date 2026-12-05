package lsp

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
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

// An empty RUSTC_WRAPPER (or CARGO_BUILD_RUSTC_WRAPPER) overrides a
// build.rustc-wrapper from any .cargo/config.toml and means no wrapper.
func TestRustEnvEmptiesCargoWrappers(t *testing.T) {
	t.Parallel()
	env := rustEnv(Workspace{Root: "/repo", Scratch: "/scratch/rust"})
	for _, want := range []string{
		"RUSTC_WRAPPER=", "RUSTC_WORKSPACE_WRAPPER=",
		"CARGO_BUILD_RUSTC_WRAPPER=", "CARGO_BUILD_RUSTC_WORKSPACE_WRAPPER=",
	} {
		if !slices.Contains(env, want) {
			t.Errorf("rustEnv = %v, want %q", env, want)
		}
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

func TestRustToolchainPinsTheDefaultSysroot(t *testing.T) {
	t.Parallel()
	missing := errors.New("error: Unknown binary 'rust-analyzer' in official toolchain")
	for _, tc := range []struct {
		name    string
		failing string
		want    []string
	}{
		{name: "installed", want: []string{
			"RUSTUP_TOOLCHAIN=/rustup/toolchains/stable",
			"RUSTC=" + filepath.Join("/rustup/toolchains/stable", "bin", "rustc"),
		}},
		{name: "component missing", failing: "rust-analyzer"},
		{name: "no rustc", failing: "rustc"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			run := func(argv ...string) ([]byte, error) {
				if argv[0] == tc.failing {
					return nil, missing
				}
				return []byte("/rustup/toolchains/stable\n"), nil
			}
			env, err := rustToolchain(run)
			if tc.want == nil {
				if err == nil {
					t.Errorf("rustToolchain = %v, want an error", env)
				}
				return
			}
			if err != nil || !slices.Equal(env, tc.want) {
				t.Errorf("rustToolchain = %v, %v; want %v", env, err, tc.want)
			}
		})
	}
}
