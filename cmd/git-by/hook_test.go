package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/XYZ1024-alt/git-by/internal/probe"
	"github.com/XYZ1024-alt/git-by/internal/setup"
)

func slashPath(p string) string {
	return strings.ReplaceAll(filepath.ToSlash(p), `\`, "/")
}

func writeHookFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	clean := strings.ReplaceAll(content, "\r\n", "\n")
	if err := os.WriteFile(path, []byte(clean), 0o755); err != nil {
		t.Fatalf("write hook %s: %v", path, err)
	}
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatalf("chmod hook %s: %v", path, err)
	}
}

func TestHookCommitMsg_OmpSessionDirectAndFailOpen(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	// 1. Direct `git by hook commit-msg <file>` with PI_SESSION_FILE (Oh My Pi d.commit() simulation).
	sessPath := filepath.Join(env.homeDir, ".omp", "agent", "sessions", "proj-demo", "2026-12-03T10-00-00Z_omp-sess-1.jsonl")
	if err := os.MkdirAll(filepath.Dir(sessPath), 0o755); err != nil {
		t.Fatal(err)
	}
	sessLines := strings.Join([]string{
		`{"type":"session","id":"omp-sess-1"}`,
		`{"type":"model_change","model":"magpie/claude-opus-5-5:high","runtime":{"version":"19.4.1"}}`,
		`{"type":"model_change","model":"magpie/deepseek-v4-1-flash-1017","role":"commit","runtime":{"version":"19.4.1"}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(sessPath, []byte(sessLines), 0o600); err != nil {
		t.Fatal(err)
	}

	msgFile := filepath.Join(repo, ".git", "COMMIT_EDITMSG")
	if err := os.WriteFile(msgFile, []byte("feat(core): commit via omp gitoxide\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	code, _, errOut := env.runApp(repo, map[string]string{
		"PI_SESSION_FILE": sessPath,
		"PI_SESSION_ID":   "omp-sess-1",
	}, "hook", "commit-msg", msgFile)
	if code != 0 {
		t.Fatalf("hook commit-msg exited %d, stderr=%s", code, errOut)
	}
	gotMsgBytes, err := os.ReadFile(msgFile)
	if err != nil {
		t.Fatal(err)
	}
	gotMsg := string(gotMsgBytes)
	for _, want := range []string{
		"Assisted-by: omp:claude-opus-5-5",
		"X-Agent-Implementer: magpie/claude-opus-5-5",
		"X-Agent-Harness: omp@19.4.1",
	} {
		if !strings.Contains(gotMsg, want) {
			t.Fatalf("commit-msg missing %q:\n%s", want, gotMsg)
		}
	}

	// 2. GIT_BY_ACTIVE=1 and GIT_BY_DISABLE=1 skip AI injection completely.
	for _, flagKey := range []string{"GIT_BY_ACTIVE", "GIT_BY_DISABLE"} {
		cleanFile := filepath.Join(repo, ".git", "MSG_"+flagKey)
		if err := os.WriteFile(cleanFile, []byte("chore: untouched\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		code, _, errOut = env.runApp(repo, map[string]string{
			"PI_SESSION_FILE": sessPath,
			flagKey:           "1",
		}, "hook", "commit-msg", cleanFile)
		if code != 0 {
			t.Fatalf("hook commit-msg with %s=1 exited %d, stderr=%s", flagKey, code, errOut)
		}
		b, _ := os.ReadFile(cleanFile)
		if string(b) != "chore: untouched\n" {
			t.Fatalf("hook commit-msg with %s=1 modified message:\n%s", flagKey, string(b))
		}
	}

	// 3. MERGE_HEAD skips AI injection.
	mergeHead := filepath.Join(repo, ".git", "MERGE_HEAD")
	if err := os.WriteFile(mergeHead, []byte("0123456789abcdef0123456789abcdef01234567\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mergeMsg := filepath.Join(repo, ".git", "MERGE_MSG")
	if err := os.WriteFile(mergeMsg, []byte("Merge branch 'feature'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = env.runApp(repo, map[string]string{"PI_SESSION_FILE": sessPath}, "hook", "commit-msg", mergeMsg)
	_ = os.Remove(mergeHead)
	if code != 0 {
		t.Fatalf("hook commit-msg during merge exited %d, stderr=%s", code, errOut)
	}
	if b, _ := os.ReadFile(mergeMsg); strings.Contains(string(b), "Assisted-by:") {
		t.Fatalf("hook commit-msg injected trailers during MERGE_HEAD:\n%s", string(b))
	}

	// 4. Panic inside probe is strictly fail-open (exits 0 with warning).
	_ = env.applyProcessEnv(map[string]string{"PI_SESSION_FILE": sessPath})
	var stdout, stderr strings.Builder
	panicApp := &App{
		stdin:     strings.NewReader(""),
		stdout:    &stdout,
		stderr:    &stderr,
		lookupEnv: os.LookupEnv,
		environ:   os.Environ,
		workDir:   repo,
		probeFn: func(probe.Options) probe.Result {
			panic("boom in hook probe")
		},
	}
	panicMsg := filepath.Join(repo, ".git", "PANIC_MSG")
	if err := os.WriteFile(panicMsg, []byte("chore: survive hook panic\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if pCode := panicApp.Run([]string{"hook", "commit-msg", panicMsg}); pCode != 0 {
		t.Fatalf("expected fail-open exit 0 on hook panic, got %d (stderr=%s)", pCode, stderr.String())
	}
	if !strings.Contains(stderr.String(), "internal error in commit-msg hook") {
		t.Fatalf("expected panic warning on stderr, got %q", stderr.String())
	}
}

func TestGlobalHookBypassShimChainingAndShimCoordination(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	// Seed a pre-existing global core.hooksPath to verify preservation & restoration.
	prevGlobalHooks := filepath.Join(env.rootDir, "prev-global-hooks")
	prevTrace := filepath.Join(env.rootDir, "prev-hook.log")
	writeHookFile(t, filepath.Join(prevGlobalHooks, "pre-commit"),
		"#!/bin/sh\necho PREV_PRE >> '"+slashPath(prevTrace)+"'\n")
	env.mustGit(repo, nil, "config", "--global", "core.hooksPath", slashPath(prevGlobalHooks))

	// Run setup --no-path (installs shim + global hooks + saves by.previousHooksPath).
	env.mustRunApp(repo, nil, "setup", "--no-path", "--no-color")

	hooksDir := setup.HooksDir(env.homeDir, os.LookupEnv)
	gotHooksPath := strings.TrimSpace(env.mustGit(repo, nil, "config", "--global", "--get", "core.hooksPath"))
	if gotHooksPath != slashPath(hooksDir) {
		t.Fatalf("global core.hooksPath = %q, want %q", gotHooksPath, slashPath(hooksDir))
	}
	gotPrev := strings.TrimSpace(env.mustGit(repo, nil, "config", "--global", "--get", "by.previousHooksPath"))
	if gotPrev != slashPath(prevGlobalHooks) {
		t.Fatalf("global by.previousHooksPath = %q, want %q", gotPrev, slashPath(prevGlobalHooks))
	}

	// Prepare Oh My Pi session log.
	sessPath := filepath.Join(env.homeDir, ".omp", "agent", "sessions", "p1", "2026-12-03T11-00-00Z_sess-hook.jsonl")
	if err := os.MkdirAll(filepath.Dir(sessPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sessPath, []byte(
		`{"type":"model_change","model":"magpie/claude-opus-5-5:high","runtime":{"version":"19.4.1"}}`+"\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Real git commit BYPASSING $PATH shim triggers global hooks:
	//    runs pre-existing global pre-commit AND injects AI trailers via commit-msg!
	env.writeFile(repo, "omp_direct.txt", "hello\n")
	env.mustGit(repo, nil, "add", "omp_direct.txt")
	env.mustGit(repo, map[string]string{"PI_SESSION_FILE": sessPath}, "commit", "-m", "feat: bypass shim via global hook")

	body1 := env.mustGit(repo, nil, "log", "-1", "--format=%B")
	for _, want := range []string{
		"Assisted-by: omp:claude-opus-5-5",
		"X-Agent-Implementer: magpie/claude-opus-5-5",
		"X-Agent-Harness: omp@19.4.1",
	} {
		if !strings.Contains(body1, want) {
			t.Fatalf("real git bypass commit missing %q:\n%s", want, body1)
		}
	}
	prevLogBytes, err := os.ReadFile(prevTrace)
	if err != nil || strings.Count(string(prevLogBytes), "PREV_PRE") != 1 {
		t.Fatalf("expected previous global pre-commit to run exactly once, err=%v log=%q", err, string(prevLogBytes))
	}

	// 2. Uninstall restores previous core.hooksPath cleanly, then re-install without previousHooksPath
	//    to test repo-local .git/hooks chaining + dual-layer shim coordination.
	env.mustRunApp(repo, nil, "setup", "--uninstall", "--no-path", "--no-color")
	restored := strings.TrimSpace(env.mustGit(repo, nil, "config", "--global", "--get", "core.hooksPath"))
	if restored != slashPath(prevGlobalHooks) {
		t.Fatalf("after uninstall core.hooksPath = %q, want restored %q", restored, slashPath(prevGlobalHooks))
	}

	// Unset previous global hooksPath and re-install global hooks cleanly.
	env.mustGit(repo, nil, "config", "--global", "--unset", "core.hooksPath")
	env.mustRunApp(repo, nil, "setup", "--no-path", "--no-color")

	// Install repo-local .git/hooks/pre-commit (counter) and .git/hooks/commit-msg (marker + optional block).
	localPreTrace := filepath.Join(env.rootDir, "local-pre.log")
	localMsgTrace := filepath.Join(env.rootDir, "local-msg.log")
	blockFlag := filepath.Join(env.rootDir, "block-commit-msg")
	writeHookFile(t, filepath.Join(repo, ".git", "hooks", "pre-commit"),
		"#!/bin/sh\necho LOCAL_PRE >> '"+slashPath(localPreTrace)+"'\n")
	writeHookFile(t, filepath.Join(repo, ".git", "hooks", "commit-msg"),
		"#!/bin/sh\necho LOCAL_MSG >> '"+slashPath(localMsgTrace)+"'\nif [ -f '"+slashPath(blockFlag)+"' ]; then echo 'blocked by repo commit-msg' >&2; exit 42; fi\n")

	// 3. Bypass shim with repo-local hooks: both pre-commit and commit-msg forward; non-zero abort stops commit.
	if err := os.WriteFile(blockFlag, []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Direct `git by hook commit-msg` preserves the exact non-zero exit code (42) from user's hook.
	probeMsg := filepath.Join(repo, ".git", "BLOCK_TEST_MSG")
	if err := os.WriteFile(probeMsg, []byte("feat: blocked direct\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	directCode, _, directErr := env.runApp(repo, map[string]string{"PI_SESSION_FILE": sessPath}, "hook", "commit-msg", probeMsg)
	if directCode != 42 || !strings.Contains(directErr, "blocked by repo commit-msg") {
		t.Fatalf("direct hook commit-msg expected exact exit 42, got code=%d stderr=%q", directCode, directErr)
	}

	// Real `git commit` aborts non-zero (git normalizes hook failure to exit 1) with user's stderr preserved.
	env.writeFile(repo, "blocked.txt", "nope\n")
	env.mustGit(repo, nil, "add", "blocked.txt")
	blockCode, _, blockErr := env.gitCmd(repo, map[string]string{"PI_SESSION_FILE": sessPath}, "commit", "-m", "feat: should block")
	if blockCode == 0 || !strings.Contains(blockErr, "blocked by repo commit-msg") {
		t.Fatalf("expected repo commit-msg to abort git commit, got code=%d stderr=%q", blockCode, blockErr)
	}
	_ = os.Remove(blockFlag)

	// Allow commit-msg to succeed now (bypassing shim).
	_ = os.Remove(localPreTrace)
	_ = os.Remove(localMsgTrace)
	env.mustGit(repo, map[string]string{"PI_SESSION_FILE": sessPath}, "commit", "-m", "feat: repo hooks pass")
	if b, _ := os.ReadFile(localPreTrace); strings.Count(string(b), "LOCAL_PRE") != 1 {
		t.Fatalf("expected local pre-commit to run once, got %q", string(b))
	}
	if b, _ := os.ReadFile(localMsgTrace); strings.Count(string(b), "LOCAL_MSG") != 1 {
		t.Fatalf("expected local commit-msg to run once, got %q", string(b))
	}
	bodyLocal := env.mustGit(repo, nil, "log", "-1", "--format=%B")
	if !strings.Contains(bodyLocal, "X-Agent-Harness: omp@19.4.1") {
		t.Fatalf("expected AI trailer after repo commit-msg passed:\n%s", bodyLocal)
	}

	// 4. Dual-layer active ($PATH shim + global hooks): no duplicate hook execution,
	//    and --no-by suppresses BOTH layers while still running repo hooks!
	_ = os.Remove(localPreTrace)
	_ = os.Remove(localMsgTrace)
	env.writeFile(repo, "dual1.txt", "1\n")
	env.mustGit(repo, nil, "add", "dual1.txt")
	code, _, errOut := env.runShim(repo, map[string]string{"PI_SESSION_FILE": sessPath}, nil, nil, "commit", "-m", "feat: dual layer shim")
	if code != 0 {
		t.Fatalf("dual-layer shim commit failed: code=%d err=%s", code, errOut)
	}
	if b, _ := os.ReadFile(localPreTrace); strings.Count(string(b), "LOCAL_PRE") != 1 {
		t.Fatalf("dual-layer shim ran local pre-commit %d times, want 1", strings.Count(string(b), "LOCAL_PRE"))
	}
	if b, _ := os.ReadFile(localMsgTrace); strings.Count(string(b), "LOCAL_MSG") != 1 {
		t.Fatalf("dual-layer shim ran local commit-msg %d times, want 1", strings.Count(string(b), "LOCAL_MSG"))
	}
	dualAuthor := strings.TrimSpace(env.mustGit(repo, nil, "log", "-1", "--format=%an"))
	if dualAuthor != "Alice Lovelace by claude-opus-5-5" {
		t.Fatalf("dual-layer author = %q, want %q", dualAuthor, "Alice Lovelace by claude-opus-5-5")
	}

	// --no-by suppresses BOTH shim and global hook (while repo hooks still execute once).
	_ = os.Remove(localPreTrace)
	_ = os.Remove(localMsgTrace)
	env.writeFile(repo, "noby.txt", "2\n")
	env.mustGit(repo, nil, "add", "noby.txt")
	code, _, errOut = env.runShim(repo, map[string]string{"PI_SESSION_FILE": sessPath}, nil, nil, "commit", "--no-by", "-m", "chore: no-by dual suppress")
	if code != 0 {
		t.Fatalf("dual-layer --no-by failed: code=%d err=%s", code, errOut)
	}
	if b, _ := os.ReadFile(localPreTrace); strings.Count(string(b), "LOCAL_PRE") != 1 {
		t.Fatalf("--no-by ran local pre-commit %d times, want 1", strings.Count(string(b), "LOCAL_PRE"))
	}
	if b, _ := os.ReadFile(localMsgTrace); strings.Count(string(b), "LOCAL_MSG") != 1 {
		t.Fatalf("--no-by ran local commit-msg %d times, want 1", strings.Count(string(b), "LOCAL_MSG"))
	}
	noByAuthor := strings.TrimSpace(env.mustGit(repo, nil, "log", "-1", "--format=%an"))
	noByBody := env.mustGit(repo, nil, "log", "-1", "--format=%B")
	if noByAuthor != "Alice Lovelace" || strings.Contains(noByBody, "Assisted-by:") || strings.Contains(noByBody, "X-Agent-") {
		t.Fatalf("--no-by leaked attribution despite dual suppression: author=%q body=\n%s", noByAuthor, noByBody)
	}

	// Doctor checks with global hooks active vs --no-hooks.
	shimDir := setup.ShimDir(env.homeDir, os.LookupEnv)
	shimFirstPath := shimDir + string(os.PathListSeparator) + env.binDir + string(os.PathListSeparator) + stripHostShimDirFromPath(os.Getenv("PATH"))
	docOK := env.mustRunApp(repo, map[string]string{"PATH": shimFirstPath}, "doctor", "--strict", "--no-color")
	if !strings.Contains(docOK, "[OK] Global hooks:") || !strings.Contains(docOK, "All health checks passed.") {
		t.Fatalf("expected healthy global hooks in doctor output:\n%s", docOK)
	}

	// Remove commit-msg -> doctor --strict fails.
	if err := os.Remove(filepath.Join(hooksDir, "commit-msg")); err != nil {
		t.Fatal(err)
	}
	docBrokenCode, docBrokenOut, _ := env.runApp(repo, map[string]string{"PATH": shimFirstPath}, "doctor", "--strict", "--no-color")
	if docBrokenCode != 1 || !strings.Contains(docBrokenOut, "commit-msg missing") {
		t.Fatalf("expected doctor --strict failure on missing commit-msg, got code=%d\n%s", docBrokenCode, docBrokenOut)
	}

	// Clean uninstall + reinstall with --no-hooks -> doctor --strict stays healthy with [INFO].
	env.mustRunApp(repo, nil, "setup", "--uninstall", "--no-path", "--no-color")
	env.mustRunApp(repo, nil, "setup", "--no-path", "--no-hooks", "--no-color")
	docNoHooks := env.mustRunApp(repo, map[string]string{"PATH": shimFirstPath}, "doctor", "--strict", "--no-color")
	if !strings.Contains(docNoHooks, "[INFO] Global hooks: not configured") || !strings.Contains(docNoHooks, "All health checks passed.") {
		t.Fatalf("expected healthy [INFO] doctor output with --no-hooks:\n%s", docNoHooks)
	}
	_ = runtime.GOOS
}
