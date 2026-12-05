package lsp

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sho-hata/crit/internal/sandbox"
)

// Workspace is what a server's hooks see: the root it runs in and the one
// directory it may write (sandbox.Workspace).
type Workspace = sandbox.Workspace

// Run executes a helper command confined, with cwd in the language's
// scratch, and returns its stdout.
type Run func(argv ...string) ([]byte, error)

// PeekRoot is one directory tree outside the workspace root that definition
// and reference peeks are allowed to read, with the display prefix the UI
// shows for paths under it.
type PeekRoot struct {
	Path  string // absolute directory
	Label string // display prefix, e.g. "$GOROOT"
	// LocalEnv marks a root holding packages installed in the reviewer's own
	// environment (e.g. a virtualenv's site-packages). Under range/PR focus
	// these can differ from the dependencies of the SHA being reviewed.
	LocalEnv bool
}

// Language describes one language-server integration: which files it covers,
// how to spawn the server, and what a range-focus sparse worktree must
// contain for the server to build a workspace view.
type Language struct {
	// Name is the stable registry key (e.g. "go", "typescript").
	Name string
	// Command is the server argv; Command[0] is looked up on PATH. Only the
	// fixed binary name is ever spawned — there is deliberately no config
	// key for the path, so a malicious repo cannot hijack the command.
	Command []string
	// IDByExt maps a file extension (lower-case, no dot) to the LSP
	// languageId sent with didOpen.
	IDByExt map[string]string
	// SparsePatterns is what the range-focus LSP worktree checks out: the
	// source and project files the server needs, not the rest of the tree.
	SparsePatterns []string
	// InitOptions returns the initializationOptions for a server rooted at
	// ws.Root whose first request is about absPath, or nil. ws.Scratch is
	// where a server's own writes (an index, a cache) must be pointed. Runs
	// on the request path (once per server spawn) — keep it filesystem-cheap.
	InitOptions func(ws Workspace, absPath string) map[string]any
	// ConfigSettings answers workspace/configuration pulls, keyed by section
	// name ("python"). Some servers take settings only this way (pyright
	// ignores initializationOptions), hence separate from InitOptions. A nil
	// result leaves the capability undeclared. Same cost rule as InitOptions,
	// and never execute anything the repo supplies.
	ConfigSettings func(root, absPath string) map[string]any
	// LocalEnv says third-party answers (types, definitions) for this
	// language come from the reviewer's own environment. Under range/PR focus
	// the reviewed SHA's dependencies are not part of git, so they resolve
	// against whatever is installed locally: a bumped version shows the old
	// API, a newly added dependency shows Unknown. The UI notes this so the
	// answers are not mistaken for the PR's.
	LocalEnv bool
	// SkipReadyWait skips the wait for startup progress after a document is
	// opened (see Client.WaitReady). Set it for a server that queues requests
	// until its analysis is done and reports no progress for it (pyright): the
	// wait would only sit out its grace period. Don't set it for a server that
	// answers from a half-built project.
	SkipReadyWait bool
	// ServerStatus declares experimental/serverStatus (rust-analyzer), and
	// the ready wait then lasts until a status says quiescent: the server's
	// load phases are separate progress tokens with gaps between them. The
	// first status gets startupProgressGrace to arrive; without one the wait
	// goes by progress, as for any other server.
	ServerStatus bool
	// OpenSessionFile reports whether the Manager should open absPath, a
	// review file of this language, next to each request
	// (Manager.SetSessionFiles); nil opens none. It is for a server that only
	// searches loaded files, where references from a changed file nobody
	// hovered are otherwise missing. Opening costs the first request the time
	// to load the files, so leave it nil for a server that indexes the
	// workspace anyway (gopls). Same cost rule as InitOptions.
	OpenSessionFile func(root, absPath string) bool
	// StartupProgress reports whether the server is known to report
	// work-done progress for loading absPath's project, so the first wait
	// after opening it gives the report startupProgressGrace, not
	// progressGrace, to begin. On a busy machine starting the server alone can
	// outlast progressGrace, and an answer before the project loads leaves out
	// what it alone holds. nil for a server that may report nothing. Same cost
	// rule as InitOptions.
	StartupProgress func(root, absPath string) bool
	// NoResult reports whether an error answer to a position request
	// (hover, definition, references) means there is simply nothing at that
	// position, for a server that says so with an error instead of null; nil
	// for one that answers null like gopls. The Manager turns such an error
	// into an empty result: the UI counts errors toward its failure breaker,
	// and hovering over whitespace must not trip it.
	NoResult func(*ResponseError) bool
	// ExtraRoots resolves the language's out-of-workspace source roots where
	// definitions can land (e.g. GOROOT for Go, the global node_modules for
	// TypeScript). root is the tree the language's dependencies live in — the
	// workspace root, or the working tree backing it under range/PR focus —
	// for languages whose roots depend on the project rather than the
	// machine. External commands go through run, which confines them with
	// cwd outside the tree; the Manager caches successful results per root.
	// A nil result means the lookup failed and may be retried.
	ExtraRoots func(root string, run Run) []PeekRoot
	// Env adds server environment, used to steer a tool's writes into
	// ws.Scratch (GOCACHE). It may not set PATH, HOME or the temp dirs.
	Env func(ws Workspace) []string
	// NeedsSandbox keeps the language off where no sandbox backend runs: its
	// server writes into the tree under review in a way no setting turns off,
	// and only the sandbox's write-deny stops it (rust-analyzer's cargo
	// metadata writes a missing or stale Cargo.lock). Unlike the PR-review
	// rule, this holds for working-tree and --range reviews too.
	NeedsSandbox bool
	// Toolchain resolves, through the confined helper runner, the server
	// environment that depends on the reviewer's toolchain (appended after
	// Env's). An error means the server cannot run on this machine, so the
	// language is not offered (Manager.Offers). nil for none.
	Toolchain func(run Run) ([]string, error)
	// Args appends server argv that names a directory under ws.Scratch.
	Args func(ws Workspace) []string
	// CacheSweep is housekeeping for a server's on-disk cache that the server
	// would do itself if crit's idle shutdown didn't stop it first. Run once
	// per scratch in this process, in the background after a server spawns
	// there, with the server's workspace; nil for none.
	CacheSweep func(ws Workspace)

	// swept holds the scratch directories already swept: the cache lives in
	// the scratch, and a focus change moves the server to another one.
	swept sync.Map

	toolchainMu sync.Mutex
	toolchain   *toolchainEntry
}

// toolchainEntry is one Toolchain result. It depends on the machine, not the
// tree, so it is shared by every Manager: a success is kept while PATH stays
// the same and the server it pins starts (forgetToolchain), a failure is
// retried after availableTTL, like a PATH lookup.
type toolchainEntry struct {
	path string
	env  []string
	err  error
	at   time.Time
}

func (l *Language) resolveToolchain(now time.Time, run Run) ([]string, error) {
	if l.Toolchain == nil {
		return nil, nil
	}
	l.toolchainMu.Lock()
	defer l.toolchainMu.Unlock()
	path := os.Getenv("PATH")
	if c := l.toolchain; c != nil && c.path == path && (c.err == nil || now.Sub(c.at) < availableTTL) {
		return c.env, c.err
	}
	env, err := l.Toolchain(run)
	l.toolchain = &toolchainEntry{path: path, env: env, err: err, at: now}
	return env, err
}

// OfferedCached is Manager.Offers without running anything: Available, unless
// the last Toolchain result for this PATH is a failure that has not expired.
// A toolchain not resolved yet counts as offered.
func (l *Language) OfferedCached() bool {
	if !l.Available() || !l.sandboxOK() {
		return false
	}
	if l.Toolchain == nil {
		return true
	}
	l.toolchainMu.Lock()
	defer l.toolchainMu.Unlock()
	c := l.toolchain
	return c == nil || c.path != os.Getenv("PATH") || c.err == nil || time.Since(c.at) >= availableTTL
}

// sandboxOK reports whether the language may run here: one that NeedsSandbox
// runs only where a backend confines it.
func (l *Language) sandboxOK() bool {
	return !l.NeedsSandbox || sandbox.Detect().Name != ""
}

// forgetToolchain drops the cached Toolchain result, so the next Offers
// resolves it again: a server that fails to start may have lost the
// toolchain it was pinned to (rustup toolchain uninstall, a component
// removed).
func (l *Language) forgetToolchain() {
	l.toolchainMu.Lock()
	defer l.toolchainMu.Unlock()
	l.toolchain = nil
}

// sweepCacheOnce starts CacheSweep in the background the first time it is
// called for ws.Scratch in this process.
func (l *Language) sweepCacheOnce(ws Workspace) {
	if l.CacheSweep == nil {
		return
	}
	if _, done := l.swept.LoadOrStore(ws.Scratch, struct{}{}); !done {
		go l.CacheSweep(ws)
	}
}

// node_modules, .venv, .terraform and vendor are untracked, so a range-focus
// sparse worktree has none of them. Manager.depRoot borrows the working tree's
// for the handshake (the tsserver to pin, the site-packages for pyright, the
// Composer vendor dir for intelephense); TypeScript
// cross-package hover/definition and Terraform registry/git module references
// still degrade there, intra-repo symbols keep working.
var languages = []*Language{
	{
		Name:    "go",
		Command: []string{"gopls"},
		IDByExt: map[string]string{"go": "go"},
		SparsePatterns: []string{
			"*.go", "go.mod", "go.sum", "go.work", "go.work.sum",
		},
		// gopls only ever runs the go toolchain, never a program from the tree.
		Env:        goEnv,
		ExtraRoots: goExtraRoots,
		CacheSweep: sweepGoplsCache,
	},
	{
		Name:            "typescript",
		Command:         []string{"typescript-language-server", "--stdio"},
		OpenSessionFile: tsOpenSessionFile,
		StartupProgress: tsStartupProgress,
		IDByExt: map[string]string{
			"ts":  "typescript",
			"mts": "typescript",
			"cts": "typescript",
			"tsx": "typescriptreact",
			"js":  "javascript",
			"mjs": "javascript",
			"cjs": "javascript",
			"jsx": "javascriptreact",
		},
		SparsePatterns: []string{
			"*.ts", "*.mts", "*.cts", "*.tsx",
			"*.js", "*.mjs", "*.cjs", "*.jsx",
			"package.json", "tsconfig*.json", "jsconfig.json",
		},
		// tsserver loads the repository's own node_modules/typescript (see
		// tsInitOptions) and its compilerOptions.plugins: tree code, which is
		// why a PR review offers no server without the sandbox.
		InitOptions: tsInitOptions,
		Env:         nodeEnv,
		ExtraRoots:  npmGlobalRoots,
	},
	{
		Name:    "python",
		Command: []string{"pyright-langserver", "--stdio"},
		IDByExt: map[string]string{"py": "python", "pyi": "python"},
		SparsePatterns: []string{
			"*.py", "*.pyi", "pyproject.toml", "pyrightconfig.json",
		},
		ConfigSettings:  pyConfigSettings,
		Env:             nodeEnv,
		LocalEnv:        true,
		SkipReadyWait:   true,
		OpenSessionFile: pyOpenSessionFile,
		ExtraRoots:      pyExtraRoots,
	},
	{
		Name:           "terraform",
		Command:        []string{"terraform-ls", "serve"},
		IDByExt:        map[string]string{"tf": "terraform", "tfvars": "terraform-vars"},
		SparsePatterns: []string{"*.tf", "*.tfvars"},
		// Static once terraform.path points at /dev/null (tfInitOptions).
		InitOptions:   tfInitOptions,
		NoResult:      tfNoResult,
		SkipReadyWait: true,
	},
	{
		Name:    "php",
		Command: []string{"intelephense", "--stdio"},
		IDByExt: map[string]string{"php": "php", "phtml": "php"},
		SparsePatterns: []string{
			"*.php", "*.phtml", "composer.json", "composer.lock",
		},
		InitOptions:    phpInitOptions,
		ConfigSettings: phpConfigSettings,
		Env:            nodeEnv,
		LocalEnv:       true,
		ExtraRoots:     phpExtraRoots,
	},
	{
		Name: "dart",
		// --no-plugins: the analysis server otherwise runs the analyzer
		// plugins a repo names in analysis_options.yaml — fetched with
		// `dart pub`, then executed in-process as isolates.
		Command: []string{"dart", "language-server", "--client-id=crit", "--no-plugins"},
		IDByExt: map[string]string{"dart": "dart"},
		// pubspec.yaml marks the package root (its SDK constraint picks the
		// language version).
		SparsePatterns: []string{"*.dart", "pubspec.yaml", "analysis_options.yaml"},
		Args:           dartArgs,
		ExtraRoots:     dartExtraRoots,
	},
	{
		Name: "java",
		// -Dsyntaxserver=true selects jdt.ls's syntax server: no build-tool
		// import, so the repo's Gradle/Maven build scripts and the plugins
		// they pull in never run. Source roots are inferred from the .java
		// files, so same-tree symbols and the JDK resolve; third-party types
		// don't. It offers no find-references. --jvm-arg is the launcher's;
		// the property is read by JDTEnvironmentUtils.
		Command:        []string{"jdtls", "--jvm-arg=-Dsyntaxserver=true"},
		Args:           jdtlsArgs,
		IDByExt:        map[string]string{"java": "java"},
		SparsePatterns: []string{"*.java"},
	},
	{
		Name:    "rust",
		Command: []string{"rust-analyzer"},
		// rustInitOptions keeps build scripts and proc macros from running,
		// rustToolchain keeps rustup from following the tree's
		// rust-toolchain.toml, and rustEnv and rustToolchain override the
		// rustc and wrappers a tree's .cargo/config.toml names. cargo
		// metadata still writes a missing or stale Cargo.lock into the tree,
		// with no setting to stop it (cargo.noDeps did not, measured with
		// 1.81), so only the sandbox's write-deny keeps the tree clean.
		IDByExt:        map[string]string{"rs": "rust"},
		SparsePatterns: []string{"*.rs", "Cargo.toml", "Cargo.lock", "rust-project.json", ".rust-project.json"},
		InitOptions:    rustInitOptions,
		Env:            rustEnv,
		NeedsSandbox:   true,
		Toolchain:      rustToolchain,
		ServerStatus:   true,
		LocalEnv:       true,
		ExtraRoots:     rustExtraRoots,
	},
}

// goEnv keeps gopls's caches in scratch. The shared GOCACHE is the
// reviewer's own: a confined server may write only where nothing but crit
// reads, or a poisoned entry would run in their next unconfined build.
func goEnv(ws Workspace) []string {
	return []string{
		"GOCACHE=" + filepath.Join(ws.Scratch, "gocache"),
		"GOPLSCACHE=" + goplsCacheDir(ws),
	}
}

// nodeEnv keeps node's module compile cache, which tsserver (TypeScript
// 5.7+) turns on under os.tmpdir(), in the scratch's cache rather than its
// tmp, which every start empties; a cold cache costs the next start the
// compile of the whole server (about 75 ms for tsserver, measured).
func nodeEnv(ws Workspace) []string {
	return []string{"NODE_COMPILE_CACHE=" + filepath.Join(ws.Scratch, "cache", "node-compile-cache")}
}

// tsInitOptions pins the nearest TypeScript install. typescript-language-server
// resolves "typescript" from its workspace root and exits during initialize
// when it finds none — the ordinary monorepo layout, where the dependency
// belongs to the owning package (frontend/node_modules/typescript), not the
// repo root crit anchors the workspace to. nil leaves the server's own
// resolution in charge (single-package repo, global typescript).
//
// Pin or no pin, the server loads the repository's own typescript package
// when one is installed: tree code, which is why the language requires a
// sandbox backend.
func tsInitOptions(ws Workspace, absPath string) map[string]any {
	tsserver := findTSServer(ws.Root, absPath)
	if tsserver == "" {
		return nil
	}
	return map[string]any{"tsserver": map[string]any{"path": tsserver}}
}

// findTSServer returns the tsserver.js nearest absPath within root, or "".
func findTSServer(root, absPath string) string {
	var tsserver string
	walkUpWithin(root, absPath, func(dir string) bool {
		candidate := filepath.Join(dir, "node_modules", "typescript", "lib", "tsserver.js")
		// Stat, not Lstat: pnpm and Yarn link the package into the consuming
		// package's node_modules, and the link target is the real install.
		if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
			tsserver = candidate
			return true
		}
		return false
	})
	return tsserver
}

// tsOpenSessionFile reports whether absPath may fall outside every
// configured project within root. Such a file belongs to an inferred project,
// which tsserver builds from the open files and their imports only, so
// references from it are found only once it is open. A configured project
// already covers its files, and opening them would only add the cost of
// checking them. A tsconfig.json takes JavaScript only with allowJs, which
// may come through extends, so a JavaScript file is left out only under a
// jsconfig.json (allowJs by definition). A config whose include or files
// leave absPath out still counts as covering it.
func tsOpenSessionFile(root, absPath string) bool {
	configs := tsConfigNames
	if tsJavaScriptExt[strings.ToLower(strings.TrimPrefix(filepath.Ext(absPath), "."))] {
		configs = []string{"jsconfig.json"}
	}
	return !tsConfigAbove(root, absPath, configs)
}

// tsStartupProgress: typescript-language-server reports "Initializing JS/TS
// language features" while it loads a configured project, and nothing for an
// inferred one.
func tsStartupProgress(root, absPath string) bool {
	return tsConfigAbove(root, absPath, tsConfigNames)
}

var tsConfigNames = []string{"tsconfig.json", "jsconfig.json"}

// tsConfigAbove reports whether one of names is a file in absPath's
// directory or a parent of it within root.
func tsConfigAbove(root, absPath string, names []string) bool {
	return walkUpWithin(root, absPath, func(dir string) bool {
		for _, name := range names {
			if st, err := os.Stat(filepath.Join(dir, name)); err == nil && !st.IsDir() {
				return true
			}
		}
		return false
	})
}

var tsJavaScriptExt = map[string]bool{"js": true, "mjs": true, "cjs": true, "jsx": true}

// walkUpWithin calls found for absPath's directory and each parent through
// root (inclusive), stopping at the first true, and reports whether one was.
// It never leaves root: a file outside it is not ours to resolve
// dependencies for.
func walkUpWithin(root, absPath string, found func(dir string) bool) bool {
	root = filepath.Clean(root)
	dir := filepath.Dir(absPath)
	if rel, err := filepath.Rel(root, dir); err != nil || rel == ".." ||
		strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	for {
		if found(dir) {
			return true
		}
		if dir == root {
			return false
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

// goExtraRoots ignores root: GOROOT and GOMODCACHE are machine-wide.
func goExtraRoots(_ string, run Run) []PeekRoot {
	out, err := run("go", "env", "GOROOT", "GOMODCACHE")
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	labels := []string{"$GOROOT", "$GOMODCACHE"}
	var roots []PeekRoot
	for i, label := range labels {
		if i >= len(lines) {
			break
		}
		if dir := strings.TrimSpace(lines[i]); dir != "" {
			roots = append(roots, PeekRoot{Path: dir, Label: label})
		}
	}
	return roots
}

// npmGlobalRoots is where lib.*.d.ts definitions land when typescript is
// installed globally (the README's install command) and the repo has no
// local typescript: the node_modules the server that will run is installed
// in. `npm root -g` alone is not that: the npm on PATH can belong to another
// prefix than the server's, and in the sandbox it cannot read a prefix set
// in ~/.npmrc. It is asked only when the binary's path does not tell, behind
// a version manager's shim. root is the tree the server must not come from.
func npmGlobalRoots(root string, run Run) []PeekRoot {
	dir := serverNodeModules("typescript-language-server", root)
	if dir == "" {
		out, err := run("npm", "root", "-g")
		if err != nil {
			return nil
		}
		dir = strings.TrimSpace(string(out))
	}
	if dir == "" {
		return nil
	}
	return []PeekRoot{{Path: dir, Label: "$NPM_GLOBAL"}}
}

// serverNodeModules is the node_modules directory the npm-installed server
// name on PATH lives in, "" when its path does not show one. PATH is read as
// the sandbox reads it, without relative entries and entries under tree, so
// this is the binary that will run and not a copy in the repository's
// node_modules/.bin.
func serverNodeModules(name, tree string) string {
	bin := binaryOutsideTree(name, tree)
	if bin == "" {
		return ""
	}
	// npm links the bin into <prefix>/bin on Unix and writes a .cmd shim
	// beside node_modules on Windows.
	real, err := filepath.EvalSymlinks(bin)
	if err != nil {
		return ""
	}
	for dir := filepath.Dir(real); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if filepath.Base(dir) == "node_modules" {
			return dir
		}
	}
	if dir := filepath.Join(filepath.Dir(real), "node_modules"); isDir(filepath.Join(dir, name)) {
		return dir
	}
	return ""
}

func binaryOutsideTree(name, tree string) string {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if !filepath.IsAbs(dir) || (tree != "" && sandbox.Beneath(dir, tree)) {
			continue
		}
		if p, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
			if tree != "" && sandbox.Beneath(p, tree) {
				return ""
			}
			return p
		}
	}
	return ""
}

func pathExt(path string) string {
	return strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
}

// LanguageForPath returns nil when no registered language covers path.
func LanguageForPath(path string) *Language {
	ext := pathExt(path)
	if ext == "" {
		return nil
	}
	for _, l := range languages {
		if _, ok := l.IDByExt[ext]; ok {
			return l
		}
	}
	return nil
}

// LanguageID returns the LSP languageId to send with didOpen for path.
func (l *Language) LanguageID(path string) string {
	return l.IDByExt[pathExt(path)]
}

// availableTTL bounds how long a PATH lookup is reused. /api/config asks
// about every language on each request, and on Windows each exec.LookPath
// walks PATH × PATHEXT (~13ms on a CI runner, against 0.05ms on Linux). A
// server installed mid-session still shows up within this window.
const availableTTL = 30 * time.Second

// availableCache maps PATH + "\x00" + binary to an availableEntry; keying on
// PATH keeps a changed PATH from being answered from a stale lookup.
var availableCache sync.Map

type availableEntry struct {
	ok bool
	at time.Time
}

// Available reports whether the language's server binary is on PATH.
func (l *Language) Available() bool {
	return l.availableAt(time.Now())
}

// SandboxStatus is the one line `crit check` prints about confinement.
func SandboxStatus() string {
	b := sandbox.Detect()
	if b.Name != "" {
		if b.Reason != "" {
			return b.Name + " (" + b.Reason + ")"
		}
		return b.Name
	}
	return "none (" + b.Reason + "); servers run unconfined for working-tree and --range reviews and are not offered for --pr reviews"
}

func (l *Language) availableAt(now time.Time) bool {
	key := os.Getenv("PATH") + "\x00" + l.Command[0]
	if v, ok := availableCache.Load(key); ok {
		if e := v.(availableEntry); now.Sub(e.at) < availableTTL {
			return e.ok
		}
	}
	_, err := exec.LookPath(l.Command[0])
	availableCache.Store(key, availableEntry{ok: err == nil, at: now})
	return err == nil
}

// Any reports whether include matches at least one registered language.
func Any(include func(*Language) bool) bool {
	return slices.ContainsFunc(languages, include)
}

// Extensions returns the sorted extensions (no dots) of every language
// matched by include.
func Extensions(include func(*Language) bool) []string {
	var exts []string
	for _, l := range languages {
		if !include(l) {
			continue
		}
		for ext := range l.IDByExt {
			exts = append(exts, ext)
		}
	}
	sort.Strings(exts)
	return exts
}

// SparsePatternsForFiles unions the patterns of the languages that cover at
// least one of paths and match include. Content-based on purpose: a language
// installed on the machine but absent from the review must not inflate the
// checkout (or its size estimate against lsp_worktree_max_mb).
func SparsePatternsForFiles(paths []string, include func(*Language) bool) []string {
	need := make(map[string]bool)
	for _, p := range paths {
		if l := LanguageForPath(p); l != nil {
			need[l.Name] = true
		}
	}
	var patterns []string
	for _, l := range languages {
		if need[l.Name] && include(l) {
			patterns = append(patterns, l.SparsePatterns...)
		}
	}
	return patterns
}
