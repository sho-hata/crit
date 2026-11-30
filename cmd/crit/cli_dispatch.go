package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/sho-hata/crit/internal/config"
)

type commandDescriptor struct {
	name        string
	handler     func([]string)
	help        string
	helpFn      func()
	hidden      bool
	bareHelp    bool
	subcommands []commandDescriptor
}

// commandRegistry is the single source of truth for command dispatch, help,
// ordering, and public visibility.
var commandRegistry = []commandDescriptor{
	{name: "install", handler: runInstall, helpFn: printInstallUsage},
	{name: "config", handler: runConfig, bareHelp: true, helpFn: config.PrintConfigHelp},
	{name: "check", handler: func([]string) { runCheck() }, help: `Usage: crit check

Check installed integrations for missing or stale configuration, and show
where crit reads its config and keeps its state.`},
	{name: "pr", handler: runPR, help: `Usage: crit pr [num|url]

Open a GitHub pull request for review.`},
	{name: "pull", handler: runPull, help: `Usage: crit pull [--session <id>] [--viewed] [--output <dir>] [pr-number]

Fetch GitHub pull-request comments into the local review file.

Options:
      --viewed           Also fetch files marked viewed on the PR`},
	{name: "push", handler: runPush, help: `Usage: crit push [options] [pr-number]

Post local comments as a GitHub pull-request review.

Options:
      --session <id>     Target an active review session
      --dry-run          Preview without posting
      --viewed           Also sync files marked viewed to the PR
  -e, --event <type>     comment, approve, or request-changes
  -m, --message <text>   Review-level message
      --commit <sha>     Pin the review to the commit that was reviewed. In CI
                         pass the PR head SHA, not the merge commit. GitHub
                         records the review (approval included) on that commit
  -o, --output <dir>     Crit data root for reviews`},
	{name: "comment", handler: runComment, help: `Usage: crit comment [options] <body>
       crit comment [options] <path> <body>
       crit comment [options] <path>:<line[-end]> <body>
       crit comment [options] --selector <css> [--route <path>] <body>
       crit comment [options] --reply-to <id> [--resolve] <body>
       crit comment [options] --json [--file <path>]
       crit comment [options] --clear

Add, reply to, bulk import, or clear review comments.
Live reviews and HTML preview use --selector to pin a DOM element.

Options:
  -o, --output <dir>     Crit data root for reviews
      --author <name>    Comment author
      --plan <name>      Target a stored plan review
      --session <id>     Target an active review session (all comment modes)
      --reply-to <id>    Reply to an existing comment
      --resolve          Resolve the parent after replying
      --path <path>      File path for a reply
      --selector <css>   CSS selector for a live or preview pin
      --route <path>     Page path for that pin
      --json             Read bulk comments as JSON
  -f, --file <path>      Read JSON from a file
      --scope <mode>     Override comment focus scope`},
	{name: "comments", handler: runComments, help: `Usage: crit comments [--session <id>] [--json] [--all] [review]

List unresolved comments, with review-level comments first.`},
	{name: "review", handler: runReview, help: `Usage: crit review [options] [file|dir...]

Open an inline review for git changes, a commit range, a PR, or files.

Options:
      --pr <num|url>          Review a GitHub pull request
      --range <base>..<head>  Review a commit range
      --base-branch <branch>  Override the diff base
      --no-open               Do not open a browser
  -o, --output <dir>          Crit data root for reviews`},
	{name: "live", handler: runLive, help: `Usage: crit live [options] <url>

Review a running web application in live mode.

Options:
  -p, --port <port>        Port or range (e.g. 47800-47819) to listen on;
                           live mode uses two ports: the API and the proxy
      --host <host>        Host to listen on
      --public-url <url>   Advertised base URL
      --allow-unauthenticated-network
                           Allow non-loopback --host or --public-url
      --cookie <value>     Forward a Cookie header
      --cookie-file <path> Read cookies from a file
      --cdp-url <url>      Reuse cookies from Chrome DevTools
      --no-open            Do not open a browser
  -q, --quiet              On success, suppress connect/start status, tips, and session summary`},
	{name: "preview", handler: runPreview, help: `Usage: crit preview [options] <file.html|file.excalidraw>

Review a local HTML file in preview mode. An Excalidraw scene opens as a
canvas: hover an element to outline it, click it to comment on it.

Options:
  -p, --port <port>       Port or range (e.g. 47800-47819) to listen on
      --host <host>       Host to listen on
      --public-url <url>  Advertised base URL
      --allow-unauthenticated-network
                          Allow non-loopback --host or --public-url
      --no-open           Do not open a browser
  -q, --quiet             On success, suppress connect/start status, tips, and session summary`},
	{name: "plan", handler: runPlan, help: `Usage: crit plan [--name <slug>] [options] <file>
       echo "content" | crit plan [--name <slug>] [options]

Create or continue a plan-file review. If --name is omitted, crit derives it
from the plan content.

With --no-wait, crit saves the plan as its next version and exits without
starting a review (no version is added when the content is unchanged). It
prints the slug, for use with crit comment --plan <slug>.

Options:
      --host <host>       Host to listen on
      --public-url <url>  Advertised base URL
      --allow-unauthenticated-network
                          Allow non-loopback --host or --public-url
  -p, --port <port>       Port or range (e.g. 47800-47819) to listen on
      --no-open           Do not open a browser
      --no-wait           Save the version and exit; do not start a review
  -q, --quiet             On success, suppress connect/start status, tips, and session summary`},
	{name: "story", handler: runStory, helpFn: printStoryUsage, bareHelp: true},
	{name: "stop", handler: runStop, help: `Usage: crit stop [--all] [file...]

Stop the review daemon for the current session. Specify files to target an
exact file-mode session, or use --all to stop every daemon.`},
	{name: "status", handler: runStatus, help: `Usage: crit status [--json]

Show active session IDs and review paths, daemon status, and comment counts.`},
	{name: "resume", handler: runResume, help: `Usage: crit resume [--list | <id>] [review options]

Pick a stored review to reopen. Without arguments this shows an interactive
list of every review in crit's state directory (~/.local/state/crit/reviews,
or ~/.crit/reviews on existing installs), newest first, and reconnects to the
one you choose — restarting its daemon in the directory it came from when that
daemon has stopped. Pass a session ID to skip the picker.

Options:
  -l, --list               Print the list instead of opening the picker

Any other option is passed through to the review, so flags like --no-open work.
Reviews stored elsewhere are not listed: reopen a plan with
crit plan --name <slug>, and an --output review with crit --session <id>.`},
	{name: "stats", handler: runStats, help: `Usage: crit stats [--json]

Show lifetime review statistics.`},
	{name: "cleanup", handler: runCleanup, help: `Usage: crit cleanup [--days N] [--force]

Delete stale review files. The default age is seven days.`},
	{name: "migrate-xdg", handler: runMigrateXDG, help: `Usage: crit migrate-xdg [--dry-run]

Move crit's files from the old location (~/.crit.config.json and ~/.crit/)
to the XDG folders: config, prompts, hooks and custom.css to
$XDG_CONFIG_HOME/crit (~/.config/crit), and reviews, sessions, plans and
stats to $XDG_STATE_HOME/crit (~/.local/state/crit). ~/.crit is removed
once it is empty.

Nothing is overwritten: if a file already exists in the new folders, nothing
moves and crit lists what to merge by hand. Stop running reviews first
(crit stop --all). Safe to run again.

Options:
  -n, --dry-run   Show what would move, without moving anything`},
	{name: "plan-hook", handler: runPlanHookCommand, help: `Usage: crit plan-hook [--mode claude|codex]

Run the internal plan hook.`, hidden: true},
	{name: "_serve", handler: runServe, help: `Usage: crit _serve [options]

Run the internal foreground review server.`, hidden: true},
}

func dispatchCLI(args []string) (bool, error) {
	return dispatchWithRegistry(args, commandRegistry)
}

func dispatchWithRegistry(args []string, registry []commandDescriptor) (bool, error) {
	if len(args) == 0 {
		return false, nil
	}
	switch args[0] {
	case "--help", "-h":
		printHelp()
		return true, nil
	case "--version", "-v":
		printVersion()
		return true, nil
	case "help":
		return true, printRequestedHelp(args[1:], registry)
	}

	command, ok := findCommand(registry, args[0])
	if !ok {
		return false, nil
	}
	commandArgs := args[1:]
	if len(commandArgs) > 0 && (isHelpFlag(commandArgs[0]) || command.bareHelp && commandArgs[0] == "help") {
		printCommandHelp(command)
		return true, nil
	}
	if len(command.subcommands) > 0 && len(commandArgs) >= 2 {
		if subcommand, found := findCommand(command.subcommands, commandArgs[0]); found && isHelpFlag(commandArgs[1]) {
			printCommandHelp(subcommand)
			return true, nil
		}
	}
	command.handler(commandArgs)
	return true, nil
}

func printRequestedHelp(args []string, registry []commandDescriptor) error {
	if len(args) == 0 {
		printHelp()
		return nil
	}
	command, ok := findCommand(registry, args[0])
	if !ok {
		return fmt.Errorf("unknown help topic %q", strings.Join(args, " "))
	}
	if len(args) > 1 {
		if subcommand, found := findCommand(command.subcommands, args[1]); found {
			if len(args) > 2 {
				return fmt.Errorf("unknown help topic %q", strings.Join(args, " "))
			}
			printCommandHelp(subcommand)
			return nil
		}
		return fmt.Errorf("unknown help topic %q", strings.Join(args, " "))
	}
	printCommandHelp(command)
	return nil
}

func findCommand(registry []commandDescriptor, name string) (commandDescriptor, bool) {
	for _, command := range registry {
		if command.name == name {
			return command, true
		}
	}
	return commandDescriptor{}, false
}

func isHelpFlag(arg string) bool {
	return arg == "--help" || arg == "-h"
}

func printCommandHelp(command commandDescriptor) {
	if command.helpFn != nil {
		command.helpFn()
		return
	}
	fmt.Fprintln(os.Stderr, command.help)
}

func printHelp() {
	fmt.Fprintf(os.Stderr, `crit — inline code review for AI agent workflows

Getting started:
  crit install <agent>                       Set up crit for your AI coding tool
  crit                                       Review your current changes (auto-detects git)

Commands:
  %s

Review:
  crit                                       Auto-detect changed files via git
  crit <file|dir> [...]                      Review specific files or directories
  crit live <url>                            Review a running web app in live mode
  crit preview <file.html|file.excalidraw>   Review an HTML file or Excalidraw canvas in preview mode
  crit --pr <num|url>                        Review a GitHub pull request
  crit --range <base>..<head>                Review a commit range
  crit plan --name <slug> <file>             Review a plan file
  crit story                                 Generate and review a story-mode diff
  crit --session <id>                        Reconnect to an existing review session
  crit resume [--list | <id>]               Pick a stored review to reopen

Comments:
  crit comment <path>:<line[-end]> <body>    Add a comment (headless, no server needed)
  crit comment --reply-to <id> <body>        Reply to a comment
  crit comment --json                        Bulk add comments from JSON on stdin
  crit comment --clear                       Remove all comments
  crit comments [--session <id>] [--json] [--all] [review]    List unresolved comments (review-level first)

GitHub PR sync:
  crit pull [--session <id>] [--viewed] [pr-number]     Fetch PR comments into the review file
  crit push [--session <id>] [--dry-run] [--viewed] [pr-number]  Post review comments to a GitHub PR

Setup & management:
  crit install <agent>                       Install integration for an AI coding tool
  crit check                                 Check integrations (staleness + missing)
  crit status [--json]                       Print session info
  crit stats [--json]                        Show lifetime review statistics
  crit stop [--all]                          Stop the daemon
  crit cleanup [--days N] [--force]          Delete stale review files (default: 7 days)
  crit migrate-xdg [--dry-run]               Move crit's files from ~/.crit to the XDG folders
  crit config [--generate]                   Show resolved configuration

  Agents: %s, all

Options:
  -p, --port <port>           Port or range (e.g. 47800-47819) to listen on (default: random)
      --host <host>           Listen host (default: 127.0.0.1)
      --public-url <url>      Advertised base URL (e.g. https://machine.ts.net via tailscale serve)
      --allow-unauthenticated-network
                              Allow non-loopback --host or --public-url (trusted network only; Crit has no network auth)
  -o, --output <dir>          Crit data root for reviews (default: crit state dir)
      --no-open               Don't auto-open browser
      --no-ignore             Disable all file ignore patterns
  -q, --quiet                 On success, suppress connect/start status, tips, and session summary
      --base-branch <branch>  Base branch to diff against (overrides auto-detection)
      --scope <mode>          Diff scope for PR review: layer (default) or full-stack
      --session <id>          Reconnect to an existing review session (from stderr or next_command)
      --remote                Read PR files via GitHub API instead of local git
  -v, --version               Print version

Environment:
  CRIT_PUBLIC_URL             Override the advertised review URL (listen address unchanged)
  CRIT_PORT                   Override the default port or range
  CRIT_HOST                   Override the listen host (default 127.0.0.1)
  CRIT_ALLOW_UNAUTHENTICATED_NETWORK
                              Same as --allow-unauthenticated-network (1/true/yes/on)
  CRIT_NO_UPDATE_CHECK        Disable update check on startup
  CRIT_NO_INTEGRATION_CHECK   Disable staleness check and agent detection on startup

Configuration:
  Global: ~/.config/crit/config.json (legacy: ~/.crit.config.json)
  Project: .crit.config.json (in repo root)
  Config honours $XDG_CONFIG_HOME, state (reviews, sessions) $XDG_STATE_HOME.
  Run 'crit config' to see all keys and resolved values.

Learn more: https://crit.md
`, strings.Join(visibleCommandNames(), ", "), strings.Join(availableIntegrations(), ", "))
}

func visibleCommandNames() []string {
	var names []string
	for _, command := range commandRegistry {
		if !command.hidden {
			names = append(names, command.name)
		}
	}
	return names
}

func runPlanHookCommand(args []string) {
	mode := "claude"
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--mode":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "Error: --mode requires a value")
				os.Exit(1)
			}
			i++
			mode = args[i]
		case strings.HasPrefix(arg, "--mode="):
			mode = strings.TrimPrefix(arg, "--mode=")
		default:
			fmt.Fprintf(os.Stderr, "Unknown plan-hook flag: %s\n", arg)
			os.Exit(1)
		}
	}

	switch mode {
	case "claude", "":
		runPlanHook()
	case "codex":
		runCodexPlanHook()
	default:
		fmt.Fprintf(os.Stderr, "Unknown plan-hook mode: %s\n", mode)
		os.Exit(1)
	}
}

func printVersion() {
	line := "crit " + version
	var details []string
	if date != "unknown" {
		details = append(details, date)
	}
	if commit != "unknown" {
		short := commit
		if len(short) > 7 {
			short = short[:7]
		}
		details = append(details, short)
	}
	if len(details) > 0 {
		line += " (" + strings.Join(details, ", ") + ")"
	}
	fmt.Println(line)
	fmt.Println("Inline code review for AI agent workflows")
	fmt.Println("github.com/sho-hata/crit — fork of tomasz-tomczyk/crit")
}
