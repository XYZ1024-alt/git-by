//go:build e2e

package e2e

import (
	"encoding/json"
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

func TestTier5_HarnessHookBypasses(t *testing.T) {
	t.Run("cd_subrepo_from_nongit_and_enclosing_parent", func(t *testing.T) {
		env := NewTestEnv(t)
		mainRepo := env.InitRepo("main-repo")
		mainRepo.CommitHuman(t, "root.txt", "root\n", "chore: root")

		// Nested git repository inside main-repo.
		nestedDir := filepath.Join(mainRepo.Dir, "sub-repo")
		if err := os.MkdirAll(nestedDir, 0o755); err != nil {
			t.Fatal(err)
		}
		nestedRepo := &TestRepo{Dir: nestedDir, Env: env}
		nestedRepo.MustGit(t, "init", "-b", "main")
		nestedRepo.MustGit(t, "config", "user.name", "Alice Lovelace")
		nestedRepo.MustGit(t, "config", "user.email", "alice@example.com")

		// Standalone subrepo under non-git WorkRoot.
		standRepo := env.InitRepo("standalone-sub")

		// 1. cd standalone-sub && git commit from non-git WorkRoot.
		p1, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": `cd standalone-sub && git commit -m "sub"`},
			"cwd":             env.WorkRoot,
			"model":           "anthropic/claude-sonnet-5.5",
		})
		res1 := env.RunGitBy(env.WorkRoot, nil, string(p1), "harness-hook", "claude")
		res1.RequireSuccess(t, "harness-hook cd from non-git parent")
		if !strings.Contains(res1.Stdout, `"updatedInput"`) || !strings.Contains(res1.Stdout, "git by commit") {
			t.Fatalf("expected updatedInput rewrite, got:\n%s", res1.Stdout)
		}
		if _, ok := standRepo.ReadSession(t); !ok {
			t.Fatalf("standalone-sub missing by-session.json")
		}

		// 2. cd sub-repo && git commit from enclosing main-repo must NOT pollute main-repo.
		p2, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": `cd sub-repo && git commit -m "nested"`},
			"cwd":             mainRepo.Dir,
			"model":           "anthropic/claude-sonnet-5.5",
		})
		res2 := mainRepo.GitByEnv(nil, string(p2), "harness-hook", "claude")
		res2.RequireSuccess(t, "harness-hook cd into nested sub-repo")
		if !strings.Contains(res2.Stdout, `"updatedInput"`) {
			t.Fatalf("expected updatedInput rewrite, got:\n%s", res2.Stdout)
		}
		if _, ok := mainRepo.ReadSession(t); ok {
			t.Fatalf("main-repo by-session.json must NOT be polluted by cd sub-repo")
		}
		if _, ok := nestedRepo.ReadSession(t); !ok {
			t.Fatalf("nested sub-repo missing by-session.json")
		}

		// 3. Dynamic cd $DIR && git commit must block deterministically without polluting main-repo.
		p3, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": `cd $DIR && git commit -m "dyn"`},
			"cwd":             mainRepo.Dir,
			"model":           "anthropic/claude-sonnet-5.5",
		})
		res3 := mainRepo.GitByEnv(nil, string(p3), "harness-hook", "claude")
		res3.RequireSuccess(t, "harness-hook dynamic cd")
		if !strings.Contains(res3.Stdout, `"deny"`) || strings.Contains(res3.Stdout, "updatedInput") {
			t.Fatalf("expected deterministic deny without rewrite, got:\n%s", res3.Stdout)
		}
		if _, ok := mainRepo.ReadSession(t); ok {
			t.Fatalf("dynamic cd polluted main-repo by-session.json")
		}
	})

	t.Run("git_dir_flag_and_env_bypass_blocked_or_targeted", func(t *testing.T) {
		env := NewTestEnv(t)
		sub := env.InitRepo("sub")

		for _, cmdStr := range []string{
			`git --git-dir=sub/.git commit -m "gd"`,
			`GIT_DIR=sub/.git git commit -m "env"`,
		} {
			_ = os.Remove(sub.SessionPath(t))
			payload, _ := json.Marshal(map[string]any{
				"hook_event_name": "PreToolUse",
				"tool_name":       "Bash",
				"tool_input":      map[string]any{"command": cmdStr},
				"cwd":             env.WorkRoot,
				"model":           "anthropic/claude-sonnet-5.5",
			})
			res := env.RunGitBy(env.WorkRoot, nil, string(payload), "harness-hook", "claude")
			res.RequireSuccess(t, "harness-hook "+cmdStr)
			if !strings.Contains(res.Stdout, `"updatedInput"`) || !strings.Contains(res.Stdout, "by commit") {
				t.Fatalf("%q expected updatedInput rewrite, got:\n%s", cmdStr, res.Stdout)
			}
			if _, ok := sub.ReadSession(t); !ok {
				t.Fatalf("%q failed to seed sub/.git/by-session.json", cmdStr)
			}
		}
	})

	t.Run("backtick_and_oversized_payloads", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")

		for _, btCmd := range []string{
			"echo `git commit -m bt`",
			"echo \"$(git commit -m dq)\"",
		} {
			payload, _ := json.Marshal(map[string]any{
				"hook_event_name": "PreToolUse",
				"tool_name":       "Bash",
				"tool_input":      map[string]any{"command": btCmd},
				"cwd":             repo.Dir,
				"model":           "anthropic/claude-sonnet-5.5",
			})
			res := repo.GitByEnv(nil, string(payload), "harness-hook", "claude")
			res.RequireSuccess(t, "harness-hook "+btCmd)
			if !strings.Contains(res.Stdout, `"deny"`) || strings.Contains(res.Stdout, "updatedInput") {
				t.Fatalf("%q expected deny without rewrite, got:\n%s", btCmd, res.Stdout)
			}
		}

		// >1 MiB valid payload (1.5 MiB) must be parsed & intercepted.
		_ = os.Remove(repo.SessionPath(t))
		bigMsg := strings.Repeat("X", (1<<20)+512*1024)
		bigPayload, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": `git commit -m "` + bigMsg + `"`},
			"cwd":             repo.Dir,
			"model":           "anthropic/claude-sonnet-5.5",
		})
		resBig := repo.GitByEnv(nil, string(bigPayload), "harness-hook", "claude")
		resBig.RequireSuccess(t, "harness-hook 1.5 MiB payload")
		if !strings.Contains(resBig.Stdout, `"updatedInput"`) {
			t.Fatalf("1.5 MiB valid payload should be rewritten, got len=%d", len(resBig.Stdout))
		}
		if _, ok := repo.ReadSession(t); !ok {
			t.Fatalf("1.5 MiB valid payload did not seed by-session.json")
		}

		// >16 MiB payload must fail-closed rather than silent exit 0.
		huge := `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"git commit -m \"` + strings.Repeat("Y", (16<<20)+1024) + `\""}}`
		resHuge := repo.GitByEnv(nil, huge, "harness-hook", "generic")
		if resHuge.ExitCode != 2 || strings.TrimSpace(resHuge.Stderr) == "" {
			t.Fatalf(">16 MiB generic hook expected exit 2 + stderr, got code=%d stderr=%q", resHuge.ExitCode, resHuge.Stderr)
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

	t.Run("setup_unclosed_marker_atomic_with_hooks", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		const broken = "# Rules\n<!-- git-by:start -->\nunclosed block\n"
		repo.WriteFile(t, "CLAUDE.md", broken)

		res := repo.GitBy("setup", "--project", "--agent", "claude", "--with-hooks", "--yes")
		res.RequireFailure(t, "git by setup with unclosed marker and --with-hooks")

		if got := repo.ReadFile(t, "CLAUDE.md"); got != broken {
			t.Fatalf("CLAUDE.md modified despite unclosed marker failure:\n%s", got)
		}
		if _, err := os.Stat(filepath.Join(repo.Dir, ".claude", "settings.json")); !os.IsNotExist(err) {
			t.Fatalf("hook file .claude/settings.json created despite setup validation failure")
		}
	})

	t.Run("concurrent_harness_hook_and_set_under_race", func(t *testing.T) {
		env := NewTestEnv(t)
		repo := env.InitRepo("repo")
		repo.CommitHuman(t, "init.txt", "init\n", "chore: init")

		payload, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": `git commit -m "concurrent"`},
			"cwd":             repo.Dir,
			"model":           "anthropic/claude-sonnet-5.5",
		})

		var wg sync.WaitGroup
		errs := make(chan string, 16)
		for i := 0; i < 4; i++ {
			wg.Add(2)
			go func() {
				defer wg.Done()
				res := repo.GitByEnv(nil, string(payload), "harness-hook", "claude")
				if res.ExitCode != 0 {
					errs <- "harness-hook failed: " + res.Combined()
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

func TestTier5_Iter2_CompoundFlowWrappersGitDirHeredoc(t *testing.T) {
	env := NewTestEnv(t)
	mainRepo := env.InitRepo("main-repo")
	mainRepo.CommitHuman(t, "root.txt", "root\n", "chore: root")

	subDir := filepath.Join(mainRepo.Dir, "sub_repo")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	subRepo := &TestRepo{Dir: subDir, Env: env}
	subRepo.MustGit(t, "init", "-b", "main")
	subRepo.MustGit(t, "config", "user.name", "Alice Lovelace")
	subRepo.MustGit(t, "config", "user.email", "alice@example.com")

	plainSub := filepath.Join(mainRepo.Dir, "plain_subdir")
	if err := os.MkdirAll(plainSub, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Brace group `{ cd sub_repo && git commit -m "x"; }` targets sub_repo ONLY (never pollutes main-repo).
	pBraceSub, _ := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"tool_input":      map[string]any{"command": `{ cd sub_repo && git commit -m "x"; }`},
		"cwd":             mainRepo.Dir,
		"model":           "anthropic/claude-sonnet-5.5",
	})
	resBraceSub := mainRepo.GitByEnv(nil, string(pBraceSub), "harness-hook", "claude")
	resBraceSub.RequireSuccess(t, "brace group cd sub_repo")
	if !strings.Contains(resBraceSub.Stdout, `"updatedInput"`) || !strings.Contains(resBraceSub.Stdout, "git by commit") {
		t.Fatalf("expected updatedInput rewrite for brace group, got:\n%s", resBraceSub.Stdout)
	}
	if _, ok := mainRepo.ReadSession(t); ok {
		t.Fatalf("brace group cd sub_repo polluted main-repo by-session.json")
	}
	if _, ok := subRepo.ReadSession(t); !ok {
		t.Fatalf("brace group cd sub_repo did not seed sub_repo by-session.json")
	}
	_ = os.Remove(subRepo.SessionPath(t))

	// 2. Compound control-flow and shell wrapper vectors must deny without rewrite and without session pollution.
	denyVectors := []string{
		`if true; then git commit -m "x"; fi`,
		`if false; then echo ok; else git commit -m x; fi`,
		`for i in 1; do git commit -m x; done`,
		`for d in sub_repo; do cd $d && git commit -m "x"; done`,
		`while false; do git commit -m x; done`,
		`case "$x" in a) git commit -m x;; esac`,
		`eval "git commit -m x"`,
		`bash -ce "git commit -m x"`,
		`bash -o errexit -c "git commit -m x"`,
		`pwsh -NoProfile -Command git commit -m x`,
		`cmd /c "git commit -m x"`,
		"sh <<EOF\ngit commit -m x\nEOF",
	}
	for _, cmdStr := range denyVectors {
		p, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": cmdStr},
			"cwd":             mainRepo.Dir,
			"model":           "anthropic/claude-sonnet-5.5",
		})
		res := mainRepo.GitByEnv(nil, string(p), "harness-hook", "claude")
		res.RequireSuccess(t, "harness-hook "+cmdStr)
		if !strings.Contains(res.Stdout, `"deny"`) || strings.Contains(res.Stdout, "updatedInput") {
			t.Fatalf("%q expected deny without rewrite, got:\n%s", cmdStr, res.Stdout)
		}
		if _, ok := mainRepo.ReadSession(t); ok {
			t.Fatalf("%q polluted main-repo by-session.json", cmdStr)
		}
		if _, ok := subRepo.ReadSession(t); ok {
			t.Fatalf("%q polluted sub_repo by-session.json", cmdStr)
		}
	}

	// 3. --git-dir=plain_subdir must NOT walk upward into main-repo or rewrite.
	pNonGitDir, _ := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"tool_input":      map[string]any{"command": `git --git-dir=plain_subdir commit -m "x"`},
		"cwd":             mainRepo.Dir,
		"model":           "anthropic/claude-sonnet-5.5",
	})
	resGD := mainRepo.GitByEnv(nil, string(pNonGitDir), "harness-hook", "claude")
	resGD.RequireSuccess(t, "harness-hook --git-dir=plain_subdir")
	if strings.Contains(resGD.Stdout, "updatedInput") {
		t.Fatalf("--git-dir=plain_subdir unexpectedly rewrote command:\n%s", resGD.Stdout)
	}
	if _, ok := mainRepo.ReadSession(t); ok {
		t.Fatalf("--git-dir=plain_subdir polluted main-repo by-session.json")
	}

	// 4. Non-shell heredoc data body must NOT be rewritten and must NOT touch by-session.json.
	pHeredoc, _ := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"tool_input":      map[string]any{"command": "cat <<EOF\ngit commit -m not_a_cmd\nEOF"},
		"cwd":             mainRepo.Dir,
		"model":           "anthropic/claude-sonnet-5.5",
	})
	resHD := mainRepo.GitByEnv(nil, string(pHeredoc), "harness-hook", "claude")
	resHD.RequireSuccess(t, "harness-hook non-shell heredoc")
	if strings.TrimSpace(resHD.Stdout) != "" {
		t.Fatalf("non-shell heredoc expected empty allow output, got:\n%s", resHD.Stdout)
	}
	if _, ok := mainRepo.ReadSession(t); ok {
		t.Fatalf("non-shell heredoc created by-session.json")
	}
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

func TestTier5_Iter3_PosixCFlagsAndCaseSubshells(t *testing.T) {
	env := NewTestEnv(t)
	mainRepo := env.InitRepo("main-repo")
	mainRepo.CommitHuman(t, "root.txt", "root\n", "chore: root")

	subDir := filepath.Join(mainRepo.Dir, "sub_repo")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	subRepo := &TestRepo{Dir: subDir, Env: env}
	subRepo.MustGit(t, "init", "-b", "main")
	subRepo.MustGit(t, "config", "user.name", "Alice Lovelace")
	subRepo.MustGit(t, "config", "user.email", "alice@example.com")

	denyVectors := []string{
		`bash -c -e "git commit -m x"`,
		`bash -c -- "git commit -m x"`,
		`sh -c -x "git commit -m x"`,
		`bash -c -o errexit -- "git commit -m x"`,
		`(case "$x" in a) git commit -m x;; esac)`,
		`(case "$x" in (a|b) git commit -m x;; esac)`,
		`(case "$x" in a) cd sub_repo && git commit -m x;; esac)`,
		`echo $(case x in a) git commit -m x;; esac)`,
		`echo "$(case x in a) git commit -m x;; esac)"`,
		`pwsh -Command git commit -m x`,
	}

	for _, cmdStr := range denyVectors {
		p, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": cmdStr},
			"cwd":             mainRepo.Dir,
			"model":           "anthropic/claude-sonnet-5.5",
		})
		res := mainRepo.GitByEnv(nil, string(p), "harness-hook", "claude")
		res.RequireSuccess(t, "harness-hook "+cmdStr)
		if !strings.Contains(res.Stdout, `"deny"`) || strings.Contains(res.Stdout, "updatedInput") {
			t.Fatalf("%q expected permissionDecision=deny without updatedInput, got:\n%s", cmdStr, res.Stdout)
		}
		if _, ok := mainRepo.ReadSession(t); ok {
			t.Fatalf("%q polluted main-repo by-session.json", cmdStr)
		}
		if _, ok := subRepo.ReadSession(t); ok {
			t.Fatalf("%q polluted sub_repo by-session.json", cmdStr)
		}
	}

	// Preserve `(git commit -m x)` and `(cd sub_repo && git commit -m x)` behavior.
	pPlainSub, _ := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"tool_input":      map[string]any{"command": `(git commit -m x)`},
		"cwd":             mainRepo.Dir,
		"model":           "anthropic/claude-sonnet-5.5",
	})
	resPlainSub := mainRepo.GitByEnv(nil, string(pPlainSub), "harness-hook", "claude")
	resPlainSub.RequireSuccess(t, "harness-hook (git commit -m x)")
	if !strings.Contains(resPlainSub.Stdout, `"deny"`) || strings.Contains(resPlainSub.Stdout, "updatedInput") {
		t.Fatalf("(git commit -m x) expected deny without rewrite, got:\n%s", resPlainSub.Stdout)
	}
	if _, ok := mainRepo.ReadSession(t); !ok {
		t.Fatalf("(git commit -m x) should seed main-repo by-session.json")
	}
	_ = os.Remove(mainRepo.SessionPath(t))

	pSubCD, _ := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"tool_input":      map[string]any{"command": `(cd sub_repo && git commit -m x)`},
		"cwd":             mainRepo.Dir,
		"model":           "anthropic/claude-sonnet-5.5",
	})
	resSubCD := mainRepo.GitByEnv(nil, string(pSubCD), "harness-hook", "claude")
	resSubCD.RequireSuccess(t, "harness-hook (cd sub_repo && git commit -m x)")
	if !strings.Contains(resSubCD.Stdout, `"deny"`) || strings.Contains(resSubCD.Stdout, "updatedInput") {
		t.Fatalf("(cd sub_repo && git commit -m x) expected deny without rewrite, got:\n%s", resSubCD.Stdout)
	}
	if _, ok := mainRepo.ReadSession(t); ok {
		t.Fatalf("(cd sub_repo && git commit -m x) polluted main-repo by-session.json")
	}
	if _, ok := subRepo.ReadSession(t); !ok {
		t.Fatalf("(cd sub_repo && git commit -m x) did not seed sub_repo by-session.json")
	}
}

func TestTier5_Iter4_HarnessHookHardeningAndLogFlags(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("repo")
	repo.CommitHuman(t, "base.txt", "base\n", "chore: human base")

	// 1. Fail-closed deny vectors (here-strings, clustered -o/-O + -c, env -S, pwsh -WindowStyle/-w, escaped letters).
	denyVectors := []string{
		`bash <<< "git commit -m x"`,
		`sh <<< 'git commit -m x'`,
		`env -i bash <<< "git commit -m x"`,
		`bash -oc errexit "git commit -m x"`,
		`env -i bash -oc errexit "git commit -m x"`,
		`bash -Oc globstar "git commit -m x"`,
		`env -S "git commit -m x"`,
		`env --split-string="git commit -m x"`,
		`pwsh -WindowStyle Hidden -c "git commit -m x"`,
		`pwsh -w Hidden -c "git commit -m x"`,
		`g\it commit -m x`,
		`git c\ommit -m x`,
		`g\it c\ommit -m x`,
		"if (( a << 1 )); then git commit -m x; fi",
	}
	for _, cmdStr := range denyVectors {
		_ = os.Remove(repo.SessionPath(t))
		p, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": cmdStr},
			"cwd":             repo.Dir,
			"model":           "anthropic/claude-sonnet-5.5",
		})
		res := repo.GitByEnv(nil, string(p), "harness-hook", "claude")
		res.RequireSuccess(t, "harness-hook "+cmdStr)
		if !strings.Contains(res.Stdout, `"deny"`) || strings.Contains(res.Stdout, "updatedInput") {
			t.Fatalf("%q expected deny without updatedInput, got:\n%s", cmdStr, res.Stdout)
		}
		if _, ok := repo.ReadSession(t); ok {
			t.Fatalf("%q polluted by-session.json", cmdStr)
		}
	}

	// 2. Benign here-strings remain silent allow with no session mutation.
	for _, benign := range []string{
		`bash <<< "echo ok"`,
		`cat <<< "git commit -m x"`,
	} {
		_ = os.Remove(repo.SessionPath(t))
		p, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": benign},
			"cwd":             repo.Dir,
			"model":           "anthropic/claude-sonnet-5.5",
		})
		res := repo.GitByEnv(nil, string(p), "harness-hook", "claude")
		res.RequireSuccess(t, "benign "+benign)
		if strings.TrimSpace(res.Stdout) != "" {
			t.Fatalf("benign %q expected silent allow, got:\n%s", benign, res.Stdout)
		}
		if _, ok := repo.ReadSession(t); ok {
			t.Fatalf("benign %q created by-session.json", benign)
		}
	}

	// 3. Rewritable wrappers, line continuation, --attr-source, arithmetic (( a << 1 )), and Windows exe path.
	rewriteCases := []struct {
		cmd         string
		wantRewrite string
	}{
		{`env -- git commit -m x`, `env -- git by commit -m x`},
		{`exec -a mygit git commit -m x`, `exec -a mygit git by commit -m x`},
		{`nice -10 git commit -m x`, `nice -10 git by commit -m x`},
		{`nice --adjustment=10 git commit -m x`, `nice --adjustment=10 git by commit -m x`},
		{"git \\\ncommit -m x", "git \\\nby commit -m x"},
		{`git --attr-source HEAD commit -m x`, `git --attr-source HEAD by commit -m x`},
		{"(( a << 1 ))\ngit commit -m x", "(( a << 1 ))\ngit by commit -m x"},
		{`"C:\Program Files\Git\bin\git.exe" commit -m x`, `"C:\Program Files\Git\bin\git.exe" by commit -m x`},
	}
	for _, tc := range rewriteCases {
		_ = os.Remove(repo.SessionPath(t))
		p, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": tc.cmd},
			"cwd":             repo.Dir,
			"model":           "anthropic/claude-sonnet-5.5",
		})
		res := repo.GitByEnv(nil, string(p), "harness-hook", "claude")
		res.RequireSuccess(t, "harness-hook "+tc.cmd)
		var resp map[string]any
		AssertValidJSON(t, []byte(res.Stdout), &resp)
		hso := resp["hookSpecificOutput"].(map[string]any)
		if hso["permissionDecision"] != "allow" {
			t.Fatalf("%q expected allow rewrite, got %v", tc.cmd, hso)
		}
		updated := hso["updatedInput"].(map[string]any)
		if updated["command"] != tc.wantRewrite {
			t.Fatalf("%q rewritten = %q, want %q", tc.cmd, updated["command"], tc.wantRewrite)
		}
		if _, ok := repo.ReadSession(t); !ok {
			t.Fatalf("%q did not seed by-session.json", tc.cmd)
		}
	}
	_ = os.Remove(repo.SessionPath(t))

	// 4. git by log optional-value flags must NOT swallow --ai / --human.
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

func TestTier5_Iter5_CmdPwshRedirSubshellHereStringAndEnvAttachedFlags(t *testing.T) {
	env := NewTestEnv(t)
	mainRepo := env.InitRepo("main")
	mainRepo.CommitHuman(t, "base.txt", "base\n", "chore: base")
	subRepo := env.InitRepo(filepath.Join("main", "sub_repo"))
	subRepo.CommitHuman(t, "sub.txt", "sub\n", "chore: sub")

	// 1. Fail-closed deny vectors for cmd/pwsh quoted scripts with redirections/extra args and subshell here-strings/heredocs.
	denyVectors := []string{
		`cmd /c "git commit -m x" > NUL`,
		`cmd /c "git commit -m x" 2>&1`,
		`cmd /c "git" commit -m x > NUL`,
		`pwsh -NoProfile -Command "git commit -m x" > NUL`,
		`pwsh -NoProfile -c "git commit -m x" 2>&1`,
		`pwsh -NoProfile -c "git commit -m x" extra`,
		`(bash) <<< "git commit -m x"`,
		`(sh) <<< 'git commit -m x'`,
		`cat <<< "git commit -m x" | (bash)`,
		"(sh) <<EOF\ngit commit -m x\nEOF",
		"cat <<EOF | (sh)\ngit commit -m x\nEOF",
	}
	for _, cmdStr := range denyVectors {
		_ = os.Remove(mainRepo.SessionPath(t))
		p, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": cmdStr},
			"cwd":             mainRepo.Dir,
			"model":           "anthropic/claude-sonnet-5.5",
		})
		res := mainRepo.GitByEnv(nil, string(p), "harness-hook", "claude")
		res.RequireSuccess(t, "harness-hook "+cmdStr)
		if !strings.Contains(res.Stdout, `"deny"`) || strings.Contains(res.Stdout, "updatedInput") {
			t.Fatalf("%q expected deny without updatedInput, got:\n%s", cmdStr, res.Stdout)
		}
		if _, ok := mainRepo.ReadSession(t); ok {
			t.Fatalf("%q polluted mainRepo by-session.json", cmdStr)
		}
	}

	// 2. Benign commands remain silent allow with no session mutation.
	for _, benign := range []string{
		`cmd /c "echo ok" > NUL`,
		`pwsh -NoProfile -c "echo ok" 2>&1`,
		`(bash) <<< "echo ok"`,
	} {
		_ = os.Remove(mainRepo.SessionPath(t))
		p, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": benign},
			"cwd":             mainRepo.Dir,
			"model":           "anthropic/claude-sonnet-5.5",
		})
		res := mainRepo.GitByEnv(nil, string(p), "harness-hook", "claude")
		res.RequireSuccess(t, "benign "+benign)
		if strings.TrimSpace(res.Stdout) != "" {
			t.Fatalf("benign %q expected silent allow, got:\n%s", benign, res.Stdout)
		}
		if _, ok := mainRepo.ReadSession(t); ok {
			t.Fatalf("benign %q created by-session.json", benign)
		}
	}

	// 3. Attached env -C<dir> and -u<var> rewrite cleanly and target the exact repo.
	rewriteCases := []struct {
		cmd         string
		wantRewrite string
		targetRepo  *TestRepo
		otherRepo   *TestRepo
	}{
		{
			cmd:         `env -C. git commit -m x`,
			wantRewrite: `env -C. git by commit -m x`,
			targetRepo:  mainRepo,
			otherRepo:   subRepo,
		},
		{
			cmd:         `env -Csub_repo git commit -m x`,
			wantRewrite: `env -Csub_repo git by commit -m x`,
			targetRepo:  subRepo,
			otherRepo:   mainRepo,
		},
		{
			cmd:         `env -uFOO git commit -m x`,
			wantRewrite: `env -uFOO git by commit -m x`,
			targetRepo:  mainRepo,
			otherRepo:   subRepo,
		},
	}
	for _, tc := range rewriteCases {
		_ = os.Remove(mainRepo.SessionPath(t))
		_ = os.Remove(subRepo.SessionPath(t))
		p, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": tc.cmd},
			"cwd":             mainRepo.Dir,
			"model":           "anthropic/claude-sonnet-5.5",
		})
		res := mainRepo.GitByEnv(nil, string(p), "harness-hook", "claude")
		res.RequireSuccess(t, "harness-hook "+tc.cmd)
		var resp map[string]any
		AssertValidJSON(t, []byte(res.Stdout), &resp)
		hso := resp["hookSpecificOutput"].(map[string]any)
		if hso["permissionDecision"] != "allow" {
			t.Fatalf("%q expected allow rewrite, got %v", tc.cmd, hso)
		}
		updated := hso["updatedInput"].(map[string]any)
		if updated["command"] != tc.wantRewrite {
			t.Fatalf("%q rewritten = %q, want %q", tc.cmd, updated["command"], tc.wantRewrite)
		}
		if _, ok := tc.targetRepo.ReadSession(t); !ok {
			t.Fatalf("%q did not seed target repo %s", tc.cmd, tc.targetRepo.Dir)
		}
		if _, ok := tc.otherRepo.ReadSession(t); ok {
			t.Fatalf("%q polluted non-target repo %s", tc.cmd, tc.otherRepo.Dir)
		}
	}
}
