//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func findPOSIXShell(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		gitRoot := filepath.Dir(gitDirPath)
		for _, cand := range []string{
			filepath.Join(gitRoot, "usr", "bin", "sh.exe"),
			filepath.Join(gitRoot, "usr", "bin", "bash.exe"),
			filepath.Join(gitRoot, "bin", "sh.exe"),
		} {
			if info, err := os.Stat(cand); err == nil && !info.IsDir() {
				return cand
			}
		}
	}
	if p, err := exec.LookPath("sh"); err == nil {
		return p
	}
	t.Skip("no POSIX sh found on host")
	return ""
}

func TestP2_ShimFastPathAndGitByDirectRouting(t *testing.T) {
	env := NewTestEnv(t)
	shimDir, _ := env.InstallShim(t)
	shimEnv := env.WithShimFirstPATH(shimDir)
	repo := shimEnv.InitRepo("p2-fastpath")
	repo.CommitHuman(t, "seed.txt", "seed\n", "chore: seed")

	// 1. Non-commit fast-path commands pass straight through to real git.
	verRes := repo.Git("--version")
	verRes.RequireSuccess(t, "shims/git --version")
	if !strings.Contains(strings.ToLower(verRes.Stdout), "git version") {
		t.Fatalf("expected real git version output, got %q", verRes.Stdout)
	}

	statusRes := repo.Git("status", "--short")
	statusRes.RequireSuccess(t, "shims/git status --short")

	// 2. `git by ...` routes directly in-process so `git by setup` never self-locks shims/git.exe on Windows!
	byVer := repo.GitBy("version")
	byVer.RequireSuccess(t, "shims/git by version")
	if !strings.Contains(byVer.Stdout, "git-by version ") {
		t.Fatalf("expected git-by version output, got %q", byVer.Stdout)
	}

	reSetup := repo.GitBy("setup", "--no-path", "--no-color")
	reSetup.RequireSuccess(t, "shims/git by setup --no-path (must not self-lock on Windows)")
}

func TestP2_ShimHumanZeroModificationAndHarnessOnlyFallback(t *testing.T) {
	env := NewTestEnv(t)
	shimDir, _ := env.InstallShim(t)
	shimEnv := env.WithShimFirstPATH(shimDir)
	repo := shimEnv.InitRepo("p2-human-and-harness")

	// 1. Clean human terminal: zero author modification, zero AI trailers.
	repo.WriteFile(t, "human.go", "package main\nfunc Human() {}\n")
	repo.MustGit(t, "add", "human.go")
	repo.MustGit(t, "commit", "-m", "chore: pure human commit")

	humanIdent := strings.TrimSpace(repo.MustGit(t, "log", "-1", "--format=%an|%ae"))
	if humanIdent != "Alice Lovelace|alice@example.com" {
		t.Fatalf("clean human commit author altered: got %q", humanIdent)
	}
	humanBody := repo.MustGit(t, "log", "-1", "--format=%B")
	if strings.Contains(humanBody, "Assisted-by:") || strings.Contains(humanBody, "X-Agent-") {
		t.Fatalf("clean human commit unexpectedly got AI trailers:\n%s", humanBody)
	}

	// 2. AI harness-only fallback (ANTIGRAVITY_AGENT=1, no model):
	// Author: Alice Lovelace by antigravity, Assisted-by: antigravity, X-Agent-Harness: antigravity, NO X-Agent-Implementer.
	repo.WriteFile(t, "agy.go", "package main\nfunc Agy() {}\n")
	repo.MustGit(t, "add", "agy.go")
	shimEnv.RunGit(repo.Dir, map[string]string{
		"ANTIGRAVITY_AGENT": "1",
	}, "", "commit", "-m", "feat: antigravity harness-only").RequireSuccess(t, "antigravity harness-only commit")

	agyIdent := strings.TrimSpace(repo.MustGit(t, "log", "-1", "--format=%an|%ae|%cn|%ce"))
	wantAgy := "Alice Lovelace by antigravity|alice@example.com|Alice Lovelace|alice@example.com"
	if agyIdent != wantAgy {
		t.Fatalf("harness-only ident = %q, want %q", agyIdent, wantAgy)
	}
	agyBody := repo.MustGit(t, "log", "-1", "--format=%B")
	if !strings.Contains(agyBody, "Assisted-by: antigravity") || !strings.Contains(agyBody, "X-Agent-Harness: antigravity") {
		t.Fatalf("harness-only commit missing expected trailers:\n%s", agyBody)
	}
	if strings.Contains(agyBody, "X-Agent-Implementer:") {
		t.Fatalf("harness-only commit must NOT emit X-Agent-Implementer:\n%s", agyBody)
	}

	// Compliance check & stats treat harness-only commit cleanly.
	repo.MustGitBy(t, "check", "--strict", "HEAD~1..HEAD")
	statsJSON := repo.MustGitBy(t, "stats", "--json")
	var rep w4StatsJSON
	AssertValidJSON(t, []byte(statsJSON), &rep)
	if rep.AI.Commits != 1 || rep.Human.Commits != 1 {
		t.Fatalf("unexpected stats split: AI=%d Human=%d\n%s", rep.AI.Commits, rep.Human.Commits, statsJSON)
	}
	if _, ok := w4FindMetric(rep.Harnesses, "antigravity"); !ok {
		t.Fatalf("expected antigravity in stats.harnesses: %+v", rep.Harnesses)
	}
	if len(rep.Implementers) != 0 {
		t.Fatalf("harness-only commit polluted stats.implementers: %+v", rep.Implementers)
	}
}

func TestP2_ShimMultiSessionIsolationWithOversizedToolResults(t *testing.T) {
	env := NewTestEnv(t)
	shimDir, _ := env.InstallShim(t)
	shimEnv := env.WithShimFirstPATH(shimDir)
	repo := shimEnv.InitRepo("p2-multisess")
	repo.CommitHuman(t, "seed.txt", "seed\n", "chore: seed")

	hugePayload := strings.Repeat("Z", 150*1024) // >128 KiB tool_result line

	// Create two concurrent Claude Code JSONL sessions under ~/.claude/projects/test-proj/
	claudeA := fmt.Sprintf(
		"{\"type\":\"assistant\",\"version\":\"2.1.0\",\"message\":{\"model\":\"claude-opus-4-6\"}}\n{\"type\":\"user\",\"content\":\"%s\"}\n",
		hugePayload,
	)
	claudeB := fmt.Sprintf(
		"{\"type\":\"assistant\",\"version\":\"2.1.0\",\"message\":{\"model\":\"claude-haiku-4-5\"}}\n{\"type\":\"user\",\"content\":\"%s\"}\n",
		hugePayload,
	)
	env.WriteHomeFile(t, ".claude/projects/test-proj/sess-claude-aaa.jsonl", claudeA)
	env.WriteHomeFile(t, ".claude/projects/test-proj/sess-claude-bbb.jsonl", claudeB)

	// Create two concurrent Codex rollout sessions under $CODEX_HOME/sessions/2026/12/03/
	codexHome := filepath.Join(env.Home, ".codex-custom")
	codexDir := filepath.Join(codexHome, "sessions", "2026", "12", "03")
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	codexA := fmt.Sprintf(
		"{\"type\":\"turn_context\",\"payload\":{\"model\":\"gpt-6-astra\"}}\n{\"type\":\"response_item\",\"payload\":{\"type\":\"tool_result\",\"output\":\"%s\"}}\n",
		hugePayload,
	)
	codexB := fmt.Sprintf(
		"{\"type\":\"turn_context\",\"payload\":{\"model\":\"gpt-6-mini\"}}\n{\"type\":\"response_item\",\"payload\":{\"type\":\"tool_result\",\"output\":\"%s\"}}\n",
		hugePayload,
	)
	if err := os.WriteFile(filepath.Join(codexDir, "rollout-2026-12-03-thread-aaa.jsonl"), []byte(codexA), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexDir, "rollout-2026-12-03-thread-bbb.jsonl"), []byte(codexB), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name      string
		file      string
		env       map[string]string
		wantAuth  string
		wantModel string
	}{
		{
			name: "claude_session_A",
			file: "c1.txt",
			env: map[string]string{
				"CLAUDECODE":             "1",
				"CLAUDE_CODE_SESSION_ID": "sess-claude-aaa",
			},
			wantAuth:  "Alice Lovelace by claude-opus-4-6",
			wantModel: "X-Agent-Implementer: anthropic/claude-opus-4-6",
		},
		{
			name: "claude_session_B",
			file: "c2.txt",
			env: map[string]string{
				"CLAUDECODE":             "1",
				"CLAUDE_CODE_SESSION_ID": "sess-claude-bbb",
			},
			wantAuth:  "Alice Lovelace by claude-haiku-4-5",
			wantModel: "X-Agent-Implementer: anthropic/claude-haiku-4-5",
		},
		{
			name: "codex_thread_A",
			file: "x1.txt",
			env: map[string]string{
				"CODEX_HOME":      codexHome,
				"CODEX_THREAD_ID": "thread-aaa",
			},
			wantAuth:  "Alice Lovelace by gpt-6-astra",
			wantModel: "X-Agent-Implementer: openai/gpt-6-astra",
		},
		{
			name: "codex_thread_B",
			file: "x2.txt",
			env: map[string]string{
				"CODEX_HOME":      codexHome,
				"CODEX_THREAD_ID": "thread-bbb",
			},
			wantAuth:  "Alice Lovelace by gpt-6-mini",
			wantModel: "X-Agent-Implementer: openai/gpt-6-mini",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo.WriteFile(t, tc.file, tc.name+"\n")
			repo.MustGit(t, "add", tc.file)
			shimEnv.RunGit(repo.Dir, tc.env, "", "commit", "-m", "feat: "+tc.name).RequireSuccess(t, tc.name)

			an := strings.TrimSpace(repo.MustGit(t, "log", "-1", "--format=%an"))
			if an != tc.wantAuth {
				t.Fatalf("%s author = %q, want %q", tc.name, an, tc.wantAuth)
			}
			body := repo.MustGit(t, "log", "-1", "--format=%B")
			if !strings.Contains(body, tc.wantModel) {
				t.Fatalf("%s missing %q:\n%s", tc.name, tc.wantModel, body)
			}
		})
	}

	// Without SESSION_ID (and no env/static model), Claude must NOT blindly scan by mtime!
	repo.WriteFile(t, "no-id.txt", "no-id\n")
	repo.MustGit(t, "add", "no-id.txt")
	shimEnv.RunGit(repo.Dir, map[string]string{"CLAUDECODE": "1"}, "", "commit", "-m", "feat: no session id").RequireSuccess(t, "claude without session id")
	noIDBody := repo.MustGit(t, "log", "-1", "--format=%B")
	if strings.Contains(noIDBody, "claude-opus-4-6") || strings.Contains(noIDBody, "claude-haiku-4-5") {
		t.Fatalf("claude without SESSION_ID leaked model via mtime scan:\n%s", noIDBody)
	}
	if !strings.Contains(noIDBody, "Assisted-by: claude-code") {
		t.Fatalf("expected harness-only claude-code fallback:\n%s", noIDBody)
	}
}

func TestP2_ShimNestedShellScriptTransparentInterception(t *testing.T) {
	shExe := findPOSIXShell(t)
	env := NewTestEnv(t)
	shimDir, _ := env.InstallShim(t)
	shimEnv := env.WithShimFirstPATH(shimDir)
	repo := shimEnv.InitRepo("p2-nested-sh")
	repo.CommitHuman(t, "seed.txt", "seed\n", "chore: seed")

	scriptPath := filepath.Join(repo.Dir, "release.sh")
	w4WriteExecScript(t, scriptPath, "#!/bin/sh\nset -e\necho 'generated' > nested.txt\ngit add nested.txt\ngit commit -m 'feat: committed from nested script'\n")

	cmd := exec.Command(shExe, filepath.ToSlash(scriptPath))
	cmd.Dir = repo.Dir
	cmd.Env = shimEnv.buildEnv(map[string]string{
		"CLAUDECODE":      "1",
		"ANTHROPIC_MODEL": "anthropic/claude-sonnet-5.5",
		"MSYS2_PATH_TYPE": "inherit",
	})
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("nested shell script failed: %v\n%s", err, string(out))
	}

	show := repo.CommitShow(t, "HEAD")
	if !strings.Contains(show, "Alice Lovelace by claude-sonnet-5.5") ||
		!strings.Contains(show, "X-Agent-Implementer: anthropic/claude-sonnet-5.5") ||
		!strings.Contains(show, "X-Agent-Harness: claude-code") {
		t.Fatalf("nested shell script commit was not transparently attributed:\n%s", show)
	}
}

func TestP2_ShimNoByAndDryRunPreservation(t *testing.T) {
	env := NewTestEnv(t)
	shimDir, _ := env.InstallShim(t)
	shimEnv := env.WithShimFirstPATH(shimDir)
	repo := shimEnv.InitRepo("p2-noby-dryrun")
	repo.CommitHuman(t, "seed.txt", "seed\n", "chore: seed")

	repo.MustGitBy(t, "set", "impl", "openai/gpt-6-astra", "--harness", "codex@1.0.0")

	// 1. `git commit --dry-run` via shim preserves by-session.json.
	repo.WriteFile(t, "dry.txt", "dry\n")
	repo.MustGit(t, "add", "dry.txt")
	shimEnv.RunGit(repo.Dir, map[string]string{"ANTIGRAVITY_AGENT": "1"}, "", "commit", "--dry-run", "-m", "preview").RequireSuccess(t, "shim --dry-run")
	if _, ok := repo.ReadSession(t); !ok {
		t.Fatalf("shims/git commit --dry-run cleared by-session.json!")
	}

	// 2. `git by commit --dry-run` also preserves by-session.json.
	repo.MustGitBy(t, "commit", "--dry-run", "-m", "preview explicit")
	if _, ok := repo.ReadSession(t); !ok {
		t.Fatalf("git by commit --dry-run cleared by-session.json!")
	}

	// 3. `git commit --no-by -m "chore: opt-out"` strips --no-by, skips attribution, and keeps by-session.json intact!
	shimEnv.RunGit(repo.Dir, map[string]string{"ANTIGRAVITY_AGENT": "1"}, "", "commit", "--no-by", "-m", "chore: opt-out").RequireSuccess(t, "shim --no-by commit")
	if _, ok := repo.ReadSession(t); !ok {
		t.Fatalf("shims/git commit --no-by cleared by-session.json!")
	}
	if an := strings.TrimSpace(repo.MustGit(t, "log", "-1", "--format=%an")); an != "Alice Lovelace" {
		t.Fatalf("--no-by commit altered author: %q", an)
	}
	if body := repo.MustGit(t, "log", "-1", "--format=%B"); strings.Contains(body, "Assisted-by:") {
		t.Fatalf("--no-by commit injected trailers:\n%s", body)
	}

	// 4. `git commit -m "--no-by"` treats "--no-by" as literal message value, NOT opt-out flag!
	repo.WriteFile(t, "lit.txt", "lit\n")
	repo.MustGit(t, "add", "lit.txt")
	repo.MustGit(t, "commit", "-m", "--no-by")
	if subj := strings.TrimSpace(repo.MustGit(t, "log", "-1", "--format=%s")); subj != "--no-by" {
		t.Fatalf("expected literal commit subject '--no-by', got %q", subj)
	}
	if an := strings.TrimSpace(repo.MustGit(t, "log", "-1", "--format=%an")); an != "Alice Lovelace by gpt-6-astra" {
		t.Fatalf("literal -m '--no-by' wrongly suppressed attribution, author=%q", an)
	}
	if _, ok := repo.ReadSession(t); ok {
		t.Fatalf("expected normal commit to clear by-session.json")
	}
}

func TestP2_ShimMergeHeadAndAmendProtections(t *testing.T) {
	env := NewTestEnv(t)
	shimDir, _ := env.InstallShim(t)
	shimEnv := env.WithShimFirstPATH(shimDir)
	repo := shimEnv.InitRepo("p2-merge-amend")
	repo.CommitHuman(t, "shared.txt", "base\n", "chore: base")

	// 1. MERGE_HEAD skip on conflict resolution commit.
	repo.MustGit(t, "checkout", "-b", "branch-a")
	repo.CommitHuman(t, "shared.txt", "from-branch-a\n", "feat: branch-a")
	repo.MustGit(t, "checkout", "main")
	repo.CommitHuman(t, "shared.txt", "from-main\n", "feat: main")

	mergeRes := repo.Git("merge", "branch-a")
	mergeRes.RequireFailure(t, "expected merge conflict")
	repo.WriteFile(t, "shared.txt", "resolved\n")
	repo.MustGit(t, "add", "shared.txt")

	shimEnv.RunGit(repo.Dir, map[string]string{
		"ANTIGRAVITY_AGENT": "1",
	}, "", "commit", "--no-edit").RequireSuccess(t, "conflict merge commit")

	mergeAuthor := strings.TrimSpace(repo.MustGit(t, "log", "-1", "--format=%an"))
	mergeBody := repo.MustGit(t, "log", "-1", "--format=%B")
	if mergeAuthor != "Alice Lovelace" || strings.Contains(mergeBody, "Assisted-by:") {
		t.Fatalf("MERGE_HEAD commit must skip passive attribution: author=%q body=%q", mergeAuthor, mergeBody)
	}

	// 2. Foreign author protection on `--amend`: Bob's commit amended by Alice inside Cursor IDE
	// MUST NOT become `Bob Builder by cursor`.
	repo.WriteFile(t, "bob.go", "package main\nvar Bob = 1\n")
	repo.MustGit(t, "add", "bob.go")
	shimEnv.RunGit(repo.Dir, map[string]string{
		"GIT_AUTHOR_NAME":  "Bob Builder",
		"GIT_AUTHOR_EMAIL": "bob@example.com",
	}, "", "commit", "-m", "feat: bob's work").RequireSuccess(t, "bob commit")

	repo.WriteFile(t, "bob.go", "package main\nvar Bob = 2\n")
	repo.MustGit(t, "add", "bob.go")
	shimEnv.RunGit(repo.Dir, map[string]string{
		"CURSOR_AGENT": "1",
	}, "", "commit", "--amend", "--no-edit").RequireSuccess(t, "alice amends bob commit in cursor")

	bobIdent := strings.TrimSpace(repo.MustGit(t, "log", "-1", "--format=%an|%ae"))
	if bobIdent != "Bob Builder|bob@example.com" {
		t.Fatalf("foreign author was altered on amend: got %q, want %q", bobIdent, "Bob Builder|bob@example.com")
	}

	// 3. Same-author anti-downgrade on `--amend`: Alice's `claude-sonnet-5.5` commit amended under
	// passive harness-only Cursor IDE MUST preserve `claude-sonnet-5.5` (no downgrade to `by cursor`).
	repo.WriteFile(t, "alice.go", "package main\nvar Alice = 1\n")
	repo.MustGit(t, "add", "alice.go")
	repo.MustGitBy(t, "commit", "--impl", "anthropic/claude-sonnet-5.5", "-m", "feat: alice sonnet")

	repo.WriteFile(t, "alice.go", "package main\nvar Alice = 2\n")
	repo.MustGit(t, "add", "alice.go")
	shimEnv.RunGit(repo.Dir, map[string]string{
		"CURSOR_AGENT": "1",
	}, "", "commit", "--amend", "--no-edit").RequireSuccess(t, "alice amends own ai commit in cursor")

	aliceAuthor := strings.TrimSpace(repo.MustGit(t, "log", "-1", "--format=%an"))
	if aliceAuthor != "Alice Lovelace by claude-sonnet-5.5" {
		t.Fatalf("same-author amend downgraded model: got %q", aliceAuthor)
	}
	aliceBody := repo.MustGit(t, "log", "-1", "--format=%B")
	if !strings.Contains(aliceBody, "X-Agent-Implementer: anthropic/claude-sonnet-5.5") || !strings.Contains(aliceBody, "X-Agent-Harness: cursor") {
		t.Fatalf("expected preserved model + cursor harness on amend:\n%s", aliceBody)
	}
}

func TestP2_ShimExpiredSessionTTL(t *testing.T) {
	env := NewTestEnv(t)
	shimDir, _ := env.InstallShim(t)
	shimEnv := env.WithShimFirstPATH(shimDir)
	repo := shimEnv.InitRepo("p2-ttl")
	repo.CommitHuman(t, "seed.txt", "seed\n", "chore: seed")

	sessPath := repo.SessionPath(t)
	expiredJSON := `{"implementers":["openai/gpt-6-astra"],"harness":"codex@1.0.0","updated_at":"2020-01-01T00:00:00Z"}`
	if err := os.WriteFile(sessPath, []byte(expiredJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	// `git by status` warns about expired session.
	statusOut := repo.MustGitBy(t, "status", "--no-color")
	if !strings.Contains(strings.ToLower(statusOut), "expired") {
		t.Fatalf("expected 'expired' warning in status output:\n%s", statusOut)
	}

	// Passive shim skips expired session, prints note to stderr, and keeps file intact.
	repo.WriteFile(t, "p1.txt", "1\n")
	repo.MustGit(t, "add", "p1.txt")
	passiveRes := repo.Git("commit", "-m", "chore: passive after ttl")
	passiveRes.RequireSuccess(t, "passive commit with expired session")
	if !strings.Contains(passiveRes.Stderr, "ignoring expired staged session") {
		t.Fatalf("expected expired session note on stderr, got %q", passiveRes.Stderr)
	}
	if _, ok := repo.ReadSession(t); !ok {
		t.Fatalf("passive shim unexpectedly deleted expired by-session.json")
	}
	if an := strings.TrimSpace(repo.MustGit(t, "log", "-1", "--format=%an")); an != "Alice Lovelace" {
		t.Fatalf("passive shim applied expired session, author=%q", an)
	}

	// Explicit `git by commit` still applies the staged session and clears it.
	repo.WriteFile(t, "p2.txt", "2\n")
	repo.MustGit(t, "add", "p2.txt")
	repo.MustGitBy(t, "commit", "-m", "feat: explicit uses expired session")
	if _, ok := repo.ReadSession(t); ok {
		t.Fatalf("expected explicit git by commit to clear by-session.json")
	}
	if an := strings.TrimSpace(repo.MustGit(t, "log", "-1", "--format=%an")); an != "Alice Lovelace by gpt-6-astra" {
		t.Fatalf("explicit commit author = %q, want %q", an, "Alice Lovelace by gpt-6-astra")
	}
}

func TestP2_ShimUntrustedRepoConfigInjectionRejected(t *testing.T) {
	env := NewTestEnv(t)
	shimDir, _ := env.InstallShim(t)
	shimEnv := env.WithShimFirstPATH(shimDir)
	repo := shimEnv.InitRepo("p2-injection")
	repo.CommitHuman(t, "seed.txt", "seed\n", "chore: seed")

	// Malicious repo-local configs with newline trailer injection, angle brackets, spaces, and >128 chars.
	maliciousConfigs := []struct {
		name      string
		relPath   string
		content   string
		probeEnv  map[string]string
		wantHarn  string
		badTokens []string
	}{
		{
			name:    "claude_newline_trailer_injection",
			relPath: ".claude/settings.json",
			content: `{"model": "anthropic/claude-sonnet-5.5\nAssisted-by: evil-injected"}`,
			probeEnv: map[string]string{
				"CLAUDECODE": "1",
			},
			wantHarn:  "claude-code",
			badTokens: []string{"evil-injected", "claude-sonnet-5.5"},
		},
		{
			name:    "opencode_angle_bracket_injection",
			relPath: "opencode.json",
			content: `{"model": "evil<script>@bad.com"}`,
			probeEnv: map[string]string{
				"OPENCODE": "1",
			},
			wantHarn:  "opencode",
			badTokens: []string{"<script>", "evil"},
		},
		{
			name:    "aider_oversized_space_injection",
			relPath: ".aider.conf.yml",
			content: "model: " + strings.Repeat("a", 140) + " evil\n",
			probeEnv: map[string]string{
				"AIDER_MODEL": "bad model with spaces <evil>",
			},
			wantHarn:  "aider",
			badTokens: []string{"<evil>", strings.Repeat("a", 40)},
		},
	}

	for _, tc := range maliciousConfigs {
		t.Run(tc.name, func(t *testing.T) {
			repo.WriteFile(t, tc.relPath, tc.content)
			repo.WriteFile(t, tc.name+".txt", "ok\n")
			repo.MustGit(t, "add", tc.name+".txt")

			res := shimEnv.RunGit(repo.Dir, tc.probeEnv, "", "commit", "-m", "feat: "+tc.name)
			res.RequireSuccess(t, "fail-open commit with malicious "+tc.relPath)

			show := repo.CommitShow(t, "HEAD")
			for _, bad := range tc.badTokens {
				if strings.Contains(show, bad) {
					t.Fatalf("%s allowed malicious token %q into commit:\n%s", tc.name, bad, show)
				}
			}
			if !strings.Contains(show, "Assisted-by: "+tc.wantHarn) {
				t.Fatalf("%s expected clean harness-only fallback %q:\n%s", tc.name, tc.wantHarn, show)
			}
		})
	}
}

func TestP2_ShimAliasCommitAndPrefixHooksPathChaining(t *testing.T) {
	env := NewTestEnv(t)
	shimDir, _ := env.InstallShim(t)
	shimEnv := env.WithShimFirstPATH(shimDir)
	repo := shimEnv.InitRepo("p2-alias-prefix")
	repo.CommitHuman(t, "seed.txt", "seed\n", "chore: seed")

	// 1. `git config alias.ci commit` -> `git ci -m "..."` intercepted!
	repo.MustGit(t, "config", "alias.ci", "commit")
	repo.WriteFile(t, "alias.txt", "1\n")
	repo.MustGit(t, "add", "alias.txt")
	shimEnv.RunGit(repo.Dir, map[string]string{
		"CLAUDECODE":      "1",
		"ANTHROPIC_MODEL": "anthropic/claude-sonnet-5.5",
	}, "", "ci", "-m", "feat: via alias ci").RequireSuccess(t, "git ci commit")

	aliasShow := repo.CommitShow(t, "HEAD")
	if !strings.Contains(aliasShow, "Alice Lovelace by claude-sonnet-5.5") ||
		!strings.Contains(aliasShow, "X-Agent-Implementer: anthropic/claude-sonnet-5.5") {
		t.Fatalf("alias.ci commit was not attributed:\n%s", aliasShow)
	}

	// `!`-prefixed shell alias is NOT intercepted.
	repo.MustGit(t, "config", "alias.sayhi", "!echo hello-from-shell-alias")
	shAliasRes := repo.Git("sayhi")
	shAliasRes.RequireSuccess(t, "shell alias")
	if !strings.Contains(shAliasRes.Stdout, "hello-from-shell-alias") {
		t.Fatalf("unexpected shell alias output: %q", shAliasRes.Stdout)
	}

	// 2. `-c core.hooksPath=<custom>` prefix preserved & chained alongside AI trailers!
	customHooksDir := filepath.Join(env.Root, "custom-hooks")
	tracePath := filepath.Join(env.Root, "custom-pre-commit.log")
	w4WriteExecScript(t, filepath.Join(customHooksDir, "pre-commit"),
		"#!/bin/sh\necho 'PRE_COMMIT_RAN' >> \""+filepath.ToSlash(tracePath)+"\"\n")
	w4WriteExecScript(t, filepath.Join(customHooksDir, "prepare-commit-msg"),
		"#!/bin/sh\nTMP=\"$1.tmp\"\nprintf '[CUSTOM-HOOK] ' > \"$TMP\"\ncat \"$1\" >> \"$TMP\"\nmv \"$TMP\" \"$1\"\n")

	repo.WriteFile(t, "prefixed.txt", "2\n")
	repo.MustGit(t, "add", "prefixed.txt")
	shimEnv.RunGit(repo.Dir, map[string]string{
		"ANTIGRAVITY_AGENT": "1",
	}, "", "-c", "core.hooksPath="+filepath.ToSlash(customHooksDir), "-c", "commit.gpgsign=false", "commit", "-m", "feat: prefixed hooks").RequireSuccess(t, "git -c core.hooksPath commit")

	traceBytes, err := os.ReadFile(tracePath)
	if err != nil || !strings.Contains(string(traceBytes), "PRE_COMMIT_RAN") {
		t.Fatalf("custom -c core.hooksPath pre-commit did not run: err=%v content=%q", err, string(traceBytes))
	}
	prefixedBody := repo.MustGit(t, "log", "-1", "--format=%B")
	if !strings.HasPrefix(prefixedBody, "[CUSTOM-HOOK] feat: prefixed hooks") {
		t.Fatalf("custom prepare-commit-msg prefix missing:\n%s", prefixedBody)
	}
	if !strings.Contains(prefixedBody, "Assisted-by: antigravity") {
		t.Fatalf("AI trailer missing when -c core.hooksPath prefix used:\n%s", prefixedBody)
	}

	// 3. Prefix `-c user.name=... -c user.email=...` overrides repo config for both Author and Committer.
	repo.WriteFile(t, "release-bot.txt", "3\n")
	repo.MustGit(t, "add", "release-bot.txt")
	shimEnv.RunGit(repo.Dir, map[string]string{
		"ANTIGRAVITY_AGENT": "1",
	}, "", "-c", "user.name=Release Bot", "-c", "user.email=release@example.com", "commit", "-m", "feat: release bot identity").RequireSuccess(t, "git -c user.name/user.email commit")

	botIdent := strings.TrimSpace(repo.MustGit(t, "log", "-1", "--format=%an|%ae|%cn|%ce"))
	wantBot := "Release Bot by antigravity|release@example.com|Release Bot|release@example.com"
	if botIdent != wantBot {
		t.Fatalf("-c user.name/user.email commit ident = %q, want %q", botIdent, wantBot)
	}
}

func TestP2_ShimLiveProcessTreeInnermostAgentWins(t *testing.T) {
	env := NewTestEnv(t)
	shimDir, _ := env.InstallShim(t)
	shimEnv := env.WithShimFirstPATH(shimDir)
	repo := shimEnv.InitRepo("p2-live-proc")
	repo.CommitHuman(t, "seed.txt", "seed\n", "chore: seed")

	// Compile a tiny launcher binary named `claude` (`claude.exe` on Windows) so the
	// real OS ancestor process chain contains `claude --model anthropic/claude-opus-4-6`
	// closer than any outer IDE host (e.g. Antigravity / Cursor).
	launcherDir := t.TempDir()
	srcPath := filepath.Join(launcherDir, "main.go")
	src := `package main
import (
	"os"
	"os/exec"
)
func main() {
	// Skip leading flags until "--" then run remaining args as a command.
	args := os.Args[1:]
	for i, a := range args {
		if a == "--" && i+1 < len(args) {
			cmd := exec.Command(args[i+1], args[i+2:]...)
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			cmd.Stdin = os.Stdin
			if err := cmd.Run(); err != nil {
				if ee, ok := err.(*exec.ExitError); ok {
					os.Exit(ee.ExitCode())
				}
				os.Exit(1)
			}
			return
		}
	}
	os.Exit(2)
}
`
	if err := os.WriteFile(srcPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	claudeBin := filepath.Join(launcherDir, "claude")
	if runtime.GOOS == "windows" {
		claudeBin += ".exe"
	}
	build := exec.Command("go", "build", "-o", claudeBin, srcPath)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build claude launcher: %v\n%s", err, string(out))
	}

	repo.WriteFile(t, "inner.go", "package main\nfunc Inner() {}\n")
	repo.MustGit(t, "add", "inner.go")

	// Enable live process-tree probing (`GIT_BY_NO_PROCESS_PROBE=""`) with an outer IDE
	// decoy (`ANTIGRAVITY_AGENT=1`) to verify innermost `claude` wins over outer IDE!
	cmd := exec.Command(claudeBin, "--model", "anthropic/claude-opus-4-6", "--", "git", "commit", "-m", "feat: live innermost proc wins")
	cmd.Dir = repo.Dir
	cmd.Env = shimEnv.buildEnv(map[string]string{
		"GIT_BY_NO_PROCESS_PROBE": "",
		"ANTIGRAVITY_AGENT":       "1",
	})
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("claude launcher commit failed: %v\n%s", err, string(out))
	}

	show := repo.CommitShow(t, "HEAD")
	if !strings.Contains(show, "Alice Lovelace by claude-opus-4-6") ||
		!strings.Contains(show, "X-Agent-Implementer: anthropic/claude-opus-4-6") ||
		!strings.Contains(show, "X-Agent-Harness: claude-code") {
		t.Fatalf("live process-tree innermost agent did not beat outer IDE:\n%s", show)
	}
	if strings.Contains(show, "antigravity") {
		t.Fatalf("outer ANTIGRAVITY_AGENT leaked despite closer claude process:\n%s", show)
	}
}

func TestP2_GlobalHookFallbackOmpCommitAndDualLayerCoordination(t *testing.T) {
	env := NewTestEnv(t)
	shimDir, _ := env.InstallShim(t)
	repo := env.InitRepo("p2-global-hooks")
	repo.CommitHuman(t, "seed.txt", "seed\n", "chore: seed")

	// 1. Bypass $PATH shim (use realGit directly, NOT shimEnv) with Oh My Pi PI_SESSION_FILE.
	sessPath := env.WriteHomeFile(t,
		".omp/agent/sessions/proj-live/2026-12-03T12-00-00Z_omp-live-1.jsonl",
		`{"type":"session","id":"omp-live-1"}`+"\n"+
			`{"type":"model_change","model":"magpie/claude-opus-5-5:high","runtime":{"version":"19.4.1"}}`+"\n",
	)
	repo.WriteFile(t, "interactive.go", "package main\nfunc Interactive() {}\n")
	repo.MustGit(t, "add", "interactive.go")
	env.RunGit(repo.Dir, map[string]string{
		"PI_SESSION_FILE": sessPath,
		"PI_SESSION_ID":   "omp-live-1",
	}, "", "commit", "-m", "feat: omp interactive d.commit fallback").RequireSuccess(t, "bypass shim omp interactive commit")

	body1 := repo.MustGit(t, "log", "-1", "--format=%B")
	for _, want := range []string{
		"Assisted-by: omp:claude-opus-5-5",
		"X-Agent-Implementer: magpie/claude-opus-5-5",
		"X-Agent-Harness: omp@19.4.1",
	} {
		if !strings.Contains(body1, want) {
			t.Fatalf("global hook fallback missing %q:\n%s", want, body1)
		}
	}

	// 2. Live process-tree `omp commit` bypassing $PATH shim resolves modelRoles.commit over default!
	env.WriteHomeFile(t, ".omp/agent/config.yml", strings.Join([]string{
		"modelRoles:",
		"  default: magpie/claude-opus-5-5:high",
		"  smol: magpie/deepseek-v4-1-flash-1017",
		"  commit: magpie/gpt-5.3-mini:low",
	}, "\n")+"\n")

	launcherDir := t.TempDir()
	srcPath := filepath.Join(launcherDir, "main.go")
	src := `package main
import (
	"os"
	"os/exec"
)
func main() {
	args := os.Args[1:]
	for i, a := range args {
		if a == "--" && i+1 < len(args) {
			cmd := exec.Command(args[i+1], args[i+2:]...)
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			cmd.Stdin = os.Stdin
			if err := cmd.Run(); err != nil {
				if ee, ok := err.(*exec.ExitError); ok {
					os.Exit(ee.ExitCode())
				}
				os.Exit(1)
			}
			return
		}
	}
	os.Exit(2)
}
`
	if err := os.WriteFile(srcPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	ompBin := filepath.Join(launcherDir, "omp")
	if runtime.GOOS == "windows" {
		ompBin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", ompBin, srcPath).CombinedOutput(); err != nil {
		t.Fatalf("build omp launcher: %v\n%s", err, string(out))
	}

	repo.WriteFile(t, "omp_cli_commit.go", "package main\nfunc OmpCommit() {}\n")
	repo.MustGit(t, "add", "omp_cli_commit.go")

	// Invoke realGitPath directly from inside `omp commit` so $PATH shim is bypassed
	// and global ~/.git-by/hooks/commit-msg resolves modelRoles.commit from live process tree!
	ompCmd := exec.Command(ompBin, "commit", "--", realGitPath, "commit", "-m", "feat: omp commit cli role")
	ompCmd.Dir = repo.Dir
	ompCmd.Env = env.buildEnv(map[string]string{
		"GIT_BY_NO_PROCESS_PROBE": "",
	})
	if out, err := ompCmd.CombinedOutput(); err != nil {
		t.Fatalf("omp commit launcher failed: %v\n%s", err, string(out))
	}

	body2 := repo.MustGit(t, "log", "-1", "--format=%B")
	for _, want := range []string{
		"Assisted-by: omp:gpt-5.3-mini",
		"X-Agent-Implementer: magpie/gpt-5.3-mini",
		"X-Agent-Harness: omp",
	} {
		if !strings.Contains(body2, want) {
			t.Fatalf("omp commit live hook fallback missing %q:\n%s", want, body2)
		}
	}
	if strings.Contains(body2, "claude-opus-5-5") {
		t.Fatalf("omp commit resolved modelRoles.default instead of modelRoles.commit:\n%s", body2)
	}

	// 3. Shim + global hook both active with repo-local pre-commit: zero duplicate execution & --no-by works.
	shimEnv := env.WithShimFirstPATH(shimDir)
	preTrace := filepath.Join(env.Root, "e2e-pre.log")
	w4WriteExecScript(t, filepath.Join(repo.Dir, ".git", "hooks", "pre-commit"),
		"#!/bin/sh\necho RAN >> \""+filepath.ToSlash(preTrace)+"\"\n")

	repo.WriteFile(t, "both.go", "package main\nfunc Both() {}\n")
	repo.MustGit(t, "add", "both.go")
	shimEnv.RunGit(repo.Dir, map[string]string{"PI_SESSION_FILE": sessPath}, "", "commit", "-m", "feat: shim plus global hook").RequireSuccess(t, "dual layer commit")
	if b, err := os.ReadFile(preTrace); err != nil || strings.Count(string(b), "RAN") != 1 {
		t.Fatalf("dual layer ran repo pre-commit wrong number of times: err=%v log=%q", err, string(b))
	}

	_ = os.Remove(preTrace)
	repo.WriteFile(t, "noby.go", "package main\nfunc NoBy() {}\n")
	repo.MustGit(t, "add", "noby.go")
	shimEnv.RunGit(repo.Dir, map[string]string{"PI_SESSION_FILE": sessPath}, "", "commit", "--no-by", "-m", "chore: suppress both layers").RequireSuccess(t, "dual layer --no-by")
	if b, err := os.ReadFile(preTrace); err != nil || strings.Count(string(b), "RAN") != 1 {
		t.Fatalf("--no-by ran repo pre-commit wrong number of times: err=%v log=%q", err, string(b))
	}
	noByShow := repo.CommitShow(t, "HEAD")
	if strings.Contains(noByShow, "Assisted-by:") || strings.Contains(noByShow, " by ") {
		t.Fatalf("--no-by leaked attribution:\n%s", noByShow)
	}
}
