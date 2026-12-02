//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func findOutputLineContaining(t *testing.T, output, substr string) string {
	t.Helper()
	for _, line := range strings.Split(NormalizeNewlines(output), "\n") {
		if strings.Contains(line, substr) {
			return line
		}
	}
	t.Fatalf("expected output line containing %q, got:\n%s", substr, output)
	return ""
}

func assertSubstringsInOrder(t *testing.T, output string, tokens ...string) {
	t.Helper()
	pos := 0
	for _, tok := range tokens {
		idx := strings.Index(output[pos:], tok)
		if idx < 0 {
			t.Fatalf("expected %q after offset %d in output:\n%s", tok, pos, output)
		}
		pos += idx + len(tok)
	}
}

func containsAnyFold(s string, candidates ...string) bool {
	lower := strings.ToLower(s)
	for _, c := range candidates {
		if strings.Contains(lower, strings.ToLower(c)) {
			return true
		}
	}
	return false
}

func splitNonEmptyLines(s string) []string {
	var out []string
	for _, line := range strings.Split(NormalizeNewlines(s), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// ============================================================================
// F7: git by blame <file>
// ============================================================================

func TestF7_Blame_Tier1(t *testing.T) {
	t.Run("T1-F7-01_HumanOnlyFile", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.CommitHuman(t, "main.go", "package main\n\n// human line 1\n// human line 2\n// human line 3\n", "human: add main.go")

		res := repo.GitBy("blame", "main.go")
		res.RequireSuccess(t, "git by blame main.go")

		clean := StripANSI(NormalizeNewlines(res.Stdout))
		assertSubstringsInOrder(t, clean, "human line 1", "human line 2", "human line 3")

		for _, code := range []string{"human line 1", "human line 2", "human line 3"} {
			line := findOutputLineContaining(t, clean, code)
			if !strings.Contains(line, "Alice") {
				t.Errorf("expected human author Alice on blamed line %q, got: %q", code, line)
			}
			if containsAnyFold(line, "claude", "gpt", "gemini", "assisted-by") {
				t.Errorf("unexpected AI attribution on human-only line: %q", line)
			}
		}
	})

	t.Run("T1-F7-02_AIOnlyFile", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.WriteFile(t, "ai.go", "package ai\n\nfunc generatedOne() int { return 1 }\nfunc generatedTwo() int { return 2 }\n")
		repo.MustGit(t, "add", "ai.go")
		repo.MustGitBy(t, "commit", "--impl", "anthropic/claude-sonnet-5.5", "--harness", "claude-code@1.0.0", "-m", "feat: ai file")

		res := repo.GitBy("blame", "ai.go")
		res.RequireSuccess(t, "git by blame ai.go")

		clean := StripANSI(NormalizeNewlines(res.Stdout))
		assertSubstringsInOrder(t, clean, "generatedOne", "generatedTwo")
		for _, code := range []string{"generatedOne", "generatedTwo"} {
			line := findOutputLineContaining(t, clean, code)
			if !strings.Contains(line, "claude-sonnet-5.5") {
				t.Errorf("expected claude-sonnet-5.5 on AI-authored line %q, got: %q", code, line)
			}
		}
	})

	t.Run("T1-F7-03_MixedHistoryFile", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")

		// Lines 1-3 by human Alice.
		part1 := "alphaOne\nalphaTwo\nalphaThree\n"
		repo.CommitHuman(t, "mixed.txt", part1, "human: lines 1-3")

		// Lines 4-6 added by AI Model A.
		part2 := part1 + "betaFour\nbetaFive\nbetaSix\n"
		repo.WriteFile(t, "mixed.txt", part2)
		repo.MustGit(t, "add", "mixed.txt")
		repo.MustGitBy(t, "commit", "--impl", "openai/gpt-6-astra", "-m", "feat: lines 4-6 by model A")

		// Lines 7-9 added by AI Model B.
		part3 := part2 + "gammaSeven\ngammaEight\ngammaNine\n"
		repo.WriteFile(t, "mixed.txt", part3)
		repo.MustGit(t, "add", "mixed.txt")
		repo.MustGitBy(t, "commit", "--impl", "anthropic/claude-sonnet-5.5", "-m", "feat: lines 7-9 by model B")

		res := repo.GitBy("blame", "mixed.txt")
		res.RequireSuccess(t, "git by blame mixed.txt")

		clean := StripANSI(NormalizeNewlines(res.Stdout))
		assertSubstringsInOrder(t, clean,
			"alphaOne", "alphaTwo", "alphaThree",
			"betaFour", "betaFive", "betaSix",
			"gammaSeven", "gammaEight", "gammaNine",
		)

		for _, tok := range []string{"alphaOne", "alphaTwo", "alphaThree"} {
			line := findOutputLineContaining(t, clean, tok)
			if !strings.Contains(line, "Alice") {
				t.Errorf("expected human author Alice on %q, got: %q", tok, line)
			}
			if containsAnyFold(line, "gpt-6-astra", "claude-sonnet-5.5") {
				t.Errorf("unexpected AI model on human line %q: %q", tok, line)
			}
		}
		for _, tok := range []string{"betaFour", "betaFive", "betaSix"} {
			line := findOutputLineContaining(t, clean, tok)
			if !strings.Contains(line, "gpt-6-astra") {
				t.Errorf("expected gpt-6-astra on %q, got: %q", tok, line)
			}
			if strings.Contains(line, "claude-sonnet-5.5") {
				t.Errorf("unexpected model B on model A line %q: %q", tok, line)
			}
		}
		for _, tok := range []string{"gammaSeven", "gammaEight", "gammaNine"} {
			line := findOutputLineContaining(t, clean, tok)
			if !strings.Contains(line, "claude-sonnet-5.5") {
				t.Errorf("expected claude-sonnet-5.5 on %q, got: %q", tok, line)
			}
			if strings.Contains(line, "gpt-6-astra") {
				t.Errorf("unexpected model A on model B line %q: %q", tok, line)
			}
		}
	})

	t.Run("T1-F7-04_AssistedByOnlyKernelStyle", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.CommitDated(
			t,
			"kernel.c",
			"int kernel_helper(void) { return 42; }\n",
			"feat: kernel style Assisted-by",
			"Bob Maintainer",
			"bob@kernel.org",
			"2026-02-01T10:00:00Z",
			"Assisted-by: pi:gpt-6-astra",
		)

		res := repo.GitBy("blame", "kernel.c")
		res.RequireSuccess(t, "git by blame kernel.c")

		clean := StripANSI(NormalizeNewlines(res.Stdout))
		line := findOutputLineContaining(t, clean, "kernel_helper")
		if !strings.Contains(line, "gpt-6-astra") {
			t.Errorf("expected Assisted-by model gpt-6-astra on line, got: %q", line)
		}
	})

	t.Run("T1-F7-05_NoColorFlagAndEnv", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.WriteFile(t, "color.go", "package color\nconst v = 1\n")
		repo.MustGit(t, "add", "color.go")
		repo.MustGitBy(t, "commit", "--impl", "anthropic/claude-sonnet-5.5", "-m", "feat: color test")

		flagRes := repo.GitBy("blame", "--no-color", "color.go")
		flagRes.RequireSuccess(t, "git by blame --no-color")
		if HasANSI(flagRes.Stdout) {
			t.Errorf("--no-color emitted ANSI escapes:\n%q", flagRes.Stdout)
		}
		if !strings.Contains(flagRes.Stdout, "const v = 1") || !strings.Contains(flagRes.Stdout, "claude-sonnet-5.5") {
			t.Errorf("--no-color output missing code or model attribution:\n%s", flagRes.Stdout)
		}

		envRes := repo.GitByEnv(map[string]string{"NO_COLOR": "1"}, "", "blame", "color.go")
		envRes.RequireSuccess(t, "NO_COLOR=1 git by blame")
		if HasANSI(envRes.Stdout) {
			t.Errorf("NO_COLOR=1 emitted ANSI escapes:\n%q", envRes.Stdout)
		}
		if !strings.Contains(envRes.Stdout, "const v = 1") || !strings.Contains(envRes.Stdout, "claude-sonnet-5.5") {
			t.Errorf("NO_COLOR=1 output missing code or model attribution:\n%s", envRes.Stdout)
		}
	})

	t.Run("T1-F7-06_LineRangeL2To4", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")

		base := "lineOne\nlineTwo\nlineThree\n"
		repo.CommitHuman(t, "range.txt", base, "human: lines 1-3")

		full := base + "lineFour\nlineFive\nlineSix\n"
		repo.WriteFile(t, "range.txt", full)
		repo.MustGit(t, "add", "range.txt")
		repo.MustGitBy(t, "commit", "--impl", "openai/gpt-6-astra", "-m", "ai: lines 4-6")

		res := repo.GitBy("blame", "-L", "2,4", "range.txt")
		res.RequireSuccess(t, "git by blame -L 2,4 range.txt")

		clean := StripANSI(NormalizeNewlines(res.Stdout))
		assertSubstringsInOrder(t, clean, "lineTwo", "lineThree", "lineFour")
		for _, excluded := range []string{"lineOne", "lineFive", "lineSix"} {
			if strings.Contains(clean, excluded) {
				t.Errorf("-L 2,4 should exclude %q, got:\n%s", excluded, clean)
			}
		}
		if !strings.Contains(findOutputLineContaining(t, clean, "lineTwo"), "Alice") {
			t.Errorf("lineTwo should be attributed to Alice")
		}
		if !strings.Contains(findOutputLineContaining(t, clean, "lineFour"), "gpt-6-astra") {
			t.Errorf("lineFour should be attributed to gpt-6-astra")
		}
	})

	t.Run("T1-F7-07_ReviewerAndPlannerAttribution", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")

		repo.WriteFile(t, "roles.txt", "reviewedLine\n")
		repo.MustGit(t, "add", "roles.txt")
		repo.MustGitBy(t, "commit", "--rev", "google/gemini-4-carbon", "-m", "review: human line reviewed by gemini")

		repo.WriteFile(t, "roles.txt", "reviewedLine\nplannedLine\n")
		repo.MustGit(t, "add", "roles.txt")
		repo.MustGitBy(t, "commit", "--plan", "openai/gpt-6.2-astra", "-m", "plan: planned line by gpt-6.2-astra")

		repo.WriteFile(t, "roles.txt", "reviewedLine\nplannedLine\nimplAndRevLine\n")
		repo.MustGit(t, "add", "roles.txt")
		repo.MustGitBy(t, "commit",
			"--impl", "anthropic/claude-sonnet-5.5",
			"--plan", "openai/gpt-6.2-astra",
			"--rev", "google/gemini-4-carbon",
			"-m", "feat: impl + plan + rev",
		)

		res := repo.GitBy("blame", "roles.txt")
		res.RequireSuccess(t, "git by blame roles.txt")

		clean := StripANSI(NormalizeNewlines(res.Stdout))
		assertSubstringsInOrder(t, clean, "reviewedLine", "plannedLine", "implAndRevLine")

		reviewedOut := findOutputLineContaining(t, clean, "reviewedLine")
		if !strings.Contains(reviewedOut, "gemini-4-carbon") {
			t.Errorf("reviewedLine should display reviewer gemini-4-carbon, got: %q", reviewedOut)
		}
		if containsAnyFold(reviewedOut, "claude-sonnet-5.5", "gpt-6.2-astra") {
			t.Errorf("reviewedLine attributed unexpected model: %q", reviewedOut)
		}

		plannedOut := findOutputLineContaining(t, clean, "plannedLine")
		if !strings.Contains(plannedOut, "gpt-6.2-astra") {
			t.Errorf("plannedLine should display planner gpt-6.2-astra, got: %q", plannedOut)
		}
		if containsAnyFold(plannedOut, "claude-sonnet-5.5", "gemini-4-carbon") {
			t.Errorf("plannedLine attributed unexpected model: %q", plannedOut)
		}

		implRevOut := findOutputLineContaining(t, clean, "implAndRevLine")
		if !strings.Contains(implRevOut, "claude-sonnet-5.5") {
			t.Errorf("implAndRevLine should display implementer claude-sonnet-5.5, got: %q", implRevOut)
		}
	})
}

func TestF7_Blame_Tier2(t *testing.T) {
	t.Run("T2-F7-01_NonexistentFile", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.CommitHuman(t, "init.txt", "ok\n", "init")

		res := repo.GitBy("blame", "nonexistent.go")
		res.RequireFailure(t, "git by blame nonexistent.go")
		if strings.TrimSpace(res.Stderr) == "" {
			t.Errorf("expected error message on stderr")
		}
		if strings.Contains(res.Combined(), "panic:") {
			t.Errorf("blame panicked:\n%s", res.Combined())
		}
	})

	t.Run("T2-F7-02_MissingFileArg", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.CommitHuman(t, "init.txt", "ok\n", "init")

		res := repo.GitBy("blame")
		res.RequireFailure(t, "git by blame with missing arg")
		if strings.TrimSpace(res.Stderr) == "" {
			t.Errorf("expected usage/error on stderr")
		}
		if strings.Contains(res.Combined(), "panic:") {
			t.Errorf("blame panicked:\n%s", res.Combined())
		}
	})

	t.Run("T2-F7-03_EmptyCommittedAndUntrackedFile", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.CommitHuman(t, "empty.txt", "", "add empty file")

		emptyRes := repo.GitBy("blame", "empty.txt")
		emptyRes.RequireSuccess(t, "git by blame empty committed file")
		if strings.Contains(emptyRes.Combined(), "panic:") {
			t.Errorf("blame panicked on empty file:\n%s", emptyRes.Combined())
		}

		repo.WriteFile(t, "untracked.txt", "not tracked yet\n")
		untrackedRes := repo.GitBy("blame", "untracked.txt")
		untrackedRes.RequireFailure(t, "git by blame untracked file")
		if strings.TrimSpace(untrackedRes.Stderr) == "" {
			t.Errorf("expected error message for untracked file on stderr")
		}
		if strings.Contains(untrackedRes.Combined(), "panic:") {
			t.Errorf("blame panicked on untracked file:\n%s", untrackedRes.Combined())
		}
	})

	t.Run("T2-F7-04_PathWithSpacesAndCRLF", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		const relPath = "dir with spaces/my file.go"
		repo.WriteFile(t, relPath, "package spaces\r\n\r\nfunc crlfGreeting() string { return \"hi\" }\r\n")
		repo.MustGit(t, "add", filepath.FromSlash(relPath))
		repo.MustGitBy(t, "commit", "--impl", "anthropic/claude-sonnet-5.5", "-m", "feat: spaces and CRLF")

		res := repo.GitBy("blame", relPath)
		res.RequireSuccess(t, "git by blame path with spaces and CRLF")

		clean := StripANSI(NormalizeNewlines(res.Stdout))
		line := findOutputLineContaining(t, clean, "crlfGreeting")
		if !strings.Contains(line, "claude-sonnet-5.5") {
			t.Errorf("expected claude-sonnet-5.5 on CRLF line in space path, got: %q", line)
		}
	})

	t.Run("T2-F7-05_UncommittedWorkingTreeLines", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.WriteFile(t, "wip.go", "package wip\nconst committedLine = 1\n")
		repo.MustGit(t, "add", "wip.go")
		repo.MustGitBy(t, "commit", "--impl", "openai/gpt-6-astra", "-m", "feat: committed base")

		// Modify in working tree without staging/committing.
		repo.WriteFile(t, "wip.go", "package wip\nconst committedLine = 1\nconst wipLine = 2\n")

		res := repo.GitBy("blame", "wip.go")
		res.RequireSuccess(t, "git by blame with uncommitted working tree changes")
		if strings.Contains(res.Combined(), "panic:") {
			t.Fatalf("blame panicked on uncommitted lines:\n%s", res.Combined())
		}

		clean := StripANSI(NormalizeNewlines(res.Stdout))
		committedOut := findOutputLineContaining(t, clean, "committedLine")
		if !strings.Contains(committedOut, "gpt-6-astra") {
			t.Errorf("committedLine should attribute to gpt-6-astra, got: %q", committedOut)
		}

		uncommittedOut := findOutputLineContaining(t, clean, "const wipLine = 2")
		if strings.Contains(uncommittedOut, "gpt-6-astra") {
			t.Errorf("uncommitted working tree line must not falsely inherit AI commit attribution: %q", uncommittedOut)
		}
		attrPrefix := uncommittedOut
		if idx := strings.Index(uncommittedOut, "const wipLine = 2"); idx >= 0 {
			attrPrefix = uncommittedOut[:idx]
		}
		if !containsAnyFold(attrPrefix, "000000", "not committed", "uncommitted", "working", "local", "you") {
			t.Errorf("uncommitted line attribution prefix should indicate uncommitted/working-tree status, got prefix=%q (full=%q)", attrPrefix, uncommittedOut)
		}
	})

	t.Run("T2-F7-06_OutOfBoundsLineRange", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.CommitHuman(t, "small.txt", "a\nb\nc\n", "init small")

		res := repo.GitBy("blame", "-L", "999,1000", "small.txt")
		res.RequireFailure(t, "git by blame -L 999,1000")
		if strings.TrimSpace(res.Stderr) == "" {
			t.Errorf("expected error message on stderr for out-of-bounds -L")
		}
		if strings.Contains(res.Combined(), "panic:") {
			t.Errorf("blame panicked on out-of-bounds -L:\n%s", res.Combined())
		}
	})
}

// ============================================================================
// F8: git by log
// ============================================================================

type logFixture struct {
	repo *TestRepo
	c1   string // human: init readme
	c2   string // AI: openai/gpt-6-astra + plan gpt-6.2-astra + harness pi@1.0.0 + tool go-test
	c3   string // AI: anthropic/claude-sonnet-5.5 + rev gemini-4-carbon + harness claude-code@1.2.0 + tool golangci-lint
	c4   string // AI: multi-impl (gpt-6-astra + claude-sonnet-5.5) + tool vitest
	c5   string // human: chore human docs
}

func setupLogFixture(t *testing.T) logFixture {
	t.Helper()
	env := NewTestEnv(t)
	repo := env.InitRepo("repo")

	c1 := repo.CommitHuman(t, "README.md", "# Project\n", "human: init readme")

	repo.WriteFile(t, "api/router.go", "package api\nfunc Route() {}\n")
	repo.MustGit(t, "add", "api/router.go")
	repo.MustGitBy(t, "commit",
		"--impl", "openai/gpt-6-astra",
		"--plan", "openai/gpt-6.2-astra",
		"--harness", "pi@1.0.0",
		"--tool", "go-test",
		"-m", "feat: api router",
	)
	c2 := repo.HeadSHA(t)

	repo.WriteFile(t, "auth/pkce.go", "package auth\nfunc PKCE() {}\n")
	repo.MustGit(t, "add", "auth/pkce.go")
	repo.MustGitBy(t, "commit",
		"--impl", "anthropic/claude-sonnet-5.5",
		"--rev", "google/gemini-4-carbon",
		"--harness", "claude-code@1.2.0",
		"--tool", "golangci-lint",
		"-m", "feat: auth pkce",
	)
	c3 := repo.HeadSHA(t)

	repo.WriteFile(t, "api/multi.go", "package api\nfunc Multi() {}\n")
	repo.MustGit(t, "add", "api/multi.go")
	repo.MustGitBy(t, "commit",
		"--impl", "openai/gpt-6-astra",
		"--impl", "anthropic/claude-sonnet-5.5",
		"--tool", "vitest",
		"-m", "feat: multi agent",
	)
	c4 := repo.HeadSHA(t)

	c5 := repo.CommitHuman(t, "README.md", "# Project\nUpdated\n", "chore: human docs")

	return logFixture{repo: repo, c1: c1, c2: c2, c3: c3, c4: c4, c5: c5}
}

func TestF8_Log_Tier1(t *testing.T) {
	t.Run("T1-F8-01_ImplFilter", func(t *testing.T) {
		fx := setupLogFixture(t)

		res := fx.repo.GitBy("log", "--impl", "anthropic/claude-sonnet-5.5", "--format=%H")
		res.RequireSuccess(t, "git by log --impl anthropic/claude-sonnet-5.5")
		got := splitNonEmptyLines(res.Stdout)
		want := []string{fx.c4, fx.c3}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("--impl anthropic/claude-sonnet-5.5 got SHAs %v, want %v", got, want)
		}

		res2 := fx.repo.GitBy("log", "--impl", "openai/gpt-6-astra", "--format=%H")
		res2.RequireSuccess(t, "git by log --impl openai/gpt-6-astra")
		got2 := splitNonEmptyLines(res2.Stdout)
		want2 := []string{fx.c4, fx.c2}
		if strings.Join(got2, ",") != strings.Join(want2, ",") {
			t.Errorf("--impl openai/gpt-6-astra got SHAs %v, want %v", got2, want2)
		}
	})

	t.Run("T1-F8-02_PlanAndRevFilters", func(t *testing.T) {
		fx := setupLogFixture(t)

		planRes := fx.repo.GitBy("log", "--plan", "openai/gpt-6.2-astra", "--format=%H")
		planRes.RequireSuccess(t, "git by log --plan")
		if got := splitNonEmptyLines(planRes.Stdout); strings.Join(got, ",") != fx.c2 {
			t.Errorf("--plan got %v, want [%s]", got, fx.c2)
		}

		revRes := fx.repo.GitBy("log", "--rev", "google/gemini-4-carbon", "--format=%H")
		revRes.RequireSuccess(t, "git by log --rev")
		if got := splitNonEmptyLines(revRes.Stdout); strings.Join(got, ",") != fx.c3 {
			t.Errorf("--rev got %v, want [%s]", got, fx.c3)
		}
	})

	t.Run("T1-F8-03_HarnessAndToolFilters", func(t *testing.T) {
		fx := setupLogFixture(t)

		hRes := fx.repo.GitBy("log", "--harness", "pi", "--format=%H")
		hRes.RequireSuccess(t, "git by log --harness pi")
		if got := splitNonEmptyLines(hRes.Stdout); strings.Join(got, ",") != fx.c2 {
			t.Errorf("--harness pi got %v, want [%s]", got, fx.c2)
		}

		tRes := fx.repo.GitBy("log", "--tool", "golangci-lint", "--format=%H")
		tRes.RequireSuccess(t, "git by log --tool golangci-lint")
		if got := splitNonEmptyLines(tRes.Stdout); strings.Join(got, ",") != fx.c3 {
			t.Errorf("--tool golangci-lint got %v, want [%s]", got, fx.c3)
		}
	})

	t.Run("T1-F8-04_AIAndHumanPartition", func(t *testing.T) {
		fx := setupLogFixture(t)

		aiRes := fx.repo.GitBy("log", "--ai", "--format=%H")
		aiRes.RequireSuccess(t, "git by log --ai")
		aiSHAs := splitNonEmptyLines(aiRes.Stdout)
		wantAI := []string{fx.c4, fx.c3, fx.c2}
		if strings.Join(aiSHAs, ",") != strings.Join(wantAI, ",") {
			t.Errorf("--ai got %v, want %v", aiSHAs, wantAI)
		}

		humanRes := fx.repo.GitBy("log", "--human", "--format=%H")
		humanRes.RequireSuccess(t, "git by log --human")
		humanSHAs := splitNonEmptyLines(humanRes.Stdout)
		wantHuman := []string{fx.c5, fx.c1}
		if strings.Join(humanSHAs, ",") != strings.Join(wantHuman, ",") {
			t.Errorf("--human got %v, want %v", humanSHAs, wantHuman)
		}
	})

	t.Run("T1-F8-05_NativeGitLogPassthrough", func(t *testing.T) {
		fx := setupLogFixture(t)

		// --oneline + -n 2 with --ai
		res1 := fx.repo.GitBy("log", "--ai", "--oneline", "-n", "2")
		res1.RequireSuccess(t, "git by log --ai --oneline -n 2")
		lines1 := splitNonEmptyLines(res1.Stdout)
		if len(lines1) != 2 {
			t.Errorf("expected 2 lines for --ai --oneline -n 2, got %d:\n%s", len(lines1), res1.Stdout)
		}
		if !strings.Contains(lines1[0], "feat: multi agent") || !strings.Contains(lines1[1], "feat: auth pkce") {
			t.Errorf("unexpected --oneline -n 2 lines: %v", lines1)
		}

		// --format=%H|%s with --human
		res2 := fx.repo.GitBy("log", "--human", "--format=%H|%s")
		res2.RequireSuccess(t, "git by log --human --format=%H|%s")
		lines2 := splitNonEmptyLines(res2.Stdout)
		want2 := []string{fx.c5 + "|chore: human docs", fx.c1 + "|human: init readme"}
		if strings.Join(lines2, "\n") != strings.Join(want2, "\n") {
			t.Errorf("--human --format=%%H|%%s got %v, want %v", lines2, want2)
		}

		// --stat with --plan
		res3 := fx.repo.GitBy("log", "--plan", "openai/gpt-6.2-astra", "--stat")
		res3.RequireSuccess(t, "git by log --plan --stat")
		if !strings.Contains(res3.Stdout, "api/router.go") {
			t.Errorf("expected --stat output to include api/router.go:\n%s", res3.Stdout)
		}

		// <rev1>..<rev2> with --ai
		res4 := fx.repo.GitBy("log", "--ai", "--format=%H", fx.c1+".."+fx.c3)
		res4.RequireSuccess(t, "git by log --ai c1..c3")
		lines4 := splitNonEmptyLines(res4.Stdout)
		want4 := []string{fx.c3, fx.c2}
		if strings.Join(lines4, ",") != strings.Join(want4, ",") {
			t.Errorf("range c1..c3 with --ai got %v, want %v", lines4, want4)
		}

		// -- <path> with --ai
		res5 := fx.repo.GitBy("log", "--ai", "--format=%H", "--", "api/router.go")
		res5.RequireSuccess(t, "git by log --ai -- api/router.go")
		lines5 := splitNonEmptyLines(res5.Stdout)
		if strings.Join(lines5, ",") != fx.c2 {
			t.Errorf("-- api/router.go with --ai got %v, want [%s]", lines5, fx.c2)
		}
	})
}

func TestF8_Log_Tier2(t *testing.T) {
	t.Run("T2-F8-01_UnbornEmptyRepo", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("empty-repo")

		res := repo.GitBy("log")
		if strings.Contains(res.Combined(), "panic:") {
			t.Fatalf("git by log panicked on unborn repo:\n%s", res.Combined())
		}
		if res.ExitCode != 0 && strings.TrimSpace(res.Stderr) == "" {
			t.Errorf("non-zero exit on unborn repo must provide clear stderr message")
		}
	})

	t.Run("T2-F8-02_ConflictingAIAndHumanFlags", func(t *testing.T) {
		fx := setupLogFixture(t)

		res := fx.repo.GitBy("log", "--ai", "--human", "--format=%H")
		if strings.Contains(res.Combined(), "panic:") {
			t.Fatalf("git by log --ai --human panicked:\n%s", res.Combined())
		}
		if res.ExitCode == 0 {
			if got := splitNonEmptyLines(res.Stdout); len(got) != 0 {
				t.Errorf("--ai --human must return 0 commits if exiting 0, got %v", got)
			}
		} else if strings.TrimSpace(res.Stderr) == "" {
			t.Errorf("non-zero --ai --human must emit clear stderr error")
		}
	})

	t.Run("T2-F8-03_ZeroMatchesCleanExitZero", func(t *testing.T) {
		fx := setupLogFixture(t)

		res := fx.repo.GitBy("log", "--impl", "nonexistent/model-xyz", "--format=%H")
		res.RequireSuccess(t, "git by log with zero matching commits")
		if strings.TrimSpace(res.Stdout) != "" {
			t.Errorf("expected empty stdout for zero matches, got:\n%s", res.Stdout)
		}
	})

	t.Run("T2-F8-04_BodyParagraphAssistedByNotMatched", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.CommitHuman(t, "a.txt", "a\n", "human: first")

		// Put literal "Assisted-by: fake" in body paragraph ABOVE a blank line, not trailer block.
		msg := "docs: explain trailer format\n\nDo not match Assisted-by: fake/model when inside body prose.\n\nSigned-off-by: Alice Lovelace <alice@example.com>"
		repo.WriteFile(t, "doc.md", "doc\n")
		repo.MustGit(t, "add", "doc.md")
		repo.MustGit(t, "commit", "-m", msg)
		docSHA := repo.HeadSHA(t)

		aiRes := repo.GitBy("log", "--ai", "--format=%H")
		aiRes.RequireSuccess(t, "git by log --ai")
		if strings.Contains(aiRes.Stdout, docSHA) {
			t.Errorf("commit with Assisted-by in body paragraph was falsely classified as AI:\n%s", aiRes.Stdout)
		}

		humanRes := repo.GitBy("log", "--human", "--format=%H")
		humanRes.RequireSuccess(t, "git by log --human")
		if !strings.Contains(humanRes.Stdout, docSHA) {
			t.Errorf("commit with Assisted-by only in body paragraph should appear in --human:\n%s", humanRes.Stdout)
		}
	})

	t.Run("T2-F8-05_MissingFlagValueAndInvalidRange", func(t *testing.T) {
		fx := setupLogFixture(t)

		missingVal := fx.repo.GitBy("log", "--impl")
		missingVal.RequireFailure(t, "git by log --impl without value")
		if strings.TrimSpace(missingVal.Stderr) == "" || strings.Contains(missingVal.Combined(), "panic:") {
			t.Errorf("expected clean stderr error for missing --impl value, got exit=%d stderr=%q", missingVal.ExitCode, missingVal.Stderr)
		}

		badRange := fx.repo.GitBy("log", "nonexistent..HEAD")
		badRange.RequireFailure(t, "git by log nonexistent..HEAD")
		if strings.TrimSpace(badRange.Stderr) == "" || strings.Contains(badRange.Combined(), "panic:") {
			t.Errorf("expected clean stderr error for invalid range, got exit=%d stderr=%q", badRange.ExitCode, badRange.Stderr)
		}
	})

	t.Run("T2-F8-06_MultiImplementerMatchesSecondModel", func(t *testing.T) {
		fx := setupLogFixture(t)

		res := fx.repo.GitBy("log", "--impl", "anthropic/claude-sonnet-5.5", "--format=%H")
		res.RequireSuccess(t, "git by log --impl second model")
		if !strings.Contains(res.Stdout, fx.c4) {
			t.Errorf("expected multi-implementer commit %s when filtering by second model, got:\n%s", fx.c4, res.Stdout)
		}
	})
}

// ============================================================================
// F9: git by check [range]
// ============================================================================

func TestF9_Check_Tier1(t *testing.T) {
	t.Run("T1-F9-01_CompliantCommitsPass", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		base := repo.CommitHuman(t, "base.txt", "base\n", "human: base")

		repo.WriteFile(t, "feat.go", "package feat\n")
		repo.MustGit(t, "add", "feat.go")
		repo.MustGitBy(t, "commit",
			"--impl", "openai/gpt-6-astra",
			"--plan", "openai/gpt-6.2-astra",
			"--rev", "google/gemini-4-carbon",
			"--harness", "pi@1.0.0",
			"--tool", "go-test",
			"-m", "feat: compliant ai commit",
		)

		rangeRes := repo.GitBy("check", base+"..HEAD")
		rangeRes.RequireSuccess(t, "git by check compliant range")

		defaultRes := repo.GitBy("check")
		defaultRes.RequireSuccess(t, "git by check default range")
	})

	t.Run("T1-F9-02_AICoauthoredAndAISignedOffFail", func(t *testing.T) {
		t.Run("AI_CoAuthoredBy", func(t *testing.T) {
			env := NewTestEnv(t)
			repo := env.InitRepo("repo")
			base := repo.CommitHuman(t, "base.txt", "base\n", "init")
			badSHA := repo.CommitDated(
				t,
				"a.go",
				"package a\n",
				"feat: bad coauthor",
				"Alice Lovelace",
				"alice@example.com",
				"2026-03-01T10:00:00Z",
				"Co-authored-by: Claude <claude@anthropic.com>",
			)

			res := repo.GitBy("check", base+"..HEAD")
			res.RequireFailure(t, "git by check with AI Co-authored-by")
			out := res.Combined()
			if !strings.Contains(out, badSHA[:7]) {
				t.Errorf("expected offending SHA %s in check output:\n%s", badSHA[:7], out)
			}
			if !containsAnyFold(out, "co-authored-by") {
				t.Errorf("expected Co-authored-by violation reason in output:\n%s", out)
			}
		})

		t.Run("AI_SignedOffBy", func(t *testing.T) {
			env := NewTestEnv(t)
			repo := env.InitRepo("repo")
			base := repo.CommitHuman(t, "base.txt", "base\n", "init")
			badSHA := repo.CommitDated(
				t,
				"b.go",
				"package b\n",
				"feat: bad signoff",
				"Alice Lovelace",
				"alice@example.com",
				"2026-03-01T10:00:00Z",
				"Signed-off-by: GPT Bot <gpt@openai.com>",
			)

			res := repo.GitBy("check", base+"..HEAD")
			res.RequireFailure(t, "git by check with AI Signed-off-by")
			out := res.Combined()
			if !strings.Contains(out, badSHA[:7]) {
				t.Errorf("expected offending SHA %s in check output:\n%s", badSHA[:7], out)
			}
			if !containsAnyFold(out, "signed-off-by") {
				t.Errorf("expected Signed-off-by violation reason in output:\n%s", out)
			}
		})
	})

	t.Run("T1-F9-03_MalformedModelIDInXAgent", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		base := repo.CommitHuman(t, "base.txt", "base\n", "init")
		badSHA := repo.CommitDated(
			t,
			"badmodel.go",
			"package bad\n",
			"feat: missing provider",
			"Alice Lovelace",
			"alice@example.com",
			"2026-03-01T11:00:00Z",
			"Assisted-by: gpt-6-astra",
			"X-Agent-Implementer: gpt-6-astra",
		)

		res := repo.GitBy("check", base+"..HEAD")
		res.RequireFailure(t, "git by check with malformed X-Agent-Implementer")
		out := res.Combined()
		if !strings.Contains(out, badSHA[:7]) {
			t.Errorf("expected offending SHA %s in output:\n%s", badSHA[:7], out)
		}
		if !containsAnyFold(out, "model", "provider", "format", "invalid", "x-agent") {
			t.Errorf("expected model ID format violation message, got:\n%s", out)
		}
	})

	t.Run("T1-F9-04_XAgentAndAssistedByInconsistency", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		base := repo.CommitHuman(t, "base.txt", "base\n", "init")
		badSHA := repo.CommitDated(
			t,
			"mismatch.go",
			"package mismatch\n",
			"feat: inconsistent trailers",
			"Alice Lovelace",
			"alice@example.com",
			"2026-03-01T12:00:00Z",
			"Assisted-by: pi:claude-sonnet-5.5",
			"X-Agent-Implementer: openai/gpt-6-astra",
			"X-Agent-Harness: pi@1.0.0",
		)

		res := repo.GitBy("check", base+"..HEAD")
		res.RequireFailure(t, "git by check with mismatched Assisted-by and X-Agent-Implementer")
		out := res.Combined()
		if !strings.Contains(out, badSHA[:7]) {
			t.Errorf("expected offending SHA %s in output:\n%s", badSHA[:7], out)
		}
		if !containsAnyFold(out, "assisted-by", "x-agent", "mismatch", "inconsisten") {
			t.Errorf("expected Assisted-by vs X-Agent-* mismatch explanation, got:\n%s", out)
		}
	})

	t.Run("T1-F9-05_ExplicitRangeIgnoresOlderBadCommits", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		c1 := repo.CommitHuman(t, "c1.txt", "1\n", "init")
		_ = repo.CommitDated(
			t,
			"bad.txt",
			"bad\n",
			"bad older commit",
			"Alice Lovelace",
			"alice@example.com",
			"2026-03-01T09:00:00Z",
			"Co-authored-by: Claude <claude@anthropic.com>",
		)
		base := repo.HeadSHA(t)

		repo.WriteFile(t, "good.txt", "good\n")
		repo.MustGit(t, "add", "good.txt")
		repo.MustGitBy(t, "commit", "--impl", "openai/gpt-6-astra", "-m", "feat: good after base")

		goodRange := repo.GitBy("check", base+"..HEAD")
		goodRange.RequireSuccess(t, "git by check base..HEAD ignoring older bad commit")

		fullRange := repo.GitBy("check", c1+"..HEAD")
		fullRange.RequireFailure(t, "git by check c1..HEAD catching older bad commit")
	})

	t.Run("T1-F9-06_TeamPolicyEnforcement", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		base := repo.CommitHuman(t, "base.txt", "base\n", "init")

		helpRes := env.RunBinary(repo.Dir, nil, "", "check", "--help")
		helpRes.RequireSuccess(t, "git-by check --help")
		helpText := helpRes.Combined()

		// Determine policy config key from check --help if documented, else use canonical by.check.require-review.
		reviewKey := "by.check.require-review"
		if strings.Contains(helpText, "by.check.require-reviewer") {
			reviewKey = "by.check.require-reviewer"
		}
		repo.MustGit(t, "config", reviewKey, "true")

		// AI commit without reviewer must fail under require-review policy.
		repo.WriteFile(t, "unreviewed.go", "package u\n")
		repo.MustGit(t, "add", "unreviewed.go")
		repo.MustGitBy(t, "commit", "--impl", "openai/gpt-6-astra", "-m", "feat: unreviewed")
		unreviewedSHA := repo.HeadSHA(t)

		failRes := repo.GitBy("check", base+"..HEAD")
		failRes.RequireFailure(t, "git by check with team policy requiring review")
		if !strings.Contains(failRes.Combined(), unreviewedSHA[:7]) {
			t.Errorf("expected unreviewed SHA %s in policy failure output:\n%s", unreviewedSHA[:7], failRes.Combined())
		}

		// Reviewed AI commit inside its own range must pass.
		reviewedBase := unreviewedSHA
		repo.WriteFile(t, "reviewed.go", "package r\n")
		repo.MustGit(t, "add", "reviewed.go")
		repo.MustGitBy(t, "commit", "--impl", "openai/gpt-6-astra", "--rev", "google/gemini-4-carbon", "-m", "feat: reviewed")

		passRes := repo.GitBy("check", reviewedBase+"..HEAD")
		passRes.RequireSuccess(t, "git by check with reviewer present under policy")
	})

	t.Run("T1-F9-07_DefaultNoArgFailsOnBadHEAD", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.CommitHuman(t, "base.txt", "base\n", "human: compliant base")
		badSHA := repo.CommitDated(
			t,
			"bad_head.go",
			"package badhead\n",
			"feat: non-compliant HEAD",
			"Alice Lovelace",
			"alice@example.com",
			"2026-03-06T10:00:00Z",
			"Co-authored-by: Claude <claude@anthropic.com>",
		)

		res := repo.GitBy("check")
		res.RequireFailure(t, "git by check with no range arg on non-compliant HEAD")
		out := res.Combined()
		if !strings.Contains(out, badSHA[:7]) {
			t.Errorf("expected offending HEAD SHA %s in no-arg check output:\n%s", badSHA[:7], out)
		}
		if !containsAnyFold(out, "co-authored-by") {
			t.Errorf("expected Co-authored-by violation reason in no-arg check output:\n%s", out)
		}
	})
}

func TestF9_Check_Tier2(t *testing.T) {
	t.Run("T2-F9-01_EmptyRepoAndZeroCommitRange", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")

		unborn := repo.GitBy("check")
		if strings.Contains(unborn.Combined(), "panic:") {
			t.Fatalf("git by check panicked on unborn repo:\n%s", unborn.Combined())
		}
		if unborn.ExitCode != 0 && strings.TrimSpace(unborn.Stderr) == "" {
			t.Errorf("non-zero check on unborn repo must emit clear stderr")
		}

		repo.CommitHuman(t, "a.txt", "a\n", "init")
		zeroRange := repo.GitBy("check", "HEAD..HEAD")
		zeroRange.RequireSuccess(t, "git by check HEAD..HEAD")
	})

	t.Run("T2-F9-02_InvalidRangeFailsNonZero", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.CommitHuman(t, "a.txt", "a\n", "init")

		res := repo.GitBy("check", "badref..HEAD")
		res.RequireFailure(t, "git by check badref..HEAD")
		if strings.TrimSpace(res.Stderr) == "" {
			t.Errorf("expected clear error on stderr for invalid range")
		}
		if strings.Contains(res.Combined(), "panic:") {
			t.Errorf("check panicked on invalid range:\n%s", res.Combined())
		}
	})

	t.Run("T2-F9-03_MultipleBadCommitsReportsAllSHAs", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		base := repo.CommitHuman(t, "base.txt", "base\n", "init")

		bad1 := repo.CommitDated(
			t,
			"b1.go",
			"package b1\n",
			"feat: bad1",
			"Alice Lovelace",
			"alice@example.com",
			"2026-03-02T10:00:00Z",
			"Co-authored-by: Claude <claude@anthropic.com>",
		)
		bad2 := repo.CommitDated(
			t,
			"b2.go",
			"package b2\n",
			"feat: bad2",
			"Alice Lovelace",
			"alice@example.com",
			"2026-03-02T11:00:00Z",
			"Assisted-by: badmodel",
			"X-Agent-Implementer: badmodel",
		)

		res := repo.GitBy("check", base+"..HEAD")
		res.RequireFailure(t, "git by check with multiple bad commits")
		out := res.Combined()
		if !strings.Contains(out, bad1[:7]) {
			t.Errorf("expected first bad SHA %s in output:\n%s", bad1[:7], out)
		}
		if !strings.Contains(out, bad2[:7]) {
			t.Errorf("expected second bad SHA %s in output:\n%s", bad2[:7], out)
		}
	})

	t.Run("T2-F9-04_AllowsHumanCoauthorAndHumanSignoff", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		base := repo.CommitHuman(t, "base.txt", "base\n", "init")

		repo.CommitDated(
			t,
			"h.go",
			"package h\n",
			"feat: ai with human coauthor and signoff",
			"Alice Lovelace",
			"alice@example.com",
			"2026-03-03T10:00:00Z",
			"Signed-off-by: Alice Lovelace <alice@example.com>",
			"Co-authored-by: Bob Human <bob@company.com>",
			"Assisted-by: pi:gpt-6-astra",
			"X-Agent-Implementer: openai/gpt-6-astra",
			"X-Agent-Harness: pi@1.0.0",
		)

		res := repo.GitBy("check", base+"..HEAD")
		res.RequireSuccess(t, "git by check allowing human Co-authored-by and Signed-off-by")
	})

	t.Run("T2-F9-05_MalformedModelIDVariants", func(t *testing.T) {
		badModels := []string{
			"openai/",
			"/gpt-6",
			"openai/gpt 6",
			"claude",
		}
		for _, badModel := range badModels {
			t.Run(badModel, func(t *testing.T) {
				env := NewTestEnv(t)
				repo := env.InitRepo("repo")
				base := repo.CommitHuman(t, "base.txt", "base\n", "init")

				sha := repo.CommitDated(
					t,
					"m.go",
					"package m\n",
					"feat: malformed model",
					"Alice Lovelace",
					"alice@example.com",
					"2026-03-04T10:00:00Z",
					"X-Agent-Implementer: "+badModel,
				)

				res := repo.GitBy("check", base+"..HEAD")
				res.RequireFailure(t, "git by check rejecting "+badModel)
				if !strings.Contains(res.Combined(), sha[:7]) {
					t.Errorf("expected SHA %s in failure output for %q:\n%s", sha[:7], badModel, res.Combined())
				}
			})
		}
	})

	t.Run("T2-F9-06_AllowsLinuxKernelAssistedByOnly", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		base := repo.CommitHuman(t, "base.txt", "base\n", "init")

		repo.CommitDated(
			t,
			"lk.c",
			"void lk(void) {}\n",
			"feat: assisted-by only",
			"Alice Lovelace",
			"alice@example.com",
			"2026-03-05T10:00:00Z",
			"Assisted-by: claude-sonnet-5.5",
		)

		res := repo.GitBy("check", base+"..HEAD")
		res.RequireSuccess(t, "git by check allowing Assisted-by only")
	})
}

// ============================================================================
// F10: git by doctor
// ============================================================================

func TestF10_Doctor_Tier1(t *testing.T) {
	t.Run("T1-F10-01_HealthyRepoReportsAllSections", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.CommitHuman(t, "init.txt", "ok\n", "init")
		repo.WriteFile(t, "AGENTS.md", "# Rules\n")
		repo.MustGitBy(t, "setup", "--project", "--yes")
		repo.MustGitBy(t, "hook", "install")

		res := repo.GitBy("doctor")
		res.RequireSuccess(t, "git by doctor in healthy repo")

		out := StripANSI(res.Combined())
		if !containsAnyFold(out, "path", "git-by") {
			t.Errorf("doctor output missing PATH section:\n%s", out)
		}
		if !containsAnyFold(out, "hook", "prepare-commit-msg") {
			t.Errorf("doctor output missing hooks section:\n%s", out)
		}
		if !containsAnyFold(out, "agents.md", "rule", "template") {
			t.Errorf("doctor output missing agent rules section:\n%s", out)
		}
		if !containsAnyFold(out, "session", "by-session.json") {
			t.Errorf("doctor output missing worktree session section:\n%s", out)
		}
	})

	t.Run("T1-F10-02_DetectsHooksPathAndChaining", func(t *testing.T) {
		chainingPositiveRe := regexp.MustCompile(`(?i)(?:git-by-orig|\bchained\b)`)

		t.Run("LocalHusky", func(t *testing.T) {
			env := NewTestEnv(t)
			repo := env.InitRepo("repo")
			repo.CommitHuman(t, "init.txt", "ok\n", "init")

			repo.WriteFile(t, ".husky/prepare-commit-msg", "#!/bin/sh\necho husky-user\n")
			if err := os.Chmod(filepath.Join(repo.Dir, ".husky", "prepare-commit-msg"), 0o755); err != nil {
				t.Fatalf("chmod husky hook: %v", err)
			}
			repo.MustGit(t, "config", "core.hooksPath", ".husky")
			repo.MustGitBy(t, "hook", "install")

			res := repo.GitBy("doctor")
			res.RequireSuccess(t, "git by doctor with chained .husky hooksPath")
			out := StripANSI(res.Combined())
			if !containsAnyFold(out, "husky", ".husky") {
				t.Errorf("doctor should report Husky hooksPath:\n%s", out)
			}
			if !chainingPositiveRe.MatchString(out) {
				t.Errorf("doctor should report chained .git-by-orig hook status:\n%s", out)
			}
			if containsAnyFold(out, "not chained", "unchained", "chaining: none", "chaining: disabled", "chaining: missing", "chaining: not configured") {
				t.Errorf("doctor should not report Husky hook chaining as unchained or disabled:\n%s", out)
			}
		})

		t.Run("GlobalHooksPath", func(t *testing.T) {
			env := NewTestEnv(t)
			repo := env.InitRepo("repo")
			repo.CommitHuman(t, "init.txt", "ok\n", "init")

			globalHookPath := env.WriteHomeFile(t, ".config/git/hooks/prepare-commit-msg", "#!/bin/sh\necho global-user-hook\n")
			if err := os.Chmod(globalHookPath, 0o755); err != nil {
				t.Fatalf("chmod global hook: %v", err)
			}
			repo.MustGitBy(t, "hook", "install", "--global")

			res := repo.GitBy("doctor")
			res.RequireSuccess(t, "git by doctor with global core.hooksPath")
			out := StripANSI(res.Combined())
			if !containsAnyFold(out, "global", ".config/git/hooks") {
				t.Errorf("doctor should report global core.hooksPath:\n%s", out)
			}
			if !chainingPositiveRe.MatchString(out) {
				t.Errorf("doctor should report global hook chaining status:\n%s", out)
			}
			if containsAnyFold(out, "not chained", "unchained", "chaining: none", "chaining: disabled", "chaining: missing", "chaining: not configured") {
				t.Errorf("doctor should not report global hook chaining as unchained or disabled:\n%s", out)
			}
		})

		t.Run("LefthookChaining", func(t *testing.T) {
			env := NewTestEnv(t)
			repo := env.InitRepo("repo")
			repo.CommitHuman(t, "init.txt", "ok\n", "init")

			repo.WriteFile(t, "lefthook.yml", "prepare-commit-msg:\n  commands:\n    check:\n      run: echo lefthook-check\n")
			repo.WriteFile(t, ".git/hooks/prepare-commit-msg", "#!/bin/sh\n# lefthook\nlefthook run prepare-commit-msg \"$@\"\n")
			if err := os.Chmod(filepath.Join(repo.Dir, ".git", "hooks", "prepare-commit-msg"), 0o755); err != nil {
				t.Fatalf("chmod lefthook hook: %v", err)
			}
			repo.MustGitBy(t, "hook", "install")

			res := repo.GitBy("doctor")
			res.RequireSuccess(t, "git by doctor with chained Lefthook hook")
			out := StripANSI(res.Combined())
			if !containsAnyFold(out, "lefthook") {
				t.Errorf("doctor should report Lefthook status:\n%s", out)
			}
			if !chainingPositiveRe.MatchString(out) {
				t.Errorf("doctor should report chained Lefthook .git-by-orig status:\n%s", out)
			}
			if containsAnyFold(out, "not chained", "unchained", "chaining: none", "chaining: disabled", "chaining: missing", "chaining: not configured") {
				t.Errorf("doctor should not report Lefthook hook chaining as unchained or disabled:\n%s", out)
			}
		})
	})

	t.Run("T1-F10-03_DetectsOutdatedAndDriftedRules", func(t *testing.T) {
		t.Run("OutdatedLegacyBlock", func(t *testing.T) {
			env := NewTestEnv(t)
			repo := env.InitRepo("repo")
			repo.CommitHuman(t, "init.txt", "ok\n", "init")
			repo.WriteFile(t, "AGENTS.md", "# Project\n\n<!-- git-by:start -->\n## Legacy\nanthropic/claude-sonnet-4-5\n<!-- git-by:end -->\n")

			res := repo.GitBy("doctor")
			if strings.Contains(res.Combined(), "panic:") {
				t.Fatalf("doctor panicked on legacy rule block:\n%s", res.Combined())
			}
			out := StripANSI(res.Combined())
			if !containsAnyFold(out, "outdated", "legacy", "upgrade", "stale", "drift", "mismatch", "old") {
				t.Errorf("doctor should flag legacy unversioned rule block in AGENTS.md:\n%s", out)
			}
		})

		t.Run("DriftedManagedBlock", func(t *testing.T) {
			env := NewTestEnv(t)
			repo := env.InitRepo("repo")
			repo.CommitHuman(t, "init.txt", "ok\n", "init")
			repo.WriteFile(t, "AGENTS.md", "# Project\n")
			repo.MustGitBy(t, "setup", "--project", "--yes")

			// Mutate content inside managed block to simulate manual drift.
			current := repo.ReadFile(t, "AGENTS.md")
			drifted := strings.Replace(current, "claude-sonnet-5.5", "drifted-custom-edit", 1)
			if drifted == current {
				drifted = strings.Replace(current, "<!-- git-by:end -->", "manual drift line\n<!-- git-by:end -->", 1)
			}
			repo.WriteFile(t, "AGENTS.md", drifted)

			res := repo.GitBy("doctor")
			if strings.Contains(res.Combined(), "panic:") {
				t.Fatalf("doctor panicked on drifted rule block:\n%s", res.Combined())
			}
			out := StripANSI(res.Combined())
			if !containsAnyFold(out, "drift", "modified", "outdated", "mismatch", "stale", "differ") {
				t.Errorf("doctor should flag drifted rule block in AGENTS.md:\n%s", out)
			}
		})
	})

	t.Run("T1-F10-04_DetectsActiveWorktreeSession", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.CommitHuman(t, "init.txt", "ok\n", "init")
		repo.MustGitBy(t, "set", "impl", "anthropic/claude-sonnet-5.5", "--harness", "claude-code@1.0.0")

		res := repo.GitBy("doctor")
		res.RequireSuccess(t, "git by doctor with active session")
		out := StripANSI(res.Combined())
		if !containsAnyFold(out, "by-session.json", "session") {
			t.Errorf("doctor missing session info:\n%s", out)
		}
		if !strings.Contains(out, "claude-sonnet-5.5") {
			t.Errorf("doctor should display active staged model claude-sonnet-5.5:\n%s", out)
		}
	})

	t.Run("T1-F10-05_NoColorFlagAndEnv", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.CommitHuman(t, "init.txt", "ok\n", "init")

		flagRes := repo.GitBy("doctor", "--no-color")
		flagRes.RequireSuccess(t, "git by doctor --no-color")
		if HasANSI(flagRes.Stdout) || HasANSI(flagRes.Stderr) {
			t.Errorf("doctor --no-color emitted ANSI escapes:\n%q", flagRes.Combined())
		}

		envRes := repo.GitByEnv(map[string]string{"NO_COLOR": "1"}, "", "doctor")
		envRes.RequireSuccess(t, "NO_COLOR=1 git by doctor")
		if HasANSI(envRes.Stdout) || HasANSI(envRes.Stderr) {
			t.Errorf("NO_COLOR=1 doctor emitted ANSI escapes:\n%q", envRes.Combined())
		}
	})
}

func TestF10_Doctor_Tier2(t *testing.T) {
	t.Run("T2-F10-01_OutsideGitRepo", func(t *testing.T) {
		env := NewTestEnv(t)
		nonRepo := filepath.Join(env.Root, "not-a-repo")
		if err := os.MkdirAll(nonRepo, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", nonRepo, err)
		}

		res := env.RunGitBy(nonRepo, nil, "", "doctor")
		if res.ExitCode == -1 {
			t.Fatalf("doctor timed out outside repo")
		}
		if strings.Contains(res.Combined(), "panic:") {
			t.Fatalf("doctor panicked outside git repo:\n%s", res.Combined())
		}
		out := StripANSI(res.Combined())
		if !containsAnyFold(out, "path", "git-by") {
			t.Errorf("doctor outside repo should still report PATH check:\n%s", out)
		}
		if !containsAnyFold(out, "not a git", "outside", "no git", "not in a git") {
			t.Errorf("doctor outside repo should note non-git directory:\n%s", out)
		}
	})

	t.Run("T2-F10-02_CorruptedSessionJSON", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.CommitHuman(t, "init.txt", "ok\n", "init")

		sessPath := repo.SessionPath(t)
		if err := os.WriteFile(sessPath, []byte("{broken json"), 0o644); err != nil {
			t.Fatalf("write corrupt session: %v", err)
		}

		res := repo.GitBy("doctor")
		if strings.Contains(res.Combined(), "panic:") {
			t.Fatalf("doctor panicked on corrupted by-session.json:\n%s", res.Combined())
		}
		out := StripANSI(res.Combined())
		if !containsAnyFold(out, "corrupt", "invalid", "parse", "malformed", "error", "warn", "fail", "unmarshal") {
			t.Errorf("doctor should detect and report corrupted by-session.json:\n%s", out)
		}
	})

	t.Run("T2-F10-03_MissingFromPATH", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.CommitHuman(t, "init.txt", "ok\n", "init")

		noPathEnv := env.WithoutGitByOnPATH()
		res := noPathEnv.RunBinary(repo.Dir, nil, "", "doctor")
		if res.ExitCode == -1 {
			t.Fatalf("doctor timed out when git-by missing from PATH")
		}
		if strings.Contains(res.Combined(), "panic:") {
			t.Fatalf("doctor panicked when git-by missing from PATH:\n%s", res.Combined())
		}
		out := StripANSI(res.Combined())
		if !containsAnyFold(out, "not found", "missing", "not on", "warn", "fail", "error") {
			t.Errorf("doctor should flag git-by missing from PATH:\n%s", out)
		}
	})

	t.Run("T2-F10-04_BrokenHooksPathAndUnchainedHusky", func(t *testing.T) {
		t.Run("MissingHooksPathDir", func(t *testing.T) {
			env := NewTestEnv(t)
			repo := env.InitRepo("repo")
			repo.CommitHuman(t, "init.txt", "ok\n", "init")
			repo.MustGit(t, "config", "core.hooksPath", "./does-not-exist-hooks")

			res := repo.GitBy("doctor")
			if strings.Contains(res.Combined(), "panic:") {
				t.Fatalf("doctor panicked on missing hooksPath:\n%s", res.Combined())
			}
			out := StripANSI(res.Combined())
			if !containsAnyFold(out, "missing", "not exist", "does not exist", "not found", "broken", "invalid", "warn", "fail", "error") {
				t.Errorf("doctor should flag missing core.hooksPath directory:\n%s", out)
			}
		})

		t.Run("UnchainedHuskyHook", func(t *testing.T) {
			env := NewTestEnv(t)
			repo := env.InitRepo("repo")
			repo.CommitHuman(t, "init.txt", "ok\n", "init")
			repo.WriteFile(t, ".husky/prepare-commit-msg", "#!/bin/sh\necho only-husky\n")
			if err := os.Chmod(filepath.Join(repo.Dir, ".husky", "prepare-commit-msg"), 0o755); err != nil {
				t.Fatalf("chmod husky hook: %v", err)
			}
			repo.MustGit(t, "config", "core.hooksPath", ".husky")

			res := repo.GitBy("doctor")
			if strings.Contains(res.Combined(), "panic:") {
				t.Fatalf("doctor panicked on unchained Husky hook:\n%s", res.Combined())
			}
			out := StripANSI(res.Combined())
			if !containsAnyFold(out, "unchained", "not chained", "missing git-by", "without git-by", "unmanaged", "not invoke", "warn", "fail", "error") {
				t.Errorf("doctor should flag unchained Husky hook:\n%s", out)
			}
		})
	})

	t.Run("T2-F10-05_UnexpectedPositionalArg", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")

		res := repo.GitBy("doctor", "extra")
		res.RequireFailure(t, "git by doctor extra")
		if strings.TrimSpace(res.Stderr) == "" || strings.Contains(res.Combined(), "panic:") {
			t.Errorf("expected clean stderr error for unexpected arg, got exit=%d stderr=%q", res.ExitCode, res.Stderr)
		}
	})
}
