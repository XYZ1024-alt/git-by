package setup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type profileKind string

const (
	profilePOSIX      profileKind = "posix"
	profileFish       profileKind = "fish"
	profileEnvD       profileKind = "environment.d"
	profilePowerShell profileKind = "powershell"
)

type profileTarget struct {
	name            string
	path            string
	kind            profileKind
	createIfMissing bool
	deleteWhenEmpty bool
	preferCRLF      bool
}

func planProfiles(homeDir string, lookup func(string) (string, bool), goos string) []profileTarget {
	xdgConfig := filepath.Join(homeDir, ".config")
	if lookup != nil {
		if v, ok := lookup("XDG_CONFIG_HOME"); ok && strings.TrimSpace(v) != "" {
			xdgConfig = filepath.Clean(strings.TrimSpace(v))
		}
	}
	fishDir := filepath.Join(xdgConfig, "fish")
	fishConf := filepath.Join(fishDir, "conf.d", "git-by.fish")

	switch effectiveGOOS(goos) {
	case "darwin":
		return []profileTarget{
			{
				name:            "zsh env (~/.zshenv)",
				path:            filepath.Join(homeDir, ".zshenv"),
				kind:            profilePOSIX,
				createIfMissing: true,
			},
			{
				name:            "zsh login profile (~/.zprofile)",
				path:            filepath.Join(homeDir, ".zprofile"),
				kind:            profilePOSIX,
				createIfMissing: true,
			},
			{
				name:            "zsh interactive (~/.zshrc)",
				path:            filepath.Join(homeDir, ".zshrc"),
				kind:            profilePOSIX,
				createIfMissing: true,
			},
			{
				name:            "bash (~/.bashrc)",
				path:            filepath.Join(homeDir, ".bashrc"),
				kind:            profilePOSIX,
				createIfMissing: fileExists(filepath.Join(homeDir, ".bashrc")),
			},
			{
				name:            "fish (conf.d/git-by.fish)",
				path:            fishConf,
				kind:            profileFish,
				createIfMissing: dirExists(fishDir),
				deleteWhenEmpty: true,
			},
		}

	case "windows":
		ps7Path := filepath.Join(homeDir, "Documents", "PowerShell", "Microsoft.PowerShell_profile.ps1")
		ps5Dir := filepath.Join(homeDir, "Documents", "WindowsPowerShell")
		ps5Path := filepath.Join(ps5Dir, "Microsoft.PowerShell_profile.ps1")
		return []profileTarget{
			{
				name:            "PowerShell profile",
				path:            ps7Path,
				kind:            profilePowerShell,
				createIfMissing: true,
				preferCRLF:      true,
			},
			{
				name:            "Windows PowerShell 5.1 profile",
				path:            ps5Path,
				kind:            profilePowerShell,
				createIfMissing: dirExists(ps5Dir),
				preferCRLF:      true,
			},
			{
				name:            "Git Bash (~/.bashrc)",
				path:            filepath.Join(homeDir, ".bashrc"),
				kind:            profilePOSIX,
				createIfMissing: true,
			},
			{
				name:            "Git Bash login (~/.bash_profile)",
				path:            filepath.Join(homeDir, ".bash_profile"),
				kind:            profilePOSIX,
				createIfMissing: true,
			},
		}

	default: // linux and other Unix platforms
		zshenvPath := filepath.Join(homeDir, ".zshenv")
		zshrcPath := filepath.Join(homeDir, ".zshrc")
		shellEnv := ""
		if lookup != nil {
			shellEnv, _ = lookup("SHELL")
		}
		wantsZsh := fileExists(zshenvPath) || fileExists(zshrcPath) || strings.Contains(strings.ToLower(shellEnv), "zsh")

		return []profileTarget{
			{
				name:            "zsh env (~/.zshenv)",
				path:            zshenvPath,
				kind:            profilePOSIX,
				createIfMissing: wantsZsh,
			},
			{
				name:            "POSIX login profile (~/.profile)",
				path:            filepath.Join(homeDir, ".profile"),
				kind:            profilePOSIX,
				createIfMissing: true,
			},
			{
				name:            "bash (~/.bashrc)",
				path:            filepath.Join(homeDir, ".bashrc"),
				kind:            profilePOSIX,
				createIfMissing: true,
			},
			{
				name:            "fish (conf.d/git-by.fish)",
				path:            fishConf,
				kind:            profileFish,
				createIfMissing: dirExists(fishDir),
				deleteWhenEmpty: true,
			},
			{
				name:            "systemd environment.d (10-git-by.conf)",
				path:            filepath.Join(xdgConfig, "environment.d", "10-git-by.conf"),
				kind:            profileEnvD,
				createIfMissing: true,
				deleteWhenEmpty: true,
			},
		}
	}
}

func applyProfiles(
	homeDir string,
	shimDir string,
	lookup func(string) (string, bool),
	goos string,
	uninstall bool,
	dryRun bool,
) ([]TargetResult, error) {
	targets := planProfiles(homeDir, lookup, goos)
	defaultShimDir := filepath.Join(homeDir, ".git-by", "shims")
	isDefaultShim := sameNormalizedPath(shimDir, defaultShimDir, effectiveGOOS(goos) == "windows")

	results := make([]TargetResult, 0, len(targets))
	for _, target := range targets {
		res := TargetResult{
			Kind: "profile",
			Name: target.name,
			Path: target.path,
		}

		data, err := os.ReadFile(target.path)
		existed := err == nil
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return results, fmt.Errorf("read profile %q: %w", target.path, err)
		}

		if uninstall {
			if !existed {
				res.Action = ActionSkipped
				res.Reason = "file does not exist"
				results = append(results, res)
				continue
			}

			updated, removed, err := removeManagedBlock(string(data))
			if err != nil {
				return results, fmt.Errorf("update profile %q: %w", target.path, err)
			}
			if !removed {
				res.Action = ActionSkipped
				res.Reason = "no git-by block present"
				results = append(results, res)
				continue
			}

			res.Action = ActionRemoved
			if !dryRun {
				if target.deleteWhenEmpty && strings.TrimSpace(updated) == "" {
					if err := os.Remove(target.path); err != nil && !errors.Is(err, os.ErrNotExist) {
						return results, fmt.Errorf("remove empty profile %q: %w", target.path, err)
					}
				} else {
					if err := writeFilePreserveMode(target.path, []byte(updated)); err != nil {
						return results, fmt.Errorf("write profile %q: %w", target.path, err)
					}
				}
			}
			results = append(results, res)
			continue
		}

		if !existed && !target.createIfMissing {
			res.Action = ActionSkipped
			res.Reason = "shell not detected"
			results = append(results, res)
			continue
		}

		block := renderProfileBlock(target.kind, shimDir, isDefaultShim, goos)
		lineEnding := detectLineEnding(string(data), target.preferCRLF)
		if lineEnding == "\r\n" {
			block = strings.ReplaceAll(block, "\n", "\r\n")
		}

		updated, action, err := upsertManagedBlock(string(data), block, lineEnding)
		if err != nil {
			return results, fmt.Errorf("update profile %q: %w", target.path, err)
		}
		res.Action = action
		if action == ActionSkipped {
			res.Reason = "already configured"
		}

		if action != ActionSkipped && !dryRun {
			if err := os.MkdirAll(filepath.Dir(target.path), 0o755); err != nil {
				return results, fmt.Errorf("create directory for profile %q: %w", target.path, err)
			}
			if err := writeFilePreserveMode(target.path, []byte(updated)); err != nil {
				return results, fmt.Errorf("write profile %q: %w", target.path, err)
			}
		}

		results = append(results, res)
	}

	return results, nil
}

// renderProfileBlock builds the exact managed block for a given profile type.
func renderProfileBlock(kind profileKind, shimDir string, isDefaultShim bool, goos string) string {
	switch kind {
	case profilePOSIX:
		shimExpr := `"$HOME/.git-by/shims"`
		if !isDefaultShim {
			p := shimDir
			if effectiveGOOS(goos) == "windows" {
				p = toGitBashPath(p)
			}
			shimExpr = shellSingleQuote(p)
		}
		// Pure POSIX sh/bash/zsh snippet:
		// 1. Short-circuits with zero work when shimDir is already index 0.
		// 2. Otherwise strips every existing occurrence of shimDir from PATH
		//    (preventing duplicates after macOS /etc/zprofile path_helper or
		//    MSYS2 profile reordering) and prepends it to index 0.
		return strings.Join([]string{
			MarkerStart,
			"__git_by_shims=" + shimExpr,
			`case ":${PATH}:" in`,
			`  ":${__git_by_shims}:"*) ;;`,
			`  *)`,
			`    __git_by_clean=":${PATH}:"`,
			`    __git_by_sep=":${__git_by_shims}:"`,
			`    while :; do`,
			`      case "${__git_by_clean}" in`,
			`        *"${__git_by_sep}"*)`,
			`          __git_by_clean="${__git_by_clean%%"${__git_by_sep}"*}:${__git_by_clean#*"${__git_by_sep}"}"`,
			`          ;;`,
			`        *) break ;;`,
			`      esac`,
			`    done`,
			`    __git_by_clean="${__git_by_clean#:}"`,
			`    __git_by_clean="${__git_by_clean%:}"`,
			`    export PATH="${__git_by_shims}${__git_by_clean:+:${__git_by_clean}}"`,
			`    unset __git_by_clean __git_by_sep`,
			`    ;;`,
			`esac`,
			`unset __git_by_shims`,
			MarkerEnd,
		}, "\n")

	case profileFish:
		shimExpr := `"$HOME/.git-by/shims"`
		if !isDefaultShim {
			shimExpr = shellSingleQuote(shimDir)
		}
		return strings.Join([]string{
			MarkerStart,
			"set -l __git_by_shims " + shimExpr,
			`if not contains -- $__git_by_shims $PATH; or test "$PATH[1]" != "$__git_by_shims"`,
			`    set -l __git_by_new_path $__git_by_shims`,
			`    for __p in $PATH`,
			`        if test "$__p" != "$__git_by_shims"`,
			`            set -a __git_by_new_path $__p`,
			`        end`,
			`    end`,
			`    set -gx PATH $__git_by_new_path`,
			`end`,
			MarkerEnd,
		}, "\n")

	case profileEnvD:
		pathVal := `"$HOME/.git-by/shims:$PATH"`
		if !isDefaultShim {
			escaped := strings.ReplaceAll(shimDir, `\`, `\\`)
			escaped = strings.ReplaceAll(escaped, `"`, `\"`)
			pathVal = `"` + escaped + `:$PATH"`
		}
		return strings.Join([]string{
			MarkerStart,
			"PATH=" + pathVal,
			MarkerEnd,
		}, "\n")

	case profilePowerShell:
		shimExpr := `Join-Path $HOME '.git-by\shims'`
		if !isDefaultShim {
			shimExpr = psSingleQuote(shimDir)
		}
		return strings.Join([]string{
			MarkerStart,
			"$__gitByShims = " + shimExpr,
			`$__gitByParts = @($env:PATH -split ';' | Where-Object { $_ -and ($_.TrimEnd('\') -ine $__gitByShims.TrimEnd('\')) })`,
			`$env:PATH = (@($__gitByShims) + $__gitByParts) -join ';'`,
			`Remove-Variable __gitByShims, __gitByParts -ErrorAction SilentlyContinue`,
			MarkerEnd,
		}, "\n")

	default:
		return ""
	}
}

func upsertManagedBlock(existing, block, lineEnding string) (string, Action, error) {
	startIdx, endIdx, found, err := locateManagedBlock(existing)
	if err != nil {
		return existing, ActionSkipped, err
	}

	if found {
		replacement := existing[:startIdx] + block + existing[endIdx:]
		if !strings.HasSuffix(replacement, "\n") {
			replacement += lineEnding
		}
		if replacement == existing {
			return existing, ActionSkipped, nil
		}
		return replacement, ActionUpdated, nil
	}

	if strings.TrimSpace(existing) == "" {
		return block + lineEnding, ActionInstalled, nil
	}

	out := existing
	if !strings.HasSuffix(out, "\n") {
		out += lineEnding
	}
	if !strings.HasSuffix(out, "\n\n") && !strings.HasSuffix(out, "\r\n\r\n") {
		out += lineEnding
	}
	out += block + lineEnding
	return out, ActionInstalled, nil
}

func removeManagedBlock(existing string) (string, bool, error) {
	startIdx, endIdx, found, err := locateManagedBlock(existing)
	if err != nil || !found {
		return existing, false, err
	}

	// Consume trailing newline immediately following MarkerEnd.
	after := existing[endIdx:]
	if strings.HasPrefix(after, "\r\n") {
		after = after[2:]
	} else if strings.HasPrefix(after, "\n") {
		after = after[1:]
	}

	before := existing[:startIdx]
	// Collapse an extra blank line separator that upsertManagedBlock added.
	if strings.HasSuffix(before, "\r\n\r\n") {
		before = before[:len(before)-2]
	} else if strings.HasSuffix(before, "\n\n") {
		before = before[:len(before)-1]
	}

	if strings.TrimSpace(before) == "" && strings.TrimSpace(after) == "" {
		return "", true, nil
	}
	return before + after, true, nil
}

func hasManagedBlock(content string) bool {
	_, _, found, err := locateManagedBlock(content)
	return err == nil && found
}

// locateManagedBlock returns the byte offsets [start, end) covering the full
// MarkerStart .. MarkerEnd span (inclusive of both marker lines, excluding any
// trailing newline after MarkerEnd).
func locateManagedBlock(content string) (startIdx, endIdx int, found bool, err error) {
	s := strings.Index(content, MarkerStart)
	e := strings.Index(content, MarkerEnd)

	if s == -1 && e == -1 {
		return 0, 0, false, nil
	}
	if s == -1 || e == -1 || e < s {
		return 0, 0, false, errors.New("corrupted git-by initialize markers; please inspect the file manually")
	}

	return s, e + len(MarkerEnd), true, nil
}

func detectLineEnding(existing string, preferCRLF bool) string {
	if strings.Contains(existing, "\r\n") {
		return "\r\n"
	}
	if strings.Contains(existing, "\n") {
		return "\n"
	}
	if preferCRLF {
		return "\r\n"
	}
	return "\n"
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func psSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// toGitBashPath converts a Windows drive path like `D:\tools\git-by\shims` to
// MSYS2/Git Bash POSIX form `/d/tools/git-by/shims`.
func toGitBashPath(p string) string {
	normalized := strings.ReplaceAll(p, `\`, "/")
	if len(normalized) >= 2 && normalized[1] == ':' {
		drive := strings.ToLower(string(normalized[0]))
		rest := strings.TrimPrefix(normalized[2:], "/")
		return "/" + drive + "/" + rest
	}
	return normalized
}

func sameNormalizedPath(a, b string, caseInsensitive bool) bool {
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if caseInsensitive {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func writeFilePreserveMode(path string, data []byte) error {
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	return os.WriteFile(path, data, mode)
}

// PrependWindowsPath returns a semicolon-delimited Windows PATH string with
// dir placed at index 0 while deduplicating existing case-insensitive matches
// and preserving unexpanded environment tokens such as %SystemRoot%.
func PrependWindowsPath(rawPath, dir string) (updated string, changed bool) {
	target := strings.TrimSpace(strings.Trim(dir, `"`))
	if target == "" {
		return rawPath, false
	}

	parts := splitWindowsPath(rawPath)
	if len(parts) > 0 && sameWindowsPathEntry(parts[0], target) {
		// Ensure there are no duplicate occurrences later in PATH.
		hasDup := false
		for _, p := range parts[1:] {
			if sameWindowsPathEntry(p, target) {
				hasDup = true
				break
			}
		}
		if !hasDup {
			return rawPath, false
		}
	}

	out := make([]string, 0, len(parts)+1)
	out = append(out, target)
	for _, p := range parts {
		if sameWindowsPathEntry(p, target) {
			continue
		}
		out = append(out, p)
	}
	return strings.Join(out, ";"), true
}

// RemoveWindowsPath removes all case-insensitive occurrences of dir from a
// semicolon-delimited Windows PATH string without expanding %VAR% tokens.
func RemoveWindowsPath(rawPath, dir string) (updated string, changed bool) {
	target := strings.TrimSpace(strings.Trim(dir, `"`))
	if target == "" {
		return rawPath, false
	}

	parts := splitWindowsPath(rawPath)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if sameWindowsPathEntry(p, target) {
			changed = true
			continue
		}
		out = append(out, p)
	}
	if !changed {
		return rawPath, false
	}
	return strings.Join(out, ";"), true
}

func splitWindowsPath(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ";") {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		out = append(out, trimmed)
	}
	return out
}

func sameWindowsPathEntry(a, b string) bool {
	na := strings.TrimRight(strings.TrimSpace(strings.Trim(a, `"`)), `\/`)
	nb := strings.TrimRight(strings.TrimSpace(strings.Trim(b, `"`)), `\/`)
	return strings.EqualFold(na, nb)
}
