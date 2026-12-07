package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/XYZ1024-alt/git-by/internal/setup"
)

func TestBlameCommandOwnershipAndFlags(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	// Commit 1: human lines
	env.writeFile(repo, "app.go", "package app\n\nfunc humanOne() int { return 1 }\n")
	env.mustGit(repo, nil, "add", "app.go")
	env.mustGit(repo, nil, "commit", "-m", "chore: initial human commit")

	// Commit 2: AI implementer + tool
	env.writeFile(repo, "app.go", "package app\n\nfunc humanOne() int { return 1 }\nfunc aiImpl() int { return 2 }\n")
	env.mustGit(repo, nil, "add", "app.go")
	env.mustRunApp(repo, nil, "commit", "--impl", "anthropic/claude-sonnet-4", "--harness", "pi@1.0.0", "--tool", "go-test", "-m", "feat: ai impl")

	// Commit 3: AI reviewer-only commit (tests Reviewer fallback when PrimaryModel is empty)
	env.writeFile(repo, "app.go", "package app\n\nfunc humanOne() int { return 1 }\nfunc aiImpl() int { return 2 }\nfunc aiRev() int { return 3 }\n")
	env.mustGit(repo, nil, "add", "app.go")
	env.mustRunApp(repo, nil, "commit", "--rev", "google/gemini-4-carbon", "-m", "refactor: reviewed by gemini")

	// Uncommitted dirty line
	env.writeFile(repo, "app.go", "package app\n\nfunc humanOne() int { return 1 }\nfunc aiImpl() int { return 2 }\nfunc aiRev() int { return 3 }\nfunc dirty() int { return 4 }\n")

	// Colored vs --no-color vs NO_COLOR vs TERM=dumb
	colored := env.mustRunApp(repo, map[string]string{"TERM": "xterm-256color"}, "blame", "app.go")
	if !strings.Contains(colored, "\x1b[") {
		t.Fatalf("expected ANSI escape codes in colored blame output:\n%s", colored)
	}
	plain := env.mustRunApp(repo, nil, "blame", "--no-color", "app.go")
	if strings.Contains(plain, "\x1b[") {
		t.Fatalf("expected no ANSI codes with --no-color:\n%s", plain)
	}
	plainNoColorEnv := env.mustRunApp(repo, map[string]string{"NO_COLOR": "1"}, "blame", "app.go")
	if strings.Contains(plainNoColorEnv, "\x1b[") {
		t.Fatalf("expected no ANSI codes with NO_COLOR=1:\n%s", plainNoColorEnv)
	}
	plainDumb := env.mustRunApp(repo, map[string]string{"TERM": "dumb"}, "blame", "app.go")
	if strings.Contains(plainDumb, "\x1b[") {
		t.Fatalf("expected no ANSI codes with TERM=dumb:\n%s", plainDumb)
	}

	for _, want := range []string{
		"[human]",
		"anthropic/claude-sonnet-4",
		"google/gemini-4-carbon",
		"[uncommitted]",
		"func humanOne()",
		"func aiImpl()",
		"func aiRev()",
		"func dirty()",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("blame output missing %q:\n%s", want, plain)
		}
	}

	// -L range + -- separator
	ranged := env.mustRunApp(repo, nil, "blame", "--no-color", "-L", "4,5", "--", "app.go")
	if !strings.Contains(ranged, "func aiImpl()") || !strings.Contains(ranged, "func aiRev()") {
		t.Fatalf("ranged blame missing lines 4..5:\n%s", ranged)
	}
	if strings.Contains(ranged, "func humanOne()") || strings.Contains(ranged, "func dirty()") {
		t.Fatalf("ranged blame included lines outside 4..5:\n%s", ranged)
	}

	// <rev> <file> at HEAD~1 excludes reviewer line & dirty line
	atPrev := env.mustRunApp(repo, nil, "blame", "--no-color", "HEAD~1", "app.go")
	if strings.Contains(atPrev, "func aiRev()") || strings.Contains(atPrev, "func dirty()") {
		t.Fatalf("blame at HEAD~1 should not show later lines:\n%s", atPrev)
	}

	// --json output
	jsonRaw := env.mustRunApp(repo, nil, "blame", "--json", "app.go")
	var parsed blameJSONReport
	if err := json.Unmarshal([]byte(jsonRaw), &parsed); err != nil {
		t.Fatalf("failed to decode blame JSON: %v\n%s", err, jsonRaw)
	}
	if len(parsed.Lines) != 6 {
		t.Fatalf("expected 6 blamed lines, got %d", len(parsed.Lines))
	}
	if parsed.Lines[2].IsAI || parsed.Lines[2].Owner != "[human]" {
		t.Fatalf("line 3 expected human, got %+v", parsed.Lines[2])
	}
	if !parsed.Lines[3].IsAI || parsed.Lines[3].PrimaryModel != "anthropic/claude-sonnet-4" {
		t.Fatalf("line 4 expected claude-sonnet-4, got %+v", parsed.Lines[3])
	}
	if !parsed.Lines[4].IsAI || parsed.Lines[4].PrimaryModel != "google/gemini-4-carbon" || parsed.Lines[4].Reviewer != "google/gemini-4-carbon" {
		t.Fatalf("line 5 expected reviewer gemini-4-carbon, got %+v", parsed.Lines[4])
	}
	if !parsed.Lines[5].Uncommitted || parsed.Lines[5].IsAI {
		t.Fatalf("line 6 expected uncommitted non-AI, got %+v", parsed.Lines[5])
	}

	// Error cases
	for _, bad := range [][]string{
		{},
		{"missing.go"},
		{"--unknown", "app.go"},
		{"-L"},
		{"HEAD", "app.go", "extra"},
	} {
		code, _, errOut := env.runApp(repo, nil, append([]string{"blame"}, bad...)...)
		if code == 0 || strings.TrimSpace(errOut) == "" {
			t.Fatalf("blame %v expected failure with stderr, got code=%d stderr=%q", bad, code, errOut)
		}
	}
	nonGit := t.TempDir()
	if code, _, errOut := env.runApp(nonGit, nil, "blame", "app.go"); code == 0 || errOut == "" {
		t.Fatalf("blame outside repo expected failure, got code=%d stderr=%q", code, errOut)
	}
}

func TestLogCommandFiltersAndPassthrough(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	// Unborn repo returns exit 0 cleanly.
	code, out, errOut := env.runApp(repo, nil, "log", "--ai")
	if code != 0 || errOut != "" {
		t.Fatalf("unborn log failed: code=%d out=%q err=%q", code, out, errOut)
	}

	// C1: human commit with fake Assisted-by in prose (must be treated as human)
	env.writeFile(repo, "a.txt", "1\n")
	env.mustGit(repo, nil, "add", "a.txt")
	env.mustGit(repo, nil, "commit", "-m", "chore: human baseline", "-m", "Note: Assisted-by: claude-sonnet-4 in body prose only.")

	// C2: planner + multi-implementer + harness + tool
	env.writeFile(repo, "b.txt", "2\n")
	env.mustGit(repo, nil, "add", "b.txt")
	env.mustRunApp(repo, nil, "commit",
		"--orch", "openai/o3-pro",
		"--plan", "google/gemini-2.5-pro",
		"--impl", "openai/gpt-6-astra",
		"--impl", "anthropic/claude-sonnet-4",
		"--rev", "anthropic/claude-opus-4",
		"--committer", "anthropic/claude-haiku-4",
		"--harness", "pi@1.0.0",
		"--tool", "golangci-lint",
		"-m", "feat: multi-agent commit")

	// C3: newer human commit
	env.writeFile(repo, "a.txt", "3\n")
	env.mustGit(repo, nil, "add", "a.txt")
	env.mustGit(repo, nil, "commit", "-m", "docs: latest human update")

	// --ai --oneline -n 1 must skip C3 (human) and return C2!
	aiTop1 := env.mustRunApp(repo, nil, "log", "--ai", "-n", "1", "--oneline", "--no-color")
	if !strings.Contains(aiTop1, "feat: multi-agent commit") || strings.Contains(aiTop1, "human") {
		t.Fatalf("expected only C2 for --ai -n 1, got:\n%s", aiTop1)
	}

	// --human
	humanOnly := env.mustRunApp(repo, nil, "log", "--human", "--format=%s")
	if !strings.Contains(humanOnly, "chore: human baseline") || !strings.Contains(humanOnly, "docs: latest human update") || strings.Contains(humanOnly, "multi-agent") {
		t.Fatalf("unexpected --human output:\n%s", humanOnly)
	}

	// Role/harness/tool filters (including 2nd implementer and unversioned harness match)
	for _, args := range [][]string{
		{"--impl", "claude-sonnet-4", "--format=%s"},
		{"--plan=gemini-2.5-pro", "--format=%s"},
		{"--orch", "openai/o3-pro", "--format=%s"},
		{"--rev", "claude-opus-4", "--format=%s"},
		{"--committer", "claude-haiku-4", "--format=%s"},
		{"--harness", "pi", "--format=%s"},
		{"--tool", "golangci-lint", "--format=%s"},
	} {
		res := strings.TrimSpace(env.mustRunApp(repo, nil, append([]string{"log"}, args...)...))
		if res != "feat: multi-agent commit" {
			t.Fatalf("log %v = %q, want 'feat: multi-agent commit'", args, res)
		}
	}

	// -- <path> passthrough
	pathFiltered := strings.TrimSpace(env.mustRunApp(repo, nil, "log", "--format=%s", "--", "b.txt"))
	if pathFiltered != "feat: multi-agent commit" {
		t.Fatalf("path-filtered log = %q", pathFiltered)
	}

	// Zero matches -> exit 0, empty stdout
	code, zeroOut, zeroErr := env.runApp(repo, nil, "log", "--impl", "nonexistent/model")
	if code != 0 || zeroOut != "" || zeroErr != "" {
		t.Fatalf("zero-match log got code=%d out=%q err=%q", code, zeroOut, zeroErr)
	}

	// Native --author traversal flag consuming next arg + --stat passthrough
	statOut := env.mustRunApp(repo, nil, "log", "--ai", "--author", "Alice", "--stat", "--no-color")
	if !strings.Contains(statOut, "b.txt") {
		t.Fatalf("expected b.txt in --stat output:\n%s", statOut)
	}

	// Error cases
	for _, bad := range [][]string{
		{"--ai", "--human"},
		{"--impl"},
		{"-n", "notanumber"},
	} {
		code, _, errOut := env.runApp(repo, nil, append([]string{"log"}, bad...)...)
		if code == 0 || strings.TrimSpace(errOut) == "" {
			t.Fatalf("log %v expected error, got code=%d stderr=%q", bad, code, errOut)
		}
	}
}

func TestCheckCommandComplianceAndPolicy(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	// Unborn repo passes cleanly
	if code, _, errOut := env.runApp(repo, nil, "check"); code != 0 || errOut != "" {
		t.Fatalf("check on unborn repo failed: code=%d err=%q", code, errOut)
	}

	// Clean human commit (with human Co-authored-by allowed)
	env.writeFile(repo, "f1.txt", "1\n")
	env.mustGit(repo, nil, "add", "f1.txt")
	env.mustGit(repo, nil, "commit", "-m", "chore: human with human co-author", "-m", "Co-authored-by: Bob <bob@example.com>")

	// Clean AI commit
	env.writeFile(repo, "f2.txt", "2\n")
	env.mustGit(repo, nil, "add", "f2.txt")
	env.mustRunApp(repo, nil, "commit", "--impl", "openai/gpt-6-astra", "--harness", "pi@1.0.0", "--tool", "go-test", "-m", "feat: compliant ai")

	// Default check passes
	okOut := env.mustRunApp(repo, nil, "check", "--no-color")
	if !strings.Contains(okOut, "0 violations") {
		t.Fatalf("expected 0 violations:\n%s", okOut)
	}

	// Empty range HEAD..HEAD passes
	emptyOut := env.mustRunApp(repo, nil, "check", "--no-color", "HEAD..HEAD")
	if !strings.Contains(emptyOut, "Checked 0 commit(s)") {
		t.Fatalf("expected 0 commits checked:\n%s", emptyOut)
	}

	// Bad commit 1: AI Co-authored-by
	env.writeFile(repo, "f3.txt", "3\n")
	env.mustGit(repo, nil, "add", "f3.txt")
	env.mustGit(repo, nil, "commit", "-m", "bad: ai co-author", "-m", "Co-authored-by: Claude <noreply@anthropic.com>")
	bad1 := strings.TrimSpace(env.mustGit(repo, nil, "rev-parse", "--short", "HEAD"))

	// Bad commit 2: invalid model ID + X-Agent-* without Assisted-by
	env.writeFile(repo, "f4.txt", "4\n")
	env.mustGit(repo, nil, "add", "f4.txt")
	env.mustGit(repo, nil, "commit", "-m", "bad: invalid model trailer", "-m", "X-Agent-Implementer: not-a-provider-model")
	bad2 := strings.TrimSpace(env.mustGit(repo, nil, "rev-parse", "--short", "HEAD"))

	// Default no-arg check catches BOTH bad commits in local repo
	code, failOut, _ := env.runApp(repo, nil, "check", "--no-color")
	if code != 1 {
		t.Fatalf("expected exit 1 on violations, got %d\n%s", code, failOut)
	}
	if !strings.Contains(failOut, bad1) || !strings.Contains(failOut, bad2) {
		t.Fatalf("expected check to report both %s and %s:\n%s", bad1, bad2, failOut)
	}

	// --json check
	code, jsonOut, _ := env.runApp(repo, nil, "check", "--json", "HEAD~2..HEAD")
	if code != 1 {
		t.Fatalf("expected exit 1 for json check, got %d", code)
	}
	var rep checkJSONReport
	if err := json.Unmarshal([]byte(jsonOut), &rep); err != nil {
		t.Fatalf("decode check json: %v\n%s", err, jsonOut)
	}
	if rep.OK || rep.FailedCommits != 2 {
		t.Fatalf("unexpected check json summary: %+v", rep)
	}

	// Team policy via git config by.check.* (including require-review alias) on compliant AI commit (HEAD~2)
	env.mustGit(repo, nil, "config", "by.check.require-review", "true")
	code, policyOut, _ := env.runApp(repo, nil, "check", "--no-color", "HEAD~3..HEAD~2")
	if code != 1 || !strings.Contains(policyOut, "missing-reviewer") {
		t.Fatalf("expected missing-reviewer from by.check.require-review, got code=%d\n%s", code, policyOut)
	}
	env.mustGit(repo, nil, "config", "--unset", "by.check.require-review")

	// --allow-provider / --require-tool flags
	code, provOut, _ := env.runApp(repo, nil, "check", "--no-color", "--allow-provider", "anthropic", "HEAD~3..HEAD~2")
	if code != 1 || !strings.Contains(provOut, "disallowed-provider") {
		t.Fatalf("expected disallowed-provider, got code=%d\n%s", code, provOut)
	}
	code, toolOKOut, _ := env.runApp(repo, nil, "check", "--no-color", "--allow-provider", "openai", "--require-tool", "go-test", "HEAD~3..HEAD~2")
	if code != 0 {
		t.Fatalf("expected pass with matching provider & tool, got code=%d\n%s", code, toolOKOut)
	}

	// Invalid range exits 1 with stderr
	code, _, errOut := env.runApp(repo, nil, "check", "nonexistent..HEAD")
	if code == 0 || strings.TrimSpace(errOut) == "" {
		t.Fatalf("expected error on invalid range, got code=%d stderr=%q", code, errOut)
	}
}

func TestDoctorCommandHealthChecks(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	// 1. Outside a git repository (no shim installed yet -> exits 0 without --strict)
	nonGit := t.TempDir()
	code, outsideOut, outsideErr := env.runApp(nonGit, nil, "doctor", "--no-color")
	if code != 0 || outsideErr != "" {
		t.Fatalf("doctor outside repo failed: code=%d err=%q", code, outsideErr)
	}
	if !strings.Contains(outsideOut, "git-by in $PATH") || !strings.Contains(outsideOut, "not inside a Git repository") {
		t.Fatalf("unexpected outside-repo doctor output:\n%s", outsideOut)
	}

	// 2. Install shim into isolated HOME and place shimDir at front of PATH.
	env.mustRunApp(repo, nil, "setup", "--no-path", "--no-color")
	shimDir := setup.ShimDir(env.homeDir, os.LookupEnv)
	origPath := os.Getenv("PATH")
	shimFirstPath := shimDir + string(os.PathListSeparator) + env.binDir + string(os.PathListSeparator) + origPath

	env.mustRunApp(repo, nil, "set", "impl", "anthropic/claude-sonnet-4")
	env.mustGit(repo, nil, "config", "by.author", "off")

	// Healthy strict check passes when shim is installed, version matches, and shim leads PATH.
	strictOut := env.mustRunApp(repo, map[string]string{"PATH": shimFirstPath}, "doctor", "--strict", "--no-color")
	for _, want := range []string{
		"[OK] git-by in $PATH",
		"[OK] Shim binary:",
		"[OK] Shim version:",
		"[OK] Active in $PATH:",
		"[OK] Real git:",
		"by.author:     off (trailers-only mode)",
		"All health checks passed.",
	} {
		if !strings.Contains(strictOut, want) {
			t.Fatalf("doctor output missing %q:\n%s", want, strictOut)
		}
	}

	// 3. Version mismatch triggers --strict exit 1 and appears in --json.
	verFile := setup.VersionFilePath(env.homeDir, os.LookupEnv)
	if err := os.WriteFile(verFile, []byte("0.0.1-stale\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, mismatchJSON, _ := env.runApp(repo, map[string]string{"PATH": shimFirstPath}, "doctor", "--json", "--strict")
	if code != 1 {
		t.Fatalf("expected doctor --strict to fail on version mismatch, got code=%d\n%s", code, mismatchJSON)
	}
	var docRep doctorJSONReport
	if err := json.Unmarshal([]byte(mismatchJSON), &docRep); err != nil {
		t.Fatalf("decode doctor json: %v\n%s", err, mismatchJSON)
	}
	if docRep.Healthy || docRep.Shim.VersionMatch {
		t.Fatalf("expected healthy=false & version_match=false in doctor JSON: %+v", docRep)
	}

	// Restore version stamp and test probe non-leakage of secret env values.
	if err := os.WriteFile(verFile, []byte(version+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const secretToken = "super-secret-antigravity-token-xyz"
	probeJSON := env.mustRunApp(repo, map[string]string{
		"PATH":                        shimFirstPath,
		"ANTIGRAVITY_AGENT":           "1",
		"ANTIGRAVITY_CONVERSATION_ID": secretToken,
		"ANTIGRAVITY_CSRF_TOKEN":      secretToken,
	}, "doctor", "--json")
	if strings.Contains(probeJSON, secretToken) {
		t.Fatalf("doctor JSON leaked secret env value:\n%s", probeJSON)
	}
	var probeRep doctorJSONReport
	if err := json.Unmarshal([]byte(probeJSON), &probeRep); err != nil {
		t.Fatalf("decode probe doctor json: %v", err)
	}
	if !probeRep.Probe.Detected || probeRep.Probe.Harness != "antigravity" {
		t.Fatalf("expected antigravity probe hit in doctor JSON, got %+v", probeRep.Probe)
	}

	// 4. Missing git-by from PATH warns and fails --strict.
	gitExe, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	baseLookup := env.applyProcessEnv(nil)
	noBinLookup := func(k string) (string, bool) {
		if strings.EqualFold(k, "PATH") {
			return filepath.Dir(gitExe), true
		}
		return baseLookup(k)
	}
	var noPathStdout, noPathStderr bytes.Buffer
	noPathApp := &App{
		stdin:     strings.NewReader(""),
		stdout:    &noPathStdout,
		stderr:    &noPathStderr,
		lookupEnv: noBinLookup,
		workDir:   repo,
	}
	code = noPathApp.Run([]string{"doctor", "--strict", "--no-color"})
	if code != 1 || !strings.Contains(noPathStdout.String(), "not found in $PATH") {
		t.Fatalf("expected missing $PATH warning with exit 1, got code=%d\nstdout:\n%s\nstderr:\n%s", code, noPathStdout.String(), noPathStderr.String())
	}

	// 5. Corrupt by-session.json is surfaced cleanly.
	sessPath := strings.TrimSpace(env.mustGit(repo, nil, "rev-parse", "--git-path", "by-session.json"))
	if !filepath.IsAbs(sessPath) {
		sessPath = filepath.Join(repo, sessPath)
	}
	if err := os.WriteFile(sessPath, []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, corruptOut, _ := env.runApp(repo, map[string]string{"PATH": shimFirstPath}, "doctor", "--strict", "--no-color")
	if code != 1 || !strings.Contains(corruptOut, "corrupt") {
		t.Fatalf("expected corrupt session warning with exit 1, got code=%d\n%s", code, corruptOut)
	}
}

func TestDoctorWindowsLegacySymlinkWarningAndUnixSymlinkOK(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir
	baseLookup := env.applyProcessEnv(nil)

	gitExe, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}

	runWithDiag := func(diag setup.Diagnosis, args ...string) (int, string, string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		app := &App{
			stdin:     strings.NewReader(""),
			stdout:    &stdout,
			stderr:    &stderr,
			lookupEnv: baseLookup,
			workDir:   repo,
			diagnoseFn: func(setup.DiagnoseOptions) setup.Diagnosis {
				return diag
			},
		}
		code := app.Run(append([]string{"doctor"}, args...))
		return code, stdout.String(), stderr.String()
	}

	healthyWinCopy := setup.Diagnosis{
		GOOS:                 "windows",
		GitByInPath:          true,
		GitByPath:            `C:\tools\git-by.exe`,
		ShimDir:              `C:\Users\alice\.git-by\shims`,
		ShimBinaryPath:       `C:\Users\alice\.git-by\shims\git.exe`,
		ShimExists:           true,
		ShimRunnable:         true,
		ShimIsSymlink:        false,
		InstalledVersion:     version,
		AppVersion:           version,
		VersionMatch:         true,
		ShimDirInPath:        true,
		ActiveInCurrentShell: true,
		FirstGitInPath:       `C:\Users\alice\.git-by\shims\git.exe`,
		RealGitPath:          gitExe,
		HooksDir:             `C:\Users\alice\.git-by\hooks`,
	}

	// 1. Windows standalone binary copy is healthy ([OK]).
	code, copyOut, copyErr := runWithDiag(healthyWinCopy, "--strict", "--no-color")
	if code != 0 || copyErr != "" {
		t.Fatalf("expected healthy Windows copy shim to pass --strict, got code=%d stderr=%q\n%s", code, copyErr, copyOut)
	}
	if !strings.Contains(copyOut, `[OK] Shim binary: C:\Users\alice\.git-by\shims\git.exe (copy)`) || !strings.Contains(copyOut, "All health checks passed.") {
		t.Fatalf("unexpected Windows copy doctor output:\n%s", copyOut)
	}

	// 2. Windows legacy symlink shim emits [WARN], records an issue, exits 0 without --strict, and exits 1 with --strict.
	winSymlink := healthyWinCopy
	winSymlink.ShimIsSymlink = true
	winSymlink.ShimTarget = `C:\tools\git-by.exe`

	code, warnOut, warnErr := runWithDiag(winSymlink, "--no-color")
	if code != 0 || warnErr != "" {
		t.Fatalf("expected non-strict doctor on Windows symlink to exit 0, got code=%d stderr=%q", code, warnErr)
	}
	for _, want := range []string{
		"[WARN] Shim binary:",
		`legacy symlink -> C:\tools\git-by.exe`,
		"AppContainer sandboxes",
		"run 'git by setup'",
		"1 warning(s)/issue(s) detected.",
	} {
		if !strings.Contains(warnOut, want) {
			t.Fatalf("Windows symlink doctor output missing %q:\n%s", want, warnOut)
		}
	}

	strictCode, _, _ := runWithDiag(winSymlink, "--strict", "--no-color")
	if strictCode != 1 {
		t.Fatalf("expected doctor --strict to exit 1 on Windows legacy symlink, got %d", strictCode)
	}

	jsonCode, warnJSON, _ := runWithDiag(winSymlink, "--json", "--strict")
	if jsonCode != 1 {
		t.Fatalf("expected doctor --json --strict to exit 1 on Windows legacy symlink, got %d\n%s", jsonCode, warnJSON)
	}
	var winRep doctorJSONReport
	if err := json.Unmarshal([]byte(warnJSON), &winRep); err != nil {
		t.Fatalf("decode Windows symlink doctor JSON: %v\n%s", err, warnJSON)
	}
	if winRep.Healthy || !winRep.Shim.ShimIsSymlink || len(winRep.Issues) != 1 {
		t.Fatalf("expected unhealthy report with 1 symlink issue, got %+v", winRep)
	}
	if !strings.Contains(winRep.Issues[0], "legacy symlink") || !strings.Contains(winRep.Issues[0], "git by setup") {
		t.Fatalf("unexpected Windows symlink issue message: %q", winRep.Issues[0])
	}

	// 3. Broken Windows symlink surfaces both broken runnable state and sandbox symlink warning.
	winBrokenSymlink := winSymlink
	winBrokenSymlink.ShimRunnable = false
	brokenCode, brokenOut, _ := runWithDiag(winBrokenSymlink, "--strict", "--no-color")
	if brokenCode != 1 || !strings.Contains(brokenOut, "[FAIL] Shim binary:") || !strings.Contains(brokenOut, "AppContainer sandboxes") {
		t.Fatalf("unexpected broken Windows symlink output (code=%d):\n%s", brokenCode, brokenOut)
	}

	// 4. Unix (Linux & macOS) symlink shims remain completely healthy ([OK]).
	for _, unixOS := range []string{"linux", "darwin"} {
		unixSymlink := setup.Diagnosis{
			GOOS:                 unixOS,
			GitByInPath:          true,
			GitByPath:            "/opt/homebrew/bin/git-by",
			ShimDir:              "/Users/alice/.git-by/shims",
			ShimBinaryPath:       "/Users/alice/.git-by/shims/git",
			ShimExists:           true,
			ShimRunnable:         true,
			ShimIsSymlink:        true,
			ShimTarget:           "/opt/homebrew/bin/git-by",
			InstalledVersion:     version,
			AppVersion:           version,
			VersionMatch:         true,
			ShimDirInPath:        true,
			ActiveInCurrentShell: true,
			FirstGitInPath:       "/Users/alice/.git-by/shims/git",
			RealGitPath:          gitExe,
			HooksDir:             "/Users/alice/.git-by/hooks",
		}
		uCode, uOut, uErr := runWithDiag(unixSymlink, "--strict", "--no-color")
		if uCode != 0 || uErr != "" {
			t.Fatalf("expected %s symlink shim to pass --strict, got code=%d stderr=%q\n%s", unixOS, uCode, uErr, uOut)
		}
		if !strings.Contains(uOut, "[OK] Shim binary: /Users/alice/.git-by/shims/git (symlink -> /opt/homebrew/bin/git-by)") || !strings.Contains(uOut, "All health checks passed.") {
			t.Fatalf("unexpected %s symlink doctor output:\n%s", unixOS, uOut)
		}

		uJSONCode, uJSON, _ := runWithDiag(unixSymlink, "--json", "--strict")
		if uJSONCode != 0 {
			t.Fatalf("expected %s symlink --json --strict to exit 0, got %d\n%s", unixOS, uJSONCode, uJSON)
		}
		var uRep doctorJSONReport
		if err := json.Unmarshal([]byte(uJSON), &uRep); err != nil {
			t.Fatalf("decode %s doctor JSON: %v", unixOS, err)
		}
		if !uRep.Healthy || !uRep.Shim.ShimIsSymlink || len(uRep.Issues) != 0 {
			t.Fatalf("expected healthy %s symlink report, got %+v", unixOS, uRep)
		}
	}

	// 5. Real filesystem setup.Diagnose integration check in isolated temp HOME.
	fsHome := filepath.Join(t.TempDir(), "fs-home")
	shimDir := setup.ShimDir(fsHome, nil)
	shimPath := setup.ShimBinaryPath(fsHome, nil, runtime.GOOS)
	verPath := setup.VersionFilePath(fsHome, nil)
	if err := os.MkdirAll(shimDir, 0o755); err != nil {
		t.Fatal(err)
	}
	targetBin := ensureTestBinary(t)
	binBytes, err := os.ReadFile(targetBin)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shimPath, binBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(verPath, []byte(version+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fsGlobalCfg := filepath.Join(fsHome, ".gitconfig")
	if err := os.WriteFile(fsGlobalCfg, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	shimFirstPath := shimDir + string(os.PathListSeparator) + env.binDir + string(os.PathListSeparator) + stripHostShimDirFromPath(os.Getenv("PATH"))
	fsEnv := map[string]string{
		"HOME":              fsHome,
		"USERPROFILE":       fsHome,
		"GIT_CONFIG_GLOBAL": fsGlobalCfg,
		"PATH":              shimFirstPath,
	}

	fsCopyOut := env.mustRunApp(repo, fsEnv, "doctor", "--strict", "--no-color")
	if !strings.Contains(fsCopyOut, "[OK] Shim binary:") || !strings.Contains(fsCopyOut, "(copy)") {
		t.Fatalf("expected real filesystem copy shim to report [OK] (copy):\n%s", fsCopyOut)
	}

	// Exercise real filesystem symlink if the host OS/account allows os.Symlink.
	if err := os.Remove(shimPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(targetBin, shimPath); err == nil {
		symCode, symOut, _ := env.runApp(repo, fsEnv, "doctor", "--strict", "--no-color")
		if runtime.GOOS == "windows" {
			if symCode != 1 || !strings.Contains(symOut, "[WARN] Shim binary:") || !strings.Contains(symOut, "legacy symlink") {
				t.Fatalf("expected real Windows symlink shim to fail --strict with [WARN], got code=%d:\n%s", symCode, symOut)
			}
		} else {
			if symCode != 0 || !strings.Contains(symOut, "[OK] Shim binary:") || !strings.Contains(symOut, "symlink ->") {
				t.Fatalf("expected real Unix symlink shim to pass --strict with [OK], got code=%d:\n%s", symCode, symOut)
			}
		}
	}
}

func TestTrailersOnlyAndByAuthorConfig(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	// 1. --trailers-only flag keeps Author untouched while writing trailers
	env.writeFile(repo, "t1.txt", "1\n")
	env.mustGit(repo, nil, "add", "t1.txt")
	env.mustRunApp(repo, nil, "commit", "--trailers-only", "--impl", "openai/gpt-6-astra", "--harness", "pi@1.0.0", "-m", "feat: trailers only")

	author1 := strings.TrimSpace(env.mustGit(repo, nil, "log", "-1", "--format=%an"))
	body1 := env.mustGit(repo, nil, "log", "-1", "--format=%b")
	if author1 != "Alice Lovelace" {
		t.Fatalf("expected untouched author 'Alice Lovelace', got %q", author1)
	}
	if !strings.Contains(body1, "Assisted-by: pi:gpt-6-astra") || !strings.Contains(body1, "X-Agent-Implementer: openai/gpt-6-astra") {
		t.Fatalf("expected trailers in commit body:\n%s", body1)
	}

	// 2. git config by.author off affects both status preview and commit
	env.mustGit(repo, nil, "config", "by.author", "off")
	env.mustRunApp(repo, nil, "set", "impl", "anthropic/claude-sonnet-4")

	statusOut := env.mustRunApp(repo, nil, "status", "--no-color")
	if !strings.Contains(statusOut, "Alice Lovelace <alice@example.com> (by.author off)") {
		t.Fatalf("status preview did not reflect by.author off:\n%s", statusOut)
	}
	if strings.Contains(statusOut, "Alice Lovelace by ") {
		t.Fatalf("status preview leaked AI author suffix:\n%s", statusOut)
	}

	env.writeFile(repo, "t2.txt", "2\n")
	env.mustGit(repo, nil, "add", "t2.txt")
	env.mustRunApp(repo, nil, "commit", "-m", "feat: by.author off commit")
	author2 := strings.TrimSpace(env.mustGit(repo, nil, "log", "-1", "--format=%an"))
	body2 := env.mustGit(repo, nil, "log", "-1", "--format=%b")
	if author2 != "Alice Lovelace" {
		t.Fatalf("expected untouched author with by.author off, got %q", author2)
	}
	if !strings.Contains(body2, "X-Agent-Implementer: anthropic/claude-sonnet-4") {
		t.Fatalf("expected trailer with by.author off:\n%s", body2)
	}
	env.mustGit(repo, nil, "config", "--unset", "by.author")

	// 3. --amend --trailers-only strips prior "by <model>" suffix
	env.writeFile(repo, "t3.txt", "3\n")
	env.mustGit(repo, nil, "add", "t3.txt")
	env.mustRunApp(repo, nil, "commit", "--impl", "openai/gpt-6-astra", "-m", "feat: with author suffix")
	if an := strings.TrimSpace(env.mustGit(repo, nil, "log", "-1", "--format=%an")); !strings.Contains(an, "by gpt-6-astra") {
		t.Fatalf("expected AI author suffix before amend, got %q", an)
	}
	env.mustRunApp(repo, nil, "commit", "--trailers-only", "--impl", "openai/gpt-6-astra", "--amend", "--no-edit")
	if an := strings.TrimSpace(env.mustGit(repo, nil, "log", "-1", "--format=%an")); an != "Alice Lovelace" {
		t.Fatalf("expected stripped author on --trailers-only --amend, got %q", an)
	}

	// 3b. --amend --trailers-only (and by.author off + --amend) with NO staged session/CLI trailers
	// must still strip prior "by <model>" suffix while preserving existing commit trailers.
	env.writeFile(repo, "t3b.txt", "3b\n")
	env.mustGit(repo, nil, "add", "t3b.txt")
	env.mustRunApp(repo, nil, "commit", "--impl", "anthropic/claude-sonnet-5.5", "-m", "ai1")
	if an := strings.TrimSpace(env.mustGit(repo, nil, "log", "-1", "--format=%an")); an != "Alice Lovelace by claude-sonnet-5.5" {
		t.Fatalf("expected AI author suffix before bare amend, got %q", an)
	}
	env.mustRunApp(repo, nil, "commit", "--trailers-only", "--amend", "--no-edit")
	if an := strings.TrimSpace(env.mustGit(repo, nil, "log", "-1", "--format=%an")); an != "Alice Lovelace" {
		t.Fatalf("expected stripped author on bare --trailers-only --amend, got %q", an)
	}
	body3b := env.mustGit(repo, nil, "log", "-1", "--format=%b")
	if !strings.Contains(body3b, "Assisted-by: claude-sonnet-5.5") || !strings.Contains(body3b, "X-Agent-Implementer: anthropic/claude-sonnet-5.5") {
		t.Fatalf("expected existing trailers preserved on bare --trailers-only --amend:\n%s", body3b)
	}

	// Same scenario with by.author=off and --amend --no-edit (including "--" pathspec)
	env.writeFile(repo, "t3c.txt", "3c\n")
	env.mustGit(repo, nil, "add", "t3c.txt")
	env.mustRunApp(repo, nil, "commit", "--impl", "anthropic/claude-sonnet-5.5", "-m", "ai2")
	env.mustGit(repo, nil, "config", "by.author", "off")
	env.writeFile(repo, "t3c.txt", "3c-updated\n")
	env.mustGit(repo, nil, "add", "t3c.txt")
	env.mustRunApp(repo, nil, "commit", "--amend", "--no-edit", "--", "t3c.txt")
	if an := strings.TrimSpace(env.mustGit(repo, nil, "log", "-1", "--format=%an")); an != "Alice Lovelace" {
		t.Fatalf("expected stripped author on by.author=off --amend --no-edit, got %q", an)
	}
	body3c := env.mustGit(repo, nil, "log", "-1", "--format=%b")
	if !strings.Contains(body3c, "Assisted-by: claude-sonnet-5.5") || !strings.Contains(body3c, "X-Agent-Implementer: anthropic/claude-sonnet-5.5") {
		t.Fatalf("expected existing trailers preserved on by.author=off --amend:\n%s", body3c)
	}
	env.mustGit(repo, nil, "config", "--unset", "by.author")

	// 4. -m "--trailers-only" and -- --trailers-only.txt are not swallowed as flags
	env.writeFile(repo, "--trailers-only.txt", "lit\n")
	env.mustGit(repo, nil, "add", "--", "--trailers-only.txt")
	env.mustRunApp(repo, nil, "commit", "--impl", "openai/gpt-6-astra", "-m", "--trailers-only", "--", "--trailers-only.txt")
	if an := strings.TrimSpace(env.mustGit(repo, nil, "log", "-1", "--format=%an")); !strings.Contains(an, "by gpt-6-astra") {
		t.Fatalf("literal -m '--trailers-only' was wrongly parsed as flag; author=%q", an)
	}

	// 5. --trailers-only --clear-trailers conflict & invalid by.author fail cleanly
	if code, _, errOut := env.runApp(repo, nil, "commit", "--trailers-only", "--clear-trailers", "-m", "x"); code == 0 || errOut == "" {
		t.Fatalf("expected conflict error, got code=%d stderr=%q", code, errOut)
	}
	env.mustGit(repo, nil, "config", "by.author", "maybe")
	if code, _, errOut := env.runApp(repo, nil, "status"); code == 0 || errOut == "" {
		t.Fatalf("expected invalid by.author error in status, got code=%d stderr=%q", code, errOut)
	}
	if code, _, errOut := env.runApp(repo, nil, "commit", "--allow-empty", "-m", "x"); code == 0 || errOut == "" {
		t.Fatalf("expected invalid by.author error in commit, got code=%d stderr=%q", code, errOut)
	}
}

func TestUnsetCommandAllTargetsAndEdgeCases(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	sessionFile := strings.TrimSpace(env.mustGit(repo, nil, "rev-parse", "--git-path", "by-session.json"))
	if !filepath.IsAbs(sessionFile) {
		sessionFile = filepath.Join(repo, sessionFile)
	}

	// 1. Valid role on absent session exits 0 without creating by-session.json
	env.mustRunApp(repo, nil, "unset", "impl")
	if _, err := os.Stat(sessionFile); !os.IsNotExist(err) {
		t.Fatalf("unset on absent session unexpectedly created file: err=%v", err)
	}

	// 2. Invalid role or missing args fails even when by-session.json is absent
	if code, _, errOut := env.runApp(repo, nil, "unset"); code == 0 || errOut == "" {
		t.Fatalf("expected error on missing arg, got code=%d stderr=%q", code, errOut)
	}
	if code, _, errOut := env.runApp(repo, nil, "unset", "invalidrole"); code == 0 || errOut == "" {
		t.Fatalf("expected error on unknown role, got code=%d stderr=%q", code, errOut)
	}

	// 3. Stage all roles + harness + multiple tools, then unset one by one
	env.mustRunApp(repo, nil, "set", "orch", "openai/o3-pro", "--harness", "pi@1.0.0")
	env.mustRunApp(repo, nil, "set", "plan", "google/gemini-2.5-pro")
	env.mustRunApp(repo, nil, "set", "impl", "openai/gpt-6-astra", "--tool", "golangci-lint")
	env.mustRunApp(repo, nil, "set", "code", "anthropic/claude-sonnet-4", "--tool", "go-test")
	env.mustRunApp(repo, nil, "set", "rev", "anthropic/claude-opus-4")
	env.mustRunApp(repo, nil, "set", "commit", "anthropic/claude-haiku-4")

	// Remove single tool via --tool and positional `tool <name>`
	env.mustRunApp(repo, nil, "unset", "--tool", "golangci-lint")
	status1 := env.mustRunApp(repo, nil, "status", "--no-color")
	if strings.Contains(status1, "golangci-lint") || !strings.Contains(status1, "go-test") {
		t.Fatalf("expected golangci-lint removed and go-test kept:\n%s", status1)
	}
	env.mustRunApp(repo, nil, "unset", "tool", "go-test")
	status2 := env.mustRunApp(repo, nil, "status", "--no-color")
	if strings.Contains(status2, "go-test") {
		t.Fatalf("expected go-test removed:\n%s", status2)
	}

	// Remove each role (case-insensitive aliases) & harness; final removal deletes by-session.json
	env.mustRunApp(repo, nil, "unset", "IMPL")
	env.mustRunApp(repo, nil, "unset", "Orch")
	env.mustRunApp(repo, nil, "unset", "Plan")
	env.mustRunApp(repo, nil, "unset", "rev")
	env.mustRunApp(repo, nil, "unset", "commit")
	if _, err := os.Stat(sessionFile); err != nil {
		t.Fatalf("session file should still exist while harness is set: err=%v", err)
	}
	env.mustRunApp(repo, nil, "unset", "harness")
	if _, err := os.Stat(sessionFile); !os.IsNotExist(err) {
		t.Fatalf("expected empty by-session.json to be deleted after final unset, err=%v", err)
	}
}

func TestRouterHelpStatsRegressionAndProtocolIsolation(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	rootHelp := env.mustRunApp(repo, nil, "help")
	for _, cmd := range []string{"set", "unset", "status", "clear", "commit", "blame", "log", "check", "doctor", "stats", "setup", "completion"} {
		if !strings.Contains(rootHelp, cmd) {
			t.Fatalf("root help missing command %q:\n%s", cmd, rootHelp)
		}
		helpOut := env.mustRunApp(repo, nil, "help", cmd)
		if strings.TrimSpace(helpOut) == "" {
			t.Fatalf("help %s was empty", cmd)
		}
	}
	commitHelp := env.mustRunApp(repo, nil, "help", "commit")
	if !strings.Contains(commitHelp, "--trailers-only") || !strings.Contains(commitHelp, "by.author") {
		t.Fatalf("commit help missing --trailers-only / by.author:\n%s", commitHelp)
	}
	setupHelp := env.mustRunApp(repo, nil, "help", "setup")
	for _, want := range []string{"HKCU\\Environment\\Path", "AppContainer", "HKLM Machine PATH", "--no-path", "--system"} {
		if !strings.Contains(setupHelp, want) {
			t.Fatalf("setup help missing %q:\n%s", want, setupHelp)
		}
	}
	verOut := strings.TrimSpace(env.mustRunApp(repo, nil, "version"))
	if verOut != "git-by version 1.0.4" {
		t.Fatalf("expected version 1.0.4, got %q", verOut)
	}

	// Verify stats regression after stats_cmd.go extraction
	env.writeFile(repo, "s.go", "package s\n")
	env.mustGit(repo, nil, "add", "s.go")
	env.mustRunApp(repo, nil, "commit", "--impl", "openai/gpt-6-astra", "-m", "feat: stats check")
	statsJSON := env.mustRunApp(repo, nil, "stats", "--json")
	if !strings.Contains(statsJSON, "openai/gpt-6-astra") {
		t.Fatalf("stats --json output unexpected:\n%s", statsJSON)
	}

	// Strictly NO MCP subcommand or symbol anywhere in cmd/git-by non-test source files.
	forbiddenSub := "mc" + "p"
	if code, _, errOut := env.runApp(repo, nil, forbiddenSub); code == 0 || !strings.Contains(errOut, "unknown command") {
		t.Fatalf("git by %s must fail as unknown command, got code=%d stderr=%q", forbiddenSub, code, errOut)
	}
	forbiddenProtoRe := regexp.MustCompile(`(?i)\b` + forbiddenSub + `\b`)
	if forbiddenProtoRe.MatchString(rootHelp) {
		t.Fatalf("root help must not mention %s:\n%s", forbiddenSub, rootHelp)
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if forbiddenProtoRe.Match(raw) {
			t.Fatalf("source file %s contains forbidden %s reference", name, forbiddenSub)
		}
	}
}

func TestBlameMultiByteUTF8AuthorAlignment(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	env.writeFile(repo, "u.txt", "l1\nl2\n")
	env.mustGit(repo, nil, "add", "u.txt")
	env.mustGit(repo, nil, "-c", "user.name=Alice", "commit", "-m", "ascii lines")

	longUTF8Author := "张伟欧阳司马长风测试作者名称很长超过二十二字节"
	env.writeFile(repo, "u.txt", "l1\nl2\nl3\n")
	env.mustGit(repo, nil, "add", "u.txt")
	env.mustGit(repo, nil, "-c", "user.name="+longUTF8Author, "commit", "-m", "long utf8")

	out := env.mustRunApp(repo, nil, "blame", "--no-color", "u.txt")
	if !utf8.ValidString(out) {
		t.Fatalf("blame output is not valid UTF-8:\n%q", out)
	}
	if strings.ContainsRune(out, '\ufffd') {
		t.Fatalf("blame output contains replacement rune U+FFFD:\n%s", out)
	}
	wantTruncated := string([]rune(longUTF8Author)[:19]) + "..."
	if !strings.Contains(out, wantTruncated) {
		t.Fatalf("expected clean rune truncation %q in blame output:\n%s", wantTruncated, out)
	}

	lines := strings.Split(strings.TrimRight(out, "\r\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 blame lines, got %d:\n%s", len(lines), out)
	}
	pipeRuneCol := -1
	for i, line := range lines {
		idx := strings.Index(line, " | ")
		if idx < 0 {
			t.Fatalf("line %d missing ' | ' separator: %q", i+1, line)
		}
		col := utf8.RuneCountInString(line[:idx])
		if pipeRuneCol == -1 {
			pipeRuneCol = col
		} else if col != pipeRuneCol {
			t.Fatalf("misaligned column at line %d: got %d runes before '|', want %d\n%s", i+1, col, pipeRuneCol, out)
		}
	}
}

func TestLogFollowAcrossRename(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	env.writeFile(repo, "r.txt", "r1\n")
	env.mustGit(repo, nil, "add", "r.txt")
	env.mustRunApp(repo, nil, "commit", "--impl", "openai/gpt-6-astra", "--harness", "cursor", "-m", "assisted only")

	env.mustGit(repo, nil, "mv", "r.txt", "r_renamed.txt")
	env.mustGit(repo, nil, "commit", "-m", "rename")

	wantNative := strings.TrimSpace(env.mustGit(repo, nil, "log", "--follow", "--format=%s", "--", "r_renamed.txt"))
	gotFollow := strings.TrimSpace(env.mustRunApp(repo, nil, "log", "--follow", "--format=%s", "--", "r_renamed.txt"))
	if gotFollow != wantNative {
		t.Fatalf("git by log --follow mismatch: got %q, want %q", gotFollow, wantNative)
	}
	if !strings.Contains(gotFollow, "rename") || !strings.Contains(gotFollow, "assisted only") {
		t.Fatalf("expected both rename and pre-rename commits, got %q", gotFollow)
	}

	gotFollowAI := strings.TrimSpace(env.mustRunApp(repo, nil, "log", "--follow", "--ai", "--format=%s", "--", "r_renamed.txt"))
	if gotFollowAI != "assisted only" {
		t.Fatalf("git by log --follow --ai = %q, want 'assisted only'", gotFollowAI)
	}

	gotFollowImpl := strings.TrimSpace(env.mustRunApp(repo, nil, "log", "--follow", "--impl", "openai/gpt-6-astra", "--format=%s", "--", "r_renamed.txt"))
	if gotFollowImpl != "assisted only" {
		t.Fatalf("git by log --follow --impl = %q, want 'assisted only'", gotFollowImpl)
	}

	statOut := env.mustRunApp(repo, nil, "log", "--follow", "--stat", "--no-color", "--", "r_renamed.txt")
	if !strings.Contains(statOut, "rename") || !strings.Contains(statOut, "assisted only") {
		t.Fatalf("git by log --follow --stat missing commits:\n%s", statOut)
	}
}

func TestCheck_RejectsDashPrefixedRange(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	env.writeFile(repo, "f.txt", "1\n")
	env.mustGit(repo, nil, "add", "f.txt")
	env.mustGit(repo, nil, "commit", "-m", "bad: ai co-author", "-m", "Co-authored-by: Claude <noreply@anthropic.com>")

	outFile := filepath.Join(t.TempDir(), "injected.txt")
	for _, args := range [][]string{
		{"check", "--", "--output=" + outFile},
		{"check", "--", "--since=2099-01-01"},
		{"check", "--", "-n1"},
		{"check", "--", "-"},
	} {
		code, _, errOut := env.runApp(repo, nil, args...)
		if code == 0 || strings.TrimSpace(errOut) == "" {
			t.Fatalf("git by %v expected non-zero error, got code=%d stderr=%q", args, code, errOut)
		}
		if _, err := os.Stat(outFile); !os.IsNotExist(err) {
			t.Fatalf("git by %v unexpectedly created %s", args, outFile)
		}
	}
}

func TestLog_LineRangeFlagHandling(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	env.writeFile(repo, "a.go", "package a\nfunc one() int { return 1 }\n")
	env.mustGit(repo, nil, "add", "a.go")
	env.mustRunApp(repo, nil, "commit", "--impl", "anthropic/claude-sonnet-5.5", "-m", "feat: a")

	for _, args := range [][]string{
		{"log", "--ai", "-L", "1,2:a.go"},
		{"log", "--ai", "-L1,2:a.go"},
		{"log", "-L", ":one:a.go"},
	} {
		code, _, errOut := env.runApp(repo, nil, args...)
		if code == 0 || !strings.Contains(errOut, "-L") {
			t.Fatalf("git by %v expected non-zero error mentioning -L, got code=%d stderr=%q", args, code, errOut)
		}
	}

	// Post-dash literal "-L" filename must still be treated as a pathspec, not a flag.
	env.writeFile(repo, "-L", "dash-L file\n")
	env.mustGit(repo, nil, "add", "--", "-L")
	env.mustRunApp(repo, nil, "commit", "--impl", "openai/gpt-6-astra", "-m", "feat: dash-L file")
	got := strings.TrimSpace(env.mustRunApp(repo, nil, "log", "--ai", "--format=%s", "--", "-L"))
	if got != "feat: dash-L file" {
		t.Fatalf("post-dash pathspec '-L' failed: got %q", got)
	}
}

func TestLog_RenameCopyFlagsDoNotSwallowNextFlag(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	env.writeFile(repo, "orig.txt", "line1\nline2\nline3\n")
	env.mustGit(repo, nil, "add", "orig.txt")
	env.mustGit(repo, nil, "commit", "-m", "chore: human orig")

	env.mustGit(repo, nil, "mv", "orig.txt", "moved.txt")
	env.mustRunApp(repo, nil, "commit", "--impl", "anthropic/claude-sonnet-5.5", "-m", "feat: ai rename")

	for _, args := range [][]string{
		{"log", "-M", "--ai", "--format=%s"},
		{"log", "-C", "--ai", "--format=%s"},
		{"log", "-M50%", "--ai", "--format=%s"},
		{"log", "-C50%", "--ai", "--format=%s"},
		{"log", "--ai", "-M", "--format=%s"},
		{"log", "--find-renames", "--ai", "--format=%s"},
		{"log", "--find-copies", "--ai", "--format=%s"},
	} {
		out := strings.TrimSpace(env.mustRunApp(repo, nil, args...))
		if out != "feat: ai rename" {
			t.Fatalf("git by %v = %q, want 'feat: ai rename'", args, out)
		}
	}
}

func TestLog_OptionalValueFlagsDoNotSwallowNextFlag(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	env.writeFile(repo, "f.txt", "human\n")
	env.mustGit(repo, nil, "add", "f.txt")
	env.mustGit(repo, nil, "commit", "-m", "chore: human base")

	env.writeFile(repo, "f.txt", "human\nai\n")
	env.mustGit(repo, nil, "add", "f.txt")
	env.mustRunApp(repo, nil, "commit", "--impl", "anthropic/claude-sonnet-5.5", "-m", "feat: ai change")

	for _, args := range [][]string{
		{"log", "--decorate", "--ai", "--format=%s"},
		{"log", "--dirstat", "--ai", "--format=%s"},
		{"log", "--abbrev", "--ai", "--format=%s"},
		{"log", "--notes", "--ai", "--format=%s"},
		{"log", "--show-notes", "--ai", "--format=%s"},
		{"log", "--decorate=short", "--ai", "--format=%s"},
		{"log", "--dirstat=lines,10", "--ai", "--format=%s"},
		{"log", "--abbrev=7", "--ai", "--format=%s"},
	} {
		out := strings.TrimSpace(env.mustRunApp(repo, nil, args...))
		if !strings.Contains(out, "feat: ai change") || strings.Contains(out, "chore: human base") {
			t.Fatalf("git by %v unexpected output:\n%s", args, out)
		}
	}

	prettyOut := strings.TrimSpace(env.mustRunApp(repo, nil, "log", "--pretty", "--ai", "--oneline", "--no-color"))
	if !strings.Contains(prettyOut, "feat: ai change") || strings.Contains(prettyOut, "chore: human base") {
		t.Fatalf("git by log --pretty --ai --oneline unexpected output:\n%s", prettyOut)
	}

	prettyEqOut := strings.TrimSpace(env.mustRunApp(repo, nil, "log", "--pretty=oneline", "--ai", "--no-color"))
	if !strings.Contains(prettyEqOut, "feat: ai change") || strings.Contains(prettyEqOut, "chore: human base") {
		t.Fatalf("git by log --pretty=oneline --ai unexpected output:\n%s", prettyEqOut)
	}

	humanDecorate := strings.TrimSpace(env.mustRunApp(repo, nil, "log", "--decorate", "--human", "--format=%s"))
	if humanDecorate != "chore: human base" {
		t.Fatalf("git by log --decorate --human = %q, want 'chore: human base'", humanDecorate)
	}
}
