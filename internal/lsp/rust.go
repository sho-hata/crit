package lsp

import (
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

func rustExtraRoots(_ string, run Run) []PeekRoot {
	var roots []PeekRoot
	if out, err := run("rustc", "--print", "sysroot"); err == nil {
		if src := filepath.Join(strings.TrimSpace(string(out)), "lib", "rustlib", "src", "rust", "library"); isDir(src) {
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
