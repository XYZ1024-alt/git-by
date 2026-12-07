package main

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/XYZ1024-alt/git-by/internal/setup"
	"github.com/XYZ1024-alt/git-by/internal/stats"
)

var (
	buildOnce sync.Once
	builtBin  string
	builtDir  string
	buildErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if builtDir != "" {
		_ = os.RemoveAll(builtDir)
	}
	os.Exit(code)
}

// ensureTestBinary compiles ./cmd/git-by once into a temporary directory so
// real `git by ...` subcommand dispatch and `git commit` hook invocations can
// be exercised end-to-end alongside in-process App.Run tests.
func ensureTestBinary(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "git-by-e2e-bin-*")
		if err != nil {
			buildErr = err
			return
		}
		builtDir = dir
		binName := "git-by"
		if runtime.GOOS == "windows" {
			binName += ".exe"
		}
		outPath := filepath.Join(dir, binName)
		pkgDir, err := os.Getwd()
		if err != nil {
			buildErr = err
			return
		}
		cmd := exec.Command("go", "build", "-o", outPath, pkgDir)
		if out, err := cmd.CombinedOutput(); err != nil {
			buildErr = &cmdBuildError{err: err, out: string(out)}
			return
		}
		builtBin = outPath
	})
	if buildErr != nil {
		t.Fatalf("failed to build git-by test binary: %v", buildErr)
	}
	return builtBin
}

type cmdBuildError struct {
	err error
	out string
}

func (e *cmdBuildError) Error() string {
	return e.err.Error() + "\n" + e.out
}

type testEnv struct {
	t         *testing.T
	rootDir   string
	repoDir   string
	homeDir   string
	globalCfg string
	binDir    string
}

func newTestRepo(t *testing.T) *testEnv {
	t.Helper()
	binPath := ensureTestBinary(t)
	binDir := filepath.Dir(binPath)

	root := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	homeDir := filepath.Join(root, "home")
	repoDir := filepath.Join(root, "repo")
	if err := os.MkdirAll(homeDir, 0o755); err != nil {
		t.Fatalf("mkdir home: %v", err)
	}
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}

	globalCfg := filepath.Join(homeDir, ".gitconfig")
	if err := os.WriteFile(globalCfg, []byte(""), 0o644); err != nil {
		t.Fatalf("create global gitconfig: %v", err)
	}

	env := &testEnv{
		t:         t,
		rootDir:   root,
		repoDir:   repoDir,
		homeDir:   homeDir,
		globalCfg: globalCfg,
		binDir:    binDir,
	}

	env.mustGit(repoDir, nil, "init", "-b", "main")
	env.mustGit(repoDir, nil, "config", "user.name", "Alice Lovelace")
	env.mustGit(repoDir, nil, "config", "user.email", "alice@example.com")
	return env
}

func stripHostShimDirFromPath(rawPath string) string {
	hostHome, _ := os.UserHomeDir()
	hostShimDir := ""
	if hostHome != "" {
		hostShimDir = filepath.Clean(filepath.Join(hostHome, ".git-by", "shims"))
	}
	var kept []string
	for _, entry := range filepath.SplitList(rawPath) {
		if strings.TrimSpace(entry) == "" {
			continue
		}
		clean := filepath.Clean(strings.Trim(entry, `"`))
		if hostShimDir != "" {
			if (runtime.GOOS == "windows" && strings.EqualFold(clean, hostShimDir)) || clean == hostShimDir {
				continue
			}
		}
		kept = append(kept, entry)
	}
	return strings.Join(kept, string(os.PathListSeparator))
}

func (e *testEnv) applyProcessEnv(extra map[string]string) func(string) (string, bool) {
	e.t.Helper()
	origPath := stripHostShimDirFromPath(os.Getenv("PATH"))
	newPath := e.binDir + string(os.PathListSeparator) + origPath

	targetHome := e.homeDir
	if h, ok := extra["HOME"]; ok && h != "" {
		targetHome = h
	}

	e.t.Setenv("PATH", newPath)
	e.t.Setenv("HOME", targetHome)
	e.t.Setenv("USERPROFILE", targetHome)
	e.t.Setenv("XDG_CONFIG_HOME", filepath.Join(targetHome, ".config"))
	e.t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	e.t.Setenv("GIT_CONFIG_GLOBAL", e.globalCfg)
	e.t.Setenv("GIT_CEILING_DIRECTORIES", e.rootDir)
	e.t.Setenv("GIT_BY_NO_PROCESS_PROBE", "1")
	if _, ok := extra["GIT_BY_SKIP_REGISTRY"]; !ok {
		e.t.Setenv("GIT_BY_SKIP_REGISTRY", "1")
	}
	// Clear any ambient GIT_BY_* / AI host / GIT_AUTHOR_* / GIT_COMMITTER_* / NO_COLOR in host shell.
	for _, k := range []string{
		"GIT_BY_ORCHESTRATOR",
		"GIT_BY_PLANNER",
		"GIT_BY_IMPLEMENTER",
		"GIT_BY_REVIEWER",
		"GIT_BY_COMMITTER",
		"GIT_BY_HARNESS",
		"GIT_BY_TOOLS",
		"GIT_BY_ACTIVE",
		"GIT_BY_DISABLE",
		"GIT_BY_HOME",
		"__GIT_BY_SHIM_DEPTH",
		"ANTIGRAVITY_AGENT",
		"ANTIGRAVITY_APP_DATA_DIR",
		"ANTIGRAVITY_CONVERSATION_ID",
		"ANTIGRAVITY_CSRF_TOKEN",
		"ANTIGRAVITY_GEMINI_DIR",
		"ANTIGRAVITY_LS_VERSION",
		"CLAUDECODE",
		"CLAUDE_CODE_SESSION_ID",
		"CLAUDE_CODE_ENTRYPOINT",
		"ANTHROPIC_MODEL",
		"CLAUDE_MODEL",
		"CODEX_THREAD_ID",
		"CODEX_SANDBOX",
		"CODEX_CI",
		"CODEX_MODEL",
		"OPENAI_MODEL",
		"GEMINI_CLI",
		"GEMINI_MODEL",
		"OPENCODE",
		"OPENCODE_SESSION_ID",
		"OPENCODE_MODEL",
		"OMP_MODEL",
		"OMP_PROVIDER",
		"OMP_CODING_AGENT_DIR",
		"PI_SESSION_FILE",
		"PI_SESSION_ID",
		"PI_CODING_AGENT",
		"PI_MODEL",
		"PI_PROVIDER",
		"PI_CODING_AGENT_DIR",
		"AIDER_MODEL",
		"CURSOR_TRACE_ID",
		"CURSOR_AGENT",
		"WINDSURF_AGENT",
		"GIT_AUTHOR_NAME",
		"GIT_AUTHOR_EMAIL",
		"GIT_COMMITTER_NAME",
		"GIT_COMMITTER_EMAIL",
		"NO_COLOR",
		"CODEX_HOME",
	} {
		if _, exists := extra[k]; !exists {
			e.t.Setenv(k, "")
			_ = os.Unsetenv(k)
		}
	}
	for k, v := range extra {
		e.t.Setenv(k, v)
	}
	return os.LookupEnv
}

func (e *testEnv) runApp(workDir string, extraEnv map[string]string, args ...string) (int, string, string) {
	e.t.Helper()
	lookup := e.applyProcessEnv(extraEnv)
	var stdout, stderr bytes.Buffer
	app := &App{
		stdin:     strings.NewReader(""),
		stdout:    &stdout,
		stderr:    &stderr,
		lookupEnv: lookup,
		workDir:   workDir,
	}
	code := app.Run(args)
	return code, stdout.String(), stderr.String()
}

func (e *testEnv) mustRunApp(workDir string, extraEnv map[string]string, args ...string) string {
	e.t.Helper()
	code, out, errOut := e.runApp(workDir, extraEnv, args...)
	if code != 0 {
		e.t.Fatalf("git-by %v exited %d\nstdout:\n%s\nstderr:\n%s", args, code, out, errOut)
	}
	return out
}

func (e *testEnv) gitCmd(workDir string, extraEnv map[string]string, args ...string) (int, string, string) {
	e.t.Helper()
	_ = e.applyProcessEnv(extraEnv)
	cmd := exec.Command("git", args...)
	cmd.Dir = workDir
	cmd.Env = os.Environ()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
		} else {
			e.t.Fatalf("failed to spawn git %v: %v", args, err)
		}
	}
	return code, stdout.String(), stderr.String()
}

func (e *testEnv) mustGit(workDir string, extraEnv map[string]string, args ...string) string {
	e.t.Helper()
	code, out, errOut := e.gitCmd(workDir, extraEnv, args...)
	if code != 0 {
		e.t.Fatalf("git %v exited %d\nstdout:\n%s\nstderr:\n%s", args, code, out, errOut)
	}
	return out
}

func (e *testEnv) writeFile(dir, rel, content string) {
	e.t.Helper()
	full := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		e.t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		e.t.Fatalf("write %s: %v", full, err)
	}
}

func TestMultiRoleRelayStatusCommitAndDenoising(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	// Stage multi-agent relay across all role aliases + tools + harness.
	env.mustRunApp(repo, nil, "set", "orch", "openai/o3-pro", "--harness", "pi@1.0.0")
	env.mustRunApp(repo, nil, "set", "plan", "google/gemini-2.5-pro")
	env.mustRunApp(repo, nil, "set", "impl", "openai/gpt-6-astra", "--tool", "golangci-lint")
	env.mustRunApp(repo, nil, "set", "code", "anthropic/claude-sonnet-4", "--tool=go-test")
	env.mustRunApp(repo, nil, "set", "rev", "anthropic/claude-opus-4")
	env.mustRunApp(repo, nil, "set", "commit", "anthropic/claude-haiku-4")

	// Verify colored status panel (default) vs NO_COLOR=1.
	coloredStatus := env.mustRunApp(repo, map[string]string{"TERM": "xterm-256color"}, "status")
	if !strings.Contains(coloredStatus, "\x1b[") {
		t.Fatalf("expected ANSI escape codes in default status output, got:\n%s", coloredStatus)
	}

	plainStatus := env.mustRunApp(repo, map[string]string{"NO_COLOR": "1"}, "status")
	if strings.Contains(plainStatus, "\x1b[") {
		t.Fatalf("expected zero ANSI escape codes when NO_COLOR=1, got:\n%s", plainStatus)
	}
	for _, want := range []string{
		"Alice Lovelace by gpt-6-astra & 1 more <alice@example.com>",
		"Alice Lovelace <alice@example.com> (untouched)",
		"Assisted-by: pi:gpt-6-astra [golangci-lint] [go-test]",
		"X-Agent-Orchestrator: openai/o3-pro",
		"X-Agent-Planner: google/gemini-2.5-pro",
		"X-Agent-Implementer: openai/gpt-6-astra, anthropic/claude-sonnet-4",
		"X-Agent-Reviewer: anthropic/claude-opus-4",
		"X-Agent-Committer: anthropic/claude-haiku-4",
		"X-Agent-Harness: pi@1.0.0",
	} {
		if !strings.Contains(plainStatus, want) {
			t.Fatalf("status output missing %q:\n%s", want, plainStatus)
		}
	}

	// Stage a file and commit via real `git by commit` subcommand dispatch too!
	env.writeFile(repo, "relay.go", "package relay\n")
	env.mustGit(repo, nil, "add", "relay.go")
	env.mustGit(repo, map[string]string{
		"GIT_COMMITTER_NAME":  "Alice Lovelace",
		"GIT_COMMITTER_EMAIL": "alice@example.com",
	}, "by", "commit", "-m", "feat: multi-agent relay")

	// Session file must be cleared after commit.
	sessionFile := strings.TrimSpace(env.mustGit(repo, nil, "rev-parse", "--git-path", "by-session.json"))
	if !filepath.IsAbs(sessionFile) {
		sessionFile = filepath.Join(repo, sessionFile)
	}
	if _, err := os.Stat(sessionFile); !os.IsNotExist(err) {
		t.Fatalf("expected by-session.json to be deleted after successful commit, got err=%v", err)
	}

	// Verify Author vs untouched Committer.
	identLine := strings.TrimSpace(env.mustGit(repo, nil, "log", "-1", "--format=%an|%ae|%cn|%ce"))
	wantIdent := "Alice Lovelace by gpt-6-astra & 1 more|alice@example.com|Alice Lovelace|alice@example.com"
	if identLine != wantIdent {
		t.Fatalf("commit identity = %q, want %q", identLine, wantIdent)
	}

	// Verify exact trailer ordering and absence of Co-authored-by / Signed-off-by.
	body := env.mustGit(repo, nil, "log", "-1", "--format=%B")
	if strings.Contains(body, "Co-authored-by:") || strings.Contains(body, "Signed-off-by:") {
		t.Fatalf("unexpected Co-authored-by or Signed-off-by in commit body:\n%s", body)
	}

	expectedOrder := []string{
		"Assisted-by: pi:gpt-6-astra [golangci-lint] [go-test]",
		"X-Agent-Orchestrator: openai/o3-pro",
		"X-Agent-Planner: google/gemini-2.5-pro",
		"X-Agent-Implementer: openai/gpt-6-astra, anthropic/claude-sonnet-4",
		"X-Agent-Reviewer: anthropic/claude-opus-4",
		"X-Agent-Committer: anthropic/claude-haiku-4",
		"X-Agent-Harness: pi@1.0.0",
	}
	lastIdx := -1
	for _, line := range expectedOrder {
		idx := strings.Index(body, line)
		if idx == -1 {
			t.Fatalf("commit body missing trailer %q:\n%s", line, body)
		}
		if idx <= lastIdx {
			t.Fatalf("trailer %q appeared out of order in commit body:\n%s", line, body)
		}
		lastIdx = idx
	}

	// Test --replace and smart X-Agent-Committer denoising when Committer == sole Implementer.
	env.mustRunApp(repo, nil, "set", "impl", "openai/old-model")
	env.mustRunApp(repo, nil, "set", "--replace", "impl", "anthropic/claude-sonnet-4")
	env.mustRunApp(repo, nil, "set", "commit", "anthropic/claude-sonnet-4")

	env.writeFile(repo, "denoise.go", "package relay\n\nconst X = 1\n")
	env.mustGit(repo, nil, "add", "denoise.go")
	env.mustRunApp(repo, nil, "commit", "-m", "feat: denoised sole implementer")

	body2 := env.mustGit(repo, nil, "log", "-1", "--format=%B")
	if !strings.Contains(body2, "Assisted-by: claude-sonnet-4") {
		t.Fatalf("expected Assisted-by: claude-sonnet-4, got:\n%s", body2)
	}
	if !strings.Contains(body2, "X-Agent-Implementer: anthropic/claude-sonnet-4") {
		t.Fatalf("expected sole X-Agent-Implementer, got:\n%s", body2)
	}
	if strings.Contains(body2, "openai/old-model") {
		t.Fatalf("--replace failed to overwrite previous implementer:\n%s", body2)
	}
	if strings.Contains(body2, "X-Agent-Committer:") {
		t.Fatalf("expected X-Agent-Committer to be denoised when identical to sole Implementer:\n%s", body2)
	}

	// Test `git by clear`.
	env.mustRunApp(repo, nil, "set", "plan", "openai/o3")
	if _, err := os.Stat(sessionFile); err != nil {
		t.Fatalf("expected session file after set: %v", err)
	}
	env.mustRunApp(repo, nil, "clear")
	if _, err := os.Stat(sessionFile); !os.IsNotExist(err) {
		t.Fatalf("expected session file removed after clear, got err=%v", err)
	}
}

func TestStatelessFlagsEnvPrecedenceAndNativePassthrough(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	// Initial commit so -am and --amend have tracked history.
	env.writeFile(repo, "a.txt", "v1\n")
	env.writeFile(repo, "b.txt", "v1\n")
	env.mustGit(repo, nil, "add", "a.txt", "b.txt")
	env.mustGit(repo, nil, "commit", "-m", "chore: initial human commit")

	// 1) Merge precedence: by-session.json < GIT_BY_* env < CLI flags, plus `-am` passthrough.
	env.mustRunApp(repo, nil, "set", "orch", "session/orch-model", "--tool", "session-tool")
	env.mustRunApp(repo, nil, "set", "plan", "session/plan-model")
	env.mustRunApp(repo, nil, "set", "impl", "session/impl-model")

	env.writeFile(repo, "a.txt", "v2\n")
	extraEnv := map[string]string{
		"GIT_BY_PLANNER":     "env/plan-model",
		"GIT_BY_IMPLEMENTER": "env/impl-model",
		"GIT_BY_REVIEWER":    "env/rev-model",
		"GIT_BY_HARNESS":     "cursor@0.49.0",
		"GIT_BY_TOOLS":       "env-tool",
	}
	// Note `-m` value intentionally mentions `--impl` to ensure flag stripping ignores `-m` arg!
	env.mustRunApp(repo, extraEnv,
		"commit",
		"--impl", "cli/impl-winner",
		"--tool=cli-tool",
		"-am", "feat: preserve --impl text inside commit message",
	)

	body := env.mustGit(repo, nil, "log", "-1", "--format=%B")
	for _, want := range []string{
		"feat: preserve --impl text inside commit message",
		"Assisted-by: cursor:impl-winner [session-tool] [env-tool] [cli-tool]",
		"X-Agent-Orchestrator: session/orch-model",
		"X-Agent-Planner: env/plan-model",
		"X-Agent-Implementer: cli/impl-winner",
		"X-Agent-Reviewer: env/rev-model",
		"X-Agent-Harness: cursor@0.49.0",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("expected %q in merged commit body:\n%s", want, body)
		}
	}

	// 2) `--amend` passthrough.
	env.mustRunApp(repo, nil,
		"commit",
		"--impl=google/gemini-2.5-pro",
		"--amend",
		"-m", "feat: amended via git by commit",
	)
	amendedBody := env.mustGit(repo, nil, "log", "-1", "--format=%B")
	if !strings.Contains(amendedBody, "feat: amended via git by commit") ||
		!strings.Contains(amendedBody, "X-Agent-Implementer: google/gemini-2.5-pro") {
		t.Fatalf("unexpected amended commit body:\n%s", amendedBody)
	}

	// 3) `-- <file>` pathspec passthrough (only commit a.txt while b.txt stays dirty).
	env.writeFile(repo, "a.txt", "v3\n")
	env.writeFile(repo, "b.txt", "v3\n")
	env.mustGit(repo, nil, "add", "a.txt", "b.txt")
	env.mustRunApp(repo, nil,
		"commit",
		"--impl", "openai/o3",
		"-m", "feat: pathspec a.txt only",
		"--", "a.txt",
	)
	changed := strings.TrimSpace(env.mustGit(repo, nil, "diff-tree", "--no-commit-id", "--name-only", "-r", "HEAD"))
	if changed != "a.txt" {
		t.Fatalf("expected only a.txt in commit, got %q", changed)
	}
	statusPorcelain := strings.TrimSpace(env.mustGit(repo, nil, "status", "--porcelain"))
	if !strings.Contains(statusPorcelain, "b.txt") {
		t.Fatalf("expected b.txt to remain staged/uncommitted, got status %q", statusPorcelain)
	}
}

func TestWorktreeConcurrentSessionIsolation(t *testing.T) {
	env := newTestRepo(t)
	mainWT := env.repoDir

	env.writeFile(mainWT, "README.txt", "seed\n")
	env.mustGit(mainWT, nil, "add", "README.txt")
	env.mustGit(mainWT, nil, "commit", "-m", "chore: seed")

	linkedWT := filepath.Join(env.rootDir, "wt-feature")
	env.mustGit(mainWT, nil, "worktree", "add", linkedWT, "-b", "feature/isolated")

	// Stage completely distinct models concurrently in mainWT and linkedWT.
	env.mustRunApp(mainWT, nil, "set", "impl", "anthropic/claude-sonnet-4", "--harness", "claude-code@1.0.0")
	env.mustRunApp(linkedWT, nil, "set", "impl", "google/gemini-2.5-pro", "--harness", "antigravity@2.0.0")

	mainStatus := env.mustRunApp(mainWT, map[string]string{"NO_COLOR": "1"}, "status")
	linkedStatus := env.mustRunApp(linkedWT, map[string]string{"NO_COLOR": "1"}, "status")

	if !strings.Contains(mainStatus, "anthropic/claude-sonnet-4") || strings.Contains(mainStatus, "google/gemini-2.5-pro") {
		t.Fatalf("main worktree status leaked or missing model:\n%s", mainStatus)
	}
	if !strings.Contains(linkedStatus, "google/gemini-2.5-pro") || strings.Contains(linkedStatus, "anthropic/claude-sonnet-4") {
		t.Fatalf("linked worktree status leaked or missing model:\n%s", linkedStatus)
	}

	// Commit in linkedWT first; mainWT session MUST stay untouched!
	env.writeFile(linkedWT, "feature.txt", "linked worktree\n")
	env.mustGit(linkedWT, nil, "add", "feature.txt")
	env.mustRunApp(linkedWT, nil, "commit", "-m", "feat: linked worktree commit")

	mainStatusAfter := env.mustRunApp(mainWT, map[string]string{"NO_COLOR": "1"}, "status")
	if !strings.Contains(mainStatusAfter, "anthropic/claude-sonnet-4") {
		t.Fatalf("committing in linked worktree unexpectedly cleared main worktree session:\n%s", mainStatusAfter)
	}

	// Now commit in mainWT and verify both commits recorded isolated authors & trailers.
	env.writeFile(mainWT, "main.txt", "main worktree\n")
	env.mustGit(mainWT, nil, "add", "main.txt")
	env.mustRunApp(mainWT, nil, "commit", "-m", "feat: main worktree commit")

	linkedAuthor := strings.TrimSpace(env.mustGit(linkedWT, nil, "log", "-1", "--format=%an"))
	mainAuthor := strings.TrimSpace(env.mustGit(mainWT, nil, "log", "-1", "--format=%an"))
	if linkedAuthor != "Alice Lovelace by gemini-2.5-pro" {
		t.Fatalf("linked worktree author = %q", linkedAuthor)
	}
	if mainAuthor != "Alice Lovelace by claude-sonnet-4" {
		t.Fatalf("main worktree author = %q", mainAuthor)
	}
}

func TestPreCommitFailurePreservesSessionAndPrepareCommitMsgChaining(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	hooksDir := filepath.Join(repo, ".git", "hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatalf("mkdir hooks: %v", err)
	}

	// Failing pre-commit hook (exits 23) + custom prepare-commit-msg hook that prefixes "[TICKET-7] ".
	preCommitPath := filepath.Join(hooksDir, "pre-commit")
	if err := os.WriteFile(preCommitPath, []byte("#!/bin/sh\necho 'lint failed' >&2\nexit 23\n"), 0o755); err != nil {
		t.Fatalf("write pre-commit: %v", err)
	}
	prepMsgPath := filepath.Join(hooksDir, "prepare-commit-msg")
	prepScript := "#!/bin/sh\nTMP=\"$1.tmp\"\nprintf '[TICKET-7] ' > \"$TMP\"\ncat \"$1\" >> \"$TMP\"\nmv \"$TMP\" \"$1\"\n"
	if err := os.WriteFile(prepMsgPath, []byte(prepScript), 0o755); err != nil {
		t.Fatalf("write prepare-commit-msg: %v", err)
	}

	env.mustRunApp(repo, nil, "set", "impl", "anthropic/claude-sonnet-4")
	env.mustRunApp(repo, nil, "set", "rev", "openai/o3")

	env.writeFile(repo, "app.go", "package app\n")
	env.mustGit(repo, nil, "add", "app.go")

	code, _, errOut := env.runApp(repo, nil, "commit", "-m", "feat: guarded change")
	if code != 1 {
		t.Fatalf("expected failing pre-commit exit code 1 from git commit, got %d (stderr: %s)", code, errOut)
	}
	if !strings.Contains(errOut, "lint failed") {
		t.Fatalf("expected pre-commit stderr 'lint failed', got %q", errOut)
	}

	// Also verify native git option error exit code (129) is forwarded verbatim while preserving session.
	badFlagCode, _, _ := env.runApp(repo, nil, "commit", "--unknown-native-git-flag-xyz")
	if badFlagCode != 129 {
		t.Fatalf("expected git commit usage exit code 129, got %d", badFlagCode)
	}

	sessionFile := filepath.Join(repo, ".git", "by-session.json")
	if _, err := os.Stat(sessionFile); err != nil {
		t.Fatalf("expected by-session.json to be preserved on failed pre-commit: %v", err)
	}

	// Fix pre-commit hook and retry `git by commit` without re-staging provenance.
	if err := os.WriteFile(preCommitPath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("fix pre-commit: %v", err)
	}
	env.mustRunApp(repo, nil, "commit", "-m", "feat: guarded change")

	if _, err := os.Stat(sessionFile); !os.IsNotExist(err) {
		t.Fatalf("expected by-session.json cleared after retry succeeded, got err=%v", err)
	}

	body := env.mustGit(repo, nil, "log", "-1", "--format=%B")
	if !strings.HasPrefix(body, "[TICKET-7] feat: guarded change") {
		t.Fatalf("expected original prepare-commit-msg prefix '[TICKET-7] ', got:\n%s", body)
	}
	if !strings.Contains(body, "Assisted-by: claude-sonnet-4") ||
		!strings.Contains(body, "X-Agent-Reviewer: openai/o3") {
		t.Fatalf("expected AI trailers after chained prepare-commit-msg, got:\n%s", body)
	}
}

func TestRemovedLegacySubcommandsReturnError(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	for _, removed := range []string{"harness-hook", "init-skill", "prompt"} {
		code, _, errOut := env.runApp(repo, nil, removed)
		if code == 0 || !strings.Contains(errOut, "unknown command") {
			t.Fatalf("removed subcommand %q expected unknown command error, got code=%d stderr=%q", removed, code, errOut)
		}
		helpCode, _, helpErr := env.runApp(repo, nil, "help", removed)
		if helpCode == 0 || !strings.Contains(helpErr, "unknown help topic") {
			t.Fatalf("help for removed subcommand %q expected unknown help topic, got code=%d stderr=%q", removed, helpCode, helpErr)
		}
	}

	// Internal plumbing `hook` command requires a hook name and remains hidden from root help.
	if code, _, errOut := env.runApp(repo, nil, "hook"); code == 0 || !strings.Contains(errOut, "usage") {
		t.Fatalf("expected bare 'hook' to fail with usage, got code=%d stderr=%q", code, errOut)
	}
	if helpCode, _, helpErr := env.runApp(repo, nil, "help", "hook"); helpCode == 0 || !strings.Contains(helpErr, "unknown help topic") {
		t.Fatalf("expected 'help hook' to remain hidden, got code=%d stderr=%q", helpCode, helpErr)
	}

	rootHelp := env.mustRunApp(repo, nil, "help")
	for _, removed := range []string{"harness-hook", "init-skill", "git by hook"} {
		if strings.Contains(rootHelp, removed) {
			t.Fatalf("root help still mentions removed/hidden feature %q:\n%s", removed, rootHelp)
		}
	}
}

func TestStatsJSONTerminalBadgeAndHelp(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	// Commit 1: pure human commit (3 lines added).
	env.writeFile(repo, "human.txt", "h1\nh2\nh3\n")
	env.mustGit(repo, nil, "add", "human.txt")
	env.mustGit(repo, nil, "commit", "-m", "docs: human notes")

	// Commit 2: AI multi-role commit (4 lines added).
	env.writeFile(repo, "ai1.go", "package ai\n\nfunc A() int {\n\treturn 42\n}\n")
	env.mustGit(repo, nil, "add", "ai1.go")
	env.mustRunApp(repo, nil,
		"commit",
		"--plan", "openai/o3",
		"--impl", "anthropic/claude-sonnet-4",
		"--harness", "claude-code@1.0.0",
		"-m", "feat: ai module A",
	)

	// Commit 3: second AI commit (2 lines added).
	env.writeFile(repo, "ai2.go", "package ai\nvar B = 7\n")
	env.mustGit(repo, nil, "add", "ai2.go")
	env.mustRunApp(repo, nil,
		"commit",
		"--impl", "openai/gpt-5",
		"-m", "feat: ai module B",
	)

	// 1) `git by stats --json`
	jsonOut := env.mustRunApp(repo, nil, "stats", "--json", "--top", "3")
	var report stats.Report
	if err := json.Unmarshal([]byte(jsonOut), &report); err != nil {
		t.Fatalf("failed to decode stats --json output: %v\nraw:\n%s", err, jsonOut)
	}
	if report.TotalCommits != 3 || report.Human.Commits != 1 || report.AI.Commits != 2 {
		t.Fatalf("unexpected commit counts in stats report: %+v", report)
	}
	if len(report.Implementers) != 2 || len(report.Planners) != 1 {
		t.Fatalf("unexpected role leaderboards in stats report: %+v", report)
	}

	// 2) `git by stats` terminal + `--badge` SVG generation + XML validity.
	badgeRel := filepath.Join("badges", "ai-provenance.svg")
	termOut := env.mustRunApp(repo, map[string]string{"NO_COLOR": "1"}, "stats", "--badge", badgeRel)
	if strings.Contains(termOut, "\x1b[") {
		t.Fatalf("expected NO_COLOR=1 stats output to have no ANSI codes:\n%s", termOut)
	}
	if !strings.Contains(termOut, "claude-sonnet-4") && !strings.Contains(termOut, "anthropic/claude-sonnet-4") {
		t.Fatalf("expected implementer model in terminal stats output:\n%s", termOut)
	}

	badgeFull := filepath.Join(repo, badgeRel)
	svgBytes, err := os.ReadFile(badgeFull)
	if err != nil {
		t.Fatalf("expected SVG badge file at %s: %v", badgeFull, err)
	}
	if !strings.Contains(string(svgBytes), "<svg") {
		t.Fatalf("badge file missing <svg> element:\n%s", string(svgBytes))
	}
	dec := xml.NewDecoder(bytes.NewReader(svgBytes))
	for {
		_, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("generated SVG badge is not well-formed XML: %v\nsvg:\n%s", err, string(svgBytes))
		}
	}

	verOut := env.mustRunApp(repo, nil, "version")
	if !strings.Contains(verOut, version) {
		t.Fatalf("unexpected version output: %q", verOut)
	}
	helpOut := env.mustRunApp(repo, nil, "--help")
	if !strings.Contains(helpOut, "Workflow Commands:") || !strings.Contains(helpOut, "setup [flags]") {
		t.Fatalf("unexpected help output: %q", helpOut)
	}
}

func TestSetupShimInstallDryRunIdempotencyAndUninstall(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	virtHome := filepath.Join(env.rootDir, "virtual-home")
	if err := os.MkdirAll(virtHome, 0o755); err != nil {
		t.Fatalf("mkdir virtHome: %v", err)
	}
	homeEnv := map[string]string{"HOME": virtHome, "USERPROFILE": virtHome}
	shimPath := setup.ShimBinaryPath(virtHome, nil, runtime.GOOS)

	// 1) --dry-run + --no-color previews without writing files.
	dryOut := env.mustRunApp(repo, homeEnv, "setup", "--dry-run", "--no-color")
	if strings.Contains(dryOut, "\x1b[") {
		t.Fatalf("expected no ANSI codes with --no-color, got:\n%s", dryOut)
	}
	if !strings.Contains(dryOut, "dry-run") || !strings.Contains(dryOut, shimPath) {
		t.Fatalf("unexpected dry-run output:\n%s", dryOut)
	}
	if _, err := os.Stat(shimPath); !os.IsNotExist(err) {
		t.Fatalf("dry-run unexpectedly created shim at %s (err=%v)", shimPath, err)
	}

	// 2) Install shim and shell profiles.
	installOut := env.mustRunApp(repo, homeEnv, "setup", "--no-color")
	if !strings.Contains(installOut, "[installed]") || !strings.Contains(installOut, shimPath) {
		t.Fatalf("unexpected setup install output:\n%s", installOut)
	}
	if _, err := os.Stat(shimPath); err != nil {
		t.Fatalf("expected shim created at %s: %v", shimPath, err)
	}

	// 3) Second run is idempotent.
	secondOut := env.mustRunApp(repo, homeEnv, "setup", "--no-color")
	if !strings.Contains(secondOut, shimPath) {
		t.Fatalf("unexpected idempotent setup output:\n%s", secondOut)
	}

	// 4) --no-path + --remove removes shim cleanly.
	removeOut := env.mustRunApp(repo, homeEnv, "setup", "--uninstall", "--no-color")
	if !strings.Contains(removeOut, "[removed]") {
		t.Fatalf("unexpected uninstall output:\n%s", removeOut)
	}
	if _, err := os.Stat(shimPath); !os.IsNotExist(err) {
		t.Fatalf("expected shim deleted after --uninstall, err=%v", err)
	}

	// 5) --no-path install works without modifying profiles.
	noPathHome := filepath.Join(env.rootDir, "nopath-home")
	if err := os.MkdirAll(noPathHome, 0o755); err != nil {
		t.Fatal(err)
	}
	noPathEnv := map[string]string{"HOME": noPathHome, "USERPROFILE": noPathHome}
	noPathOut := env.mustRunApp(repo, noPathEnv, "setup", "--no-path", "--no-color")
	if !strings.Contains(noPathOut, "Prepend") {
		t.Fatalf("expected manual PATH hint with --no-path:\n%s", noPathOut)
	}
	if _, err := os.Stat(setup.ShimBinaryPath(noPathHome, nil, runtime.GOOS)); err != nil {
		t.Fatalf("expected shim installed with --no-path: %v", err)
	}

	// 6) Validation errors and help text.
	helpSetup := env.mustRunApp(repo, nil, "help", "setup")
	for _, flag := range []string{"--no-path", "--no-hooks", "--system", "--uninstall", "--remove", "--dry-run", "--no-color"} {
		if !strings.Contains(helpSetup, flag) {
			t.Fatalf("help setup missing %q:\n%s", flag, helpSetup)
		}
	}
	if code, _, errOut := env.runApp(repo, homeEnv, "setup", "--no-path", "--system"); code != 1 || errOut == "" {
		t.Fatalf("expected exit 1 combining --no-path and --system, got code=%d stderr=%q", code, errOut)
	}
	if code, _, errOut := env.runApp(repo, homeEnv, "setup", "--agent", "claude"); code != 1 || errOut == "" {
		t.Fatalf("expected exit 1 for removed --agent flag, got code=%d stderr=%q", code, errOut)
	}
}

func TestStatsBadgeThemeCLI(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	env.writeFile(repo, "human.txt", "line1\nline2\n")
	env.mustGit(repo, nil, "add", "human.txt")
	env.mustGit(repo, nil, "commit", "-m", "docs: human commit")

	env.writeFile(repo, "ai.go", "package ai\n\nfunc Run() {}\n")
	env.mustGit(repo, nil, "add", "ai.go")
	env.mustRunApp(repo, nil,
		"commit",
		"--plan", "openai/o3",
		"--impl", "anthropic/claude-sonnet-4",
		"--harness", "pi@1.0.0",
		"-m", "feat: ai commit",
	)

	checkStrictXML := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read SVG %s: %v", path, err)
		}
		dec := xml.NewDecoder(bytes.NewReader(data))
		dec.Strict = true
		for {
			_, err := dec.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("SVG %s is not strict XML: %v\n%s", path, err, string(data))
			}
		}
		return string(data)
	}

	// 1) --theme dark
	darkRel := filepath.Join("badges", "dark.svg")
	env.mustRunApp(repo, map[string]string{"NO_COLOR": "1"}, "stats", "--badge", darkRel, "--theme", "dark")
	darkSVG := checkStrictXML(filepath.Join(repo, darkRel))
	for _, want := range []string{`viewBox="0 0 840 `, "#0d1117", "#161b22", "HARNESSES", "pi"} {
		if !strings.Contains(darkSVG, want) {
			t.Fatalf("dark CLI SVG missing %q", want)
		}
	}
	for _, forbid := range []string{"@media", "prefers-color-scheme", "#ffffff", "textLength"} {
		if strings.Contains(darkSVG, forbid) {
			t.Fatalf("dark CLI SVG must not contain %q", forbid)
		}
	}

	// 2) --theme=light
	lightRel := filepath.Join("badges", "light.svg")
	env.mustRunApp(repo, map[string]string{"NO_COLOR": "1"}, "stats", "--badge", lightRel, "--theme=light")
	lightSVG := checkStrictXML(filepath.Join(repo, lightRel))
	for _, want := range []string{`viewBox="0 0 840 `, "#ffffff", "#f6f8fa", "#1f2328"} {
		if !strings.Contains(lightSVG, want) {
			t.Fatalf("light CLI SVG missing %q", want)
		}
	}
	for _, forbid := range []string{"@media", "prefers-color-scheme", "#0d1117", "textLength"} {
		if strings.Contains(lightSVG, forbid) {
			t.Fatalf("light CLI SVG must not contain %q", forbid)
		}
	}

	// 3) default auto theme
	autoRel := filepath.Join("badges", "auto.svg")
	env.mustRunApp(repo, map[string]string{"NO_COLOR": "1"}, "stats", "--badge", autoRel)
	autoSVG := checkStrictXML(filepath.Join(repo, autoRel))
	for _, want := range []string{`viewBox="0 0 840 `, "#0d1117", "#ffffff", "@media (prefers-color-scheme: light)", "HARNESSES", "pi"} {
		if !strings.Contains(autoSVG, want) {
			t.Fatalf("auto CLI SVG missing %q", want)
		}
	}
	if strings.Contains(autoSVG, "textLength") {
		t.Fatalf("auto CLI SVG must not contain textLength")
	}

	// 4) invalid and missing --theme values return exit code 1
	badRel := filepath.Join("badges", "bad.svg")
	if code, _, errOut := env.runApp(repo, nil, "stats", "--badge", badRel, "--theme", "neon"); code != 1 {
		t.Fatalf("expected exit 1 for --theme neon, got %d (stderr: %s)", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(repo, badRel)); !os.IsNotExist(err) {
		t.Fatalf("invalid --theme neon should not create badge file, err=%v", err)
	}
	if code, _, errOut := env.runApp(repo, nil, "stats", "--theme"); code != 1 {
		t.Fatalf("expected exit 1 for missing --theme value, got %d (stderr: %s)", code, errOut)
	}
	if code, _, errOut := env.runApp(repo, nil, "stats", "--theme="); code != 1 {
		t.Fatalf("expected exit 1 for empty --theme= value, got %d (stderr: %s)", code, errOut)
	}

	// 5) stats --help documents --theme
	helpOut := env.mustRunApp(repo, nil, "stats", "--help")
	for _, want := range []string{"--theme", "auto", "dark", "light"} {
		if !strings.Contains(helpOut, want) {
			t.Fatalf("stats --help missing %q:\n%s", want, helpOut)
		}
	}
}

func TestCommitAmendTrailerCleanupClearTrailersAndLookupEnv(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	// 1) Initial multi-role commit with Signed-off-by (-s)
	env.writeFile(repo, "amend.go", "package amend\n")
	env.mustGit(repo, nil, "add", "amend.go")
	env.mustRunApp(repo, nil,
		"commit",
		"--plan", "openai/o3",
		"--impl", "anthropic/claude-sonnet-4",
		"--rev", "google/gemini-2.5-pro",
		"--harness", "claude-code@1.0.0",
		"-s",
		"-m", "feat: initial multi-role commit",
	)

	// 2) Amend with only --impl openai/gpt-5: stale managed AI trailers stripped, Signed-off-by kept, Author updated cleanly
	env.mustRunApp(repo, nil,
		"commit",
		"--amend",
		"--no-edit",
		"--impl", "openai/gpt-5",
	)

	amendedAuthor := strings.TrimSpace(env.mustGit(repo, nil, "log", "-1", "--format=%an"))
	if amendedAuthor != "Alice Lovelace by gpt-5" {
		t.Fatalf("amended author = %q, want %q", amendedAuthor, "Alice Lovelace by gpt-5")
	}
	amendedBody := env.mustGit(repo, nil, "log", "-1", "--format=%B")
	for _, want := range []string{
		"Assisted-by: gpt-5",
		"X-Agent-Implementer: openai/gpt-5",
		"Signed-off-by: Alice Lovelace <alice@example.com>",
	} {
		if !strings.Contains(amendedBody, want) {
			t.Fatalf("amended commit body missing %q:\n%s", want, amendedBody)
		}
	}
	for _, stale := range []string{
		"X-Agent-Planner:",
		"X-Agent-Reviewer:",
		"X-Agent-Harness:",
		"claude-sonnet-4",
		"openai/o3",
		"gemini-2.5-pro",
		"claude-code@1.0.0",
	} {
		if strings.Contains(amendedBody, stale) {
			t.Fatalf("amended commit body still contains stale trailer/model %q:\n%s", stale, amendedBody)
		}
	}

	// 3) Amend with --clear-trailers: all 7 managed AI trailers removed, Signed-off-by preserved, pure human Author restored
	env.mustRunApp(repo, nil,
		"commit",
		"--amend",
		"--no-edit",
		"--clear-trailers",
	)

	clearedAuthor := strings.TrimSpace(env.mustGit(repo, nil, "log", "-1", "--format=%an"))
	if clearedAuthor != "Alice Lovelace" {
		t.Fatalf("cleared author = %q, want %q", clearedAuthor, "Alice Lovelace")
	}
	clearedBody := env.mustGit(repo, nil, "log", "-1", "--format=%B")
	if !strings.Contains(clearedBody, "Signed-off-by: Alice Lovelace <alice@example.com>") {
		t.Fatalf("cleared commit lost Signed-off-by:\n%s", clearedBody)
	}
	for _, managed := range []string{
		"Assisted-by:",
		"X-Agent-Orchestrator:",
		"X-Agent-Planner:",
		"X-Agent-Implementer:",
		"X-Agent-Reviewer:",
		"X-Agent-Committer:",
		"X-Agent-Harness:",
	} {
		if strings.Contains(clearedBody, managed) {
			t.Fatalf("cleared commit still contains managed trailer %q:\n%s", managed, clearedBody)
		}
	}

	// 4) --clear-trailers combined with provenance flags must fail with exit code 1, and help lists --clear-trailers
	if code, _, errOut := env.runApp(repo, nil, "commit", "--clear-trailers", "--impl", "openai/gpt-5", "-m", "should fail"); code != 1 {
		t.Fatalf("expected exit 1 combining --clear-trailers and --impl, got %d (stderr: %s)", code, errOut)
	}
	helpCommit := env.mustRunApp(repo, nil, "commit", "--help")
	if !strings.Contains(helpCommit, "--clear-trailers") {
		t.Fatalf("commit --help missing --clear-trailers:\n%s", helpCommit)
	}

	// 5) Unset repo user.name and inject GIT_AUTHOR_NAME via App.lookupEnv ONLY (not process os.Setenv)
	env.mustGit(repo, nil, "config", "--unset", "user.name")
	_ = env.applyProcessEnv(map[string]string{
		"NO_COLOR":            "1",
		"GIT_COMMITTER_NAME":  "Alice Lovelace",
		"GIT_COMMITTER_EMAIL": "alice@example.com",
	})

	runWithInjectedEnv := func(overrides map[string]string, args ...string) (int, string, string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		app := &App{
			stdin:  strings.NewReader(""),
			stdout: &stdout,
			stderr: &stderr,
			lookupEnv: func(key string) (string, bool) {
				if val, ok := overrides[key]; ok {
					return val, true
				}
				return os.LookupEnv(key)
			},
			workDir: repo,
		}
		code := app.Run(args)
		return code, stdout.String(), stderr.String()
	}

	statusCode, statusOut, statusErr := runWithInjectedEnv(map[string]string{
		"GIT_AUTHOR_NAME":    "Alice Lovelace by stale-model",
		"GIT_BY_IMPLEMENTER": "openai/gpt-5",
	}, "status")
	if statusCode != 0 {
		t.Fatalf("status with injected lookupEnv exited %d (stderr: %s)", statusCode, statusErr)
	}
	if !strings.Contains(statusOut, "Alice Lovelace by gpt-5 <alice@example.com>") {
		t.Fatalf("status did not deduplicate injected GIT_AUTHOR_NAME:\n%s", statusOut)
	}
	if strings.Contains(statusOut, "stale-model") {
		t.Fatalf("status leaked stale-model suffix:\n%s", statusOut)
	}

	env.writeFile(repo, "lookup.go", "package amend\n\nconst L = 1\n")
	env.mustGit(repo, nil, "add", "lookup.go")
	// Re-apply clean process env (without GIT_AUTHOR_NAME) after mustGit.
	_ = env.applyProcessEnv(map[string]string{
		"NO_COLOR":            "1",
		"GIT_COMMITTER_NAME":  "Alice Lovelace",
		"GIT_COMMITTER_EMAIL": "alice@example.com",
	})

	commitCode, commitOut, commitErr := runWithInjectedEnv(map[string]string{
		"GIT_AUTHOR_NAME": "Alice Lovelace by stale-model",
	}, "commit", "--impl", "openai/gpt-5", "-m", "feat: lookupEnv dedupe")
	if commitCode != 0 {
		t.Fatalf("commit with injected lookupEnv exited %d\nstdout:\n%s\nstderr:\n%s", commitCode, commitOut, commitErr)
	}
	lookupAuthor := strings.TrimSpace(env.mustGit(repo, nil, "log", "-1", "--format=%an"))
	if lookupAuthor != "Alice Lovelace by gpt-5" {
		t.Fatalf("lookupEnv commit author = %q, want %q", lookupAuthor, "Alice Lovelace by gpt-5")
	}
}
