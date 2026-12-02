package lsp

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// rustInitOptions turns off what rust-analyzer would otherwise run from the
// tree: build scripts, proc-macro expansion and cargo check on save.
func rustInitOptions(Workspace, string) map[string]any {
	return map[string]any{
		"cargo":        map[string]any{"buildScripts": map[string]any{"enable": false}},
		"procMacro":    map[string]any{"enable": false},
		"checkOnSave":  false,
		"cachePriming": map[string]any{"enable": false},
	}
}

// rustEnv points cargo's build output at the scratch, not <root>/target.
func rustEnv(ws Workspace) []string {
	return []string{"CARGO_TARGET_DIR=" + filepath.Join(ws.Scratch, "target"), "CARGO_NET_OFFLINE=true"}
}

// rustToolchain pins rustup to the toolchain the reviewer's default resolves
// to outside the tree. rustup's proxies (rust-analyzer, cargo, rustc) run in
// the tree and would follow its rust-toolchain.toml: a path there names a
// toolchain binary in the tree to exec, a channel not installed is
// downloaded, and std would come from a sysroot rustExtraRoots does not
// cover. RUSTUP_TOOLCHAIN outranks the file and accepts the sysroot path.
//
// rustup also installs a rust-analyzer proxy whether or not the toolchain
// has the component, which fails every start; --version fails the same way.
func rustToolchain(run Run) ([]string, error) {
	sysroot, err := rustSysroot(run)
	if err != nil {
		return nil, err
	}
	if _, err := run("rust-analyzer", "--version"); err != nil {
		return nil, fmt.Errorf("rust-analyzer --version: %w", err)
	}
	return []string{"RUSTUP_TOOLCHAIN=" + sysroot}, nil
}

func rustSysroot(run Run) (string, error) {
	out, err := run("rustc", "--print", "sysroot")
	if err != nil {
		return "", fmt.Errorf("rustc --print sysroot: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func rustExtraRoots(_ string, run Run) []PeekRoot {
	var roots []PeekRoot
	if sysroot, err := rustSysroot(run); err == nil {
		if src := filepath.Join(sysroot, "lib", "rustlib", "src", "rust", "library"); isDir(src) {
			roots = append(roots, PeekRoot{Path: src, Label: "$RUST_SRC"})
		}
	}
	if reg := cargoRegistrySrc(); reg != "" {
		roots = append(roots, PeekRoot{Path: reg, Label: "$CARGO_REGISTRY", LocalEnv: true})
	}
	if len(roots) == 0 {
		return nil
	}
	return roots
}

func cargoRegistrySrc() string {
	home := os.Getenv("CARGO_HOME")
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		home = filepath.Join(h, ".cargo")
	}
	if dir := filepath.Join(home, "registry", "src"); isDir(dir) {
		return dir
	}
	return ""
}
