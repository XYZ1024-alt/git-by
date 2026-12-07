package setup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	// MarkerStart marks the start of a git-by managed shell profile block.
	MarkerStart = "# >>> git-by initialize >>>"
	// MarkerEnd marks the end of a git-by managed shell profile block.
	MarkerEnd = "# <<< git-by initialize <<<"
	// VersionFileName stores the appVersion that deployed the current shim.
	VersionFileName = "shim-version"
)

// Action describes the outcome for an individual setup target.
type Action string

const (
	ActionInstalled Action = "installed"
	ActionUpdated   Action = "updated"
	ActionRemoved   Action = "removed"
	ActionSkipped   Action = "skipped"
)

// ErrAccessDenied indicates an operation (such as Windows --system Machine PATH
// modification) requires elevated privileges.
var ErrAccessDenied = errors.New("administrator privileges required")

// Options controls installation, update, or uninstallation of the git-by shim,
// global Git hooks fallback, and PATH configuration.
type Options struct {
	HomeDir    string
	AppVersion string
	TargetBin  string
	RealGit    string
	LookupEnv  func(string) (string, bool)
	NoPath     bool
	NoHooks    bool
	System     bool
	Uninstall  bool
	DryRun     bool
	GOOS       string
}

// TargetResult reports the action performed on a single shim, hooks, profile,
// User PATH, or Machine PATH entry.
type TargetResult struct {
	Kind   string `json:"kind"` // "shim", "hooks", "profile", "user-path", "system-path"
	Name   string `json:"name"`
	Path   string `json:"path"`
	Action Action `json:"action"`
	Reason string `json:"reason,omitempty"`
}

// Summary aggregates all actions performed by Run.
type Summary struct {
	GOOS        string         `json:"goos"`
	ShimDir     string         `json:"shim_dir"`
	ShimPath    string         `json:"shim_path"`
	HooksDir    string         `json:"hooks_dir,omitempty"`
	TargetBin   string         `json:"target_bin,omitempty"`
	Uninstall   bool           `json:"uninstall"`
	DryRun      bool           `json:"dry_run"`
	Results     []TargetResult `json:"results"`
	ActiveCount int            `json:"active_count"`
}

// BaseDir resolves git-by's home directory, honoring GIT_BY_HOME when set and
// defaulting to <homeDir>/.git-by.
func BaseDir(homeDir string, lookup func(string) (string, bool)) string {
	if lookup != nil {
		if v, ok := lookup("GIT_BY_HOME"); ok {
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				return filepath.Clean(trimmed)
			}
		}
	}
	return filepath.Join(homeDir, ".git-by")
}

// ShimDir returns the directory containing the git shim binary.
func ShimDir(homeDir string, lookup func(string) (string, bool)) string {
	return filepath.Join(BaseDir(homeDir, lookup), "shims")
}

// HooksDir returns the directory containing git-by managed global Git hooks.
func HooksDir(homeDir string, lookup func(string) (string, bool)) string {
	return filepath.Join(BaseDir(homeDir, lookup), "hooks")
}

// ShimBinaryName returns the shim executable name for the target OS.
func ShimBinaryName(goos string) string {
	if effectiveGOOS(goos) == "windows" {
		return "git.exe"
	}
	return "git"
}

// ShimBinaryPath returns the full path to the git shim binary.
func ShimBinaryPath(homeDir string, lookup func(string) (string, bool), goos string) string {
	return filepath.Join(ShimDir(homeDir, lookup), ShimBinaryName(goos))
}

// VersionFilePath returns the path to the shim version stamp file.
func VersionFilePath(homeDir string, lookup func(string) (string, bool)) string {
	return filepath.Join(BaseDir(homeDir, lookup), VersionFileName)
}

// ResolveTargetBinary locates the stable git-by binary path to link or copy
// into the shim directory. It prefers git-by found on PATH (excluding shimDir)
// so package-manager symlinks such as /opt/homebrew/bin/git-by are used rather
// than versioned Cellar paths, falling back to fallbackExe or os.Executable().
func ResolveTargetBinary(lookup func(string) (string, bool), shimDir string, fallbackExe string, goos string) (string, error) {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	goos = effectiveGOOS(goos)

	if found, ok := findBinaryInPath("git-by", lookup, shimDir, goos); ok {
		return found, nil
	}

	if trimmed := strings.TrimSpace(fallbackExe); trimmed != "" {
		return filepath.Clean(trimmed), nil
	}

	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve git-by executable: %w", err)
	}
	return filepath.Clean(exe), nil
}

// Run installs, updates, or uninstalls the git-by PATH shim and shell profiles.
func Run(opts Options) (Summary, error) {
	goos := effectiveGOOS(opts.GOOS)
	lookup := opts.LookupEnv
	if lookup == nil {
		lookup = os.LookupEnv
	}

	homeDir := strings.TrimSpace(opts.HomeDir)
	if homeDir == "" {
		var err error
		homeDir, err = os.UserHomeDir()
		if err != nil {
			return Summary{}, fmt.Errorf("determine home directory: %w", err)
		}
	}

	if opts.NoPath && opts.System {
		return Summary{}, errors.New("cannot combine --no-path and --system")
	}
	if opts.System && goos != "windows" {
		return Summary{}, fmt.Errorf("--system is only supported on Windows (current OS: %s)", goos)
	}

	baseDir := BaseDir(homeDir, lookup)
	shimDir := filepath.Join(baseDir, "shims")
	hooksDir := filepath.Join(baseDir, "hooks")
	shimPath := filepath.Join(shimDir, ShimBinaryName(goos))
	versionPath := filepath.Join(baseDir, VersionFileName)

	summary := Summary{
		GOOS:      goos,
		ShimDir:   shimDir,
		ShimPath:  shimPath,
		HooksDir:  hooksDir,
		Uninstall: opts.Uninstall,
		DryRun:    opts.DryRun,
	}

	if opts.Uninstall {
		res, err := uninstallShim(defaultShimFS, shimDir, shimPath, versionPath, goos, opts.DryRun)
		if err != nil {
			return summary, err
		}
		summary.addResult(res)

		if !opts.NoHooks {
			hookRes, err := uninstallGlobalHooks(hooksDir, homeDir, shimDir, opts.RealGit, lookup, goos, opts.DryRun)
			if err != nil {
				return summary, err
			}
			summary.addResult(hookRes)
		}
		if !opts.DryRun {
			removeDirIfEmpty(shimDir)
			removeDirIfEmpty(hooksDir)
			removeDirIfEmpty(baseDir)
		}
	} else {
		targetBin := strings.TrimSpace(opts.TargetBin)
		if targetBin == "" {
			var err error
			targetBin, err = ResolveTargetBinary(lookup, shimDir, "", goos)
			if err != nil {
				return summary, err
			}
		}
		summary.TargetBin = targetBin

		res, err := installShim(defaultShimFS, shimDir, shimPath, versionPath, targetBin, opts.AppVersion, goos, opts.DryRun)
		if err != nil {
			return summary, err
		}
		summary.addResult(res)

		if !opts.NoHooks {
			hookRes, err := installGlobalHooks(hooksDir, homeDir, shimDir, targetBin, opts.RealGit, lookup, goos, opts.DryRun)
			if err != nil {
				return summary, err
			}
			summary.addResult(hookRes)
		}

		if goos == "windows" && !opts.DryRun {
			ensureSandboxExecuteACLs(baseDir, shimDir, hooksDir, shimPath)
		}
	}

	if !opts.NoPath {
		profileResults, err := applyProfiles(homeDir, shimDir, lookup, goos, opts.Uninstall, opts.DryRun)
		if err != nil {
			return summary, err
		}
		for _, res := range profileResults {
			summary.addResult(res)
		}

		if goos == "windows" {
			userRes, err := updateWindowsUserPath(homeDir, shimDir, lookup, opts.Uninstall, opts.DryRun)
			if err != nil {
				return summary, err
			}
			summary.addResult(userRes)
		}

		if opts.System {
			sysRes, err := updateSystemMachinePath(shimDir, lookup, opts.Uninstall, opts.DryRun)
			if err != nil {
				return summary, err
			}
			summary.addResult(sysRes)
		}
	}

	return summary, nil
}

func (s *Summary) addResult(res TargetResult) {
	s.Results = append(s.Results, res)
	if res.Action != ActionSkipped {
		s.ActiveCount++
	}
}

func effectiveGOOS(goos string) string {
	if strings.TrimSpace(goos) == "" {
		return runtime.GOOS
	}
	return strings.ToLower(strings.TrimSpace(goos))
}

// findBinaryInPath searches PATH for a named binary (without resolving symlinks
// on the returned path), optionally skipping skipDir.
func findBinaryInPath(name string, lookup func(string) (string, bool), skipDir string, goos string) (string, bool) {
	isWindows := effectiveGOOS(goos) == "windows"
	rawPath := lookupPathValue(lookup, isWindows)
	if rawPath == "" {
		return "", false
	}

	sep := ":"
	if isWindows {
		sep = ";"
	}

	var candidates []string
	if isWindows {
		candidates = windowsCandidateNames(name, lookup)
	} else {
		candidates = []string{name}
	}

	var skipClean string
	var skipInfo os.FileInfo
	if strings.TrimSpace(skipDir) != "" {
		skipClean = cleanAbs(skipDir)
		if info, err := os.Stat(skipDir); err == nil {
			skipInfo = info
		}
	}

	for _, rawDir := range strings.Split(rawPath, sep) {
		dir := strings.TrimSpace(rawDir)
		if isWindows {
			dir = strings.TrimSpace(strings.Trim(dir, `"`))
		}
		if dir == "" {
			continue
		}
		if skipClean != "" && sameDir(dir, skipClean, skipInfo, isWindows) {
			continue
		}
		for _, candName := range candidates {
			cand := filepath.Join(dir, candName)
			info, err := os.Stat(cand)
			if err != nil || info.IsDir() {
				continue
			}
			if !isWindows && runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
				continue
			}
			return cand, true
		}
	}

	return "", false
}

func lookupPathValue(lookup func(string) (string, bool), isWindows bool) string {
	if lookup == nil {
		return ""
	}
	if v, ok := lookup("PATH"); ok && v != "" {
		return v
	}
	if isWindows {
		if v, ok := lookup("Path"); ok && v != "" {
			return v
		}
	}
	return ""
}

func windowsCandidateNames(base string, lookup func(string) (string, bool)) []string {
	raw := ""
	if lookup != nil {
		if v, ok := lookup("PATHEXT"); ok && strings.TrimSpace(v) != "" {
			raw = v
		} else if v, ok := lookup("pathext"); ok && strings.TrimSpace(v) != "" {
			raw = v
		}
	}

	var exts []string
	if raw == "" {
		exts = []string{".exe", ".com", ".cmd", ".bat"}
	} else {
		seen := make(map[string]struct{})
		for _, part := range strings.Split(raw, ";") {
			ext := strings.ToLower(strings.TrimSpace(part))
			if ext == "" {
				continue
			}
			if !strings.HasPrefix(ext, ".") {
				ext = "." + ext
			}
			if _, dup := seen[ext]; dup {
				continue
			}
			seen[ext] = struct{}{}
			exts = append(exts, ext)
		}
		if len(exts) == 0 {
			exts = []string{".exe", ".com", ".cmd", ".bat"}
		}
	}

	// Prioritize .exe and .com before .cmd and .bat.
	var primary, secondary, rest []string
	hasExe, hasCom := false, false
	for _, ext := range exts {
		switch ext {
		case ".exe":
			hasExe = true
		case ".com":
			hasCom = true
		case ".cmd", ".bat":
			secondary = append(secondary, ext)
		default:
			rest = append(rest, ext)
		}
	}
	if hasExe {
		primary = append(primary, ".exe")
	}
	if hasCom {
		primary = append(primary, ".com")
	}

	ordered := make([]string, 0, len(primary)+len(secondary)+len(rest))
	ordered = append(ordered, primary...)
	ordered = append(ordered, secondary...)
	ordered = append(ordered, rest...)

	names := make([]string, 0, len(ordered))
	for _, ext := range ordered {
		names = append(names, base+ext)
	}
	return names
}

func cleanAbs(p string) string {
	cleaned := filepath.Clean(p)
	if abs, err := filepath.Abs(cleaned); err == nil {
		return filepath.Clean(abs)
	}
	return cleaned
}

func sameDir(dir, targetClean string, targetInfo os.FileInfo, isWindows bool) bool {
	if isWindows {
		if strings.EqualFold(cleanAbs(dir), targetClean) {
			return true
		}
	} else if cleanAbs(dir) == targetClean {
		return true
	}
	if targetInfo != nil {
		if info, err := os.Stat(dir); err == nil && os.SameFile(info, targetInfo) {
			return true
		}
	}
	return false
}
