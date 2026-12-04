package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/XYZ1024-alt/git-by/internal/probe"
	"github.com/XYZ1024-alt/git-by/internal/provenance"
	"github.com/XYZ1024-alt/git-by/internal/session"
)

func (e *testEnv) runShim(workDir string, extraEnv map[string]string, probeFn func(probe.Options) probe.Result, nowFn func() time.Time, args ...string) (int, string, string) {
	e.t.Helper()
	lookup := e.applyProcessEnv(extraEnv)
	origWd, err := os.Getwd()
	if err != nil {
		e.t.Fatalf("getwd: %v", err)
	}
	if err := os.Chdir(workDir); err != nil {
		e.t.Fatalf("chdir %s: %v", workDir, err)
	}
	defer func() {
		if chErr := os.Chdir(origWd); chErr != nil {
			e.t.Fatalf("restore cwd %s: %v", origWd, chErr)
		}
	}()
	var stdout, stderr bytes.Buffer
	app := &App{
		stdin:     strings.NewReader(""),
		stdout:    &stdout,
		stderr:    &stderr,
		lookupEnv: lookup,
		environ:   os.Environ,
		workDir:   workDir,
		exePath:   ensureTestBinary(e.t),
		now:       nowFn,
		probeFn:   probeFn,
	}
	code := app.RunAsGit(args, app.exePath, false)
	return code, stdout.String(), stderr.String()
}

func TestSplitGitAliasWords(t *testing.T) {
	cases := []struct {
		in   string
		want []string
		ok   bool
	}{
		{in: "commit", want: []string{"commit"}, ok: true},
		{in: `commit -s -m "hello world"`, want: []string{"commit", "-s", "-m", "hello world"}, ok: true},
		{in: `commit -m 'a "quoted" b'`, want: []string{"commit", "-m", `a "quoted" b`}, ok: true},
		{in: `commit -m "unterminated`, want: nil, ok: false},
		{in: `commit -m 'unterminated`, want: nil, ok: false},
	}
	for _, tc := range cases {
		got, ok := splitGitAliasWords(tc.in)
		if ok != tc.ok {
			t.Fatalf("splitGitAliasWords(%q) ok=%v, want %v (got=%q)", tc.in, ok, tc.ok, got)
		}
		if !ok {
			continue
		}
		if len(got) != len(tc.want) {
			t.Fatalf("splitGitAliasWords(%q) = %q, want %q", tc.in, got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("splitGitAliasWords(%q)[%d] = %q, want %q", tc.in, i, got[i], tc.want[i])
			}
		}
	}
}

func TestShimModeFailOpenPanicAndCorruptSession(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	// 1. Panic inside probe must recover cleanly and still complete plain git commit.
	env.writeFile(repo, "panic.txt", "1\n")
	env.mustGit(repo, nil, "add", "panic.txt")
	code, _, errOut := env.runShim(repo, nil, func(probe.Options) probe.Result {
		panic("simulated probe crash")
	}, nil, "commit", "-m", "chore: survive panic")
	if code != 0 {
		t.Fatalf("expected fail-open exit 0 on probe panic, got %d (stderr: %s)", code, errOut)
	}
	if !strings.Contains(errOut, "falling back to real git") {
		t.Fatalf("expected single-line fallback warning on stderr, got %q", errOut)
	}
	if subj := strings.TrimSpace(env.mustGit(repo, nil, "log", "-1", "--format=%s")); subj != "chore: survive panic" {
		t.Fatalf("expected commit to succeed on panic fallback, got subject %q", subj)
	}

	// 2. Corrupt by-session.json must fail-open to plain git commit without breaking git.
	sessPath := filepath.Join(repo, ".git", "by-session.json")
	if err := os.WriteFile(sessPath, []byte("{not-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	env.writeFile(repo, "corrupt.txt", "2\n")
	env.mustGit(repo, nil, "add", "corrupt.txt")
	code, _, errOut = env.runShim(repo, map[string]string{"ANTIGRAVITY_AGENT": "1"}, nil, nil, "commit", "-m", "chore: survive corrupt session")
	if code != 0 {
		t.Fatalf("expected fail-open exit 0 on corrupt session, got %d (stderr: %s)", code, errOut)
	}
	if !strings.Contains(errOut, "unreadable session file") {
		t.Fatalf("expected unreadable session warning, got %q", errOut)
	}
	if subj := strings.TrimSpace(env.mustGit(repo, nil, "log", "-1", "--format=%s")); subj != "chore: survive corrupt session" {
		t.Fatalf("expected commit to succeed on corrupt session fallback, got %q", subj)
	}
}

func TestShimModeShortCircuitFastPathAndGitByRouting(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	probeCalls := 0
	countingProbe := func(probe.Options) probe.Result {
		probeCalls++
		return probe.Result{Detected: true, Harness: "cursor", HarnessSource: "env:CURSOR_AGENT"}
	}

	// 1. Non-commit fast-path never invokes probe.
	code, out, errOut := env.runShim(repo, nil, countingProbe, nil, "status")
	if code != 0 {
		t.Fatalf("shim git status failed: code=%d stderr=%s", code, errOut)
	}
	if probeCalls != 0 {
		t.Fatalf("expected zero probe calls on git status, got %d", probeCalls)
	}

	// 2. `git by version` routes directly in-process without spawning real git or probe.
	code, out, errOut = env.runShim(repo, nil, countingProbe, nil, "by", "version")
	if code != 0 || !strings.Contains(out, "git-by version ") {
		t.Fatalf("shim git by version failed: code=%d out=%q err=%q", code, out, errOut)
	}
	if probeCalls != 0 {
		t.Fatalf("expected zero probe calls on git by version, got %d", probeCalls)
	}

	// 3. GIT_BY_DISABLE=1 short-circuits commit before probe.
	env.writeFile(repo, "disabled.txt", "1\n")
	env.mustGit(repo, nil, "add", "disabled.txt")
	code, _, errOut = env.runShim(repo, map[string]string{"GIT_BY_DISABLE": "1"}, countingProbe, nil, "commit", "-m", "chore: disabled")
	if code != 0 {
		t.Fatalf("shim commit with GIT_BY_DISABLE=1 failed: code=%d err=%s", code, errOut)
	}
	if probeCalls != 0 {
		t.Fatalf("expected zero probe calls when GIT_BY_DISABLE=1, got %d", probeCalls)
	}
	if an := strings.TrimSpace(env.mustGit(repo, nil, "log", "-1", "--format=%an")); an != "Alice Lovelace" {
		t.Fatalf("expected unmodified human author when GIT_BY_DISABLE=1, got %q", an)
	}
}

func TestShimModeAmendForeignAuthorAndAntiDowngrade(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	// 1. Foreign author commit (Bob) amended by Alice inside passive Cursor environment.
	env.writeFile(repo, "bob.txt", "v1\n")
	env.mustGit(repo, nil, "add", "bob.txt")
	env.mustGit(repo, map[string]string{
		"GIT_AUTHOR_NAME":  "Bob Builder",
		"GIT_AUTHOR_EMAIL": "bob@example.com",
	}, "commit", "-m", "feat: bob commit")

	env.writeFile(repo, "bob.txt", "v2\n")
	env.mustGit(repo, nil, "add", "bob.txt")
	cursorProbe := func(probe.Options) probe.Result {
		return probe.Result{Detected: true, Harness: "cursor", HarnessSource: "env:CURSOR_AGENT"}
	}
	code, _, errOut := env.runShim(repo, nil, cursorProbe, nil, "commit", "--amend", "--no-edit")
	if code != 0 {
		t.Fatalf("foreign amend failed: code=%d err=%s", code, errOut)
	}
	identLine := strings.TrimSpace(env.mustGit(repo, nil, "log", "-1", "--format=%an|%ae"))
	if identLine != "Bob Builder|bob@example.com" {
		t.Fatalf("foreign author was altered on amend: got %q, want %q", identLine, "Bob Builder|bob@example.com")
	}

	// 2. Same-author commit with concrete model amended inside passive harness-only Cursor env
	// must NOT downgrade `by claude-sonnet-5.5` to `by cursor`.
	env.writeFile(repo, "alice.txt", "v1\n")
	env.mustGit(repo, nil, "add", "alice.txt")
	env.mustRunApp(repo, nil, "commit", "--impl", "anthropic/claude-sonnet-5.5", "-m", "feat: alice ai commit")

	env.writeFile(repo, "alice.txt", "v2\n")
	env.mustGit(repo, nil, "add", "alice.txt")
	code, _, errOut = env.runShim(repo, nil, cursorProbe, nil, "commit", "--amend", "--no-edit")
	if code != 0 {
		t.Fatalf("same-author amend failed: code=%d err=%s", code, errOut)
	}
	an := strings.TrimSpace(env.mustGit(repo, nil, "log", "-1", "--format=%an"))
	if an != "Alice Lovelace by claude-sonnet-5.5" {
		t.Fatalf("same-author amend downgraded model attribution: got %q", an)
	}
	body := env.mustGit(repo, nil, "log", "-1", "--format=%B")
	if !strings.Contains(body, "X-Agent-Implementer: anthropic/claude-sonnet-5.5") || !strings.Contains(body, "X-Agent-Harness: cursor") {
		t.Fatalf("expected preserved model + filled harness on amend:\n%s", body)
	}
}

func TestShimModeSessionTTLExpirationAndDryRunPreservation(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	env.mustRunApp(repo, nil, "set", "impl", "openai/gpt-6-astra", "--harness", "codex@1.0.0")
	sessPath := filepath.Join(repo, ".git", "by-session.json")

	// 1. `git by commit --dry-run` must preserve by-session.json!
	env.writeFile(repo, "dry.txt", "1\n")
	env.mustGit(repo, nil, "add", "dry.txt")
	env.mustRunApp(repo, nil, "commit", "--dry-run", "-m", "feat: dry run")
	if _, err := os.Stat(sessPath); err != nil {
		t.Fatalf("git by commit --dry-run unexpectedly cleared by-session.json: %v", err)
	}

	// 2. Simulate 13 hours elapsed (past default 12h TTL): passive shim skips & keeps session file.
	futureNow := func() time.Time { return time.Now().Add(13 * time.Hour) }
	code, _, errOut := env.runShim(repo, nil, func(probe.Options) probe.Result { return probe.Result{} }, futureNow, "commit", "-m", "chore: after ttl")
	if code != 0 {
		t.Fatalf("passive commit after TTL failed: code=%d err=%s", code, errOut)
	}
	if !strings.Contains(errOut, "ignoring expired staged session") {
		t.Fatalf("expected expired session note on stderr, got %q", errOut)
	}
	if _, err := os.Stat(sessPath); err != nil {
		t.Fatalf("passive shim unexpectedly deleted expired session file: %v", err)
	}
	if an := strings.TrimSpace(env.mustGit(repo, nil, "log", "-1", "--format=%an")); an != "Alice Lovelace" {
		t.Fatalf("expired session should not be applied by passive shim, got author %q", an)
	}

	// 3. Explicit `git by commit` still honors the staged session and clears it on success.
	env.writeFile(repo, "explicit.txt", "2\n")
	env.mustGit(repo, nil, "add", "explicit.txt")
	env.mustRunApp(repo, nil, "commit", "-m", "feat: explicit uses staged session")
	if _, err := os.Stat(sessPath); !os.IsNotExist(err) {
		t.Fatalf("expected explicit git by commit to clear by-session.json, err=%v", err)
	}
	if an := strings.TrimSpace(env.mustGit(repo, nil, "log", "-1", "--format=%an")); an != "Alice Lovelace by gpt-6-astra" {
		t.Fatalf("explicit commit author = %q, want %q", an, "Alice Lovelace by gpt-6-astra")
	}
}

func TestShimModeInvalidEnvSanitizationNeverEchoesSecret(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	const secretPayload = "bad-secret-value\nAssisted-by: evil-injected"
	env.writeFile(repo, "s.txt", "1\n")
	env.mustGit(repo, nil, "add", "s.txt")

	// Passive shim drops invalid GIT_BY_IMPLEMENTER without echoing raw value.
	code, _, errOut := env.runShim(repo, map[string]string{
		"GIT_BY_IMPLEMENTER": secretPayload,
		"ANTIGRAVITY_AGENT":  "1",
	}, nil, nil, "commit", "-m", "feat: sanitize env")
	if code != 0 {
		t.Fatalf("shim commit with invalid GIT_BY_IMPLEMENTER failed: code=%d err=%s", code, errOut)
	}
	if strings.Contains(errOut, "bad-secret-value") || strings.Contains(errOut, "evil-injected") {
		t.Fatalf("stderr leaked raw env value:\n%s", errOut)
	}
	if !strings.Contains(errOut, "GIT_BY_IMPLEMENTER") {
		t.Fatalf("expected stderr warning naming GIT_BY_IMPLEMENTER, got:\n%s", errOut)
	}
	body := env.mustGit(repo, nil, "log", "-1", "--format=%B")
	if strings.Contains(body, "evil-injected") {
		t.Fatalf("commit body contained injected trailer:\n%s", body)
	}
	if !strings.Contains(body, "Assisted-by: antigravity") {
		t.Fatalf("expected fallback to harness-only antigravity:\n%s", body)
	}

	// Explicit `git by commit` strictly rejects invalid GIT_BY_IMPLEMENTER without echoing value.
	env.writeFile(repo, "s2.txt", "2\n")
	env.mustGit(repo, nil, "add", "s2.txt")
	code, _, errOut = env.runApp(repo, map[string]string{
		"GIT_BY_IMPLEMENTER": secretPayload,
	}, "commit", "-m", "feat: strict reject")
	if code == 0 {
		t.Fatalf("expected explicit git by commit to reject invalid GIT_BY_IMPLEMENTER")
	}
	if strings.Contains(errOut, "bad-secret-value") || strings.Contains(errOut, "evil-injected") {
		t.Fatalf("explicit commit stderr leaked raw env value:\n%s", errOut)
	}
	if !strings.Contains(errOut, "GIT_BY_IMPLEMENTER") {
		t.Fatalf("expected error naming GIT_BY_IMPLEMENTER, got %q", errOut)
	}

	// Unused imports check sanity: ensure session.Save works with provenance.Metadata.
	_ = session.Save
	_ = provenance.Metadata{}
}

func TestShimModePrefixUserIdentityOverrides(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	// 1. Prefix `-c user.name=... -c user.email=...` applies to Author & Committer
	// when GIT_AUTHOR_* env vars are unset (and strips any stale "by <model>" suffix).
	env.writeFile(repo, "rel1.txt", "1\n")
	env.mustGit(repo, nil, "add", "rel1.txt")
	code, _, errOut := env.runShim(repo, map[string]string{
		"ANTIGRAVITY_AGENT": "1",
	}, nil, nil, "-c", "user.name=Release Bot by stale-model", "-c", "user.email=release@example.com", "commit", "-m", "feat: release bot")
	if code != 0 {
		t.Fatalf("shim -c user.* commit failed: code=%d err=%s", code, errOut)
	}
	ident1 := strings.TrimSpace(env.mustGit(repo, nil, "log", "-1", "--format=%an|%ae|%cn|%ce"))
	want1 := "Release Bot by antigravity|release@example.com|Release Bot by stale-model|release@example.com"
	if ident1 != want1 {
		t.Fatalf("ident with -c user.* = %q, want %q", ident1, want1)
	}

	// 2. Clean `-c user.name="Release Bot" -c user.email="release@example.com"` matches both Author and Committer.
	env.writeFile(repo, "rel2.txt", "2\n")
	env.mustGit(repo, nil, "add", "rel2.txt")
	code, _, errOut = env.runShim(repo, map[string]string{
		"ANTIGRAVITY_AGENT": "1",
	}, nil, nil, "-c", "user.name=Release Bot", "-c", "user.email=release@example.com", "commit", "-m", "feat: clean release bot")
	if code != 0 {
		t.Fatalf("shim clean -c user.* commit failed: code=%d err=%s", code, errOut)
	}
	ident2 := strings.TrimSpace(env.mustGit(repo, nil, "log", "-1", "--format=%an|%ae|%cn|%ce"))
	want2 := "Release Bot by antigravity|release@example.com|Release Bot|release@example.com"
	if ident2 != want2 {
		t.Fatalf("clean -c user.* ident = %q, want %q", ident2, want2)
	}

	// 3. GIT_AUTHOR_NAME / GIT_AUTHOR_EMAIL still take precedence over `-c user.*`.
	env.writeFile(repo, "rel3.txt", "3\n")
	env.mustGit(repo, nil, "add", "rel3.txt")
	code, _, errOut = env.runShim(repo, map[string]string{
		"ANTIGRAVITY_AGENT": "1",
		"GIT_AUTHOR_NAME":   "Env Author",
		"GIT_AUTHOR_EMAIL":  "env@example.com",
	}, nil, nil, "-c", "user.name=Release Bot", "-c", "user.email=release@example.com", "commit", "-m", "feat: env wins")
	if code != 0 {
		t.Fatalf("shim env + -c user.* commit failed: code=%d err=%s", code, errOut)
	}
	ident3 := strings.TrimSpace(env.mustGit(repo, nil, "log", "-1", "--format=%an|%ae|%cn|%ce"))
	want3 := "Env Author by antigravity|env@example.com|Release Bot|release@example.com"
	if ident3 != want3 {
		t.Fatalf("env + -c user.* ident = %q, want %q", ident3, want3)
	}

	// 4. Foreign-author amend protection uses the effective `-c user.email` identity:
	// amending Alice's commit as `-c user.email=release@example.com` must NOT append `by antigravity` to Alice.
	env.writeFile(repo, "alice_orig.txt", "a1\n")
	env.mustGit(repo, nil, "add", "alice_orig.txt")
	env.mustGit(repo, nil, "commit", "-m", "feat: alice original")

	env.writeFile(repo, "alice_orig.txt", "a2\n")
	env.mustGit(repo, nil, "add", "alice_orig.txt")
	code, _, errOut = env.runShim(repo, map[string]string{
		"ANTIGRAVITY_AGENT": "1",
	}, nil, nil, "-c", "user.name=Release Bot", "-c", "user.email=release@example.com", "commit", "--amend", "--no-edit")
	if code != 0 {
		t.Fatalf("foreign amend via -c user.* failed: code=%d err=%s", code, errOut)
	}
	ident4 := strings.TrimSpace(env.mustGit(repo, nil, "log", "-1", "--format=%an|%ae|%cn|%ce"))
	want4 := "Alice Lovelace|alice@example.com|Release Bot|release@example.com"
	if ident4 != want4 {
		t.Fatalf("foreign amend via -c user.* altered Alice's author: got %q, want %q", ident4, want4)
	}
}

func TestShimModeAgyAndAntigravityTranscriptProvenance(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	// 1. agy CLI commit resolves model from exact transcript.jsonl and emits agy:<short-model>.
	agyConvID := "12345678-1234-4321-abcd-1234567890ab"
	agyAppDir := filepath.Join(env.homeDir, ".gemini", "antigravity-cli")
	env.writeFile(agyAppDir, filepath.Join("brain", agyConvID, ".system_generated", "logs", "transcript.jsonl"),
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","model":"gemini-4-carbon-high"}`+"\n")

	env.writeFile(repo, "agy.txt", "agy\n")
	env.mustGit(repo, nil, "add", "agy.txt")
	code, _, errOut := env.runShim(repo, map[string]string{
		"ANTIGRAVITY_AGENT":           "1",
		"ANTIGRAVITY_APP_DATA_DIR":    agyAppDir,
		"ANTIGRAVITY_CONVERSATION_ID": agyConvID,
	}, nil, nil, "commit", "-m", "feat: commit from agy cli")
	if code != 0 {
		t.Fatalf("agy shim commit failed: code=%d err=%s", code, errOut)
	}
	agyShow := env.mustGit(repo, nil, "log", "-1", "--format=%an%n%B")
	for _, want := range []string{
		"Alice Lovelace by gemini-4-carbon-high",
		"Assisted-by: agy:gemini-4-carbon-high",
		"X-Agent-Implementer: google/gemini-4-carbon-high",
		"X-Agent-Harness: agy",
	} {
		if !strings.Contains(agyShow, want) {
			t.Fatalf("agy commit missing %q in:\n%s", want, agyShow)
		}
	}

	// 2. Antigravity desktop/IDE commit resolves model separately under antigravity:<short-model>.
	ideConvID := "87654321-4321-1234-dcba-ba0987654321"
	ideAppDir := filepath.Join(env.homeDir, ".gemini", "antigravity")
	env.writeFile(ideAppDir, filepath.Join("brain", ideConvID, ".system_generated", "logs", "transcript.jsonl"),
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","model":"claude-opus-5-5-high"}`+"\n")

	env.writeFile(repo, "ide.txt", "ide\n")
	env.mustGit(repo, nil, "add", "ide.txt")
	code, _, errOut = env.runShim(repo, map[string]string{
		"ANTIGRAVITY_AGENT":           "1",
		"ANTIGRAVITY_APP_DATA_DIR":    ideAppDir,
		"ANTIGRAVITY_CONVERSATION_ID": ideConvID,
	}, nil, nil, "commit", "-m", "feat: commit from antigravity app")
	if code != 0 {
		t.Fatalf("antigravity shim commit failed: code=%d err=%s", code, errOut)
	}
	ideShow := env.mustGit(repo, nil, "log", "-1", "--format=%an%n%B")
	for _, want := range []string{
		"Alice Lovelace by claude-opus-5-5-high",
		"Assisted-by: antigravity:claude-opus-5-5-high",
		"X-Agent-Implementer: anthropic/claude-opus-5-5-high",
		"X-Agent-Harness: antigravity",
	} {
		if !strings.Contains(ideShow, want) {
			t.Fatalf("antigravity commit missing %q in:\n%s", want, ideShow)
		}
	}
}
