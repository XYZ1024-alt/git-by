package setup

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/XYZ1024-alt/git-by/internal/shim"
)

// ManagedHookMarker identifies global hook scripts created and owned by git-by
// so uninstall and doctor never delete or misclassify user-authored files.
const ManagedHookMarker = "# git-by managed global hook"

// managedClientHooks lists the standard client-side Git hooks installed into
// ~/.git-by/hooks so setting global core.hooksPath preserves per-repo hooks
// and any pre-existing global hooks directory transparently.
var managedClientHooks = []string{
	"applypatch-msg",
	"pre-applypatch",
	"post-applypatch",
	"pre-commit",
	"pre-merge-commit",
	"prepare-commit-msg",
	"commit-msg",
	"post-commit",
	"pre-rebase",
	"post-checkout",
	"post-merge",
	"pre-push",
	"post-rewrite",
}

// ManagedClientHooks returns a copy of the standard client-side hook names
// managed in ~/.git-by/hooks.
func ManagedClientHooks() []string {
	out := make([]string, len(managedClientHooks))
	copy(out, managedClientHooks)
	return out
}

// IsManagedHookFile reports whether path is a regular file containing git-by's
// managed global hook header marker.
func IsManagedHookFile(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return strings.Contains(string(data), ManagedHookMarker)
}

func installGlobalHooks(
	hooksDir string,
	homeDir string,
	shimDir string,
	targetBin string,
	realGitOverride string,
	lookup func(string) (string, bool),
	goos string,
	dryRun bool,
) (TargetResult, error) {
	isWindows := effectiveGOOS(goos) == "windows"
	res := TargetResult{
		Kind: "hooks",
		Name: "global-hooks",
		Path: hooksDir,
	}

	realGit, err := resolveSetupRealGit(realGitOverride, targetBin, shimDir, lookup, goos)
	if err != nil {
		return res, fmt.Errorf("locate real git for global hooks: %w", err)
	}
	gitEnv := buildSetupGitEnv(homeDir, lookup)

	curHooksPath, _, err := gitConfigGlobalGet(realGit, gitEnv, "core.hooksPath")
	if err != nil {
		return res, fmt.Errorf("read global core.hooksPath: %w", err)
	}
	prevHooksPath, _, err := gitConfigGlobalGet(realGit, gitEnv, "by.previousHooksPath")
	if err != nil {
		return res, fmt.Errorf("read global by.previousHooksPath: %w", err)
	}

	hooksDirSlash := filepath.ToSlash(hooksDir)
	alreadyActive := curHooksPath != "" && sameHooksDirPath(curHooksPath, hooksDir, homeDir, isWindows)
	needSavePrev := curHooksPath != "" && !alreadyActive

	effectivePrev := strings.TrimSpace(prevHooksPath)
	if needSavePrev {
		effectivePrev = strings.TrimSpace(curHooksPath)
	}
	hasPrev := effectivePrev != "" && !sameHooksDirPath(effectivePrev, hooksDir, homeDir, isWindows)

	scripts := make(map[string]string, len(managedClientHooks))
	scriptsMatch := true
	anyExisted := false
	for _, name := range managedClientHooks {
		want := renderGlobalHookScript(name, targetBin, goos, hasPrev)
		scripts[name] = want
		p := filepath.Join(hooksDir, name)
		info, statErr := os.Stat(p)
		if statErr == nil && !info.IsDir() {
			anyExisted = true
			data, readErr := os.ReadFile(p)
			if readErr != nil || string(data) != want {
				scriptsMatch = false
			} else if !isWindows && runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
				scriptsMatch = false
			}
		} else {
			scriptsMatch = false
		}
	}

	if alreadyActive && scriptsMatch && !needSavePrev {
		res.Action = ActionSkipped
		res.Reason = "already up to date"
		return res, nil
	}

	if anyExisted || alreadyActive {
		res.Action = ActionUpdated
	} else {
		res.Action = ActionInstalled
	}
	res.Reason = "core.hooksPath -> " + hooksDirSlash
	if needSavePrev {
		res.Reason += "; preserved previous core.hooksPath"
	}

	if dryRun {
		return res, nil
	}

	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		return res, fmt.Errorf("create hooks directory %q: %w", hooksDir, err)
	}
	for _, name := range managedClientHooks {
		p := filepath.Join(hooksDir, name)
		if err := writeGlobalHookScript(p, scripts[name]); err != nil {
			return res, fmt.Errorf("write global hook %q: %w", p, err)
		}
	}

	if needSavePrev {
		if err := gitConfigGlobalSet(realGit, gitEnv, "by.previousHooksPath", curHooksPath); err != nil {
			return res, fmt.Errorf("save by.previousHooksPath: %w", err)
		}
	}
	if !alreadyActive {
		if err := gitConfigGlobalSet(realGit, gitEnv, "core.hooksPath", hooksDirSlash); err != nil {
			return res, fmt.Errorf("set global core.hooksPath: %w", err)
		}
	}

	return res, nil
}

func uninstallGlobalHooks(
	hooksDir string,
	homeDir string,
	shimDir string,
	realGitOverride string,
	lookup func(string) (string, bool),
	goos string,
	dryRun bool,
) (TargetResult, error) {
	isWindows := effectiveGOOS(goos) == "windows"
	res := TargetResult{
		Kind: "hooks",
		Name: "global-hooks",
		Path: hooksDir,
	}

	var managedFiles []string
	if entries, err := os.ReadDir(hooksDir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			full := filepath.Join(hooksDir, entry.Name())
			if IsManagedHookFile(full) {
				managedFiles = append(managedFiles, full)
			}
		}
	}

	var (
		realGit       string
		gitEnv        []string
		curHooksPath  string
		prevHooksPath string
		hooksActive   bool
	)
	if rg, rgErr := resolveSetupRealGit(realGitOverride, "", shimDir, lookup, goos); rgErr == nil {
		realGit = rg
		gitEnv = buildSetupGitEnv(homeDir, lookup)
		if cur, _, err := gitConfigGlobalGet(realGit, gitEnv, "core.hooksPath"); err == nil {
			curHooksPath = cur
			hooksActive = curHooksPath != "" && sameHooksDirPath(curHooksPath, hooksDir, homeDir, isWindows)
		}
		if prev, _, err := gitConfigGlobalGet(realGit, gitEnv, "by.previousHooksPath"); err == nil {
			prevHooksPath = strings.TrimSpace(prev)
		}
	}

	if len(managedFiles) == 0 && !hooksActive {
		res.Action = ActionSkipped
		res.Reason = "not installed"
		return res, nil
	}

	res.Action = ActionRemoved
	if hooksActive {
		if prevHooksPath != "" && !sameHooksDirPath(prevHooksPath, hooksDir, homeDir, isWindows) {
			res.Reason = "restored previous core.hooksPath"
		} else {
			res.Reason = "unset global core.hooksPath"
		}
	}

	if dryRun {
		return res, nil
	}

	if hooksActive && realGit != "" {
		if prevHooksPath != "" && !sameHooksDirPath(prevHooksPath, hooksDir, homeDir, isWindows) {
			if err := gitConfigGlobalSet(realGit, gitEnv, "core.hooksPath", prevHooksPath); err != nil {
				return res, fmt.Errorf("restore global core.hooksPath: %w", err)
			}
			if err := gitConfigGlobalUnset(realGit, gitEnv, "by.previousHooksPath"); err != nil {
				return res, fmt.Errorf("unset by.previousHooksPath: %w", err)
			}
		} else {
			if err := gitConfigGlobalUnset(realGit, gitEnv, "core.hooksPath"); err != nil {
				return res, fmt.Errorf("unset global core.hooksPath: %w", err)
			}
			if prevHooksPath != "" {
				_ = gitConfigGlobalUnset(realGit, gitEnv, "by.previousHooksPath")
			}
		}
	}

	for _, full := range managedFiles {
		if err := os.Remove(full); err != nil && !errors.Is(err, os.ErrNotExist) {
			return res, fmt.Errorf("remove managed hook %q: %w", full, err)
		}
	}

	removeDirIfEmpty(hooksDir)
	return res, nil
}

// renderGlobalHookScript generates a pure POSIX sh (LF-only) global hook script
// that forwards to git-by while failing open if git-by is removed.
func renderGlobalHookScript(hookName, gitByBin, goos string, hasPreviousHooksPath bool) string {
	isWindows := effectiveGOOS(goos) == "windows"
	binPath := gitByBin
	if isWindows {
		binPath = strings.ReplaceAll(filepath.ToSlash(gitByBin), `\`, "/")
	}
	binQuoted := shellSingleQuote(binPath)

	checkExpr := `[ -x "$GIT_BY_BIN" ]`
	if isWindows {
		checkExpr = `[ -x "$GIT_BY_BIN" ] || [ -f "$GIT_BY_BIN" ]`
	}

	var sb strings.Builder
	sb.WriteString("#!/bin/sh\n")
	sb.WriteString(ManagedHookMarker + "\n")

	// For non-commit-msg hooks without a recorded previous global hooksPath,
	// short-circuit in pure shell (<1ms, zero Go spawn) when the repo has no
	// local hook file for hookName.
	if hookName != "commit-msg" && !hasPreviousHooksPath {
		sb.WriteString("__git_by_dir=\"${GIT_DIR:-.git}\"\n")
		sb.WriteString("if [ -f \"$__git_by_dir\" ]; then\n")
		sb.WriteString("\tIFS= read -r __git_by_line < \"$__git_by_dir\" 2>/dev/null\n")
		sb.WriteString("\tcase \"$__git_by_line\" in\n")
		sb.WriteString("\t\t\"gitdir: \"*)\n")
		sb.WriteString("\t\t\t__git_by_gd=\"${__git_by_line#gitdir: }\"\n")
		sb.WriteString("\t\t\tcase \"$__git_by_gd\" in\n")
		sb.WriteString("\t\t\t\t/*|[A-Za-z]:/*|[A-Za-z]:\\\\*) __git_by_dir=\"$__git_by_gd\" ;;\n")
		sb.WriteString("\t\t\t\t*)\n")
		sb.WriteString("\t\t\t\t\tcase \"$__git_by_dir\" in\n")
		sb.WriteString("\t\t\t\t\t\t*/*) __git_by_dir=\"${__git_by_dir%/*}/$__git_by_gd\" ;;\n")
		sb.WriteString("\t\t\t\t\t\t*) __git_by_dir=\"$__git_by_gd\" ;;\n")
		sb.WriteString("\t\t\t\t\tesac\n")
		sb.WriteString("\t\t\t\t\t;;\n")
		sb.WriteString("\t\t\tesac\n")
		sb.WriteString("\t\t\t;;\n")
		sb.WriteString("\tesac\n")
		sb.WriteString("fi\n")
		sb.WriteString("__git_by_common=\"$__git_by_dir\"\n")
		sb.WriteString("if [ -f \"$__git_by_dir/commondir\" ]; then\n")
		sb.WriteString("\tIFS= read -r __git_by_rel < \"$__git_by_dir/commondir\" 2>/dev/null\n")
		sb.WriteString("\tcase \"$__git_by_rel\" in\n")
		sb.WriteString("\t\t/*|[A-Za-z]:/*|[A-Za-z]:\\\\*) __git_by_common=\"$__git_by_rel\" ;;\n")
		sb.WriteString("\t\t*) __git_by_common=\"$__git_by_dir/$__git_by_rel\" ;;\n")
		sb.WriteString("\tesac\n")
		sb.WriteString("fi\n")
		sb.WriteString("if [ -d \"$__git_by_common\" ] && [ ! -e \"$__git_by_common/hooks/" + hookName + "\" ]; then\n")
		sb.WriteString("\texit 0\n")
		sb.WriteString("fi\n")
	}

	sb.WriteString("GIT_BY_BIN=" + binQuoted + "\n")
	sb.WriteString("if " + checkExpr + "; then\n")
	sb.WriteString("\t\"$GIT_BY_BIN\" hook " + hookName + " \"$@\"\n")
	sb.WriteString("\texit $?\n")
	sb.WriteString("fi\n")
	sb.WriteString("exit 0\n")
	return sb.String()
}

func writeGlobalHookScript(path, content string) error {
	// Ensure LF-only output regardless of host platform.
	clean := strings.ReplaceAll(content, "\r\n", "\n")
	if err := os.WriteFile(path, []byte(clean), 0o755); err != nil {
		return err
	}
	return os.Chmod(path, 0o755)
}

func resolveSetupRealGit(override, targetBin, shimDir string, lookup func(string) (string, bool), goos string) (string, error) {
	if trimmed := strings.TrimSpace(override); trimmed != "" {
		return trimmed, nil
	}
	selfExe := strings.TrimSpace(targetBin)
	if selfExe == "" {
		if exe, err := os.Executable(); err == nil {
			selfExe = exe
		}
	}
	return shim.ResolveRealGit(lookup, selfExe, shimDir, effectiveGOOS(goos))
}

// buildSetupGitEnv constructs an isolated environment for `git config --global`
// calls during setup and diagnose so unit tests with synthetic HomeDir /
// LookupEnv never read or mutate the host's real ~/.gitconfig.
func buildSetupGitEnv(homeDir string, lookup func(string) (string, bool)) []string {
	var env []string
	set := func(key, val string) {
		for i, entry := range env {
			eq := strings.IndexByte(entry, '=')
			if eq <= 0 {
				continue
			}
			k := entry[:eq]
			if (runtime.GOOS == "windows" && strings.EqualFold(k, key)) || k == key {
				env[i] = key + "=" + val
				return
			}
		}
		env = append(env, key+"="+val)
	}

	// Preserve essential OS runtime variables only.
	for _, key := range []string{
		"SYSTEMROOT",
		"WINDIR",
		"COMSPEC",
		"TEMP",
		"TMP",
		"PATHEXT",
		"OS",
		"SYSTEMDRIVE",
	} {
		if v, ok := os.LookupEnv(key); ok {
			set(key, v)
		}
	}

	if homeDir != "" {
		set("HOME", homeDir)
		set("USERPROFILE", homeDir)
		set("XDG_CONFIG_HOME", filepath.Join(homeDir, ".config"))
	}
	set("GIT_TERMINAL_PROMPT", "0")
	set("LC_ALL", "C")
	set("GIT_BY_DISABLE", "1")

	if lookup != nil {
		for _, key := range []string{
			"HOME",
			"USERPROFILE",
			"XDG_CONFIG_HOME",
			"GIT_CONFIG_GLOBAL",
			"GIT_CONFIG_SYSTEM",
			"GIT_CONFIG_NOSYSTEM",
			"PATH",
			"Path",
			"PATHEXT",
		} {
			if v, ok := lookup(key); ok {
				if key == "Path" {
					set("PATH", v)
				} else {
					set(key, v)
				}
			}
		}
	}
	return env
}

func gitConfigGlobalGet(realGit string, env []string, key string) (string, bool, error) {
	cmd := exec.Command(realGit, "config", "--global", "--get", key)
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return strings.TrimRight(stdout.String(), "\r\n"), true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return "", false, nil
	}
	msg := strings.TrimSpace(stderr.String())
	if msg != "" {
		return "", false, fmt.Errorf("git config --global --get %s: %w: %s", key, err, msg)
	}
	return "", false, fmt.Errorf("git config --global --get %s: %w", key, err)
}

func gitConfigGlobalSet(realGit string, env []string, key, value string) error {
	cmd := exec.Command(realGit, "config", "--global", key, value)
	cmd.Env = env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("git config --global %s: %w: %s", key, err, msg)
		}
		return fmt.Errorf("git config --global %s: %w", key, err)
	}
	return nil
}

func gitConfigGlobalUnset(realGit string, env []string, key string) error {
	cmd := exec.Command(realGit, "config", "--global", "--unset", key)
	cmd.Env = env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 5 {
		return nil
	}
	msg := strings.TrimSpace(stderr.String())
	if msg != "" {
		return fmt.Errorf("git config --global --unset %s: %w: %s", key, err, msg)
	}
	return fmt.Errorf("git config --global --unset %s: %w", key, err)
}

func expandHomePath(p, homeDir string) string {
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

func sameHooksDirPath(rawPath, hooksDir, homeDir string, isWindows bool) bool {
	if strings.TrimSpace(rawPath) == "" || strings.TrimSpace(hooksDir) == "" {
		return false
	}
	expandedA := expandHomePath(rawPath, homeDir)
	expandedB := expandHomePath(hooksDir, homeDir)

	normA := filepath.ToSlash(cleanAbs(expandedA))
	normB := filepath.ToSlash(cleanAbs(expandedB))
	if isWindows {
		if strings.EqualFold(normA, normB) {
			return true
		}
	} else if normA == normB {
		return true
	}
	if infoA, errA := os.Stat(expandedA); errA == nil {
		if infoB, errB := os.Stat(expandedB); errB == nil && os.SameFile(infoA, infoB) {
			return true
		}
	}
	return false
}

func removeDirIfEmpty(dir string) {
	if strings.TrimSpace(dir) == "" {
		return
	}
	_ = os.Remove(dir)
}
