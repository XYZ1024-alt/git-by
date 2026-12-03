package git

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type testEnv struct {
	root    string
	home    string
	repoDir string
}

func setupTestRepo(t *testing.T) testEnv {
	t.Helper()
	root := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatalf("mkdir home: %v", err)
	}

	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	t.Setenv("GIT_CEILING_DIRECTORIES", root)
	// Clear any ambient git env vars that could interfere with tests, and disable
	// any host PATH git-by shim so fixture commits stay untouched.
	t.Setenv("GIT_AUTHOR_NAME", "")
	t.Setenv("GIT_AUTHOR_EMAIL", "")
	t.Setenv("GIT_COMMITTER_NAME", "")
	t.Setenv("GIT_COMMITTER_EMAIL", "")
	t.Setenv("GIT_BY_ACTIVE", "")
	t.Setenv("GIT_BY_DISABLE", "1")

	// Unset empty GIT_AUTHOR_* / GIT_COMMITTER_* so Git falls back to config naturally.
	_ = os.Unsetenv("GIT_AUTHOR_NAME")
	_ = os.Unsetenv("GIT_AUTHOR_EMAIL")
	_ = os.Unsetenv("GIT_COMMITTER_NAME")
	_ = os.Unsetenv("GIT_COMMITTER_EMAIL")
	_ = os.Unsetenv("GIT_BY_ACTIVE")

	repoDir := filepath.Join(root, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	mustGit(t, repoDir, "init")
	mustGit(t, repoDir, "config", "user.name", "Ada Lovelace")
	mustGit(t, repoDir, "config", "user.email", "ada@analytical.engine")

	return testEnv{
		root:    root,
		home:    home,
		repoDir: repoDir,
	}
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s failed: %v\n%s", strings.Join(args, " "), err, string(out))
	}
	return strings.TrimRight(string(out), "\r\n")
}

func writeFile(t *testing.T, path string, content string, perm os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), perm); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if err := os.Chmod(path, perm); err != nil {
		t.Fatalf("chmod %s: %v", path, err)
	}
}

func TestDiscover_RepoRootSubdirNonRepoAndBare(t *testing.T) {
	env := setupTestRepo(t)

	// 1. Non-repo error with GIT_CEILING_DIRECTORIES
	nonRepo := filepath.Join(env.root, "not-a-repo")
	if err := os.MkdirAll(nonRepo, 0o755); err != nil {
		t.Fatalf("mkdir nonRepo: %v", err)
	}
	if _, err := Discover(nonRepo); err == nil {
		t.Fatalf("expected Discover to fail outside git repo")
	}

	// 2. Discover from repo root
	rRoot, err := Discover(env.repoDir)
	if err != nil {
		t.Fatalf("Discover(repoDir): %v", err)
	}
	if rRoot.WorkDir != env.repoDir {
		t.Errorf("WorkDir = %q, want %q", rRoot.WorkDir, env.repoDir)
	}
	if rRoot.TopLevel != env.repoDir {
		t.Errorf("TopLevel = %q, want %q", rRoot.TopLevel, env.repoDir)
	}
	wantGitDir := filepath.Join(env.repoDir, ".git")
	if rRoot.GitDir != wantGitDir || rRoot.GitCommonDir != wantGitDir {
		t.Errorf("GitDir=%q GitCommonDir=%q, want both %q", rRoot.GitDir, rRoot.GitCommonDir, wantGitDir)
	}

	// 3. Discover from nested subdirectory
	subDir := filepath.Join(env.repoDir, "pkg", "deep", "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("mkdir subDir: %v", err)
	}
	rSub, err := Discover(subDir)
	if err != nil {
		t.Fatalf("Discover(subDir): %v", err)
	}
	if rSub.WorkDir != subDir {
		t.Errorf("sub WorkDir = %q, want %q", rSub.WorkDir, subDir)
	}
	if rSub.TopLevel != env.repoDir {
		t.Errorf("sub TopLevel = %q, want %q", rSub.TopLevel, env.repoDir)
	}
	if rSub.GitDir != wantGitDir || rSub.GitCommonDir != wantGitDir {
		t.Errorf("sub GitDir=%q GitCommonDir=%q, want %q", rSub.GitDir, rSub.GitCommonDir, wantGitDir)
	}
	sessSub, err := rSub.SessionPath()
	if err != nil {
		t.Fatalf("rSub.SessionPath(): %v", err)
	}
	wantSess := filepath.Join(wantGitDir, "by-session.json")
	if sessSub != wantSess {
		t.Errorf("SessionPath = %q, want %q", sessSub, wantSess)
	}

	// 4. Discover bare repository
	bareDir := filepath.Join(env.root, "bare.git")
	mustGit(t, "", "init", "--bare", bareDir)
	rBare, err := Discover(bareDir)
	if err != nil {
		t.Fatalf("Discover(bareDir): %v", err)
	}
	if rBare.TopLevel != "" {
		t.Errorf("bare TopLevel = %q, want empty", rBare.TopLevel)
	}
	if rBare.GitDir != bareDir || rBare.GitCommonDir != bareDir {
		t.Errorf("bare GitDir=%q GitCommonDir=%q, want %q", rBare.GitDir, rBare.GitCommonDir, bareDir)
	}
	bareHooks, err := rBare.EffectiveHooksDir()
	if err != nil {
		t.Fatalf("rBare.EffectiveHooksDir(): %v", err)
	}
	if bareHooks != filepath.Join(bareDir, "hooks") {
		t.Errorf("bare EffectiveHooksDir = %q, want %q", bareHooks, filepath.Join(bareDir, "hooks"))
	}
	mustGit(t, bareDir, "config", "core.hooksPath", "custom-hooks")
	bareRelHooks, err := rBare.EffectiveHooksDir()
	if err != nil {
		t.Fatalf("rBare.EffectiveHooksDir() relative: %v", err)
	}
	if bareRelHooks != filepath.Join(bareDir, "custom-hooks") {
		t.Errorf("bare relative EffectiveHooksDir = %q, want %q", bareRelHooks, filepath.Join(bareDir, "custom-hooks"))
	}
}

func TestWorktreeDiscoveryAndIsolation(t *testing.T) {
	env := setupTestRepo(t)
	writeFile(t, filepath.Join(env.repoDir, "README.md"), "# hello\n", 0o644)
	mustGit(t, env.repoDir, "add", "README.md")
	mustGit(t, env.repoDir, "commit", "-m", "initial commit")

	wtDir := filepath.Join(env.root, "wt-feature")
	mustGit(t, env.repoDir, "worktree", "add", wtDir, "-b", "feature-wt")

	wtSub := filepath.Join(wtDir, "nested", "dir")
	if err := os.MkdirAll(wtSub, 0o755); err != nil {
		t.Fatalf("mkdir wtSub: %v", err)
	}

	mainRepo, err := Discover(env.repoDir)
	if err != nil {
		t.Fatalf("Discover(main): %v", err)
	}
	wtRepo, err := Discover(wtSub)
	if err != nil {
		t.Fatalf("Discover(wtSub): %v", err)
	}

	if wtRepo.TopLevel != wtDir {
		t.Errorf("wt TopLevel = %q, want %q", wtRepo.TopLevel, wtDir)
	}
	if wtRepo.GitCommonDir != mainRepo.GitCommonDir {
		t.Errorf("wt GitCommonDir = %q, want %q", wtRepo.GitCommonDir, mainRepo.GitCommonDir)
	}
	if wtRepo.GitDir == mainRepo.GitDir {
		t.Errorf("expected linked worktree GitDir %q to differ from main GitDir %q", wtRepo.GitDir, mainRepo.GitDir)
	}

	mainSess, err := mainRepo.SessionPath()
	if err != nil {
		t.Fatalf("mainRepo.SessionPath(): %v", err)
	}
	wtSess, err := wtRepo.SessionPath()
	if err != nil {
		t.Fatalf("wtRepo.SessionPath(): %v", err)
	}
	if mainSess == wtSess {
		t.Fatalf("expected distinct SessionPath per worktree, both got %q", mainSess)
	}
	if !strings.HasPrefix(wtSess, wtRepo.GitDir+string(os.PathSeparator)) {
		t.Errorf("wt SessionPath = %q, expected inside %q", wtSess, wtRepo.GitDir)
	}

	// Default hooks dir is shared across worktrees via GitCommonDir/hooks
	wtHooks, err := wtRepo.EffectiveHooksDir()
	if err != nil {
		t.Fatalf("wtRepo.EffectiveHooksDir(): %v", err)
	}
	if wtHooks != filepath.Join(mainRepo.GitCommonDir, "hooks") {
		t.Errorf("wt EffectiveHooksDir = %q, want %q", wtHooks, filepath.Join(mainRepo.GitCommonDir, "hooks"))
	}

	// Commit inside linked worktree succeeds and preserves worktree isolation
	writeFile(t, filepath.Join(wtDir, "feature.txt"), "worktree change\n", 0o644)
	mustGit(t, wtDir, "add", "feature.txt")
	code, err := wtRepo.Commit(CommitRequest{
		AuthorName:  "Ada Lovelace by gpt-5-luna",
		AuthorEmail: "ada@analytical.engine",
		Trailers: []string{
			"Assisted-by: agy:gpt-5-luna",
			"X-Agent-Implementer: openai/gpt-5-luna",
		},
		Args: []string{"-m", "feat: commit from linked worktree"},
	})
	if err != nil || code != 0 {
		t.Fatalf("wtRepo.Commit: code=%d err=%v", code, err)
	}

	body := mustGit(t, wtDir, "log", "-1", "--format=%B")
	if !strings.Contains(body, "Assisted-by: agy:gpt-5-luna\nX-Agent-Implementer: openai/gpt-5-luna") {
		t.Errorf("unexpected worktree commit body:\n%s", body)
	}
}

func TestUserIdentityAndEffectiveHooksDir(t *testing.T) {
	env := setupTestRepo(t)
	repo, err := Discover(env.repoDir)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}

	// Unset env falls back to git config user.name / user.email.
	idCfg, err := repo.UserIdentity()
	if err != nil {
		t.Fatalf("UserIdentity config fallback: %v", err)
	}
	if idCfg.Name != "Ada Lovelace" || idCfg.Email != "ada@analytical.engine" {
		t.Errorf("UserIdentity config = %+v, want Ada Lovelace <ada@analytical.engine>", idCfg)
	}

	// GIT_AUTHOR_NAME / GIT_AUTHOR_EMAIL take precedence over git config (native Git order),
	// and existing git-by attribution suffix on GIT_AUTHOR_NAME is stripped.
	t.Setenv("GIT_AUTHOR_NAME", "Env Author Name by claude-sonnet-4")
	t.Setenv("GIT_AUTHOR_EMAIL", "env@priority.dev")
	idEnv, err := repo.UserIdentity()
	if err != nil {
		t.Fatalf("UserIdentity env priority: %v", err)
	}
	if idEnv.Name != "Env Author Name" || idEnv.Email != "env@priority.dev" {
		t.Errorf("UserIdentity env = %+v, want Env Author Name <env@priority.dev>", idEnv)
	}

	// Bare "by <model>" in GIT_AUTHOR_NAME strips to empty and falls back to git config user.name.
	t.Setenv("GIT_AUTHOR_NAME", "by cursor")
	idBareBy, err := repo.UserIdentity()
	if err != nil {
		t.Fatalf("UserIdentity bare-by fallback: %v", err)
	}
	if idBareBy.Name != "Ada Lovelace" || idBareBy.Email != "env@priority.dev" {
		t.Errorf("UserIdentity bare-by = %+v, want Ada Lovelace <env@priority.dev>", idBareBy)
	}

	// EffectiveHooksDir: relative and ~/ expansion
	mustGit(t, env.repoDir, "config", "core.hooksPath", ".husky")
	hooksRel, err := repo.EffectiveHooksDir()
	if err != nil {
		t.Fatalf("EffectiveHooksDir(.husky): %v", err)
	}
	if hooksRel != filepath.Join(env.repoDir, ".husky") {
		t.Errorf("EffectiveHooksDir(.husky) = %q, want %q", hooksRel, filepath.Join(env.repoDir, ".husky"))
	}

	mustGit(t, env.repoDir, "config", "core.hooksPath", "~/my-global-hooks")
	hooksTilde, err := repo.EffectiveHooksDir()
	if err != nil {
		t.Fatalf("EffectiveHooksDir(~/...): %v", err)
	}
	if hooksTilde != filepath.Join(env.home, "my-global-hooks") {
		t.Errorf("EffectiveHooksDir(~/...) = %q, want %q", hooksTilde, filepath.Join(env.home, "my-global-hooks"))
	}
}

func TestApplyTrailersToFile(t *testing.T) {
	env := setupTestRepo(t)
	msgFile := filepath.Join(env.repoDir, "COMMIT_EDITMSG")
	orig := "feat: implement parser\n\nDetailed body paragraph.\n\nAssisted-by: stale-model\n\n# Please enter the commit message\n"
	writeFile(t, msgFile, orig, 0o644)

	// Empty trailers is a no-op
	if err := ApplyTrailersToFile(env.repoDir, msgFile, nil); err != nil {
		t.Fatalf("ApplyTrailersToFile(nil): %v", err)
	}
	gotNoop, _ := os.ReadFile(msgFile)
	if string(gotNoop) != orig {
		t.Fatalf("expected file untouched on empty trailers")
	}

	trailers := []string{
		"Assisted-by: pi:claude-sonnet-4-5+1 [bash] [edit]",
		"X-Agent-Orchestrator: anthropic/claude-opus-4-6",
		"X-Agent-Planner: google/gemini-3.1-pro",
		"X-Agent-Implementer: anthropic/claude-sonnet-4-5, openai/gpt-5",
		"X-Agent-Reviewer: openai/o3-pro",
		"X-Agent-Harness: pi@1.2.0",
	}
	if err := ApplyTrailersToFile(env.repoDir, "COMMIT_EDITMSG", trailers); err != nil {
		t.Fatalf("ApplyTrailersToFile: %v", err)
	}

	updatedBytes, err := os.ReadFile(msgFile)
	if err != nil {
		t.Fatalf("read msgFile: %v", err)
	}
	updated := string(updatedBytes)
	if strings.Contains(updated, "stale-model") {
		t.Errorf("expected stale Assisted-by trailer to be replaced, got:\n%s", updated)
	}

	wantBlock := strings.Join(trailers, "\n")
	if !strings.Contains(updated, wantBlock) {
		t.Errorf("expected exact ordered trailer block:\n%s\n\ngot:\n%s", wantBlock, updated)
	}
	if strings.Index(updated, wantBlock) > strings.Index(updated, "# Please enter") {
		t.Errorf("expected trailers to appear above git comment lines, got:\n%s", updated)
	}
}

func TestCommit_AuthorVsCommitterPreservation(t *testing.T) {
	env := setupTestRepo(t)
	repo, err := Discover(env.repoDir)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}

	// Case 1: Committer falls back to git config user.name/user.email while Author has `by <model>`
	writeFile(t, filepath.Join(env.repoDir, "a.go"), "package a\n", 0o644)
	mustGit(t, env.repoDir, "add", "a.go")

	trailers := []string{
		"Assisted-by: agy:claude-sonnet-4-5 [read] [write]",
		"X-Agent-Planner: anthropic/claude-opus-4-6",
		"X-Agent-Implementer: anthropic/claude-sonnet-4-5",
		"X-Agent-Harness: agy@2.0.0",
	}
	var stdout, stderr bytes.Buffer
	code, err := repo.Commit(CommitRequest{
		AuthorName:  "Ada Lovelace by claude-sonnet-4-5",
		AuthorEmail: "ada@analytical.engine",
		Trailers:    trailers,
		Args:        []string{"-m", "feat: add package a"},
		Stdout:      &stdout,
		Stderr:      &stderr,
	})
	if err != nil || code != 0 {
		t.Fatalf("Commit failed: code=%d err=%v stderr=%s", code, err, stderr.String())
	}

	meta := mustGit(t, env.repoDir, "log", "-1", "--format=%an|%ae|%cn|%ce")
	wantMeta := "Ada Lovelace by claude-sonnet-4-5|ada@analytical.engine|Ada Lovelace|ada@analytical.engine"
	if meta != wantMeta {
		t.Errorf("commit identities = %q, want %q", meta, wantMeta)
	}

	body := mustGit(t, env.repoDir, "log", "-1", "--format=%B")
	if strings.Contains(body, "Co-authored-by") || strings.Contains(body, "Signed-off-by") {
		t.Errorf("must never emit Co-authored-by or Signed-off-by, got:\n%s", body)
	}
	wantBlock := strings.Join(trailers, "\n")
	if !strings.Contains(body, wantBlock) {
		t.Errorf("commit body missing exact trailer order:\nwant:\n%s\ngot:\n%s", wantBlock, body)
	}

	// Case 2: Explicit GIT_COMMITTER_NAME / GIT_COMMITTER_EMAIL in environment must NEVER be modified
	t.Setenv("GIT_COMMITTER_NAME", "Release Bot")
	t.Setenv("GIT_COMMITTER_EMAIL", "bot@ci.local")

	writeFile(t, filepath.Join(env.repoDir, "b.go"), "package b\n", 0o644)
	mustGit(t, env.repoDir, "add", "b.go")
	code, err = repo.Commit(CommitRequest{
		AuthorName:  "Ada Lovelace by o3-pro",
		AuthorEmail: "ada@analytical.engine",
		Trailers:    []string{"Assisted-by: o3-pro"},
		Args:        []string{"-m", "feat: add package b with O'Reilly quote"},
	})
	if err != nil || code != 0 {
		t.Fatalf("Commit 2 failed: code=%d err=%v", code, err)
	}

	meta2 := mustGit(t, env.repoDir, "log", "-1", "--format=%an|%ae|%cn|%ce")
	wantMeta2 := "Ada Lovelace by o3-pro|ada@analytical.engine|Release Bot|bot@ci.local"
	if meta2 != wantMeta2 {
		t.Errorf("commit 2 identities = %q, want %q", meta2, wantMeta2)
	}
}

func TestCommit_PreCommitExitCodeHuskyZeroArgAndPrepareCommitMsgChaining(t *testing.T) {
	env := setupTestRepo(t)
	// Configure custom .husky hooks directory with a non-executable helper in `_/`
	huskyDir := filepath.Join(env.repoDir, ".husky")
	mustGit(t, env.repoDir, "config", "core.hooksPath", ".husky")

	// Helper sourced via $(dirname "$0")/_/helper.sh just like Husky!
	writeFile(t, filepath.Join(huskyDir, "_", "helper.sh"), "HELPER_LOADED=yes\n", 0o644)

	// .sample file (even with 0755!) must be ignored
	writeFile(t, filepath.Join(huskyDir, "pre-commit.sample"), "#!/bin/sh\nexit 99\n", 0o755)

	// Failing pre-commit hook that also verifies $0 points to original .husky/pre-commit
	preCommitPath := filepath.Join(huskyDir, "pre-commit")
	failHook := "#!/bin/sh\n. \"$(dirname \"$0\")/_/helper.sh\"\nif [ \"$HELPER_LOADED\" != \"yes\" ]; then exit 55; fi\necho \"pre-commit blocked\" >&2\nexit 1\n"
	writeFile(t, preCommitPath, failHook, 0o755)

	// Existing prepare-commit-msg hook that prefixes "[PROJ-77] " and checks single-quote safety
	pcmPath := filepath.Join(huskyDir, "prepare-commit-msg")
	pcmScript := "#!/bin/sh\ntmp=\"$1.tmp\"\nprintf '[PROJ-77] ' > \"$tmp\"\ncat \"$1\" >> \"$tmp\"\nmv \"$tmp\" \"$1\"\n"
	writeFile(t, pcmPath, pcmScript, 0o755)

	writeFile(t, filepath.Join(env.repoDir, "app.go"), "package main\n", 0o644)
	mustGit(t, env.repoDir, "add", "app.go")

	repo, err := Discover(env.repoDir)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}

	var stderr bytes.Buffer
	code, err := repo.Commit(CommitRequest{
		AuthorName:  "Ada Lovelace by claude-sonnet-4-5",
		AuthorEmail: "ada@analytical.engine",
		Trailers:    []string{"Assisted-by: claude-sonnet-4-5"},
		Args:        []string{"-m", "implement O'Reilly handler"},
		Stderr:      &stderr,
	})
	if err != nil {
		t.Fatalf("expected nil error on hook rejection, got: %v", err)
	}
	if code == 0 {
		t.Fatalf("expected non-zero exit code when pre-commit fails, got 0")
	}
	if !strings.Contains(stderr.String(), "pre-commit blocked") {
		t.Errorf("expected stderr from pre-commit hook, got: %q", stderr.String())
	}

	// Fix pre-commit to pass while still asserting $0 resolves to original .husky/pre-commit!
	argZeroRecord := filepath.Join(env.root, "pre_commit_arg0.txt")
	passHook := "#!/bin/sh\n. \"$(dirname \"$0\")/_/helper.sh\"\n[ \"$HELPER_LOADED\" = \"yes\" ] || exit 55\nprintf '%s' \"$0\" > '" + argZeroRecord + "'\nexit 0\n"
	writeFile(t, preCommitPath, passHook, 0o755)

	code, err = repo.Commit(CommitRequest{
		AuthorName:  "Ada Lovelace by claude-sonnet-4-5",
		AuthorEmail: "ada@analytical.engine",
		Trailers: []string{
			"Assisted-by: agy:claude-sonnet-4-5",
			"X-Agent-Implementer: anthropic/claude-sonnet-4-5",
		},
		Args: []string{"-m", "implement O'Reilly handler"},
	})
	if err != nil || code != 0 {
		t.Fatalf("expected Commit to pass after fixing pre-commit: code=%d err=%v", code, err)
	}

	gotArg0, err := os.ReadFile(argZeroRecord)
	if err != nil {
		t.Fatalf("read argZeroRecord: %v", err)
	}
	wantArg0 := hookExecPath(runtime.GOOS, preCommitPath)
	if string(gotArg0) != wantArg0 {
		t.Errorf("inside pre-commit $0 = %q, want %q", string(gotArg0), wantArg0)
	}

	body := mustGit(t, env.repoDir, "log", "-1", "--format=%B")
	if !strings.HasPrefix(body, "[PROJ-77] implement O'Reilly handler") {
		t.Errorf("expected existing prepare-commit-msg prefix preserved, got:\n%s", body)
	}
	if !strings.Contains(body, "Assisted-by: agy:claude-sonnet-4-5\nX-Agent-Implementer: anthropic/claude-sonnet-4-5") {
		t.Errorf("expected trailers appended after chained prepare-commit-msg, got:\n%s", body)
	}
}

func TestCommit_StdinPassthroughAndFailingPrepareCommitMsg(t *testing.T) {
	env := setupTestRepo(t)
	repo, err := Discover(env.repoDir)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}

	// 1. Stdin passthrough via `-F -`
	writeFile(t, filepath.Join(env.repoDir, "stdin.txt"), "hello stdin\n", 0o644)
	mustGit(t, env.repoDir, "add", "stdin.txt")
	code, err := repo.Commit(CommitRequest{
		AuthorName:  "Ada Lovelace by gemini-3.1-pro",
		AuthorEmail: "ada@analytical.engine",
		Trailers:    []string{"Assisted-by: gemini-3.1-pro"},
		Args:        []string{"-F", "-"},
		Stdin:       strings.NewReader("feat: commit message via stdin\n"),
	})
	if err != nil || code != 0 {
		t.Fatalf("Commit with Stdin -F -: code=%d err=%v", code, err)
	}
	body := mustGit(t, env.repoDir, "log", "-1", "--format=%B")
	if !strings.HasPrefix(body, "feat: commit message via stdin") || !strings.Contains(body, "Assisted-by: gemini-3.1-pro") {
		t.Errorf("unexpected body from stdin commit:\n%s", body)
	}

	// 2. Failing existing prepare-commit-msg aborts Commit with non-zero exit code and nil err
	pcmPath := filepath.Join(env.repoDir, ".git", "hooks", "prepare-commit-msg")
	writeFile(t, pcmPath, "#!/bin/sh\necho 'pcm rejected' >&2\nexit 2\n", 0o755)
	writeFile(t, filepath.Join(env.repoDir, "fail.txt"), "nope\n", 0o644)
	mustGit(t, env.repoDir, "add", "fail.txt")

	var stderr bytes.Buffer
	code, err = repo.Commit(CommitRequest{
		AuthorName:  "Ada Lovelace by gemini-3.1-pro",
		AuthorEmail: "ada@analytical.engine",
		Trailers:    []string{"Assisted-by: gemini-3.1-pro"},
		Args:        []string{"-m", "should abort"},
		Stderr:      &stderr,
	})
	if err != nil {
		t.Fatalf("expected nil error on prepare-commit-msg exit!=0, got: %v", err)
	}
	if code == 0 {
		t.Fatalf("expected non-zero exit code when prepare-commit-msg fails")
	}
	if !strings.Contains(stderr.String(), "pcm rejected") {
		t.Errorf("expected pcm stderr output, got: %q", stderr.String())
	}
}

type modeFileInfo struct {
	os.FileInfo
	mode os.FileMode
}

func (m modeFileInfo) Mode() os.FileMode { return m.mode }

func TestIsHookRunnable_CrossPlatform(t *testing.T) {
	dir := t.TempDir()

	pcmShebang := filepath.Join(dir, "prepare-commit-msg")
	writeFile(t, pcmShebang, "#!/bin/sh\necho hi\n", 0o644)

	huskyDir := filepath.Join(dir, "husky")
	pcmHuskyV9 := filepath.Join(huskyDir, "prepare-commit-msg")
	writeFile(t, pcmHuskyV9, "npm test\n", 0o644)

	p4Hook := filepath.Join(dir, "p4-prepare-changelist")
	writeFile(t, p4Hook, "echo p4\n", 0o644)

	emptyPreCommit := filepath.Join(dir, "pre-commit")
	writeFile(t, emptyPreCommit, "", 0o644)

	helperNoShebang := filepath.Join(dir, "helper.sh")
	writeFile(t, helperNoShebang, "HELPER=1\n", 0o644)

	customShebang := filepath.Join(dir, "custom-hook")
	writeFile(t, customShebang, "#!/bin/sh\nexit 0\n", 0o644)

	origBackup := filepath.Join(dir, "prepare-commit-msg.git-by-orig")
	writeFile(t, origBackup, "#!/bin/sh\nexit 0\n", 0o755)

	subDir := filepath.Join(dir, "_")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("mkdir _: %v", err)
	}

	batFile := filepath.Join(dir, "hook.bat")
	writeFile(t, batFile, "@echo off\n", 0o644)
	cmdFile := filepath.Join(dir, "hook.CMD")
	writeFile(t, cmdFile, "@echo off\n", 0o644)
	exeFile := filepath.Join(dir, "hook.exe")
	writeFile(t, exeFile, "MZ", 0o644)

	cases := []struct {
		name        string
		path        string
		wantLinux   bool
		wantWindows bool
	}{
		{"non-exec prepare-commit-msg with shebang", pcmShebang, false, true},
		{"non-exec Husky v9 prepare-commit-msg without shebang", pcmHuskyV9, false, true},
		{"non-exec p4-prepare-changelist without shebang", p4Hook, false, true},
		{"empty pre-commit", emptyPreCommit, false, false},
		{"non-standard helper without shebang", helperNoShebang, false, false},
		{"non-standard custom file with shebang", customShebang, false, true},
		{".git-by-orig backup ignored on windows", origBackup, true, false},
		{"directory ignored on both", subDir, false, false},
		{".bat executable on windows", batFile, false, true},
		{".CMD executable on windows", cmdFile, false, true},
		{".exe executable on windows", exeFile, false, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			info, err := os.Stat(tc.path)
			if err != nil {
				t.Fatalf("stat %s: %v", tc.path, err)
			}
			linuxInfo := info
			if runtime.GOOS == "windows" && tc.wantLinux {
				// NTFS lacks POSIX execute bits; simulate 0o755 so the Linux branch logic is exercised on Windows too.
				linuxInfo = modeFileInfo{FileInfo: info, mode: 0o755}
			}
			if got := isHookRunnable("linux", tc.path, linuxInfo); got != tc.wantLinux {
				t.Errorf("isHookRunnable(linux, %s) = %v, want %v", tc.path, got, tc.wantLinux)
			}
			if got := isHookRunnable("windows", tc.path, info); got != tc.wantWindows {
				t.Errorf("isHookRunnable(windows, %s) = %v, want %v", tc.path, got, tc.wantWindows)
			}
		})
	}
}

func TestRenderHookScripts_WindowsAndUnix(t *testing.T) {
	winHook := `C:\Users\dev\repo\.husky\pre-commit`
	if got := hookExecPath("windows", winHook); got != "C:/Users/dev/repo/.husky/pre-commit" {
		t.Fatalf("hookExecPath(windows) = %q, want forward slashes", got)
	}
	if got := hookExecPath("linux", "/repo/.husky/pre-commit"); got != "/repo/.husky/pre-commit" {
		t.Fatalf("hookExecPath(linux) = %q", got)
	}

	winForward := renderForwardHookScript("windows", winHook)
	for _, want := range []string{
		"#!/bin/sh\n",
		"if [ -x 'C:/Users/dev/repo/.husky/pre-commit' ]; then\n",
		"\texec 'C:/Users/dev/repo/.husky/pre-commit' \"$@\"\n",
		"exec sh 'C:/Users/dev/repo/.husky/pre-commit' \"$@\"\n",
	} {
		if !strings.Contains(winForward, want) {
			t.Errorf("windows forward script missing %q:\n%s", want, winForward)
		}
	}
	if strings.Contains(winForward, `\`) {
		t.Errorf("windows forward script still contains backslash:\n%s", winForward)
	}

	linuxForward := renderForwardHookScript("linux", "/repo/.husky/pre-commit")
	wantLinuxForward := "#!/bin/sh\nexec '/repo/.husky/pre-commit' \"$@\"\n"
	if linuxForward != wantLinuxForward {
		t.Errorf("linux forward script =\n%q\nwant:\n%q", linuxForward, wantLinuxForward)
	}

	winPCM := renderTempPrepareCommitMsg("windows", "git", `C:\repo\.husky\prepare-commit-msg`, nil, true)
	if !strings.Contains(winPCM, "sh 'C:/repo/.husky/prepare-commit-msg' \"$@\" || exit $?") ||
		!strings.Contains(winPCM, "exec git interpret-trailers --in-place --trim-empty --if-exists replace") {
		t.Errorf("unexpected windows temp prepare-commit-msg:\n%s", winPCM)
	}

	winAbsGitPCM := renderTempPrepareCommitMsg("windows", `C:\Program Files\Git\cmd\git.exe`, "", []string{"Assisted-by: cursor"}, false)
	for _, want := range []string{
		"'C:/Program Files/Git/cmd/git.exe' interpret-trailers --in-place --trim-empty --if-exists replace",
		"exec 'C:/Program Files/Git/cmd/git.exe' interpret-trailers --in-place --if-exists replace --trailer 'Assisted-by: cursor' \"$1\"",
	} {
		if !strings.Contains(winAbsGitPCM, want) {
			t.Errorf("windows abs gitBin temp prepare-commit-msg missing %q:\n%s", want, winAbsGitPCM)
		}
	}

	linuxAbsGitPCM := renderTempPrepareCommitMsg("linux", "/usr/bin/git", "", []string{"Assisted-by: cursor"}, false)
	if !strings.Contains(linuxAbsGitPCM, "exec '/usr/bin/git' interpret-trailers --in-place --if-exists replace") {
		t.Errorf("linux abs gitBin temp prepare-commit-msg missing quoted /usr/bin/git:\n%s", linuxAbsGitPCM)
	}
}

func TestMirrorHookEntry_SymlinkFallbackToRecursiveCopy(t *testing.T) {
	failSymlink := func(oldname, newname string) error {
		return os.ErrPermission
	}

	srcRoot := t.TempDir()
	dstRoot := t.TempDir()

	// 1. Regular read-only file copied cleanly with owner write bit for later cleanup.
	roFile := filepath.Join(srcRoot, "helper.txt")
	writeFile(t, roFile, "helper content\n", 0o444)
	dstFile := filepath.Join(dstRoot, "helper.txt")
	if err := mirrorHookEntry(roFile, dstFile, failSymlink); err != nil {
		t.Fatalf("mirrorHookEntry(file): %v", err)
	}
	gotFile, err := os.ReadFile(dstFile)
	if err != nil || string(gotFile) != "helper content\n" {
		t.Fatalf("copied file = %q (err=%v), want %q", string(gotFile), err, "helper content\n")
	}

	// 2. Nested directory structure (.husky/_/husky.sh + nested subdir) copied recursively.
	nestedSrc := filepath.Join(srcRoot, "_")
	writeFile(t, filepath.Join(nestedSrc, "husky.sh"), "HUSKY=1\n", 0o644)
	writeFile(t, filepath.Join(nestedSrc, "sub", "nested.sh"), "NESTED=2\n", 0o644)
	dstDir := filepath.Join(dstRoot, "_")
	if err := mirrorHookEntry(nestedSrc, dstDir, failSymlink); err != nil {
		t.Fatalf("mirrorHookEntry(dir): %v", err)
	}
	for rel, want := range map[string]string{
		"husky.sh":      "HUSKY=1\n",
		"sub/nested.sh": "NESTED=2\n",
	} {
		b, err := os.ReadFile(filepath.Join(dstDir, filepath.FromSlash(rel)))
		if err != nil || string(b) != want {
			t.Fatalf("copied %s = %q (err=%v), want %q", rel, string(b), err, want)
		}
	}

	// 3. Dangling symlink skipped without failing when symlinkFn fails.
	danglingSrc := filepath.Join(srcRoot, "dangling")
	if err := os.Symlink(filepath.Join(srcRoot, "does-not-exist"), danglingSrc); err != nil {
		t.Fatalf("create dangling symlink: %v", err)
	}
	danglingDst := filepath.Join(dstRoot, "dangling")
	if err := mirrorHookEntry(danglingSrc, danglingDst, failSymlink); err != nil {
		t.Fatalf("mirrorHookEntry(dangling) returned error: %v", err)
	}
	if _, err := os.Lstat(danglingDst); !os.IsNotExist(err) {
		t.Fatalf("expected dangling symlink not to be created, err=%v", err)
	}

	// 4. Symlink cycle hits maxHookCopyDepth error instead of recursing forever.
	cycleDir := filepath.Join(srcRoot, "cycle")
	if err := os.MkdirAll(cycleDir, 0o755); err != nil {
		t.Fatalf("mkdir cycle: %v", err)
	}
	if err := os.Symlink(cycleDir, filepath.Join(cycleDir, "loop")); err != nil {
		t.Fatalf("create symlink cycle: %v", err)
	}
	if err := copyFileOrDir(cycleDir, filepath.Join(dstRoot, "cycle-copy")); err == nil {
		t.Fatalf("expected depth limit error for symlink cycle, got nil")
	}

	// 5. End-to-end repo.Commit with symlinkFn returning ErrPermission and .husky/_/helper.sh.
	env := setupTestRepo(t)
	huskyDir := filepath.Join(env.repoDir, ".husky")
	mustGit(t, env.repoDir, "config", "core.hooksPath", ".husky")
	writeFile(t, filepath.Join(huskyDir, "_", "helper.sh"), "HELPER_OK=yes\n", 0o644)
	writeFile(t, filepath.Join(huskyDir, "pre-commit"),
		"#!/bin/sh\n. \"$(dirname \"$0\")/_/helper.sh\"\n[ \"$HELPER_OK\" = \"yes\" ] || exit 42\n",
		0o755,
	)
	writeFile(t, filepath.Join(env.repoDir, "fallback.txt"), "copy fallback\n", 0o644)
	mustGit(t, env.repoDir, "add", "fallback.txt")

	repo, err := Discover(env.repoDir)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	repo.symlinkFn = failSymlink

	var stderr bytes.Buffer
	code, err := repo.Commit(CommitRequest{
		AuthorName:  "Ada Lovelace by gpt-5",
		AuthorEmail: "ada@analytical.engine",
		Trailers:    []string{"Assisted-by: gpt-5"},
		Args:        []string{"-m", "feat: commit with symlink copy fallback"},
		Stderr:      &stderr,
	})
	if err != nil || code != 0 {
		t.Fatalf("repo.Commit with symlink fallback failed: code=%d err=%v stderr=%s", code, err, stderr.String())
	}
}

func TestApplyTrailersToFile_StripsStaleManagedTrailersAndPreservesHuman(t *testing.T) {
	env := setupTestRepo(t)
	msgFile := filepath.Join(env.repoDir, "COMMIT_EDITMSG")
	orig := strings.Join([]string{
		"feat: refactor provenance parser",
		"",
		"Body paragraph explaining why.",
		"",
		"Signed-off-by: Ada Lovelace <ada@analytical.engine>",
		"Fixes: #42",
		"Assisted-by: claude-code:old-model",
		"X-Agent-Orchestrator: anthropic/claude-opus-4",
		"X-Agent-Planner: openai/o3",
		"X-Agent-Implementer: anthropic/claude-sonnet-4",
		"X-Agent-Reviewer: google/gemini-2.5-pro",
		"X-Agent-Committer: anthropic/claude-haiku-4",
		"X-Agent-Harness: claude-code@1.0.0",
		"",
		"# Please enter the commit message for your changes.",
		"",
	}, "\n")
	writeFile(t, msgFile, orig, 0o644)

	newTrailers := []string{
		"Assisted-by: gpt-5",
		"X-Agent-Implementer: openai/gpt-5",
	}
	if err := ApplyTrailersToFile(env.repoDir, msgFile, newTrailers); err != nil {
		t.Fatalf("ApplyTrailersToFile: %v", err)
	}

	updatedBytes, err := os.ReadFile(msgFile)
	if err != nil {
		t.Fatalf("read msgFile: %v", err)
	}
	updated := string(updatedBytes)

	for _, stale := range []string{
		"old-model",
		"X-Agent-Orchestrator:",
		"X-Agent-Planner:",
		"X-Agent-Reviewer:",
		"X-Agent-Committer:",
		"X-Agent-Harness:",
		"anthropic/claude-sonnet-4",
	} {
		if strings.Contains(updated, stale) {
			t.Errorf("expected stale trailer %q stripped, got:\n%s", stale, updated)
		}
	}

	for _, keep := range []string{
		"Signed-off-by: Ada Lovelace <ada@analytical.engine>",
		"Fixes: #42",
		"# Please enter the commit message for your changes.",
	} {
		if !strings.Contains(updated, keep) {
			t.Errorf("expected human trailer/comment %q preserved, got:\n%s", keep, updated)
		}
	}

	wantBlock := "Assisted-by: gpt-5\nX-Agent-Implementer: openai/gpt-5"
	blockIdx := strings.Index(updated, wantBlock)
	commentIdx := strings.Index(updated, "# Please enter")
	if blockIdx < 0 {
		t.Fatalf("expected new trailers in exact order %q, got:\n%s", wantBlock, updated)
	}
	if blockIdx > commentIdx {
		t.Errorf("expected trailers above git comment lines, got:\n%s", updated)
	}
}

func TestCommit_AmendReplacesStaleTrailersAndUpdatesAuthor(t *testing.T) {
	// Verify InspectCommitArgs edge cases first.
	inspectCases := []struct {
		name          string
		args          []string
		wantAmend     bool
		wantAuthor    bool
		wantResetAuth bool
	}{
		{"plain amend", []string{"--amend", "--no-edit"}, true, false, false},
		{"amend inside -m ignored", []string{"-m", "--amend"}, false, false, false},
		{"amend inside -am ignored", []string{"-am", "--amend"}, false, false, false},
		{"amend after -- pathspec ignored", []string{"-m", "hi", "--", "--amend"}, false, false, false},
		{"explicit --author space", []string{"--amend", "--author", "Bob <b@e.com>"}, true, true, false},
		{"explicit --author equals", []string{"--amend", "--author=Bob <b@e.com>"}, true, true, false},
		{"author inside -m ignored", []string{"--amend", "-m", "--author"}, true, false, false},
		{"reset-author detected", []string{"--amend", "--reset-author"}, true, false, true},
	}
	for _, tc := range inspectCases {
		gotAmend, gotAuthor, gotReset := InspectCommitArgs(tc.args)
		if gotAmend != tc.wantAmend || gotAuthor != tc.wantAuthor || gotReset != tc.wantResetAuth {
			t.Errorf("InspectCommitArgs(%v) = (%v, %v, %v), want (%v, %v, %v)",
				tc.args, gotAmend, gotAuthor, gotReset, tc.wantAmend, tc.wantAuthor, tc.wantResetAuth)
		}
	}

	env := setupTestRepo(t)
	repo, err := Discover(env.repoDir)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}

	// Unborn repo returns HeadAuthorIdentity == false.
	if _, ok := repo.HeadAuthorIdentity(); ok {
		t.Fatalf("expected HeadAuthorIdentity false on unborn repo")
	}

	// 1. Initial AI commit with Planner + Impl + Reviewer + Harness + Signed-off-by (-s).
	writeFile(t, filepath.Join(env.repoDir, "main.go"), "package main\n", 0o644)
	mustGit(t, env.repoDir, "add", "main.go")

	code, err := repo.Commit(CommitRequest{
		AuthorName:  "Ada Lovelace by claude-sonnet-4",
		AuthorEmail: "ada@analytical.engine",
		Trailers: []string{
			"Assisted-by: claude-code:claude-sonnet-4",
			"X-Agent-Planner: openai/o3",
			"X-Agent-Implementer: anthropic/claude-sonnet-4",
			"X-Agent-Reviewer: google/gemini-2.5-pro",
			"X-Agent-Harness: claude-code@1.0.0",
		},
		Args: []string{"-s", "-m", "feat: initial ai commit"},
	})
	if err != nil || code != 0 {
		t.Fatalf("initial Commit failed: code=%d err=%v", code, err)
	}

	headIdent, ok := repo.HeadAuthorIdentity()
	if !ok || headIdent.Name != "Ada Lovelace by claude-sonnet-4" || headIdent.Email != "ada@analytical.engine" {
		t.Fatalf("HeadAuthorIdentity = (%+v, %v)", headIdent, ok)
	}

	origAuthorDate := mustGit(t, env.repoDir, "log", "-1", "--format=%aI")

	// 2. Amend with only a new Implementer: stale Planner/Reviewer/Harness must be cleared,
	// Signed-off-by and AuthorDate preserved, and Author updated without duplicate "by".
	code, err = repo.Commit(CommitRequest{
		AuthorName:  "Ada Lovelace by gpt-5",
		AuthorEmail: "ada@analytical.engine",
		Trailers: []string{
			"Assisted-by: gpt-5",
			"X-Agent-Implementer: openai/gpt-5",
		},
		Args: []string{"--amend", "--no-edit"},
	})
	if err != nil || code != 0 {
		t.Fatalf("amend Commit failed: code=%d err=%v", code, err)
	}

	amendAuthor := mustGit(t, env.repoDir, "log", "-1", "--format=%an|%ae|%aI")
	wantAmendAuthor := "Ada Lovelace by gpt-5|ada@analytical.engine|" + origAuthorDate
	if amendAuthor != wantAmendAuthor {
		t.Errorf("amended author = %q, want %q", amendAuthor, wantAmendAuthor)
	}

	amendBody := mustGit(t, env.repoDir, "log", "-1", "--format=%B")
	for _, stale := range []string{"X-Agent-Planner:", "X-Agent-Reviewer:", "X-Agent-Harness:", "claude-sonnet-4"} {
		if strings.Contains(amendBody, stale) {
			t.Errorf("amended commit still has stale %q:\n%s", stale, amendBody)
		}
	}
	for _, want := range []string{
		"Signed-off-by: Ada Lovelace <ada@analytical.engine>",
		"Assisted-by: gpt-5",
		"X-Agent-Implementer: openai/gpt-5",
	} {
		if !strings.Contains(amendBody, want) {
			t.Errorf("amended commit missing %q:\n%s", want, amendBody)
		}
	}

	// 3. Amend with ClearManagedTrailers: all 7 managed AI trailers removed, Signed-off-by kept,
	// Author restored to pure human name.
	code, err = repo.Commit(CommitRequest{
		AuthorName:           "Ada Lovelace",
		AuthorEmail:          "ada@analytical.engine",
		ClearManagedTrailers: true,
		Args:                 []string{"--amend", "--no-edit"},
	})
	if err != nil || code != 0 {
		t.Fatalf("clear-trailers amend Commit failed: code=%d err=%v", code, err)
	}

	clearedAuthor := mustGit(t, env.repoDir, "log", "-1", "--format=%an|%ae")
	if clearedAuthor != "Ada Lovelace|ada@analytical.engine" {
		t.Errorf("cleared author = %q, want Ada Lovelace|ada@analytical.engine", clearedAuthor)
	}
	clearedBody := mustGit(t, env.repoDir, "log", "-1", "--format=%B")
	for _, key := range managedTrailerKeys {
		if strings.Contains(clearedBody, key+":") {
			t.Errorf("expected managed trailer %q cleared, got:\n%s", key, clearedBody)
		}
	}
	if !strings.Contains(clearedBody, "Signed-off-by: Ada Lovelace <ada@analytical.engine>") {
		t.Errorf("expected Signed-off-by preserved after ClearManagedTrailers, got:\n%s", clearedBody)
	}
}

func TestRepo_LookupEnvInjection(t *testing.T) {
	env := setupTestRepo(t)
	mustGit(t, env.repoDir, "config", "--unset", "user.name")
	mustGit(t, env.repoDir, "config", "--unset", "user.email")
	mustGit(t, env.repoDir, "config", "core.hooksPath", "~/injected-hooks")

	repo, err := Discover(env.repoDir)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}

	injectedHome := filepath.Join(env.root, "virtual-home")
	injectedEnv := map[string]string{
		"GIT_AUTHOR_NAME":  "Injected Author",
		"GIT_AUTHOR_EMAIL": "injected@example.com",
		"HOME":             injectedHome,
		"USERPROFILE":      injectedHome,
	}
	repo.LookupEnv = func(key string) (string, bool) {
		v, ok := injectedEnv[key]
		return v, ok
	}

	ident, err := repo.UserIdentity()
	if err != nil {
		t.Fatalf("UserIdentity: %v", err)
	}
	if ident.Name != "Injected Author" || ident.Email != "injected@example.com" {
		t.Errorf("UserIdentity = %+v, want Injected Author <injected@example.com>", ident)
	}

	hooksDir, err := repo.EffectiveHooksDir()
	if err != nil {
		t.Fatalf("EffectiveHooksDir: %v", err)
	}
	wantHooksDir := filepath.Join(injectedHome, "injected-hooks")
	if hooksDir != wantHooksDir {
		t.Errorf("EffectiveHooksDir = %q, want %q", hooksDir, wantHooksDir)
	}
}

func TestResolveHomeDir_PriorityAndFallback(t *testing.T) {
	root := t.TempDir()
	homePreferred := filepath.Join(root, "home-preferred")
	userProfileFallback := filepath.Join(root, "userprofile-fallback")

	lookupHomeFirst := func(key string) (string, bool) {
		switch key {
		case "HOME":
			return homePreferred, true
		case "USERPROFILE":
			return userProfileFallback, true
		default:
			return "", false
		}
	}
	gotHome, err := resolveHomeDir(lookupHomeFirst)
	if err != nil || gotHome != homePreferred {
		t.Fatalf("resolveHomeDir(HOME preferred) = (%q, %v), want (%q, nil)", gotHome, err, homePreferred)
	}

	// Verify resolveHomeDir falls back to USERPROFILE on Windows when HOME is empty.
	lookupUserProfileOnly := func(key string) (string, bool) {
		if key == "USERPROFILE" {
			return userProfileFallback, true
		}
		return "", false
	}
	resolved, err := resolveHomeDir(lookupUserProfileOnly)
	if err != nil {
		t.Fatalf("resolveHomeDir(USERPROFILE only): %v", err)
	}
	if runtime.GOOS == "windows" && resolved != userProfileFallback {
		t.Fatalf("resolveHomeDir(USERPROFILE only) = %q, want %q", resolved, userProfileFallback)
	}
}

func TestDiscoverWithGitBin_And_GitBinPropagation(t *testing.T) {
	env := setupTestRepo(t)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("LookPath(git): %v", err)
	}

	repo, err := DiscoverWithGitBin(env.repoDir, realGit)
	if err != nil {
		t.Fatalf("DiscoverWithGitBin: %v", err)
	}
	if repo.GitBin != realGit {
		t.Fatalf("repo.GitBin = %q, want %q", repo.GitBin, realGit)
	}

	writeFile(t, filepath.Join(env.repoDir, "bin.txt"), "hello\n", 0o644)
	mustGit(t, env.repoDir, "add", "bin.txt")
	code, err := repo.Commit(CommitRequest{
		AuthorName:  "Ada Lovelace by cursor",
		AuthorEmail: "ada@analytical.engine",
		Trailers: []string{
			"Assisted-by: cursor",
			"X-Agent-Harness: cursor",
		},
		Args: []string{"-m", "feat: commit using explicit GitBin"},
	})
	if err != nil || code != 0 {
		t.Fatalf("Commit with explicit GitBin failed: code=%d err=%v", code, err)
	}

	// Verify query methods work with explicit GitBin.
	if name, err := repo.ConfigGet(false, "user.name"); err != nil || name != "Ada Lovelace" {
		t.Fatalf("ConfigGet with GitBin = (%q, %v)", name, err)
	}
	lines, err := repo.BlameFile(BlameOptions{File: "bin.txt"})
	if err != nil || len(lines) != 1 || !lines[0].Attribution.IsAI {
		t.Fatalf("BlameFile with GitBin = (%+v, %v)", lines, err)
	}
	var logCount int
	if err := repo.StreamLog(LogQueryOptions{}, func(CommitLogEntry) error {
		logCount++
		return nil
	}); err != nil || logCount != 1 {
		t.Fatalf("StreamLog with GitBin = (%d, %v)", logCount, err)
	}

	// Verify bogus GitBin fails instead of silently falling back to bare "git".
	bogusGit := filepath.Join(env.root, "nonexistent-git-binary")
	if _, err := DiscoverWithGitBin(env.repoDir, bogusGit); err == nil {
		t.Fatal("expected DiscoverWithGitBin to fail with bogus GitBin")
	}
	badRepo := &Repo{
		WorkDir:      env.repoDir,
		TopLevel:     env.repoDir,
		GitDir:       filepath.Join(env.repoDir, ".git"),
		GitCommonDir: filepath.Join(env.repoDir, ".git"),
		GitBin:       bogusGit,
	}
	if _, err := badRepo.ConfigGet(false, "user.name"); err == nil {
		t.Fatal("expected ConfigGet to fail with bogus GitBin")
	}
	if _, err := badRepo.Commit(CommitRequest{Args: []string{"--allow-empty", "-m", "fail"}}); err == nil {
		t.Fatal("expected Commit to fail with bogus GitBin")
	}
	if _, err := badRepo.BlameFile(BlameOptions{File: "bin.txt"}); err == nil {
		t.Fatal("expected BlameFile to fail with bogus GitBin")
	}
	if err := badRepo.StreamLog(LogQueryOptions{}, func(CommitLogEntry) error { return nil }); err == nil {
		t.Fatal("expected StreamLog to fail with bogus GitBin")
	}
}

func TestDiscoverTarget_CDDirsGitDirWorkTreeAndEnv(t *testing.T) {
	env := setupTestRepo(t)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("LookPath(git): %v", err)
	}

	// Nested subrepo inside env.root/parent/child/subrepo
	subRepoDir := filepath.Join(env.root, "parent", "child", "subrepo")
	if err := os.MkdirAll(subRepoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, subRepoDir, "init")
	mustGit(t, subRepoDir, "config", "user.name", "Sub User")
	mustGit(t, subRepoDir, "config", "user.email", "sub@example.com")

	// 1. Repeatable -C in order from env.root
	rCD, err := DiscoverTarget(env.root, realGit, []string{"parent", "", "child", "subrepo"}, "", "", nil)
	if err != nil {
		t.Fatalf("DiscoverTarget(-C chain): %v", err)
	}
	if rCD.TopLevel != subRepoDir || rCD.WorkDir != subRepoDir {
		t.Errorf("DiscoverTarget(-C) TopLevel=%q WorkDir=%q, want %q", rCD.TopLevel, rCD.WorkDir, subRepoDir)
	}

	// Commit using PrefixArgs containing repeatable -C must run from original cwd without doubling -C!
	writeFile(t, filepath.Join(subRepoDir, "cd.txt"), "via -C\n", 0o644)
	mustGit(t, subRepoDir, "add", "cd.txt")
	code, err := rCD.Commit(CommitRequest{
		PrefixArgs:  []string{"-C", "parent", "-C", "child", "-C", "subrepo"},
		AuthorName:  "Sub User by cursor",
		AuthorEmail: "sub@example.com",
		Trailers:    []string{"Assisted-by: cursor", "X-Agent-Harness: cursor"},
		Args:        []string{"-m", "feat: commit via repeatable -C"},
	})
	if err != nil || code != 0 {
		t.Fatalf("Commit with -C PrefixArgs failed: code=%d err=%v", code, err)
	}
	if got := mustGit(t, subRepoDir, "log", "-1", "--format=%an"); got != "Sub User by cursor" {
		t.Errorf("subrepo commit author = %q, want Sub User by cursor", got)
	}

	// 2. --git-dir + --work-tree from an unrelated non-repo cwd
	outsideDir := filepath.Join(env.root, "outside")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rFlags, err := DiscoverTarget(outsideDir, realGit, nil, filepath.Join(env.repoDir, ".git"), env.repoDir, nil)
	if err != nil {
		t.Fatalf("DiscoverTarget(--git-dir/--work-tree): %v", err)
	}
	if rFlags.TopLevel != env.repoDir || rFlags.GitDir != filepath.Join(env.repoDir, ".git") {
		t.Errorf("DiscoverTarget(flags) TopLevel=%q GitDir=%q", rFlags.TopLevel, rFlags.GitDir)
	}
	if name, err := rFlags.ConfigGet(false, "user.name"); err != nil || name != "Ada Lovelace" {
		t.Errorf("rFlags.ConfigGet(user.name) = (%q, %v), want Ada Lovelace", name, err)
	}
	sessPath, err := rFlags.SessionPath()
	if err != nil || sessPath != filepath.Join(env.repoDir, ".git", "by-session.json") {
		t.Errorf("rFlags.SessionPath() = (%q, %v)", sessPath, err)
	}

	// 3. GIT_DIR / GIT_WORK_TREE via lookup from outsideDir
	envLookup := func(k string) (string, bool) {
		switch k {
		case "GIT_DIR":
			return filepath.Join(env.repoDir, ".git"), true
		case "GIT_WORK_TREE":
			return env.repoDir, true
		default:
			return os.LookupEnv(k)
		}
	}
	rEnv, err := DiscoverTarget(outsideDir, realGit, nil, "", "", envLookup)
	if err != nil {
		t.Fatalf("DiscoverTarget(GIT_DIR/GIT_WORK_TREE): %v", err)
	}
	if rEnv.TopLevel != env.repoDir || rEnv.GitDir != filepath.Join(env.repoDir, ".git") {
		t.Errorf("DiscoverTarget(env) TopLevel=%q GitDir=%q", rEnv.TopLevel, rEnv.GitDir)
	}
}

func TestCommit_PrefixArgsHooksPathOverrideAndLocalePreservation(t *testing.T) {
	env := setupTestRepo(t)
	repo, err := Discover(env.repoDir)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}

	// Unit tests for extractHooksPathOverride
	overrideLookup := func(k string) (string, bool) {
		if k == "MY_HOOKS_DIR" {
			return "/from/config-env", true
		}
		return "", false
	}
	if val, ok := extractHooksPathOverride([]string{"-C", "-c", "-c", "CORE.HOOKSPATH=/first", "-ccore.hooksPath=/second"}, overrideLookup); !ok || val != "/second" {
		t.Errorf("extractHooksPathOverride(-c) = (%q, %v), want (/second, true)", val, ok)
	}
	if val, ok := extractHooksPathOverride([]string{"--config-env=core.hooksPath=MY_HOOKS_DIR"}, overrideLookup); !ok || val != "/from/config-env" {
		t.Errorf("extractHooksPathOverride(--config-env=) = (%q, %v), want (/from/config-env, true)", val, ok)
	}
	if val, ok := extractHooksPathOverride([]string{"--config-env", "core.hooksPath=MY_HOOKS_DIR"}, overrideLookup); !ok || val != "/from/config-env" {
		t.Errorf("extractHooksPathOverride(--config-env space) = (%q, %v), want (/from/config-env, true)", val, ok)
	}
	if val, ok := extractHooksPathOverride([]string{"-c", "commit.gpgsign=false"}, overrideLookup); ok {
		t.Errorf("extractHooksPathOverride(unrelated) = (%q, true), want false", val)
	}

	// Set repo config core.hooksPath to .husky (which would fail if invoked).
	huskyDir := filepath.Join(env.repoDir, ".husky")
	writeFile(t, filepath.Join(huskyDir, "pre-commit"), "#!/bin/sh\necho 'wrong husky dir' >&2\nexit 99\n", 0o755)
	mustGit(t, env.repoDir, "config", "core.hooksPath", ".husky")

	// Create override hooks dir with pre-commit recording env (LC_ALL, LANG, GIT_TERMINAL_PROMPT)
	// and prepare-commit-msg adding a prefix.
	overrideHooksDir := filepath.Join(env.repoDir, ".override-hooks")
	envRecordFile := filepath.Join(env.root, "hook_env.txt")
	writeFile(t, filepath.Join(overrideHooksDir, "pre-commit"),
		"#!/bin/sh\nprintf 'LC_ALL=%s\\nLANG=%s\\nGIT_TERMINAL_PROMPT=%s\\n' \"$LC_ALL\" \"$LANG\" \"$GIT_TERMINAL_PROMPT\" > '"+hookExecPath(runtime.GOOS, envRecordFile)+"'\nexit 0\n",
		0o755,
	)
	writeFile(t, filepath.Join(overrideHooksDir, "prepare-commit-msg"),
		"#!/bin/sh\ntmp=\"$1.tmp\"\nprintf '[OVR] ' > \"$tmp\"\ncat \"$1\" >> \"$tmp\"\nmv \"$tmp\" \"$1\"\n",
		0o755,
	)

	// Verify gitQueryEnv pins LC_ALL=C and GIT_TERMINAL_PROMPT=0 while gitCommitEnv preserves user locale/prompt.
	t.Setenv("LC_ALL", "zh_CN.UTF-8")
	t.Setenv("LANG", "zh_CN.UTF-8")
	t.Setenv("GIT_TERMINAL_PROMPT", "1")

	qEnv := gitQueryEnv(nil)
	if !envHas(qEnv, "LC_ALL", "C") || !envHas(qEnv, "GIT_TERMINAL_PROMPT", "0") {
		t.Errorf("gitQueryEnv did not pin LC_ALL=C and GIT_TERMINAL_PROMPT=0")
	}
	cEnv := gitCommitEnv(nil)
	if !envHas(cEnv, "LC_ALL", "zh_CN.UTF-8") || !envHas(cEnv, "LANG", "zh_CN.UTF-8") || !envHas(cEnv, "GIT_TERMINAL_PROMPT", "1") {
		t.Errorf("gitCommitEnv did not preserve user LC_ALL/LANG/GIT_TERMINAL_PROMPT")
	}

	// End-to-end Commit with PrefixArgs overriding core.hooksPath via -c
	writeFile(t, filepath.Join(env.repoDir, "ovr.txt"), "override\n", 0o644)
	mustGit(t, env.repoDir, "add", "ovr.txt")
	var stderr bytes.Buffer
	code, err := repo.Commit(CommitRequest{
		PrefixArgs:  []string{"-c", "commit.gpgsign=false", "-c", "core.hooksPath=.override-hooks"},
		AuthorName:  "Ada Lovelace by cursor",
		AuthorEmail: "ada@analytical.engine",
		Trailers:    []string{"Assisted-by: cursor", "X-Agent-Harness: cursor"},
		Args:        []string{"-m", "feat: 中文提交信息"},
		Stderr:      &stderr,
	})
	if err != nil || code != 0 {
		t.Fatalf("Commit with PrefixArgs hooksPath override failed: code=%d err=%v stderr=%s", code, err, stderr.String())
	}

	hookEnvData, err := os.ReadFile(envRecordFile)
	if err != nil {
		t.Fatalf("read hook_env.txt: %v", err)
	}
	hookEnvStr := string(hookEnvData)
	for _, want := range []string{"LC_ALL=zh_CN.UTF-8", "LANG=zh_CN.UTF-8", "GIT_TERMINAL_PROMPT=1"} {
		if !strings.Contains(hookEnvStr, want) {
			t.Errorf("pre-commit hook env missing %q, got:\n%s", want, hookEnvStr)
		}
	}

	body := mustGit(t, env.repoDir, "log", "-1", "--format=%B")
	if !strings.HasPrefix(body, "[OVR] feat: 中文提交信息") {
		t.Errorf("expected [OVR] prefix and UTF-8 subject, got:\n%s", body)
	}
	if !strings.Contains(body, "Assisted-by: cursor\nX-Agent-Harness: cursor") {
		t.Errorf("expected trailers in body, got:\n%s", body)
	}
}

func envHas(env []string, key, wantVal string) bool {
	for _, entry := range env {
		eq := strings.IndexByte(entry, '=')
		if eq <= 0 {
			continue
		}
		k := entry[:eq]
		match := k == key
		if runtime.GOOS == "windows" {
			match = strings.EqualFold(k, key)
		}
		if match {
			return entry[eq+1:] == wantVal
		}
	}
	return false
}

func TestHasMergeHead_And_HeadAttribution(t *testing.T) {
	env := setupTestRepo(t)
	repo, err := Discover(env.repoDir)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}

	// Unborn repo
	if repo.HasMergeHead() {
		t.Fatal("expected HasMergeHead=false on unborn repo")
	}
	if _, _, ok := repo.HeadAttribution(); ok {
		t.Fatal("expected HeadAttribution ok=false on unborn repo")
	}

	// 1. Human commit
	writeFile(t, filepath.Join(env.repoDir, "shared.txt"), "base\n", 0o644)
	mustGit(t, env.repoDir, "add", "shared.txt")
	mustGit(t, env.repoDir, "commit", "-m", "chore: base commit")

	attr1, ident1, ok1 := repo.HeadAttribution()
	if !ok1 || attr1.IsAI || ident1.Name != "Ada Lovelace" || ident1.Email != "ada@analytical.engine" {
		t.Fatalf("human HeadAttribution = (%+v, %+v, %v)", attr1, ident1, ok1)
	}

	// 2. Harness-only AI commit
	writeFile(t, filepath.Join(env.repoDir, "shared.txt"), "main change\n", 0o644)
	mustGit(t, env.repoDir, "add", "shared.txt")
	code, err := repo.Commit(CommitRequest{
		AuthorName:  "Ada Lovelace by cursor",
		AuthorEmail: "ada@analytical.engine",
		Trailers: []string{
			"Assisted-by: cursor [go-test]",
			"X-Agent-Harness: cursor",
		},
		Args: []string{"-m", "feat: harness-only commit"},
	})
	if err != nil || code != 0 {
		t.Fatalf("harness-only commit failed: code=%d err=%v", code, err)
	}

	attr2, ident2, ok2 := repo.HeadAttribution()
	if !ok2 || !attr2.IsAI || attr2.PrimaryModel != "" || attr2.Metadata.Harness != "cursor" || len(attr2.Metadata.Implementers) != 0 {
		t.Fatalf("harness-only HeadAttribution = (%+v, %+v, %v)", attr2, ident2, ok2)
	}
	if ident2.Name != "Ada Lovelace by cursor" || ident2.Email != "ada@analytical.engine" {
		t.Errorf("ident2 = %+v", ident2)
	}

	// 3. Create a real merge conflict to test MERGE_HEAD detection and worktree isolation.
	defaultBranch := mustGit(t, env.repoDir, "rev-parse", "--abbrev-ref", "HEAD")
	mustGit(t, env.repoDir, "checkout", "-b", "conflict-branch", "HEAD~1")
	writeFile(t, filepath.Join(env.repoDir, "shared.txt"), "branch change\n", 0o644)
	mustGit(t, env.repoDir, "add", "shared.txt")
	mustGit(t, env.repoDir, "commit", "-m", "feat: conflicting branch commit")

	// Create a linked worktree before triggering merge conflict in main worktree.
	wtDir := filepath.Join(env.root, "wt-clean")
	mustGit(t, env.repoDir, "worktree", "add", wtDir, "-b", "clean-wt", "HEAD~1")
	wtRepo, err := Discover(wtDir)
	if err != nil {
		t.Fatalf("Discover(wtDir): %v", err)
	}

	mustGit(t, env.repoDir, "checkout", defaultBranch)
	mergeCmd := exec.Command("git", "merge", "conflict-branch")
	mergeCmd.Dir = env.repoDir
	if err := mergeCmd.Run(); err == nil {
		t.Fatal("expected git merge to fail with conflict")
	}

	if !repo.HasMergeHead() {
		t.Fatal("expected HasMergeHead=true during merge conflict")
	}
	if wtRepo.HasMergeHead() {
		t.Fatal("expected linked worktree HasMergeHead=false while main worktree has conflict")
	}

	mustGit(t, env.repoDir, "merge", "--abort")
	if repo.HasMergeHead() {
		t.Fatal("expected HasMergeHead=false after git merge --abort")
	}
}

func TestUserHooksDirAndCommitUnwrapsManagedGlobalHooks(t *testing.T) {
	env := setupTestRepo(t)
	managedDir := filepath.Join(env.home, ".git-by", "hooks")
	prevDir := filepath.Join(env.home, "prev-global-hooks")
	if err := os.MkdirAll(managedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(prevDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Place a poison pre-commit inside managedDir that would fail if Commit mirrored managedDir.
	writeFile(t, filepath.Join(managedDir, "pre-commit"), "#!/bin/sh\necho 'managed poison ran' >&2\nexit 99\n", 0o755)

	// Configure global core.hooksPath pointing to managedDir.
	mustGit(t, env.repoDir, "config", "--global", "core.hooksPath", filepath.ToSlash(managedDir))

	repo, err := Discover(env.repoDir)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	repo.ManagedGlobalHooksDir = managedDir

	// 1. Without by.previousHooksPath and without repo-local override, unwraps to .git/hooks.
	wantLocal := filepath.Join(repo.GitCommonDir, "hooks")
	got, err := repo.UserHooksDir(managedDir)
	if err != nil {
		t.Fatalf("UserHooksDir: %v", err)
	}
	if !sameHooksPath(got, wantLocal) {
		t.Fatalf("UserHooksDir = %q, want %q", got, wantLocal)
	}
	gotEff, err := repo.EffectiveHooksDir()
	if err != nil || !sameHooksPath(gotEff, wantLocal) {
		t.Fatalf("EffectiveHooksDir = (%q, %v), want %q", gotEff, err, wantLocal)
	}

	// Verify Repo.Commit mirrors .git/hooks (not managedDir) and executes repo-local pre-commit.
	localMarker := filepath.Join(env.root, "local_precommit.txt")
	writeFile(t, filepath.Join(wantLocal, "pre-commit"), "#!/bin/sh\necho ok > '"+hookExecPath(runtime.GOOS, localMarker)+"'\n", 0o755)
	writeFile(t, filepath.Join(env.repoDir, "u1.txt"), "1\n", 0o644)
	mustGit(t, env.repoDir, "add", "u1.txt")
	var stderr bytes.Buffer
	code, err := repo.Commit(CommitRequest{
		AuthorName:  "Ada Lovelace by gpt-5",
		AuthorEmail: "ada@analytical.engine",
		Trailers:    []string{"Assisted-by: gpt-5"},
		Args:        []string{"-m", "feat: unwrap managed hooks"},
		Stderr:      &stderr,
	})
	if err != nil || code != 0 {
		t.Fatalf("Commit with unwrapped global hooks failed: code=%d err=%v stderr=%s", code, err, stderr.String())
	}
	if _, statErr := os.Stat(localMarker); statErr != nil {
		t.Fatalf("expected repo-local pre-commit to run via unwrap: %v", statErr)
	}

	// 2. With by.previousHooksPath set, unwraps to by.previousHooksPath.
	mustGit(t, env.repoDir, "config", "--global", "by.previousHooksPath", filepath.ToSlash(prevDir))
	gotPrev, err := repo.UserHooksDir(managedDir)
	if err != nil {
		t.Fatalf("UserHooksDir with previousHooksPath: %v", err)
	}
	if !sameHooksPath(gotPrev, prevDir) {
		t.Fatalf("UserHooksDir = %q, want prevDir %q", gotPrev, prevDir)
	}

	// 3. Self-referential by.previousHooksPath pointing back to managedDir falls back to .git/hooks.
	mustGit(t, env.repoDir, "config", "--global", "by.previousHooksPath", filepath.ToSlash(managedDir))
	gotSafe, err := repo.UserHooksDir(managedDir)
	if err != nil {
		t.Fatalf("UserHooksDir self-ref guard: %v", err)
	}
	if !sameHooksPath(gotSafe, wantLocal) {
		t.Fatalf("UserHooksDir self-ref = %q, want %q", gotSafe, wantLocal)
	}

	// 4. Repo-local core.hooksPath (e.g. .husky) wins untouched over global managed hooks.
	mustGit(t, env.repoDir, "config", "core.hooksPath", ".husky")
	gotHusky, err := repo.UserHooksDir(managedDir)
	if err != nil {
		t.Fatalf("UserHooksDir repo-local .husky: %v", err)
	}
	wantHusky := filepath.Join(env.repoDir, ".husky")
	if !sameHooksPath(gotHusky, wantHusky) {
		t.Fatalf("UserHooksDir repo-local = %q, want %q", gotHusky, wantHusky)
	}
}
