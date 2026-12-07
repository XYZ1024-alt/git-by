package main

import (
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/XYZ1024-alt/git-by/internal/git"
	"github.com/XYZ1024-alt/git-by/internal/probe"
	"github.com/XYZ1024-alt/git-by/internal/setup"
	"github.com/XYZ1024-alt/git-by/internal/shim"
)

var version = "1.0.4"

func main() {
	exePath, _ := os.Executable()
	wd, wdErr := os.Getwd()
	app := &App{
		stdin:     os.Stdin,
		stdout:    os.Stdout,
		stderr:    os.Stderr,
		lookupEnv: os.LookupEnv,
		environ:   os.Environ,
		workDir:   wd,
		exePath:   exePath,
	}

	if shim.IsGitInvocation(os.Args, exePath, runtime.GOOS) {
		os.Exit(app.RunAsGit(os.Args[1:], exePath, true))
	}

	if wdErr != nil {
		fmt.Fprintf(os.Stderr, "git-by: failed to determine working directory: %v\n", wdErr)
		os.Exit(1)
	}
	os.Exit(app.Run(os.Args[1:]))
}

// App encapsulates CLI execution dependencies so subcommands and shim mode can
// be tested both in-process and via compiled binary execution.
type App struct {
	stdin      io.Reader
	stdout     io.Writer
	stderr     io.Writer
	lookupEnv  func(string) (string, bool)
	environ    func() []string
	workDir    string
	exePath    string
	now        func() time.Time
	probeFn    func(probe.Options) probe.Result
	diagnoseFn func(setup.DiagnoseOptions) setup.Diagnosis
}

func (a *App) envLookup() func(string) (string, bool) {
	if a.lookupEnv != nil {
		return a.lookupEnv
	}
	return os.LookupEnv
}

func (a *App) envList() []string {
	if a.environ != nil {
		return a.environ()
	}
	return os.Environ()
}

func (a *App) nowTime() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
}

func (a *App) currentExePath() string {
	if strings.TrimSpace(a.exePath) != "" {
		return a.exePath
	}
	if exe, err := os.Executable(); err == nil {
		return exe
	}
	return ""
}

func (a *App) resolveHomeDir() (string, error) {
	lookup := a.envLookup()
	if h, ok := lookup("HOME"); ok && strings.TrimSpace(h) != "" {
		return strings.TrimSpace(h), nil
	}
	if h, ok := lookup("USERPROFILE"); ok && strings.TrimSpace(h) != "" {
		return strings.TrimSpace(h), nil
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(h) == "" {
		return "", fmt.Errorf("home directory is empty")
	}
	return strings.TrimSpace(h), nil
}

func (a *App) resolveShimDir(homeDir string) string {
	lookup := a.envLookup()
	if homeDir == "" {
		if v, ok := lookup("GIT_BY_HOME"); !ok || strings.TrimSpace(v) == "" {
			return ""
		}
	}
	return setup.ShimDir(homeDir, lookup)
}

func (a *App) resolveHooksDir(homeDir string) string {
	lookup := a.envLookup()
	if homeDir == "" {
		if v, ok := lookup("GIT_BY_HOME"); !ok || strings.TrimSpace(v) == "" {
			return ""
		}
	}
	return setup.HooksDir(homeDir, lookup)
}

func (a *App) resolveRealGit(exePath string) (string, error) {
	lookup := a.envLookup()
	homeDir, _ := a.resolveHomeDir()
	shimDir := a.resolveShimDir(homeDir)
	if strings.TrimSpace(exePath) == "" {
		exePath = a.currentExePath()
	}
	return shim.ResolveRealGit(lookup, exePath, shimDir, runtime.GOOS)
}

func (a *App) realGitOrDefault() string {
	if realGit, err := a.resolveRealGit(""); err == nil && strings.TrimSpace(realGit) != "" {
		return realGit
	}
	return "git"
}

func (a *App) discoverRepo() (*git.Repo, error) {
	repo, err := git.DiscoverTarget(a.workDir, a.realGitOrDefault(), nil, "", "", a.envLookup())
	if err != nil {
		return nil, err
	}
	homeDir, _ := a.resolveHomeDir()
	repo.ManagedGlobalHooksDir = a.resolveHooksDir(homeDir)
	return repo, nil
}

func (a *App) runProbe(repoRoot string) probe.Result {
	lookup := a.envLookup()
	homeDir, _ := a.resolveHomeDir()
	opts := probe.Options{
		LookupEnv: lookup,
		HomeDir:   homeDir,
		RepoRoot:  repoRoot,
	}
	if envFlagEnabled(lookup, "GIT_BY_NO_PROCESS_PROBE") {
		opts.ProcessChain = []probe.ProcessInfo{}
	}
	if a.probeFn != nil {
		return a.probeFn(opts)
	}
	return probe.Detect(opts)
}

func (a *App) runDiagnose(opts setup.DiagnoseOptions) setup.Diagnosis {
	if a.diagnoseFn != nil {
		return a.diagnoseFn(opts)
	}
	return setup.Diagnose(opts)
}

func envFlagEnabled(lookup func(string) (string, bool), key string) bool {
	if lookup == nil {
		return false
	}
	v, ok := lookup(key)
	if !ok {
		return false
	}
	return strings.TrimSpace(v) == "1"
}

func (a *App) Run(args []string) int {
	if len(args) == 0 {
		a.printRootHelp(a.stdout)
		return 0
	}

	sub := args[0]
	rest := args[1:]

	switch sub {
	case "version", "--version", "-v":
		fmt.Fprintf(a.stdout, "git-by version %s\n", version)
		return 0
	case "help", "--help", "-h":
		return a.cmdHelp(rest)
	case "set":
		return a.cmdSet(rest)
	case "unset":
		return a.cmdUnset(rest)
	case "status":
		return a.cmdStatus(rest)
	case "clear":
		return a.cmdClear(rest)
	case "commit":
		return a.cmdCommit(rest)
	case "blame":
		return a.cmdBlame(rest)
	case "log":
		return a.cmdLog(rest)
	case "check":
		return a.cmdCheck(rest)
	case "doctor":
		return a.cmdDoctor(rest)
	case "setup":
		return a.cmdSetup(rest)
	case "stats":
		return a.cmdStats(rest)
	case "completion":
		return a.cmdCompletion(rest)
	case "hook":
		return a.cmdHook(rest)
	default:
		fmt.Fprintf(a.stderr, "git-by: unknown command %q\n\nRun 'git by help' for usage.\n", sub)
		return 1
	}
}

func (a *App) useColor(forceOff bool) bool {
	if forceOff {
		return false
	}
	lookup := a.envLookup()
	if val, ok := lookup("NO_COLOR"); ok && val != "" {
		return false
	}
	if term, ok := lookup("TERM"); ok && strings.EqualFold(term, "dumb") {
		return false
	}
	return true
}

type ansiPalette struct {
	enabled bool
}

func (p ansiPalette) wrap(code, s string) string {
	if !p.enabled || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (p ansiPalette) bold(s string) string      { return p.wrap("1", s) }
func (p ansiPalette) dim(s string) string       { return p.wrap("2", s) }
func (p ansiPalette) cyan(s string) string      { return p.wrap("36", s) }
func (p ansiPalette) boldCyan(s string) string  { return p.wrap("1;36", s) }
func (p ansiPalette) green(s string) string     { return p.wrap("32", s) }
func (p ansiPalette) boldGreen(s string) string { return p.wrap("1;32", s) }
func (p ansiPalette) yellow(s string) string    { return p.wrap("33", s) }
func (p ansiPalette) magenta(s string) string   { return p.wrap("35", s) }
func (p ansiPalette) blue(s string) string      { return p.wrap("34", s) }

func (a *App) cmdHelp(args []string) int {
	if len(args) == 0 {
		a.printRootHelp(a.stdout)
		return 0
	}
	switch args[0] {
	case "set":
		a.printSetHelp(a.stdout)
	case "unset":
		a.printUnsetHelp(a.stdout)
	case "status":
		a.printStatusHelp(a.stdout)
	case "clear":
		a.printClearHelp(a.stdout)
	case "commit":
		a.printCommitHelp(a.stdout)
	case "blame":
		a.printBlameHelp(a.stdout)
	case "log":
		a.printLogHelp(a.stdout)
	case "check":
		a.printCheckHelp(a.stdout)
	case "doctor":
		a.printDoctorHelp(a.stdout)
	case "setup":
		a.printSetupHelp(a.stdout)
	case "stats":
		a.printStatsHelp(a.stdout)
	case "completion":
		a.printCompletionHelp(a.stdout)
	case "version":
		fmt.Fprintln(a.stdout, "Usage: git by version")
	default:
		fmt.Fprintf(a.stderr, "git-by: unknown help topic %q\n", args[0])
		return 1
	}
	return 0
}

func buildGitCmdEnv(lookup func(string) (string, bool)) []string {
	env := append([]string(nil), os.Environ()...)
	setEnv := func(key, val string) {
		for i, entry := range env {
			eq := strings.IndexByte(entry, '=')
			if eq <= 0 {
				continue
			}
			entryKey := entry[:eq]
			match := entryKey == key
			if runtime.GOOS == "windows" {
				match = strings.EqualFold(entryKey, key)
			}
			if match {
				env[i] = key + "=" + val
				return
			}
		}
		env = append(env, key+"="+val)
	}

	setEnv("GIT_TERMINAL_PROMPT", "0")
	setEnv("LC_ALL", "C")
	if lookup == nil {
		return env
	}
	for _, key := range []string{
		"HOME",
		"USERPROFILE",
		"XDG_CONFIG_HOME",
		"GIT_CONFIG_GLOBAL",
		"GIT_CONFIG_SYSTEM",
		"GIT_CONFIG_NOSYSTEM",
		"GIT_CONFIG",
		"GIT_CONFIG_PARAMETERS",
		"GIT_CONFIG_COUNT",
		"GIT_CEILING_DIRECTORIES",
		"PATH",
		"PATHEXT",
		"GIT_AUTHOR_NAME",
		"GIT_AUTHOR_EMAIL",
		"GIT_COMMITTER_NAME",
		"GIT_COMMITTER_EMAIL",
	} {
		if val, ok := lookup(key); ok {
			setEnv(key, val)
		}
	}
	return env
}

func (a *App) printRootHelp(w io.Writer) {
	fmt.Fprint(w, `git-by — Multi-agent AI provenance for Git commits

Usage:
  git by <command> [arguments]

Workflow Commands:
  set <role> <model> [flags]   Stage AI model provenance for the current worktree
  unset <target> [flags]       Remove a staged role, harness, or tool from session
  status                       Preview staged session, passive probe, Git identity & Trailers
  clear                        Clear staged AI provenance for the current worktree
  commit [flags] [git-flags]   Commit with AI Author & Trailers (passes native git flags)

Query, Audit & Diagnostics:
  blame [flags] [<rev>] <file> Annotate file lines with human vs AI provenance
  log [filters] [git-flags]    Filter commit history by AI roles, harness, or tools
  check [flags] [range]        Validate commits for provenance compliance & team policy
  doctor [flags]               Diagnose PATH shim, real git, passive probe & session health

Setup & Insights:
  setup [flags]                Install or remove the PATH git shim & global hooks fallback
  stats [flags]                Analyze Human vs AI provenance and generate SVG badges
  completion <shell>           Generate shell completions (bash|zsh|fish|powershell)

Other Commands:
  version                      Print git-by version
  help [command]               Show help for any command

Roles:
  orchestrator (orch)          High-level coordinator / router model
  planner      (plan)          Architecture & implementation planning model
  implementer  (impl, code)    Code authoring model(s) (accumulates unless --replace)
  reviewer     (rev)           Code review & verification model
  committer    (commit)        Final commit packaging model

Environment Overrides (merged over session file, overridden by CLI flags):
  GIT_BY_ORCHESTRATOR, GIT_BY_PLANNER, GIT_BY_IMPLEMENTER,
  GIT_BY_REVIEWER, GIT_BY_COMMITTER, GIT_BY_HARNESS, GIT_BY_TOOLS
  GIT_BY_DISABLE=1             Bypass the passive git shim completely
`)
}

func (a *App) printSetHelp(w io.Writer) {
	fmt.Fprint(w, `Usage:
  git by set <role> <model> [--harness <name>] [--tool <tool>...] [--replace]

Roles:
  orchestrator (orch), planner (plan), implementer (impl, code),
  reviewer (rev), committer (commit)

Flags:
  --harness <name>   Record agent harness (e.g. claude-code@1.0.0, pi@1.0.0)
  --tool <tool>      Record external tool(s) used (repeatable or comma-separated)
  --replace          Replace existing implementers/tools instead of appending
  -h, --help         Show this help
`)
}

func (a *App) printUnsetHelp(w io.Writer) {
	fmt.Fprint(w, `Usage:
  git by unset <role|harness|tools>
  git by unset --tool <name>
  git by unset tool <name>

Removes a single staged role, harness, or verification tool from the current
worktree session (by-session.json). Deletes by-session.json if no fields remain.

Targets:
  orchestrator (orch), planner (plan), implementer (impl, code),
  reviewer (rev), committer (commit), harness, tools

Flags:
  --tool <name>   Remove a specific verification tool (repeatable or CSV)
  -h, --help      Show this help
`)
}

func (a *App) printStatusHelp(w io.Writer) {
	fmt.Fprint(w, `Usage:
  git by status [--no-color]

Shows the current worktree session (by-session.json + TTL), passive environment
probe results, GIT_BY_* environment overrides, and previews Git Author, untouched
Git Committer, and Git Trailers. Respects NO_COLOR.
`)
}

func (a *App) printClearHelp(w io.Writer) {
	fmt.Fprint(w, `Usage:
  git by clear

Removes staged AI provenance (by-session.json) for the current worktree.
`)
}

func (a *App) printCommitHelp(w io.Writer) {
	fmt.Fprint(w, `Usage:
  git by commit [git-by flags] [native git commit flags...]

git-by Flags (stripped before invoking git commit):
  --orch, --orchestrator <model>   Override orchestrator model
  --plan, --planner <model>        Override planner model
  --impl, --implementer <model>    Override implementer model(s) (repeatable)
  --rev, --reviewer <model>        Override reviewer model
  --committer <model>              Override committer model
  --harness <name>                 Override harness (e.g. pi@1.0.0)
  --tool <tool>                    Append tool(s) used (repeatable)
  --trailers-only                  Keep original Git Author untouched while writing trailers
  --clear-trailers                 Strip managed AI trailers and author attribution (useful with --amend)

Set 'git config by.author off' to enable --trailers-only by default for a repo.
All other flags (-m, -am, --amend, -S, --no-verify, --author, -- <paths>, etc.)
are passed verbatim in order to 'git commit'. On success (excluding read-only
previews like --dry-run), clears by-session.json; on non-zero git/hook exit,
preserves by-session.json and exits with the same code.
`)
}
