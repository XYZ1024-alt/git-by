//go:build e2e

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// --- Tier 4: 6 Real-World End-User Scenarios ---

func TestTier4_T4_01_MultiAgentRelayFailedHookUnsetBlameLog(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("t4-01")
	baseSHA := repo.CommitHuman(t, "calc.go", "package calc\n\nfunc Base() int { return 1 }\n", "chore: initial calc")

	// Install custom pre-commit lint hook that fails when staged calc.go contains BAD_TOKEN.
	preCommitPath := filepath.Join(repo.Dir, ".git", "hooks", "pre-commit")
	w4WriteExecScript(t, preCommitPath, `#!/bin/sh
if git diff --cached -- calc.go | grep -q "BAD_TOKEN"; then
  echo "lint failed: BAD_TOKEN found in calc.go" >&2
  exit 1
fi
exit 0
`)

	// Multi-agent relay: Antigravity (orch+plan), Claude Sonnet (impl), Gemini/GPT (rev).
	repo.MustGitBy(t, "set", "orch", "anthropic/claude-opus-5.5", "--harness", "antigravity@2.0")
	repo.MustGitBy(t, "set", "plan", "openai/gpt-6.2-astra")
	repo.MustGitBy(t, "set", "impl", "anthropic/claude-sonnet-5.5", "--tool", "go-test", "--tool", "golangci-lint")
	repo.MustGitBy(t, "set", "rev", "openai/gpt-6-astra")

	// First commit attempt fails pre-commit hook; session MUST remain preserved.
	repo.WriteFile(t, "calc.go", "package calc\n\nfunc Base() int { return 1 }\n// BAD_TOKEN\nfunc Add(a, b int) int { return a + b }\n")
	repo.MustGit(t, "add", "calc.go")

	failedCommit := repo.GitBy("commit", "-m", "feat: add calc")
	failedCommit.RequireFailure(t, "git by commit blocked by failing pre-commit lint hook")
	if !strings.Contains(failedCommit.Combined(), "BAD_TOKEN") {
		t.Errorf("expected pre-commit hook failure message in stderr, got:\n%s", failedCommit.Combined())
	}

	sessAfterFail, exists := repo.ReadSession(t)
	if !exists {
		t.Fatalf("by-session.json was lost on failed pre-commit hook!")
	}
	if sessAfterFail["orchestrator"] != "anthropic/claude-opus-5.5" ||
		sessAfterFail["planner"] != "openai/gpt-6.2-astra" ||
		sessAfterFail["reviewer"] != "openai/gpt-6-astra" ||
		sessAfterFail["harness"] != "antigravity@2.0" {
		t.Fatalf("by-session.json corrupted after failed hook: %v", sessAfterFail)
	}
	if tools := w4SliceStrings(sessAfterFail, "tools"); len(tools) != 2 {
		t.Fatalf("expected 2 tools preserved in session, got %v", tools)
	}

	// Developer fixes file and swaps reviewer via unset rev + set rev.
	repo.WriteFile(t, "calc.go", "package calc\n\nfunc Base() int { return 1 }\nfunc Add(a, b int) int { return a + b }\n")
	repo.MustGit(t, "add", "calc.go")
	repo.MustGitBy(t, "unset", "rev")
	repo.MustGitBy(t, "set", "rev", "google/gemini-4-carbon")

	statusOut := repo.MustGitBy(t, "status", "--no-color")
	if !strings.Contains(statusOut, "X-Agent-Reviewer: google/gemini-4-carbon") {
		t.Errorf("status did not reflect swapped reviewer:\n%s", statusOut)
	}

	// Retry commit succeeds and clears session.
	repo.MustGitBy(t, "commit", "-m", "feat: add calc")
	if _, stillExists := repo.ReadSession(t); stillExists {
		t.Errorf("expected by-session.json cleared after successful retry commit")
	}
	featSHA := repo.HeadSHA(t)

	show := repo.CommitShow(t, featSHA)
	if !w4HasHeader(show, "Author", "Alice Lovelace by claude-sonnet-5.5 <alice@example.com>") {
		t.Errorf("retry commit missing expected Author header:\n%s", show)
	}
	for _, want := range []string{
		"Assisted-by: antigravity:claude-sonnet-5.5 [go-test] [golangci-lint]",
		"X-Agent-Orchestrator: anthropic/claude-opus-5.5",
		"X-Agent-Planner: openai/gpt-6.2-astra",
		"X-Agent-Implementer: anthropic/claude-sonnet-5.5",
		"X-Agent-Reviewer: google/gemini-4-carbon",
		"X-Agent-Harness: antigravity@2.0",
	} {
		if !strings.Contains(show, want) {
			t.Errorf("retry commit missing %q:\n%s", want, show)
		}
	}

	// Audit via check, log --tool, and blame.
	repo.MustGitBy(t, "check", baseSHA+".."+featSHA)

	logTool := repo.MustGitBy(t, "log", "--tool", "golangci-lint", "--oneline")
	if !strings.Contains(logTool, featSHA[:7]) || strings.Contains(logTool, baseSHA[:7]) {
		t.Errorf("log --tool golangci-lint mismatch:\n%s", logTool)
	}

	blameOut := repo.MustGitBy(t, "blame", "--no-color", "calc.go")
	lines := w4RepoLines(blameOut)
	var sawBaseHuman, sawAddAI bool
	for _, l := range lines {
		if strings.Contains(l, "func Base()") && strings.Contains(l, "Alice") && !strings.Contains(l, "claude-sonnet-5.5") {
			sawBaseHuman = true
		}
		if strings.Contains(l, "func Add(") && strings.Contains(l, "claude-sonnet-5.5") {
			sawAddAI = true
		}
	}
	if !sawBaseHuman || !sawAddAI {
		t.Errorf("blame calc.go mismatch (sawBaseHuman=%v sawAddAI=%v):\n%s", sawBaseHuman, sawAddAI, blameOut)
	}
}

func TestTier4_T4_02_LinuxKernelStrictAuthorCompliance(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("t4-02")
	repo.CommitHuman(t, "MAINTAINERS", "Alice Lovelace <alice@example.com>\n", "docs: maintainers")

	// Maintainer enforces strict author preservation.
	repo.MustGit(t, "config", "by.author", "off")
	repo.MustGit(t, "checkout", "-b", "pr")

	// Compliant Linux Kernel style commit via set + status + commit.
	repo.MustGitBy(t, "set", "impl", "openai/gpt-6-astra", "--harness", "pi@1.0.0", "--tool", "go-test")
	statusOut := repo.MustGitBy(t, "status", "--no-color")
	if !strings.Contains(statusOut, "Alice Lovelace <alice@example.com>") || strings.Contains(statusOut, "by gpt-6-astra") {
		t.Errorf("status with by.author off should preview untouched human Author:\n%s", statusOut)
	}
	if !strings.Contains(statusOut, "Assisted-by: pi:gpt-6-astra [go-test]") {
		t.Errorf("status with by.author off missing trailers preview:\n%s", statusOut)
	}

	repo.WriteFile(t, "good.go", "package kernel\nfunc Good() {}\n")
	repo.MustGit(t, "add", "good.go")
	repo.MustGitBy(t, "commit", "-m", "net: kernel compliant patch")
	goodSHA := repo.HeadSHA(t)

	if got := strings.TrimSpace(repo.MustGit(t, "log", "-1", "--format=%an")); got != "Alice Lovelace" {
		t.Fatalf("by.author off altered Author: %q", got)
	}

	// Contributor 2 accidentally commits with AI Co-authored-by trailer.
	badSHA := repo.CommitDated(
		t,
		"bad.go",
		"package kernel\nfunc Bad() {}\n",
		"net: accidental bot co-author",
		"Alice Lovelace by claude-sonnet-5.5",
		"alice@example.com",
		"",
		"Co-authored-by: Claude <claude@anthropic.com>",
	)

	// CI check catches ONLY the bad commit on main..HEAD.
	ciFail := repo.GitBy("check", "main..HEAD")
	ciFail.RequireFailure(t, "CI git by check main..HEAD with bad Co-authored-by")
	if !strings.Contains(ciFail.Combined(), badSHA[:7]) {
		t.Errorf("check output did not name bad commit %s:\n%s", badSHA[:7], ciFail.Combined())
	}
	if strings.Contains(ciFail.Combined(), goodSHA[:7]) {
		t.Errorf("check output falsely flagged compliant commit %s:\n%s", goodSHA[:7], ciFail.Combined())
	}

	// Contributor fixes commit: strip bot Co-authored-by/author suffix with --clear-trailers --amend,
	// then inject compliant trailers via --trailers-only --amend.
	repo.MustGitBy(t, "commit", "--clear-trailers", "--amend", "-m", "net: clean kernel patch")
	repo.MustGitBy(t, "commit", "--trailers-only", "--impl", "anthropic/claude-sonnet-5.5", "--harness", "claude-code@1.0.0", "--amend", "--no-edit")

	fixedShow := repo.CommitShow(t, "HEAD")
	if !w4HasHeader(fixedShow, "Author", "Alice Lovelace <alice@example.com>") {
		t.Errorf("amended commit author not restored to clean human name:\n%s", fixedShow)
	}
	if strings.Contains(fixedShow, "Co-authored-by") {
		t.Errorf("amended commit still contains Co-authored-by:\n%s", fixedShow)
	}
	if !strings.Contains(fixedShow, "Assisted-by: claude-code:claude-sonnet-5.5") ||
		!strings.Contains(fixedShow, "X-Agent-Implementer: anthropic/claude-sonnet-5.5") {
		t.Errorf("amended commit missing canonical trailers:\n%s", fixedShow)
	}

	// CI re-runs check and passes cleanly.
	repo.MustGitBy(t, "check", "main..HEAD")
}

func TestTier4_T4_03_DeterministicAgentSandboxZeroMCP(t *testing.T) {
	env := NewTestEnv(t)
	shimDir, _ := env.InstallShim(t)
	shimEnv := env.WithShimFirstPATH(shimDir)
	repo := shimEnv.InitRepo("t4-03")
	repo.CommitHuman(t, "README.md", "# Sandbox\n", "chore: init")

	// 1) Zero-MCP verification on setup/help/doctor outputs.
	for _, args := range [][]string{{"help"}, {"setup", "--help"}, {"doctor", "--no-color"}} {
		res := repo.GitBy(args...)
		res.RequireSuccess(t, "git by "+strings.Join(args, " "))
		// Redact t.TempDir() path because it embeds this test's own function name ("...ZeroMCP").
		sanitized := strings.ReplaceAll(res.Combined(), env.Root, "<TMP>")
		sanitized = strings.ReplaceAll(sanitized, filepath.ToSlash(env.Root), "<TMP>")
		if strings.Contains(strings.ToLower(sanitized), "mcp") {
			t.Errorf("git by %v contains forbidden MCP reference:\n%s", args, res.Combined())
		}
	}

	// 2) Doctor verifies healthy shim setup.
	docOut := repo.MustGitBy(t, "doctor", "--strict", "--no-color")
	if !strings.Contains(docOut, "All health checks passed") {
		t.Errorf("doctor failed health check on fresh shim setup:\n%s", docOut)
	}

	// 3) Transparent plain `git commit` inside Claude Code environment.
	repo.WriteFile(t, "sandbox.go", "package sandbox\nfunc Claude() {}\n")
	repo.MustGit(t, "add", "sandbox.go")
	shimEnv.RunGit(repo.Dir, map[string]string{
		"CLAUDECODE":      "1",
		"ANTHROPIC_MODEL": "anthropic/claude-sonnet-5.5",
	}, "", "commit", "-m", "feat: claude sandbox").RequireSuccess(t, "claude shim commit")

	// 4) Transparent plain `git commit` inside Codex environment.
	repo.WriteFile(t, "codex.go", "package sandbox\nfunc Codex() {}\n")
	repo.MustGit(t, "add", "codex.go")
	shimEnv.RunGit(repo.Dir, map[string]string{
		"CODEX_SANDBOX": "workspace-write",
		"OPENAI_MODEL":  "openai/gpt-6-astra",
	}, "", "commit", "-m", "feat: codex sandbox").RequireSuccess(t, "codex shim commit")

	// 5) Transparent plain `git commit` inside harness-only Cursor IDE environment.
	repo.WriteFile(t, "cursor.go", "package sandbox\nfunc Cursor() {}\n")
	repo.MustGit(t, "add", "cursor.go")
	shimEnv.RunGit(repo.Dir, map[string]string{
		"CURSOR_AGENT": "1",
	}, "", "commit", "-m", "feat: cursor sandbox").RequireSuccess(t, "cursor shim commit")

	cursorShow := repo.CommitShow(t, "HEAD")
	if !strings.Contains(cursorShow, "Alice Lovelace by cursor") || !strings.Contains(cursorShow, "Assisted-by: cursor") {
		t.Errorf("expected harness-only attribution for cursor commit:\n%s", cursorShow)
	}
	if strings.Contains(cursorShow, "X-Agent-Implementer:") {
		t.Errorf("harness-only cursor commit must not forge X-Agent-Implementer:\n%s", cursorShow)
	}

	// 6) Stats attributes all 3 AI commits accurately without polluting Implementers with harness names.
	statsJSON := repo.MustGitBy(t, "stats", "--json")
	var rep w4StatsJSON
	AssertValidJSON(t, []byte(statsJSON), &rep)
	if rep.AI.Commits != 3 {
		t.Errorf("expected 3 AI commits in stats, got %d:\n%s", rep.AI.Commits, statsJSON)
	}
	for _, h := range []string{"claude-code", "codex", "cursor"} {
		if _, ok := w4FindMetric(rep.Harnesses, h); !ok {
			t.Errorf("stats missing harness %q: %+v", h, rep.Harnesses)
		}
	}
	if _, ok := w4FindMetric(rep.Implementers, "claude-sonnet-5.5"); !ok {
		t.Errorf("stats missing claude-sonnet-5.5: %+v", rep.Implementers)
	}
	if _, ok := w4FindMetric(rep.Implementers, "gpt-6-astra"); !ok {
		t.Errorf("stats missing gpt-6-astra: %+v", rep.Implementers)
	}
	if _, leaked := w4FindMetric(rep.Implementers, "cursor"); leaked {
		t.Errorf("harness-only cursor polluted stats.implementers: %+v", rep.Implementers)
	}
}

func TestTier4_T4_04_MonorepoEngineeringAuditAndTelemetry(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("t4-04")

	// Week 1 (pre-tag)
	repo.CommitDated(t, "services/auth/handler.go", "package auth\nfunc BaseAuth() {}\n", "chore(auth): base",
		"Alice Lovelace", "alice@example.com", "2026-01-05T10:00:00Z")
	repo.CommitDated(t, "services/billing/invoice.go", "package billing\nfunc Init() {}\n", "feat(billing): init",
		"Alice Lovelace by gpt-6-astra", "alice@example.com", "2026-01-07T10:00:00Z",
		"Assisted-by: pi:gpt-6-astra [vitest]", "X-Agent-Implementer: openai/gpt-6-astra", "X-Agent-Harness: pi@1.0.0")
	repo.MustGit(t, "tag", "-a", "v0.1.0", "-m", "v0.1.0")

	// Week 2 (post-tag): legacy Assisted-by-only commit in services/auth (5 added lines) + billing commit
	repo.CommitDated(t, "services/auth/handler.go",
		"package auth\nfunc BaseAuth() {}\nfunc Login() {\n\t_ = 1\n\t_ = 2\n\t_ = 3\n}\n",
		"feat(auth): login legacy assisted-by",
		"Alice Lovelace", "alice@example.com", "2026-01-13T10:00:00Z",
		"Assisted-by: pi:gpt-6-astra [go-test]", "X-Agent-Harness: pi@1.0.0")
	repo.CommitDated(t, "services/billing/invoice.go",
		"package billing\nfunc Init() {}\nfunc Charge() {\n\t_ = 1\n}\n",
		"feat(billing): charge",
		"Alice Lovelace by gpt-6-astra", "alice@example.com", "2026-01-15T10:00:00Z",
		"Assisted-by: cursor:gpt-6-astra [vitest]", "X-Agent-Implementer: openai/gpt-6-astra", "X-Agent-Harness: cursor@1.0.0")

	// Week 3 (post-tag): Claude Sonnet in services/auth (4 lines) + human docs commit
	repo.CommitDated(t, "services/auth/handler.go",
		"package auth\nfunc BaseAuth() {}\nfunc Login() {\n\t_ = 1\n\t_ = 2\n\t_ = 3\n}\nfunc VerifyPKCE() {\n\t_ = 4\n\t_ = 5\n}\n",
		"feat(auth): pkce",
		"Alice Lovelace by claude-sonnet-5.5", "alice@example.com", "2026-01-21T10:00:00Z",
		"Assisted-by: pi:claude-sonnet-5.5 [go-test] [golangci-lint]", "X-Agent-Implementer: anthropic/claude-sonnet-5.5", "X-Agent-Harness: pi@1.1.0")
	repo.CommitDated(t, "docs/guide.md", "# Auth Guide\n\nDocs.\n", "docs: auth guide",
		"Alice Lovelace", "alice@example.com", "2026-01-22T10:00:00Z")

	// Week 4 (post-tag): Human commit (2 lines) + AI commit (3 lines) in services/auth
	repo.CommitDated(t, "services/auth/handler.go",
		"package auth\nfunc BaseAuth() {}\nfunc Login() {\n\t_ = 1\n\t_ = 2\n\t_ = 3\n}\nfunc VerifyPKCE() {\n\t_ = 4\n\t_ = 5\n}\nfunc HumanAudit() {}\n",
		"fix(auth): human audit",
		"Alice Lovelace", "alice@example.com", "2026-01-28T10:00:00Z")
	repo.CommitDated(t, "services/auth/handler.go",
		"package auth\nfunc BaseAuth() {}\nfunc Login() {\n\t_ = 1\n\t_ = 2\n\t_ = 3\n}\nfunc VerifyPKCE() {\n\t_ = 4\n\t_ = 5\n}\nfunc HumanAudit() {}\nfunc Logout() {\n\t_ = 6\n}\n",
		"feat(auth): logout",
		"Alice Lovelace by gpt-6-astra", "alice@example.com", "2026-01-29T10:00:00Z",
		"Assisted-by: claude-code:gpt-6-astra [go-test]", "X-Agent-Implementer: openai/gpt-6-astra", "X-Agent-Harness: claude-code@1.0.0")

	trendFlag := env.DiscoverFlag(t, "stats", "--trend", "--trends")
	normArgs := w4StatsNormalizeArgs(t, env)

	baseArgs := []string{"stats", "v0.1.0..HEAD", "--path", "services/auth", trendFlag, "week"}
	baseArgs = append(baseArgs, normArgs...)

	// 1) JSON verification
	jsonArgs := append(append([]string(nil), baseArgs...), "--json")
	jsonOut := repo.MustGitBy(t, jsonArgs...)
	var rep w4StatsJSON
	AssertValidJSON(t, []byte(jsonOut), &rep)
	if rep.TotalCommits != 4 || rep.AI.Commits != 3 || rep.Human.Commits != 1 {
		t.Fatalf("auth stats v0.1.0..HEAD mismatch: total=%d ai=%d human=%d\n%s",
			rep.TotalCommits, rep.AI.Commits, rep.Human.Commits, jsonOut)
	}
	if len(rep.Trends) < 3 {
		t.Errorf("expected >=3 weekly trend buckets, got %d", len(rep.Trends))
	}
	goTest, ok := w4FindMetric(rep.Tools, "go-test")
	if !ok || goTest.Commits != 3 {
		t.Errorf("expected go-test count=3, got %+v", rep.Tools)
	}
	lint, ok := w4FindMetric(rep.Tools, "golangci-lint")
	if !ok || lint.Commits != 1 {
		t.Errorf("expected golangci-lint count=1, got %+v", rep.Tools)
	}
	if _, bad := w4FindMetric(rep.Tools, "vitest"); bad {
		t.Errorf("vitest from services/billing leaked into services/auth stats: %+v", rep.Tools)
	}
	piH, ok := w4FindMetric(rep.Harnesses, "pi")
	if !ok || piH.Commits != 2 {
		t.Errorf("expected normalized harness pi count=2, got %+v", rep.Harnesses)
	}
	gptM, ok := w4FindMetric(rep.Implementers, "gpt-6-astra")
	if !ok || gptM.Commits != 2 {
		t.Errorf("expected normalized gpt-6-astra count=2, got %+v", rep.Implementers)
	}
	gptLOC := gptM.Lines
	if gptLOC == 0 {
		gptLOC = gptM.Additions + gptM.Deletions
	}
	if gptLOC != 8 {
		t.Errorf("expected gpt-6-astra LOC=8 (5+3), got %+v", gptM)
	}
	claudeM, ok := w4FindMetric(rep.Implementers, "claude-sonnet-5.5")
	if !ok || claudeM.Commits != 1 {
		t.Errorf("expected claude-sonnet-5.5 count=1, got %+v", rep.Implementers)
	}

	// 2) Terminal sparkline + --format md + full SVG card + Shields badge
	termArgs := append(append([]string(nil), baseArgs...), "--no-color")
	termOut := repo.MustGitBy(t, termArgs...)
	if !ContainsSparkline(termOut) {
		t.Errorf("expected weekly sparkline in terminal stats:\n%s", termOut)
	}

	mdArgs := append(append([]string(nil), baseArgs...), "--format", "md")
	mdOut := repo.MustGitBy(t, mdArgs...)
	if HasANSI(mdOut) {
		t.Errorf("--format md emitted ANSI escapes")
	}
	if !strings.Contains(mdOut, "|") || !strings.Contains(mdOut, "go-test") {
		t.Errorf("--format md missing expected Markdown table / tool metrics:\n%s", mdOut)
	}

	cardPath := filepath.Join(env.Root, "auth-card.svg")
	svgArgs := append(append([]string(nil), baseArgs...), "--badge", cardPath)
	repo.MustGitBy(t, svgArgs...)
	cardBytes, err := os.ReadFile(cardPath)
	if err != nil {
		t.Fatalf("read auth-card.svg: %v", err)
	}
	AssertValidXML(t, cardBytes)
	if !strings.Contains(string(cardBytes), "<svg") {
		t.Errorf("auth-card.svg missing <svg")
	}

	shieldsBytes := w4GenerateShieldsBadge(t, env, repo.Dir, filepath.Join(env.Root, "auth-shields.svg"), "v0.1.0..HEAD", "--path", "services/auth")
	w4AssertCompactShieldsSVG(t, shieldsBytes)

	// 3) Blame on services/auth/handler.go
	blameOut := repo.MustGitBy(t, "blame", "--no-color", "services/auth/handler.go")
	lines := w4RepoLines(blameOut)
	var sawBase, sawLogin, sawPKCE, sawHumanAudit bool
	for _, l := range lines {
		if strings.Contains(l, "func BaseAuth()") && strings.Contains(l, "Alice") {
			sawBase = true
		}
		if strings.Contains(l, "func Login()") && strings.Contains(l, "gpt-6-astra") {
			sawLogin = true
		}
		if strings.Contains(l, "func VerifyPKCE()") && strings.Contains(l, "claude-sonnet-5.5") {
			sawPKCE = true
		}
		if strings.Contains(l, "func HumanAudit()") && strings.Contains(l, "Alice") && !strings.Contains(l, "gpt-6-astra") && !strings.Contains(l, "claude-sonnet-5.5") {
			sawHumanAudit = true
		}
	}
	if !sawBase || !sawLogin || !sawPKCE || !sawHumanAudit {
		t.Errorf("blame services/auth/handler.go attribution incomplete (base=%v login=%v pkce=%v human=%v):\n%s",
			sawBase, sawLogin, sawPKCE, sawHumanAudit, blameOut)
	}
}

func TestTier4_T4_05_MultiRepoProfileREADMEAndOnboarding(t *testing.T) {
	env := NewTestEnv(t)
	frontend := env.InitRepo("frontend")
	backend := env.InitRepo("backend")
	cliRepo := env.InitRepo("cli")

	frontend.CommitDated(t, "app.tsx", "export const App = () => null;\n", "chore: init fe", "Alice Lovelace", "alice@example.com", "2026-01-10T10:00:00Z")
	frontend.CommitDated(t, "btn.tsx", "export const Btn = () => <button/>;\n", "feat: button", "Alice Lovelace by claude-sonnet-5.5", "alice@example.com", "2026-02-05T10:00:00Z",
		"Assisted-by: cursor:claude-sonnet-5.5 [vitest]", "X-Agent-Implementer: anthropic/claude-sonnet-5.5", "X-Agent-Harness: cursor@1.0.0")

	backend.CommitDated(t, "srv.go", "package srv\n", "chore: init be", "Alice Lovelace", "alice@example.com", "2026-01-12T10:00:00Z")
	backend.CommitDated(t, "api.go", "package srv\nfunc API() {}\n", "feat: api", "Alice Lovelace by gpt-6-astra", "alice@example.com", "2026-02-12T10:00:00Z",
		"Assisted-by: pi:gpt-6-astra [go-test]", "X-Agent-Implementer: openai/gpt-6-astra", "X-Agent-Harness: pi@1.0.0")

	cliRepo.CommitDated(t, "main.go", "package main\nfunc main() {}\n", "feat: cli", "Alice Lovelace by gpt-6-astra", "alice@example.com", "2026-02-20T10:00:00Z",
		"Assisted-by: claude-code:gpt-6-astra [golangci-lint]", "X-Agent-Implementer: openai/gpt-6-astra", "X-Agent-Harness: claude-code@1.0.0")

	dirs := []string{frontend.Dir, backend.Dir, cliRepo.Dir}

	// 1) Multi-repo JSON, Markdown, SVG Card, Shields badge
	jsonRes := w4RunMultiRepoStats(t, env, dirs, "--json")
	jsonRes.RequireSuccess(t, "multi-repo stats --json")
	var rep w4StatsJSON
	AssertValidJSON(t, []byte(jsonRes.Stdout), &rep)
	if rep.TotalCommits != 5 || rep.AI.Commits != 3 || rep.Human.Commits != 2 {
		t.Errorf("3-repo totals mismatch: total=%d ai=%d human=%d\n%s",
			rep.TotalCommits, rep.AI.Commits, rep.Human.Commits, jsonRes.Stdout)
	}
	if len(rep.Repos) != 3 {
		t.Errorf("expected 3 repos in multi-repo JSON report, got %d (%s)", len(rep.Repos), jsonRes.Stdout)
	}

	mdRes := w4RunMultiRepoStats(t, env, dirs, "--format", "md")
	mdRes.RequireSuccess(t, "multi-repo stats --format md")
	if HasANSI(mdRes.Stdout) {
		t.Errorf("multi-repo --format md emitted ANSI escapes")
	}
	for _, repoName := range []string{"frontend", "backend", "cli"} {
		if !strings.Contains(mdRes.Stdout, repoName) {
			t.Errorf("multi-repo Markdown missing repo %q:\n%s", repoName, mdRes.Stdout)
		}
	}

	profileSVG := filepath.Join(env.Root, "profile-card.svg")
	cardRes := w4RunMultiRepoStats(t, env, dirs, "--badge", profileSVG)
	cardRes.RequireSuccess(t, "multi-repo stats --badge")
	cardBytes, err := os.ReadFile(profileSVG)
	if err != nil {
		t.Fatalf("read profile SVG: %v", err)
	}
	AssertValidXML(t, cardBytes)

	shieldsBytes := w4GenerateShieldsBadge(t, env, env.WorkRoot, filepath.Join(env.Root, "profile-shields.svg"), w4StatsMultiRepoArgs(t, env, dirs)...)
	w4AssertCompactShieldsSVG(t, shieldsBytes)

	// 2) Onboarding: shell completions (bash & powershell)
	for _, shell := range []string{"bash", "powershell"} {
		res := env.RunGitBy(env.WorkRoot, nil, "", "completion", shell)
		res.RequireSuccess(t, "completion "+shell)
		if strings.TrimSpace(res.Stdout) == "" || strings.Contains(strings.ToLower(res.Stdout), "mcp") {
			t.Errorf("invalid completion output for %s", shell)
		}
		if shell == "powershell" {
			if pwshExe, err := exec.LookPath("pwsh"); err == nil {
				psFile := filepath.Join(env.Root, "onboard.ps1")
				if err := os.WriteFile(psFile, []byte(res.Stdout), 0o644); err != nil {
					t.Fatalf("write ps1: %v", err)
				}
				checkCmd := exec.Command(pwshExe, "-NoProfile", "-Command",
					"$errs = $null; [System.Management.Automation.Language.Parser]::ParseFile('"+psFile+"', [ref]$null, [ref]$errs) | Out-Null; if ($errs.Count -gt 0) { exit 1 }")
				if out, err := checkCmd.CombinedOutput(); err != nil {
					t.Errorf("pwsh syntax check failed: %v\n%s", err, string(out))
				}
			}
		}
	}

	// 3) Global shim install -> version drift -> doctor diagnostic -> setup repair
	shimDir, _ := env.InstallShim(t)
	shimEnv := env.WithShimFirstPATH(shimDir)

	docClean := shimEnv.RunGitBy(env.WorkRoot, nil, "", "doctor", "--strict", "--no-color")
	docClean.RequireSuccess(t, "doctor clean global shim")

	// Mutate shim-version to simulate upgrade lag.
	env.WriteHomeFile(t, ".git-by/shim-version", "0.0.1-stale\n")
	docDrifted := shimEnv.RunGitBy(env.WorkRoot, nil, "", "doctor", "--strict", "--no-color")
	docDrifted.RequireFailure(t, "doctor --strict stale shim version")
	if !strings.Contains(strings.ToLower(docDrifted.Combined()), "mismatch") {
		t.Errorf("doctor failed to flag stale shim version:\n%s", docDrifted.Combined())
	}

	// Repair via `git by setup --no-path` (routed through shim itself!).
	shimEnv.RunGitBy(env.WorkRoot, nil, "", "setup", "--no-path", "--no-color").RequireSuccess(t, "repair shim via git by setup")
	docRepaired := shimEnv.RunGitBy(env.WorkRoot, nil, "", "doctor", "--strict", "--no-color")
	docRepaired.RequireSuccess(t, "doctor after repair")
}

func TestTier4_T4_06_ParallelWorktreeSwarmHuskyForwarding(t *testing.T) {
	env := NewTestEnv(t)
	shimDir, _ := env.InstallShim(t)
	shimEnv := env.WithShimFirstPATH(shimDir)
	mainRepo := shimEnv.InitRepo("t4-06-main")
	mainRepo.CommitHuman(t, "README.md", "# Swarm\n", "chore: init")

	// Set up shared Husky-style hooksPath with a pre-commit hook verifying $0 and exit code propagation.
	huskyDir := filepath.Join(mainRepo.Dir, ".husky")
	traceFile := filepath.Join(env.Root, "husky-trace.log")
	traceSlash := filepath.ToSlash(traceFile)
	preCommitPath := filepath.Join(huskyDir, "pre-commit")
	w4WriteExecScript(t, preCommitPath, `#!/bin/sh
echo "ARGV0=$0" >> "`+traceSlash+`"
if git diff --cached | grep -q "FAIL_HUSKY"; then
  echo "husky pre-commit rejected FAIL_HUSKY" >&2
  exit 2
fi
exit 0
`)

	mainRepo.MustGit(t, "config", "core.hooksPath", filepath.ToSlash(huskyDir))

	// Verify Husky pre-commit stayed completely untouched (no persistent hook installation).
	if _, err := os.Stat(preCommitPath); err != nil {
		t.Fatalf("expected .husky/pre-commit to remain intact: %v", err)
	}

	wt2 := mainRepo.AddWorktree(t, "t4-06-wt2", "swarm/agent-2")

	// Parallel agents stage distinct models in each worktree.
	mainRepo.MustGitBy(t, "set", "plan", "openai/gpt-6.2-astra")
	mainRepo.MustGitBy(t, "set", "impl", "openai/gpt-6-astra", "--harness", "codex@1.0.0", "--tool", "go-test")

	wt2.MustGitBy(t, "set", "impl", "anthropic/claude-sonnet-5.5", "--harness", "claude-code@1.0.0", "--tool", "golangci-lint")

	// 1) Husky failure propagation in wt2 must preserve wt2 session and abort commit.
	wt2.WriteFile(t, "agent2.go", "package swarm\n// FAIL_HUSKY\nfunc Agent2() {}\n")
	wt2.MustGit(t, "add", "agent2.go")
	failRes := wt2.Git("commit", "-m", "feat: agent2 attempt 1")
	failRes.RequireFailure(t, "Husky pre-commit failure propagation via PATH shim")
	if !strings.Contains(failRes.Combined(), "husky pre-commit rejected FAIL_HUSKY") {
		t.Errorf("expected Husky pre-commit rejection message in output, got:\n%s", failRes.Combined())
	}
	if _, ok := wt2.ReadSession(t); !ok {
		t.Fatalf("wt2 by-session.json was cleared on failed Husky pre-commit")
	}

	// 2) Fix agent2.go and commit via plain `git commit` (PATH shim) in wt2; commit via `git by commit` in mainRepo.
	wt2.WriteFile(t, "agent2.go", "package swarm\nfunc Agent2() {}\n")
	wt2.MustGit(t, "add", "agent2.go")
	wt2.MustGit(t, "commit", "-m", "feat: agent2 work")

	mainRepo.WriteFile(t, "agent1.go", "package swarm\nfunc Agent1() {}\n")
	mainRepo.MustGit(t, "add", "agent1.go")
	mainRepo.MustGitBy(t, "commit", "-m", "feat: agent1 work")

	// Both sessions cleared; no cross-talk between commits.
	if _, ok := mainRepo.ReadSession(t); ok {
		t.Errorf("expected mainRepo session cleared")
	}
	if _, ok := wt2.ReadSession(t); ok {
		t.Errorf("expected wt2 session cleared")
	}

	mainShow := mainRepo.CommitShow(t, "HEAD")
	if !strings.Contains(mainShow, "X-Agent-Implementer: openai/gpt-6-astra") ||
		!strings.Contains(mainShow, "X-Agent-Planner: openai/gpt-6.2-astra") ||
		strings.Contains(mainShow, "claude-sonnet-5.5") {
		t.Errorf("mainRepo commit provenance contaminated or incomplete:\n%s", mainShow)
	}

	wt2Show := wt2.CommitShow(t, "HEAD")
	if !strings.Contains(wt2Show, "X-Agent-Implementer: anthropic/claude-sonnet-5.5") ||
		strings.Contains(wt2Show, "gpt-6-astra") {
		t.Errorf("wt2 commit provenance contaminated or incomplete:\n%s", wt2Show)
	}

	// 3) Verify Husky $0 forwarding preserved .husky/pre-commit path (not temp hook dir).
	traceBytes, err := os.ReadFile(traceFile)
	if err != nil {
		t.Fatalf("read husky trace log %s: %v", traceFile, err)
	}
	traceLines := w4RepoLines(string(traceBytes))
	if len(traceLines) != 3 {
		t.Errorf("expected 3 Husky pre-commit invocations (1 failed + 2 passed), got %d:\n%s", len(traceLines), string(traceBytes))
	}
	for _, tl := range traceLines {
		normTL := filepath.ToSlash(tl)
		if !regexp.MustCompile(`ARGV0=.*\.husky/pre-commit$`).MatchString(normTL) {
			t.Errorf("Husky forwarding altered $0 (expected ending with .husky/pre-commit): %q", tl)
		}
	}

	// 4) Doctor, check, and log --ai across both worktrees.
	for _, pair := range []struct {
		name string
		r    *TestRepo
		want string
	}{
		{"main", mainRepo, "feat: agent1 work"},
		{"wt2", wt2, "feat: agent2 work"},
	} {
		doc := pair.r.MustGitBy(t, "doctor", "--strict", "--no-color")
		if !strings.Contains(doc, "All health checks passed") {
			t.Errorf("%s doctor did not pass health checks:\n%s", pair.name, doc)
		}
		pair.r.MustGitBy(t, "check", "HEAD~1..HEAD")
		logAI := pair.r.MustGitBy(t, "log", "--ai", "--oneline")
		if !strings.Contains(logAI, pair.want) {
			t.Errorf("%s log --ai missing %q:\n%s", pair.name, pair.want, logAI)
		}
	}
}
