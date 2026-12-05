# Crit — Development Guide

Single-binary Go CLI that opens a browser-based UI for reviewing code changes and markdown files with GitHub PR-style inline commenting. Multi-file review with git diff rendering and structured review file output for AI coding agents.

## Project map

```
crit/
├── cmd/crit/            # package main — thin CLI (main.go, cli_*.go, wire.go)
├── internal/            # Core logic packages (daemon, server, session, github, vcs, …)
├── web/                 # Embedded frontend assets (Go package webassets; embed.go)
│   ├── index.html       # HTML shell — code-review / live-mode / file-viewer script fork
│   ├── app.js           # Code-review mode JS
│   ├── live-mode*.js    # Live-mode modules
│   ├── crit-agent.js / agent-*.js / agent-marker.css  # Injected iframe scripts
│   ├── crit-*.js        # Shared renderer, SSE, draft, comment UI modules
│   ├── crit-view.js / style-view.css  # /view file viewer (whole file on Pierre + LSP; peek "Open full file")
│   ├── style.css / style-live.css / theme.css
│   ├── __tests__/       # Node.js unit tests (node --test)
│   ├── pierre/          # Vendored @pierre/diffs + Shiki (split ESM, gzip; scripts/build-pierre.mjs)
│   ├── fonts/excalidraw/ # Excalidraw's fonts for the excalidraw renderer (SHA256SUMS, LICENSES.txt)
│   └── *.min.js         # Vendored markdown-it, DOMPurify, mermaid, rough.js, perfect-freehand + laser-pointer, diff-match-patch
├── integrations/        # Drop-in config files for AI coding tools (claude-code, cursor, aider, …)
├── test/                # Test harnesses, E2E, roundtrip docs, shared fixtures
├── Makefile
├── package.json
└── copy-deps.js         # Copies npm deps into web/ for embedding
```

## Key architecture decisions

1. **All frontend assets embedded** via Go's `embed.FS` — produces a true single binary
2. **No frontend build step** — vanilla JS, no npm/webpack/framework. npm is only for fetching vendor libs.
3. **Two modes**: "git" mode (auto-detect from git) and "files" mode (explicit file arguments)
4. **markdown-it for parsing** — chosen because it provides `token.map` (source line mappings per block)
5. **Block-level splitting** — lists, code blocks, tables, blockquotes split into per-item/per-line/per-row blocks so each source line is independently commentable
6. **Diff rendering is `@pierre/diffs`** — the review list (git and files mode) is one Pierre `CodeView`: virtualization, sticky headers, Shiki highlighting in a worker pool, word diffs, split/unified, context expansion. Crit supplies the file header, comments/forms as annotations, keyboard focus and jumps. Rendered markdown (Document view) is Crit's line-block document inside a Pierre item. Story chapters use Pierre `FileDiff`. See `docs/frontend-js.md`.
7. **Comments reference source line numbers** — stored in `~/.crit/reviews/<key>.json` with per-file sections
8. **Real-time output** — review file written on every comment change (200ms debounce)
9. **File watching** — git mode polls `git status --porcelain`; files mode polls mtimes; reloads via SSE
10. **Localhost by default** — server binds to `127.0.0.1` (no CORS headers needed). Non-loopback `--host` / `CRIT_HOST` / global `host`, or any `public_url`, require `--allow-unauthenticated-network` / `CRIT_ALLOW_UNAUTHENTICATED_NETWORK=1` (Crit has no network auth).
11. **Two-level config** — `~/.crit.config.json` (global) merged with `.crit.config.json` (project), CLI flags override both. `agent_cmd` and `plan_approve_mode` are global-only (prevents malicious repos from hijacking agent commands or weakening Claude Code permissions)
12. **Headless CLI comment** — `crit comment` writes directly to the review file without starting the server; SSE notifies any running server
13. **Comment threading** — comments support nested replies and a `resolved` boolean. Review file schema nests replies inside each comment's `replies` array.
14. **Centralized review storage** — `~/.crit/reviews/<key>.json` keyed by cwd + branch (git mode) or cwd + args (file mode)
15. **VCS abstraction** — `vcs.go` defines a backend interface; `git_vcs.go`, `sapling.go`, and `jj.go` are the implementations. Auto-detected, overridable via `--vcs` flag or `vcs` config key. Subcommands not yet threaded through (see TODO at `main.go:1826`).
16. **Pluggable renderers** — `web/crit-renderers.js` registry; two registration kinds: `kind: 'fence'` (by info string, `langs`) and `kind: 'file'` (by glob, `paths`, `<label> / Source` toggle, `viewMode: 'rendered'`). Built-in mermaid (`crit-renderer-mermaid.js`) covers ```` ```mermaid ````, `*.mermaid`, `*.mmd`, and injects `mermaid.min.js` only on the first diagram (not in `index.html`); built-in excalidraw (`crit-renderer-excalidraw.js`) covers ```` ```excalidraw ````, `*.excalidraw`, `*.excalidraw.json`, drawing with `rough.min.js` and `freehand.min.js` (freedraw) in Excalidraw's fonts; a lone scene opens in preview mode as a canvas page (`excalidraw-canvas.html` + `crit-excalidraw-canvas.js`, served by `servePreviewExcalidraw`) where the agent's hover box and pins work per element (`#excalidraw-<id>`) (`web/fonts/excalidraw`, copied from the Excalidraw repo; `SHA256SUMS` + `LICENSES.txt` there), all loaded on first use. New renderers ship in `web/` (no external script loading). See `docs/renderers.md`.
17. **Focus mode** — sub-views over the file list: file focus, range focus (`--range A..B`), stacked focus (range layer in a stacked PR). Lives in `focus_*.go` and `/api/focus`.
18. **LSP integration (Go + TypeScript/JavaScript + Python + Terraform + PHP + Dart + Java + Rust)** — `internal/lsp` speaks minimal LSP over stdio for hover / go-to-definition / find-references (`/api/lsp/*`, frontend `web/crit-lsp.js`). Supported servers live in the `internal/lsp/language.go` registry: `gopls` (`.go`) and `typescript-language-server --stdio` (`.ts/.tsx/.mts/.cts/.js/.jsx/.mjs/.cjs`) and `pyright-langserver --stdio` (`.py/.pyi`) and `terraform-ls serve` (`.tf/.tfvars`) and `intelephense --stdio` (`.php/.phtml`) and `dart language-server --no-plugins` (`.dart`) and `jdtls --jvm-arg=-Dsyntaxserver=true` (`.java`) and `rust-analyzer` (`.rs`); each activates independently when its binary is on PATH, and `/api/config` exposes the covered extensions as `lsp_extensions` (the frontend hardcodes nothing). Lifecycle: **lazy start** (one server per language, spawned on first LSP request for that language, not daemon start) + **idle shutdown** (all killed after 3 min without requests) + killed on daemon shutdown; on Unix each server is its own process group and is killed as one, so what it forks (tsserver under typescript-language-server) never outlives `Client.Close` and the scratch it was writing to; Windows kills the leader alone, so a child can survive a crash there. On its first spawn per daemon, gopls's on-disk cache gets the same 5-day stale-file sweep gopls would run itself (`Language.CacheSweep`), because the idle shutdown kills gopls before its own GC's first run at 5 minutes. Each daemon owns its own manager, so N parallel worktree reviews only pin server processes for sessions actively being hovered. Positions are UTF-16 (LSP default = JS native — no conversion). **Debug logging**: `CRIT_LSP_DEBUG=1` (`lsp.DebugEnv`, read per call site via `debugEnabled()`; the daemon inherits it, so restart to apply) routes each server's stderr — otherwise `io.Discard`ed in `startServer` — plus every JSON-RPC frame (payload cut to `maxDebugPayload`), a per-request `finished in` summary, and lifecycle events through the standard logger into the daemon log `~/.crit/sessions/<key>.log`; new LSP code paths that fail silently should log through `debugf`, never unconditionally. **Code lines are Pierre's shadow DOM** (`web/crit-lsp.js`): a line is found on the event's `composedPath()` (`lineHitFromPath`: the `[data-line]` row, its `<code>` column — `data-additions` / `data-unified` / files-mode `data-code`; `data-deletions` and unified `change-deletion` rows are ignored — and the `<diffs-container>` host's `data-crit-path`), so split, unified and the whole-file item of files mode share one lookup. The column comes from `caretPositionFromPoint(x, y, { shadowRoots })` (a plain call retargets to the host, measured in Chrome 155 / Safari 26.4), with a `Range`-measured fallback through `ShadowRoot.elementFromPoint`. In-review jumps go through `lspJumpToLocation` in `app.js` (Pierre `scrollToLine` + `setSelectedLine`, a gap between hunks is merged via `mergeHunkGap`, the landing row flashes through a transient rule in the comment-range stylesheet with keyframes in `PIERRE_UNSAFE_CSS`); the references widget is mounted under its line as a Pierre annotation (`kind: 'lsp-widget'`, `mountPierreLineWidget`); peek snippets are highlighted by `crit-code-highlight.js` with the grammar Pierre picks for the file name. **Handshake settings** come from `Language.InitOptions`: TypeScript pins `tsserver.path` to the `node_modules/typescript` nearest the requested file, walking up to the workspace root — without it `typescript-language-server` exits at `initialize` in any monorepo whose dependency lives in a sub-package (`frontend/node_modules/typescript`) rather than at the repo root the workspace is anchored to. No install anywhere sends no options, leaving the server's own (global) resolution in charge. **Some servers take settings only through a `workspace/configuration` pull** (pyright ignores `initializationOptions`): that is `Language.ConfigSettings`, answered by `Client.respondToServerRequest` and resolved like `InitOptions` (working-tree `depRoot` fallback, via `Manager.handshake`). The capability is declared only for a language that has settings. **Python:** pyright does not find a `.venv`, and without it every third-party import is silently `Unknown`, so `pyConfigSettings` sends `python.analysis.extraPaths` (the nearest `.venv`/`venv` site-packages). Never `python.pythonPath`: it makes pyright execute that interpreter, which would come from the tree under review; a directory is safe, an interpreter is not. For the same reason `pythonEnvRoots` runs `python3 -I -c` (otherwise the daemon's cwd, the repo, is first on `sys.path`). pyright queues requests during analysis and reports no startup progress, so `Language.SkipReadyWait` skips `WaitReady`. **Terraform:** in an init'ed directory terraform-ls runs `terraform providers schema`, which starts the provider binaries under `.terraform/` (the tree under review), so `tfInitOptions` sets `terraform.path` to `os.DevNull` — it passes the initialize-time stat but can't execute, and terraform-ls falls back to its embedded provider schemas (release builds only). terraform-ls answers "nothing at this position" with a JSON-RPC error instead of null — code -32098, jrpc2's generic `SystemError`, so `tfNoResult` also matches the known hcl-lang messages and real failures with that code still surface; `Language.NoResult` makes the Manager return an empty result so whitespace hovers don't trip the frontend's failure breaker. It holds requests until the directory is indexed, so it also sets `SkipReadyWait`. **PHP:** intelephense is a static analyzer (its only `child_process` use is Windows ACL setup), writes its index cache to `~/.config/intelephense`, not the workspace, and has telemetry off by default. It indexes the workspace only, so `phpConfigSettings` sends `intelephense.environment.includePaths` (the nearest `vendor/` holding `vendor/composer/`) through a `workspace/configuration` pull — needed under range focus, where `vendor/` is borrowed from the working tree; a path also inside the workspace is indexed once per URI. Its indexing reports work-done progress, so it keeps the ready wait. A definition answers with the declaration's whole range, so it lands on the docblock. **Dart:** the analysis server runs the analyzer plugins a repo names in `analysis_options.yaml` — fetched with `dart pub`, then run in-process as isolates — so `--no-plugins` (a flag in the registry's argv; it fails closed if a future SDK drops it) turns them off. Measured against Dart 3.13.5: by default the plugin ran within 20s of the `didOpen`, with the flag nothing is fetched or started. The server's other external call, `pub outdated` (version hints for a pubspec), runs only for a pubspec the client opens, and crit opens `.dart` files alone — measured with a hosted dependency in the pubspec: no pub process, pub cache untouched — so there is nothing to switch off (`DART_SERVER_DISABLE_PUB_COMMAND` exists for that and is deliberately not set). `package:` imports resolve only through the untracked `.dart_tool/package_config.json`, so in a range-focus worktree the own package's `package:` imports show `InvalidType` while relative imports and `dart:` libraries keep working. **Java:** the standard jdt.ls imports a Gradle/Maven project by evaluating its build scripts (measured with 1.61.0: Gradle started within 40s of the `didOpen` and `.gradle/`, `.project`, `.settings/` appeared in the fixture), so crit runs the **syntax server** — `-Dsyntaxserver=true`, the mode vscode-java uses for an untrusted workspace, passed through the launcher's `--jvm-arg` — which infers source roots from the `.java` files and never runs a build tool: same-tree symbols and the JDK resolve, third-party types don't. It declares no `referencesProvider`, and lsp4j answers an undeclared request with an `UnsupportedOperationException` error, so `Client` records the `hoverProvider` / `definitionProvider` / `referencesProvider` capabilities from the initialize result and answers an undeclared request empty without sending it (`Client.provided`) — an error would count toward the UI's failure breaker. The launcher keys its default `-data` workspace on the root's base name only, which collides across repos named alike and across range-focus worktrees, so `Language.Args` (arguments appended to `Command` that name a directory under the scratch) passes `-data` and `-configuration` under the scratch, which is per root; the default configuration area `~/.eclipse` is unwritable in the sandbox. Equinox extracts the launcher's native library there and cannot map it (the scratch is exec-denied); that only logs. **Rust:** rust-analyzer's defaults run the tree's `build.rs` within seconds of a `didOpen` (measured with the 2026-11-23 release), so `rustInitOptions` turns off `cargo.buildScripts`, `procMacro` and `checkOnSave` (a `rust-analyzer.toml` in the tree setting them back did not override the client, measured). `rustEnv` sets `CARGO_TARGET_DIR` under the scratch and `CARGO_NET_OFFLINE=true`, so the sysroot's own dependencies resolve only when already in the cargo registry (`scripts/install-lsp-servers.sh` fetches them; without them `std` symbols don't resolve). A tree's `.cargo/config.toml` names programs cargo runs on every `cargo metadata`, build scripts off or not (a `rustc-wrapper`, measured unconfined: 20 runs; a `build.rustc`), so `rustEnv` empties `RUSTC_WRAPPER`, `RUSTC_WORKSPACE_WRAPPER` and their `CARGO_BUILD_*` spellings (an empty value outranks the config and means no wrapper) and `rustToolchain` sets `RUSTC` to the pinned sysroot's `rustc`: measured with cargo 1.81, neither program runs, sandbox or not (`TestRealRustIgnoresCargoConfigPrograms`). A wrapper in the reviewer's own cargo config (sccache) is skipped the same way. What no setting stops is `cargo metadata` writing a missing or stale `Cargo.lock` into the tree (`cargo.noDeps` did not, measured with 1.81; `--locked` fails the load without a lock), so Rust declares `Language.NeedsSandbox`: `Offers` and `startServer` refuse it where `sandbox.Detect()` has no backend, for every review kind, and the real-server tests skip it there (the `sandbox-macos` job runs them, with `scripts/install-rust-analyzer.sh`). rustup's proxies run with cwd in the tree and follow its `rust-toolchain.toml` (a `path` there execs a toolchain from the tree, a channel not installed is downloaded, and `std` would come from a sysroot `$RUST_SRC` does not cover), so `rustToolchain` (`Language.Toolchain`) sets `RUSTUP_TOOLCHAIN` to the sysroot `rustc --print sysroot` gives in the scratch, the same one `rustExtraRoots` reads. rustup also puts a `rust-analyzer` proxy on PATH without the component, which fails every start, so `rustToolchain` runs `rust-analyzer --version` too and its error keeps Rust out of `lsp_extensions` (`Manager.Offers`; cached per language, a failure retried after the 30s PATH TTL, a success kept until a server start fails, `forgetToolchain`). The range-focus sparse patterns are computed under the server's LSP lock, so they read the cached answer without running anything (`Language.OfferedCached`): a known-broken proxy adds no `*.rs` to the checkout. cargo cannot write a missing `Cargo.lock` into the tree and falls back to `--no-deps`. The range-focus checkout carries `rust-project.json` / `.rust-project.json` (a non-Cargo workspace has no crate graph without it) but not `.cargo/config.toml`, which sparse patterns (basenames only) cannot name, so its cfg flags and target don't apply there and no wrapper it names runs. Its loading phases are separate progress tokens with gaps between them, so for a `Language.ServerStatus` language `Client` declares `experimental.serverStatusNotification` and `WaitReady` waits for a status with `quiescent: true`; progress before the first status counts as busy. The first status gets `startupProgressGrace`; if none comes (a proxy that drops experimental notifications), that client's waits go by progress alone. **The first request after a `didOpen` waits for the server's work-done progress to end** (`Client.WaitReady`, opted into via the `window.workDoneProgress` capability): a TypeScript server answers from a half-built project without flagging it — definitions resolve to the import statement itself, hovers come back bare — and unlike gopls's retryable `no views` there is no error to catch. A server known to report that work (`Language.StartupProgress`: TypeScript under a `tsconfig.json`/`jsconfig.json`) gets `startupProgressGrace` for the report to begin instead of the 1s `progressGrace`; a loaded machine can take longer than that just to start it. Warm servers skip the wait. **The review's other files open with each request** for a language with `Language.OpenSessionFile` (`Manager.SetSessionFiles`, at most `maxSessionDocuments` per language, re-synced by stat, closed once the review stops listing them or they leave the disk): a TypeScript file under no `tsconfig.json`/`jsconfig.json` — or a JavaScript file under no `jsconfig.json`, since a tsconfig takes JS only with `allowJs` — belongs to an inferred project built from open files only, and pyright right after start has analyzed only open files, so references from changed files nobody hovered were missing. gopls indexes the module and a configured TS project covers its files, so neither opens extra files (opening costs the first request the time to load them). Definition/reference peeks only read files under repo root plus each installed language's extra roots from the registry (`Language.ExtraRoots`): GOROOT / GOMODCACHE for Go, the global `node_modules` the `typescript-language-server` on PATH is installed in for TypeScript (found from the binary the sandbox will run, so not one under the reviewed tree; `npm root -g` is only the fallback behind a version manager's shim, because the PATH npm can belong to another prefix and its `~/.npmrc` is unreadable in the sandbox), the PATH `python3`'s stdlib + site-packages, the project `.venv` and pyright's bundled typeshed for Python, the Composer `vendor/` and intelephense's bundled `lib/stub` (built-in definitions) for PHP, the SDK's `lib/` (located around the resolved `dart` binary, plain SDK or Flutter's `bin/cache/dart-sdk`) and the pub cache (`$PUB_CACHE`, `~/.pub-cache`) for Dart, the toolchain's `rust-src` library (`rustc --print sysroot`) and the cargo registry's `src/` for Rust (`ExtraRoots` gets the tree dependencies live in: the working tree under range focus) — locally-installed TS `node_modules` targets fall under repo root, globally-installed `typescript` libs (`lib.*.d.ts`) under the npm global root; there is deliberately no general file-read endpoint. **Range/PR focus** (local git only, not `--remote`/Sapling/JJ) roots LSP at a sparse worktree checked out at `Focus.HeadSHA` instead of the working tree, since the review pane shows HeadSHA content that can differ from disk — see `syncLSPRoot` in `internal/server/lsp_handlers.go`. The sparse pattern set is the union of patterns for the languages that both cover a session file and have their server installed (content-based — an installed language absent from the review doesn't inflate the checkout or its size estimate); `node_modules` is untracked so TS cross-package resolution degrades in range focus — the server still starts, because `Manager.depRoot` falls back to the working tree at the same repo-relative path when the worktree has no `typescript` to pin (the same fallback finds a Python `.venv` and a Composer `vendor/`). The borrowed environment is the reviewer's local one, not the reviewed SHA's (a bumped dependency shows the old API, a new one `Unknown`), so under range focus hover responses for a `Language.LocalEnv` language and locations under a `PeekRoot.LocalEnv` root (Python site-packages, PHP `vendor/`, the Dart pub cache, the cargo registry) carry `local_env: true`, and the frontend shows one muted line (`.lsp-tooltip-note`, `.lsp-peek-note`), never a toast. Working-tree focus gets none. Built lazily on the first LSP request against a given commit, size-guarded by `lsp_worktree_max_mb` (default 500), and torn down on the same idle timeout as the servers, on a focus switch to a different SHA (or a pattern-set change, e.g. a server installed mid-session), and on daemon shutdown; a worktree orphaned by a crashed daemon is cleared by the next daemon that acquires its slot. **Sandbox (`internal/sandbox`):** every server and every helper command is spawned through one `sandbox.Sandbox` per Manager (`Sandbox.Command` for servers, `Sandbox.Output` for `go env` / `npm root -g` / `python3 -I -c` / `rustc --print sysroot` / `rust-analyzer --version`, cwd in the scratch, never the tree); forbidigo rejects `exec.Command`, `os.StartProcess` and `syscall.Exec`/`ForkExec`/`StartProcess` anywhere under `internal/lsp`. The policy is one value (`policy.go`): a secrets read-deny list (`~/.ssh`, `~/.aws`, `~/.gnupg`, `~/.netrc`, `~/.npmrc`, `~/.pypirc`, `~/.kube`, `~/.docker`, `~/.config/gh`, `~/.config/gcloud`, `~/.azure`, the git config and credential files, the terraform / Composer / pip / bundler / pg / vault / 1Password credential files, cargo/gem/maven/gradle credentials, `~/.claude`, `~/.codex`, shell startup files and histories, each also where its environment variable moves it (`XDG_CONFIG_HOME`, `CARGO_HOME`, `KUBECONFIG`, …: the `moved` table), `~/.crit`, `~/.crit.config.json`, crit's reviews directory (two levels above the scratch base, unless that is `/`, home, an ancestor of home or of a tree), `Library/Keychains`; every entry gets a rule whether or not it exists yet, so a secret created after the spawn stays unreadable), read-allow for Root, DepRoot and the scratch (they live under `~/.crit`) with a secret beneath a tree denied again (a dotfiles repository at `$HOME`: allows are emitted shallowest first, each followed by a deny of the secrets beneath it), exec-deny for Root, DepRoot and the whole scratch base (`process-exec` + `file-map-executable`: a copy of a tree file into any server's scratch does not run either), writes only under `<review>/lsp-scratch/<lang>/<sha256(root)[:12]>` (0700, `tmp/` emptied on every spawn; the scratch itself cannot be replaced, so a symlink cannot steer the next spawn's cleanup; `lspScratchDir` moves it under `~/.crit/reviews/<key>` when the review folder lies inside the repo) plus `/dev/null` and `/dev/zero` (no tty), no network of any kind (loopback included, so a server cannot reach crit's own header-less API), and an allowlisted environment (`envAllow`: locale, identity, toolchain locators, TLS roots, never `GOPROXY`, whose URL can carry credentials; `PATH` without relative or in-tree entries; `TMPDIR`/`TMP`/`TEMP` and `XDG_CACHE_HOME` under scratch; `GOTOOLCHAIN=local`; `GIT_CONFIG_GLOBAL` at the null device, since git dies on a config it cannot open). `backend_darwin.go` runs it under `/usr/bin/sandbox-exec -p <profile> -D PARAM=path`. The profile is the embedded `profile.sb` (every rule but the reads, with parameters `ROOT`, `DEP_ROOT`, `SCRATCH_BASE`, `SCRATCH`; runnable by hand with `sandbox-exec -f`) plus the read rules `profile.go` appends, whose order depends on how the paths nest (paths travel as params, never spliced; `TestProfileParamsMatch` keeps the two files' parameter sets equal; rules are last-match-wins, so the read-allow after the read-deny re-opens a tree under `~/.crit`; `file-read-metadata` is allowed for directories only; the mach-lookup list is the six names the five servers need through hover, measured: logd, system.logger, notification_center, opendirectoryd libinfo and membership, FSEvents; `sandbox-exec` execs the server in place, so the pid is the server's). `backend_other.go` reports no backend elsewhere, and `Sandbox.Command` then runs the program plainly with the scrubbed environment. `Detect()` (process-wide; a definitive answer such as no sandbox-exec is cached, a failed self-test is reported as no backend and retried on the next call, and until it passes `Sandbox.Command` refuses to run anything rather than run it plainly; the self-test is `/usr/bin/true` under seatbelt) is what `Server.lspAvailable` consults: a PR review (`Focus.PRNumber > 0`) is somebody else's branch, so without a backend it offers no language server at all (`prFocusNeedsSandbox`), while working-tree and `--range` reviews run the servers unconfined there, as before, except a `Language.NeedsSandbox` language (Rust), which is offered nowhere without a backend. A `Language` declares `Env(ws)` to steer its own writes into `ws.Scratch` (gopls: `GOCACHE` and `GOPLSCACHE`), and `ExtraRoots(root, run)` with `run` the confined helper runner. `InitOptions` receives a `Workspace{Root, Scratch}` (under the depRoot fallback `Root` is the working tree). `Client.Initialize` sends `processId: null` on purpose: a node server given a real pid watches it with `kill(pid, 0)`, which the sandbox refuses, and exits a few seconds later with no message. `/api/config` reports `lsp_sandbox` (`"seatbelt"`, `""`) and `crit check` prints `LSP sandbox: ...`. There is no config key, flag or env var that disables confinement. **What the sandbox does not cover** (stated in the README): the environment of other same-uid processes is readable from inside it (`KERN_PROCARGS2` is not mediated by seatbelt, measured); DepRoot is readable under range focus. The one egress that remains is what a server answers, so `web/crit-lsp.js` renders hover markdown itself (`renderHoverMarkdown`: markdown-it with `html: false` and the `image` rule disabled, then `commentHtml.sanitize`), never through `commentMd`: a server-chosen `<img src>` would make the reviewer's browser carry a readable byte out. The contract is the canary (`internal/sandbox/canary_test.go`, `TestSandboxConfinesCanary`): an outside write, a tree write, TCP and UDP connects, exec of a planted tree file, exec of a copy of it made in the scratch and a secret read must all be denied confined and all succeed in the unconfined control; `CRIT_REQUIRE_SANDBOX=1` (set on the `sandbox-macos` job) turns a missing backend into a failure instead of a skip, and the real-server contract test compares the fixture tree before and after. Debugging denials: they show only live, `/usr/bin/log stream --predicate 'sender == "Sandbox"'` (never in `log show`; `/dev/dtracehelper` write denials are noise every binary produces). The debug spawn line names the backend, the scratch and the exec-denied trees.

Range-focus worktrees use a per-repository slot pool at `~/.crit/lsp/worktrees/<sha256(repoRoot)[:12]>/<n>`. OS file locks keep concurrent daemons on distinct slots; when a daemon acquires a slot, it clears that slot and sweeps other free slots, skipping any it cannot clear. Thus crash recovery occurs when a later daemon acquires a slot, not eagerly at daemon startup.

<important if="you are writing a plan, design doc, or implementation proposal, or about to commit">
Do not commit plan files to the repo — keep them as untracked local files (or in `/tmp`). This includes `*-plan.md`, `*-proposal.md`, and other AI-generated design docs. Repo history should contain implementation, not planning artifacts. Exception: test fixtures under `test/` that a test explicitly reads.
</important>

<important if="you need to build, test, lint, or run crit">

```bash
go build -o crit ./cmd/crit                           # Build
go test ./...                                         # Run all tests
gofmt -l .                                            # Check formatting (should be clean)
golangci-lint run ./...                               # Lint (should be clean)
make build-all                                        # Cross-compile to dist/
./crit                                                # Git mode (auto-detect changed files)
./crit test-plan.md                                   # Review specific file(s)
./crit --no-open --port 3000 test-plan.md             # Headless on fixed port
bash scripts/install-lsp-servers.sh                   # Pinned language servers (what CI uses)
CRIT_LSP_REAL=1 go test ./internal/lsp -run TestReal  # Real-server tests, incl. the cross-language contract
bash scripts/bench-lsp.sh main                        # LSP latency, base vs working tree (then benchstat)
```

A new LSP language needs a `realCases` entry in `internal/lsp/real_contract_manual_test.go`; the ungated `TestRealCasesCoverRegistry` fails without it. CI runs the contract (`lsp-real`) and gates on base-vs-PR latency (`lsp-bench`).
</important>

<important if="you need to know what crit subcommands do or are adding/modifying a CLI subcommand">

Subcommands are dispatched via `commandDispatch` in `main.go`. Anything not in the table falls through to `runReview`.

```
crit                          # Review git changes (starts daemon, blocks for feedback)
crit <file|dir> [...]         # Review specific files or directories (falls through to runReview)
crit review [...]             # Explicit review invocation (same as default)
crit live <url>               # Review a running web app in live mode (also: crit <url>)
crit preview <file.html>      # Review a local HTML file in preview mode (also: crit <file.html>); an Excalidraw scene (crit <file.excalidraw>) previews as a canvas
crit stop [--all]             # Stop daemon for current directory; --all stops every daemon
crit status [--json]          # Show review file path, daemon status, comment stats
crit resume [--list | <id>]   # Pick a stored review to reopen (interactive list of ~/.crit/reviews)
crit cleanup [--days N] [--force]  # Delete stale review files from ~/.crit/reviews/
crit pull [pr-number]         # Fetch GitHub PR comments into the review file
crit push [--dry-run] [--event <type>] [-m <msg>] [pr]  # Post review comments as a GitHub PR review
crit pr <num|url>             # Thin shim — forwards to `crit review --pr <n>`
crit comment <path>:<line[-end]> <body>         # Add a comment (no server needed)
crit comment --selector <css> [--route <path>] <body>  # Pin a DOM element (live or HTML preview)
crit comment --reply-to <id> [--resolve] <body> # Reply to a comment
crit comment --json [--file <path>] [--author <name>]  # Bulk add comments from JSON (stdin or --file; - = stdin)
crit config [--generate]      # Print resolved config (or starter template)
crit install <agent>          # Install integration config for an AI tool
crit plan [...]               # Plan-file workflow
crit plan-hook [--mode claude|codex]  # Internal hook used by agent plan flows
crit check                    # Self-check (env, git, gh availability)
crit _serve                   # Internal: foreground server (used by daemon spawn)
crit --version | -v           # Version
crit help | --help | -h       # Show help
```
</important>

<important if="you are working with config files (~/.crit.config.json or .crit.config.json) or adding a config key">

Two-level JSON config files, merged (project overrides global):

- **Global**: `~/.crit.config.json` — user-wide defaults
- **Project**: `.crit.config.json` in repo root — per-project overrides

Config keys: `port`, `host`, `no_open`, `quiet`, `output`, `author`, `base_branch`, `ignore_patterns`, `auto_viewed_patterns`, `default_markdown_view`, `agent_cmd`, `plan_approve_mode`, `cleanup_on_approve`, `notify_on_round_ready`, `disable_stats`, `no_update_check`, `no_integration_check`, `vcs`, `live_cookie`, `live_cookie_file`, `live_cdp_url`, `close_on_approve_after_ms`, `stale_review_days`, `remote_images`, `languages`, `lsp`, `lsp_worktree_max_mb`.

- `base_branch` overrides auto-detected default branch (used as diff base in git mode, and by `crit pull`/`crit push`/`crit comment`)
- `author` falls back to the configured VCS user name if not set
- `agent_cmd`, `plan_approve_mode`, `close_on_approve_after_ms`, `stale_review_days`, and `remote_images` are **global config only**; project-level config cannot override (security — prevents malicious repos from hijacking the agent command, weakening Claude Code permissions, forcing a reviewer's tab to auto-close, shortening review retention for every project, or making the reviewer's browser fetch agent-chosen URLs)
- `close_on_approve_after_ms` (default: unset/disabled) — auto-close the review tab N ms after Approve with no unresolved comments; negative values are treated as unset. Not included in `crit config --generate` scaffolding.
- `cleanup_on_approve` (default: `true`) — auto-delete review file when reviewer approves with no unresolved comments
- `stale_review_days` (default: `14`) — age in days after which the background sweep started by `crit review` / `crit plan` deletes an untouched review; unset or non-positive values use the default. Not included in `crit config --generate` scaffolding.
- `notify_on_round_ready` (default: `false`) — opt in to a desktop notification when a review round becomes ready for the human. On macOS, install `terminal-notifier` so the notification's click action opens the review URL; without it, clicking falls back to AppleScript `display notification`, which macOS attributes to Script Editor instead of the browser
- `remote_images` (default: `[]`) — hosts whose http(s) images and media the review page loads without a click (`"img.shields.io"`, `"*.example.com"` = subdomains only, `"*"` = any). Goes into the page CSP (`img-src`/`media-src`, `internal/server/csp.go`) and into index.html's `crit-remote-images` meta tag for `web/crit-remote-images.js`. Invalid entries are dropped with a stderr warning; a project-level value is ignored with a warning.
- `disable_stats` (default: `false`) — disable session stats recording to `~/.crit/stats.json`
- `ignore_patterns` are unioned (global + project both apply); types: `*.ext`, `dir/`, `exact.file`, `path/*.ext`
- `auto_viewed_patterns` are unioned (global + project both apply); matched client-side against file paths and applied once per launch to auto-mark matching files viewed (collapsed). No runtime default (empty). Plumbed through `/api/config` only — Go does no glob matching.
- `lsp` (default: `true`) — language-server features (hover, go-to-definition) for Go, TypeScript/JavaScript, Python, Terraform, PHP, Dart, Java and Rust files in the review UI. Each language activates when its server (`gopls`, `typescript-language-server`, `pyright-langserver`, `terraform-ls`, `intelephense`, `dart`, `jdtls`, `rust-analyzer`) is on PATH (the lookup is cached for 30s per PATH, so a server installed mid-session appears within that window). Mergeable from project config: the spawned binary names are fixed (PATH lookup, no path key), so a malicious repo cannot hijack the command.
- `lsp_worktree_max_mb` (default: `500`) — size cap (MB) for the sparse git worktree LSP builds for range/PR focus (see item 18 above). A commit whose checkout estimate exceeds this is skipped rather than checked out.
- `default_markdown_view` (`"diff"` | `"document"`, default unset = diff in git mode) — initial view for markdown files (Document/Diff toggle) in git mode. Project **overrides** global (scalar, not unioned). Invalid values are ignored with a stderr warning. No CLI flag. Plumbed through `/api/config` only.
- `languages` (object, default `{}`) — file pattern → review language: `"markdown"` (or `"md"`) sets `file_type: "markdown"`, `"text"` (or `plaintext`/`txt`/`plain`) turns highlighting off, `"auto"` keeps detection (lets a project undo a global rule), anything else is a Shiki grammar name sent to the frontend as the file's `lang` (wins over Pierre's detection and `LANGUAGE_OVERRIDES`). Unioned, project wins per pattern. Patterns match case-insensitively; the most specific match wins (an exact name or directory over any glob, then the longest pattern). Compiled in `ResolveDaemonCLIConfig` against `web/pierre/languages.json` (written by `scripts/build-pierre.mjs`): an unknown name is a startup error. Applied by `Session.SetLanguages` before the session is served; every `detectFileType` call takes the rules. Applies to git and files modes only (live/preview sessions return before `SetLanguages`, though the config is still validated). Patterns match repo-relative paths; a malformed glob is a startup error.
- `vcs` selects backend: `"git"` (default), `"sl"` (sapling), or `"jj"` (Jujutsu)
- `live_cookie` / `live_cookie_file` forward session cookies to the upstream app in live mode (global or project; prefer gitignored `live_cookie_file` e.g. `.crit/live-cookies.txt`). CLI: `crit live --cookie`, `--cookie-file`
- `live_cdp_url` reuses cookies from a local Chrome DevTools endpoint (global or project). CLI: `crit live --cdp-url`. Explicit `--cookie` values override CDP cookies with the same name.
- CLI flags override config file values
</important>

<important if="you are working with crit pull, crit push, or GitHub PR sync">

Requires `gh` CLI installed and authenticated.

- `crit pull` fetches PR review comments (RIGHT-side only) and merges them into the review file, deduplicating by author+lines+body
- `crit push` reads the review file and posts unresolved comments as a GitHub PR review
- `crit push --dry-run` shows what would be posted without creating the review
- `crit push --event approve` submits an approval; `--event request-changes` requests changes (default: `comment`)
- `crit push -m 'message'` adds a review-level body message
- PR number auto-detected from current branch, or pass explicitly: `crit pull 42`
- `crit pull` dedups imported GitHub PR comments by GitHubID (preferred) or author+lines+body via `mergeGHComments`/`mergeGHCommentsScoped` — repeated pulls must not create duplicates.
</important>

<important if="you are writing, running, or modifying Playwright E2E tests in test/e2e/">

The `test/e2e/` directory contains Playwright tests against a real compiled `crit` binary — no mocking.

### Running

```bash
make e2e                                              # Full suite
cd test/e2e && npx playwright test tests/comments.spec.ts  # One file
cd test/e2e && npx playwright test --headed                # Visible browser
E2E_DEBUG=1 make e2e                                  # Enable video + trace capture on failure
make e2e-report                                       # View HTML report with screenshots
```

### Projects

Ten Playwright projects. Test naming convention determines which project runs which file:

| Project | Port | Fixture | Test glob |
| --- | --- | --- | --- |
| `git-mode` | 3123 | `setup-fixtures.sh` (git repo + feature branch) | `*.spec.ts` (excludes other suffixes) |
| `mobile` | 3123 (3131 under `run.sh`) | `setup-fixtures.sh` (reuses a git-mode fixture) at 375x812, `hasTouch: true` | `*.mobile.spec.ts` |
| `file-mode` | 3124 | `setup-fixtures-filemode.sh` (plain files, no git) | `*.filemode.spec.ts` |
| `single-file-mode` | 3125 | `setup-fixtures-singlefile.sh` (one markdown file) | `*.singlefile.spec.ts` |
| `multi-file-mode` | 3127 | `setup-fixtures-multifile.sh` (code + markdown files) | `*.multifile.spec.ts` |
| `range-mode` | 3128 | `setup-fixtures-range-mode.sh` (`--range A..B` stacked git) | `*.rangemode.spec.ts` |
| `live-mode` | 3129 | `setup-fixtures-livemode.sh` (Go upstream + crit live) | `*.livemode.spec.ts` |
| `preview-mode` | 3126 | `setup-fixtures-preview.sh` (a lone Excalidraw scene, opened as a canvas) | `*.previewmode.spec.ts` |
| `perf` | 3134 | `setup-fixtures-perf.sh` (300 files + large markdown) | `*.perf.spec.ts` |
| `huge` | 3136 | `setup-fixtures-huge.sh` (~2,500 files; document taller than 2^22px) | `*.huge.spec.ts` |

The `mobile` project shares a git-mode fixture. `run.sh` runs git-mode as two shards on two fixtures (3123, 3131) and starts mobile on the 3131 fixture only after git shard 2/2 finishes, so the two never race on shared comment state (both `DELETE /api/comments` in `beforeEach`).

`run.sh` starts each project as soon as its own fixture answers `/api/session` (it fails fast if a fixture exits or isn't ready within `E2E_READY_TIMEOUT`, default 300s). Fixture scripts must use the `lib.sh` lifecycle helpers — `e2e_cleanup_install`, `e2e_cleanup_add <tmp dirs>`, `e2e_spawn` for helper servers, `e2e_serve "$CRIT_BIN" _serve …` instead of `exec` — so a SIGTERM from `run.sh`/Playwright stops crit and deletes the temp dirs. `e2e_export_fake_home` also sets `CRIT_NO_INTEGRATION_CHECK=1` and `CRIT_NO_UPDATE_CHECK=1`. Each `run.sh` project writes its screenshots and traces to `test-results/<name>/` (`git-1`, `mobile`, …), and `run.sh` merges their `.last-run.json` files so `make e2e-failed` reruns every failure. Generate fixture files with shell builtins or one `awk`, never a process per file (Git Bash on Windows makes each spawn ~20-50x slower). `perf`, `huge` and `share-transport` fail on CI when a test only passes on retry (`failOnFlakyTests`).

CI runs E2E on PRs via `.github/workflows/test.yml`; a separate `coverage.yml` uploads unit coverage on push to `main`. Failed test artifacts are uploaded.

### Best practices

- **Never `waitForTimeout` / `setTimeout`** for state. Use auto-retrying assertions (`toPass()`, `toHaveClass()`, `toBeVisible()`). Sleep is OK only inside polling loops where you're already retrying.
- **Never `.count()` followed by `expect(count).toBe(N)`** — that's a snapshot. Use `await expect(locator).toHaveCount(N)` or wrap in `toPass()`.
- **Always import shared helpers from `./helpers`** (the file is `test/e2e/tests/helpers.ts`, plus `range-helpers.ts` for range-mode tests): `clearAllComments`, `loadPage`, `mdSection`, `goSection`, `jsSection`, `switchToDocumentView`, `dragBetween`, `clearFocus`, `addComment`, `getMdPath` (and `rangeFixture`, `ensureRangeFocus`, `ensureStackedFocus` from `range-helpers`). Don't redefine locally. Use `Page` types, not `any`.
- **Always call `clearAllComments(request)` in `beforeEach`** — server persists comments across tests. This calls `DELETE /api/comments` (bulk endpoint).
- **Markdown defaults**: git mode → diff view (call `switchToDocumentView()`); file mode → document view (no toggle).
- **Parallel execution**: projects run in parallel via shell. Within a project, tests run sequentially (`workers: 1`) — don't change this; they share server state.
- **Scroll before interact**: in file-mode (multiple files below the fold), call `scrollIntoViewIfNeeded()` before hover/click/drag.
- **CSS selectors**: check existing tests for class names (e.g. `.tree-comment-badge`, not `.tree-file-comments`).
</important>

<important if="you are modifying crit pull, crit push, GitHub PR comment sync, the review-file ↔ GitHub roundtrip, or anything in `github.go` / `pr_cache.go` / `pr_fetch_test.go` / `push_buckets.go` / `comment_cli.go` reply handling">

`roundtrip_integration_test.go` (build tag `e2e_github`) exercises the crit ↔ GitHub PR roundtrip against a real sandbox PR. When modifying pull/push, GitHub-comment-bucket logic, reply posting, or `mergeGHComments*` dedup:

1. Run: `make e2e-roundtrip` (or `./scripts/e2e-roundtrip.sh -run <TestName> -v` for one scenario)
2. Add new `TestRoundtrip_<Name>` scenarios for new state transitions — see `test/roundtrip/README.md` for authoring notes
3. If a scenario is currently `t.Skip`'d against an issue and your change fixes the underlying bug, REMOVE the skip and run the scenario

Requires `gh` authenticated and `CRIT_ROUNDTRIP_REPO=<owner>/crit-roundtrip-sandbox` exported. Each scenario opens-then-closes a real PR (~10-25s each, ~100s suite). Tests are local-only (build tag keeps them out of CI / default `go test ./...`).
</important>

<important if="you are adding or modifying HTTP API endpoints in server.go">

All routes wrapped with `s.withReady` return 503 until session init completes — except `/api/health`.

Session-scoped:

- `GET  /api/health` — liveness probe (no readiness gate; used for daemon health checks); `{status, browser_clients, api_version}` — bump `APIVersion` only for breaking HTTP API changes; missing `api_version` = 0
- `POST /api/shutdown?pid=<daemon pid>` - graceful stop, same path as SIGTERM; CLI-only (403 on `Sec-Fetch-Site`/`Origin`), 409 when `pid` is another daemon's (checked before readiness, so also during init)
- `GET  /api/session` — session metadata
- `GET  /api/config` — `{version, latest_version, ...}`
- `GET  /api/review-cycle` — review-cycle metadata (round number, edits-since-last)
- `POST /api/finish` — write review file, return prompt for agent
- `GET  /api/events` — SSE stream (file-changed, edit-detected, server-shutdown)
- `GET  /api/wait-for-event` — long-poll until finish (used by `crit` daemon mode)
- `POST /api/round-complete` — agent signals all edits done; triggers new round
- `…/api/focus` — set/clear focus (file or range scope)
- `…/api/picker` — file-picker UI backend
- `POST /api/agent/request` — send comment to configured `agent_cmd`
- `GET  /api/branches` — list local branches (for base-branch picker)
- `GET|POST /api/base-branch` — read/update active base branch
- `GET  /api/commits` — list commits between base ref and HEAD (git mode only)
- `GET  /api/files/list` — list session files (lighter than `/api/session`)
- `GET  /api/files/comments` — every file's visible comments keyed by path (`?round=N` in files mode); one request instead of one per file
- `GET|POST /api/comments` — list/add review-level comments
- `PUT|DELETE /api/review-comment/{id}` (and `/replies[/{rid}]`, `/resolve`) — review-comment CRUD

File-scoped (require `?path=X`):

- `GET  /api/file?path=X` — file content + metadata
- `GET  /api/file/diff?path=X` — diff hunks (git diff for code; inter-round diff for markdown)
- `GET|POST /api/file/comments?path=X` — list/add comments (10MB body limit on POST)
- `GET  /api/lsp/hover?path=X&line=N&char=M` — language-server hover markdown for a position in a covered file (Go / TS / JS / Python / Terraform / PHP; line 1-based, char 0-based UTF-16); adds `local_env: true` under range focus for a language whose third-party answers come from the local environment
- `GET  /api/lsp/definition?path=X&line=N&char=M` — definition locations, each with an inline peek when the target is under repo root or an installed language's extra roots (GOROOT / GOMODCACHE / global `node_modules`) (whole file ≤2000 lines; ±100-line window + `peek_truncated` above that). `path` is repo-relative from the review pane, or absolute for chained jumps from the peek popup — absolute paths are accepted ONLY under those same roots (403 otherwise); never widen this into a general file API.
- `GET  /api/lsp/references?path=X&line=N&char=M` — reference locations (declaration included), sorted by path+line, capped at 200 (`truncated: true` beyond). Same path rules and peek roots as definition, but with small peek windows (whole file ≤50 lines; ±10-line window above that) since lists can be long.
- `PUT|DELETE /api/comment/{id}?path=X` — update or delete (10MB body limit on PUT)
- `POST|PUT|DELETE /api/comment/{id}/replies[/{rid}]?path=X` — reply CRUD
- `PUT /api/comment/{id}/resolve?path=X` — set resolved state

Static: `GET /files/<path>` — serve files from repo root (path traversal protected). `GET /custom.css` — the user's `~/.crit/custom.css` (204 when absent or unusable). `GET /` — embedded frontend assets. `GET /view?path=X&line=N` — the same `index.html` shell booting `web/crit-view.js` (not readiness-gated; the page polls `/api/session`): one whole repo file on Pierre with Shiki + LSP, read-only — the peek popup's "Open full file" link. It loads the file through `/api/file`, whose out-of-session fallback (`GetFileSnapshotOutsideSession`) reads `Focus.HeadSHA` under range/PR focus and the working tree otherwise, matching what the review pane and the LSP worktree show.
</important>

<important if="you are modifying server security, request handling, or path-validation logic">

- Server binds to `127.0.0.1` by default. Non-loopback listen or any `public_url` refuses to start unless `--allow-unauthenticated-network` / `CRIT_ALLOW_UNAUTHENTICATED_NETWORK=1` is set (CLI/env only — never project config). Prefer SSH `-L`, Tailscale Serve to loopback, or Docker `-p 127.0.0.1:port:port`.
- State-changing requests (POST/PUT/PATCH/DELETE) with a `Sec-Fetch-Site` header must be `same-origin`; `cross-site` and every other value are rejected. Without `Sec-Fetch-Site` (browsers lacking Fetch Metadata), `Origin` — or `Referer` when `Origin` is absent — must name this server: its host:port equals the request `Host`, or it is the `--public-url` origin (scheme, hostname and effective port all match); `Origin: null` and foreign values are rejected. Only a request with none of the three headers is treated as a non-browser client (CLI/curl/agent) and allowed, so Go-side HTTP callers must never set `Origin`/`Referer`. CSRF defense against malicious pages posting to loopback (`checkSecFetchSite`). Complements `checkHost` (DNS-rebinding); does not authenticate network clients.
- `/files/` validates paths, blocks `..` traversal, verifies resolved path stays within repo root
- Body size: 10MB for comments via `http.MaxBytesReader`
- HTTP server: `ReadTimeout: 15s`, `IdleTimeout: 60s` (no `WriteTimeout` — SSE needs open connections)
- Comment renderer uses `html: true` then DOMPurify with a pinned GitHub-compatible allowlist (`web/comment-html.js`) before `innerHTML` — never trust raw comment HTML
- Review page shells (`/`, `/index.html`, `/live`, `/preview`, `/themes`, `/themes.html`) go through `serveShell` (`internal/server/csp.go`), which sends a Content-Security-Policy: `script-src 'self' 'wasm-unsafe-eval'` plus a hash of each inline `<script>` (computed per response, so editing an inline script needs no hash update; inline event handlers would break), `connect-src 'self'`, `form-action 'self'`, `frame-src 'self' http: https:` (live mode's frame navigates wherever the framed app goes), and `img-src`/`media-src` limited to `'self' data: blob:` plus `remote_images`; it also sends `X-DNS-Prefetch-Control: off` so link hostnames aren't resolved on render. `/preview-content` (the previewed HTML) and the live proxy's pages are outside this policy. Rendered HTML must pass `window.crit.remoteImages.rewriteHtml` before `innerHTML` so blocked remote images show a click-to-load placeholder instead of a CSP-blocked broken image; a click loads the image in a sandboxed iframe from `GET /remote-image?src=` (its own strict CSP). Never add an outside origin to `connect-src` or `img-src`: content on this page may be written by an agent, and any request it can trigger is a way to send data out
- Document renderer uses `html: true` (GitHub-like raw HTML in reviewed markdown), but the reviewed file is repo-controlled and renders on the API's origin, so two passes guard it: `web/document-html.js` (`window.crit.documentRawHtml`) runs html_block tokens and inline runs with html_inline through DOMPurify at render time (no `<style>`/`<form>`/`style=`, author classes/ids prefixed `user-content-`, word-diff HTML cleaned again via `sanitizeRendered`), and `buildMarkdown` then runs every line block through `web/crit-document-html.js` (`window.crit.documentHtml`: DOMPurify defaults plus forbidden form controls, embeds, `style`, `base`/`meta`/`link`) whenever the document has raw HTML tokens. Never insert rendered document HTML that bypasses them
</important>

<important if="you are modifying web/ — app.js, style.css, theme.css, or index.html">

Frontend split: `index.html` (HTML shell), `app.js` (all logic), `style.css` (layout/components), `theme.css` (theme variables).

User stylesheet: `~/.crit/custom.css` (`config.CustomCSSPath()`) is served at `GET /custom.css` and linked as `<link id="critCustomCSS">`, which must stay the last stylesheet in `index.html` and `themes.html` (the live bootstrap inserts `style-live.css` before it). The Settings "Custom CSS" card reads `custom_css_path` / `custom_css_exists` from `/api/config`; the "Use custom CSS" switch (`customCSS` setting) disables the link via `crit-theme-palette.js`. `data-crit-mode` (`light` | `dark`) on `<html>` is for user stylesheets, so keep it and the `--crit-*` variables stable.

### Multi-file state model

Three top-level globals in `app.js`: `session` (mode, branch, base_ref, review_round, files), `files` (per-file render state with comments, lineBlocks), `activeForms` (multiple comment forms can be open simultaneously). See top of `app.js` for shapes.

### Source line mapping (markdown)

1. Parse with `markdown-it` to get tokens with `token.map` (source line ranges)
2. `buildLineBlocks()` dispatches to per-token-type handlers: `handleFenceToken`, `handleListToken`, `handleTableToken`, `handleBlockquoteToken`
3. Container tokens (lists, tables, blockquotes) are drilled into — each item/row/child becomes its own block
4. Code blocks (`fence` tokens) split into per-line blocks, highlighted by Shiki (`crit-code-highlight.js`; grammars tokenized in Pierre's worker pool while the file loads)
5. Each block gets a gutter entry with its source line number(s)
6. Comments are keyed by `end_line` and displayed after their referenced block

### Diff rendering (code files)

`@pierre/diffs` renders every diff and code file (`web/crit-pierre-view.js` wraps CodeView, `web/crit-pierre-adapter.js` maps Crit's model). Pierre's DOM lives in open shadow roots: lines are `[data-line]`, gutters `[data-column-number]`, the hover `+` is `[data-utility-button]`. Crit content (header, comment cards, forms, rendered documents) is light-DOM annotations. Don't reach into the shadow DOM except through the existing helpers (selection, quote highlights, line tints).

### Known complexities

- `markdown-it` token.map quirks: last list item often claims a trailing blank line — code trims trailing blank lines from item ranges.
- Table separators (`|---|---|`): not in tokens, appear as gap lines. Detected via regex and hidden with CSS.
- Table rows remain separate source blocks for comments. Document view groups
  them into one native auto-layout `<table>`; rendered diff paths retain
  standalone row HTML as a compatibility fallback.
- CodeView virtualizes the file list: an off-screen file has no DOM. Navigate through `pierreView.scrollToFile/scrollToLine` (or the tree) rather than assuming a file's elements exist. Only a mounted rendered document keeps the classic `#file-section-<path>` wrapper.
- E2E: act on Pierre lines through the helpers (`hoverLine`, `openLineComment`, `revealFile`); they scroll the line into view and settle first.
</important>

<important if="you are changing any agent-*.js, crit-agent.js, or agent-marker.css in web/">

These files are the scripts crit injects into live/preview iframes — the canonical set + order is `agentScriptFiles` in `server.go`, plus `agent-marker.css` (served at `/agent-marker.css`). **crit-web vendors them verbatim** into `crit-web/priv/static/preview-agent/` so DOM anchoring stays byte-identical across both renderers.

When you change any of these files here:

1. Re-sync into crit-web: run `crit-web/scripts/sync-preview-agent.sh` (copies the 8 files from `../crit/web/`).
2. Commit the change in **both** repos.

crit-web's drift-guard test `test/crit_web/preview_agent_sync_test.exs` fails loudly if the vendored copies diverge (and skips when the sibling `crit/` checkout is absent, e.g. CI). Don't hand-edit `crit-web/priv/static/preview-agent/*` — always re-sync from here.
</important>

<important if="you are adding CSS variables or modifying theme.css">

Header has a 3-button theme pill (System / Light / Dark):

- No `data-theme` attribute → system preference via `prefers-color-scheme`
- `data-theme="light"` / `data-theme="dark"` → explicit override
- CSS vars are set in `:root` (dark fallback), `@media (prefers-color-scheme: light) html:not([data-theme])`, `[data-theme="dark"]`, and `[data-theme="light"]` blocks. **Define every new variable in all four blocks.**
- Theme choice persisted via `crit-settings` cookie (`theme` key, `"system"` | `"light"` | `"dark"`).
- Use CSS custom properties from `theme.css` for all colors. Never hardcode hex values.
</important>

<important if="you are modifying multi-round logic, round-complete, or finish handling">

When the agent runs `crit` again (or calls `POST /api/round-complete`):

- **Markdown files**: snapshot content, carry forward unresolved comments, re-read from disk
- **Code files**: re-run git diff against base ref to get updated hunks
- **File list**: re-run `ChangedFiles()` to detect new/removed files
- Waiting modal shows live count of file edits while the agent works
- Diff toggle for markdown shows inter-round changes
</important>

<important if="you are modifying daemon spawning, session lookup, or ~/.crit/sessions/">

`crit` manages a background daemon for seamless multi-round reviews:

1. **First `crit`**: starts background daemon (`crit _serve`), opens browser, blocks for feedback
2. **Subsequent `crit`**: connects to existing daemon (same cwd + args), signals round-complete, blocks
3. **`crit plan.md`**: looks up daemon by hash(cwd + "plan.md") — reuses if alive, starts new if dead
4. **Ctrl+C**: kills the daemon the client started
5. **`crit stop`**: stops daemon for current cwd; `crit stop --all` stops every daemon. Both ask for a graceful stop via `POST /api/shutdown` first and fall back to signals
6. **Approve**: the approving client asks for `POST /api/shutdown`, waits for the daemon to exit, and only then applies `cleanup_on_approve`, under the session lock and only if no other daemon took the key over. A stopping daemon can still write the review, so never remove it earlier
7. **Lifetime**: daemon runs until approved or killed (Ctrl+C, `crit stop`, or SIGINT/SIGTERM/SIGHUP). No idle timeout — walking away from a review session is fine.

### Deferred initialization & readiness

The daemon signals readiness (via OS pipe) as soon as the HTTP port is bound, but session init (git, file reads) continues in the background. Until `SetSession()` is called, most endpoints return **503 Service Unavailable**.

**Any client connecting to a daemon must poll `/api/session` until it stops returning 503 before calling other endpoints.** See `runReviewClient` and `runReviewClientRaw` for the canonical readiness loop. Skipping this poll causes races where endpoints return 503, and error-fallback paths may silently allow/approve when they shouldn't.

### Session registry

Daemon state in `~/.crit/sessions/`, one file per session.
- Git mode (no args): `sha256(cwd + "\0" + branch)[:12]`
- File mode (args present): `sha256(cwd + "\0" + args...)[:12]` (branch excluded — file reviews aren't branch-dependent)

Session file: `{"pid", "port", "cwd", "args", "branch", "review_path", "started_at"}`. Review data lives at `~/.crit/reviews/<key>.json` (same key).

`crit _serve` runs the server in foreground (used by daemon spawning, not user-facing).

### Resuming a dead session

The session file is deleted as soon as its daemon dies, so a stopped session can only be found through its review folder. `review.json` therefore records `cwd` alongside `cli_args`: the session key is a hash of the cwd, so the directory cannot be recovered from the key. `crit resume` lists the folders under `~/.crit/reviews/` and hands the chosen key to `crit --session <id>`, which rebuilds the `_serve` argv (`daemonArgsForReconnect`) and respawns the daemon in the recorded directory via `StartDaemonInDir`. Reviews written before the `cwd` field existed resume in the current directory, as they always did.
</important>

<important if="you are reviewing code or evaluating audit findings for this project">

Calibrate against the tool's actual scale before flagging issues. False-positive filters:

- **"Real problem at this scale?"** Localhost-only, single-user CLI. Patterns that matter for cloud services (context propagation, map-based lookups, connection pooling) often don't apply. Typical sessions: 5–50 files, <50 comments.
- **"Does the execution model make this possible?"** JavaScript is single-threaded — there are no race conditions between synchronous scope assignments and async fetches. Verify the threading model before claiming races.
- **"Realistic inputs?"** Markdown files can be 10,000+ lines (AI-generated plans) — perf concerns for large markdown are legitimate. Perf concerns for file lists or comment lists are not.
- **"Simpler than the duplication?"** For a single-file vanilla JS app and a flat Go CLI, inline code is often clearer than extracted helpers. Don't abstract for fewer than 3 call sites.

Project-specific calibration:

- **Unexport what isn't needed.** This is `package main` (a binary, not a library). If a function/type is only used within the package, it should be unexported.
- **Don't add `context.Context` to local git operations.** All git commands here are read-only local ops (diff, status, log, rev-parse). They complete in milliseconds and don't touch the network. The one path that benefits from context (`fileDiffUnifiedCtx` for lazy loading) already has it.
- **O(n) scans over file lists are fine.** A linear scan of `fileByPathLocked` is nanoseconds. Don't add map indices unless profiling shows a real bottleneck.
- **Mechanical duplication can be OK.** Comment CRUD (review vs file-scoped) is structurally identical but stable. Don't abstract stable boilerplate unless adding new operations would grow the duplication.
- **Don't fight browser built-ins.** `EventSource` auto-reconnects natively. `<details>`/`<summary>` handles keyboard natively. Don't reimplement.
</important>

<important if="you are about to claim work is complete — pre-completion checklist">

These issues recur in AI-generated code for this project. Only items NOT caught by automated tooling (golangci-lint, ESLint, Stylelint, axe-core) are listed.

### Go backend
1. Forgetting to clear review-level comments when clearing file comments
2. Missing fields in struct construction (silent data loss)
3. Creating wrapper functions that just delegate
4. Inline reimplementation of existing helper functions
5. Mixing `git status --porcelain` and `git diff --name-status` inconsistently
6. Not validating daemon health check response body

### Frontend JS
1. Missing `aria-label` on icon-only buttons (axe-core catches in E2E, but prevent at source)
2. Not checking `response.ok` after `fetch()`
3. Not resetting navigation state on context changes
4. SSE handlers re-fetching more data than changed
5. Async operations without dedup guards when triggerable from multiple sources
6. `.remove()` on elements with CSS exit animations (use animationend)

### Frontend CSS
1. Not defining new CSS variables in all 4 theme blocks
2. Leaving dead selectors after renaming CSS classes or DOM IDs
3. Referencing undefined CSS variables (check-css-vars.sh catches in pre-commit)
</important>

<important if="you are compacting context or summarizing this session">

Always preserve:
- The list of files modified in this session
- Any unresolved review comments or crit feedback
- The current phase of any multi-phase workflow (review, ship, audit)
- Which worktree you're working in
</important>
