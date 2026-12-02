//go:build e2e

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// --- Shared W4 E2E Helpers (prefixed w4 to avoid collisions across package e2e) ---

var (
	w4VersionMarkerRe = regexp.MustCompile(`(?i)<!--\s*git-by:(?:version|v|start[^>]*\b(?:v|version)\s*[=:]?\s*v?)\s*v?\d+`)
	w4StartMarkerRe   = regexp.MustCompile(`<!--\s*git-by:start\b[^>]*-->`)
	w4EndMarkerRe     = regexp.MustCompile(`<!--\s*git-by:end\b[^>]*-->`)
)

func w4HasFlag(helpText, flag string) bool {
	re := regexp.MustCompile(`(^|[\s,\[|(/])` + regexp.QuoteMeta(flag) + `([\s=,\]|)/:]|$)`)
	return re.MatchString(helpText)
}

func w4HelpText(t *testing.T, env *TestEnv, subcmd string) string {
	t.Helper()
	res := env.RunBinary(env.WorkRoot, nil, "", subcmd, "--help")
	res.RequireSuccess(t, "git-by "+subcmd+" --help")
	return res.Combined()
}

func w4UnsetTool(t *testing.T, repo *TestRepo, tool string) {
	t.Helper()
	help := w4HelpText(t, repo.Env, "unset")
	if w4HasFlag(help, "--tool") {
		repo.MustGitBy(t, "unset", "--tool", tool)
		return
	}
	repo.MustGitBy(t, "unset", "tool", tool)
}

func w4HasHeader(show, key, val string) bool {
	return strings.Contains(show, key+":     "+val) ||
		strings.Contains(show, key+": "+val) ||
		regexp.MustCompile(`(?m)^`+regexp.QuoteMeta(key)+`:\s+`+regexp.QuoteMeta(val)+`$`).MatchString(NormalizeNewlines(show))
}

func w4ExtractHookCommands(t *testing.T, data []byte) []string {
	t.Helper()
	var parsed any
	AssertValidJSON(t, data, &parsed)
	return collectHookCommands(parsed)
}

func w4PickGitByHookCommand(t *testing.T, cmds []string, configDesc string) string {
	t.Helper()
	for _, c := range cmds {
		lower := strings.ToLower(c)
		if strings.Contains(lower, "git-by") || strings.Contains(lower, "git by") {
			return c
		}
	}
	t.Fatalf("%s: no git-by hook command found in extracted commands %v", configDesc, cmds)
	return ""
}

func w4SplitShellWords(cmdLine string) []string {
	var args []string
	var cur strings.Builder
	var quote rune
	escaped := false

	for _, r := range cmdLine {
		if runtime.GOOS != "windows" {
			if escaped {
				cur.WriteRune(r)
				escaped = false
				continue
			}
			if r == '\\' && quote != '\'' {
				escaped = true
				continue
			}
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		switch r {
		case '\'', '"':
			quote = r
		case ' ', '\t', '\r', '\n':
			if cur.Len() > 0 {
				args = append(args, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		args = append(args, cur.String())
	}
	return args
}

func w4RunExtractedHook(t *testing.T, repo *TestRepo, extraEnv map[string]string, stdin string, cmdLine string) CmdResult {
	t.Helper()
	parts := w4SplitShellWords(cmdLine)
	if len(parts) == 0 {
		t.Fatalf("empty hook command line")
	}

	exeBase := strings.ToLower(filepath.Base(parts[0]))
	if (exeBase == "git" || exeBase == "git.exe") && len(parts) >= 2 && parts[1] == "by" {
		return repo.GitByEnv(extraEnv, stdin, parts[2:]...)
	}
	if exeBase == "git-by" || exeBase == "git-by.exe" {
		return repo.Env.RunBinary(repo.Dir, extraEnv, stdin, parts[1:]...)
	}

	// Fallback: run via sh if available (Git Bash on Windows or /bin/sh on POSIX).
	shExe := "sh"
	if runtime.GOOS == "windows" {
		candidates := []string{
			filepath.Join(filepath.Dir(gitDirPath), "bin", "sh.exe"),
			filepath.Join(filepath.Dir(gitDirPath), "usr", "bin", "sh.exe"),
		}
		for _, c := range candidates {
			if _, err := os.Stat(c); err == nil {
				shExe = c
				break
			}
		}
	}
	cmd := exec.Command(shExe, "-c", cmdLine)
	cmd.Dir = repo.Dir
	cmd.Env = repo.Env.buildEnv(extraEnv)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}
	return CmdResult{
		ExitCode: exitCode,
		Stdout:   string(out),
		Err:      err,
	}
}

func w4WriteExecScript(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	lf := strings.ReplaceAll(content, "\r\n", "\n")
	if err := os.WriteFile(path, []byte(lf), 0o755); err != nil {
		t.Fatalf("write script %s: %v", path, err)
	}
}

func w4FindOptionalFlag(t *testing.T, env *TestEnv, subcmd string, candidates ...string) (string, bool) {
	t.Helper()
	help := w4HelpText(t, env, subcmd)
	for _, c := range candidates {
		if w4HasFlag(help, c) {
			return c, true
		}
	}
	return "", false
}

func w4StatsNormalizeArgs(t *testing.T, env *TestEnv) []string {
	t.Helper()
	if f, ok := w4FindOptionalFlag(t, env, "stats", "--normalize"); ok {
		return []string{f}
	}
	return nil
}

func w4StatsMultiRepoArgs(t *testing.T, env *TestEnv, dirs []string) []string {
	t.Helper()
	help := w4HelpText(t, env, "stats")
	switch {
	case w4HasFlag(help, "--repos"):
		// Check if help line mentions comma or repeatable; try comma-joined first, or repeatable if needed.
		return []string{"--repos", strings.Join(dirs, ",")}
	case w4HasFlag(help, "--repo"):
		args := make([]string, 0, len(dirs)*2)
		for _, d := range dirs {
			args = append(args, "--repo", d)
		}
		return args
	default:
		t.Fatalf("DiscoverFlag(stats): neither --repos nor --repo found in stats --help:\n%s", help)
		return nil
	}
}

func w4RunMultiRepoStats(t *testing.T, env *TestEnv, dirs []string, extraArgs ...string) CmdResult {
	t.Helper()
	repoArgs := w4StatsMultiRepoArgs(t, env, dirs)
	args := append([]string{"stats"}, extraArgs...)
	args = append(args, repoArgs...)
	res := env.RunGitBy(dirs[0], nil, "", args...)
	// If --repos rejected comma-joined paths, retry as repeatable --repos <dir>.
	if res.ExitCode != 0 && len(repoArgs) >= 2 && repoArgs[0] == "--repos" && strings.Contains(repoArgs[1], ",") {
		var repArgs []string
		for _, d := range dirs {
			repArgs = append(repArgs, "--repos", d)
		}
		retry := append([]string{"stats"}, extraArgs...)
		retry = append(retry, repArgs...)
		res2 := env.RunGitBy(dirs[0], nil, "", retry...)
		if res2.ExitCode == 0 {
			return res2
		}
	}
	return res
}

func w4GenerateShieldsBadge(t *testing.T, env *TestEnv, workDir string, outPath string, extraArgs ...string) []byte {
	t.Helper()
	help := w4HelpText(t, env, "stats")

	candidates := []string{"--shields", "--shields-badge", "--shields-svg", "--compact-badge", "--badge-style", "--style"}
	if regexp.MustCompile(`(?i)(?:--format\s+shields|--format=shields|--format\b[^\n]*\bshields\b)`).MatchString(help) {
		candidates = append(candidates, "--format")
	}
	var flag string
	for _, c := range candidates {
		if w4HasFlag(help, c) {
			flag = c
			break
		}
	}
	if flag == "" {
		t.Fatalf("stats --help does not advertise a Shields badge flag (%v):\n%s", candidates, help)
	}

	var args []string
	var readFromFile bool
	var isShieldsBoolCapable bool

	switch flag {
	case "--badge-style", "--style":
		readFromFile = true
		args = append(args, "stats", "--badge", outPath, flag, "shields")
	case "--shields", "--shields-badge", "--shields-svg", "--compact-badge":
		isShieldsBoolCapable = true
		flagTokenRe := regexp.MustCompile(`(^|[\s,\[|(/])` + regexp.QuoteMeta(flag) + `([\s=,\]|)/:]|$)`)
		expectsPath := false
		for _, line := range strings.Split(NormalizeNewlines(help), "\n") {
			if flagTokenRe.MatchString(line) {
				low := strings.ToLower(line)
				if strings.Contains(low, "<") || strings.Contains(low, ".svg") || strings.Contains(low, "path") || strings.Contains(low, "file") || strings.Contains(line, flag+"=") {
					expectsPath = true
				}
				break
			}
		}
		readFromFile = true
		if expectsPath {
			args = append(args, "stats", flag, outPath)
		} else {
			args = append(args, "stats", "--badge", outPath, flag)
		}
	case "--format":
		args = append(args, "stats", "--format", "shields")
	default:
		t.Fatalf("unexpected shields flag %q", flag)
	}
	args = append(args, extraArgs...)

	res := env.RunGitBy(workDir, nil, "", args...)
	if res.ExitCode != 0 && readFromFile && isShieldsBoolCapable {
		// Retry flag alone in case it writes SVG directly to stdout and rejects --badge.
		fallbackArgs := append([]string{"stats", flag}, extraArgs...)
		res2 := env.RunGitBy(workDir, nil, "", fallbackArgs...)
		if res2.ExitCode == 0 && strings.Contains(res2.Stdout, "<svg") {
			return []byte(res2.Stdout)
		}
	}
	res.RequireSuccess(t, "git by "+strings.Join(args, " "))
	if readFromFile {
		if _, err := os.Stat(outPath); err == nil {
			b, err := os.ReadFile(outPath)
			if err != nil {
				t.Fatalf("read shields SVG %s: %v", outPath, err)
			}
			return b
		}
		if strings.Contains(res.Stdout, "<svg") {
			return []byte(res.Stdout)
		}
		t.Fatalf("shields badge file %s was not written and stdout has no <svg:\n%s", outPath, res.Combined())
	}
	return []byte(res.Stdout)
}

func w4AssertCompactShieldsSVG(t *testing.T, svgBytes []byte) {
	t.Helper()
	AssertValidXML(t, svgBytes)
	s := string(svgBytes)
	if !strings.Contains(s, "<svg") {
		t.Fatalf("expected <svg root element in Shields badge, got:\n%s", s)
	}
	// Shields.io compact badges have compact height (~20px, <= 32px) rather than full multi-line card (~200+ px).
	hRe := regexp.MustCompile(`height=["'](\d+(?:\.\d+)?)(?:px)?["']`)
	m := hRe.FindStringSubmatch(s)
	if len(m) < 2 {
		t.Errorf("Shields badge SVG missing explicit height attribute:\n%s", s)
		return
	}
	h, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		t.Errorf("invalid SVG height %q: %v", m[1], err)
		return
	}
	if h <= 0 || h > 40 {
		t.Errorf("expected compact Shields badge height (<=40px, typically 20px), got %.1f:\n%s", h, s)
	}
}

type w4StatsJSON struct {
	RepoName     string `json:"repo_name"`
	TotalCommits int    `json:"total_commits"`
	TotalLines   int    `json:"total_lines"`
	Human        struct {
		Commits   int `json:"commits"`
		Additions int `json:"additions"`
		Deletions int `json:"deletions"`
	} `json:"human"`
	AI struct {
		Commits   int `json:"commits"`
		Additions int `json:"additions"`
		Deletions int `json:"deletions"`
	} `json:"ai"`
	Implementers []w4ModelMetric `json:"implementers"`
	Planners     []w4ModelMetric `json:"planners"`
	Harnesses    []w4ModelMetric `json:"harnesses"`
	Tools        []w4ModelMetric `json:"tools"`
	Trends       []any           `json:"trends"`
	Repos        []any           `json:"repos"`
}

type w4ModelMetric struct {
	Model     string  `json:"model"`
	Commits   int     `json:"commits"`
	Percent   float64 `json:"percent"`
	Additions int     `json:"additions"`
	Deletions int     `json:"deletions"`
	Lines     int     `json:"lines"`
}

func w4FindMetric(items []w4ModelMetric, needle string) (w4ModelMetric, bool) {
	for _, it := range items {
		if it.Model == needle || strings.Contains(it.Model, needle) {
			return it, true
		}
	}
	return w4ModelMetric{}, false
}

func w4SliceStrings(m map[string]any, key string) []string {
	raw, ok := m[key]
	if !ok || raw == nil {
		return nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func w4RepoLines(out string) []string {
	norm := strings.TrimSpace(NormalizeNewlines(out))
	if norm == "" {
		return nil
	}
	return strings.Split(norm, "\n")
}

// --- Tier 3: 12 Pairwise Cross-Feature Combination Tests ---

func TestTier3_T3_01_SetUnsetStatusCommit(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("t3-01")
	repo.CommitHuman(t, "README.md", "# T3-01\n", "chore: initial commit")

	repo.MustGitBy(t, "set", "orch", "anthropic/claude-opus-5.5", "--harness", "pi@1.0.0")
	repo.MustGitBy(t, "set", "plan", "openai/gpt-6.2-astra")
	repo.MustGitBy(t, "set", "impl", "openai/gpt-6-astra", "--tool", "go-test")
	repo.MustGitBy(t, "set", "impl", "anthropic/claude-sonnet-5.5", "--tool", "golangci-lint")
	repo.MustGitBy(t, "set", "rev", "google/gemini-4-carbon")

	sess, exists := repo.ReadSession(t)
	if !exists {
		t.Fatalf("expected by-session.json after git by set")
	}
	if impls := w4SliceStrings(sess, "implementers"); len(impls) != 2 {
		t.Fatalf("expected 2 implementers in session, got %v", impls)
	}
	if tools := w4SliceStrings(sess, "tools"); len(tools) != 2 {
		t.Fatalf("expected 2 tools in session, got %v", tools)
	}

	// Unset reviewer and 1 tool.
	repo.MustGitBy(t, "unset", "rev")
	w4UnsetTool(t, repo, "golangci-lint")

	sessAfter, exists := repo.ReadSession(t)
	if !exists {
		t.Fatalf("expected by-session.json to remain after partial unset")
	}
	if rev, _ := sessAfter["reviewer"].(string); rev != "" {
		t.Errorf("expected reviewer cleared after 'unset rev', got %q", rev)
	}
	if tools := w4SliceStrings(sessAfter, "tools"); len(tools) != 1 || tools[0] != "go-test" {
		t.Errorf("expected only [go-test] remaining after unset, got %v", tools)
	}

	// Verify status preview matches updated state.
	statusOut := repo.MustGitBy(t, "status", "--no-color")
	if HasANSI(statusOut) {
		t.Errorf("status --no-color emitted ANSI escapes")
	}
	for _, want := range []string{
		"Alice Lovelace by gpt-6-astra & 1 more <alice@example.com>",
		"Assisted-by: pi:gpt-6-astra [go-test]",
		"X-Agent-Orchestrator: anthropic/claude-opus-5.5",
		"X-Agent-Planner: openai/gpt-6.2-astra",
		"X-Agent-Implementer: openai/gpt-6-astra, anthropic/claude-sonnet-5.5",
		"X-Agent-Harness: pi@1.0.0",
	} {
		if !strings.Contains(statusOut, want) {
			t.Errorf("status preview missing %q:\n%s", want, statusOut)
		}
	}
	for _, unwanted := range []string{"X-Agent-Reviewer", "golangci-lint", "gemini-4-carbon"} {
		if strings.Contains(statusOut, unwanted) {
			t.Errorf("status preview still contains unset field %q:\n%s", unwanted, statusOut)
		}
	}

	// Commit and verify by-session.json cleared + exact trailers written.
	repo.WriteFile(t, "feature.go", "package main\nfunc feat() {}\n")
	repo.MustGit(t, "add", "feature.go")
	repo.MustGitBy(t, "commit", "-m", "feat: pairwise relay")

	if _, stillExists := repo.ReadSession(t); stillExists {
		t.Errorf("expected by-session.json to be cleared after successful commit")
	}

	show := repo.CommitShow(t, "HEAD")
	if !w4HasHeader(show, "Author", "Alice Lovelace by gpt-6-astra & 1 more <alice@example.com>") {
		t.Errorf("HEAD commit missing expected Author header:\n%s", show)
	}
	if !w4HasHeader(show, "Commit", "Alice Lovelace <alice@example.com>") {
		t.Errorf("HEAD commit missing expected Commit header:\n%s", show)
	}
	for _, want := range []string{
		"Assisted-by: pi:gpt-6-astra [go-test]",
		"X-Agent-Orchestrator: anthropic/claude-opus-5.5",
		"X-Agent-Planner: openai/gpt-6.2-astra",
		"X-Agent-Implementer: openai/gpt-6-astra, anthropic/claude-sonnet-5.5",
		"X-Agent-Harness: pi@1.0.0",
	} {
		if !strings.Contains(show, want) {
			t.Errorf("HEAD commit missing %q:\n%s", want, show)
		}
	}
	for _, forbidden := range []string{"X-Agent-Reviewer", "golangci-lint", "Co-authored-by", "Signed-off-by"} {
		if strings.Contains(show, forbidden) {
			t.Errorf("HEAD commit contains forbidden/unset trailer %q:\n%s", forbidden, show)
		}
	}
}

func TestTier3_T3_02_TrailersOnlyAndBlame(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("t3-02")
	repo.CommitHuman(t, "main.go", "package main\nfunc humanLine() {}\n", "chore: human base")

	// Commit 1: --trailers-only
	repo.MustGitBy(t, "set", "impl", "anthropic/claude-sonnet-5.5", "--harness", "claude-code@1.0.0")
	repo.WriteFile(t, "main.go", "package main\nfunc humanLine() {}\nfunc aiOneLine() {}\n")
	repo.MustGit(t, "add", "main.go")
	repo.MustGitBy(t, "commit", "--trailers-only", "-m", "feat: ai one trailers-only")

	author1 := strings.TrimSpace(repo.MustGit(t, "log", "-1", "--format=%an|%ae"))
	if author1 != "Alice Lovelace|alice@example.com" {
		t.Fatalf("--trailers-only mutated git Author: got %q", author1)
	}
	show1 := repo.CommitShow(t, "HEAD")
	if !strings.Contains(show1, "Assisted-by: claude-code:claude-sonnet-5.5") ||
		!strings.Contains(show1, "X-Agent-Implementer: anthropic/claude-sonnet-5.5") {
		t.Fatalf("--trailers-only missing canonical trailers:\n%s", show1)
	}

	// Commit 2: git config by.author off
	repo.MustGit(t, "config", "by.author", "off")
	repo.MustGitBy(t, "set", "impl", "openai/gpt-6-astra", "--harness", "pi@1.0.0")
	repo.WriteFile(t, "main.go", "package main\nfunc humanLine() {}\nfunc aiOneLine() {}\nfunc aiTwoLine() {}\n")
	repo.MustGit(t, "add", "main.go")
	repo.MustGitBy(t, "commit", "-m", "feat: ai two by.author off")

	author2 := strings.TrimSpace(repo.MustGit(t, "log", "-1", "--format=%an|%ae"))
	if author2 != "Alice Lovelace|alice@example.com" {
		t.Fatalf("by.author off mutated git Author: got %q", author2)
	}

	// Verify git by blame still attributes AI lines to models via trailers despite untouched human Author.
	blameOut := repo.MustGitBy(t, "blame", "--no-color", "main.go")
	if HasANSI(blameOut) {
		t.Errorf("blame --no-color emitted ANSI escapes")
	}
	lines := w4RepoLines(blameOut)
	findLine := func(code string) string {
		for _, l := range lines {
			if strings.Contains(l, code) {
				return l
			}
		}
		t.Fatalf("blame output missing source line %q:\n%s", code, blameOut)
		return ""
	}

	humanBlame := findLine("func humanLine()")
	if !strings.Contains(humanBlame, "Alice") ||
		strings.Contains(humanBlame, "claude-sonnet-5.5") ||
		strings.Contains(humanBlame, "gpt-6-astra") {
		t.Errorf("human line misattributed in blame: %q", humanBlame)
	}

	aiOneBlame := findLine("func aiOneLine()")
	if !strings.Contains(aiOneBlame, "claude-sonnet-5.5") {
		t.Errorf("line committed with --trailers-only not attributed to claude-sonnet-5.5: %q", aiOneBlame)
	}

	aiTwoBlame := findLine("func aiTwoLine()")
	if !strings.Contains(aiTwoBlame, "gpt-6-astra") {
		t.Errorf("line committed with by.author off not attributed to gpt-6-astra: %q", aiTwoBlame)
	}
}

func TestTier3_T3_03_ByAuthorOffAmendAndClearTrailers(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("t3-03")
	repo.CommitHuman(t, "init.txt", "init\n", "chore: init")
	repo.MustGit(t, "config", "by.author", "off")

	repo.WriteFile(t, "app.go", "package app\n")
	repo.MustGit(t, "add", "app.go")
	repo.MustGitBy(t, "commit", "--impl", "openai/gpt-6-astra", "--harness", "pi@1.0.0", "-m", "feat: initial ai")

	if got := strings.TrimSpace(repo.MustGit(t, "log", "-1", "--format=%an")); got != "Alice Lovelace" {
		t.Fatalf("expected untouched author with by.author off, got %q", got)
	}

	// Amend adding reviewer while by.author off stays active.
	repo.MustGitBy(t, "commit", "--impl", "openai/gpt-6-astra", "--rev", "google/gemini-4-carbon", "--harness", "pi@1.0.0", "--amend", "--no-edit")
	showAmended := repo.CommitShow(t, "HEAD")
	if !w4HasHeader(showAmended, "Author", "Alice Lovelace <alice@example.com>") {
		t.Errorf("amend altered untouched Author:\n%s", showAmended)
	}
	if !strings.Contains(showAmended, "X-Agent-Reviewer: google/gemini-4-carbon") {
		t.Errorf("amend failed to add reviewer trailer:\n%s", showAmended)
	}
	if count := strings.Count(showAmended, "X-Agent-Implementer:"); count != 1 {
		t.Errorf("expected exactly 1 X-Agent-Implementer trailer after amend, got %d:\n%s", count, showAmended)
	}

	// Clear managed trailers cleanly.
	repo.MustGitBy(t, "commit", "--clear-trailers", "--amend", "--no-edit")
	showCleared := repo.CommitShow(t, "HEAD")
	if !w4HasHeader(showCleared, "Author", "Alice Lovelace <alice@example.com>") {
		t.Errorf("--clear-trailers altered human Author:\n%s", showCleared)
	}
	for _, key := range []string{
		"Assisted-by:",
		"X-Agent-Implementer:",
		"X-Agent-Reviewer:",
		"X-Agent-Harness:",
	} {
		if strings.Contains(showCleared, key) {
			t.Errorf("--clear-trailers left managed trailer %q behind:\n%s", key, showCleared)
		}
	}
}

func TestTier3_T3_04_CommitCheckAndLog(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("t3-04")
	humanSHA := repo.CommitHuman(t, "base.txt", "base\n", "chore: human base")

	repo.WriteFile(t, "a.go", "package a\n")
	repo.MustGit(t, "add", "a.go")
	repo.MustGitBy(t, "commit", "--impl", "anthropic/claude-sonnet-5.5", "--harness", "claude-code@1.0.0", "--tool", "go-test", "-m", "feat: compliant full")
	compliant1 := repo.HeadSHA(t)

	repo.WriteFile(t, "b.ts", "export const b = 1;\n")
	repo.MustGit(t, "add", "b.ts")
	repo.MustGitBy(t, "commit", "--trailers-only", "--impl", "openai/gpt-6-astra", "--harness", "pi@1.0.0", "--tool", "vitest", "-m", "feat: compliant trailers-only")
	compliant2 := repo.HeadSHA(t)

	badSHA := repo.CommitDated(
		t,
		"bad.txt",
		"bad\n",
		"feat: bad bot coauthor",
		"Alice Lovelace",
		"alice@example.com",
		"",
		"Co-authored-by: Claude <noreply@anthropic.com>",
	)

	// Compliant sub-range must pass.
	repo.MustGitBy(t, "check", humanSHA+".."+compliant2)

	// Full range including badSHA must fail and report ONLY badSHA.
	checkFail := repo.GitBy("check", humanSHA+".."+badSHA)
	checkFail.RequireFailure(t, "git by check catching bad Co-authored-by commit")
	checkOut := checkFail.Combined()
	if !strings.Contains(checkOut, badSHA[:7]) {
		t.Errorf("check failure output did not identify bad commit SHA %s:\n%s", badSHA[:7], checkOut)
	}
	if strings.Contains(checkOut, compliant1[:7]) || strings.Contains(checkOut, compliant2[:7]) {
		t.Errorf("check output falsely flagged compliant commits (%s / %s):\n%s", compliant1[:7], compliant2[:7], checkOut)
	}

	// Verify git by log filters against mixed commits.
	aiLog := repo.MustGitBy(t, "log", "--ai", "--oneline")
	if !strings.Contains(aiLog, compliant1[:7]) || !strings.Contains(aiLog, compliant2[:7]) {
		t.Errorf("log --ai missing compliant AI commits:\n%s", aiLog)
	}
	if strings.Contains(aiLog, humanSHA[:7]) {
		t.Errorf("log --ai included human base commit %s:\n%s", humanSHA[:7], aiLog)
	}

	toolLog := repo.MustGitBy(t, "log", "--tool", "go-test", "--oneline")
	if !strings.Contains(toolLog, compliant1[:7]) || strings.Contains(toolLog, compliant2[:7]) {
		t.Errorf("log --tool go-test mismatch (want only %s):\n%s", compliant1[:7], toolLog)
	}

	harnessLog := repo.MustGitBy(t, "log", "--harness", "pi", "--oneline")
	if !strings.Contains(harnessLog, compliant2[:7]) || strings.Contains(harnessLog, compliant1[:7]) {
		t.Errorf("log --harness pi mismatch (want only %s):\n%s", compliant2[:7], harnessLog)
	}
}

func TestTier3_T3_05_HookNativeCommitCheckDoctor(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("t3-05")
	repo.CommitHuman(t, "README.md", "# Hook test\n", "chore: init")

	repo.MustGitBy(t, "hook", "install")
	repo.MustGitBy(t, "set", "impl", "openai/gpt-6-astra", "--harness", "pi@1.0.0", "--tool", "go-test")

	repo.WriteFile(t, "svc.go", "package svc\n")
	repo.MustGit(t, "add", "svc.go")
	// Plain git commit triggers prepare-commit-msg and post-commit hooks.
	repo.MustGit(t, "commit", "-m", "feat: committed via plain git commit")

	if _, exists := repo.ReadSession(t); exists {
		t.Errorf("expected post-commit hook to clear by-session.json")
	}

	show := repo.CommitShow(t, "HEAD")
	for _, want := range []string{
		"Assisted-by: pi:gpt-6-astra [go-test]",
		"X-Agent-Implementer: openai/gpt-6-astra",
		"X-Agent-Harness: pi@1.0.0",
	} {
		if !strings.Contains(show, want) {
			t.Errorf("hook-injected commit missing %q:\n%s", want, show)
		}
	}

	repo.MustGitBy(t, "check", "HEAD~1..HEAD")

	doc := repo.MustGitBy(t, "doctor", "--no-color")
	if HasANSI(doc) {
		t.Errorf("doctor --no-color emitted ANSI escapes")
	}
	lowerDoc := strings.ToLower(doc)
	for _, kw := range []string{"path", "hook", "session"} {
		if !strings.Contains(lowerDoc, kw) {
			t.Errorf("doctor output missing %q diagnostic section:\n%s", kw, doc)
		}
	}
}

func TestTier3_T3_06_SetupNativeHooksDoctorDriftUpgrade(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("t3-06")
	repo.CommitHuman(t, "README.md", "# T3-06\n", "chore: init")

	hookFlag := discoverSetupHooksFlag(t, env)
	repo.MustGitBy(t, "setup", "--project", "--agent", "claude", hookFlag, "--yes")

	claudeMD := repo.ReadFile(t, "CLAUDE.md")
	if !w4StartMarkerRe.MatchString(claudeMD) || !w4EndMarkerRe.MatchString(claudeMD) || !w4VersionMarkerRe.MatchString(claudeMD) {
		t.Fatalf("CLAUDE.md missing versioned managed block:\n%s", claudeMD)
	}
	settingsBytes := []byte(repo.ReadFile(t, ".claude/settings.json"))
	cmds := w4ExtractHookCommands(t, settingsBytes)
	_ = w4PickGitByHookCommand(t, cmds, ".claude/settings.json")

	sanitizeDoctorOut := func(raw string) string {
		cleaned := raw
		for _, p := range []string{env.Root, filepath.ToSlash(env.Root)} {
			if p == "" {
				continue
			}
			re := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(p))
			cleaned = re.ReplaceAllString(cleaned, "<TEMP_ROOT>")
		}
		return cleaned
	}
	findClaudeRuleLine := func(out string) string {
		for _, line := range strings.Split(NormalizeNewlines(out), "\n") {
			if strings.Contains(line, "CLAUDE.md") {
				return line
			}
		}
		return ""
	}
	driftWordRe := regexp.MustCompile(`(?i)\b(?:drift(?:ed|ing)?|outdated)\b`)

	docClean := repo.MustGitBy(t, "doctor", "--no-color")
	if driftWordRe.MatchString(sanitizeDoctorOut(docClean)) {
		t.Errorf("doctor reported unexpected drift on fresh setup:\n%s", docClean)
	}
	if claudeLine := findClaudeRuleLine(docClean); claudeLine == "" || !strings.Contains(claudeLine, "[OK]") || !strings.Contains(strings.ToLower(claudeLine), "current") {
		t.Errorf("doctor fresh setup CLAUDE.md diagnostic not OK/current (got %q):\n%s", claudeLine, docClean)
	}
	if !strings.Contains(docClean, "All health checks passed") {
		t.Errorf("doctor fresh setup did not report all health checks passed:\n%s", docClean)
	}

	// Introduce manual drift inside managed block of CLAUDE.md.
	drifted := strings.Replace(claudeMD, "## Git Commit Provenance", "## Drifted Provenance Rule", 1)
	if drifted == claudeMD {
		t.Fatalf("failed to mutate CLAUDE.md managed block for drift test")
	}
	repo.WriteFile(t, "CLAUDE.md", drifted)

	docDrifted := repo.GitBy("doctor", "--no-color")
	sanitizedDrift := strings.ToLower(sanitizeDoctorOut(docDrifted.Combined()))
	if !strings.Contains(sanitizedDrift, "drift") && !strings.Contains(sanitizedDrift, "diff") && !strings.Contains(sanitizedDrift, "modified") && !strings.Contains(sanitizedDrift, "outdated") {
		t.Errorf("doctor failed to flag drifted CLAUDE.md rule block:\n%s", docDrifted.Combined())
	}
	if claudeLine := findClaudeRuleLine(docDrifted.Combined()); claudeLine == "" || !strings.Contains(strings.ToLower(claudeLine), "drift") || !strings.Contains(claudeLine, "[WARN]") {
		t.Errorf("doctor failed to flag CLAUDE.md line as [WARN] drifted (got %q):\n%s", claudeLine, docDrifted.Combined())
	}

	// Re-run setup to repair rule block idempotently while keeping native hooks intact.
	repo.MustGitBy(t, "setup", "--project", "--agent", "claude", hookFlag, "--yes")
	repaired := repo.ReadFile(t, "CLAUDE.md")
	if repaired != claudeMD {
		t.Errorf("re-running setup did not restore pristine CLAUDE.md:\nwant:\n%s\ngot:\n%s", claudeMD, repaired)
	}

	settingsAfterBytes := []byte(repo.ReadFile(t, ".claude/settings.json"))
	cmdsAfter := w4ExtractHookCommands(t, settingsAfterBytes)
	if len(cmdsAfter) != len(cmds) {
		t.Errorf("setup re-run duplicated or removed native hook commands: before=%v after=%v", cmds, cmdsAfter)
	}

	docRepaired := repo.MustGitBy(t, "doctor", "--no-color")
	if driftWordRe.MatchString(sanitizeDoctorOut(docRepaired)) {
		t.Errorf("doctor still reported drift after setup repair:\n%s", docRepaired)
	}
	if claudeLine := findClaudeRuleLine(docRepaired); claudeLine == "" || !strings.Contains(claudeLine, "[OK]") || !strings.Contains(strings.ToLower(claudeLine), "current") {
		t.Errorf("doctor repaired CLAUDE.md diagnostic not OK/current (got %q):\n%s", claudeLine, docRepaired)
	}
	if !strings.Contains(docRepaired, "All health checks passed") {
		t.Errorf("doctor repaired output did not report all health checks passed:\n%s", docRepaired)
	}
}

func TestTier3_T3_07_SetupHarnessHookCommitStats(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("t3-07")
	repo.CommitHuman(t, "README.md", "# T3-07\n", "chore: init")

	hookFlag := discoverSetupHooksFlag(t, env)
	repo.MustGitBy(t, "setup", "--project", "--agent", "claude", hookFlag, "--yes")

	settingsBytes := []byte(repo.ReadFile(t, ".claude/settings.json"))
	hookCmd := w4PickGitByHookCommand(t, w4ExtractHookCommands(t, settingsBytes), ".claude/settings.json")

	payload := `{"session_id":"sess-t3-07","hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"git commit -m \"feat: deterministic hook\""},"model":"anthropic/claude-sonnet-5.5"}`
	hookEnv := map[string]string{
		"ANTHROPIC_MODEL": "anthropic/claude-sonnet-5.5",
		"CLAUDE_MODEL":    "anthropic/claude-sonnet-5.5",
	}
	hookRes := w4RunExtractedHook(t, repo, hookEnv, payload, hookCmd)
	assertHookIntercepted(t, "T3-07 Claude PreToolUse hook on plain git commit", hookRes)

	sess, exists := repo.ReadSession(t)
	if !exists {
		t.Fatalf("expected harness-hook to populate by-session.json")
	}
	harnessVal, _ := sess["harness"].(string)
	if !strings.Contains(strings.ToLower(harnessVal), "claude") {
		t.Errorf("expected claude harness in by-session.json, got %v", sess)
	}
	impls := w4SliceStrings(sess, "implementers")
	if len(impls) == 0 {
		t.Errorf("expected harness-hook to record implementer model from runtime env/payload, got session=%v", sess)
	}

	repo.WriteFile(t, "hooked.go", "package hooked\nfunc Run() {}\n")
	repo.MustGit(t, "add", "hooked.go")
	repo.MustGitBy(t, "commit", "-m", "feat: via harness-hook")

	statsOut := repo.MustGitBy(t, "stats", "--json")
	var rep w4StatsJSON
	AssertValidJSON(t, []byte(statsOut), &rep)
	if rep.AI.Commits != 1 {
		t.Errorf("expected ai.commits=1 in stats, got %d (%s)", rep.AI.Commits, statsOut)
	}
	if _, ok := w4FindMetric(rep.Harnesses, "claude"); !ok {
		t.Errorf("expected claude harness in stats.harnesses, got %+v", rep.Harnesses)
	}
	if _, ok := w4FindMetric(rep.Implementers, "claude-sonnet-5.5"); !ok {
		t.Errorf("expected claude-sonnet-5.5 in stats.implementers, got %+v", rep.Implementers)
	}
}

func TestTier3_T3_08_MonorepoBlameLogStatsPath(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("t3-08")
	repo.CommitHuman(t, "README.md", "# Monorepo\n", "chore: root")

	repo.WriteFile(t, "svc-a/handler.go", "package svca\nfunc A() int {\n\treturn 1\n}\n")
	repo.MustGit(t, "add", "svc-a/handler.go")
	repo.MustGitBy(t, "commit", "--impl", "anthropic/claude-sonnet-5.5", "--harness", "claude-code@1.0.0", "--tool", "go-test", "-m", "feat(svc-a): handler")
	shaA := repo.HeadSHA(t)

	repo.WriteFile(t, "svc-b/index.ts", "export const b1 = 1;\nexport const b2 = 2;\nexport const b3 = 3;\nexport const b4 = 4;\nexport const b5 = 5;\n")
	repo.MustGit(t, "add", "svc-b/index.ts")
	repo.MustGitBy(t, "commit", "--impl", "openai/gpt-6-astra", "--harness", "cursor@1.0.0", "--tool", "vitest", "-m", "feat(svc-b): index")
	shaB := repo.HeadSHA(t)

	humanA := repo.CommitHuman(t, "svc-a/handler.go", "package svca\nfunc A() int {\n\treturn 1\n}\nfunc HumanA() {}\n", "fix(svc-a): human helper")

	statsJSON := repo.MustGitBy(t, "stats", "--path", "svc-a", "--json")
	var rep w4StatsJSON
	AssertValidJSON(t, []byte(statsJSON), &rep)
	if rep.TotalCommits != 2 || rep.AI.Commits != 1 || rep.Human.Commits != 1 {
		t.Errorf("stats --path svc-a unexpected counts: total=%d ai=%d human=%d\n%s",
			rep.TotalCommits, rep.AI.Commits, rep.Human.Commits, statsJSON)
	}
	if _, ok := w4FindMetric(rep.Implementers, "claude-sonnet-5.5"); !ok {
		t.Errorf("stats --path svc-a missing claude-sonnet-5.5: %+v", rep.Implementers)
	}
	if _, bad := w4FindMetric(rep.Implementers, "gpt-6-astra"); bad {
		t.Errorf("stats --path svc-a leaked svc-b model gpt-6-astra: %+v", rep.Implementers)
	}
	if _, ok := w4FindMetric(rep.Tools, "go-test"); !ok {
		t.Errorf("stats --path svc-a missing tool go-test: %+v", rep.Tools)
	}
	if _, bad := w4FindMetric(rep.Tools, "vitest"); bad {
		t.Errorf("stats --path svc-a leaked svc-b tool vitest: %+v", rep.Tools)
	}

	logOut := repo.MustGitBy(t, "log", "--ai", "--oneline", "--", "svc-a")
	if !strings.Contains(logOut, shaA[:7]) {
		t.Errorf("log --ai -- svc-a missing %s:\n%s", shaA[:7], logOut)
	}
	if strings.Contains(logOut, shaB[:7]) || strings.Contains(logOut, humanA[:7]) {
		t.Errorf("log --ai -- svc-a included out-of-scope commit:\n%s", logOut)
	}

	blameOut := repo.MustGitBy(t, "blame", "--no-color", "svc-a/handler.go")
	lines := w4RepoLines(blameOut)
	var sawAI, sawHuman bool
	for _, l := range lines {
		if strings.Contains(l, "gpt-6-astra") {
			t.Errorf("svc-a/handler.go blame unexpectedly mentions svc-b model: %q", l)
		}
		if strings.Contains(l, "func A()") && strings.Contains(l, "claude-sonnet-5.5") {
			sawAI = true
		}
		if strings.Contains(l, "func HumanA()") && strings.Contains(l, "Alice") && !strings.Contains(l, "claude-sonnet-5.5") {
			sawHuman = true
		}
	}
	if !sawAI || !sawHuman {
		t.Errorf("blame svc-a/handler.go attribution incomplete (sawAI=%v sawHuman=%v):\n%s", sawAI, sawHuman, blameOut)
	}
}

func TestTier3_T3_09_StatsRangeUntilAuthorToolsNormalization(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("t3-09")

	// Commit 1 (pre-tag)
	repo.CommitDated(t, "base.go", "package base\n", "chore: pre-tag", "Alice Lovelace", "alice@example.com", "2026-01-10T10:00:00Z")
	repo.MustGit(t, "tag", "-a", "v0.1.0", "-m", "v0.1.0")

	// Commit 2 (Alice, pi@1.0.0, openai/gpt-6-astra, 4 lines)
	repo.CommitDated(
		t,
		"a.go",
		"package a\nvar a1 = 1\nvar a2 = 2\nvar a3 = 3\n",
		"feat: a",
		"Alice Lovelace by gpt-6-astra",
		"alice@example.com",
		"2026-02-01T10:00:00Z",
		"Assisted-by: pi:gpt-6-astra [go-test]",
		"X-Agent-Implementer: openai/gpt-6-astra",
		"X-Agent-Harness: pi@1.0.0",
	)

	// Commit 3 (Alice, pi@2.0.0, Assisted-by-only gpt-6-astra, 6 lines)
	repo.CommitDated(
		t,
		"b.go",
		"package b\nvar b1 = 1\nvar b2 = 2\nvar b3 = 3\nvar b4 = 4\nvar b5 = 5\n",
		"feat: b",
		"Alice Lovelace",
		"alice@example.com",
		"2026-02-10T10:00:00Z",
		"Assisted-by: pi:gpt-6-astra [go-test] [golangci-lint]",
		"X-Agent-Harness: pi@2.0.0",
	)

	// Commit 4 (Bob, excluded by --author Alice)
	repo.CommitDated(
		t,
		"c.go",
		"package c\nvar c1 = 1\nvar c2 = 2\nvar c3 = 3\nvar c4 = 4\n",
		"feat: bob",
		"Bob Builder by claude-sonnet-5.5",
		"bob@example.com",
		"2026-02-15T10:00:00Z",
		"Assisted-by: claude-code:claude-sonnet-5.5 [vitest]",
		"X-Agent-Implementer: anthropic/claude-sonnet-5.5",
		"X-Agent-Harness: claude-code@1.0.0",
	)

	// Commit 5 (Alice, after --until 2026-03-01)
	repo.CommitDated(
		t,
		"d.go",
		"package d\nvar d1 = 1\nvar d2 = 2\n",
		"feat: future",
		"Alice Lovelace by gpt-6-astra",
		"alice@example.com",
		"2026-03-20T10:00:00Z",
		"Assisted-by: pi:gpt-6-astra [go-test]",
		"X-Agent-Implementer: openai/gpt-6-astra",
		"X-Agent-Harness: pi@2.0.0",
	)

	args := []string{"stats", "v0.1.0..HEAD", "--until", "2026-03-01", "--author", "Alice", "--json"}
	args = append(args, w4StatsNormalizeArgs(t, env)...)
	statsJSON := repo.MustGitBy(t, args...)

	var rep w4StatsJSON
	AssertValidJSON(t, []byte(statsJSON), &rep)
	if rep.TotalCommits != 2 || rep.TotalLines != 10 {
		t.Fatalf("filtered stats mismatch: want TotalCommits=2 TotalLines=10, got commits=%d lines=%d\n%s",
			rep.TotalCommits, rep.TotalLines, statsJSON)
	}

	piHarness, ok := w4FindMetric(rep.Harnesses, "pi")
	if !ok || piHarness.Commits != 2 {
		t.Errorf("expected normalized harness 'pi' with 2 commits, got %+v", rep.Harnesses)
	}

	gptImpl, ok := w4FindMetric(rep.Implementers, "gpt-6-astra")
	if !ok || gptImpl.Commits != 2 {
		t.Errorf("expected normalized implementer gpt-6-astra with 2 commits, got %+v", rep.Implementers)
	}
	loc := gptImpl.Lines
	if loc == 0 {
		loc = gptImpl.Additions + gptImpl.Deletions
	}
	if loc != 10 {
		t.Errorf("expected normalized gpt-6-astra LOC=10, got %+v", gptImpl)
	}

	goTestTool, ok := w4FindMetric(rep.Tools, "go-test")
	if !ok || goTestTool.Commits != 2 {
		t.Errorf("expected tool go-test count=2, got %+v", rep.Tools)
	}
	lintTool, ok := w4FindMetric(rep.Tools, "golangci-lint")
	if !ok || lintTool.Commits != 1 {
		t.Errorf("expected tool golangci-lint count=1, got %+v", rep.Tools)
	}
	if _, bad := w4FindMetric(rep.Tools, "vitest"); bad {
		t.Errorf("unexpected Bob tool vitest in Alice-filtered stats: %+v", rep.Tools)
	}
}

func TestTier3_T3_10_StatsTrendsMultiRepoMarkdownSVGShields(t *testing.T) {
	env := NewTestEnv(t)
	repoA := env.InitRepo("repo-a")
	repoB := env.InitRepo("repo-b")

	// Repo A across 3 weeks
	repoA.CommitDated(t, "a1.go", "package a\nvar x = 1\n", "chore: a1", "Alice Lovelace", "alice@example.com", "2026-02-02T10:00:00Z")
	repoA.CommitDated(t, "a2.go", "package a\nvar y = 2\nvar z = 3\n", "feat: a2", "Alice Lovelace by gpt-6-astra", "alice@example.com", "2026-02-09T10:00:00Z",
		"Assisted-by: pi:gpt-6-astra [go-test]", "X-Agent-Implementer: openai/gpt-6-astra", "X-Agent-Harness: pi@1.0.0")
	repoA.CommitDated(t, "a3.go", "package a\nvar w = 4\n", "feat: a3", "Alice Lovelace by gpt-6-astra", "alice@example.com", "2026-02-16T10:00:00Z",
		"Assisted-by: pi:gpt-6-astra [go-test]", "X-Agent-Implementer: openai/gpt-6-astra", "X-Agent-Harness: pi@1.0.0")

	// Repo B across 2 weeks
	repoB.CommitDated(t, "b1.ts", "export const b1 = 1;\n", "chore: b1", "Alice Lovelace", "alice@example.com", "2026-02-05T10:00:00Z")
	repoB.CommitDated(t, "b2.ts", "export const b2 = 2;\nexport const b3 = 3;\n", "feat: b2", "Alice Lovelace by claude-sonnet-5.5", "alice@example.com", "2026-02-18T10:00:00Z",
		"Assisted-by: cursor:claude-sonnet-5.5 [vitest]", "X-Agent-Implementer: anthropic/claude-sonnet-5.5", "X-Agent-Harness: cursor@1.0.0")

	trendFlag := env.DiscoverFlag(t, "stats", "--trend", "--trends")
	dirs := []string{repoA.Dir, repoB.Dir}

	// 1) Multi-repo JSON + trends
	jsonRes := w4RunMultiRepoStats(t, env, dirs, trendFlag, "week", "--json")
	jsonRes.RequireSuccess(t, "multi-repo stats --json")
	var rep w4StatsJSON
	AssertValidJSON(t, []byte(jsonRes.Stdout), &rep)
	if rep.TotalCommits != 5 || rep.AI.Commits != 3 || rep.Human.Commits != 2 {
		t.Errorf("multi-repo totals mismatch: total=%d ai=%d human=%d\n%s",
			rep.TotalCommits, rep.AI.Commits, rep.Human.Commits, jsonRes.Stdout)
	}
	if len(rep.Trends) < 2 {
		t.Errorf("expected >=2 trend buckets across multi-week history, got %d", len(rep.Trends))
	}
	if _, ok := w4FindMetric(rep.Tools, "go-test"); !ok {
		t.Errorf("multi-repo stats missing go-test: %+v", rep.Tools)
	}
	if _, ok := w4FindMetric(rep.Tools, "vitest"); !ok {
		t.Errorf("multi-repo stats missing vitest: %+v", rep.Tools)
	}

	// 2) Multi-repo terminal sparkline
	termRes := w4RunMultiRepoStats(t, env, dirs, trendFlag, "week", "--no-color")
	termRes.RequireSuccess(t, "multi-repo stats terminal")
	if !ContainsSparkline(termRes.Stdout) {
		t.Errorf("multi-repo terminal trend output missing Unicode sparkline:\n%s", termRes.Stdout)
	}

	// 3) Multi-repo Markdown (--format md)
	mdRes := w4RunMultiRepoStats(t, env, dirs, trendFlag, "week", "--format", "md")
	mdRes.RequireSuccess(t, "multi-repo stats --format md")
	if HasANSI(mdRes.Stdout) {
		t.Errorf("multi-repo --format md emitted ANSI escapes")
	}
	if !strings.Contains(mdRes.Stdout, "|") || !strings.Contains(mdRes.Stdout, "#") {
		t.Errorf("multi-repo --format md missing expected Markdown headings/tables:\n%s", mdRes.Stdout)
	}

	// 4) Multi-repo full SVG card (--badge)
	cardPath := filepath.Join(env.Root, "multi-card.svg")
	cardRes := w4RunMultiRepoStats(t, env, dirs, trendFlag, "week", "--badge", cardPath)
	cardRes.RequireSuccess(t, "multi-repo stats --badge")
	cardBytes, err := os.ReadFile(cardPath)
	if err != nil {
		t.Fatalf("read card SVG %s: %v", cardPath, err)
	}
	AssertValidXML(t, cardBytes)
	if !strings.Contains(string(cardBytes), "<svg") {
		t.Errorf("card SVG missing <svg element")
	}

	// 5) Compact Shields.io badge
	shieldsPath := filepath.Join(env.Root, "shields.svg")
	repoArgs := w4StatsMultiRepoArgs(t, env, dirs)
	shieldsBytes := w4GenerateShieldsBadge(t, env, repoA.Dir, shieldsPath, repoArgs...)
	w4AssertCompactShieldsSVG(t, shieldsBytes)
}

func TestTier3_T3_11_WorktreeParallelIsolation(t *testing.T) {
	env := NewTestEnv(t)
	mainRepo := env.InitRepo("main-repo")
	mainRepo.CommitHuman(t, "README.md", "# Worktrees\n", "chore: root")

	wt2 := mainRepo.AddWorktree(t, "wt-2", "feat/wt2")
	if mainRepo.SessionPath(t) == wt2.SessionPath(t) {
		t.Fatalf("main and linked worktree share the same SessionPath: %s", mainRepo.SessionPath(t))
	}

	// Stage distinct sessions in each worktree.
	mainRepo.MustGitBy(t, "set", "plan", "openai/gpt-6.2-astra")
	mainRepo.MustGitBy(t, "set", "impl", "openai/gpt-6-astra", "--harness", "pi@1.0.0")

	wt2.MustGitBy(t, "set", "impl", "anthropic/claude-sonnet-5.5", "--harness", "claude-code@1.0.0", "--tool", "go-test")
	wt2.MustGitBy(t, "set", "rev", "google/gemini-4-carbon")

	// Unsetting in wt2 must not touch mainRepo.
	wt2.MustGitBy(t, "unset", "rev")
	mainSess, ok := mainRepo.ReadSession(t)
	if !ok || mainSess["planner"] != "openai/gpt-6.2-astra" {
		t.Fatalf("wt2 unset affected main session: %v (exists=%v)", mainSess, ok)
	}
	wt2Sess, ok := wt2.ReadSession(t)
	if !ok {
		t.Fatalf("expected wt2 session to exist")
	}
	if rev, _ := wt2Sess["reviewer"].(string); rev != "" {
		t.Errorf("expected wt2 reviewer cleared, got %q", rev)
	}

	// Doctor in each worktree reports only its own staged session.
	docMain := mainRepo.MustGitBy(t, "doctor", "--no-color")
	if !strings.Contains(docMain, "gpt-6-astra") || strings.Contains(docMain, "claude-sonnet-5.5") {
		t.Errorf("main doctor output leaked or missed session state:\n%s", docMain)
	}
	docWT2 := wt2.MustGitBy(t, "doctor", "--no-color")
	if !strings.Contains(docWT2, "claude-sonnet-5.5") || strings.Contains(docWT2, "gpt-6-astra") {
		t.Errorf("wt2 doctor output leaked or missed session state:\n%s", docWT2)
	}

	// Committing in wt2 clears only wt2's session.
	wt2.WriteFile(t, "wt2.go", "package wt2\n")
	wt2.MustGit(t, "add", "wt2.go")
	wt2.MustGitBy(t, "commit", "-m", "feat: wt2 isolated")

	if _, exists := wt2.ReadSession(t); exists {
		t.Errorf("expected wt2 session cleared after commit")
	}
	mainSessAfter, ok := mainRepo.ReadSession(t)
	if !ok || mainSessAfter["planner"] != "openai/gpt-6.2-astra" {
		t.Errorf("committing wt2 mutated or cleared main session: %v (exists=%v)", mainSessAfter, ok)
	}
}

func TestTier3_T3_12_CompletionNoColorHelpConsistency(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("t3-12")
	repo.CommitHuman(t, "base.go", "package main\n", "chore: base")
	repo.WriteFile(t, "ai.go", "package main\nfunc AI() {}\n")
	repo.MustGit(t, "add", "ai.go")
	repo.MustGitBy(t, "commit", "--impl", "openai/gpt-6-astra", "--harness", "pi@1.0.0", "-m", "feat: ai")

	// 1) Help lists all commands and excludes mcp.
	helpOut := env.RunGitBy(repo.Dir, nil, "", "help")
	helpOut.RequireSuccess(t, "git by help")
	if strings.Contains(strings.ToLower(helpOut.Combined()), "mcp") {
		t.Errorf("git by help contains forbidden 'mcp':\n%s", helpOut.Combined())
	}

	requiredCommands := []string{
		"set", "unset", "status", "clear", "commit",
		"hook", "setup", "stats", "blame", "log",
		"check", "doctor", "completion",
	}
	for _, cmdName := range requiredCommands {
		if !regexp.MustCompile(`\b` + regexp.QuoteMeta(cmdName) + `\b`).MatchString(helpOut.Stdout) {
			t.Errorf("git by help missing subcommand %q:\n%s", cmdName, helpOut.Stdout)
		}
	}

	// 2) Completion scripts for all 4 shells include all subcommands & idioms, and exclude mcp.
	shellExpect := map[string]string{
		"bash":       "COMPREPLY",
		"zsh":        "#compdef",
		"fish":       "complete -c",
		"powershell": "Register-ArgumentCompleter",
	}
	for shell, idiom := range shellExpect {
		compRes := env.RunGitBy(repo.Dir, nil, "", "completion", shell)
		compRes.RequireSuccess(t, "git by completion "+shell)
		script := compRes.Stdout
		if strings.TrimSpace(script) == "" {
			t.Fatalf("completion %s returned empty output", shell)
		}
		if strings.Contains(strings.ToLower(script), "mcp") {
			t.Errorf("completion %s contains forbidden 'mcp'", shell)
		}
		if !strings.Contains(script, idiom) {
			t.Errorf("completion %s missing expected shell idiom %q", shell, idiom)
		}
		for _, cmdName := range requiredCommands {
			if !strings.Contains(script, cmdName) {
				t.Errorf("completion %s missing subcommand %q", shell, cmdName)
			}
		}

		if shell == "powershell" {
			if pwshExe, err := exec.LookPath("pwsh"); err == nil {
				psFile := filepath.Join(env.Root, "git-by.ps1")
				if err := os.WriteFile(psFile, []byte(script), 0o644); err != nil {
					t.Fatalf("write ps1: %v", err)
				}
				parseCmd := exec.Command(pwshExe, "-NoProfile", "-Command",
					"$errs = $null; [System.Management.Automation.Language.Parser]::ParseFile('"+psFile+"', [ref]$null, [ref]$errs) | Out-Null; if ($errs.Count -gt 0) { $errs | ForEach-Object { Write-Error $_ }; exit 1 }")
				if out, err := parseCmd.CombinedOutput(); err != nil {
					t.Errorf("powershell completion failed syntax check: %v\n%s", err, string(out))
				}
			}
		}
		if shell == "bash" {
			bashExe := ""
			if runtime.GOOS == "windows" {
				candidate := filepath.Join(filepath.Dir(gitDirPath), "bin", "bash.exe")
				if _, err := os.Stat(candidate); err == nil {
					bashExe = candidate
				}
			} else if p, err := exec.LookPath("bash"); err == nil {
				bashExe = p
			}
			if bashExe != "" {
				shFile := filepath.Join(env.Root, "git-by.bash")
				if err := os.WriteFile(shFile, []byte(NormalizeNewlines(script)), 0o644); err != nil {
					t.Fatalf("write bash script: %v", err)
				}
				checkCmd := exec.Command(bashExe, "-n", shFile)
				if out, err := checkCmd.CombinedOutput(); err != nil {
					t.Errorf("bash completion failed 'bash -n': %v\n%s", err, string(out))
				}
			}
		}
	}

	// 3) NO_COLOR=1 strips ANSI escapes across status, blame, doctor, stats without --no-color.
	repo.MustGitBy(t, "set", "impl", "openai/gpt-6-astra")
	noColorEnv := map[string]string{"NO_COLOR": "1"}
	for _, args := range [][]string{
		{"status"},
		{"blame", "ai.go"},
		{"doctor"},
		{"stats"},
	} {
		res := repo.GitByEnv(noColorEnv, "", args...)
		res.RequireSuccess(t, "NO_COLOR=1 git by "+strings.Join(args, " "))
		if HasANSI(res.Stdout) || HasANSI(res.Stderr) {
			t.Errorf("NO_COLOR=1 did not strip ANSI escapes from 'git by %s':\n%q",
				strings.Join(args, " "), res.Combined())
		}
	}
}
