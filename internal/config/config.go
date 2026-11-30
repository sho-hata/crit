package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/sho-hata/crit/internal/flock"
	"github.com/sho-hata/crit/internal/userdirs"
	"github.com/sho-hata/crit/internal/vcs"
)

// Config holds all configuration values from config files.
type Config struct {
	Port               PortRange `json:"port,omitzero"`
	Host               string    `json:"host,omitempty"`       // listen host (default 127.0.0.1)
	PublicURL          string    `json:"public_url,omitempty"` // advertised base URL (global-only; e.g. tailscale serve)
	NoOpen             bool      `json:"no_open,omitempty"`
	OpenCmd            string    `json:"open_cmd,omitempty"`
	Quiet              bool      `json:"quiet,omitempty"`
	Output             string    `json:"output,omitempty"`
	Author             string    `json:"author,omitempty"`
	BaseBranch         string    `json:"base_branch,omitempty"`
	IgnorePatterns     []string  `json:"ignore_patterns,omitempty"`
	AutoViewedPatterns []string  `json:"auto_viewed_patterns,omitempty"`
	// DefaultMarkdownView selects the initial view for files that support
	// document view (markdown with the Document/Diff toggle) in git mode.
	// Allowed values: "diff" | "document". Empty (unset) keeps today's
	// behavior: diff in git mode, document in file mode. Project overrides
	// global (scalar, not unioned). No CLI flag.
	DefaultMarkdownView string `json:"default_markdown_view,omitempty"`
	// RemoteImages lists the hosts whose http(s) images and media the review
	// page loads without a click: "img.shields.io", "*.githubusercontent.com"
	// (subdomains only), or "*" for any host. Every other remote image shows
	// a click-to-load placeholder, and the page's Content-Security-Policy
	// blocks it. Global-only: an agent can write the project config, and
	// loading a URL it wrote sends whatever the URL encodes to that host.
	RemoteImages       []string `json:"remote_images,omitempty"`
	NoIntegrationCheck bool     `json:"no_integration_check,omitempty"`
	NoUpdateCheck      bool     `json:"no_update_check,omitempty"`
	AgentCmd           string   `json:"agent_cmd,omitempty"`
	// PlanApproveMode selects the Claude Code permission mode after a plan-hook
	// approval. Global-only so a repository cannot weaken a user's permission
	// policy. Empty leaves Claude Code's current behavior unchanged.
	PlanApproveMode  string `json:"plan_approve_mode,omitempty"`
	CleanupOnApprove *bool  `json:"cleanup_on_approve,omitempty"`
	// NotifyOnRoundReady controls desktop notifications when a review round
	// becomes ready for the human. Defaults to false when unset (opt-in).
	NotifyOnRoundReady *bool `json:"notify_on_round_ready,omitempty"`
	// LSP controls language-server features (hover, go-to-definition) in the
	// review UI. Defaults to true when unset; features only activate for
	// languages whose server binary is on PATH. Mergeable from project config —
	// the spawned binary names are fixed, so a repo cannot hijack the command.
	LSP *bool `json:"lsp,omitempty"`
	// LSPWorktreeMaxMB caps the size (in MB) of the sparse git worktree built
	// to back LSP for range/PR focus (see internal/server syncLSPRoot).
	// Defaults to 500 when unset; over the limit, LSP is skipped for that
	// commit rather than checking out an oversized worktree.
	LSPWorktreeMaxMB *int `json:"lsp_worktree_max_mb,omitempty"`
	DisableStats     bool `json:"disable_stats,omitempty"`
	// StaleReviewDays is global-only because the background sweep deletes
	// reviews from every project, not just the current one.
	StaleReviewDays *int `json:"stale_review_days,omitempty"`
	// CloseOnApproveAfterMs, when set, auto-closes the review tab this many
	// milliseconds after an Approve. Global-only (like open_cmd/agent_cmd) so
	// a project repo cannot force tabs to close. Nil means disabled; the CLI
	// treats negative values as disabled too (see CloseOnApproveAfterMsEnabled).
	CloseOnApproveAfterMs *int              `json:"close_on_approve_after_ms,omitempty"`
	VCS                   string            `json:"vcs,omitempty"` // preferred VCS backend: "git", "sl", "jj"
	LiveCookie            string            `json:"live_cookie,omitempty"`
	LiveCookieFile        string            `json:"live_cookie_file,omitempty"`
	LiveCDPURL            string            `json:"live_cdp_url,omitempty"`
	Prompts               map[string]string `json:"prompts,omitempty"`
	// Languages maps file patterns (MatchPattern syntax) to the language Crit
	// reviews matching files as: "markdown" for a document view, "text" for
	// no highlighting, or a Shiki grammar name. Global and project maps are
	// unioned; the project wins for the same pattern. Validated at startup
	// against the grammars in web/pierre/languages.json.
	Languages map[string]string `json:"languages,omitempty"`
	// Hooks are shell commands/scripts executed at the same finish lifecycle
	// points as prompt templates (on_finish_unresolved / on_finish_approved,
	// optionally mode-suffixed :files/:diff/:live/:preview). Values use the
	// inline:/file: forms like prompts, but resolve to an executable instead of
	// template text. Project-level hooks are gated by the same trust flow as
	// project prompts (they run arbitrary code).
	Hooks map[string]string `json:"hooks,omitempty"`
}

// CleanupOnApproveEnabled returns whether review files should be cleaned up
// when a review is approved. Defaults to true if not explicitly set.
func (c Config) CleanupOnApproveEnabled() bool {
	if c.CleanupOnApprove != nil {
		return *c.CleanupOnApprove
	}
	return true
}

// CloseOnApproveAfterMsEnabled reports whether auto-close-after-approve is
// enabled and, if so, the configured delay in milliseconds. Disabled when the
// key is absent (nil) or set to a negative value.
func (c Config) CloseOnApproveAfterMsEnabled() (ms int, enabled bool) {
	if c.CloseOnApproveAfterMs == nil {
		return 0, false
	}
	if *c.CloseOnApproveAfterMs < 0 {
		return 0, false
	}
	return *c.CloseOnApproveAfterMs, true
}

// LSPEnabled returns whether language-server features (hover, definition)
// are enabled. Defaults to true if not explicitly set.
func (c Config) LSPEnabled() bool {
	if c.LSP != nil {
		return *c.LSP
	}
	return true
}

// defaultLSPWorktreeMaxMB is LSPWorktreeSizeLimitMB's fallback when the
// config key is unset.
const defaultLSPWorktreeMaxMB = 500

// LSPWorktreeSizeLimitMB returns the configured size limit (in MB) for the
// range/PR-focus LSP worktree, defaulting to 500 when unset.
func (c Config) LSPWorktreeSizeLimitMB() int {
	if c.LSPWorktreeMaxMB != nil {
		return *c.LSPWorktreeMaxMB
	}
	return defaultLSPWorktreeMaxMB
}

// DefaultStaleReviewDays is the background sweep age when stale_review_days is unset.
const DefaultStaleReviewDays = 14

// StaleReviewDaysOrDefault returns the idle age in days after which the
// background sweep deletes a review. Unset or non-positive values fall back to
// DefaultStaleReviewDays.
func (c Config) StaleReviewDaysOrDefault() int {
	if c.StaleReviewDays == nil || *c.StaleReviewDays < 1 {
		return DefaultStaleReviewDays
	}
	return *c.StaleReviewDays
}

// NotifyOnRoundReadyEnabled returns whether desktop notifications should fire
// when a review round becomes ready. Defaults to false if not explicitly set.
func (c Config) NotifyOnRoundReadyEnabled() bool {
	if c.NotifyOnRoundReady != nil {
		return *c.NotifyOnRoundReady
	}
	return false
}

// String returns a human-readable JSON representation of the resolved config.
func (c Config) String() string {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return "{}"
	}
	return string(data) + "\n"
}

// DefaultConfigString returns a JSON template with all config keys present.
func DefaultConfigString() string {
	return defaultConfig().String()
}

// defaultConfig returns a config template with all keys present.
func defaultConfig() generatedConfig {
	return generatedConfig{
		Port:       0,
		Host:       "127.0.0.1",
		NoOpen:     false,
		OpenCmd:    "",
		Quiet:      false,
		Output:     "",
		Author:     "",
		BaseBranch: "",
		IgnorePatterns: []string{
			"*.lock",
			"*.min.js",
			"*.min.css",
			".crit/",
		},
		AutoViewedPatterns:  []string{},
		DefaultMarkdownView: "",
		RemoteImages:        []string{},
		AgentCmd:            "",
		PlanApproveMode:     "",
		CleanupOnApprove:    true,
		NotifyOnRoundReady:  false,
		LSP:                 true,
		LSPWorktreeMaxMB:    defaultLSPWorktreeMaxMB,
		StaleReviewDays:     DefaultStaleReviewDays,
		VCS:                 "",
		Prompts:             map[string]string{},
		Hooks:               map[string]string{},
		Languages:           map[string]string{},
	}
}

// generatedConfig is like Config but without omitempty, so all keys appear in output.
type generatedConfig struct {
	Port                int      `json:"port"`
	Host                string   `json:"host"`
	PublicURL           string   `json:"public_url"`
	NoOpen              bool     `json:"no_open"`
	OpenCmd             string   `json:"open_cmd"`
	Quiet               bool     `json:"quiet"`
	Output              string   `json:"output"`
	Author              string   `json:"author"`
	BaseBranch          string   `json:"base_branch"`
	IgnorePatterns      []string `json:"ignore_patterns"`
	AutoViewedPatterns  []string `json:"auto_viewed_patterns"`
	DefaultMarkdownView string   `json:"default_markdown_view"`
	RemoteImages        []string `json:"remote_images"`
	NoIntegrationCheck  bool     `json:"no_integration_check"`
	NoUpdateCheck       bool     `json:"no_update_check"`
	DisableStats        bool     `json:"disable_stats"`
	AgentCmd            string   `json:"agent_cmd"`
	PlanApproveMode     string   `json:"plan_approve_mode"`
	CleanupOnApprove    bool     `json:"cleanup_on_approve"`
	NotifyOnRoundReady  bool     `json:"notify_on_round_ready"`
	LSP                 bool     `json:"lsp"`
	LSPWorktreeMaxMB    int      `json:"lsp_worktree_max_mb"`
	// StaleReviewDays is included (unlike close_on_approve_after_ms) because
	// scaffolding the default 14 is safe — the sweep already uses that value
	// when the key is unset. close_on_approve_after_ms is omitted because a
	// scaffolded 0 would enable auto-close.
	StaleReviewDays int               `json:"stale_review_days"`
	VCS             string            `json:"vcs"`
	Prompts         map[string]string `json:"prompts"`
	Hooks           map[string]string `json:"hooks"`
	Languages       map[string]string `json:"languages"`
}

func (c generatedConfig) String() string {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return "{}"
	}
	return string(data) + "\n"
}

// GeneratedConfig is the printable default config template.
type GeneratedConfig = generatedConfig

// DefaultConfig returns the starter config template for `crit config`.
func DefaultConfig() GeneratedConfig {
	return defaultConfig()
}

// ConfigPresence tracks which fields were explicitly present in a JSON config file.
// This allows distinguishing "not set" from "explicitly set to empty/zero".
type ConfigPresence struct {
	IgnorePatterns     bool
	AutoViewedPatterns bool
	NoOpen             bool
	Quiet              bool
	NoIntegrationCheck bool
	NoUpdateCheck      bool
	DisableStats       bool
	CleanupOnApprove   bool
	NotifyOnRoundReady bool
}

// LoadConfigFile reads and parses a single JSON config file.
// Returns a zero Config and empty presence if the file doesn't exist.
func LoadConfigFile(path string) (Config, ConfigPresence, error) {
	var cfg Config
	var presence ConfigPresence
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, presence, nil
		}
		return cfg, presence, err
	}

	// Detect which keys are explicitly present in the JSON
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return cfg, presence, fmt.Errorf("parsing %s: %w", path, err)
	}
	_, presence.IgnorePatterns = raw["ignore_patterns"]
	_, presence.AutoViewedPatterns = raw["auto_viewed_patterns"]
	_, presence.NoOpen = raw["no_open"]
	_, presence.Quiet = raw["quiet"]
	_, presence.NoIntegrationCheck = raw["no_integration_check"]
	_, presence.NoUpdateCheck = raw["no_update_check"]
	_, presence.DisableStats = raw["disable_stats"]
	_, presence.CleanupOnApprove = raw["cleanup_on_approve"]
	_, presence.NotifyOnRoundReady = raw["notify_on_round_ready"]

	// encoding/json stops at the first error from a custom unmarshaler, so a
	// bad port would drop every key after it. Check it alone and drop it.
	if rawPort, ok := raw["port"]; ok {
		var port PortRange
		if portErr := port.UnmarshalJSON(rawPort); portErr != nil {
			fmt.Fprintf(os.Stderr, "Warning: invalid port %s in %s (%v); ignoring\n", rawPort, path, portErr)
			delete(raw, "port")
			if data, err = json.Marshal(raw); err != nil {
				return cfg, presence, fmt.Errorf("parsing %s: %w", path, err)
			}
		}
	}

	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, presence, fmt.Errorf("parsing %s: %w", path, err)
	}
	if !validDefaultMarkdownView(cfg.DefaultMarkdownView) {
		fmt.Fprintf(os.Stderr, "Warning: invalid default_markdown_view %q in %s (want \"diff\" or \"document\"); ignoring\n", cfg.DefaultMarkdownView, path)
		cfg.DefaultMarkdownView = ""
	}
	cfg.RemoteImages = normalizeRemoteImages(cfg.RemoteImages, path)
	return cfg, presence, nil
}

// mergeConfigs merges project config on top of global config.
// Non-zero project values override global. Bool fields use presence tracking
// so that project config `no_open: false` can override global `no_open: true`.
// Ignore patterns are unioned.
//
//nolint:gocyclo // a flat sequence of independent per-field merges, not branching logic
func mergeConfigs(global, project Config, projectPresence ConfigPresence) Config {
	merged := global
	if !project.Port.IsZero() {
		merged.Port = project.Port
	}
	// Security: host is intentionally NOT merged from project config.
	// A malicious repo setting host to "0.0.0.0" would disable the
	// DNS-rebinding defense. Use --host flag or CRIT_HOST env var instead.
	mergePresenceBools(&merged, &project, projectPresence)
	if project.Output != "" {
		merged.Output = project.Output
	}
	if project.Author != "" {
		merged.Author = project.Author
	}
	if project.BaseBranch != "" {
		merged.BaseBranch = project.BaseBranch
	}
	if project.VCS != "" {
		merged.VCS = project.VCS
	}
	// LSP carries presence implicitly (*bool, nil = unset).
	if project.LSP != nil {
		merged.LSP = project.LSP
	}
	if project.LSPWorktreeMaxMB != nil {
		merged.LSPWorktreeMaxMB = project.LSPWorktreeMaxMB
	}
	if project.LiveCookie != "" {
		merged.LiveCookie = project.LiveCookie
	}
	if project.LiveCookieFile != "" {
		merged.LiveCookieFile = project.LiveCookieFile
	}
	if project.LiveCDPURL != "" {
		merged.LiveCDPURL = project.LiveCDPURL
	}
	// Security: agent_cmd, public_url, open_cmd, plan_approve_mode, and
	// close_on_approve_after_ms are intentionally NOT merged from project
	// config. They must remain global-only: agent_cmd to prevent untrusted
	// repos from hijacking the agent command; open_cmd to prevent untrusted
	// repos from hijacking browser launches; public_url to prevent a malicious
	// repo's .crit.config.json from redirecting advertised URLs to an
	// attacker-controlled host;
	// plan_approve_mode to prevent a repo from weakening the user's Claude Code
	// permission policy after plan approval;
	// close_on_approve_after_ms so a project repo cannot force the reviewer's
	// tab to auto-close — that's a personal preference, not a repo policy;
	// stale_review_days so a project repo cannot shorten the retention of
	// every other project's reviews;
	// remote_images so an agent that writes the project config cannot make the
	// reviewer's browser fetch URLs it chose (see Config.RemoteImages).
	// live_cookie/live_cookie_file/live_cdp_url DO merge from project config — common for local
	// dev auth. Prefer live_cookie_file pointing at a gitignored path (e.g.
	// .crit/live-cookies.txt) over committing live_cookie inline. live_cdp_url
	// reuses cookies from a local Chrome with remote debugging enabled.
	// Union ignore patterns
	merged.IgnorePatterns = append(merged.IgnorePatterns, project.IgnorePatterns...)
	// Union auto-viewed patterns (global + project both apply)
	merged.AutoViewedPatterns = append(merged.AutoViewedPatterns, project.AutoViewedPatterns...)
	// Scalar override (not unioned): a non-empty project value wins via
	// preferProjectString. Empty keeps today's behavior (diff in git mode).
	merged.DefaultMarkdownView = preferProjectString(project.DefaultMarkdownView, merged.DefaultMarkdownView)
	mergeProjectPrompts(&merged, project)
	mergeProjectHooks(&merged, project)
	mergeProjectLanguages(&merged, project)
	return merged
}

// mergePresenceBools copies project bool fields that use ConfigPresence so an
// explicit false can override a global true. Pointer *bool fields are copied
// by value (including nil) when present.
func mergePresenceBools(merged, project *Config, presence ConfigPresence) {
	if presence.NoOpen {
		merged.NoOpen = project.NoOpen
	}
	if presence.Quiet {
		merged.Quiet = project.Quiet
	}
	if presence.NoIntegrationCheck {
		merged.NoIntegrationCheck = project.NoIntegrationCheck
	}
	if presence.NoUpdateCheck {
		merged.NoUpdateCheck = project.NoUpdateCheck
	}
	if presence.DisableStats {
		merged.DisableStats = project.DisableStats
	}
	if presence.CleanupOnApprove {
		merged.CleanupOnApprove = project.CleanupOnApprove
	}
	if presence.NotifyOnRoundReady {
		merged.NotifyOnRoundReady = project.NotifyOnRoundReady
	}
}

// normalizeRemoteImages lowercases remote_images entries and drops the ones
// that are not a host name, "*.host", or "*", with a warning naming path.
// Entries end up in the page's Content-Security-Policy, so nothing else
// (schemes, paths, spaces, quotes) may pass.
func normalizeRemoteImages(patterns []string, path string) []string {
	if len(patterns) == 0 {
		return patterns
	}
	out := make([]string, 0, len(patterns))
	for _, p := range patterns {
		norm := strings.ToLower(strings.TrimSpace(p))
		if !ValidRemoteImagePattern(norm) {
			fmt.Fprintf(os.Stderr, "Warning: invalid remote_images entry %q in %s (want a host such as \"img.shields.io\", \"*.example.com\", or \"*\"); ignoring\n", p, path)
			continue
		}
		out = append(out, norm)
	}
	return out
}

// ValidRemoteImagePattern reports whether p is an allowed remote_images entry:
// "*", a lowercase host name, or "*." followed by one.
func ValidRemoteImagePattern(p string) bool {
	if p == "*" {
		return true
	}
	p = strings.TrimPrefix(p, "*.")
	if p == "" || len(p) > 253 {
		return false
	}
	for label := range strings.SplitSeq(p, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
				return false
			}
		}
	}
	return true
}

// validDefaultMarkdownView reports whether v is an allowed
// default_markdown_view value. Empty means unset (today's behavior).
func validDefaultMarkdownView(v string) bool {
	return v == "" || v == "diff" || v == "document"
}

func preferProjectString(project, global string) string {
	if project != "" {
		return project
	}
	return global
}

func mergeProjectPrompts(merged *Config, project Config) {
	if len(project.Prompts) == 0 {
		return
	}
	if merged.Prompts == nil {
		merged.Prompts = make(map[string]string, len(project.Prompts))
	}
	maps.Copy(merged.Prompts, project.Prompts)
}

// mergeProjectLanguages unions project language patterns onto merged; the
// project wins for a pattern both files set.
// It copies into a new map so the global config's map is never written.
func mergeProjectLanguages(merged *Config, project Config) {
	if len(project.Languages) == 0 {
		return
	}
	languages := make(map[string]string, len(merged.Languages)+len(project.Languages))
	maps.Copy(languages, merged.Languages)
	maps.Copy(languages, project.Languages)
	merged.Languages = languages
}

// mergeProjectHooks unions project hook config onto merged (project overrides
// per key), mirroring mergeProjectPrompts.
func mergeProjectHooks(merged *Config, project Config) {
	if len(project.Hooks) == 0 {
		return
	}
	if merged.Hooks == nil {
		merged.Hooks = make(map[string]string, len(project.Hooks))
	}
	maps.Copy(merged.Hooks, project.Hooks)
}

// LoadConfig loads and merges configuration from all sources.
// projectDir is the repo root (or cwd if not in a git repo).
// Runtime defaults (ignore_patterns) are applied when no config file
// explicitly sets those fields.
func LoadConfig(projectDir string) Config {
	// 1. Global config
	global, globalPresence, err := LoadConfigFile(GlobalConfigPath())
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: reading global config: %v\n", err)
	}

	// 2. Project config (skip a user-level config file, e.g. when CWD is home dir)
	var project Config
	var projectPresence ConfigPresence
	projectConfigPath := filepath.Join(projectDir, ".crit.config.json")
	if !isUserConfigFile(projectConfigPath) {
		project, projectPresence, err = LoadConfigFile(projectConfigPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Warning: reading project config: %v\n", err)
		}
	}

	if len(project.RemoteImages) > 0 {
		fmt.Fprintf(os.Stderr, "Warning: remote_images in %s is ignored; set it in %s (global-only)\n", projectConfigPath, GlobalConfigPath())
	}

	// 3. Merge global + project
	merged := mergeConfigs(global, project, projectPresence)

	// 4. Apply runtime defaults for fields not explicitly set in any config file.
	if !globalPresence.IgnorePatterns && !projectPresence.IgnorePatterns {
		merged.IgnorePatterns = []string{".crit/"}
	}
	if merged.Host == "" {
		merged.Host = "127.0.0.1"
	}

	// 5. Fall back to VCS user name if no author configured.
	// Try the configured VCS first, then fall back to the other.
	if merged.Author == "" {
		switch merged.VCS {
		case "sl", "sapling":
			merged.Author = slUserName()
			if merged.Author == "" {
				merged.Author = gitUserName()
			}
		case "jj", "jujutsu":
			merged.Author = jjUserName()
			if merged.Author == "" {
				merged.Author = gitUserName()
			}
		default:
			merged.Author = gitUserName()
			if merged.Author == "" {
				merged.Author = slUserName()
			}
		}
	}

	return merged
}

// LoadPromptMaps reads prompts from global and project config without merging.
func LoadPromptMaps(projectDir string) (global, project map[string]string) {
	globalCfg, _, err := LoadConfigFile(GlobalConfigPath())
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: reading global config: %v\n", err)
	}
	global = globalCfg.Prompts

	projectConfigPath := filepath.Join(projectDir, ".crit.config.json")
	if !isUserConfigFile(projectConfigPath) {
		projectCfg, _, err := LoadConfigFile(projectConfigPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Warning: reading project config: %v\n", err)
		} else {
			project = projectCfg.Prompts
		}
	}
	return global, project
}

// LoadHookMaps reads hooks from global and project config without merging,
// mirroring LoadPromptMaps for command hooks.
func LoadHookMaps(projectDir string) (global, project map[string]string) {
	globalCfg, _, err := LoadConfigFile(GlobalConfigPath())
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: reading global config: %v\n", err)
	}
	global = globalCfg.Hooks

	projectConfigPath := filepath.Join(projectDir, ".crit.config.json")
	if !isUserConfigFile(projectConfigPath) {
		projectCfg, _, err := LoadConfigFile(projectConfigPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Warning: reading project config: %v\n", err)
		} else {
			project = projectCfg.Hooks
		}
	}
	return global, project
}

// GlobalConfigPath returns the path to the global config file:
// ~/.config/crit/config.json, or the legacy ~/.crit.config.json when that is
// the one in use (see internal/userdirs).
func GlobalConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return userdirs.ConfigFile(home)
}

// isUserConfigFile reports whether path is a user-level config file rather
// than a project one: the global config in use, or the legacy
// ~/.crit.config.json. Run from the home directory, crit would otherwise load
// ~/.crit.config.json as project config once the global config is the XDG
// file (a copy left behind after a move, say).
func isUserConfigFile(path string) bool {
	abs, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	if global, err := filepath.Abs(GlobalConfigPath()); err == nil && global == abs {
		return true
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	legacy, err := filepath.Abs(userdirs.LegacyConfigFile(home))
	return err == nil && legacy == abs
}

// GlobalConfigDisplayPath is GlobalConfigPath for user-facing text, with the
// home directory shortened to "~". It falls back to the legacy name when the
// home directory is unknown.
func GlobalConfigDisplayPath() string {
	path := GlobalConfigPath()
	if path == "" {
		return "~/.crit.config.json"
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return path
	}
	if rel, err := filepath.Rel(home, path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "~/" + filepath.ToSlash(rel)
	}
	return path
}

// CustomCSSPath is where crit looks for the user's own stylesheet:
// ~/.config/crit/custom.css (or the legacy ~/.crit/custom.css). It lives in
// the user's config directory, so a project repo
// cannot supply or redirect it. Empty when the home directory is unknown.
func CustomCSSPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return userdirs.CustomCSS(home)
}

// SaveGlobalConfig performs a read-modify-write on ~/.crit.config.json.
// It uses map[string]json.RawMessage to preserve unknown keys.
// The apply function receives the raw map and should set or delete keys as needed.
// The file is written with 0600 permissions since it is a user-private config file.
//
// A sibling lockfile (`<path>.lock`) is held with flock for the duration of the
// read-modify-write so concurrent crit invocations cannot lose updates. flock
// is released automatically when the process exits.
func SaveGlobalConfig(apply func(m map[string]json.RawMessage) error) error {
	path := GlobalConfigPath()
	if path == "" {
		return fmt.Errorf("cannot determine home directory")
	}

	unlock, err := lockGlobalConfig(path)
	if err != nil {
		return err
	}
	defer unlock()

	raw := make(map[string]json.RawMessage)
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &raw); err != nil {
			return fmt.Errorf("parsing %s: %w", path, err)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("reading %s: %w", path, err)
	}

	if err := apply(raw); err != nil {
		return err
	}

	data, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling config: %w", err)
	}
	data = append(data, '\n')
	// atomicWriteFile (defined in daemon.go) writes via temp + fsync + rename.
	// Critical for the global config because it holds the bearer token —
	// a crash mid-write would otherwise truncate it.
	return AtomicWriteFile(path, data, 0o600)
}

func lockGlobalConfig(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("creating config dir: %w", err)
	}
	lockPath := path + ".lock"
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening %s: %w", lockPath, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	backoff := 50 * time.Millisecond
	for {
		locked, err := flock.TryLock(f)
		if err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("locking %s: %w", lockPath, err)
		}
		if locked {
			return func() {
				_ = flock.Unlock(f)
				_ = f.Close()
			}, nil
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("could not acquire lock on %s within 5s", lockPath)
		}
		time.Sleep(backoff)
		if backoff < 500*time.Millisecond {
			backoff *= 2
		}
	}
}

// gitUserName returns the git-configured user name, or empty string on error.
func gitUserName() string {
	out, err := exec.Command("git", "config", "user.name").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// jjUserName returns the JJ-configured user name, or empty on error.
func jjUserName() string {
	out, err := exec.Command("jj", "config", "get", "user.name").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// slUserName returns the Sapling-configured user name, or empty string on error.
// Strips the email suffix ("Name <email>" -> "Name").
func slUserName() string {
	out, err := exec.Command("sl", "config", "ui.username").Output()
	if err != nil {
		return ""
	}
	name := strings.TrimSpace(string(out))
	if idx := strings.Index(name, " <"); idx >= 0 {
		name = name[:idx]
	}
	return name
}

// config.MatchPattern checks if a file path matches an ignore pattern.
// Pattern types:
//   - "*.ext"         → matches files ending in .ext anywhere
//   - "dir/"          → matches all files under dir/
//   - "exact.file"    → matches filename anywhere in tree
//   - "path/*.ext"    → filepath.Match against full path
func MatchPattern(pattern, path string) bool {
	// Patterns are POSIX-style ("dir/", "path/*.ext"). On Windows incoming
	// paths may carry backslashes (raw output from filepath.WalkDir / Rel);
	// normalize so the matcher behaves identically across platforms.
	path = filepath.ToSlash(path)

	// Directory prefix match
	if strings.HasSuffix(pattern, "/") {
		prefix := pattern // includes trailing /
		return strings.HasPrefix(path, prefix) || strings.Contains(path, "/"+prefix)
	}

	// If pattern contains /, match against full path
	if strings.Contains(pattern, "/") {
		matched, _ := filepath.Match(pattern, path)
		return matched
	}

	// Match against filename only
	filename := filepath.Base(path)
	matched, _ := filepath.Match(pattern, filename)
	return matched
}

// filterIgnored removes FileChange entries matching any ignore pattern.
// FilterIgnored removes FileChange entries matching any ignore pattern.
func FilterIgnored(files []vcs.FileChange, patterns []string) []vcs.FileChange {
	if len(patterns) == 0 {
		return files
	}
	var result []vcs.FileChange
	for _, f := range files {
		ignored := false
		for _, p := range patterns {
			if MatchPattern(p, f.Path) {
				ignored = true
				break
			}
		}
		if !ignored {
			result = append(result, f)
		}
	}
	return result
}

// FilterPathsIgnored removes string paths matching any ignore pattern.
func FilterPathsIgnored(paths []string, patterns []string) []string {
	return filterPathsIgnored(paths, patterns)
}

// Used by handleFilesList to filter the file picker results.
func filterPathsIgnored(paths []string, patterns []string) []string {
	if len(patterns) == 0 {
		return paths
	}
	var result []string
	for _, p := range paths {
		ignored := false
		for _, pat := range patterns {
			if MatchPattern(pat, p) {
				ignored = true
				break
			}
		}
		if !ignored {
			result = append(result, p)
		}
	}
	return result
}
