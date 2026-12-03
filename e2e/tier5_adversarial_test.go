//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestTier5_CheckFlagInjectionBlocked(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("repo")

	repo.CommitDated(t, "a.txt", "1\n", "bad: ai co-author", "Alice Lovelace", "alice@example.com", "2026-02-01T10:00:00Z",
		"Co-authored-by: Claude <noreply@anthropic.com>")

	pwned := filepath.Join(env.Root, "pwned_check.txt")
	for _, args := range [][]string{
		{"check", "--", "--output=" + pwned},
		{"check", "--", "--since=2099-01-01"},
		{"check", "--", "-n1"},
		{"check", "--", "-"},
	} {
		res := repo.GitBy(args...)
		res.RequireFailure(t, "git by "+strings.Join(args, " "))
		if strings.TrimSpace(res.Stderr) == "" {
			t.Errorf("git by %v expected non-empty stderr", args)
		}
		if _, err := os.Stat(pwned); !os.IsNotExist(err) {
			t.Fatalf("git by %v unexpectedly wrote file %s", args, pwned)
		}
	}
}

func TestTier5_ShimTargetIsolationAndFailOpen(t *testing.T) {
	t.Run("prefix_cd_and_git_dir_target_subrepo_without_parent_pollution", func(t *testing.T) {
		env := NewTestEnv(t)
		shimDir, _ := env.InstallShim(t)
		shimEnv := env.WithShimFirstPATH(shimDir)

		mainRepo := shimEnv.InitRepo("main-repo")
		mainRepo.CommitHuman(t, "root.txt", "root\n", "chore: root")
		mainRepo.MustGitBy(t, "set", "impl", "openai/gpt-6-astra")

		subDir := filepath.Join(mainRepo.Dir, "sub-repo")
		if err := os.MkdirAll(subDir, 0o755); err != nil {
			t.Fatal(err)
		}
		subRepo := &TestRepo{Dir: subDir, Env: shimEnv}
		subRepo.MustGit(t, "init", "-b", "main")
		subRepo.MustGit(t, "config", "user.name", "Alice Lovelace")
		subRepo.MustGit(t, "config", "user.email", "alice@example.com")
		subRepo.WriteFile(t, "sub.txt", "sub\n")
		subRepo.MustGit(t, "add", "sub.txt")

		// Run `git -C sub-repo commit` from enclosing mainRepo under Claude env:
		// sub-repo must get Claude attribution, while mainRepo's staged session remains untouched!
		shimEnv.RunGit(mainRepo.Dir, map[string]string{
			"CLAUDECODE":      "1",
			"ANTHROPIC_MODEL": "anthropic/claude-sonnet-5.5",
		}, "", "-C", "sub-repo", "commit", "-m", "feat: sub via -C").RequireSuccess(t, "git -C sub-repo commit")

		subShow := subRepo.CommitShow(t, "HEAD")
		if !strings.Contains(subShow, "X-Agent-Implementer: anthropic/claude-sonnet-5.5") || strings.Contains(subShow, "gpt-6-astra") {
			t.Fatalf("sub-repo commit contaminated by parent session:\n%s", subShow)
		}
		mainSess, ok := mainRepo.ReadSession(t)
		if !ok {
			t.Fatalf("main-repo session was unexpectedly cleared by -C sub-repo commit")
		}
		if impls := w4SliceStrings(mainSess, "implementers"); len(impls) != 1 || impls[0] != "openai/gpt-6-astra" {
			t.Fatalf("main-repo session mutated: %v", mainSess)
		}

		// Explicit --git-dir + --work-tree from non-git WorkRoot targets subRepo accurately.
		subRepo.WriteFile(t, "sub2.txt", "sub2\n")
		subRepo.MustGit(t, "add", "sub2.txt")
		shimEnv.RunGit(env.WorkRoot, map[string]string{
			"ANTIGRAVITY_AGENT": "1",
		}, "", "--git-dir", filepath.Join(subRepo.Dir, ".git"), "--work-tree", subRepo.Dir, "commit", "-m", "feat: sub via --git-dir").RequireSuccess(t, "git --git-dir commit")

		subShow2 := subRepo.CommitShow(t, "HEAD")
		if !strings.Contains(subShow2, "Alice Lovelace by antigravity") || !strings.Contains(subShow2, "Assisted-by: antigravity") {
			t.Fatalf("sub-repo --git-dir commit missing antigravity attribution:\n%s", subShow2)
		}
	})

	t.Run("unwritable_temp_dir_fails_open_to_plain_git", func(t *testing.T) {
		env := NewTestEnv(t)
		shimDir, _ := env.InstallShim(t)
		shimEnv := env.WithShimFirstPATH(shimDir)
		repo := shimEnv.InitRepo("failopen-tmp")

		// Point TMPDIR/TEMP/TMP to a regular file so os.MkdirTemp fails inside Repo.Commit.
		blockerFile := filepath.Join(env.Root, "not-a-dir")
		if err := os.WriteFile(blockerFile, []byte("block"), 0o644); err != nil {
			t.Fatal(err)
		}

		repo.WriteFile(t, "a.txt", "hello\n")
		repo.MustGit(t, "add", "a.txt")
		res := shimEnv.RunGit(repo.Dir, map[string]string{
			"TMPDIR":            blockerFile,
			"TEMP":              blockerFile,
			"TMP":               blockerFile,
			"ANTIGRAVITY_AGENT": "1",
		}, "", "commit", "-m", "chore: survive unwritable tmp")
		res.RequireSuccess(t, "passive shim commit with unwritable temp dir must fail-open")
		if !strings.Contains(res.Stderr, "falling back to real git") {
			t.Errorf("expected fallback warning on stderr, got:\n%s", res.Stderr)
		}
		if subj := strings.TrimSpace(repo.MustGit(t, "log", "-1", "--format=%s")); subj != "chore: survive unwritable tmp" {
			t.Fatalf("expected commit created via real git fallback, got subject %q", subj)
		}
	})

	t.Run("secret_env_values_never_leaked_in_status_doctor_or_stderr", func(t *testing.T) {
		env := NewTestEnv(t)
		shimDir, _ := env.InstallShim(t)
		shimEnv := env.WithShimFirstPATH(shimDir)
		repo := shimEnv.InitRepo("secrets")
		repo.CommitHuman(t, "init.txt", "1\n", "chore: init")

		const (
			csrfSecret = "csrf-secret-value-do-not-print-8821"
			badImpl    = "secret-token-xyz\nAssisted-by: forged"
		)
		secretEnv := map[string]string{
			"ANTIGRAVITY_AGENT":           "1",
			"ANTIGRAVITY_CSRF_TOKEN":      csrfSecret,
			"ANTIGRAVITY_CONVERSATION_ID": csrfSecret,
			"GIT_BY_IMPLEMENTER":          badImpl,
		}

		for _, args := range [][]string{{"status", "--no-color"}, {"doctor", "--no-color"}, {"doctor", "--json"}} {
			res := repo.GitByEnv(secretEnv, "", args...)
			combined := res.Combined()
			if strings.Contains(combined, csrfSecret) || strings.Contains(combined, "secret-token-xyz") || strings.Contains(combined, "forged") {
				t.Fatalf("git by %v leaked secret env value:\n%s", args, combined)
			}
		}

		// Passive shim commit also never leaks invalid GIT_BY_IMPLEMENTER value on stderr.
		repo.WriteFile(t, "s.txt", "2\n")
		repo.MustGit(t, "add", "s.txt")
		commitRes := shimEnv.RunGit(repo.Dir, secretEnv, "", "commit", "-m", "feat: sanitized")
		commitRes.RequireSuccess(t, "shim commit with invalid GIT_BY_IMPLEMENTER")
		if strings.Contains(commitRes.Combined(), csrfSecret) || strings.Contains(commitRes.Combined(), "secret-token-xyz") {
			t.Fatalf("shim commit leaked secret env value:\n%s", commitRes.Combined())
		}
		show := repo.CommitShow(t, "HEAD")
		if strings.Contains(show, "forged") || strings.Contains(show, "secret-token-xyz") {
			t.Fatalf("commit body contained injected trailer:\n%s", show)
		}
	})
}

func TestTier5_StatsKernelAssistedByHarness(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("repo")

	repo.CommitDated(t, "k1.c", "int k1(void) { return 1; }\n", "feat: kernel style 1",
		"Linus", "linus@example.com", "2026-02-01T10:00:00Z",
		"Assisted-by: claude-code:claude-sonnet-5.5 [make]")
	repo.CommitDated(t, "k2.c", "int k2(void) { return 2; }\n", "feat: kernel style 2",
		"Linus", "linus@example.com", "2026-02-02T10:00:00Z",
		"Assisted-by: claude:gpt-6-astra [go-test]")

	rawRes := repo.GitBy("stats", "--json")
	rawRes.RequireSuccess(t, "git by stats --json")
	var rawReport struct {
		Harnesses []struct {
			Model   string `json:"model"`
			Commits int    `json:"commits"`
		} `json:"harnesses"`
	}
	AssertValidJSON(t, []byte(rawRes.Stdout), &rawReport)
	if len(rawReport.Harnesses) != 2 {
		t.Fatalf("expected 2 raw harnesses from Assisted-by, got %+v", rawReport.Harnesses)
	}

	normRes := repo.GitBy("stats", "--normalize", "--json")
	normRes.RequireSuccess(t, "git by stats --normalize --json")
	var normReport struct {
		Harnesses []struct {
			Model   string `json:"model"`
			Commits int    `json:"commits"`
		} `json:"harnesses"`
	}
	AssertValidJSON(t, []byte(normRes.Stdout), &normReport)
	if len(normReport.Harnesses) != 1 || normReport.Harnesses[0].Model != "claude-code" || normReport.Harnesses[0].Commits != 2 {
		t.Fatalf("expected normalized claude-code=2, got %+v", normReport.Harnesses)
	}
}

func TestTier5_CheckQuotedAndProviderModelCoAuthor(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("repo")

	// Human quoted name must pass.
	humanSHA := repo.CommitDated(t, "ok.txt", "ok\n", "chore: human quoted co-author",
		"Alice Lovelace", "alice@example.com", "2026-02-01T10:00:00Z",
		`Co-authored-by: "Jean-Claude" <jc@example.com>`)
	okRes := repo.GitBy("check", humanSHA)
	okRes.RequireSuccess(t, "git by check on quoted human co-author")

	// Provider/model and quoted AI co-authors must fail.
	shaSlash := repo.CommitDated(t, "b1.txt", "1\n", "bad: slash model co-author",
		"Alice Lovelace", "alice@example.com", "2026-02-02T10:00:00Z",
		`Co-authored-by: anthropic/claude-sonnet-5.5 <ai@example.com>`)
	resSlash := repo.GitBy("check", shaSlash+"~1.."+shaSlash)
	resSlash.RequireFailure(t, "git by check on <provider>/<model-id> co-author")

	shaQuoted := repo.CommitDated(t, "b2.txt", "2\n", "bad: quoted AI co-author",
		"Alice Lovelace", "alice@example.com", "2026-02-03T10:00:00Z",
		`Co-authored-by: "Claude" <ai@example.com>`)
	resQuoted := repo.GitBy("check", shaQuoted+"~1.."+shaQuoted)
	resQuoted.RequireFailure(t, "git by check on quoted Claude co-author")
}

func TestTier5_LogLineRangeAndStatsMarkdownScopeEscape(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("repo")

	repo.WriteFile(t, "a.go", "package a\nfunc A() int { return 1 }\n")
	repo.MustGit(t, "add", "a.go")
	repo.MustGitBy(t, "commit", "--impl", "anthropic/claude-sonnet-5.5", "-m", "feat: a")

	logRes := repo.GitBy("log", "--ai", "-L", "1,2:a.go")
	logRes.RequireFailure(t, "git by log -L should exit non-zero rather than dropping -L diff")
	if !strings.Contains(logRes.Stderr, "-L") {
		t.Errorf("expected error mentioning -L, got stderr:\n%s", logRes.Stderr)
	}

	mdRes := repo.GitBy("stats", "--format", "md", "--author", "Alice\n> InjectedQuote")
	mdRes.RequireSuccess(t, "git by stats --format md --author with newline")
	if strings.Contains(NormalizeNewlines(mdRes.Stdout), "\n> InjectedQuote") {
		t.Fatalf("Markdown scope blockquote was split by author newline:\n%s", mdRes.Stdout)
	}
}

func TestTier5_AdversarialInvariants(t *testing.T) {
	t.Run("blame_dash_prefixed_filename", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.WriteFile(t, "-dash.txt", "line 1\nline 2\n")
		repo.MustGit(t, "add", "--", "-dash.txt")
		repo.MustGitBy(t, "commit", "--impl", "openai/gpt-6-astra", "-m", "feat: dash file")

		res := repo.GitBy("blame", "--json", "--", "-dash.txt")
		res.RequireSuccess(t, "git by blame -- -dash.txt")
		var rep struct {
			File  string `json:"file"`
			Lines []any  `json:"lines"`
		}
		AssertValidJSON(t, []byte(res.Stdout), &rep)
		if rep.File != "-dash.txt" || len(rep.Lines) != 2 {
			t.Fatalf("unexpected blame report for -dash.txt: %+v", rep)
		}
	})

	t.Run("stats_xml_control_char_and_tag_sanitization", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.CommitDated(t, "x.go", "package x\n", "feat: ctrl",
			"Alice", "alice@example.com", "2026-02-01T10:00:00Z",
			"Assisted-by: pi:anthropic/claude\x07<tag>-sonnet-5.5 [go\x07test]",
			"X-Agent-Implementer: anthropic/claude-sonnet-5.5")

		card := filepath.Join(env.WorkRoot, "card.svg")
		shields := filepath.Join(env.WorkRoot, "shields.svg")
		res := repo.GitBy("stats", "--badge", card, "--shields", shields)
		res.RequireSuccess(t, "git by stats SVG generation with control chars")

		cardBytes, err := os.ReadFile(card)
		if err != nil {
			t.Fatal(err)
		}
		shieldsBytes, err := os.ReadFile(shields)
		if err != nil {
			t.Fatal(err)
		}
		AssertValidXML(t, cardBytes)
		AssertValidXML(t, shieldsBytes)
	})

	t.Run("concurrent_set_and_status_under_race", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.CommitHuman(t, "init.txt", "init\n", "chore: init")

		var wg sync.WaitGroup
		errs := make(chan string, 16)
		for i := 0; i < 4; i++ {
			wg.Add(2)
			go func() {
				defer wg.Done()
				res := repo.GitBy("set", "impl", "anthropic/claude-sonnet-5.5")
				if res.ExitCode != 0 {
					errs <- "set impl failed: " + res.Combined()
				}
			}()
			go func() {
				defer wg.Done()
				res := repo.GitBy("set", "plan", "openai/o3")
				if res.ExitCode != 0 {
					errs <- "set plan failed: " + res.Combined()
				}
			}()
		}
		wg.Wait()
		close(errs)
		for msg := range errs {
			t.Error(msg)
		}
		if _, ok := repo.ReadSession(t); !ok {
			t.Fatal("expected valid by-session.json after concurrent writes")
		}
	})

	t.Run("stats_cross_year_iso_week_boundary", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")

		repo.CommitDated(t, "w1.txt", "1\n", "chore: end of 2025-W52",
			"Alice", "alice@example.com", "2025-12-28T12:00:00Z")
		repo.CommitDated(t, "w2.txt", "2\n", "feat: start of 2026-W01",
			"Alice", "alice@example.com", "2025-12-29T12:00:00Z",
			"Assisted-by: pi:claude-sonnet-5.5",
			"X-Agent-Implementer: anthropic/claude-sonnet-5.5")

		res := repo.GitBy("stats", "--trend", "week", "--json")
		res.RequireSuccess(t, "git by stats --trend week --json")
		var rep struct {
			Trends []struct {
				Period string `json:"period"`
			} `json:"trends"`
		}
		AssertValidJSON(t, []byte(res.Stdout), &rep)
		if len(rep.Trends) != 2 || rep.Trends[0].Period != "2025-W52" || rep.Trends[1].Period != "2026-W01" {
			t.Fatalf("unexpected ISO week buckets: %+v", rep.Trends)
		}
	})
}

func TestTier5_Iter2_LogRenameFlagsAndCheckCoAuthors(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("repo")

	repo.WriteFile(t, "a.txt", "line1\nline2\n")
	repo.MustGit(t, "add", "a.txt")
	repo.CommitHuman(t, "a.txt", "line1\nline2\n", "chore: human base")

	repo.MustGit(t, "mv", "a.txt", "b.txt")
	repo.MustGitBy(t, "commit", "--impl", "anthropic/claude-sonnet-5.5", "-m", "feat: ai rename")

	for _, args := range [][]string{
		{"log", "-M", "--ai", "--format=%s"},
		{"log", "-C", "--ai", "--format=%s"},
		{"log", "-M50%", "--ai", "--format=%s"},
	} {
		res := repo.GitBy(args...)
		res.RequireSuccess(t, "git by "+strings.Join(args, " "))
		if strings.TrimSpace(res.Stdout) != "feat: ai rename" {
			t.Fatalf("git by %v = %q, want 'feat: ai rename'", args, res.Stdout)
		}
	}

	// Human co-author stays valid.
	humanSHA := repo.CommitDated(t, "h.txt", "h\n", "chore: human co",
		"Alice Lovelace", "alice@example.com", "2026-02-01T10:00:00Z",
		`Co-authored-by: "Jean-Claude" <jc@example.com>`)
	repo.GitBy("check", humanSHA+"~1.."+humanSHA).RequireSuccess(t, "human co-author check")

	// AI disguises must fail in both Co-authored-by and Signed-off-by.
	for _, co := range []string{
		"ChatGPT <ai@example.com>",
		"Gemini 2.5 Pro <ai@example.com>",
		"GPT 4o <ai@example.com>",
		"Claude [AI] <ai@example.com>",
	} {
		sha1 := repo.CommitDated(t, "c1.txt", co+"\n", "bad: co",
			"Alice Lovelace", "alice@example.com", "2026-02-02T10:00:00Z",
			"Co-authored-by: "+co)
		repo.GitBy("check", sha1+"~1.."+sha1).RequireFailure(t, "check Co-authored-by "+co)

		sha2 := repo.CommitDated(t, "c2.txt", co+"\n", "bad: so",
			"Alice Lovelace", "alice@example.com", "2026-02-03T10:00:00Z",
			"Signed-off-by: "+co)
		repo.GitBy("check", sha2+"~1.."+sha2).RequireFailure(t, "check Signed-off-by "+co)
	}
}

func TestTier5_LogOptionalFlagsDoNotSwallowAI(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("repo")
	repo.CommitHuman(t, "base.txt", "base\n", "chore: human base")

	repo.WriteFile(t, "ai.txt", "ai\n")
	repo.MustGit(t, "add", "ai.txt")
	repo.MustGitBy(t, "commit", "--impl", "anthropic/claude-sonnet-5.5", "-m", "feat: ai work")

	for _, args := range [][]string{
		{"log", "--decorate", "--ai", "--format=%s"},
		{"log", "--dirstat", "--ai", "--format=%s"},
		{"log", "--abbrev", "--ai", "--format=%s"},
		{"log", "--notes", "--ai", "--format=%s"},
		{"log", "--show-notes", "--ai", "--format=%s"},
	} {
		res := repo.GitBy(args...)
		res.RequireSuccess(t, "git by "+strings.Join(args, " "))
		if strings.TrimSpace(res.Stdout) != "feat: ai work" {
			t.Fatalf("git by %v = %q, want 'feat: ai work'", args, res.Stdout)
		}
	}
	prettyRes := repo.GitBy("log", "--pretty", "--ai", "--oneline", "--no-color")
	prettyRes.RequireSuccess(t, "git by log --pretty --ai --oneline")
	if !strings.Contains(prettyRes.Stdout, "feat: ai work") || strings.Contains(prettyRes.Stdout, "chore: human base") {
		t.Fatalf("git by log --pretty --ai --oneline unexpected output:\n%s", prettyRes.Stdout)
	}
}
