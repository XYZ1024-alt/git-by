//go:build e2e

package e2e

import (
	"go/scanner"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode"
)

var (
	// Matches either a dedicated version comment (e.g. "<!-- git-by:version 1 -->")
	// or a versioned start marker (e.g. "<!-- git-by:start v1 -->" / "<!-- git-by:start version=1 -->").
	templateVersionMarkerRe = regexp.MustCompile(`(?i)<!--\s*git-by:(?:version|v|start[^>]*\b(?:v|version)\s*[=:]?\s*v?)\s*v?\d+`)
	managedStartMarkerRe    = regexp.MustCompile(`<!--\s*git-by:start\b[^>]*-->`)
	managedEndMarkerRe      = regexp.MustCompile(`<!--\s*git-by:end\b[^>]*-->`)
	semverVersionLineRe     = regexp.MustCompile(`^git-by version \d+\.\d+\.\d+(?:[-+][0-9A-Za-z.-]+)?$`)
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

// --- F5: Setup Template Alignment & Versioning ---

func TestF5_PromptVersionedAndAligned(t *testing.T) {
	env := NewTestEnv(t)

	promptRes := env.RunGitBy(env.WorkRoot, nil, "", "prompt")
	promptRes.RequireSuccess(t, "git by prompt")
	initRes := env.RunGitBy(env.WorkRoot, nil, "", "init-skill")
	initRes.RequireSuccess(t, "git by init-skill")

	out := NormalizeNewlines(promptRes.Stdout)
	if out != NormalizeNewlines(initRes.Stdout) {
		t.Errorf("git by prompt and git by init-skill outputs differ")
	}

	// T1-F5-01: Managed block markers + version marker.
	if !managedStartMarkerRe.MatchString(out) {
		t.Errorf("prompt output missing start marker:\n%s", out)
	}
	if !managedEndMarkerRe.MatchString(out) {
		t.Errorf("prompt output missing end marker:\n%s", out)
	}
	if !templateVersionMarkerRe.MatchString(out) {
		t.Errorf("prompt output missing template version marker (e.g. <!-- git-by:version 1 -->):\n%s", out)
	}

	// T1-F5-02: README-aligned model examples, NO stale pre-alignment examples.
	for _, wantModel := range []string{"claude-sonnet-5.5", "gemini-4-carbon", "gpt-6-astra"} {
		if !strings.Contains(out, wantModel) {
			t.Errorf("prompt output missing README-aligned model example %q\n%s", wantModel, out)
		}
	}
	for _, staleModel := range []string{"claude-sonnet-4-5", "gemini-3-pro", "gpt-5"} {
		if strings.Contains(out, staleModel) {
			t.Errorf("prompt output still contains stale model example %q\n%s", staleModel, out)
		}
	}
}

func TestF5_SetupProjectIdempotent(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("repo")
	repo.WriteFile(t, "AGENTS.md", "# Repository Rules\n\nExisting team conventions.\n")

	// T1-F5-03: First setup --project --yes writes versioned block.
	first := repo.GitBy("setup", "--project", "--yes")
	first.RequireSuccess(t, "first git by setup --project --yes")

	afterFirst := repo.ReadFile(t, "AGENTS.md")
	normFirst := NormalizeNewlines(afterFirst)
	if !managedStartMarkerRe.MatchString(normFirst) || !managedEndMarkerRe.MatchString(normFirst) {
		t.Fatalf("AGENTS.md missing managed block markers:\n%s", normFirst)
	}
	if !templateVersionMarkerRe.MatchString(normFirst) {
		t.Errorf("AGENTS.md missing template version marker:\n%s", normFirst)
	}
	if !strings.Contains(normFirst, "Existing team conventions.") {
		t.Errorf("AGENTS.md lost pre-existing user content:\n%s", normFirst)
	}
	if !strings.Contains(normFirst, "claude-sonnet-5.5") {
		t.Errorf("AGENTS.md missing README-aligned model examples:\n%s", normFirst)
	}

	// Second run must be byte-for-byte idempotent with no duplicate markers.
	second := repo.GitBy("setup", "--project", "--yes")
	second.RequireSuccess(t, "second git by setup --project --yes")

	afterSecond := repo.ReadFile(t, "AGENTS.md")
	if afterSecond != afterFirst {
		t.Errorf("second setup --project --yes mutated AGENTS.md (not idempotent):\nbefore:\n%s\nafter:\n%s", afterFirst, afterSecond)
	}
	if count := len(managedStartMarkerRe.FindAllString(afterSecond, -1)); count != 1 {
		t.Errorf("expected exactly 1 start marker in AGENTS.md, got %d", count)
	}
	if count := len(managedEndMarkerRe.FindAllString(afterSecond, -1)); count != 1 {
		t.Errorf("expected exactly 1 end marker in AGENTS.md, got %d", count)
	}
}

func TestF5_SetupGlobalClaudeStandalone(t *testing.T) {
	env := NewTestEnv(t)
	env.MakeDirInHome(t, ".claude")

	// T1-F5-04: Global Claude setup installs standalone ~/.claude/rules/git-by.md.
	res := env.RunGitBy(env.WorkRoot, nil, "", "setup", "--global", "--agent", "claude", "--yes")
	res.RequireSuccess(t, "git by setup --global --agent claude --yes")

	if !env.HomeFileExists(".claude/rules/git-by.md") {
		t.Fatalf("expected isolated ~/.claude/rules/git-by.md to be created")
	}
	rule := NormalizeNewlines(env.ReadHomeFile(t, ".claude/rules/git-by.md"))
	if !strings.Contains(rule, "--harness claude-code") {
		t.Errorf("standalone claude rule missing '--harness claude-code':\n%s", rule)
	}
	if !templateVersionMarkerRe.MatchString(rule) {
		t.Errorf("standalone claude rule missing version marker:\n%s", rule)
	}
	if !strings.Contains(rule, "claude-sonnet-5.5") {
		t.Errorf("standalone claude rule missing README-aligned model example:\n%s", rule)
	}
}

func TestF5_SetupUninstallPreservesUserMarkdown(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("repo")

	const userHeader = "# Team Guidelines\n\nAlways run `go test ./...` before merging.\n"
	const userFooter = "\n## Release Checklist\n\n- Tag release.\n"
	repo.WriteFile(t, "AGENTS.md", userHeader+userFooter)

	// Install managed block.
	installRes := repo.GitBy("setup", "--project", "--yes")
	installRes.RequireSuccess(t, "setup --project --yes")
	installed := NormalizeNewlines(repo.ReadFile(t, "AGENTS.md"))
	if !managedStartMarkerRe.MatchString(installed) {
		t.Fatalf("expected managed block to be installed:\n%s", installed)
	}

	// T1-F5-05: Uninstall cleanly removes managed block while preserving surrounding user content.
	uninstallRes := repo.GitBy("setup", "--project", "--uninstall")
	uninstallRes.RequireSuccess(t, "setup --project --uninstall")
	after := NormalizeNewlines(repo.ReadFile(t, "AGENTS.md"))

	if managedStartMarkerRe.MatchString(after) || managedEndMarkerRe.MatchString(after) {
		t.Errorf("AGENTS.md still contains managed markers after --uninstall:\n%s", after)
	}
	if strings.Contains(after, "Git Commit Provenance (`git-by`)") {
		t.Errorf("AGENTS.md still contains git-by prose after --uninstall:\n%s", after)
	}
	if !strings.Contains(after, "Always run `go test ./...` before merging.") ||
		!strings.Contains(after, "## Release Checklist") {
		t.Errorf("AGENTS.md lost surrounding user Markdown after --uninstall:\n%s", after)
	}
}

func TestF5_EmptyHomeZeroSideEffects(t *testing.T) {
	env := NewTestEnv(t)

	// T2-P0-01: Empty HOME with no installed agent directories creates zero new dirs/files.
	res := env.RunGitBy(env.WorkRoot, nil, "", "setup", "--global", "--yes")
	res.RequireSuccess(t, "git by setup --global --yes in empty HOME")

	if !strings.Contains(res.Stdout, "Configured 0 agent(s)") {
		t.Errorf("expected 'Configured 0 agent(s)' in output, got:\n%s", res.Stdout)
	}

	var unexpected []string
	err := filepath.WalkDir(env.Home, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(env.Home, path)
		if err != nil {
			return err
		}
		if rel == "." || rel == ".config" {
			return nil
		}
		unexpected = append(unexpected, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatalf("walk isolated home: %v", err)
	}
	if len(unexpected) > 0 {
		t.Errorf("setup --global --yes created unexpected entries in empty HOME: %v", unexpected)
	}
}

func TestF5_LegacyBlockUpgradePreservesUTF8AndCRLF(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("repo")

	// T2-P0-02: Legacy unversioned block surrounded by UTF-8 and CRLF line endings.
	prefix := "# 项目规范 — UTF-8 Header 🚀\r\n\r\n保留原有的中文说明与空行。\r\n\r\n"
	legacyBlock := "<!-- git-by:start -->\r\n## Legacy git-by\r\nanthropic/claude-sonnet-4-5\r\n<!-- git-by:end -->"
	suffix := "\r\n\r\n## 尾部说明 (Footer ✓)\r\n\r\nEnd of file.\r\n"

	repo.WriteFile(t, "AGENTS.md", prefix+legacyBlock+suffix)

	res := repo.GitBy("setup", "--project", "--yes")
	res.RequireSuccess(t, "setup --project --yes upgrading legacy block")

	updated := repo.ReadFile(t, "AGENTS.md")
	if !strings.HasPrefix(updated, prefix) {
		t.Errorf("upgrade altered UTF-8/CRLF prefix.\nwant prefix:\n%q\ngot:\n%q", prefix, updated)
	}
	if !strings.HasSuffix(updated, suffix) {
		t.Errorf("upgrade altered UTF-8/CRLF suffix.\nwant suffix:\n%q\ngot:\n%q", suffix, updated)
	}
	if strings.Contains(updated, "Legacy git-by") || strings.Contains(updated, "claude-sonnet-4-5") {
		t.Errorf("upgrade left legacy block content behind:\n%s", updated)
	}
	if !templateVersionMarkerRe.MatchString(updated) {
		t.Errorf("upgraded block missing template version marker:\n%s", updated)
	}
	if !strings.Contains(updated, "claude-sonnet-5.5") {
		t.Errorf("upgraded block missing aligned model example:\n%s", updated)
	}
	// Verify CRLF consistency across the file (no bare LF).
	withoutCRLF := strings.ReplaceAll(updated, "\r\n", "")
	if strings.Contains(withoutCRLF, "\n") {
		t.Errorf("upgraded CRLF file introduced bare LF line endings:\n%q", updated)
	}
}

func TestF5_UnclosedMarkerFailsGracefully(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("repo")

	// T2-P0-03: Corrupted / unclosed start marker must fail cleanly without modifying the file.
	const corrupted = "# Custom Header\n\n<!-- git-by:start -->\n## Broken block without end marker\n\nImportant user notes.\n"
	repo.WriteFile(t, "AGENTS.md", corrupted)

	res := repo.GitBy("setup", "--project", "--yes")
	res.RequireFailure(t, "setup --project --yes on unclosed start marker")

	if strings.TrimSpace(res.Combined()) == "" {
		t.Errorf("expected clear error message on unclosed marker, got empty output")
	}
	after := repo.ReadFile(t, "AGENTS.md")
	if after != corrupted {
		t.Errorf("setup corrupted/modified AGENTS.md on unclosed marker failure:\nwant:\n%q\ngot:\n%q", corrupted, after)
	}
}

func TestF5_ProjectSetupOutsideGitRepoFails(t *testing.T) {
	env := NewTestEnv(t)
	nonRepo := filepath.Join(env.Root, "not-a-git-repo")
	if err := os.MkdirAll(nonRepo, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", nonRepo, err)
	}

	// T2-P0-05: setup --project outside any git repository exits non-zero cleanly.
	res := env.RunGitBy(nonRepo, nil, "", "setup", "--project", "--yes")
	res.RequireFailure(t, "setup --project outside git repo")
	if strings.TrimSpace(res.Stderr) == "" {
		t.Errorf("expected error message on stderr, got empty stderr")
	}
	if strings.Contains(res.Combined(), "panic:") {
		t.Errorf("setup --project panicked outside git repo:\n%s", res.Combined())
	}
}

func TestF5_GlobalAndProjectMutuallyExclusive(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("repo")

	// T2-P0-07: Combining --global and --project exits non-zero cleanly.
	res := repo.GitBy("setup", "--global", "--project", "--yes")
	res.RequireFailure(t, "setup --global --project")
	msg := strings.ToLower(res.Combined())
	if !strings.Contains(msg, "global") || !strings.Contains(msg, "project") {
		t.Errorf("expected error mentioning --global and --project, got:\n%s", res.Combined())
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
	// Note: `git <subcmd> --help` is intercepted by Git's man/html dispatcher, so test
	// `git by help` via git and `--help`/`-h` directly against the compiled binary.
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

	// T1-NOMCP-03: prompt / init-skill contain zero MCP references.
	for _, sub := range []string{"prompt", "init-skill"} {
		res := env.RunGitBy(env.WorkRoot, nil, "", sub)
		res.RequireSuccess(t, "git by "+sub)
		lower := strings.ToLower(res.Combined())
		if strings.Contains(lower, "mcp") || strings.Contains(lower, "model context protocol") {
			t.Errorf("git by %s output contains forbidden MCP reference:\n%s", sub, res.Combined())
		}
	}
}

func TestZeroMCP_SetupDryRunAndHelpClean(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("repo")

	// T1-NOMCP-04: setup --dry-run --project and setup --help contain zero MCP targets/flags.
	for _, args := range [][]string{
		{"setup", "--dry-run", "--project", "--yes"},
		{"setup", "--help"},
	} {
		res := repo.GitBy(args...)
		res.RequireSuccess(t, "git by "+strings.Join(args, " "))
		lower := strings.ToLower(res.Combined())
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
