package shim

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestIsGitInvocation(t *testing.T) {
	tests := []struct {
		name    string
		osArgs  []string
		exePath string
		goos    string
		want    bool
	}{
		{
			name:    "linux symlink invoked as git with resolved git-by exePath",
			osArgs:  []string{"/home/user/.git-by/shims/git", "status"},
			exePath: "/usr/local/bin/git-by",
			goos:    "linux",
			want:    true,
		},
		{
			name:    "darwin bare git argv0",
			osArgs:  []string{"git", "commit"},
			exePath: "/opt/homebrew/Cellar/git-by/1.0/bin/git-by",
			goos:    "darwin",
			want:    true,
		},
		{
			name:    "unix git-by invocation",
			osArgs:  []string{"/usr/local/bin/git-by", "status"},
			exePath: "/usr/local/bin/git-by",
			goos:    "linux",
			want:    false,
		},
		{
			name:    "unix empty args",
			osArgs:  nil,
			exePath: "/usr/bin/git",
			goos:    "linux",
			want:    false,
		},
		{
			name:    "windows authoritative git.exe ignores spoofed argv0",
			osArgs:  []string{"git-by.exe", "status"},
			exePath: `C:\Users\alice\.git-by\shims\GIT.EXE`,
			goos:    "windows",
			want:    true,
		},
		{
			name:    "windows authoritative git-by.exe ignores spoofed git argv0",
			osArgs:  []string{"git", "status"},
			exePath: `C:\Users\alice\go\bin\git-by.exe`,
			goos:    "windows",
			want:    false,
		},
		{
			name:    "windows empty exePath falls back to argv0 git",
			osArgs:  []string{`C:\Users\alice\.git-by\shims\git`},
			exePath: "",
			goos:    "windows",
			want:    true,
		},
		{
			name:    "windows empty exePath falls back to argv0 git.exe",
			osArgs:  []string{`git.EXE`},
			exePath: "",
			goos:    "windows",
			want:    true,
		},
		{
			name:    "windows empty exePath and git-by argv0",
			osArgs:  []string{`C:\bin\git-by.exe`},
			exePath: "",
			goos:    "windows",
			want:    false,
		},
		{
			name:    "windows empty exePath and empty args",
			osArgs:  nil,
			exePath: "",
			goos:    "windows",
			want:    false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := IsGitInvocation(tc.osArgs, tc.exePath, tc.goos)
			if got != tc.want {
				t.Fatalf("IsGitInvocation(%v, %q, %q) = %v, want %v", tc.osArgs, tc.exePath, tc.goos, got, tc.want)
			}
		})
	}
}

func makeMapLookup(env map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	}
}

func writeFakeBin(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestResolveRealGit_WindowsPathAndPathextPriority(t *testing.T) {
	tmp := t.TempDir()
	shimDir := filepath.Join(tmp, "shims")
	otherSelfDir := filepath.Join(tmp, "other-self")
	realDir := filepath.Join(tmp, "real-git")

	writeFakeBin(t, filepath.Join(shimDir, "git.exe"))
	selfBin := filepath.Join(otherSelfDir, "git.exe")
	writeFakeBin(t, selfBin)

	// realDir has .bat, .cmd, .com, and .exe; even with reversed PATHEXT,
	// .exe must win over .cmd/.bat.
	writeFakeBin(t, filepath.Join(realDir, "git.bat"))
	writeFakeBin(t, filepath.Join(realDir, "git.cmd"))
	writeFakeBin(t, filepath.Join(realDir, "git.com"))
	wantExe := filepath.Join(realDir, "git.exe")
	writeFakeBin(t, wantExe)

	// Test using lowercase "Path" and quoted directory + uppercase shimDir.
	env := map[string]string{
		"Path":    `;;"` + strings.ToUpper(shimDir) + `";` + otherSelfDir + `;` + realDir,
		"PATHEXT": ".BAT;.CMD;.COM;.EXE",
	}

	got, err := ResolveRealGit(makeMapLookup(env), selfBin, shimDir, "windows")
	if err != nil {
		t.Fatalf("ResolveRealGit error: %v", err)
	}
	if !strings.EqualFold(filepath.Clean(got), filepath.Clean(wantExe)) {
		t.Fatalf("got %q, want %q", got, wantExe)
	}

	// Remove git.exe: .com must beat .cmd/.bat.
	if err := os.Remove(wantExe); err != nil {
		t.Fatal(err)
	}
	got, err = ResolveRealGit(makeMapLookup(env), selfBin, shimDir, "windows")
	if err != nil {
		t.Fatalf("ResolveRealGit error after removing .exe: %v", err)
	}
	wantCom := filepath.Join(realDir, "git.com")
	if !strings.EqualFold(filepath.Clean(got), filepath.Clean(wantCom)) {
		t.Fatalf("got %q, want %q", got, wantCom)
	}

	// Remove git.com: falls back to .bat/.cmd.
	if err := os.Remove(wantCom); err != nil {
		t.Fatal(err)
	}
	got, err = ResolveRealGit(makeMapLookup(env), selfBin, shimDir, "windows")
	if err != nil {
		t.Fatalf("ResolveRealGit error after removing .com: %v", err)
	}
	if !strings.HasSuffix(strings.ToLower(got), "git.bat") && !strings.HasSuffix(strings.ToLower(got), "git.cmd") {
		t.Fatalf("expected .bat or .cmd fallback, got %q", got)
	}
}

func TestResolveRealGit_UnixSkipsShimSelfAndDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		// On Windows, ':' is part of drive letters like C:\..., so test Unix
		// resolution with relative paths under a chdir temp dir.
		tmp := t.TempDir()
		origWD, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(tmp); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chdir(origWD) }()

		writeFakeBin(t, filepath.Join("shims", "git"))
		writeFakeBin(t, filepath.Join("selfdir", "git"))
		if err := os.MkdirAll(filepath.Join("dir-with-subdir", "git"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFakeBin(t, filepath.Join("real", "git"))

		env := map[string]string{
			"PATH": ":shims:selfdir:dir-with-subdir:real",
		}
		got, err := ResolveRealGit(makeMapLookup(env), filepath.Join("selfdir", "git"), "shims", "linux")
		if err != nil {
			t.Fatalf("ResolveRealGit error: %v", err)
		}
		want := filepath.Join("real", "git")
		if filepath.Clean(got) != want {
			t.Fatalf("got %q, want %q", got, want)
		}
		return
	}

	tmp := t.TempDir()
	shimDir := filepath.Join(tmp, "shims")
	selfDir := filepath.Join(tmp, "selfdir")
	dirNamedGit := filepath.Join(tmp, "has-dir")
	nonExecDir := filepath.Join(tmp, "nonexec")
	realDir := filepath.Join(tmp, "real")

	writeFakeBin(t, filepath.Join(shimDir, "git"))
	selfBin := filepath.Join(selfDir, "git")
	writeFakeBin(t, selfBin)
	if err := os.MkdirAll(filepath.Join(dirNamedGit, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(nonExecDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nonExecDir, "git"), []byte("not exec"), 0o644); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(realDir, "git")
	writeFakeBin(t, want)

	env := map[string]string{
		"PATH": strings.Join([]string{"", shimDir, selfDir, dirNamedGit, nonExecDir, realDir}, ":"),
	}
	got, err := ResolveRealGit(makeMapLookup(env), selfBin, shimDir, runtime.GOOS)
	if err != nil {
		t.Fatalf("ResolveRealGit error: %v", err)
	}
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestResolveRealGit_NotFound(t *testing.T) {
	tmp := t.TempDir()
	shimDir := filepath.Join(tmp, "shims")
	writeFakeBin(t, filepath.Join(shimDir, "git.exe"))

	env := map[string]string{
		"PATH": shimDir,
	}
	_, err := ResolveRealGit(makeMapLookup(env), "", shimDir, "windows")
	if !errors.Is(err, ErrRealGitNotFound) {
		t.Fatalf("expected ErrRealGitNotFound, got %v", err)
	}
}

func TestParseGitArgs(t *testing.T) {
	t.Run("complex global prefix before commit", func(t *testing.T) {
		args := []string{
			"-c", "Core.HooksPath=/my/hooks",
			"-ccommit.gpgsign=true",
			"-c", "user.flagOnly",
			"-C", "repoA",
			"-CrepoB",
			"--git-dir=/tmp/g.git",
			"--work-tree", "/tmp/wt",
			"--config-env=foo.bar=ENV_VAR",
			"--config-env", "baz.qux=ENV2",
			"--exec-path=/usr/libexec/git-core",
			"--namespace=ns1",
			"--super-prefix", "sub/",
			"--list-cmds=main",
			"--bare", "--no-pager", "-p", "--paginate",
			"--no-replace-objects", "--literal-pathspecs",
			"--glob-pathspecs", "--noglob-pathspecs",
			"--icase-pathspecs", "--no-optional-locks",
			"commit", "-m", "hello", "--no-by",
		}
		inv := ParseGitArgs(args)
		if inv.TopLevelPassthrough {
			t.Fatalf("unexpected TopLevelPassthrough=true")
		}
		if inv.Subcommand != "commit" {
			t.Fatalf("Subcommand = %q, want commit", inv.Subcommand)
		}
		if inv.IsBuiltinNonCommit {
			t.Fatalf("commit must not be marked IsBuiltinNonCommit")
		}
		wantSubArgs := []string{"-m", "hello", "--no-by"}
		if !reflect.DeepEqual(inv.SubArgs, wantSubArgs) {
			t.Fatalf("SubArgs = %v, want %v", inv.SubArgs, wantSubArgs)
		}
		wantCD := []string{"repoA", "repoB"}
		if !reflect.DeepEqual(inv.CDDirs, wantCD) {
			t.Fatalf("CDDirs = %v, want %v", inv.CDDirs, wantCD)
		}
		if inv.GitDir != "/tmp/g.git" {
			t.Fatalf("GitDir = %q, want /tmp/g.git", inv.GitDir)
		}
		if inv.WorkTree != "/tmp/wt" {
			t.Fatalf("WorkTree = %q, want /tmp/wt", inv.WorkTree)
		}
		if inv.ConfigOverrides["core.hookspath"] != "/my/hooks" {
			t.Fatalf("ConfigOverrides[core.hookspath] = %q", inv.ConfigOverrides["core.hookspath"])
		}
		if inv.ConfigOverrides["commit.gpgsign"] != "true" {
			t.Fatalf("ConfigOverrides[commit.gpgsign] = %q", inv.ConfigOverrides["commit.gpgsign"])
		}
		if inv.ConfigOverrides["user.flagonly"] != "true" {
			t.Fatalf("ConfigOverrides[user.flagonly] = %q", inv.ConfigOverrides["user.flagonly"])
		}
		wantPrefix := args[:len(args)-4]
		if !reflect.DeepEqual(inv.PrefixArgs, wantPrefix) {
			t.Fatalf("PrefixArgs mismatch:\ngot:  %v\nwant: %v", inv.PrefixArgs, wantPrefix)
		}
	})

	t.Run("short-circuit top-level flags", func(t *testing.T) {
		cases := [][]string{
			nil,
			{"--version"},
			{"-v"},
			{"--help"},
			{"-h"},
			{"--exec-path"},
			{"--html-path"},
			{"--man-path"},
			{"--info-path"},
			{"--no-pager", "--version", "commit"},
			{"--no-pager"},
			{"--unknown-future-flag", "commit"},
		}
		for _, args := range cases {
			inv := ParseGitArgs(args)
			if !inv.TopLevelPassthrough {
				t.Fatalf("ParseGitArgs(%v).TopLevelPassthrough = false, want true", args)
			}
		}
	})

	t.Run("builtin non-commit whitelist", func(t *testing.T) {
		builtins := []string{
			"status", "diff", "log", "rev-parse", "symbolic-ref", "for-each-ref",
			"show-ref", "ls-files", "ls-tree", "ls-remote", "cat-file", "update-index",
			"check-ignore", "check-attr", "add", "reset", "rm", "mv", "restore",
			"switch", "checkout", "branch", "tag", "stash", "fetch", "pull", "push",
			"remote", "submodule", "worktree", "clone", "init", "config", "blame",
			"grep", "show", "shortlog", "describe", "clean", "gc", "fsck", "reflog",
			"rebase", "merge", "cherry-pick", "revert", "bisect", "am", "apply",
			"format-patch", "notes", "archive", "bundle", "daemon", "credential",
			"difftool", "mergetool", "maintenance", "sparse-checkout",
			"interpret-trailers", "var", "version", "help",
		}
		for _, cmd := range builtins {
			inv := ParseGitArgs([]string{cmd, "--foo"})
			if !inv.IsBuiltinNonCommit || inv.Subcommand != cmd {
				t.Fatalf("command %q: got Subcommand=%q IsBuiltinNonCommit=%v", cmd, inv.Subcommand, inv.IsBuiltinNonCommit)
			}
		}
		for _, nonBuiltin := range []string{"commit", "by", "ci", "cm"} {
			inv := ParseGitArgs([]string{nonBuiltin})
			if inv.IsBuiltinNonCommit {
				t.Fatalf("command %q must not be IsBuiltinNonCommit", nonBuiltin)
			}
		}
	})
}

func TestInspectCommitSubArgs(t *testing.T) {
	tests := []struct {
		name             string
		subArgs          []string
		wantClean        []string
		wantStrippedNoBy bool
		wantReadOnly     bool
		wantReuseMessage bool
	}{
		{
			name:             "strip standalone --no-by",
			subArgs:          []string{"-m", "feat: demo", "--no-by"},
			wantClean:        []string{"-m", "feat: demo"},
			wantStrippedNoBy: true,
		},
		{
			name:             "preserve --no-by as value of -m",
			subArgs:          []string{"-m", "--no-by"},
			wantClean:        []string{"-m", "--no-by"},
			wantStrippedNoBy: false,
		},
		{
			name:             "preserve --no-by as value of -am cluster",
			subArgs:          []string{"-am", "--no-by"},
			wantClean:        []string{"-am", "--no-by"},
			wantStrippedNoBy: false,
		},
		{
			name:             "preserve inline -m--no-by",
			subArgs:          []string{"-m--no-by"},
			wantClean:        []string{"-m--no-by"},
			wantStrippedNoBy: false,
		},
		{
			name:             "preserve --no-by as value of --message and --trailer",
			subArgs:          []string{"--message", "--no-by", "--trailer", "--no-by", "--file", "--no-by"},
			wantClean:        []string{"--message", "--no-by", "--trailer", "--no-by", "--file", "--no-by"},
			wantStrippedNoBy: false,
		},
		{
			name:             "preserve --no-by after end-of-options --",
			subArgs:          []string{"-m", "msg", "--", "--no-by", "--dry-run", "-C"},
			wantClean:        []string{"-m", "msg", "--", "--no-by", "--dry-run", "-C"},
			wantStrippedNoBy: false,
			wantReadOnly:     false,
			wantReuseMessage: false,
		},
		{
			name:         "read-only preview flags",
			subArgs:      []string{"--dry-run", "--short"},
			wantClean:    []string{"--dry-run", "--short"},
			wantReadOnly: true,
		},
		{
			name:         "porcelain and long and help flags",
			subArgs:      []string{"--porcelain"},
			wantClean:    []string{"--porcelain"},
			wantReadOnly: true,
		},
		{
			name:         "short -h inside cluster",
			subArgs:      []string{"-ah"},
			wantClean:    []string{"-ah"},
			wantReadOnly: true,
		},
		{
			name:         "signoff -s is not --short",
			subArgs:      []string{"-s", "-m", "signed"},
			wantClean:    []string{"-s", "-m", "signed"},
			wantReadOnly: false,
		},
		{
			name:             "optional-value -S and -u do not swallow --no-by",
			subArgs:          []string{"-S", "--no-by", "-u", "-m", "ok"},
			wantClean:        []string{"-S", "-u", "-m", "ok"},
			wantStrippedNoBy: true,
		},
		{
			name:         "optional-value -Skeyh does not treat trailing h as -h",
			subArgs:      []string{"-Skeyh", "-m", "ok"},
			wantClean:    []string{"-Skeyh", "-m", "ok"},
			wantReadOnly: false,
		},
		{
			name:             "reuse message -C HEAD",
			subArgs:          []string{"-C", "HEAD"},
			wantClean:        []string{"-C", "HEAD"},
			wantReuseMessage: true,
		},
		{
			name:             "reedit message -cm cluster",
			subArgs:          []string{"-cm", "--no-by"},
			wantClean:        []string{"-cm"},
			wantStrippedNoBy: true,
			wantReuseMessage: true,
		},
		{
			name:             "reuse message -aC with --no-by as ref name is preserved",
			subArgs:          []string{"-aC", "--no-by"},
			wantClean:        []string{"-aC", "--no-by"},
			wantStrippedNoBy: false,
			wantReuseMessage: true,
		},
		{
			name:             "long reuse/reedit equals form",
			subArgs:          []string{"--reuse-message=HEAD~1", "--no-by"},
			wantClean:        []string{"--reuse-message=HEAD~1"},
			wantStrippedNoBy: true,
			wantReuseMessage: true,
		},
		{
			name:             "long reedit space form",
			subArgs:          []string{"--reedit-message", "HEAD"},
			wantClean:        []string{"--reedit-message", "HEAD"},
			wantReuseMessage: true,
		},
		{
			name:         "long preview flag --long",
			subArgs:      []string{"--long"},
			wantClean:    []string{"--long"},
			wantReadOnly: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := InspectCommitSubArgs(tc.subArgs)
			if !reflect.DeepEqual(got.CleanArgs, tc.wantClean) {
				t.Fatalf("CleanArgs = %v, want %v", got.CleanArgs, tc.wantClean)
			}
			if got.StrippedNoBy != tc.wantStrippedNoBy {
				t.Fatalf("StrippedNoBy = %v, want %v", got.StrippedNoBy, tc.wantStrippedNoBy)
			}
			if got.IsReadOnlyPreview != tc.wantReadOnly {
				t.Fatalf("IsReadOnlyPreview = %v, want %v", got.IsReadOnlyPreview, tc.wantReadOnly)
			}
			if got.HasReuseMessage != tc.wantReuseMessage {
				t.Fatalf("HasReuseMessage = %v, want %v", got.HasReuseMessage, tc.wantReuseMessage)
			}
		})
	}
}

func TestPrepareChildEnvAndShimDepth(t *testing.T) {
	env0 := []string{"FOO=bar"}
	child1, err := prepareChildEnv(env0, false)
	if err != nil {
		t.Fatalf("depth 0 failed: %v", err)
	}
	if !containsEnv(child1, EnvShimDepth+"=1") {
		t.Fatalf("expected depth=1 in %v", child1)
	}

	child2, err := prepareChildEnv(child1, false)
	if err != nil {
		t.Fatalf("depth 1 failed: %v", err)
	}
	if !containsEnv(child2, EnvShimDepth+"=2") {
		t.Fatalf("expected depth=2 in %v", child2)
	}

	if _, err := prepareChildEnv(child2, false); !errors.Is(err, ErrMaxShimDepth) {
		t.Fatalf("expected ErrMaxShimDepth at depth=2, got %v", err)
	}

	// Case-insensitive match on Windows.
	winEnv := []string{strings.ToLower(EnvShimDepth) + "=2", "PATH=C:\\Windows"}
	if _, err := prepareChildEnv(winEnv, true); !errors.Is(err, ErrMaxShimDepth) {
		t.Fatalf("expected ErrMaxShimDepth on Windows lowercase env, got %v", err)
	}

	if got := ShimDepth(makeMapLookup(map[string]string{EnvShimDepth: "3"})); got != 3 {
		t.Fatalf("ShimDepth = %d, want 3", got)
	}
	if got := ShimDepth(makeMapLookup(map[string]string{EnvShimDepth: "bogus"})); got != 0 {
		t.Fatalf("ShimDepth bogus = %d, want 0", got)
	}
}

func TestExecRealGit(t *testing.T) {
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("real git not available in PATH")
	}

	var stdout, stderr bytes.Buffer
	code, err := ExecRealGit(realGit, []string{"--version"}, os.Environ(), nil, &stdout, &stderr, false)
	if err != nil {
		t.Fatalf("ExecRealGit --version error: %v", err)
	}
	if code != 0 {
		t.Fatalf("ExecRealGit --version exit code = %d, want 0", code)
	}
	if !strings.Contains(stdout.String(), "git version") {
		t.Fatalf("unexpected stdout: %q", stdout.String())
	}

	// Non-zero exit code should be returned cleanly with err == nil.
	stdout.Reset()
	stderr.Reset()
	code, err = ExecRealGit(realGit, []string{"--definitely-not-a-real-git-flag-xyz"}, os.Environ(), nil, &stdout, &stderr, false)
	if err != nil {
		t.Fatalf("expected nil error on non-zero child exit, got %v", err)
	}
	if code == 0 {
		t.Fatalf("expected non-zero exit code for invalid flag")
	}

	// Recursion guard must refuse depth >= 2 before spawning.
	deepEnv := append(os.Environ(), EnvShimDepth+"=2")
	code, err = ExecRealGit(realGit, []string{"--version"}, deepEnv, nil, &stdout, &stderr, false)
	if !errors.Is(err, ErrMaxShimDepth) {
		t.Fatalf("expected ErrMaxShimDepth, got code=%d err=%v", code, err)
	}
	if code == 0 {
		t.Fatalf("expected non-zero exit code on ErrMaxShimDepth")
	}
}

func containsEnv(env []string, want string) bool {
	for _, kv := range env {
		if kv == want {
			return true
		}
	}
	return false
}
