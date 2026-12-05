package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/sho-hata/crit/internal/sandbox"
)

func TestLanguageForPath(t *testing.T) {
	t.Parallel()

	cases := []struct {
		path string
		lang string // "" = no language
		id   string
	}{
		{"internal/server/lsp_handlers.go", "go", "go"},
		{"web/src/App.tsx", "typescript", "typescriptreact"},
		{"web/src/util.ts", "typescript", "typescript"},
		{"web/src/legacy.js", "typescript", "javascript"},
		{"web/src/component.jsx", "typescript", "javascriptreact"},
		{"web/src/mod.mts", "typescript", "typescript"},
		{"UPPER.TS", "typescript", "typescript"},
		{"app/main.py", "python", "python"},
		{"stubs/types.pyi", "python", "python"},
		{"UPPER.PY", "python", "python"},
		{"infra/main.tf", "terraform", "terraform"},
		{"infra/prod.tfvars", "terraform", "terraform-vars"},
		{"src/Http/Controller.php", "php", "php"},
		{"templates/page.phtml", "php", "php"},
		{"lib/src/widget.dart", "dart", "dart"},
		{"UPPER.DART", "dart", "dart"},
		{"src/main/java/com/example/App.java", "java", "java"},
		{"UPPER.JAVA", "java", "java"},
		// .hcl is shared with Packer, Nomad, Terragrunt, … and the Terraform
		// test files (.tftest.hcl) can't be told apart by extension alone.
		{"infra/run.tftest.hcl", "", ""},
		{"README.md", "", ""},
		{"Makefile", "", ""},
		{"noext", "", ""},
	}
	for _, tc := range cases {
		lang := LanguageForPath(tc.path)
		if tc.lang == "" {
			if lang != nil {
				t.Errorf("LanguageForPath(%q) = %s, want nil", tc.path, lang.Name)
			}
			continue
		}
		if lang == nil {
			t.Errorf("LanguageForPath(%q) = nil, want %s", tc.path, tc.lang)
			continue
		}
		if lang.Name != tc.lang {
			t.Errorf("LanguageForPath(%q) = %s, want %s", tc.path, lang.Name, tc.lang)
		}
		if got := lang.LanguageID(tc.path); got != tc.id {
			t.Errorf("LanguageID(%q) = %q, want %q", tc.path, got, tc.id)
		}
	}
}

func TestManagerSpawnsOneServerPerLanguage(t *testing.T) {
	t.Parallel()

	var langs []string
	h := &managerHarness{handler: hoverOK}
	m := NewManager(t.TempDir(), "", t.TempDir(), context.Background())
	m.start = func(_ context.Context, lang *Language, _, _ map[string]any) (*Client, error) {
		langs = append(langs, lang.Name)
		fs := startFake(h.handler)
		h.mu.Lock()
		h.servers = append(h.servers, fs)
		h.mu.Unlock()
		return fs.client, nil
	}
	t.Cleanup(m.Shutdown)

	goFile := writeGoFile(t, m.root, "main.go", "package main\n")
	tsFile := writeGoFile(t, m.root, "app.ts", "const x = 1\n")

	if _, err := m.Hover(goFile, 0, 0); err != nil {
		t.Fatalf("Hover(go): %v", err)
	}
	if _, err := m.Hover(tsFile, 0, 0); err != nil {
		t.Fatalf("Hover(ts): %v", err)
	}
	// Same languages again must reuse the running servers.
	if _, err := m.Hover(goFile, 0, 0); err != nil {
		t.Fatalf("Hover(go, 2): %v", err)
	}
	if _, err := m.Hover(tsFile, 0, 0); err != nil {
		t.Fatalf("Hover(ts, 2): %v", err)
	}

	if len(langs) != 2 || langs[0] != "go" || langs[1] != "typescript" {
		t.Fatalf("spawned languages = %v, want [go typescript]", langs)
	}

	// The TypeScript server must receive the TypeScript languageId, not Go's.
	var tsOpenID string
	fs := h.server(1)
	fs.mu.Lock()
	for _, n := range fs.notifications {
		if n.Method != "textDocument/didOpen" {
			continue
		}
		var p struct {
			TextDocument struct {
				LanguageID string `json:"languageId"`
			} `json:"textDocument"`
		}
		if err := json.Unmarshal(n.Params, &p); err != nil {
			t.Errorf("bad didOpen params: %v", err)
		}
		tsOpenID = p.TextDocument.LanguageID
	}
	fs.mu.Unlock()
	if tsOpenID != "typescript" {
		t.Errorf("didOpen languageId = %q, want %q", tsOpenID, "typescript")
	}
}

func TestManagerRejectsUnsupportedExtension(t *testing.T) {
	t.Parallel()

	m, h := newManagerHarness(t, hoverOK)
	file := writeGoFile(t, m.root, "notes.md", "# notes\n")
	if _, err := m.Hover(file, 0, 0); err == nil {
		t.Error("Hover on unsupported extension should error")
	}
	if h.spawns.Load() != 0 {
		t.Errorf("spawns = %d, want 0 (no server for unsupported files)", h.spawns.Load())
	}
}

func writeTSInstall(t *testing.T, dir string) string {
	t.Helper()
	lib := filepath.Join(dir, "node_modules", "typescript", "lib")
	if err := os.MkdirAll(lib, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", lib, err)
	}
	tsserver := filepath.Join(lib, "tsserver.js")
	if err := os.WriteFile(tsserver, []byte("// stub\n"), 0o600); err != nil {
		t.Fatalf("write %s: %v", tsserver, err)
	}
	return tsserver
}

func TestFindTSServer(t *testing.T) {
	t.Parallel()

	// Monorepo: the dependency belongs to the package, not the repo root —
	// the layout that made typescript-language-server exit at initialize.
	t.Run("nearest install wins", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		rootTS := writeTSInstall(t, root)
		pkg := filepath.Join(root, "frontend")
		pkgTS := writeTSInstall(t, pkg)
		src := filepath.Join(pkg, "src", "App.tsx")
		if got := findTSServer(root, src); got != pkgTS {
			t.Errorf("findTSServer = %q, want the package install %q", got, pkgTS)
		}
		// A file outside the package still falls back to the root install.
		if got := findTSServer(root, filepath.Join(root, "tools", "gen.ts")); got != rootTS {
			t.Errorf("findTSServer (root file) = %q, want %q", got, rootTS)
		}
	})

	t.Run("install at root only", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		rootTS := writeTSInstall(t, root)
		src := filepath.Join(root, "src", "deep", "util.ts")
		if got := findTSServer(root, src); got != rootTS {
			t.Errorf("findTSServer = %q, want %q", got, rootTS)
		}
	})

	t.Run("no install", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		if got := findTSServer(root, filepath.Join(root, "src", "util.ts")); got != "" {
			t.Errorf("findTSServer = %q, want \"\" (server resolves on its own)", got)
		}
	})

	// Walking on would escape into the parent tree (towards / on a shallow root).
	t.Run("path outside root", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		root := filepath.Join(base, "repo")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		outside := filepath.Join(base, "other")
		writeTSInstall(t, outside)
		if got := findTSServer(root, filepath.Join(outside, "src", "util.ts")); got != "" {
			t.Errorf("findTSServer = %q, want \"\" for a file outside root", got)
		}
	})
}

func TestTSInitOptions(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	src := filepath.Join(root, "frontend", "src", "App.tsx")

	if opts := tsInitOptions(Workspace{Root: root}, src); opts != nil {
		t.Errorf("tsInitOptions without a local install = %v, want nil", opts)
	}

	tsserver := writeTSInstall(t, filepath.Join(root, "frontend"))
	opts := tsInitOptions(Workspace{Root: root}, src)
	ts, ok := opts["tsserver"].(map[string]any)
	if !ok {
		t.Fatalf("tsInitOptions = %v, want a tsserver entry", opts)
	}
	if ts["path"] != tsserver {
		t.Errorf("tsserver.path = %v, want %q", ts["path"], tsserver)
	}
}

// Registry wiring is a one-line omission away from the hook silently not
// running.
func TestTypeScriptLanguageSendsInitOptions(t *testing.T) {
	t.Parallel()

	lang := LanguageForPath("src/App.tsx")
	if lang == nil || lang.InitOptions == nil {
		t.Fatal("typescript language must define InitOptions")
	}
	root := t.TempDir()
	writeTSInstall(t, root)
	if lang.InitOptions(Workspace{Root: root}, filepath.Join(root, "src", "App.tsx")) == nil {
		t.Error("InitOptions returned nil with an install present")
	}
}

func TestAvailableCachesLookupPerPath(t *testing.T) {
	// Its own binary name, so no other test's lookups share the cache keys.
	lang := &Language{Name: "fake", Command: []string{"crit-fake-lsp-for-cache-test"}}
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	now := time.Now()

	if lang.availableAt(now) {
		t.Fatal("available before the binary exists")
	}
	name := lang.Command[0]
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if lang.availableAt(now.Add(availableTTL / 2)) {
		t.Error("within the TTL the earlier miss should be reused")
	}
	if !lang.availableAt(now.Add(availableTTL)) {
		t.Error("after the TTL the binary should be found")
	}

	// A different PATH is a different key: looked up even within the TTL.
	other := t.TempDir()
	t.Setenv("PATH", other)
	if lang.availableAt(now.Add(availableTTL)) {
		t.Error("PATH without the binary answered from the other PATH's entry")
	}
}

func TestTSOpenSessionFile(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		config string // relative to the parent of root; "" writes none
		file   string // relative to root
		want   bool
	}{
		{"no project anywhere", "", "src/a.ts", true},
		{"tsconfig.json at the root", "root/tsconfig.json", "src/a.ts", false},
		{"jsconfig.json in the file's package", "root/web/jsconfig.json", "web/a.js", false},
		{"a sibling package's tsconfig.json", "root/api/tsconfig.json", "web/a.ts", true},
		{"tsconfig.json above the root", "tsconfig.json", "src/a.ts", true},
		{"JavaScript under a tsconfig.json, which may lack allowJs", "root/tsconfig.json", "src/a.js", true},
		{"JavaScript under a jsconfig.json", "root/jsconfig.json", "src/a.mjs", false},
		{"TypeScript under a jsconfig.json", "root/jsconfig.json", "src/a.tsx", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			parent := t.TempDir()
			root := filepath.Join(parent, "root")
			for _, p := range []string{tc.config, filepath.Join("root", tc.file)} {
				if p == "" {
					continue
				}
				abs := filepath.Join(parent, p)
				if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(abs, []byte("{}"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if got := tsOpenSessionFile(root, filepath.Join(root, tc.file)); got != tc.want {
				t.Errorf("tsOpenSessionFile = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestArgsNameOnlyScratchDirs(t *testing.T) {
	t.Parallel()

	base := t.TempDir()
	ws := Workspace{Root: filepath.Join(base, "repo"), Scratch: filepath.Join(base, "scratch")}
	for _, lang := range languages {
		if lang.Args == nil {
			continue
		}
		var dirs int
		for _, arg := range lang.Args(ws) {
			if i := strings.IndexByte(arg, '='); i >= 0 {
				arg = arg[i+1:]
			}
			if !filepath.IsAbs(arg) {
				continue
			}
			dirs++
			if !strings.HasPrefix(arg, ws.Scratch+string(filepath.Separator)) {
				t.Errorf("%s: %s is not under the scratch %s", lang.Name, arg, ws.Scratch)
			}
			if strings.HasPrefix(arg, filepath.Join(ws.Scratch, "tmp")) {
				t.Errorf("%s: %s lies under tmp/, which every start empties", lang.Name, arg)
			}
		}
		if dirs == 0 {
			t.Errorf("%s: Args names no directory", lang.Name)
		}
	}
}

func TestToolchainCacheOfferedAndForgotten(t *testing.T) {
	lang := &Language{Name: "fake", Command: []string{"crit-fake-lsp-for-toolchain-test"}}
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	name := lang.Command[0]
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	calls := 0
	var fail error
	lang.Toolchain = func(Run) ([]string, error) {
		calls++
		return []string{"X=1"}, fail
	}
	run := func(...string) ([]byte, error) { return nil, nil }

	if !lang.OfferedCached() || calls != 0 {
		t.Fatalf("OfferedCached = %v after %d Toolchain runs, want true without running it", lang.OfferedCached(), calls)
	}
	fail = errors.New("component missing")
	if _, err := lang.resolveToolchain(time.Now(), run); err == nil {
		t.Fatal("resolveToolchain succeeded")
	}
	if lang.OfferedCached() {
		t.Error("OfferedCached = true after the Toolchain failed")
	}

	fail = nil
	lang.forgetToolchain()
	for range 2 {
		if _, err := lang.resolveToolchain(time.Now(), run); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 {
		t.Errorf("Toolchain ran %d times, want 2: once to fail, once to succeed, then cached", calls)
	}
	lang.forgetToolchain()
	if _, err := lang.resolveToolchain(time.Now(), run); err != nil || calls != 3 {
		t.Errorf("after forgetToolchain: %v, %d runs; want a new run", err, calls)
	}
}

// A language that NeedsSandbox (Rust) is offered exactly where a backend
// runs: on Linux CI the unit run checks the refusal, on macOS the offer.
func TestNeedsSandboxOfferedOnlyWithBackend(t *testing.T) {
	lang := &Language{Name: "fake", Command: []string{"crit-fake-lsp-for-sandbox-test"}, NeedsSandbox: true}
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	name := lang.Command[0]
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	want := sandbox.Detect().Name != ""
	m := NewManager(t.TempDir(), "", t.TempDir(), context.Background())
	t.Cleanup(m.Shutdown)
	if got := m.Offers(lang); got != want {
		t.Errorf("Offers = %v, want %v (backend %+v)", got, want, sandbox.Detect())
	}
	if got := lang.OfferedCached(); got != want {
		t.Errorf("OfferedCached = %v, want %v", got, want)
	}
	if !LanguageForPath("x.rs").NeedsSandbox {
		t.Error("rust does not declare NeedsSandbox")
	}
}
