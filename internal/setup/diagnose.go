package setup

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/XYZ1024-alt/git-by/internal/shim"
)

// DiagnoseOptions configures environment inspection performed by Diagnose.
type DiagnoseOptions struct {
	HomeDir    string
	AppVersion string
	LookupEnv  func(string) (string, bool)
	SelfExe    string
	GOOS       string
}

// ProfileStatus reports the installation state of one shell profile file.
type ProfileStatus struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	Exists     bool   `json:"exists"`
	Configured bool   `json:"configured"`
}

// Diagnosis summarizes the health of the git-by shim installation and PATH
// ordering for `git by doctor`.
type Diagnosis struct {
	GOOS                 string          `json:"goos"`
	GitByInPath          bool            `json:"git_by_in_path"`
	GitByPath            string          `json:"git_by_path,omitempty"`
	ShimDir              string          `json:"shim_dir"`
	ShimBinaryPath       string          `json:"shim_binary_path"`
	ShimExists           bool            `json:"shim_exists"`
	ShimRunnable         bool            `json:"shim_runnable"`
	ShimIsSymlink        bool            `json:"shim_is_symlink"`
	ShimTarget           string          `json:"shim_target,omitempty"`
	InstalledVersion     string          `json:"installed_version,omitempty"`
	AppVersion           string          `json:"app_version,omitempty"`
	VersionMatch         bool            `json:"version_match"`
	ShimDirInPath        bool            `json:"shim_dir_in_path"`
	ActiveInCurrentShell bool            `json:"active_in_current_shell"`
	FirstGitInPath       string          `json:"first_git_in_path,omitempty"`
	ShadowedBySystemGit  bool            `json:"shadowed_by_system_git"`
	RealGitPath          string          `json:"real_git_path,omitempty"`
	RealGitError         string          `json:"real_git_error,omitempty"`
	HooksDir             string          `json:"hooks_dir"`
	CommitMsgHookExists  bool            `json:"commit_msg_hook_exists"`
	GlobalHooksPath      string          `json:"global_hooks_path,omitempty"`
	PreviousHooksPath    string          `json:"previous_hooks_path,omitempty"`
	GlobalHooksActive    bool            `json:"global_hooks_active"`
	Profiles             []ProfileStatus `json:"profiles"`
}

// Diagnose inspects the current environment, shim binary, version stamp,
// effective PATH precedence, downstream real git, and shell profile status.
func Diagnose(opts DiagnoseOptions) Diagnosis {
	goos := effectiveGOOS(opts.GOOS)
	isWindows := goos == "windows"
	lookup := opts.LookupEnv
	if lookup == nil {
		lookup = os.LookupEnv
	}

	homeDir := strings.TrimSpace(opts.HomeDir)
	if homeDir == "" {
		if h, err := os.UserHomeDir(); err == nil {
			homeDir = h
		}
	}

	baseDir := BaseDir(homeDir, lookup)
	shimDir := filepath.Join(baseDir, "shims")
	hooksDir := filepath.Join(baseDir, "hooks")
	shimPath := filepath.Join(shimDir, ShimBinaryName(goos))
	versionPath := filepath.Join(baseDir, VersionFileName)

	diag := Diagnosis{
		GOOS:           goos,
		ShimDir:        shimDir,
		ShimBinaryPath: shimPath,
		HooksDir:       hooksDir,
		AppVersion:     strings.TrimSpace(opts.AppVersion),
	}

	// 1. Check git-by on PATH (excluding shimDir).
	if gitByPath, ok := findBinaryInPath("git-by", lookup, shimDir, goos); ok {
		diag.GitByInPath = true
		diag.GitByPath = gitByPath
	}

	// 2. Check shim existence, symlink target, and runnability.
	var shimStat os.FileInfo
	if linfo, err := os.Lstat(shimPath); err == nil {
		diag.ShimExists = true
		if linfo.Mode()&os.ModeSymlink != 0 {
			diag.ShimIsSymlink = true
			if target, err := os.Readlink(shimPath); err == nil {
				diag.ShimTarget = target
			}
		}
		if sinfo, err := os.Stat(shimPath); err == nil && !sinfo.IsDir() {
			shimStat = sinfo
			if isWindows || runtime.GOOS == "windows" || sinfo.Mode()&0o111 != 0 {
				diag.ShimRunnable = true
			}
		}
	}

	// 3. Check version match.
	diag.InstalledVersion = readVersionStamp(versionPath)
	if diag.AppVersion != "" {
		diag.VersionMatch = diag.InstalledVersion == diag.AppVersion
	} else {
		diag.VersionMatch = diag.InstalledVersion != ""
	}

	// 4. Check PATH membership and first git resolution.
	diag.ShimDirInPath = pathContainsDir(lookup, shimDir, isWindows)
	if firstGit, ok := findBinaryInPath("git", lookup, "", goos); ok {
		diag.FirstGitInPath = firstGit
		if matchesShimPath(firstGit, shimPath, shimStat, isWindows) {
			diag.ActiveInCurrentShell = true
		} else {
			diag.ShadowedBySystemGit = true
		}
	}

	// 5. Resolve downstream real git via internal/shim.
	selfExe := strings.TrimSpace(opts.SelfExe)
	if selfExe == "" {
		if exe, err := os.Executable(); err == nil {
			selfExe = exe
		}
	}
	if realGit, err := shim.ResolveRealGit(lookup, selfExe, shimDir, goos); err == nil {
		diag.RealGitPath = realGit
	} else {
		diag.RealGitError = err.Error()
	}

	// 5b. Inspect global Git hooks fallback directory and git core.hooksPath.
	commitMsgPath := filepath.Join(hooksDir, "commit-msg")
	if info, err := os.Stat(commitMsgPath); err == nil && !info.IsDir() {
		if (isWindows || runtime.GOOS == "windows" || info.Mode()&0o111 != 0) && IsManagedHookFile(commitMsgPath) {
			diag.CommitMsgHookExists = true
		}
	}
	if diag.RealGitPath != "" {
		gitEnv := buildSetupGitEnv(homeDir, lookup)
		if cur, _, err := gitConfigGlobalGet(diag.RealGitPath, gitEnv, "core.hooksPath"); err == nil && strings.TrimSpace(cur) != "" {
			diag.GlobalHooksPath = cur
			if sameHooksDirPath(cur, hooksDir, homeDir, isWindows) {
				diag.GlobalHooksActive = true
			}
		}
		if prev, _, err := gitConfigGlobalGet(diag.RealGitPath, gitEnv, "by.previousHooksPath"); err == nil && strings.TrimSpace(prev) != "" {
			diag.PreviousHooksPath = prev
		}
	}

	// 6. Inspect configured shell profiles.
	targets := planProfiles(homeDir, lookup, goos)
	diag.Profiles = make([]ProfileStatus, 0, len(targets))
	for _, target := range targets {
		st := ProfileStatus{
			Name: target.name,
			Path: target.path,
		}
		if data, err := os.ReadFile(target.path); err == nil {
			st.Exists = true
			st.Configured = hasManagedBlock(string(data))
		}
		diag.Profiles = append(diag.Profiles, st)
	}

	return diag
}

func pathContainsDir(lookup func(string) (string, bool), targetDir string, isWindows bool) bool {
	rawPath := lookupPathValue(lookup, isWindows)
	if rawPath == "" {
		return false
	}
	sep := ":"
	if isWindows {
		sep = ";"
	}
	targetClean := cleanAbs(targetDir)
	targetInfo, _ := os.Stat(targetDir)

	for _, rawDir := range strings.Split(rawPath, sep) {
		dir := strings.TrimSpace(rawDir)
		if isWindows {
			dir = strings.TrimSpace(strings.Trim(dir, `"`))
		}
		if dir == "" {
			continue
		}
		if sameDir(dir, targetClean, targetInfo, isWindows) {
			return true
		}
	}
	return false
}

func matchesShimPath(candidate, shimPath string, shimStat os.FileInfo, isWindows bool) bool {
	if sameNormalizedPath(cleanAbs(candidate), cleanAbs(shimPath), isWindows) {
		return true
	}
	if shimStat != nil {
		if candInfo, err := os.Stat(candidate); err == nil && os.SameFile(candInfo, shimStat) {
			return true
		}
	}
	return false
}
