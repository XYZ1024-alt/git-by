package setup

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/XYZ1024-alt/git-by/internal/shim"
)

func makeLookup(env map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	}
}

func writeFakeExecutable(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestBaseDirAndShimDir(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	if got := ShimDir(home, makeLookup(nil)); got != filepath.Join(home, ".git-by", "shims") {
		t.Fatalf("default ShimDir = %q, want %q", got, filepath.Join(home, ".git-by", "shims"))
	}

	custom := filepath.Join(t.TempDir(), "custom-home")
	if got := ShimDir(home, makeLookup(map[string]string{"GIT_BY_HOME": custom})); got != filepath.Join(custom, "shims") {
		t.Fatalf("custom ShimDir = %q, want %q", got, filepath.Join(custom, "shims"))
	}
}

func TestResolveTargetBinary_PrefersPathExcludingShimDir(t *testing.T) {
	tmp := t.TempDir()
	shimDir := filepath.Join(tmp, "shims")
	brewBinDir := filepath.Join(tmp, "homebrew", "bin")
	cellarBin := filepath.Join(tmp, "homebrew", "Cellar", "git-by", "1.0.0", "bin", "git-by.exe")

	// Put a decoy git-by.exe inside shimDir that must be skipped.
	writeFakeExecutable(t, filepath.Join(shimDir, "git-by.exe"), "decoy")
	stableBin := filepath.Join(brewBinDir, "git-by.exe")
	writeFakeExecutable(t, stableBin, "stable-v1")
	writeFakeExecutable(t, cellarBin, "cellar-v1")

	env := map[string]string{
		"PATH": shimDir + ";" + brewBinDir,
	}
	got, err := ResolveTargetBinary(makeLookup(env), shimDir, cellarBin, "windows")
	if err != nil {
		t.Fatalf("ResolveTargetBinary error: %v", err)
	}
	if !strings.EqualFold(filepath.Clean(got), filepath.Clean(stableBin)) {
		t.Fatalf("got %q, want stable PATH binary %q", got, stableBin)
	}

	// When PATH has no git-by, fall back to fallbackExe.
	got, err = ResolveTargetBinary(makeLookup(map[string]string{"PATH": shimDir}), shimDir, cellarBin, "windows")
	if err != nil {
		t.Fatalf("ResolveTargetBinary fallback error: %v", err)
	}
	if filepath.Clean(got) != filepath.Clean(cellarBin) {
		t.Fatalf("got %q, want fallback %q", got, cellarBin)
	}
}

func TestRun_DarwinLifecycleAndProfiles(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	targetBin := filepath.Join(tmp, "bin", "git-by")
	writeFakeExecutable(t, targetBin, "binary-v1")

	// Pre-populate .zprofile with existing user content (including path_helper)
	// and create ~/.bashrc and ~/.config/fish so optional targets activate.
	zprofilePath := filepath.Join(home, ".zprofile")
	origZprofile := "# existing user zprofile\neval \"$(/usr/libexec/path_helper -s)\"\n"
	if err := os.WriteFile(zprofilePath, []byte(origZprofile), 0o644); err != nil {
		t.Fatal(err)
	}
	bashrcPath := filepath.Join(home, ".bashrc")
	if err := os.WriteFile(bashrcPath, []byte("# existing bashrc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".config", "fish"), 0o755); err != nil {
		t.Fatal(err)
	}

	opts := Options{
		HomeDir:    home,
		AppVersion: "1.2.3",
		TargetBin:  targetBin,
		LookupEnv:  makeLookup(map[string]string{}),
		NoHooks:    true,
		GOOS:       "darwin",
	}

	// DryRun must make no filesystem changes.
	dryOpts := opts
	dryOpts.DryRun = true
	drySum, err := Run(dryOpts)
	if err != nil {
		t.Fatalf("DryRun failed: %v", err)
	}
	if drySum.ActiveCount == 0 {
		t.Fatalf("expected non-zero ActiveCount in DryRun")
	}
	if _, err := os.Lstat(ShimBinaryPath(home, opts.LookupEnv, "darwin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("DryRun should not create shim binary")
	}

	// Real install.
	sum, err := Run(opts)
	if err != nil {
		t.Fatalf("darwin install failed: %v", err)
	}
	if sum.ActiveCount != 6 { // shim + zshenv + zprofile + zshrc + bashrc + fish
		t.Fatalf("ActiveCount = %d, want 6; results=%+v", sum.ActiveCount, sum.Results)
	}

	// Verify version stamp.
	if got := readVersionStamp(VersionFilePath(home, opts.LookupEnv)); got != "1.2.3" {
		t.Fatalf("shim-version = %q, want 1.2.3", got)
	}

	// Verify managed block was appended AFTER existing path_helper line in .zprofile.
	zprofileData, err := os.ReadFile(zprofilePath)
	if err != nil {
		t.Fatal(err)
	}
	zprofileStr := string(zprofileData)
	phIdx := strings.Index(zprofileStr, "path_helper")
	markerIdx := strings.Index(zprofileStr, MarkerStart)
	if phIdx < 0 || markerIdx < 0 || markerIdx < phIdx {
		t.Fatalf("expected git-by block appended after path_helper in .zprofile:\n%s", zprofileStr)
	}
	if !strings.Contains(zprofileStr, MarkerEnd) {
		t.Fatalf("missing MarkerEnd in .zprofile")
	}

	// Verify fish conf created.
	fishPath := filepath.Join(home, ".config", "fish", "conf.d", "git-by.fish")
	if _, err := os.Stat(fishPath); err != nil {
		t.Fatalf("expected fish conf at %s: %v", fishPath, err)
	}

	// Idempotent re-run must skip everything.
	sum2, err := Run(opts)
	if err != nil {
		t.Fatalf("second darwin run failed: %v", err)
	}
	if sum2.ActiveCount != 0 {
		t.Fatalf("expected idempotent ActiveCount=0, got %d; results=%+v", sum2.ActiveCount, sum2.Results)
	}

	// Uninstall must cleanly remove shim, version stamp, fish file, and blocks while preserving user lines.
	unOpts := opts
	unOpts.Uninstall = true
	unSum, err := Run(unOpts)
	if err != nil {
		t.Fatalf("darwin uninstall failed: %v", err)
	}
	if unSum.ActiveCount != 6 {
		t.Fatalf("uninstall ActiveCount = %d, want 6; results=%+v", unSum.ActiveCount, unSum.Results)
	}
	if _, err := os.Lstat(ShimBinaryPath(home, opts.LookupEnv, "darwin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected shim removed")
	}
	if _, err := os.Stat(fishPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected empty fish conf file removed")
	}
	zprofileAfter, err := os.ReadFile(zprofilePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(zprofileAfter) != origZprofile {
		t.Fatalf(".zprofile not cleanly restored:\ngot:  %q\nwant: %q", string(zprofileAfter), origZprofile)
	}
}

func TestRun_LinuxProfilesAndEnvironmentD(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	targetBin := filepath.Join(tmp, "bin", "git-by")
	writeFakeExecutable(t, targetBin, "linux-bin")

	// Without zsh or fish, only shim + .profile + .bashrc + environment.d should be active.
	opts := Options{
		HomeDir:    home,
		AppVersion: "2.0.0",
		TargetBin:  targetBin,
		LookupEnv:  makeLookup(map[string]string{"SHELL": "/bin/bash"}),
		NoHooks:    true,
		GOOS:       "linux",
	}
	sum, err := Run(opts)
	if err != nil {
		t.Fatalf("linux install failed: %v", err)
	}
	if sum.ActiveCount != 4 {
		t.Fatalf("ActiveCount = %d, want 4; results=%+v", sum.ActiveCount, sum.Results)
	}

	envDPath := filepath.Join(home, ".config", "environment.d", "10-git-by.conf")
	envDData, err := os.ReadFile(envDPath)
	if err != nil {
		t.Fatalf("read environment.d conf: %v", err)
	}
	if !strings.Contains(string(envDData), `PATH="$HOME/.git-by/shims:$PATH"`) {
		t.Fatalf("unexpected environment.d content:\n%s", string(envDData))
	}
	if _, err := os.Stat(filepath.Join(home, ".zshenv")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected .zshenv skipped when zsh not detected")
	}

	// Now simulate SHELL=/usr/bin/zsh -> .zshenv should be installed.
	opts.LookupEnv = makeLookup(map[string]string{"SHELL": "/usr/bin/zsh"})
	sumZsh, err := Run(opts)
	if err != nil {
		t.Fatalf("linux zsh install failed: %v", err)
	}
	if sumZsh.ActiveCount != 1 {
		t.Fatalf("expected only .zshenv added (ActiveCount=1), got %d; results=%+v", sumZsh.ActiveCount, sumZsh.Results)
	}
	if _, err := os.Stat(filepath.Join(home, ".zshenv")); err != nil {
		t.Fatalf("expected .zshenv created when SHELL=zsh")
	}

	// Uninstall removes environment.d file completely when empty.
	opts.Uninstall = true
	if _, err := Run(opts); err != nil {
		t.Fatalf("linux uninstall failed: %v", err)
	}
	if _, err := os.Stat(envDPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected empty 10-git-by.conf removed on uninstall")
	}
}

func TestRun_WindowsProfilesAndFlags(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	targetBin := filepath.Join(tmp, "bin", "git-by.exe")
	writeFakeExecutable(t, targetBin, "win-bin-v1")

	opts := Options{
		HomeDir:    home,
		AppVersion: "3.0.0",
		TargetBin:  targetBin,
		LookupEnv:  makeLookup(map[string]string{}),
		NoHooks:    true,
		GOOS:       "windows",
	}

	sum, err := Run(opts)
	if err != nil {
		t.Fatalf("windows install failed: %v", err)
	}
	// shim + PowerShell 7 + WindowsPowerShell 5.1 (created even when Documents\WindowsPowerShell was absent) + .bashrc + .bash_profile
	// (Windows User PATH is skipped in isolated test HOME unless GIT_BY_WINDOWS_USER_PATH_FILE is provided.)
	if sum.ActiveCount != 5 {
		t.Fatalf("ActiveCount = %d, want 5; results=%+v", sum.ActiveCount, sum.Results)
	}

	ps7Path := filepath.Join(home, "Documents", "PowerShell", "Microsoft.PowerShell_profile.ps1")
	ps7Data, err := os.ReadFile(ps7Path)
	if err != nil {
		t.Fatalf("read ps7 profile: %v", err)
	}
	if !strings.Contains(string(ps7Data), MarkerStart) || !strings.Contains(string(ps7Data), `$env:PATH`) {
		t.Fatalf("unexpected PowerShell 7 profile:\n%s", string(ps7Data))
	}

	ps5Path := filepath.Join(home, "Documents", "WindowsPowerShell", "Microsoft.PowerShell_profile.ps1")
	ps5Data, err := os.ReadFile(ps5Path)
	if err != nil {
		t.Fatalf("expected Windows PowerShell 5.1 profile created by default: %v", err)
	}
	if !strings.Contains(string(ps5Data), MarkerStart) || !strings.Contains(string(ps5Data), `$env:PATH`) {
		t.Fatalf("unexpected Windows PowerShell 5.1 profile:\n%s", string(ps5Data))
	}

	// Git Bash files MUST use LF (no CRLF) so bash does not choke on \r.
	bashrcData, err := os.ReadFile(filepath.Join(home, ".bashrc"))
	if err != nil {
		t.Fatalf("read .bashrc: %v", err)
	}
	if strings.Contains(string(bashrcData), "\r\n") {
		t.Fatalf("Git Bash .bashrc must not contain CRLF")
	}
	if !strings.Contains(string(bashrcData), `"$HOME/.git-by/shims"`) {
		t.Fatalf("expected default HOME shims path in .bashrc:\n%s", string(bashrcData))
	}

	// Validate flag conflicts.
	if _, err := Run(Options{HomeDir: home, NoPath: true, System: true, GOOS: "windows"}); err == nil {
		t.Fatalf("expected error combining --no-path and --system")
	}
	if _, err := Run(Options{HomeDir: home, System: true, GOOS: "linux"}); err == nil {
		t.Fatalf("expected error using --system on linux")
	}

	// Test NoPath + NoHooks installs only shim.
	home2 := filepath.Join(tmp, "home2")
	noPathSum, err := Run(Options{
		HomeDir:    home2,
		AppVersion: "3.0.0",
		TargetBin:  targetBin,
		LookupEnv:  makeLookup(map[string]string{}),
		NoPath:     true,
		NoHooks:    true,
		GOOS:       "windows",
	})
	if err != nil {
		t.Fatalf("NoPath install failed: %v", err)
	}
	if len(noPathSum.Results) != 1 || noPathSum.Results[0].Kind != "shim" {
		t.Fatalf("expected only shim result under NoPath, got %+v", noPathSum.Results)
	}
}

func TestWindowsRenameAside_InstallUpdateRollbackAndUninstall(t *testing.T) {
	tmp := t.TempDir()
	baseDir := filepath.Join(tmp, ".git-by")
	shimDir := filepath.Join(baseDir, "shims")
	shimPath := filepath.Join(shimDir, "git.exe")
	verPath := filepath.Join(baseDir, VersionFileName)

	binV1 := filepath.Join(tmp, "git-by-v1.exe")
	binV2 := filepath.Join(tmp, "git-by-v2.exe")
	writeFakeExecutable(t, binV1, "binary-payload-v1")
	writeFakeExecutable(t, binV2, "binary-payload-v2-updated")

	var tick int64 = 1000
	nextNano := func() int64 {
		tick++
		return tick
	}

	// Step 1: Initial install with symlink disallowed (forces copy path).
	noSymlinkFS := shimFS{
		symlink: func(_, _ string) error { return errors.New("privilege not held") },
		rename:  os.Rename,
		remove:  os.Remove,
		nowNano: nextNano,
	}
	res, err := installWindowsShim(noSymlinkFS, shimDir, shimPath, verPath, binV1, "1.0.0", false)
	if err != nil {
		t.Fatalf("initial windows shim install failed: %v", err)
	}
	if res.Action != ActionInstalled {
		t.Fatalf("Action = %s, want installed", res.Action)
	}

	// Plant a stale .git.exe.old file to confirm sweep cleans it up.
	staleOld := filepath.Join(shimDir, ".git.exe.old.stale")
	writeFakeExecutable(t, staleOld, "old-junk")

	// Step 2: Simulate active sharing lock on shimPath during upgrade to v2:
	// - First direct rename(tmp, shimPath) fails with sharing violation.
	// - Rename(shimPath, .git.exe.old.*) succeeds (NTFS allows renaming running .exe).
	// - Second rename(tmp, shimPath) succeeds.
	// - Removing the newly created .git.exe.old.* fails (still running), leaving it for next sweep.
	directRenameBlocked := true
	var capturedAside string
	lockedUpgradeFS := shimFS{
		symlink: func(_, _ string) error { return errors.New("privilege not held") },
		rename: func(oldp, newp string) error {
			if newp == shimPath && directRenameBlocked {
				directRenameBlocked = false
				return errors.New("sharing violation: target git.exe is in use")
			}
			if oldp == shimPath && strings.Contains(filepath.Base(newp), oldWinShimPrefix) {
				capturedAside = newp
			}
			return os.Rename(oldp, newp)
		},
		remove: func(p string) error {
			if p == capturedAside {
				return errors.New("sharing violation: aside file still running")
			}
			return os.Remove(p)
		},
		nowNano: nextNano,
	}

	res2, err := installWindowsShim(lockedUpgradeFS, shimDir, shimPath, verPath, binV2, "2.0.0", false)
	if err != nil {
		t.Fatalf("locked upgrade via rename-aside failed: %v", err)
	}
	if res2.Action != ActionUpdated {
		t.Fatalf("Action = %s, want updated", res2.Action)
	}
	if !strings.Contains(res2.Reason, "renamed in-use shim aside") {
		t.Fatalf("expected rename-aside reason, got %q", res2.Reason)
	}
	if capturedAside == "" {
		t.Fatalf("expected active shim to be renamed aside")
	}
	// Stale old file must have been swept; newly created aside still exists because remove was blocked.
	if _, err := os.Stat(staleOld); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected stale .git.exe.old file to be swept")
	}
	if _, err := os.Stat(capturedAside); err != nil {
		t.Fatalf("expected still-in-use aside file %s to remain until next sweep: %v", capturedAside, err)
	}
	gotPayload, err := os.ReadFile(shimPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotPayload) != "binary-payload-v2-updated" {
		t.Fatalf("shim payload = %q, want v2 payload", string(gotPayload))
	}

	// Step 3: Verify rollback if second rename(tmp, dst) fails after renaming active shim aside.
	tmpStaged := filepath.Join(shimDir, ".git.exe.tmp.fail")
	writeFakeExecutable(t, tmpStaged, "broken-v3")
	renameStep := 0
	rollbackFS := shimFS{
		rename: func(oldp, newp string) error {
			renameStep++
			switch renameStep {
			case 1:
				// Direct rename(tmp, dst) fails.
				return errors.New("sharing violation")
			case 2:
				// Rename(dst, aside) succeeds.
				return os.Rename(oldp, newp)
			case 3:
				// Rename(tmp, dst) fails unexpectedly.
				return errors.New("disk failure")
			default:
				// Rollback rename(aside, dst) succeeds.
				return os.Rename(oldp, newp)
			}
		},
		remove:  os.Remove,
		nowNano: nextNano,
	}
	if _, err := replaceWithRenameAside(rollbackFS, tmpStaged, shimPath, shimDir); err == nil {
		t.Fatalf("expected error from failing staged rename")
	}
	// Original v2 shim must be restored intact!
	restoredPayload, err := os.ReadFile(shimPath)
	if err != nil {
		t.Fatalf("expected rollback to restore shimPath: %v", err)
	}
	if string(restoredPayload) != "binary-payload-v2-updated" {
		t.Fatalf("rollback payload = %q, want v2", string(restoredPayload))
	}
	_ = os.Remove(tmpStaged)

	// Step 4: Uninstall when shimPath cannot be deleted (sharing lock) must rename it aside
	// AND sweep the previous capturedAside file.
	lockedUninstallFS := shimFS{
		rename: os.Rename,
		remove: func(p string) error {
			if p == shimPath {
				return errors.New("sharing violation: running shim cannot be deleted")
			}
			return os.Remove(p)
		},
		nowNano: nextNano,
	}
	unRes, err := uninstallShim(lockedUninstallFS, shimDir, shimPath, verPath, "windows", false)
	if err != nil {
		t.Fatalf("locked uninstall failed: %v", err)
	}
	if unRes.Action != ActionRemoved {
		t.Fatalf("uninstall Action = %s, want removed", unRes.Action)
	}
	if !strings.Contains(unRes.Reason, "renamed aside") {
		t.Fatalf("expected renamed aside reason, got %q", unRes.Reason)
	}
	if _, err := os.Lstat(shimPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("git.exe must no longer exist at %s after locked uninstall", shimPath)
	}
	if _, err := os.Stat(capturedAside); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("previous aside file %s should have been swept on uninstall", capturedAside)
	}
}

func findPOSIXShellForTest() string {
	if runtime.GOOS == "windows" {
		// Avoid C:\Windows\System32\bash.exe (WSL launcher) which can stall
		// waiting on WSL VM startup; locate Git for Windows's native bash.exe.
		if gitPath, err := exec.LookPath("git"); err == nil {
			gitRoot := filepath.Dir(filepath.Dir(gitPath))
			for _, rel := range []string{
				filepath.Join(gitRoot, "bin", "bash.exe"),
				filepath.Join(gitRoot, "usr", "bin", "bash.exe"),
			} {
				if _, err := os.Stat(rel); err == nil {
					return rel
				}
			}
		}
		for _, cand := range []string{
			`C:\Program Files\Git\bin\bash.exe`,
			`C:\Program Files\Git\usr\bin\bash.exe`,
		} {
			if _, err := os.Stat(cand); err == nil {
				return cand
			}
		}
		return ""
	}
	if p, err := exec.LookPath("bash"); err == nil {
		return p
	}
	if p, err := exec.LookPath("sh"); err == nil {
		return p
	}
	return ""
}

func TestPOSIXProfileBlock_PathHelperRePromotion(t *testing.T) {
	bashPath := findPOSIXShellForTest()
	if bashPath == "" {
		t.Skip("POSIX shell not available for live path_helper re-promotion test")
	}

	block := renderProfileBlock(profilePOSIX, "/fake/home/.git-by/shims", true, "darwin")
	// Simulate macOS login shell:
	// 1. ~/.zshenv prepends $HOME/.git-by/shims
	// 2. /etc/zprofile runs path_helper, demoting $HOME/.git-by/shims behind /usr/local/bin:/usr/bin:/bin
	// 3. ~/.zprofile runs our block -> must re-promote to index 0 with zero duplicates
	// 4. ~/.zshrc runs our block -> must remain idempotent
	script := strings.Join([]string{
		`set -e`,
		`HOME="/tmp/gitby-test-home"`,
		`PATH="/usr/bin:/bin"`,
		block,
		`# Simulate macOS /etc/zprofile path_helper demoting shims behind system paths + duplicate`,
		`PATH="/usr/local/bin:/usr/bin:/bin:${HOME}/.git-by/shims:/sbin:${HOME}/.git-by/shims"`,
		block,
		`# Simulate ~/.zshrc running the same block again`,
		block,
		`printf '%s' "$PATH"`,
	}, "\n")

	cmd := exec.Command(bashPath, "-c", script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("bash execution failed: %v\noutput: %s", err, string(out))
	}

	want := "/tmp/gitby-test-home/.git-by/shims:/usr/local/bin:/usr/bin:/bin:/sbin"
	if got := string(out); got != want {
		t.Fatalf("PATH after path_helper re-promotion =\n  %q\nwant:\n  %q", got, want)
	}

	// Also verify empty initial PATH produces no trailing colon.
	emptyScript := strings.Join([]string{
		`set -e`,
		`HOME="/tmp/gitby-test-home"`,
		`PATH=""`,
		block,
		`printf '%s' "$PATH"`,
	}, "\n")
	outEmpty, err := exec.Command(bashPath, "-c", emptyScript).CombinedOutput()
	if err != nil {
		t.Fatalf("bash empty PATH failed: %v\noutput: %s", err, string(outEmpty))
	}
	if got, want := string(outEmpty), "/tmp/gitby-test-home/.git-by/shims"; got != want {
		t.Fatalf("empty PATH result = %q, want %q", got, want)
	}
}

func TestPowerShellProfileBlock_LiveExecution(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell profile execution test runs on Windows")
	}
	pwshPath, err := exec.LookPath("pwsh")
	if err != nil {
		pwshPath, err = exec.LookPath("powershell")
	}
	if err != nil {
		t.Skip("pwsh/powershell not available")
	}

	realHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("UserHomeDir: %v", err)
	}
	wantShim := filepath.Join(realHome, ".git-by", "shims")
	// Put a case-variant + trailing-backslash duplicate after Git\cmd to prove
	// the profile block deduplicates and promotes shimDir to index 0.
	demotedEntry := strings.ToLower(wantShim) + `\`

	block := renderProfileBlock(profilePowerShell, wantShim, true, "windows")
	script := strings.Join([]string{
		`$env:PATH = 'C:\Program Files\Git\cmd;C:\Windows\System32;' + ` + psSingleQuote(demotedEntry) + ` + ';C:\Tools'`,
		block,
		block, // run twice to verify idempotency
		`Write-Output $env:PATH`,
	}, "\n")

	cmd := exec.Command(pwshPath, "-NoProfile", "-NonInteractive", "-Command", script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("pwsh execution failed: %v\noutput: %s", err, string(out))
	}

	got := strings.TrimSpace(string(out))
	want := wantShim + `;C:\Program Files\Git\cmd;C:\Windows\System32;C:\Tools`
	if got != want {
		t.Fatalf("PowerShell PATH =\n  %q\nwant:\n  %q", got, want)
	}
}

func TestWindowsPathHelpers_PreserveUnexpandedTokens(t *testing.T) {
	raw := `%SystemRoot%\system32;%SystemRoot%;C:\Program Files\Git\cmd`
	shimDir := `C:\Users\alice\.git-by\shims`

	updated, changed := PrependWindowsPath(raw, shimDir)
	if !changed {
		t.Fatalf("expected changed=true")
	}
	want := shimDir + ";" + raw
	if updated != want {
		t.Fatalf("PrependWindowsPath =\n  %q\nwant:\n  %q", updated, want)
	}
	if !strings.Contains(updated, `%SystemRoot%\system32`) {
		t.Fatalf("must preserve unexpanded %%SystemRoot%% token")
	}

	// Idempotent when already first and unique.
	if _, changed := PrependWindowsPath(updated, shimDir); changed {
		t.Fatalf("expected changed=false when already first")
	}

	// Re-promotes and deduplicates case-insensitively with trailing backslash.
	demoted := `%SystemRoot%\system32;c:\users\alice\.git-by\shims\;C:\Program Files\Git\cmd;C:\Users\Alice\.git-by\shims`
	repromoted, changed := PrependWindowsPath(demoted, shimDir)
	if !changed {
		t.Fatalf("expected changed=true for demoted entry")
	}
	wantRepromoted := shimDir + `;%SystemRoot%\system32;C:\Program Files\Git\cmd`
	if repromoted != wantRepromoted {
		t.Fatalf("repromoted = %q, want %q", repromoted, wantRepromoted)
	}

	// Remove cleanly restores without expanding %SystemRoot%.
	removed, changed := RemoveWindowsPath(repromoted, shimDir)
	if !changed {
		t.Fatalf("expected changed=true on remove")
	}
	if removed != `%SystemRoot%\system32;C:\Program Files\Git\cmd` {
		t.Fatalf("removed = %q", removed)
	}
	if _, changed := RemoveWindowsPath(removed, shimDir); changed {
		t.Fatalf("expected changed=false on second remove")
	}
}

func TestDiagnose(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	gitByDir := filepath.Join(tmp, "git-by-bin")
	realGitDir := filepath.Join(tmp, "real-git-bin")

	gitByBin := filepath.Join(gitByDir, "git-by.exe")
	realGitBin := filepath.Join(realGitDir, "git.exe")
	writeFakeExecutable(t, gitByBin, "git-by-v1")
	writeFakeExecutable(t, realGitBin, "real-git")

	// Install shim and profiles for windows (skip hooks since realGitBin is a fake stub).
	if _, err := Run(Options{
		HomeDir:    home,
		AppVersion: "1.5.0",
		TargetBin:  gitByBin,
		LookupEnv:  makeLookup(map[string]string{}),
		NoHooks:    true,
		GOOS:       "windows",
	}); err != nil {
		t.Fatalf("Run install failed: %v", err)
	}

	shimDir := ShimDir(home, nil)

	t.Run("active healthy environment", func(t *testing.T) {
		env := map[string]string{
			"PATH": strings.Join([]string{shimDir, gitByDir, realGitDir}, ";"),
		}
		diag := Diagnose(DiagnoseOptions{
			HomeDir:    home,
			AppVersion: "1.5.0",
			LookupEnv:  makeLookup(env),
			SelfExe:    gitByBin,
			GOOS:       "windows",
		})
		if !diag.GitByInPath || !strings.EqualFold(filepath.Clean(diag.GitByPath), filepath.Clean(gitByBin)) {
			t.Fatalf("unexpected GitByInPath=%v path=%q", diag.GitByInPath, diag.GitByPath)
		}
		if !diag.ShimExists || !diag.ShimRunnable {
			t.Fatalf("expected ShimExists && ShimRunnable, got %+v", diag)
		}
		if !diag.VersionMatch || diag.InstalledVersion != "1.5.0" {
			t.Fatalf("expected VersionMatch=true (1.5.0), got match=%v installed=%q", diag.VersionMatch, diag.InstalledVersion)
		}
		if !diag.ShimDirInPath || !diag.ActiveInCurrentShell || diag.ShadowedBySystemGit {
			t.Fatalf("expected active shim in PATH, got %+v", diag)
		}
		if !strings.EqualFold(filepath.Clean(diag.RealGitPath), filepath.Clean(realGitBin)) {
			t.Fatalf("RealGitPath = %q, want %q (err=%q)", diag.RealGitPath, realGitBin, diag.RealGitError)
		}

		configuredCount := 0
		for _, p := range diag.Profiles {
			if p.Configured {
				configuredCount++
			}
		}
		if configuredCount != 4 {
			t.Fatalf("expected all 4 windows profiles configured (PS7, PS5.1, .bashrc, .bash_profile), got %d: %+v", configuredCount, diag.Profiles)
		}
	})

	t.Run("shadowed by system git and version mismatch", func(t *testing.T) {
		env := map[string]string{
			"PATH": strings.Join([]string{realGitDir, shimDir, gitByDir}, ";"),
		}
		diag := Diagnose(DiagnoseOptions{
			HomeDir:    home,
			AppVersion: "2.0.0",
			LookupEnv:  makeLookup(env),
			SelfExe:    gitByBin,
			GOOS:       "windows",
		})
		if diag.ActiveInCurrentShell {
			t.Fatalf("expected ActiveInCurrentShell=false when system git precedes shimDir")
		}
		if !diag.ShadowedBySystemGit {
			t.Fatalf("expected ShadowedBySystemGit=true")
		}
		if !strings.EqualFold(filepath.Clean(diag.FirstGitInPath), filepath.Clean(realGitBin)) {
			t.Fatalf("FirstGitInPath = %q, want %q", diag.FirstGitInPath, realGitBin)
		}
		if diag.VersionMatch {
			t.Fatalf("expected VersionMatch=false for app 2.0.0 vs installed 1.5.0")
		}
	})
}

func TestRun_GlobalHooksLifecyclePreviousPreservationAndDiagnose(t *testing.T) {
	hostHome, _ := os.UserHomeDir()
	realGit, err := shim.ResolveRealGit(os.LookupEnv, "", ShimDir(hostHome, os.LookupEnv), runtime.GOOS)
	if err != nil {
		t.Skipf("real git not found on PATH: %v", err)
	}

	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	globalCfg := filepath.Join(tmp, "isolated.gitconfig")
	if err := os.WriteFile(globalCfg, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	prevHooks := filepath.Join(tmp, "user-existing-hooks")
	if err := os.MkdirAll(prevHooks, 0o755); err != nil {
		t.Fatal(err)
	}

	gitByDir := filepath.Join(tmp, "bin")
	binName := "git-by"
	if runtime.GOOS == "windows" {
		binName = "git-by.exe"
	}
	targetBin := filepath.Join(gitByDir, binName)
	writeFakeExecutable(t, targetBin, "fake-git-by-v1.0.2")

	envMap := map[string]string{
		"HOME":                home,
		"USERPROFILE":         home,
		"XDG_CONFIG_HOME":     filepath.Join(home, ".config"),
		"GIT_CONFIG_GLOBAL":   globalCfg,
		"GIT_CONFIG_NOSYSTEM": "1",
		"PATH":                strings.Join([]string{gitByDir, filepath.Dir(realGit)}, string(os.PathListSeparator)),
	}
	lookup := makeLookup(envMap)
	gitEnv := buildSetupGitEnv(home, lookup)

	// Pre-configure an existing global core.hooksPath before running setup.
	if err := gitConfigGlobalSet(realGit, gitEnv, "core.hooksPath", filepath.ToSlash(prevHooks)); err != nil {
		t.Fatalf("seed core.hooksPath: %v", err)
	}

	// 1. Dry-run must neither create ~/.git-by/hooks nor alter isolated global gitconfig.
	drySum, err := Run(Options{
		HomeDir:    home,
		AppVersion: "1.0.2",
		TargetBin:  targetBin,
		RealGit:    realGit,
		LookupEnv:  lookup,
		NoPath:     true,
		DryRun:     true,
	})
	if err != nil {
		t.Fatalf("DryRun failed: %v", err)
	}
	hooksDir := HooksDir(home, lookup)
	if drySum.HooksDir != hooksDir {
		t.Fatalf("Summary.HooksDir = %q, want %q", drySum.HooksDir, hooksDir)
	}
	if _, statErr := os.Stat(hooksDir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("DryRun unexpectedly created hooksDir %s (err=%v)", hooksDir, statErr)
	}
	if cur, _, _ := gitConfigGlobalGet(realGit, gitEnv, "core.hooksPath"); cur != filepath.ToSlash(prevHooks) {
		t.Fatalf("DryRun modified core.hooksPath to %q", cur)
	}

	// 2. Real install deploys all 13 LF-only scripts, preserves previous core.hooksPath, and activates hooksDir.
	sum, err := Run(Options{
		HomeDir:    home,
		AppVersion: "1.0.2",
		TargetBin:  targetBin,
		RealGit:    realGit,
		LookupEnv:  lookup,
		NoPath:     true,
	})
	if err != nil {
		t.Fatalf("install failed: %v", err)
	}
	if sum.ActiveCount != 2 { // shim + global-hooks
		t.Fatalf("ActiveCount = %d, want 2; results=%+v", sum.ActiveCount, sum.Results)
	}

	for _, hookName := range ManagedClientHooks() {
		p := filepath.Join(hooksDir, hookName)
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("expected hook %s: %v", hookName, err)
		}
		text := string(raw)
		if strings.Contains(text, "\r\n") {
			t.Fatalf("hook %s must use LF-only line endings", hookName)
		}
		if !strings.HasPrefix(text, "#!/bin/sh\n"+ManagedHookMarker+"\n") {
			t.Fatalf("hook %s missing shebang/marker:\n%s", hookName, text)
		}
		if !strings.Contains(text, `hook `+hookName+` "$@"`) {
			t.Fatalf("hook %s missing delegation to git-by hook:\n%s", hookName, text)
		}
	}

	// Verify git config values.
	gotHooksPath, _, err := gitConfigGlobalGet(realGit, gitEnv, "core.hooksPath")
	if err != nil || gotHooksPath != filepath.ToSlash(hooksDir) {
		t.Fatalf("core.hooksPath = (%q, %v), want %q", gotHooksPath, err, filepath.ToSlash(hooksDir))
	}
	gotPrev, _, err := gitConfigGlobalGet(realGit, gitEnv, "by.previousHooksPath")
	if err != nil || gotPrev != filepath.ToSlash(prevHooks) {
		t.Fatalf("by.previousHooksPath = (%q, %v), want %q", gotPrev, err, filepath.ToSlash(prevHooks))
	}

	// Plant a user-authored non-managed file inside hooksDir to verify uninstall preserves it.
	userNote := filepath.Join(hooksDir, "custom-note.txt")
	if err := os.WriteFile(userNote, []byte("keep me\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 3. Diagnose reports healthy global hooks + previousHooksPath.
	shimDir := ShimDir(home, lookup)
	diagEnv := make(map[string]string, len(envMap))
	for k, v := range envMap {
		diagEnv[k] = v
	}
	diagEnv["PATH"] = strings.Join([]string{shimDir, gitByDir, filepath.Dir(realGit)}, string(os.PathListSeparator))
	diag := Diagnose(DiagnoseOptions{
		HomeDir:    home,
		AppVersion: "1.0.2",
		LookupEnv:  makeLookup(diagEnv),
		SelfExe:    targetBin,
	})
	if !diag.CommitMsgHookExists || !diag.GlobalHooksActive {
		t.Fatalf("expected healthy global hooks diagnosis, got %+v", diag)
	}
	if diag.PreviousHooksPath != filepath.ToSlash(prevHooks) {
		t.Fatalf("PreviousHooksPath = %q, want %q", diag.PreviousHooksPath, filepath.ToSlash(prevHooks))
	}

	// 4. Second setup run is idempotent (ActiveCount == 0).
	sum2, err := Run(Options{
		HomeDir:    home,
		AppVersion: "1.0.2",
		TargetBin:  targetBin,
		RealGit:    realGit,
		LookupEnv:  lookup,
		NoPath:     true,
	})
	if err != nil {
		t.Fatalf("second setup failed: %v", err)
	}
	if sum2.ActiveCount != 0 {
		t.Fatalf("expected idempotent ActiveCount=0, got %d; results=%+v", sum2.ActiveCount, sum2.Results)
	}

	// 5. Uninstall removes managed scripts, preserves non-managed file, restores previous core.hooksPath, unsets by.previousHooksPath.
	unSum, err := Run(Options{
		HomeDir:    home,
		AppVersion: "1.0.2",
		RealGit:    realGit,
		LookupEnv:  lookup,
		NoPath:     true,
		Uninstall:  true,
	})
	if err != nil {
		t.Fatalf("uninstall failed: %v", err)
	}
	if unSum.ActiveCount != 2 {
		t.Fatalf("uninstall ActiveCount = %d, want 2; results=%+v", unSum.ActiveCount, unSum.Results)
	}
	if _, statErr := os.Stat(filepath.Join(hooksDir, "commit-msg")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected managed commit-msg deleted on uninstall")
	}
	if _, statErr := os.Stat(userNote); statErr != nil {
		t.Fatalf("uninstall deleted non-managed user file %s: %v", userNote, statErr)
	}
	restoredPath, _, _ := gitConfigGlobalGet(realGit, gitEnv, "core.hooksPath")
	if restoredPath != filepath.ToSlash(prevHooks) {
		t.Fatalf("core.hooksPath after uninstall = %q, want restored %q", restoredPath, filepath.ToSlash(prevHooks))
	}
	if _, prevStillSet, _ := gitConfigGlobalGet(realGit, gitEnv, "by.previousHooksPath"); prevStillSet {
		t.Fatalf("expected by.previousHooksPath unset after restore")
	}
}

func TestGlobalHookScripts_ShellFastPathAndMissingBinaryFailOpen(t *testing.T) {
	bashPath := findPOSIXShellForTest()
	if bashPath == "" {
		t.Skip("POSIX shell not available")
	}

	tmp := t.TempDir()
	// Poison stub binary that writes a marker and exits 99 whenever invoked.
	invokedMarker := filepath.Join(tmp, "bin-invoked.txt")
	poisonBin := filepath.Join(tmp, "fake-git-by.sh")
	writeFakeExecutable(t, poisonBin, "#!/bin/sh\necho \"$@\" > '"+strings.ReplaceAll(filepath.ToSlash(invokedMarker), `\`, "/")+"'\nexit 99\n")

	preCommitScript := renderGlobalHookScript("pre-commit", poisonBin, runtime.GOOS, false)
	preCommitPath := filepath.Join(tmp, "hooks", "pre-commit")
	if err := os.MkdirAll(filepath.Dir(preCommitPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeGlobalHookScript(preCommitPath, preCommitScript); err != nil {
		t.Fatal(err)
	}

	// 1. Repo WITHOUT local .git/hooks/pre-commit exits 0 in pure shell without invoking GIT_BY_BIN!
	repoDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(filepath.Join(repoDir, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bashPath, strings.ReplaceAll(filepath.ToSlash(preCommitPath), `\`, "/"))
	cmd.Dir = repoDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fast-path pre-commit without local hook failed: %v\n%s", err, string(out))
	}
	if _, err := os.Stat(invokedMarker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fast-path unexpectedly spawned GIT_BY_BIN when no local hook existed")
	}

	// 2. Repo WITH local .git/hooks/pre-commit delegates to GIT_BY_BIN.
	writeFakeExecutable(t, filepath.Join(repoDir, ".git", "hooks", "pre-commit"), "#!/bin/sh\nexit 0\n")
	cmd2 := exec.Command(bashPath, strings.ReplaceAll(filepath.ToSlash(preCommitPath), `\`, "/"))
	cmd2.Dir = repoDir
	err2 := cmd2.Run()
	var exitErr *exec.ExitError
	if !errors.As(err2, &exitErr) || exitErr.ExitCode() != 99 {
		t.Fatalf("expected delegation to poisonBin (exit 99) when local hook exists, got err=%v", err2)
	}

	// 3. Linked worktree with commondir pointing to repoDir/.git also detects commondir/hooks/pre-commit!
	wtDir := filepath.Join(tmp, "wt")
	wtGitDir := filepath.Join(repoDir, ".git", "worktrees", "wt")
	if err := os.MkdirAll(wtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wtGitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtDir, ".git"), []byte("gitdir: "+filepath.ToSlash(wtGitDir)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtGitDir, "commondir"), []byte("../..\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmdWT := exec.Command(bashPath, strings.ReplaceAll(filepath.ToSlash(preCommitPath), `\`, "/"))
	cmdWT.Dir = wtDir
	errWT := cmdWT.Run()
	if !errors.As(errWT, &exitErr) || exitErr.ExitCode() != 99 {
		t.Fatalf("expected worktree commondir delegation (exit 99), got err=%v", errWT)
	}

	// 4. Missing GIT_BY_BIN fails open (exit 0) for commit-msg so deleting git-by never breaks Git.
	missingBin := filepath.Join(tmp, "deleted-git-by.exe")
	commitMsgScript := renderGlobalHookScript("commit-msg", missingBin, runtime.GOOS, false)
	commitMsgPath := filepath.Join(tmp, "hooks", "commit-msg")
	if err := writeGlobalHookScript(commitMsgPath, commitMsgScript); err != nil {
		t.Fatal(err)
	}
	cmdMissing := exec.Command(bashPath, strings.ReplaceAll(filepath.ToSlash(commitMsgPath), `\`, "/"), "COMMIT_EDITMSG")
	cmdMissing.Dir = repoDir
	if out, err := cmdMissing.CombinedOutput(); err != nil {
		t.Fatalf("commit-msg with missing GIT_BY_BIN must fail open (exit 0), got %v\n%s", err, string(out))
	}
}

func TestWindowsShim_NeverCallsSymlinkAndReplacesLegacySymlink(t *testing.T) {
	tmp := t.TempDir()
	baseDir := filepath.Join(tmp, ".git-by")
	shimDir := filepath.Join(baseDir, "shims")
	shimPath := filepath.Join(shimDir, "git.exe")
	verPath := filepath.Join(baseDir, VersionFileName)

	targetBin := filepath.Join(tmp, "bin", "git-by.exe")
	const payload = "standalone-windows-binary-v1.0.4"
	writeFakeExecutable(t, targetBin, payload)

	var tick int64 = 5000
	forbidSymlinkFS := shimFS{
		symlink: func(_, _ string) error {
			t.Fatalf("installWindowsShim must never attempt fs.symlink on Windows")
			return nil
		},
		rename:  os.Rename,
		remove:  os.Remove,
		nowNano: func() int64 { tick++; return tick },
	}

	// 1. Fresh install deploys a standalone binary copy without calling symlink.
	res, err := installWindowsShim(forbidSymlinkFS, shimDir, shimPath, verPath, targetBin, "1.0.4", false)
	if err != nil {
		t.Fatalf("installWindowsShim failed: %v", err)
	}
	if res.Action != ActionInstalled || !strings.Contains(res.Reason, "copy <-") {
		t.Fatalf("unexpected fresh install result: %+v", res)
	}
	info, err := os.Lstat(shimPath)
	if err != nil {
		t.Fatalf("Lstat shimPath: %v", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("shimPath must be a regular file, got symlink")
	}

	// 2. Re-run with matching content & version skips.
	resSkip, err := installWindowsShim(forbidSymlinkFS, shimDir, shimPath, verPath, targetBin, "1.0.4", false)
	if err != nil {
		t.Fatalf("idempotent installWindowsShim failed: %v", err)
	}
	if resSkip.Action != ActionSkipped {
		t.Fatalf("expected ActionSkipped, got %+v", resSkip)
	}

	// 3. Legacy NTFS/POSIX symlink shim (even with matching version stamp!) must be
	// detected by Diagnose (ShimIsSymlink=true) and replaced with a real binary copy.
	if err := os.Remove(shimPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(targetBin, shimPath); err != nil {
		t.Skipf("host does not permit os.Symlink in test environment: %v", err)
	}

	diagBefore := Diagnose(DiagnoseOptions{
		HomeDir:    tmp,
		AppVersion: "1.0.4",
		LookupEnv:  makeLookup(nil),
		SelfExe:    targetBin,
		GOOS:       "windows",
	})
	if !diagBefore.ShimExists || !diagBefore.ShimIsSymlink {
		t.Fatalf("expected ShimExists && ShimIsSymlink before upgrade, got %+v", diagBefore)
	}

	dryRes, err := installWindowsShim(forbidSymlinkFS, shimDir, shimPath, verPath, targetBin, "1.0.4", true)
	if err != nil {
		t.Fatalf("dry-run legacy symlink upgrade failed: %v", err)
	}
	if dryRes.Action != ActionUpdated || !strings.Contains(dryRes.Reason, "legacy symlink") {
		t.Fatalf("expected ActionUpdated for legacy symlink dry-run, got %+v", dryRes)
	}
	if linfo, err := os.Lstat(shimPath); err != nil || linfo.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("dry-run must leave legacy symlink untouched")
	}

	upRes, err := installWindowsShim(forbidSymlinkFS, shimDir, shimPath, verPath, targetBin, "1.0.4", false)
	if err != nil {
		t.Fatalf("legacy symlink upgrade failed: %v", err)
	}
	if upRes.Action != ActionUpdated || !strings.Contains(upRes.Reason, "replaced legacy symlink") {
		t.Fatalf("expected ActionUpdated replacing legacy symlink, got %+v", upRes)
	}

	afterInfo, err := os.Lstat(shimPath)
	if err != nil {
		t.Fatalf("Lstat upgraded shim: %v", err)
	}
	if afterInfo.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("upgraded shim is still a symlink")
	}
	gotBytes, err := os.ReadFile(shimPath)
	if err != nil || string(gotBytes) != payload {
		t.Fatalf("upgraded shim payload = %q (err=%v), want %q", string(gotBytes), err, payload)
	}
	origBytes, err := os.ReadFile(targetBin)
	if err != nil || string(origBytes) != payload {
		t.Fatalf("targetBin must remain intact after replacing symlink, got %q (err=%v)", string(origBytes), err)
	}

	diagAfter := Diagnose(DiagnoseOptions{
		HomeDir:    tmp,
		AppVersion: "1.0.4",
		LookupEnv:  makeLookup(nil),
		SelfExe:    targetBin,
		GOOS:       "windows",
	})
	if !diagAfter.ShimExists || diagAfter.ShimIsSymlink {
		t.Fatalf("expected ShimIsSymlink=false after upgrade, got %+v", diagAfter)
	}
}

func TestRun_WindowsUserPathLifecycleViaFileSeam(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	targetBin := filepath.Join(tmp, "bin", "git-by.exe")
	writeFakeExecutable(t, targetBin, "win-bin-v1.0.4")

	userPathFile := filepath.Join(tmp, "hkcu-user-path.txt")
	origUserPath := `%USERPROFILE%\AppData\Local\Microsoft\WindowsApps;C:\Program Files\Git\cmd`
	if err := os.WriteFile(userPathFile, []byte(origUserPath), 0o644); err != nil {
		t.Fatal(err)
	}

	env := map[string]string{
		UserPathFileEnv: userPathFile,
	}
	baseOpts := Options{
		HomeDir:    home,
		AppVersion: "1.0.4",
		TargetBin:  targetBin,
		LookupEnv:  makeLookup(env),
		NoHooks:    true,
		GOOS:       "windows",
	}
	shimDir := ShimDir(home, baseOpts.LookupEnv)

	// 1. Dry-run reports Windows User PATH update without modifying the backing file.
	dryOpts := baseOpts
	dryOpts.DryRun = true
	drySum, err := Run(dryOpts)
	if err != nil {
		t.Fatalf("DryRun failed: %v", err)
	}
	if drySum.ActiveCount != 6 { // shim + 4 profiles + Windows User PATH
		t.Fatalf("DryRun ActiveCount = %d, want 6; results=%+v", drySum.ActiveCount, drySum.Results)
	}
	if b, _ := os.ReadFile(userPathFile); string(b) != origUserPath {
		t.Fatalf("DryRun modified user PATH file: %q", string(b))
	}

	// 2. --no-path does not touch Windows User PATH.
	noPathHome := filepath.Join(tmp, "nopath-home")
	noPathOpts := baseOpts
	noPathOpts.HomeDir = noPathHome
	noPathOpts.NoPath = true
	if _, err := Run(noPathOpts); err != nil {
		t.Fatalf("NoPath install failed: %v", err)
	}
	if b, _ := os.ReadFile(userPathFile); string(b) != origUserPath {
		t.Fatalf("NoPath modified user PATH file: %q", string(b))
	}

	// 3. Install prepends shimDir to User PATH while preserving %USERPROFILE% unexpanded.
	sum, err := Run(baseOpts)
	if err != nil {
		t.Fatalf("install failed: %v", err)
	}
	if sum.ActiveCount != 6 {
		t.Fatalf("install ActiveCount = %d, want 6; results=%+v", sum.ActiveCount, sum.Results)
	}
	gotPathBytes, err := os.ReadFile(userPathFile)
	if err != nil {
		t.Fatal(err)
	}
	wantInstalledPath := shimDir + ";" + origUserPath
	if string(gotPathBytes) != wantInstalledPath {
		t.Fatalf("User PATH =\n  %q\nwant:\n  %q", string(gotPathBytes), wantInstalledPath)
	}

	// 4. Second run is completely idempotent.
	sum2, err := Run(baseOpts)
	if err != nil {
		t.Fatalf("second run failed: %v", err)
	}
	if sum2.ActiveCount != 0 {
		t.Fatalf("expected ActiveCount=0 on idempotent re-run, got %d; results=%+v", sum2.ActiveCount, sum2.Results)
	}

	// 5. Demoted / duplicate case-variant shimDir in User PATH is re-promoted to index 0.
	demoted := `C:\Program Files\Git\cmd;` + strings.ToLower(shimDir) + `\;` + `%USERPROFILE%\AppData\Local\Microsoft\WindowsApps;` + shimDir
	if err := os.WriteFile(userPathFile, []byte(demoted), 0o644); err != nil {
		t.Fatal(err)
	}
	sum3, err := Run(baseOpts)
	if err != nil {
		t.Fatalf("re-promote run failed: %v", err)
	}
	if sum3.ActiveCount != 1 {
		t.Fatalf("expected only Windows User PATH updated (ActiveCount=1), got %d; results=%+v", sum3.ActiveCount, sum3.Results)
	}
	repromotedBytes, _ := os.ReadFile(userPathFile)
	wantRepromoted := shimDir + `;C:\Program Files\Git\cmd;%USERPROFILE%\AppData\Local\Microsoft\WindowsApps`
	if string(repromotedBytes) != wantRepromoted {
		t.Fatalf("repromoted User PATH =\n  %q\nwant:\n  %q", string(repromotedBytes), wantRepromoted)
	}

	// 6. Uninstall removes shimDir cleanly and preserves remaining entries.
	unOpts := baseOpts
	unOpts.Uninstall = true
	unSum, err := Run(unOpts)
	if err != nil {
		t.Fatalf("uninstall failed: %v", err)
	}
	if unSum.ActiveCount != 6 {
		t.Fatalf("uninstall ActiveCount = %d, want 6; results=%+v", unSum.ActiveCount, unSum.Results)
	}
	afterUninstallBytes, _ := os.ReadFile(userPathFile)
	wantAfterUninstall := `C:\Program Files\Git\cmd;%USERPROFILE%\AppData\Local\Microsoft\WindowsApps`
	if string(afterUninstallBytes) != wantAfterUninstall {
		t.Fatalf("User PATH after uninstall =\n  %q\nwant:\n  %q", string(afterUninstallBytes), wantAfterUninstall)
	}

	// 7. Second uninstall skips cleanly.
	unSum2, err := Run(unOpts)
	if err != nil {
		t.Fatalf("second uninstall failed: %v", err)
	}
	if unSum2.ActiveCount != 0 {
		t.Fatalf("expected ActiveCount=0 on second uninstall, got %d; results=%+v", unSum2.ActiveCount, unSum2.Results)
	}
}
