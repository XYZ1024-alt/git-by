//go:build e2e

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func sessionStringField(sess map[string]any, key string) string {
	if sess == nil {
		return ""
	}
	v, ok := sess[key]
	if !ok || v == nil {
		return ""
	}
	s, _ := v.(string)
	return s
}

func sessionSliceField(sess map[string]any, key string) []string {
	if sess == nil {
		return nil
	}
	v, ok := sess[key]
	if !ok || v == nil {
		return nil
	}
	raw, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func resolveUnsetToolArgs(t *testing.T, env *TestEnv, toolName string) []string {
	t.Helper()
	helpRes := env.RunBinary(env.WorkRoot, nil, "", "unset", "--help")
	if helpRes.ExitCode != 0 {
		t.Fatalf("git-by unset --help failed (exit %d):\nstdout:\n%s\nstderr:\n%s",
			helpRes.ExitCode, helpRes.Stdout, helpRes.Stderr)
	}
	helpText := helpRes.Combined()
	if regexp.MustCompile(`(^|[\s,\[|(/])--tool([\s=,\]|)/:]|$)`).MatchString(helpText) {
		return []string{"unset", "--tool", toolName}
	}
	if regexp.MustCompile(`\btool\b`).MatchString(helpText) {
		return []string{"unset", "tool", toolName}
	}
	t.Fatalf("git-by unset --help documents neither '--tool' nor 'tool' single-tool removal:\n%s", helpText)
	return nil
}

// ============================================================================
// F11: --trailers-only & git config by.author off
// ============================================================================

func TestF11_TrailersOnlyAndByAuthor_Tier1(t *testing.T) {
	t.Run("T1-F11-01_TrailersOnlyFlagPreservesAuthor", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.WriteFile(t, "f.go", "package f\n")
		repo.MustGit(t, "add", "f.go")

		res := repo.GitBy("commit", "--trailers-only", "--impl", "openai/gpt-6-astra", "--harness", "pi@1.0.0", "-m", "feat: trailers only")
		res.RequireSuccess(t, "git by commit --trailers-only")

		show := repo.CommitShow(t, "HEAD")
		if !strings.Contains(show, "Author:     Alice Lovelace <alice@example.com>") &&
			!strings.Contains(show, "Author: Alice Lovelace <alice@example.com>") {
			t.Errorf("expected untouched Author Alice Lovelace <alice@example.com>, got:\n%s", show)
		}
		if strings.Contains(show, " by gpt-6-astra") {
			t.Errorf("Author must not contain 'by gpt-6-astra' with --trailers-only:\n%s", show)
		}
		if !strings.Contains(show, "Commit:     Alice Lovelace <alice@example.com>") &&
			!strings.Contains(show, "Commit: Alice Lovelace <alice@example.com>") {
			t.Errorf("expected untouched Committer Alice Lovelace, got:\n%s", show)
		}
		for _, trailer := range []string{
			"Assisted-by: pi:gpt-6-astra",
			"X-Agent-Implementer: openai/gpt-6-astra",
			"X-Agent-Harness: pi@1.0.0",
		} {
			if !strings.Contains(show, trailer) {
				t.Errorf("missing trailer %q in commit:\n%s", trailer, show)
			}
		}
		if _, exists := repo.ReadSession(t); exists {
			t.Errorf("expected by-session.json to be cleared after successful commit")
		}
	})

	t.Run("T1-F11-02_ConfigByAuthorOffPreservesAuthor", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.MustGit(t, "config", "by.author", "off")

		repo.WriteFile(t, "a.go", "package a\n")
		repo.MustGit(t, "add", "a.go")
		res := repo.GitBy("commit", "--impl", "openai/gpt-6-astra", "--plan", "openai/gpt-6.2-astra", "-m", "feat: author off")
		res.RequireSuccess(t, "git by commit with by.author off")

		show := repo.CommitShow(t, "HEAD")
		if !strings.Contains(show, "Alice Lovelace <alice@example.com>") || strings.Contains(show, " by gpt-6-astra") {
			t.Errorf("expected untouched Author without 'by <model>' when by.author=off, got:\n%s", show)
		}
		for _, trailer := range []string{
			"Assisted-by: gpt-6-astra",
			"X-Agent-Planner: openai/gpt-6.2-astra",
			"X-Agent-Implementer: openai/gpt-6-astra",
		} {
			if !strings.Contains(show, trailer) {
				t.Errorf("missing trailer %q when by.author=off:\n%s", trailer, show)
			}
		}
	})

	t.Run("T1-F11-03_GlobalFalseLocalTrueOverride", func(t *testing.T) {
		env := NewTestEnv(t)
		env.RunGit(env.WorkRoot, nil, "", "config", "--global", "by.author", "false").RequireSuccess(t, "set global by.author false")

		repo1 := env.InitRepo("repo1")
		repo1.WriteFile(t, "r1.go", "package r1\n")
		repo1.MustGit(t, "add", "r1.go")
		repo1.MustGitBy(t, "commit", "--impl", "anthropic/claude-sonnet-5.5", "-m", "feat: inherits global false")

		show1 := repo1.CommitShow(t, "HEAD")
		if strings.Contains(show1, " by claude-sonnet-5.5") {
			t.Errorf("repo1 should inherit global by.author=false, got:\n%s", show1)
		}
		if !strings.Contains(show1, "Assisted-by: claude-sonnet-5.5") {
			t.Errorf("repo1 missing Assisted-by trailer:\n%s", show1)
		}

		repo2 := env.InitRepo("repo2")
		repo2.MustGit(t, "config", "by.author", "true")
		repo2.WriteFile(t, "r2.go", "package r2\n")
		repo2.MustGit(t, "add", "r2.go")
		repo2.MustGitBy(t, "commit", "--impl", "anthropic/claude-sonnet-5.5", "-m", "feat: local true override")

		show2 := repo2.CommitShow(t, "HEAD")
		if !strings.Contains(show2, "Alice Lovelace by claude-sonnet-5.5 <alice@example.com>") {
			t.Errorf("repo2 with local by.author=true should append 'by claude-sonnet-5.5', got:\n%s", show2)
		}
	})

	t.Run("T1-F11-04_StatusPreviewsUntouchedAuthor", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.MustGit(t, "config", "by.author", "off")
		repo.MustGitBy(t, "set", "impl", "openai/gpt-6-astra", "--harness", "pi@1.0.0")

		res := repo.GitBy("status", "--no-color")
		res.RequireSuccess(t, "git by status --no-color with by.author off")

		clean := StripANSI(res.Stdout)
		authorLine := findOutputLineContaining(t, clean, "Git Author")
		if !strings.Contains(authorLine, "Alice Lovelace <alice@example.com>") {
			t.Errorf("expected untouched Git Author in status preview, got: %q", authorLine)
		}
		if strings.Contains(authorLine, " by gpt-6-astra") {
			t.Errorf("status Git Author preview must not contain 'by gpt-6-astra' when by.author=off: %q", authorLine)
		}
		if !strings.Contains(clean, "Assisted-by: pi:gpt-6-astra") || !strings.Contains(clean, "X-Agent-Implementer: openai/gpt-6-astra") {
			t.Errorf("status missing trailers preview when by.author=off:\n%s", clean)
		}
	})

	t.Run("T1-F11-05_TrailersOnlyAmendNoEdit", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.WriteFile(t, "a.go", "package a\n")
		repo.MustGit(t, "add", "a.go")
		repo.MustGitBy(t, "commit", "--impl", "openai/gpt-6-astra", "-m", "feat: initial")

		initialShow := repo.CommitShow(t, "HEAD")
		if !strings.Contains(initialShow, "Alice Lovelace by gpt-6-astra") {
			t.Fatalf("precondition failed: initial commit should have 'by gpt-6-astra':\n%s", initialShow)
		}

		res := repo.GitBy("commit", "--trailers-only", "--amend", "--no-edit", "--impl", "anthropic/claude-sonnet-5.5")
		res.RequireSuccess(t, "git by commit --trailers-only --amend --no-edit")

		amendedShow := repo.CommitShow(t, "HEAD")
		if strings.Contains(amendedShow, " by gpt-6-astra") || strings.Contains(amendedShow, " by claude-sonnet-5.5") {
			t.Errorf("amended commit with --trailers-only must not have 'by <model>' in Author:\n%s", amendedShow)
		}
		if !strings.Contains(amendedShow, "Alice Lovelace <alice@example.com>") {
			t.Errorf("amended commit missing clean human Author:\n%s", amendedShow)
		}
		if !strings.Contains(amendedShow, "Assisted-by: claude-sonnet-5.5") ||
			!strings.Contains(amendedShow, "X-Agent-Implementer: anthropic/claude-sonnet-5.5") {
			t.Errorf("amended commit missing updated trailers:\n%s", amendedShow)
		}
	})
}

func TestF11_TrailersOnlyAndByAuthor_Tier2(t *testing.T) {
	t.Run("T2-F11-01_TrailersOnlyWithClearTrailersFails", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.WriteFile(t, "a.go", "package a\n")
		repo.MustGit(t, "add", "a.go")

		res := repo.GitBy("commit", "--trailers-only", "--clear-trailers", "-m", "bad combo")
		res.RequireFailure(t, "commit --trailers-only --clear-trailers")
		if strings.TrimSpace(res.Stderr) == "" || strings.Contains(res.Combined(), "panic:") {
			t.Errorf("expected clean stderr error for conflicting flags, got exit=%d stderr=%q", res.ExitCode, res.Stderr)
		}
	})

	t.Run("T2-F11-02_InvalidByAuthorConfigFails", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.MustGit(t, "config", "by.author", "maybe")

		statusRes := repo.GitBy("status")
		statusRes.RequireFailure(t, "status with invalid by.author=maybe")
		if strings.TrimSpace(statusRes.Stderr) == "" || strings.Contains(statusRes.Combined(), "panic:") {
			t.Errorf("status should emit clean stderr error on invalid bool config, got stderr=%q", statusRes.Stderr)
		}

		repo.WriteFile(t, "a.go", "package a\n")
		repo.MustGit(t, "add", "a.go")
		commitRes := repo.GitBy("commit", "--impl", "openai/gpt-6-astra", "-m", "feat: bad config")
		commitRes.RequireFailure(t, "commit with invalid by.author=maybe")
		if strings.TrimSpace(commitRes.Stderr) == "" || strings.Contains(commitRes.Combined(), "panic:") {
			t.Errorf("commit should emit clean stderr error on invalid bool config, got stderr=%q", commitRes.Stderr)
		}
	})

	t.Run("T2-F11-03_TrailersOnlyCustomAuthorUntouched", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.WriteFile(t, "c.go", "package c\n")
		repo.MustGit(t, "add", "c.go")

		res := repo.GitBy("commit", "--trailers-only", "--impl", "openai/gpt-6-astra", "--author", "Custom Human <c@example.com>", "-m", "feat: custom")
		res.RequireSuccess(t, "commit --trailers-only --author Custom Human")

		show := repo.CommitShow(t, "HEAD")
		if !strings.Contains(show, "Custom Human <c@example.com>") {
			t.Errorf("expected Custom Human <c@example.com> in Author:\n%s", show)
		}
		if strings.Contains(show, " by gpt-6-astra") {
			t.Errorf("Author must not get 'by gpt-6-astra' suffix:\n%s", show)
		}
		if !strings.Contains(show, "Assisted-by: gpt-6-astra") {
			t.Errorf("expected Assisted-by trailer:\n%s", show)
		}
	})

	t.Run("T2-F11-04_MessageAndDoubleDashNotEaten", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.WriteFile(t, "m.go", "package m\n")
		repo.MustGit(t, "add", "m.go")

		// Passing "--trailers-only" as the value to -m must NOT enable --trailers-only mode.
		res := repo.GitBy("commit", "--impl", "openai/gpt-6-astra", "-m", "--trailers-only")
		res.RequireSuccess(t, "commit -m --trailers-only")

		show := repo.CommitShow(t, "HEAD")
		if !strings.Contains(show, "Alice Lovelace by gpt-6-astra <alice@example.com>") {
			t.Errorf("-m '--trailers-only' should not activate --trailers-only flag:\n%s", show)
		}
		subject := strings.TrimSpace(repo.MustGit(t, "log", "-1", "--format=%s"))
		if subject != "--trailers-only" {
			t.Errorf("expected literal commit subject '--trailers-only', got %q", subject)
		}

		// Pathspec after "--" named "--trailers-only.txt" must pass verbatim to git commit.
		repo.WriteFile(t, "--trailers-only.txt", "pathspec test\n")
		repo.MustGit(t, "add", "--", "--trailers-only.txt")
		res2 := repo.GitBy("commit", "--impl", "anthropic/claude-sonnet-5.5", "-m", "feat: pathspec after double dash", "--", "--trailers-only.txt")
		res2.RequireSuccess(t, "commit -- --trailers-only.txt")

		show2 := repo.CommitShow(t, "HEAD")
		if !strings.Contains(show2, "Alice Lovelace by claude-sonnet-5.5 <alice@example.com>") {
			t.Errorf("pathspec '-- --trailers-only.txt' should not activate --trailers-only:\n%s", show2)
		}
	})

	t.Run("T2-F11-05_TrailersOnlyWithNoAIRolesCleanHumanCommit", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.WriteFile(t, "human.go", "package human\n")
		repo.MustGit(t, "add", "human.go")

		res := repo.GitBy("commit", "--trailers-only", "-m", "chore: pure human commit")
		res.RequireSuccess(t, "commit --trailers-only with no AI roles")

		show := repo.CommitShow(t, "HEAD")
		if !strings.Contains(show, "Alice Lovelace <alice@example.com>") || strings.Contains(show, " by ") {
			t.Errorf("expected normal human Author:\n%s", show)
		}
		if containsAnyFold(show, "Assisted-by:", "X-Agent-") {
			t.Errorf("expected zero AI trailers when no AI roles staged/passed:\n%s", show)
		}
	})
}

// ============================================================================
// F12: git by unset <role>
// ============================================================================

func TestF12_Unset_Tier1(t *testing.T) {
	t.Run("T1-F12-01_UnsetPlanLeavesOthersIntact", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.MustGitBy(t, "set", "orch", "anthropic/claude-opus-5.5", "--harness", "pi@1.0.0")
		repo.MustGitBy(t, "set", "plan", "openai/gpt-6.2-astra")
		repo.MustGitBy(t, "set", "impl", "openai/gpt-6-astra", "--tool", "go-test")
		repo.MustGitBy(t, "set", "rev", "google/gemini-4-carbon")

		repo.MustGitBy(t, "unset", "plan")

		sess, exists := repo.ReadSession(t)
		if !exists {
			t.Fatalf("expected by-session.json to remain for other staged roles")
		}
		if got := sessionStringField(sess, "planner"); got != "" {
			t.Errorf("expected planner cleared, got %q", got)
		}
		if got := sessionStringField(sess, "orchestrator"); got != "anthropic/claude-opus-5.5" {
			t.Errorf("expected orchestrator preserved, got %q", got)
		}
		if got := sessionStringField(sess, "reviewer"); got != "google/gemini-4-carbon" {
			t.Errorf("expected reviewer preserved, got %q", got)
		}
		if got := sessionSliceField(sess, "implementers"); strings.Join(got, ",") != "openai/gpt-6-astra" {
			t.Errorf("expected implementers preserved, got %v", got)
		}

		status := repo.MustGitBy(t, "status", "--no-color")
		if strings.Contains(status, "X-Agent-Planner") {
			t.Errorf("status should not show X-Agent-Planner after unset plan:\n%s", status)
		}
	})

	t.Run("T1-F12-02_UnsetImplAliases", func(t *testing.T) {
		for _, alias := range []string{"impl", "implementer", "code"} {
			t.Run(alias, func(t *testing.T) {
				env := NewTestEnv(t)
				repo := env.InitRepo("repo")
				repo.MustGitBy(t, "set", "plan", "openai/gpt-6.2-astra")
				repo.MustGitBy(t, "set", "impl", "openai/gpt-6-astra,anthropic/claude-sonnet-5.5", "--harness", "pi@1.0.0", "--tool", "go-test")

				repo.MustGitBy(t, "unset", alias)

				sess, exists := repo.ReadSession(t)
				if !exists {
					t.Fatalf("expected session to remain for planner/harness/tools")
				}
				if got := sessionSliceField(sess, "implementers"); len(got) != 0 {
					t.Errorf("unset %s did not clear implementers: %v", alias, got)
				}
				if got := sessionStringField(sess, "planner"); got != "openai/gpt-6.2-astra" {
					t.Errorf("unset %s altered planner: %q", alias, got)
				}
				if got := sessionStringField(sess, "harness"); got != "pi@1.0.0" {
					t.Errorf("unset %s altered harness: %q", alias, got)
				}
				if got := sessionSliceField(sess, "tools"); strings.Join(got, ",") != "go-test" {
					t.Errorf("unset %s altered tools: %v", alias, got)
				}
			})
		}
	})

	t.Run("T1-F12-03_UnsetScalarRoles", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.MustGitBy(t, "set", "orch", "anthropic/claude-opus-5.5")
		repo.MustGitBy(t, "set", "plan", "openai/gpt-6.2-astra")
		repo.MustGitBy(t, "set", "rev", "google/gemini-4-carbon")
		repo.MustGitBy(t, "set", "commit", "openai/gpt-6-astra")

		repo.MustGitBy(t, "unset", "orch")
		sess, _ := repo.ReadSession(t)
		if sessionStringField(sess, "orchestrator") != "" {
			t.Errorf("expected orchestrator cleared")
		}
		if sessionStringField(sess, "reviewer") != "google/gemini-4-carbon" || sessionStringField(sess, "committer") != "openai/gpt-6-astra" {
			t.Errorf("unset orch altered other roles: %v", sess)
		}

		repo.MustGitBy(t, "unset", "rev")
		sess, _ = repo.ReadSession(t)
		if sessionStringField(sess, "reviewer") != "" {
			t.Errorf("expected reviewer cleared")
		}
		if sessionStringField(sess, "committer") != "openai/gpt-6-astra" {
			t.Errorf("unset rev altered committer: %v", sess)
		}

		repo.MustGitBy(t, "unset", "commit")
		sess, _ = repo.ReadSession(t)
		if sessionStringField(sess, "committer") != "" {
			t.Errorf("expected committer cleared")
		}
		if sessionStringField(sess, "planner") != "openai/gpt-6.2-astra" {
			t.Errorf("unset commit altered planner: %v", sess)
		}
	})

	t.Run("T1-F12-04_UnsetHarness", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.MustGitBy(t, "set", "impl", "openai/gpt-6-astra", "--harness", "pi@1.0.0", "--tool", "go-test")

		repo.MustGitBy(t, "unset", "harness")

		sess, exists := repo.ReadSession(t)
		if !exists {
			t.Fatalf("expected session to remain for impl and tools")
		}
		if sessionStringField(sess, "harness") != "" {
			t.Errorf("expected harness cleared, got %q", sessionStringField(sess, "harness"))
		}
		if got := sessionSliceField(sess, "implementers"); strings.Join(got, ",") != "openai/gpt-6-astra" {
			t.Errorf("expected implementers preserved, got %v", got)
		}

		status := repo.MustGitBy(t, "status", "--no-color")
		if strings.Contains(status, "X-Agent-Harness") || strings.Contains(status, "pi:gpt-6-astra") {
			t.Errorf("status still shows harness after unset harness:\n%s", status)
		}
		if !strings.Contains(status, "Assisted-by: gpt-6-astra [go-test]") {
			t.Errorf("expected Assisted-by without harness prefix, got:\n%s", status)
		}
	})

	t.Run("T1-F12-05_UnsetSingleToolAndEmptySessionCleanup", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.MustGitBy(t, "set", "impl", "openai/gpt-6-astra", "--tool", "go-test", "--tool", "golangci-lint")

		args1 := resolveUnsetToolArgs(t, env, "go-test")
		repo.MustGitBy(t, args1...)

		sess, exists := repo.ReadSession(t)
		if !exists {
			t.Fatalf("expected session file to exist while impl and golangci-lint remain")
		}
		if got := sessionSliceField(sess, "tools"); strings.Join(got, ",") != "golangci-lint" {
			t.Errorf("expected tools=[golangci-lint] after removing go-test, got %v", got)
		}
		if got := sessionSliceField(sess, "implementers"); strings.Join(got, ",") != "openai/gpt-6-astra" {
			t.Errorf("expected implementers preserved, got %v", got)
		}

		// Remove remaining fields and verify empty by-session.json is removed.
		repo.MustGitBy(t, "unset", "impl")
		args2 := resolveUnsetToolArgs(t, env, "golangci-lint")
		repo.MustGitBy(t, args2...)

		if _, stillExists := repo.ReadSession(t); stillExists {
			t.Errorf("expected by-session.json to be deleted/cleaned after unsetting last remaining field")
		}
	})
}

func TestF12_Unset_Tier2(t *testing.T) {
	t.Run("T2-F12-01_MissingArgFails", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")

		res := repo.GitBy("unset")
		res.RequireFailure(t, "git by unset without args")
		if strings.TrimSpace(res.Stderr) == "" || strings.Contains(res.Combined(), "panic:") {
			t.Errorf("expected clean stderr usage error, got exit=%d stderr=%q", res.ExitCode, res.Stderr)
		}
	})

	t.Run("T2-F12-02_UnknownRoleFails", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")

		res := repo.GitBy("unset", "invalidrole")
		res.RequireFailure(t, "git by unset invalidrole")
		if strings.TrimSpace(res.Stderr) == "" || strings.Contains(res.Combined(), "panic:") {
			t.Errorf("expected clean stderr error for unknown role, got exit=%d stderr=%q", res.ExitCode, res.Stderr)
		}
	})

	t.Run("T2-F12-03_AbsentSessionGracefulNoCreate", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		if _, exists := repo.ReadSession(t); exists {
			t.Fatalf("precondition failed: by-session.json should not exist")
		}

		res := repo.GitBy("unset", "plan")
		res.RequireSuccess(t, "git by unset plan when by-session.json absent")
		if _, exists := repo.ReadSession(t); exists {
			t.Errorf("unset on absent session must not create by-session.json")
		}
	})

	t.Run("T2-F12-04_UnsetAbsentToolPreservesOthers", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.MustGitBy(t, "set", "impl", "openai/gpt-6-astra", "--tool", "go-test")

		args := resolveUnsetToolArgs(t, env, "nonexistent-tool")
		res := repo.GitBy(args...)
		res.RequireSuccess(t, "git by unset absent tool")

		sess, exists := repo.ReadSession(t)
		if !exists {
			t.Fatalf("expected session to remain")
		}
		if got := sessionSliceField(sess, "tools"); strings.Join(got, ",") != "go-test" {
			t.Errorf("expected tools=[go-test] untouched, got %v", got)
		}
	})

	t.Run("T2-F12-05_CorruptedSessionAndOutsideRepoFailCleanly", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		if err := os.WriteFile(repo.SessionPath(t), []byte("{corrupted"), 0o644); err != nil {
			t.Fatalf("write corrupt session: %v", err)
		}

		corruptRes := repo.GitBy("unset", "plan")
		corruptRes.RequireFailure(t, "git by unset on corrupted by-session.json")
		if strings.TrimSpace(corruptRes.Stderr) == "" || strings.Contains(corruptRes.Combined(), "panic:") {
			t.Errorf("expected clean stderr error on corrupted session, got stderr=%q", corruptRes.Stderr)
		}

		nonRepo := filepath.Join(env.Root, "not-a-repo")
		if err := os.MkdirAll(nonRepo, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", nonRepo, err)
		}
		outsideRes := env.RunGitBy(nonRepo, nil, "", "unset", "plan")
		outsideRes.RequireFailure(t, "git by unset outside git repo")
		if strings.TrimSpace(outsideRes.Stderr) == "" || strings.Contains(outsideRes.Combined(), "panic:") {
			t.Errorf("expected clean stderr error outside git repo, got stderr=%q", outsideRes.Stderr)
		}
	})

	t.Run("T2-F12-06_CaseInsensitiveAliases", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.MustGitBy(t, "set", "orch", "anthropic/claude-opus-5.5")
		repo.MustGitBy(t, "set", "plan", "openai/gpt-6.2-astra")
		repo.MustGitBy(t, "set", "impl", "openai/gpt-6-astra")

		repo.MustGitBy(t, "unset", "IMPL")
		repo.MustGitBy(t, "unset", "Orch")
		repo.MustGitBy(t, "unset", "Plan")

		if _, exists := repo.ReadSession(t); exists {
			t.Errorf("expected by-session.json cleared after case-insensitive unset of all roles")
		}
	})
}

// ============================================================================
// F13: git by completion bash|zsh|fish|powershell
// ============================================================================

var completionExpectedSubcommands = []string{
	"set", "unset", "status", "clear", "commit",
	"blame", "log", "check", "doctor", "stats",
	"setup", "completion",
}

func assertCompletionScriptInvariants(t *testing.T, shell, script string) {
	t.Helper()
	if strings.TrimSpace(script) == "" {
		t.Fatalf("%s completion script is empty", shell)
	}
	if strings.Contains(strings.ToLower(script), "mcp") {
		t.Errorf("%s completion script contains forbidden 'mcp' reference:\n%s", shell, script)
	}
	for _, sub := range completionExpectedSubcommands {
		if !strings.Contains(script, sub) {
			t.Errorf("%s completion script missing subcommand %q", shell, sub)
		}
	}
	for _, removed := range []string{"harness-hook", "init-skill", "--with-hooks", "--agent"} {
		if strings.Contains(script, removed) {
			t.Errorf("%s completion script still contains removed token %q", shell, removed)
		}
	}
	for _, role := range []string{"orch", "plan", "impl", "rev", "commit"} {
		if !strings.Contains(script, role) {
			t.Errorf("%s completion script missing role alias %q", shell, role)
		}
	}
	for _, setupFlag := range []string{"no-path", "system", "uninstall", "dry-run"} {
		if !strings.Contains(script, setupFlag) {
			t.Errorf("%s completion script missing setup flag %q", shell, setupFlag)
		}
	}
}

func TestF13_Completion_Tier1(t *testing.T) {
	scripts := make(map[string]string)

	t.Run("T1-F13-01_Bash", func(t *testing.T) {
		env := NewTestEnv(t)
		res := env.RunGitBy(env.WorkRoot, nil, "", "completion", "bash")
		res.RequireSuccess(t, "git by completion bash")

		scripts["bash"] = res.Stdout
		assertCompletionScriptInvariants(t, "bash", res.Stdout)
		if !strings.Contains(res.Stdout, "complete") || !strings.Contains(res.Stdout, "COMPREPLY") {
			t.Errorf("bash completion missing expected bash idioms (complete/COMPREPLY):\n%s", res.Stdout)
		}
	})

	t.Run("T1-F13-02_Zsh", func(t *testing.T) {
		env := NewTestEnv(t)
		res := env.RunGitBy(env.WorkRoot, nil, "", "completion", "zsh")
		res.RequireSuccess(t, "git by completion zsh")

		scripts["zsh"] = res.Stdout
		assertCompletionScriptInvariants(t, "zsh", res.Stdout)
		if !strings.Contains(res.Stdout, "#compdef") && !strings.Contains(res.Stdout, "compdef") {
			t.Errorf("zsh completion missing #compdef / compdef directive:\n%s", res.Stdout)
		}
		if !strings.Contains(res.Stdout, "_arguments") && !strings.Contains(res.Stdout, "_describe") {
			t.Errorf("zsh completion missing _arguments / _describe idiom:\n%s", res.Stdout)
		}
	})

	t.Run("T1-F13-03_Fish", func(t *testing.T) {
		env := NewTestEnv(t)
		res := env.RunGitBy(env.WorkRoot, nil, "", "completion", "fish")
		res.RequireSuccess(t, "git by completion fish")

		scripts["fish"] = res.Stdout
		assertCompletionScriptInvariants(t, "fish", res.Stdout)
		if !strings.Contains(res.Stdout, "complete -c") {
			t.Errorf("fish completion missing 'complete -c' idiom:\n%s", res.Stdout)
		}
	})

	t.Run("T1-F13-04_PowerShell", func(t *testing.T) {
		env := NewTestEnv(t)
		res := env.RunGitBy(env.WorkRoot, nil, "", "completion", "powershell")
		res.RequireSuccess(t, "git by completion powershell")

		scripts["powershell"] = res.Stdout
		assertCompletionScriptInvariants(t, "powershell", res.Stdout)
		if !strings.Contains(res.Stdout, "Register-ArgumentCompleter") {
			t.Errorf("powershell completion missing 'Register-ArgumentCompleter' idiom:\n%s", res.Stdout)
		}
	})

	t.Run("T1-F13-05_OptionalHostShellSyntaxCheck", func(t *testing.T) {
		env := NewTestEnv(t)

		// Fetch fresh scripts if run directly via -run TestF13_Completion_Tier1/T1-F13-05.
		for _, sh := range []string{"bash", "zsh", "fish", "powershell"} {
			if scripts[sh] == "" {
				res := env.RunGitBy(env.WorkRoot, nil, "", "completion", sh)
				res.RequireSuccess(t, "git by completion "+sh)
				scripts[sh] = res.Stdout
				assertCompletionScriptInvariants(t, sh, res.Stdout)
			}
		}

		bashExe := ""
		if runtime.GOOS == "windows" {
			if gitExe, err := exec.LookPath("git"); err == nil {
				gitRoot := filepath.Dir(filepath.Dir(gitExe))
				for _, cand := range []string{
					filepath.Join(gitRoot, "bin", "bash.exe"),
					filepath.Join(gitRoot, "usr", "bin", "bash.exe"),
				} {
					if info, statErr := os.Stat(cand); statErr == nil && !info.IsDir() {
						bashExe = cand
						break
					}
				}
			}
		} else if p, err := exec.LookPath("bash"); err == nil {
			bashExe = p
		}
		if bashExe != "" {
			p := filepath.Join(env.Root, "comp.bash")
			if err := os.WriteFile(p, []byte(NormalizeNewlines(scripts["bash"])), 0o644); err != nil {
				t.Fatalf("write bash completion: %v", err)
			}
			if out, err := exec.Command(bashExe, "-n", p).CombinedOutput(); err != nil {
				t.Errorf("bash -n syntax check failed (%s): %v\n%s", bashExe, err, string(out))
			}
		}

		if zshExe, err := exec.LookPath("zsh"); err == nil {
			p := filepath.Join(env.Root, "comp.zsh")
			if err := os.WriteFile(p, []byte(scripts["zsh"]), 0o644); err != nil {
				t.Fatalf("write zsh completion: %v", err)
			}
			if out, err := exec.Command(zshExe, "-n", p).CombinedOutput(); err != nil {
				t.Errorf("zsh -n syntax check failed: %v\n%s", err, string(out))
			}
		}

		if fishExe, err := exec.LookPath("fish"); err == nil {
			p := filepath.Join(env.Root, "comp.fish")
			if err := os.WriteFile(p, []byte(scripts["fish"]), 0o644); err != nil {
				t.Fatalf("write fish completion: %v", err)
			}
			if out, err := exec.Command(fishExe, "-n", p).CombinedOutput(); err != nil {
				t.Errorf("fish -n syntax check failed: %v\n%s", err, string(out))
			}
		}

		pwshExe, err := exec.LookPath("pwsh")
		if err != nil {
			pwshExe, err = exec.LookPath("powershell")
		}
		if err == nil {
			p := filepath.Join(env.Root, "comp.ps1")
			if err := os.WriteFile(p, []byte(scripts["powershell"]), 0o644); err != nil {
				t.Fatalf("write powershell completion: %v", err)
			}
			parseCmd := `$errs = $null; [void][System.Management.Automation.Language.Parser]::ParseFile('` +
				strings.ReplaceAll(p, "'", "''") + `', [ref]$null, [ref]$errs); if ($errs.Count -gt 0) { $errs | ForEach-Object { Write-Error $_.Message }; exit 1 }`
			if out, err := exec.Command(pwshExe, "-NoProfile", "-NonInteractive", "-Command", parseCmd).CombinedOutput(); err != nil {
				t.Errorf("PowerShell AST syntax check failed: %v\n%s", err, string(out))
			}
		}
	})
}

func TestF13_Completion_Tier2(t *testing.T) {
	t.Run("T2-F13-01_MissingShellArg", func(t *testing.T) {
		env := NewTestEnv(t)
		res := env.RunGitBy(env.WorkRoot, nil, "", "completion")
		res.RequireFailure(t, "git by completion without shell arg")
		if strings.TrimSpace(res.Stderr) == "" || strings.Contains(res.Combined(), "panic:") {
			t.Errorf("expected clean stderr usage error, got exit=%d stderr=%q", res.ExitCode, res.Stderr)
		}
	})

	t.Run("T2-F13-02_UnsupportedShellTcsh", func(t *testing.T) {
		env := NewTestEnv(t)
		res := env.RunGitBy(env.WorkRoot, nil, "", "completion", "tcsh")
		res.RequireFailure(t, "git by completion tcsh")
		if strings.TrimSpace(res.Stderr) == "" || strings.Contains(res.Combined(), "panic:") {
			t.Errorf("expected clean stderr error for tcsh, got stderr=%q", res.Stderr)
		}
		if !containsAnyFold(res.Stderr, "bash", "zsh", "fish", "powershell") {
			t.Errorf("expected supported shells listed in error output, got:\n%s", res.Stderr)
		}
	})

	t.Run("T2-F13-03_ExtraPositionalArg", func(t *testing.T) {
		env := NewTestEnv(t)
		res := env.RunGitBy(env.WorkRoot, nil, "", "completion", "bash", "extra")
		res.RequireFailure(t, "git by completion bash extra")
		if strings.TrimSpace(res.Stderr) == "" || strings.Contains(res.Combined(), "panic:") {
			t.Errorf("expected clean stderr error for extra arg, got stderr=%q", res.Stderr)
		}
	})

	t.Run("T2-F13-04_WorksOutsideGitRepo", func(t *testing.T) {
		env := NewTestEnv(t)
		nonRepo := filepath.Join(env.Root, "outside-repo")
		if err := os.MkdirAll(nonRepo, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", nonRepo, err)
		}

		res := env.RunGitBy(nonRepo, nil, "", "completion", "bash")
		res.RequireSuccess(t, "git by completion bash outside git repo")
		if strings.TrimSpace(res.Stdout) == "" {
			t.Errorf("expected non-empty completion output outside git repo")
		}
	})

	t.Run("T2-F13-05_HelpAndShellVariantsConsistent", func(t *testing.T) {
		env := NewTestEnv(t)

		helpRes := env.RunBinary(env.WorkRoot, nil, "", "completion", "--help")
		helpRes.RequireSuccess(t, "git-by completion --help")
		for _, sh := range []string{"bash", "zsh", "fish", "powershell"} {
			if !strings.Contains(strings.ToLower(helpRes.Combined()), sh) {
				t.Errorf("completion --help missing supported shell %q:\n%s", sh, helpRes.Combined())
			}
		}

		for _, variant := range []string{"BASH", "PowerShell", "pwsh"} {
			res := env.RunGitBy(env.WorkRoot, nil, "", "completion", variant)
			if strings.Contains(res.Combined(), "panic:") {
				t.Fatalf("completion %q panicked:\n%s", variant, res.Combined())
			}
			if res.ExitCode == 0 {
				if strings.TrimSpace(res.Stdout) == "" {
					t.Errorf("completion %q exited 0 with empty stdout", variant)
				}
			} else if strings.TrimSpace(res.Stderr) == "" {
				t.Errorf("completion %q exited %d without stderr error", variant, res.ExitCode)
			}
		}
	})
}
