//go:build e2e

package e2e

import (
	"go/scanner"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"unicode"
)

var (
	semverVersionLineRe = regexp.MustCompile(`^git-by version \d+\.\d+\.\d+(?:[-+][0-9A-Za-z.-]+)?$`)
)

func readRepoFile(t *testing.T, relPath string) string {
	t.Helper()
	full := filepath.Join(RepoRoot(), filepath.FromSlash(relPath))
	b, err := os.ReadFile(full)
	if err != nil {
		t.Fatalf("read repo file %s: %v", relPath, err)
	}
	return NormalizeNewlines(string(b))
}

func assertNoYAMLTabs(t *testing.T, relPath, content string) {
	t.Helper()
	for i, line := range strings.Split(content, "\n") {
		if strings.Contains(line, "\t") {
			t.Errorf("%s line %d contains raw tab character (invalid YAML indentation): %q", relPath, i+1, line)
		}
	}
}

func extractTopLevelYAMLSection(content string, keys ...string) string {
	lines := strings.Split(NormalizeNewlines(content), "\n")
	startIdx := -1
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			continue
		}
		for _, k := range keys {
			if strings.HasPrefix(line, k+":") {
				rest := strings.TrimSpace(strings.TrimPrefix(line, k+":"))
				if rest == "" || strings.HasPrefix(rest, "#") {
					startIdx = i
					break
				}
			}
		}
		if startIdx >= 0 {
			break
		}
	}
	if startIdx < 0 {
		return ""
	}
	endIdx := len(lines)
	for i := startIdx + 1; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			endIdx = i
			break
		}
	}
	return strings.Join(lines[startIdx:endIdx], "\n")
}

// --- F2: Cross-Platform CI Workflow (.github/workflows/ci.yml) ---

func TestF2_CIWorkflow(t *testing.T) {
	const relPath = ".github/workflows/ci.yml"
	content := readRepoFile(t, relPath)

	t.Run("T1-F2-01_ExistsAndValidStructure", func(t *testing.T) {
		if strings.TrimSpace(content) == "" {
			t.Fatalf("%s is empty", relPath)
		}
		assertNoYAMLTabs(t, relPath, content)
		for _, key := range []string{"name:", "on:", "jobs:"} {
			if !regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key)).MatchString(content) {
				t.Errorf("%s missing top-level YAML key %q", relPath, key)
			}
		}
	})

	t.Run("T1-F2-02_CrossPlatformMatrix", func(t *testing.T) {
		if !strings.Contains(content, "matrix:") {
			t.Errorf("%s missing strategy.matrix definition", relPath)
		}
		for _, runner := range []string{"ubuntu-latest", "macos-latest", "windows-latest"} {
			if !strings.Contains(content, runner) {
				t.Errorf("%s matrix missing runner %q", relPath, runner)
			}
		}
	})

	t.Run("T1-F2-03_RunsGoVet", func(t *testing.T) {
		if !regexp.MustCompile(`go\s+vet\s+\.\.\./\.\.\.|go\s+vet\s+\./\.\.\.`).MatchString(content) &&
			!strings.Contains(content, "go vet ./...") {
			t.Errorf("%s missing 'go vet ./...' step", relPath)
		}
	})

	t.Run("T1-F2-04_RunsGoTestRace", func(t *testing.T) {
		if !regexp.MustCompile(`go\s+test\b[^\n]*-race[^\n]*\./\.\.\.`).MatchString(content) {
			t.Errorf("%s missing 'go test -race ./...' step (required for pty_linux_test.go & Windows hook tests)", relPath)
		}
	})

	t.Run("T1-F2-05_TriggersAndGoVersion", func(t *testing.T) {
		if !regexp.MustCompile(`(?m)^\s*push:`).MatchString(content) {
			t.Errorf("%s missing 'push:' trigger", relPath)
		}
		if !regexp.MustCompile(`(?m)^\s*pull_request:`).MatchString(content) {
			t.Errorf("%s missing 'pull_request:' trigger", relPath)
		}
		if !strings.Contains(content, "actions/setup-go") {
			t.Errorf("%s missing actions/setup-go step", relPath)
		}
		hasGoModFile := regexp.MustCompile(`go-version-file:\s*['"]?go\.mod['"]?`).MatchString(content)
		hasGoVersion := regexp.MustCompile(`go-version:\s*['"]?1\.(2[3-9]|[3-9]\d)`).MatchString(content)
		if !hasGoModFile && !hasGoVersion {
			t.Errorf("%s must configure Go >= 1.23 or go-version-file: go.mod", relPath)
		}
	})
}

// --- F3: Tag-Triggered Release Workflow (.github/workflows/release.yml) ---

func TestF3_ReleaseWorkflow(t *testing.T) {
	const relPath = ".github/workflows/release.yml"
	content := readRepoFile(t, relPath)

	t.Run("T1-F3-01_ExistsAndTagTrigger", func(t *testing.T) {
		if strings.TrimSpace(content) == "" {
			t.Fatalf("%s is empty", relPath)
		}
		assertNoYAMLTabs(t, relPath, content)
		if !regexp.MustCompile(`(?m)^\s*push:`).MatchString(content) {
			t.Errorf("%s missing push trigger", relPath)
		}
		if !regexp.MustCompile(`(?s)tags:[^\n]*\n[^\n]*v\*|tags:\s*\[[^\]]*v\*`).MatchString(content) {
			t.Errorf("%s must trigger on push.tags matching 'v*'", relPath)
		}
	})

	t.Run("T1-F3-02_FullFetchDepth", func(t *testing.T) {
		if !regexp.MustCompile(`fetch-depth:\s*0`).MatchString(content) {
			t.Errorf("%s checkout step must set fetch-depth: 0", relPath)
		}
	})

	t.Run("T1-F3-03_WritePermissions", func(t *testing.T) {
		if !strings.Contains(content, "permissions:") ||
			!regexp.MustCompile(`contents:\s*write`).MatchString(content) {
			t.Errorf("%s must grant 'permissions: contents: write'", relPath)
		}
	})

	t.Run("T1-F3-04_GoReleaserActionV2", func(t *testing.T) {
		if !strings.Contains(content, "goreleaser/goreleaser-action") {
			t.Errorf("%s missing goreleaser/goreleaser-action step", relPath)
		}
		if !regexp.MustCompile(`version:\s*['"]?~?>?\s*v2`).MatchString(content) {
			t.Errorf("%s goreleaser-action must target GoReleaser v2", relPath)
		}
		if !regexp.MustCompile(`args:\s*release\s+--clean`).MatchString(content) {
			t.Errorf("%s goreleaser-action must run 'release --clean'", relPath)
		}
	})

	t.Run("T1-F3-05_TokenSecrets", func(t *testing.T) {
		if !strings.Contains(content, "GITHUB_TOKEN") || !strings.Contains(content, "secrets.GITHUB_TOKEN") {
			t.Errorf("%s must wire GITHUB_TOKEN from secrets.GITHUB_TOKEN", relPath)
		}
		if !strings.Contains(content, "TAP_GITHUB_TOKEN") || !strings.Contains(content, "secrets.TAP_GITHUB_TOKEN") {
			t.Errorf("%s must wire TAP_GITHUB_TOKEN from secrets.TAP_GITHUB_TOKEN for Homebrew/Scoop taps", relPath)
		}
	})
}

// --- F4: GoReleaser Homebrew & Scoop (.goreleaser.yaml) & version ---

func TestF4_GoReleaserAndVersion(t *testing.T) {
	const relPath = ".goreleaser.yaml"
	content := readRepoFile(t, relPath)
	readmeEn := readRepoFile(t, "README.md")
	readmeZh := readRepoFile(t, "README.zh-CN.md")

	t.Run("T1-F4-01_HomebrewTapAligned", func(t *testing.T) {
		brewSection := extractTopLevelYAMLSection(content, "brews", "homebrew_casks")
		if brewSection == "" {
			t.Fatalf("%s missing top-level brews: or homebrew_casks: configuration", relPath)
		}
		if !regexp.MustCompile(`(?m)^\s*(?:-\s*)?name:\s*['"]?git-by['"]?\s*$`).MatchString(brewSection) {
			t.Errorf("%s Homebrew section must specify 'name: git-by':\n%s", relPath, brewSection)
		}
		if !strings.Contains(brewSection, "XYZ1024-alt") || !strings.Contains(brewSection, "homebrew-tap") {
			t.Errorf("%s Homebrew section must target XYZ1024-alt/homebrew-tap", relPath)
		}
		if !strings.Contains(readmeEn, "brew install XYZ1024-alt/tap/git-by") ||
			!strings.Contains(readmeZh, "brew install XYZ1024-alt/tap/git-by") {
			t.Errorf("README.md and README.zh-CN.md must both document 'brew install XYZ1024-alt/tap/git-by'")
		}
		if !strings.Contains(brewSection, "TAP_GITHUB_TOKEN") {
			t.Errorf("%s Homebrew section must reference TAP_GITHUB_TOKEN for cross-repo tap publishing", relPath)
		}
	})

	t.Run("T1-F4-02_ScoopBucketAligned", func(t *testing.T) {
		scoopSection := extractTopLevelYAMLSection(content, "scoops")
		if scoopSection == "" {
			t.Fatalf("%s missing top-level scoops: configuration", relPath)
		}
		if !regexp.MustCompile(`(?m)^\s*(?:-\s*)?name:\s*['"]?git-by['"]?\s*$`).MatchString(scoopSection) {
			t.Errorf("%s Scoop section must specify 'name: git-by':\n%s", relPath, scoopSection)
		}
		if !strings.Contains(scoopSection, "XYZ1024-alt") || !strings.Contains(scoopSection, "scoop-bucket") {
			t.Errorf("%s Scoop section must target XYZ1024-alt/scoop-bucket", relPath)
		}
		const expectedScoop = "scoop bucket add git-by https://github.com/XYZ1024-alt/scoop-bucket"
		if !strings.Contains(readmeEn, expectedScoop) || !strings.Contains(readmeZh, expectedScoop) {
			t.Errorf("README.md and README.zh-CN.md must both document %q", expectedScoop)
		}
	})

	t.Run("T1-F4-03_BuildMatrix", func(t *testing.T) {
		if !regexp.MustCompile(`(?m)^version:\s*2\s*$`).MatchString(content) {
			t.Errorf("%s must declare GoReleaser version: 2", relPath)
		}
		if !strings.Contains(content, "main: ./cmd/git-by") {
			t.Errorf("%s missing main: ./cmd/git-by", relPath)
		}
		if !strings.Contains(content, "CGO_ENABLED=0") {
			t.Errorf("%s missing CGO_ENABLED=0", relPath)
		}
		for _, osName := range []string{"linux", "darwin", "windows"} {
			if !regexp.MustCompile(`(?m)^\s*-\s*` + osName + `\s*$`).MatchString(content) {
				t.Errorf("%s builds missing goos %q", relPath, osName)
			}
		}
		for _, arch := range []string{"amd64", "arm64"} {
			if !regexp.MustCompile(`(?m)^\s*-\s*` + arch + `\s*$`).MatchString(content) {
				t.Errorf("%s builds missing goarch %q", relPath, arch)
			}
		}
	})

	t.Run("T1-F4-04_ArchivesAndChecksums", func(t *testing.T) {
		if !strings.Contains(content, "tar.gz") || !strings.Contains(content, "zip") {
			t.Errorf("%s archives must configure tar.gz and zip for windows", relPath)
		}
		if !strings.Contains(content, "checksums.txt") || !strings.Contains(content, "sha256") {
			t.Errorf("%s checksum must configure checksums.txt with sha256", relPath)
		}
	})

	t.Run("T1-F4-05_VersionCommand", func(t *testing.T) {
		env := NewTestEnv(t)
		for _, args := range [][]string{{"version"}, {"--version"}, {"-v"}} {
			res := env.RunGitBy(env.WorkRoot, nil, "", args...)
			res.RequireSuccess(t, "git by "+strings.Join(args, " "))
			line := strings.TrimSpace(NormalizeNewlines(res.Stdout))
			if !semverVersionLineRe.MatchString(line) {
				t.Errorf("git by %v output %q does not match clean semver format %s", args, line, semverVersionLineRe.String())
			}
		}
	})
}

// --- T2-P0-06: Config Boundary & YAML Hygiene ---

func TestP0_YAMLHygieneAndReadmeAlignment(t *testing.T) {
	files := []string{
		".goreleaser.yaml",
		".github/workflows/ci.yml",
		".github/workflows/release.yml",
	}
	tplOpen := regexp.MustCompile(`\{\{`)
	tplClose := regexp.MustCompile(`\}\}`)
	exprOpen := regexp.MustCompile(`\$\{\{`)

	for _, rel := range files {
		content := readRepoFile(t, rel)
		assertNoYAMLTabs(t, rel, content)
		if strings.TrimSpace(content) == "" {
			t.Errorf("%s must not be empty", rel)
		}
		if strings.HasPrefix(rel, ".github/workflows/") {
			opens := len(exprOpen.FindAllStringIndex(content, -1))
			closes := len(tplClose.FindAllStringIndex(content, -1))
			if opens != closes {
				t.Errorf("%s has unbalanced GitHub Actions expressions: %d '${{' vs %d '}}'", rel, opens, closes)
			}
		} else {
			opens := len(tplOpen.FindAllStringIndex(content, -1))
			closes := len(tplClose.FindAllStringIndex(content, -1))
			if opens != closes {
				t.Errorf("%s has unbalanced GoReleaser template braces: %d '{{' vs %d '}}'", rel, opens, closes)
			}
		}
	}

	goreleaser := readRepoFile(t, ".goreleaser.yaml")
	releaseYML := readRepoFile(t, ".github/workflows/release.yml")

	// Cross-check TAP_GITHUB_TOKEN consistency between goreleaser and release workflow.
	if strings.Contains(goreleaser, "TAP_GITHUB_TOKEN") && !strings.Contains(releaseYML, "TAP_GITHUB_TOKEN") {
		t.Errorf(".goreleaser.yaml uses TAP_GITHUB_TOKEN, but .github/workflows/release.yml does not pass it")
	}
	if strings.Contains(goreleaser, "GITHUB_TOKEN") && !strings.Contains(releaseYML, "TAP_GITHUB_TOKEN") {
		t.Errorf(".github/workflows/release.yml must pass TAP_GITHUB_TOKEN")
	}

	// Ensure no stale placeholder owner/repo references exist in configs.
	for _, rel := range files {
		c := readRepoFile(t, rel)
		for _, bad := range []string{"YOUR_ORG", "YOUR_USERNAME", "<owner>", "TODO", "FIXME"} {
			if strings.Contains(c, bad) {
				t.Errorf("%s contains unresolved placeholder %q", rel, bad)
			}
		}
	}
}

// --- F5: PATH Shim Setup Lifecycle & Removed Legacy Commands ---

func TestF5_RemovedLegacyCommandsRejected(t *testing.T) {
	env := NewTestEnv(t)

	for _, removed := range []string{"prompt", "init-skill", "harness-hook"} {
		res := env.RunGitBy(env.WorkRoot, nil, "", removed)
		res.RequireFailure(t, "git by "+removed)
		if !strings.Contains(strings.ToLower(res.Stderr), "unknown command") {
			t.Errorf("removed command %q expected unknown command error, got:\n%s", removed, res.Combined())
		}
	}
}

func TestF5_SetupShimIdempotentAndLosslessUninstall(t *testing.T) {
	env := NewTestEnv(t)

	// Pre-seed a user shell profile with existing content to verify lossless append & removal.
	profileRel := ".bashrc"
	userContent := "# Existing user bash config\nexport FOO=bar\n"
	env.WriteHomeFile(t, profileRel, userContent)

	// 1) First `git by setup` installs shim + version stamp + profile PATH block.
	first := env.RunGitBy(env.WorkRoot, nil, "", "setup", "--no-color")
	first.RequireSuccess(t, "first git by setup")

	shimName := "git"
	if runtime.GOOS == "windows" {
		shimName = "git.exe"
	}
	if !env.HomeFileExists(".git-by/shims/" + shimName) {
		t.Fatalf("expected shim binary installed at ~/.git-by/shims/%s", shimName)
	}
	if !env.HomeFileExists(".git-by/shim-version") {
		t.Fatalf("expected version stamp at ~/.git-by/shim-version")
	}

	afterFirst := env.ReadHomeFile(t, profileRel)
	if !strings.Contains(afterFirst, "# >>> git-by initialize >>>") || !strings.Contains(afterFirst, "# <<< git-by initialize <<<") {
		t.Fatalf("expected managed PATH block in %s:\n%s", profileRel, afterFirst)
	}
	if !strings.Contains(afterFirst, "export FOO=bar") {
		t.Fatalf("setup lost pre-existing user content in %s:\n%s", profileRel, afterFirst)
	}

	// 2) Second run must be idempotent with no duplicate managed blocks.
	second := env.RunGitBy(env.WorkRoot, nil, "", "setup", "--no-color")
	second.RequireSuccess(t, "second git by setup")
	afterSecond := env.ReadHomeFile(t, profileRel)
	if afterSecond != afterFirst {
		t.Errorf("second setup mutated %s (not idempotent):\nbefore:\n%s\nafter:\n%s", profileRel, afterFirst, afterSecond)
	}
	if strings.Count(afterSecond, "# >>> git-by initialize >>>") != 1 {
		t.Errorf("expected exactly 1 managed block in %s:\n%s", profileRel, afterSecond)
	}

	// 3) `--uninstall` removes shim and managed block while preserving user content.
	uninstall := env.RunGitBy(env.WorkRoot, nil, "", "setup", "--uninstall", "--no-color")
	uninstall.RequireSuccess(t, "git by setup --uninstall")
	if env.HomeFileExists(".git-by/shims/" + shimName) {
		t.Errorf("expected shim binary removed after --uninstall")
	}
	afterUninstall := env.ReadHomeFile(t, profileRel)
	if strings.Contains(afterUninstall, "# >>> git-by initialize >>>") {
		t.Errorf("%s still contains managed block after --uninstall:\n%s", profileRel, afterUninstall)
	}
	if !strings.Contains(afterUninstall, "export FOO=bar") {
		t.Errorf("%s lost user content after --uninstall:\n%s", profileRel, afterUninstall)
	}
}

func TestF5_SetupDryRunNoPathAndValidation(t *testing.T) {
	env := NewTestEnv(t)

	// 1) --dry-run creates zero files in HOME.
	dry := env.RunGitBy(env.WorkRoot, nil, "", "setup", "--dry-run", "--no-color")
	dry.RequireSuccess(t, "git by setup --dry-run")
	if _, err := os.Stat(filepath.Join(env.Home, ".git-by")); !os.IsNotExist(err) {
		t.Errorf("setup --dry-run unexpectedly created ~/.git-by (err=%v)", err)
	}

	// 2) --no-path installs shim without editing shell profiles.
	noPath := env.RunGitBy(env.WorkRoot, nil, "", "setup", "--no-path", "--no-color")
	noPath.RequireSuccess(t, "git by setup --no-path")
	if env.HomeFileExists(".bashrc") || env.HomeFileExists(".zshenv") {
		t.Errorf("setup --no-path unexpectedly created shell profile files")
	}

	// 3) --no-path + --system is mutually exclusive.
	conflict := env.RunGitBy(env.WorkRoot, nil, "", "setup", "--no-path", "--system")
	conflict.RequireFailure(t, "git by setup --no-path --system")
	if strings.TrimSpace(conflict.Stderr) == "" {
		t.Errorf("expected stderr message for --no-path --system")
	}

	// 4) Removed legacy flags (--project, --global, --agent) fail cleanly.
	for _, args := range [][]string{
		{"setup", "--project"},
		{"setup", "--global"},
		{"setup", "--agent", "claude"},
	} {
		res := env.RunGitBy(env.WorkRoot, nil, "", args...)
		res.RequireFailure(t, "git by "+strings.Join(args, " "))
		if strings.Contains(res.Combined(), "panic:") {
			t.Errorf("git by %v panicked:\n%s", args, res.Combined())
		}
	}
}

func TestF5_WindowsSandboxBinaryCopyAndUserPath(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-specific sandbox shim copy and User PATH CLI test")
	}

	env := NewTestEnv(t)
	userPathFile := filepath.Join(env.Root, "user-path.txt")
	origUserPath := `%USERPROFILE%\AppData\Local\Microsoft\WindowsApps;C:\Program Files\Git\cmd`
	if err := os.WriteFile(userPathFile, []byte(origUserPath), 0o644); err != nil {
		t.Fatalf("seed userPathFile: %v", err)
	}
	extra := map[string]string{
		"GIT_BY_WINDOWS_USER_PATH_FILE": userPathFile,
	}

	// 1) `git by setup` installs standalone binary copy (never symlink), PS 5.1 profile, and User PATH.
	install := env.RunGitBy(env.WorkRoot, extra, "", "setup", "--no-color")
	install.RequireSuccess(t, "git by setup on Windows")

	shimPath := filepath.Join(env.Home, ".git-by", "shims", "git.exe")
	shimDir := filepath.Dir(shimPath)
	linfo, err := os.Lstat(shimPath)
	if err != nil {
		t.Fatalf("Lstat %s: %v", shimPath, err)
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("Windows shim %s must be a standalone binary copy, not a symlink", shimPath)
	}
	if !env.HomeFileExists("Documents/WindowsPowerShell/Microsoft.PowerShell_profile.ps1") {
		t.Fatalf("expected Windows PowerShell 5.1 profile created by default")
	}

	gotPathBytes, err := os.ReadFile(userPathFile)
	if err != nil {
		t.Fatalf("read userPathFile: %v", err)
	}
	if string(gotPathBytes) != shimDir+";"+origUserPath {
		t.Fatalf("User PATH after setup = %q, want %q", string(gotPathBytes), shimDir+";"+origUserPath)
	}

	// 2) Legacy symlink shim is upgraded to a real binary copy even when shim-version matches.
	if err := os.Remove(shimPath); err != nil {
		t.Fatalf("remove shim for legacy symlink test: %v", err)
	}
	if symlinkErr := os.Symlink(BuiltBinPath(), shimPath); symlinkErr == nil {
		upgrade := env.RunGitBy(env.WorkRoot, extra, "", "setup", "--no-color")
		upgrade.RequireSuccess(t, "git by setup upgrading legacy symlink")
		upgradedInfo, statErr := os.Lstat(shimPath)
		if statErr != nil {
			t.Fatalf("Lstat upgraded shim: %v", statErr)
		}
		if upgradedInfo.Mode()&os.ModeSymlink != 0 {
			t.Fatalf("expected legacy symlink shim upgraded to regular binary file")
		}
	}

	// 3) `--uninstall` removes shimDir from User PATH cleanly.
	uninstall := env.RunGitBy(env.WorkRoot, extra, "", "setup", "--uninstall", "--no-color")
	uninstall.RequireSuccess(t, "git by setup --uninstall on Windows")
	afterUninstallBytes, err := os.ReadFile(userPathFile)
	if err != nil {
		t.Fatalf("read userPathFile after uninstall: %v", err)
	}
	if string(afterUninstallBytes) != origUserPath {
		t.Fatalf("User PATH after uninstall = %q, want %q", string(afterUninstallBytes), origUserPath)
	}
}

// --- Zero-MCP Enforcement ---

func TestZeroMCP_SubcommandRejected(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("repo")

	// T1-NOMCP-01: git by mcp exits non-zero with unknown command error.
	res := repo.GitBy("mcp")
	res.RequireFailure(t, "git by mcp")
	if !strings.Contains(strings.ToLower(res.Stderr), "unknown command") {
		t.Errorf("expected unknown command error on stderr, got:\n%s", res.Stderr)
	}
}

func TestZeroMCP_HelpAndPromptClean(t *testing.T) {
	env := NewTestEnv(t)

	// T1-NOMCP-02: `git by help` and `git-by --help` / `-h` contain zero MCP references.
	helpRes := env.RunGitBy(env.WorkRoot, nil, "", "help")
	helpRes.RequireSuccess(t, "git by help")
	if strings.Contains(strings.ToLower(helpRes.Combined()), "mcp") {
		t.Errorf("git by help output contains forbidden 'mcp' reference:\n%s", helpRes.Combined())
	}
	for _, flag := range []string{"--help", "-h"} {
		res := env.RunBinary(env.WorkRoot, nil, "", flag)
		res.RequireSuccess(t, "git-by "+flag)
		if strings.Contains(strings.ToLower(res.Combined()), "mcp") {
			t.Errorf("git-by %s output contains forbidden 'mcp' reference:\n%s", flag, res.Combined())
		}
	}
}

func TestZeroMCP_SetupDryRunAndHelpClean(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("repo")

	// T1-NOMCP-04: setup --dry-run and setup --help contain zero MCP targets/flags.
	for _, args := range [][]string{
		{"setup", "--dry-run"},
		{"setup", "--help"},
	} {
		res := repo.GitBy(args...)
		res.RequireSuccess(t, "git by "+strings.Join(args, " "))
		// Redact t.TempDir() path because it embeds this test's own function name ("TestZeroMCP_...").
		sanitized := strings.ReplaceAll(res.Combined(), env.Root, "<TMP>")
		sanitized = strings.ReplaceAll(sanitized, filepath.ToSlash(env.Root), "<TMP>")
		lower := strings.ToLower(sanitized)
		if strings.Contains(lower, "mcp") || strings.Contains(lower, "mcpservers") {
			t.Errorf("git by %v contains forbidden MCP reference:\n%s", args, res.Combined())
		}
	}
}

var (
	mcpWordBoundaryRe     = regexp.MustCompile(`(?i)\bmcp\b`)
	mcpForbiddenPhraseRe  = regexp.MustCompile(`(?i)(?:mcpserver|mcp_server|modelcontextprotocol|model\s+context\s+protocol|git\s+by\s+mcp|git-by\s+mcp|cmdmcp|mcp\s+server)`)
	mcpCommentForbiddenRe = regexp.MustCompile(`(?i)(?:git\s+by\s+mcp|git-by\s+mcp|mcp\s+server|mcpserver|modelcontextprotocol|model\s+context\s+protocol)`)
	mcpCommentNegationRe  = regexp.MustCompile(`(?i)(?:\b(?:strictly\s+no|no|without|zero)\s+(?:an?\s+|any\s+)?[` + "`" + `"']*|\bnever\b[^.;!,\n]{0,40})$`)
)

func splitIdentWords(ident string) []string {
	var words []string
	for _, segment := range strings.Split(ident, "_") {
		if segment == "" {
			continue
		}
		runes := []rune(segment)
		start := 0
		for i := 1; i < len(runes); i++ {
			prev := runes[i-1]
			curr := runes[i]
			if unicode.IsDigit(curr) != unicode.IsDigit(prev) {
				words = append(words, strings.ToLower(string(runes[start:i])))
				start = i
				continue
			}
			if unicode.IsUpper(curr) && (unicode.IsLower(prev) || unicode.IsDigit(prev)) {
				words = append(words, strings.ToLower(string(runes[start:i])))
				start = i
				continue
			}
			if i+1 < len(runes) && unicode.IsUpper(prev) && unicode.IsUpper(curr) && unicode.IsLower(runes[i+1]) {
				words = append(words, strings.ToLower(string(runes[start:i])))
				start = i
			}
		}
		words = append(words, strings.ToLower(string(runes[start:])))
	}
	return words
}

func isForbiddenMCPIdent(ident string) bool {
	lower := strings.ToLower(ident)
	if strings.Contains(lower, "mcp_") || strings.Contains(lower, "_mcp") ||
		strings.Contains(lower, "mcpserver") || strings.Contains(lower, "modelcontextprotocol") ||
		strings.Contains(lower, "cmdmcp") {
		return true
	}
	for _, w := range splitIdentWords(ident) {
		if w == "mcp" || strings.TrimRight(w, "0123456789") == "mcp" {
			return true
		}
	}
	return false
}

func isForbiddenMCPComment(comment string) bool {
	for _, line := range strings.Split(NormalizeNewlines(comment), "\n") {
		locs := mcpCommentForbiddenRe.FindAllStringIndex(line, -1)
		for _, loc := range locs {
			prefix := line[:loc[0]]
			if !mcpCommentNegationRe.MatchString(prefix) {
				return true
			}
		}
	}
	return false
}

func TestZeroMCP_SourceScanClean(t *testing.T) {
	// T1-NOMCP-05: Recursive scan of cmd/ and internal/ Go source confirms zero MCP server/command code,
	// without false-positiving on innocent comments (e.g. "// no MCP") or unrelated substrings.
	for _, dirRel := range []string{"cmd", "internal"} {
		base := filepath.Join(RepoRoot(), dirRel)
		err := filepath.WalkDir(base, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") {
				return nil
			}
			rel, _ := filepath.Rel(RepoRoot(), path)
			slashRel := filepath.ToSlash(rel)
			noExt := strings.TrimSuffix(slashRel, ".go")
			for _, seg := range strings.Split(noExt, "/") {
				if isForbiddenMCPIdent(seg) {
					t.Errorf("source path %s contains forbidden MCP segment %q", slashRel, seg)
				}
			}

			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			fset := token.NewFileSet()
			file := fset.AddFile(path, fset.Base(), len(b))
			var s scanner.Scanner
			s.Init(file, b, nil, scanner.ScanComments)
			for {
				pos, tok, lit := s.Scan()
				if tok == token.EOF {
					break
				}
				line := fset.Position(pos).Line
				switch tok {
				case token.IDENT:
					if isForbiddenMCPIdent(lit) {
						t.Errorf("%s:%d identifier %q contains forbidden MCP symbol", slashRel, line, lit)
					}
				case token.STRING, token.CHAR:
					if mcpWordBoundaryRe.MatchString(lit) || mcpForbiddenPhraseRe.MatchString(lit) {
						t.Errorf("%s:%d literal %s contains forbidden MCP reference", slashRel, line, lit)
					}
				case token.COMMENT:
					if isForbiddenMCPComment(lit) {
						t.Errorf("%s:%d comment contains forbidden MCP reference: %s", slashRel, line, lit)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dirRel, err)
		}
	}
}

func TestZeroMCP_FlagsAndHelpTopicFailWithoutHanging(t *testing.T) {
	env := NewTestEnv(t)

	// T2-P0-04: mcp flags, help mcp, and mcp --stdio must exit non-zero cleanly without hanging.
	cases := [][]string{
		{"mcp", "--port", "8080"},
		{"help", "mcp"},
		{"mcp", "--stdio"},
	}
	for _, args := range cases {
		res := env.RunGitBy(env.WorkRoot, nil, `{"jsonrpc":"2.0","id":1,"method":"initialize"}`+"\n", args...)
		if res.ExitCode == -1 {
			t.Fatalf("git by %v timed out or failed to execute cleanly (err=%v)", args, res.Err)
		}
		res.RequireFailure(t, "git by "+strings.Join(args, " "))
		if strings.TrimSpace(res.Stderr) == "" {
			t.Errorf("git by %v expected non-empty stderr error", args)
		}
	}
}
