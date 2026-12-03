package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/XYZ1024-alt/git-by/internal/git"
	"github.com/XYZ1024-alt/git-by/internal/session"
	"github.com/XYZ1024-alt/git-by/internal/setup"
)

// cmdHook implements the hidden internal plumbing subcommand:
//
//	git-by hook <hook-name> [args...]
//
// Invoked by git-by's managed global hooks (~/.git-by/hooks/*) when Git or an
// in-process Git library (such as Oh My Pi's gitoxide) honors global
// core.hooksPath. It first chains any user-configured repo or previous global
// hook, and for commit-msg injects AI provenance trailers fail-open.
func (a *App) cmdHook(args []string) int {
	if len(args) < 1 || strings.TrimSpace(args[0]) == "" {
		fmt.Fprintln(a.stderr, "git-by hook: usage: git-by hook <hook-name> [args...]")
		return 1
	}

	hookName := strings.TrimSpace(args[0])
	if hookName == "." || hookName == ".." || strings.ContainsAny(hookName, `/\`) {
		fmt.Fprintf(a.stderr, "git-by hook: invalid hook name %q\n", hookName)
		return 1
	}
	hookArgs := args[1:]

	lookup := a.envLookup()
	homeDir, _ := a.resolveHomeDir()
	managedHooksDir := a.resolveHooksDir(homeDir)
	realGit := a.realGitOrDefault()

	repo, repoErr := a.discoverRepo()

	// Step 1: Forward to the user's real hook (repo-local .git/hooks, repo-local
	// core.hooksPath, or global by.previousHooksPath) before any git-by work.
	var userHooksDir string
	if repoErr == nil && repo != nil {
		if dir, err := repo.UserHooksDir(managedHooksDir); err == nil {
			userHooksDir = dir
		}
	} else if prev := queryGlobalGitConfig(realGit, lookup, "by.previousHooksPath"); prev != "" {
		userHooksDir = expandHomeDir(prev, homeDir)
	}

	if userHooksDir != "" && !sameCleanPath(userHooksDir, managedHooksDir) {
		candidate := filepath.Join(userHooksDir, hookName)
		managedSelf := ""
		if managedHooksDir != "" {
			managedSelf = filepath.Join(managedHooksDir, hookName)
		}
		// Strict self-recursion guard: never invoke our own managed hook file.
		if !sameCleanPath(candidate, managedSelf) && !setup.IsManagedHookFile(candidate) {
			if info, statErr := os.Stat(candidate); statErr == nil && git.IsHookRunnable(runtime.GOOS, candidate, info) {
				code, runErr := runUserHook(candidate, hookArgs, a.workDir, realGit, a.envList(), a.stdin, a.stdout, a.stderr)
				if runErr != nil {
					fmt.Fprintf(a.stderr, "git-by: failed to execute user hook %q: %s\n", hookName, sanitizeLogError(runErr))
					return 1
				}
				if code != 0 {
					return code
				}
			}
		}
	}

	// Step 2: Non-commit-msg hooks finish immediately after forwarding.
	if hookName != "commit-msg" {
		return 0
	}

	// Step 3: Strictly fail-open AI trailer injection for commit-msg.
	a.injectCommitMsgTrailers(repo, realGit, hookArgs, lookup)
	return 0
}

func (a *App) injectCommitMsgTrailers(repo *git.Repo, realGit string, hookArgs []string, lookup func(string) (string, bool)) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(a.stderr, "git-by: warning: internal error in commit-msg hook (%T); continuing without attribution\n", r)
		}
	}()

	if len(hookArgs) < 1 || strings.TrimSpace(hookArgs[0]) == "" {
		return
	}
	if envFlagEnabled(lookup, "GIT_BY_DISABLE") || envFlagEnabled(lookup, "GIT_BY_ACTIVE") {
		return
	}
	if repo == nil {
		return
	}

	enabledVal, enabledSet, cfgErr := repo.ConfigBool("by.enabled")
	if cfgErr != nil {
		fmt.Fprintln(a.stderr, "git-by: warning: invalid by.enabled config; continuing with default (true)")
	} else if enabledSet && !enabledVal {
		return
	}

	if repo.HasMergeHead() {
		return
	}

	res, err := a.resolvePassiveMetadata(repo, nil, lookup)
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by: warning: failed to resolve provenance in commit-msg hook (%s)\n", sanitizeLogError(err))
		return
	}
	if res.meta.IsEmpty() {
		return
	}

	trailers := formatTrailerStrings(res.meta.Trailers())
	if len(trailers) == 0 {
		return
	}

	if err := git.ApplyTrailersToFileWithEnv(realGit, repo.WorkDir, hookArgs[0], trailers, lookup); err != nil {
		fmt.Fprintf(a.stderr, "git-by: warning: failed to apply AI trailers in commit-msg hook (%s)\n", sanitizeLogError(err))
		return
	}

	if res.shouldClearSession {
		if clearErr := session.Clear(res.sessionPath); clearErr != nil {
			fmt.Fprintf(a.stderr, "git-by: warning: failed to clear session (%s)\n", sanitizeLogError(clearErr))
		}
	}
}

func runUserHook(
	hookPath string,
	args []string,
	workDir string,
	realGit string,
	env []string,
	stdin io.Reader,
	stdout io.Writer,
	stderr io.Writer,
) (int, error) {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" && !isWindowsNativeExecutable(hookPath) {
		shExe := locatePOSIXShellForHook(realGit)
		if shExe == "" {
			return 1, fmt.Errorf("POSIX sh not found to execute hook %q", hookPath)
		}
		slashHook := strings.ReplaceAll(filepath.ToSlash(hookPath), `\`, "/")
		shArgs := make([]string, 0, 4+len(args))
		shArgs = append(shArgs, "-c", `h="$1"; shift; if [ -x "$h" ]; then exec "$h" "$@"; fi; exec sh "$h" "$@"`, "_", slashHook)
		shArgs = append(shArgs, args...)
		cmd = exec.Command(shExe, shArgs...)
	} else {
		cmd = exec.Command(hookPath, args...)
	}

	if workDir != "" {
		cmd.Dir = workDir
	}
	cmd.Env = env
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode(), nil
		}
		return 1, err
	}
	return 0, nil
}

func isWindowsNativeExecutable(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".exe", ".bat", ".cmd", ".com":
		return true
	default:
		return false
	}
}

func locatePOSIXShellForHook(realGit string) string {
	var candidates []string
	if strings.TrimSpace(realGit) != "" && filepath.IsAbs(realGit) {
		gitDir := filepath.Dir(realGit)
		gitRoot := filepath.Dir(gitDir)
		candidates = append(candidates,
			filepath.Join(gitRoot, "bin", "sh.exe"),
			filepath.Join(gitRoot, "usr", "bin", "sh.exe"),
			filepath.Join(gitDir, "sh.exe"),
		)
	}
	candidates = append(candidates,
		`C:\Program Files\Git\bin\sh.exe`,
		`C:\Program Files\Git\usr\bin\sh.exe`,
	)
	for _, cand := range candidates {
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	if p, err := exec.LookPath("sh"); err == nil {
		return p
	}
	return ""
}

func queryGlobalGitConfig(realGit string, lookup func(string) (string, bool), key string) string {
	cmd := exec.Command(realGit, "config", "--global", "--get", key)
	cmd.Env = upsertEnvList(buildGitCmdEnv(lookup), "GIT_BY_DISABLE", "1")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return ""
	}
	return strings.TrimRight(stdout.String(), "\r\n")
}

func expandHomeDir(p, homeDir string) string {
	trimmed := strings.TrimSpace(p)
	if homeDir == "" {
		return trimmed
	}
	if trimmed == "~" {
		return homeDir
	}
	if strings.HasPrefix(trimmed, "~/") || strings.HasPrefix(trimmed, `~\`) {
		return filepath.Join(homeDir, trimmed[2:])
	}
	return trimmed
}

func sameCleanPath(a, b string) bool {
	if strings.TrimSpace(a) == "" || strings.TrimSpace(b) == "" {
		return false
	}
	norm := func(p string) string {
		cleaned := filepath.Clean(p)
		if abs, err := filepath.Abs(cleaned); err == nil {
			cleaned = filepath.Clean(abs)
		}
		return filepath.ToSlash(cleaned)
	}
	na, nb := norm(a), norm(b)
	if runtime.GOOS == "windows" {
		if strings.EqualFold(na, nb) {
			return true
		}
	} else if na == nb {
		return true
	}
	if infoA, errA := os.Stat(a); errA == nil {
		if infoB, errB := os.Stat(b); errB == nil && os.SameFile(infoA, infoB) {
			return true
		}
	}
	return false
}
