//go:build e2e

package e2e

import (
	"encoding/xml"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

func hasFlagToken(helpText, flag string) bool {
	re := regexp.MustCompile(`(^|[\s,\[|(/])` + regexp.QuoteMeta(flag) + `([\s=,\]|)/:]|$)`)
	return re.MatchString(helpText)
}

// JSON structures matching `git by stats --json` contract (PROJECT.md § Interface Contracts).
type statsModelCountJSON struct {
	Model        string  `json:"model"`
	Commits      int     `json:"commits"`
	Percent      float64 `json:"percent"`
	Additions    int     `json:"additions"`
	Deletions    int     `json:"deletions"`
	Lines        int     `json:"lines"`
	LinesPercent float64 `json:"lines_percent"`
}

type statsBreakdownJSON struct {
	Commits       int     `json:"commits"`
	CommitPercent float64 `json:"commit_percent"`
	Additions     int     `json:"additions"`
	Deletions     int     `json:"deletions"`
	LinesPercent  float64 `json:"lines_percent"`
}

type statsReportJSON struct {
	RepoName      string                `json:"repo_name"`
	Since         string                `json:"since"`
	TotalCommits  int                   `json:"total_commits"`
	TotalLines    int                   `json:"total_lines"`
	Human         statsBreakdownJSON    `json:"human"`
	AI            statsBreakdownJSON    `json:"ai"`
	Implementers  []statsModelCountJSON `json:"implementers"`
	Planners      []statsModelCountJSON `json:"planners"`
	Orchestrators []statsModelCountJSON `json:"orchestrators"`
	Reviewers     []statsModelCountJSON `json:"reviewers"`
	Committers    []statsModelCountJSON `json:"committers"`
	Harnesses     []statsModelCountJSON `json:"harnesses"`
	Tools         []statsModelCountJSON `json:"tools"`
	Trends        []map[string]any      `json:"trends"`
	Repos         []map[string]any      `json:"repos"`
	Normalized    bool                  `json:"normalized"`
}

func decodeStatsJSON(t *testing.T, stdout string) statsReportJSON {
	t.Helper()
	if strings.Contains(stdout, "NaN") || strings.Contains(stdout, "Inf") {
		t.Fatalf("stats --json output contains NaN/Inf:\n%s", stdout)
	}
	var rep statsReportJSON
	AssertValidJSON(t, []byte(stdout), &rep)
	return rep
}

func findModelEntry(list []statsModelCountJSON, name string) (statsModelCountJSON, bool) {
	for _, item := range list {
		if item.Model == name {
			return item, true
		}
	}
	return statsModelCountJSON{}, false
}

// gitNumstatOracle computes expected total commits, additions, deletions using `git log --numstat`
// directly as the authoritative reference oracle.
func gitNumstatOracle(t *testing.T, repo *TestRepo, gitLogArgs ...string) (commits int, additions int, deletions int) {
	t.Helper()
	args := append([]string{"log", "--no-merges", "--numstat", "--format=__COMMIT__%H"}, gitLogArgs...)
	out := NormalizeNewlines(repo.MustGit(t, args...))
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "__COMMIT__") {
			commits++
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 3 {
			continue
		}
		if parts[0] == "-" || parts[1] == "-" {
			continue
		}
		a, errA := strconv.Atoi(strings.TrimSpace(parts[0]))
		d, errD := strconv.Atoi(strings.TrimSpace(parts[1]))
		if errA == nil && errD == nil {
			additions += a
			deletions += d
		}
	}
	return commits, additions, deletions
}

func discoverTrendFlag(t *testing.T, env *TestEnv) string {
	t.Helper()
	return env.DiscoverFlag(t, "stats", "--trend", "--trends", "--trend-granularity")
}

func discoverMultiRepoArgs(t *testing.T, env *TestEnv, repos ...string) []string {
	t.Helper()
	flag := env.DiscoverFlag(t, "stats", "--repos", "--repo", "--multi-repo")
	if flag == "--repos" {
		return []string{flag, strings.Join(repos, ",")}
	}
	args := make([]string, 0, len(repos)*2)
	for _, r := range repos {
		args = append(args, flag, r)
	}
	return args
}

// runShieldsBadge invokes `git by stats` to produce a Shields.io compact single-line SVG badge,
// discovering the exact CLI flag syntax from `git-by stats --help` per spec_matrix.md §3.2 #8.
func runShieldsBadge(t *testing.T, env *TestEnv, workDir string, outSVGPath string, extraArgs ...string) []byte {
	t.Helper()
	helpRes := env.RunBinary(env.WorkRoot, nil, "", "stats", "--help")
	helpRes.RequireSuccess(t, "git-by stats --help")
	helpText := helpRes.Combined()

	candidates := []string{"--shields", "--shields-badge", "--shields-svg", "--compact-badge", "--badge-style", "--style"}
	if regexp.MustCompile(`(?i)(?:--format\s+shields|--format=shields|--format\b[^\n]*\bshields\b)`).MatchString(helpText) {
		candidates = append(candidates, "--format")
	}
	flag := env.DiscoverFlag(t, "stats", candidates...)

	var args []string
	readsFile := false
	isShieldsBoolCapable := false
	switch flag {
	case "--badge-style", "--style":
		readsFile = true
		args = append(args, "stats", "--badge", outSVGPath, flag, "shields")
	case "--shields", "--shields-badge", "--shields-svg", "--compact-badge":
		isShieldsBoolCapable = true
		flagTokenRe := regexp.MustCompile(`(^|[\s,\[|(/])` + regexp.QuoteMeta(flag) + `([\s=,\]|)/:]|$)`)
		expectsPath := false
		for _, line := range strings.Split(NormalizeNewlines(helpText), "\n") {
			if flagTokenRe.MatchString(line) {
				low := strings.ToLower(line)
				if strings.Contains(low, "<") || strings.Contains(low, ".svg") || strings.Contains(low, "path") || strings.Contains(low, "file") || strings.Contains(line, flag+"=") {
					expectsPath = true
				}
				break
			}
		}
		if expectsPath {
			readsFile = true
			args = append(args, "stats", flag, outSVGPath)
		} else {
			readsFile = true
			args = append(args, "stats", "--badge", outSVGPath, flag)
		}
	case "--format":
		args = append(args, "stats", "--format", "shields")
	default:
		t.Fatalf("unexpected shields flag %q", flag)
	}
	args = append(args, extraArgs...)

	res := env.RunGitBy(workDir, nil, "", args...)
	if res.ExitCode != 0 && readsFile && isShieldsBoolCapable {
		// Retry flag alone in case the flag writes SVG directly to stdout and rejects --badge.
		fallbackArgs := append([]string{"stats", flag}, extraArgs...)
		res2 := env.RunGitBy(workDir, nil, "", fallbackArgs...)
		if res2.ExitCode == 0 && strings.Contains(res2.Stdout, "<svg") {
			return []byte(res2.Stdout)
		}
	}
	res.RequireSuccess(t, "git by "+strings.Join(args, " "))
	if readsFile {
		if _, err := os.Stat(outSVGPath); err == nil {
			data, err := os.ReadFile(outSVGPath)
			if err != nil {
				t.Fatalf("read generated Shields SVG %s: %v", outSVGPath, err)
			}
			return data
		}
		if strings.Contains(res.Stdout, "<svg") {
			return []byte(res.Stdout)
		}
		t.Fatalf("Shields SVG %s was not written and stdout contained no <svg:\n%s", outSVGPath, res.Combined())
	}
	return []byte(res.Stdout)
}

func assertCompactShieldsSVG(t *testing.T, data []byte) {
	t.Helper()
	AssertValidXML(t, data)

	dec := xml.NewDecoder(strings.NewReader(string(data)))
	for {
		tok, err := dec.Token()
		if err != nil {
			t.Fatalf("failed finding <svg> root in Shields badge: %v\n%s", err, string(data))
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if se.Name.Local != "svg" {
			t.Fatalf("expected <svg> root element, got <%s>", se.Name.Local)
		}
		var heightAttr string
		for _, attr := range se.Attr {
			if attr.Name.Local == "height" {
				heightAttr = strings.TrimSuffix(strings.TrimSpace(attr.Value), "px")
				break
			}
		}
		h, err := strconv.ParseFloat(heightAttr, 64)
		if err != nil || h <= 0 || h > 40 {
			t.Errorf("Shields.io compact badge expected compact height (~20px, <=40), got height=%q\npayload:\n%s", heightAttr, string(data))
		}
		return
	}
}

// --- F15: `stats` Query Range Filters ---

func TestF15_StatsQueryRangeFilters(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("f15-monorepo")

	// Pre-v0.1.0 commits (should be excluded by v0.1.0..HEAD)
	repo.CommitDated(t, "packages/api/base.go", "package api\nfunc Base() {}\n",
		"chore: base api", "Alice Lovelace", "alice@example.com", "2026-01-05T10:00:00Z")
	repo.CommitDated(t, "packages/web/init.ts", "export const init = 1;\n",
		"feat: web init", "Bob Builder", "bob@example.com", "2026-01-10T10:00:00Z",
		"Assisted-by: claude-code:claude-sonnet-5.5",
		"X-Agent-Implementer: anthropic/claude-sonnet-5.5",
	)
	repo.MustGit(t, "tag", "v0.1.0")

	// Post-v0.1.0 commits across paths, dates, and authors
	repo.CommitDated(t, "packages/api/handler.go", "package api\nfunc Handle() int {\n\treturn 1\n}\n",
		"feat: api handler", "Alice Lovelace", "alice@example.com", "2026-02-10T10:00:00Z",
		"Assisted-by: pi:gpt-6-astra [go-test]",
		"X-Agent-Implementer: openai/gpt-6-astra",
	)
	repo.CommitDated(t, "packages/web/app.ts", "export const a = 1;\nexport const b = 2;\n",
		"feat: web app", "Alice Lovelace", "alice@example.com", "2026-03-10T10:00:00Z",
		"Assisted-by: cursor:claude-sonnet-5.5",
		"X-Agent-Implementer: anthropic/claude-sonnet-5.5",
	)
	repo.CommitDated(t, "packages/api/extra.go", "package api\n// late human commit\n",
		"docs: late api note", "Bob Builder", "bob@example.com", "2026-04-10T10:00:00Z")

	t.Run("T1-F15-01_RevRangeExcludesTagAndAncestors", func(t *testing.T) {
		res := repo.GitBy("stats", "--json", "v0.1.0..HEAD")
		res.RequireSuccess(t, "stats --json v0.1.0..HEAD")
		rep := decodeStatsJSON(t, res.Stdout)

		expCommits, expAdd, expDel := gitNumstatOracle(t, repo, "v0.1.0..HEAD")
		if rep.TotalCommits != expCommits || rep.TotalCommits != 3 {
			t.Errorf("v0.1.0..HEAD TotalCommits=%d, want %d (oracle=%d)", rep.TotalCommits, 3, expCommits)
		}
		if rep.TotalLines != expAdd+expDel {
			t.Errorf("v0.1.0..HEAD TotalLines=%d, want %d", rep.TotalLines, expAdd+expDel)
		}
		if rep.AI.Commits != 2 || rep.Human.Commits != 1 {
			t.Errorf("v0.1.0..HEAD AI/Human commits = (%d,%d), want (2,1)", rep.AI.Commits, rep.Human.Commits)
		}
	})

	t.Run("T1-F15-02_SinceAndUntilDateWindow", func(t *testing.T) {
		res := repo.GitBy("stats", "--json", "--since", "2026-02-01T00:00:00Z", "--until", "2026-03-20T23:59:59Z")
		res.RequireSuccess(t, "stats --json --since --until")
		rep := decodeStatsJSON(t, res.Stdout)

		expCommits, expAdd, expDel := gitNumstatOracle(t, repo, "--since=2026-02-01T00:00:00Z", "--until=2026-03-20T23:59:59Z")
		if rep.TotalCommits != expCommits || rep.TotalCommits != 2 {
			t.Errorf("since/until TotalCommits=%d, want 2 (oracle=%d)", rep.TotalCommits, expCommits)
		}
		if rep.TotalLines != expAdd+expDel {
			t.Errorf("since/until TotalLines=%d, want %d", rep.TotalLines, expAdd+expDel)
		}
		if rep.AI.Commits != 2 || rep.Human.Commits != 0 {
			t.Errorf("since/until AI/Human = (%d,%d), want (2,0)", rep.AI.Commits, rep.Human.Commits)
		}
	})

	t.Run("T1-F15-03_PathMonorepoScopingCommitsAndLOC", func(t *testing.T) {
		// Add a multi-directory commit touching BOTH packages/api and packages/web to verify
		// LOC is strictly scoped to packages/api (not all files in that commit!).
		repoMulti := env.InitRepo("f15-path-loc")
		repoMulti.CommitDated(t, "packages/web/only.ts", "line1\nline2\nline3\nline4\nline5\n",
			"feat: web only", "Alice Lovelace", "alice@example.com", "2026-02-01T10:00:00Z",
			"Assisted-by: pi:gpt-6-astra", "X-Agent-Implementer: openai/gpt-6-astra")

		repoMulti.WriteFile(t, "packages/api/svc.go", "package api\nfunc Svc() {}\n")
		repoMulti.WriteFile(t, "packages/web/big.ts", "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n")
		repoMulti.MustGit(t, "add", ".")
		repoMulti.MustGit(t, "commit", "-m", "feat: shared commit\n\nAssisted-by: pi:gpt-6-astra\nX-Agent-Implementer: openai/gpt-6-astra")

		res := repoMulti.GitBy("stats", "--json", "--path", "packages/api")
		res.RequireSuccess(t, "stats --json --path packages/api")
		rep := decodeStatsJSON(t, res.Stdout)

		expCommits, expAdd, expDel := gitNumstatOracle(t, repoMulti, "--", "packages/api")
		if rep.TotalCommits != expCommits || rep.TotalCommits != 1 {
			t.Errorf("--path packages/api TotalCommits=%d, want 1 (oracle=%d)", rep.TotalCommits, expCommits)
		}
		if rep.TotalLines != expAdd+expDel || rep.TotalLines != 2 {
			t.Errorf("--path packages/api TotalLines=%d, want 2 (only packages/api/svc.go, oracle=%d)", rep.TotalLines, expAdd+expDel)
		}
		if rep.AI.Additions != expAdd || rep.AI.Deletions != expDel {
			t.Errorf("--path packages/api AI add/del=(%d,%d), want (%d,%d)", rep.AI.Additions, rep.AI.Deletions, expAdd, expDel)
		}
	})

	t.Run("T1-F15-04_AuthorFiltering", func(t *testing.T) {
		res := repo.GitBy("stats", "--json", "--author", "Bob")
		res.RequireSuccess(t, "stats --json --author Bob")
		rep := decodeStatsJSON(t, res.Stdout)

		expCommits, expAdd, expDel := gitNumstatOracle(t, repo, "--author=Bob")
		if rep.TotalCommits != expCommits || rep.TotalCommits != 2 {
			t.Errorf("--author Bob TotalCommits=%d, want 2 (oracle=%d)", rep.TotalCommits, expCommits)
		}
		if rep.TotalLines != expAdd+expDel {
			t.Errorf("--author Bob TotalLines=%d, want %d", rep.TotalLines, expAdd+expDel)
		}
		if rep.AI.Commits != 1 || rep.Human.Commits != 1 {
			t.Errorf("--author Bob AI/Human = (%d,%d), want (1,1)", rep.AI.Commits, rep.Human.Commits)
		}
	})

	t.Run("T1-F15-05_CombinedFiltersJSON", func(t *testing.T) {
		res := repo.GitBy("stats", "--json", "--until", "2026-03-31T23:59:59Z", "--path", "packages/api", "--author", "Alice", "v0.1.0..HEAD")
		res.RequireSuccess(t, "stats --json combined filters")
		rep := decodeStatsJSON(t, res.Stdout)

		expCommits, expAdd, expDel := gitNumstatOracle(t, repo, "--until=2026-03-31T23:59:59Z", "--author=Alice", "v0.1.0..HEAD", "--", "packages/api")
		if rep.TotalCommits != expCommits || rep.TotalCommits != 1 {
			t.Errorf("combined filter TotalCommits=%d, want 1 (oracle=%d)", rep.TotalCommits, expCommits)
		}
		if rep.TotalLines != expAdd+expDel || rep.AI.Commits != 1 || rep.Human.Commits != 0 {
			t.Errorf("combined filter unexpected metrics: totalLines=%d (want %d), AI=%d, Human=%d",
				rep.TotalLines, expAdd+expDel, rep.AI.Commits, rep.Human.Commits)
		}
	})
}

func TestF15_StatsFilterBoundaryCases(t *testing.T) {
	env := NewTestEnv(t)
	repo := env.InitRepo("f15-bounds")
	repo.CommitDated(t, "dir with spaces/sub dir/app.go", "package main\nfunc main() {}\n",
		"feat: spaces path", "Alice Lovelace", "alice@example.com", "2026-02-01T10:00:00Z",
		"Assisted-by: pi:gpt-6-astra", "X-Agent-Implementer: openai/gpt-6-astra")

	t.Run("T2-F15-01_NonExistentRevRangeFails", func(t *testing.T) {
		res := repo.GitBy("stats", "v9.9.9..HEAD")
		res.RequireFailure(t, "stats v9.9.9..HEAD")
		if strings.Contains(res.Combined(), "panic:") {
			t.Fatalf("stats panicked on invalid rev-range:\n%s", res.Combined())
		}
	})

	t.Run("T2-F15-02_NonExistentPathReturnsZeroCleanly", func(t *testing.T) {
		res := repo.GitBy("stats", "--json", "--path", "nonexistent-dir/")
		res.RequireSuccess(t, "stats --json --path nonexistent-dir/")
		rep := decodeStatsJSON(t, res.Stdout)
		if rep.TotalCommits != 0 || rep.TotalLines != 0 || rep.AI.CommitPercent != 0 || rep.Human.CommitPercent != 0 {
			t.Errorf("expected all-zero report for non-existent path, got %+v", rep)
		}
	})

	t.Run("T2-F15-03_FutureSinceReturnsZeroCleanly", func(t *testing.T) {
		res := repo.GitBy("stats", "--json", "--since", "2099-01-01")
		res.RequireSuccess(t, "stats --json --since 2099-01-01")
		rep := decodeStatsJSON(t, res.Stdout)
		if rep.TotalCommits != 0 || rep.TotalLines != 0 {
			t.Errorf("expected zero commits for future --since, got %+v", rep)
		}
	})

	t.Run("T2-F15-04_MissingUntilOrEmptyPathFails", func(t *testing.T) {
		r1 := repo.GitBy("stats", "--until")
		r1.RequireFailure(t, "stats --until with missing value")
		r2 := repo.GitBy("stats", "--path", "")
		r2.RequireFailure(t, "stats --path with empty value")
	})

	t.Run("T2-F15-05_PathWithSpaces", func(t *testing.T) {
		res := repo.GitBy("stats", "--json", "--path", "dir with spaces/sub dir")
		res.RequireSuccess(t, "stats --json --path with spaces")
		rep := decodeStatsJSON(t, res.Stdout)
		if rep.TotalCommits != 1 || rep.TotalLines != 2 || rep.AI.Commits != 1 {
			t.Errorf("path with spaces unexpected metrics: %+v", rep)
		}
		if runtime.GOOS == "windows" {
			winRes := repo.GitBy("stats", "--json", "--path", `dir with spaces\sub dir`)
			winRes.RequireSuccess(t, "stats --json --path with Windows backslash")
			winRep := decodeStatsJSON(t, winRes.Stdout)
			if winRep.TotalCommits != 1 || winRep.TotalLines != 2 || winRep.AI.Commits != 1 {
				t.Errorf("Windows backslash path with spaces unexpected metrics: %+v", winRep)
			}
		}
	})
}

// --- F16: `stats` `[tool]`, Per-Model LOC & Normalization ---

func TestF16_StatsToolsPerModelLOCAndNormalization(t *testing.T) {
	env := NewTestEnv(t)

	t.Run("T1-F16-01_VerificationToolsTerminalAndJSON", func(t *testing.T) {
		repo := env.InitRepo("f16-tools")
		repo.CommitDated(t, "a.go", "package a\nvar A = 1\n", "feat: a", "Alice Lovelace", "alice@example.com", "2026-02-01T10:00:00Z",
			"Assisted-by: pi:gpt-6-astra [go-test] [golangci-lint]",
			"X-Agent-Implementer: openai/gpt-6-astra",
			"X-Agent-Harness: pi@1.0.0",
		)
		repo.CommitDated(t, "b.go", "package a\nvar B = 2\n", "feat: b", "Alice Lovelace", "alice@example.com", "2026-02-02T10:00:00Z",
			"Assisted-by: pi:claude-sonnet-5.5 [go-test]",
			"X-Agent-Implementer: anthropic/claude-sonnet-5.5",
			"X-Agent-Harness: pi@1.2.0",
		)

		jsonRes := repo.GitBy("stats", "--json")
		jsonRes.RequireSuccess(t, "stats --json tools")
		rep := decodeStatsJSON(t, jsonRes.Stdout)

		goTest, ok := findModelEntry(rep.Tools, "go-test")
		if !ok || goTest.Commits != 2 {
			t.Errorf("expected tool 'go-test' with 2 commits, got %+v (tools=%+v)", goTest, rep.Tools)
		}
		lint, ok := findModelEntry(rep.Tools, "golangci-lint")
		if !ok || lint.Commits != 1 {
			t.Errorf("expected tool 'golangci-lint' with 1 commit, got %+v (tools=%+v)", lint, rep.Tools)
		}

		termRes := repo.GitBy("stats", "--no-color")
		termRes.RequireSuccess(t, "stats --no-color tools")
		termOut := termRes.Stdout
		if !strings.Contains(termOut, "go-test") || !strings.Contains(termOut, "golangci-lint") {
			t.Errorf("terminal stats output missing verification tools:\n%s", termOut)
		}
		if !strings.Contains(strings.ToLower(termOut), "tool") {
			t.Errorf("terminal stats output missing verification tools section:\n%s", termOut)
		}
	})

	t.Run("T1-F16-02_PerModelLOCMatchesNumstat", func(t *testing.T) {
		repo := env.InitRepo("f16-model-loc")
		// Commit 1 (openai/gpt-6-astra): +4 lines
		repo.CommitDated(t, "m1.go", "l1\nl2\nl3\nl4\n", "feat: m1", "Alice Lovelace", "alice@example.com", "2026-02-01T10:00:00Z",
			"Assisted-by: pi:gpt-6-astra",
			"X-Agent-Implementer: openai/gpt-6-astra",
		)
		// Commit 2 (anthropic/claude-sonnet-5.5): +2 lines, -1 line (edit m1.go? or separate file + edit)
		// Modify m1.go from 4 lines to 5 lines (replace 1 line, add 1 line -> +2/-1 or +1/0; let's replace line 2 and add line 5)
		repo.CommitDated(t, "m1.go", "l1\nl2-edited\nl3\nl4\nl5\n", "feat: m2", "Alice Lovelace", "alice@example.com", "2026-02-02T10:00:00Z",
			"Assisted-by: claude-code:claude-sonnet-5.5",
			"X-Agent-Implementer: anthropic/claude-sonnet-5.5",
		)

		res := repo.GitBy("stats", "--json")
		res.RequireSuccess(t, "stats --json per-model LOC")
		rep := decodeStatsJSON(t, res.Stdout)

		_, c1Add, c1Del := gitNumstatOracle(t, repo, "HEAD~1")
		_, totalAdd, totalDel := gitNumstatOracle(t, repo)
		c2Add := totalAdd - c1Add
		c2Del := totalDel - c1Del

		gpt, ok := findModelEntry(rep.Implementers, "openai/gpt-6-astra")
		if !ok {
			t.Fatalf("missing openai/gpt-6-astra in implementers: %+v", rep.Implementers)
		}
		if gpt.Additions != c1Add || gpt.Deletions != c1Del || gpt.Lines != c1Add+c1Del {
			t.Errorf("gpt-6-astra LOC=(+%d/-%d total %d), want (+%d/-%d total %d)",
				gpt.Additions, gpt.Deletions, gpt.Lines, c1Add, c1Del, c1Add+c1Del)
		}

		claude, ok := findModelEntry(rep.Implementers, "anthropic/claude-sonnet-5.5")
		if !ok {
			t.Fatalf("missing anthropic/claude-sonnet-5.5 in implementers: %+v", rep.Implementers)
		}
		if claude.Additions != c2Add || claude.Deletions != c2Del || claude.Lines != c2Add+c2Del {
			t.Errorf("claude-sonnet-5.5 LOC=(+%d/-%d total %d), want (+%d/-%d total %d)",
				claude.Additions, claude.Deletions, claude.Lines, c2Add, c2Del, c2Add+c2Del)
		}
		if gpt.LinesPercent <= 0 || claude.LinesPercent <= 0 || math.Abs((gpt.LinesPercent+claude.LinesPercent)-100.0) > 0.2 {
			t.Errorf("expected per-model lines_percent to sum ~100%%, got gpt=%.2f claude=%.2f", gpt.LinesPercent, claude.LinesPercent)
		}
	})

	t.Run("T1-F16-03_MultiImplementerDoesNotInflateTotalLines", func(t *testing.T) {
		repo := env.InitRepo("f16-multi-impl")
		repo.CommitDated(t, "shared.go", "1\n2\n3\n4\n5\n6\n", "feat: pair impl", "Alice Lovelace", "alice@example.com", "2026-02-01T10:00:00Z",
			"Assisted-by: pi:gpt-6-astra",
			"X-Agent-Implementer: openai/gpt-6-astra, anthropic/claude-sonnet-5.5",
		)

		res := repo.GitBy("stats", "--json")
		res.RequireSuccess(t, "stats --json multi-implementer")
		rep := decodeStatsJSON(t, res.Stdout)

		if rep.TotalLines != 6 || rep.AI.Additions != 6 || rep.AI.Deletions != 0 {
			t.Errorf("multi-implementer inflated repo totals: TotalLines=%d AI=(+%d/-%d), want TotalLines=6 (+6/-0)",
				rep.TotalLines, rep.AI.Additions, rep.AI.Deletions)
		}
		gpt, ok1 := findModelEntry(rep.Implementers, "openai/gpt-6-astra")
		claude, ok2 := findModelEntry(rep.Implementers, "anthropic/claude-sonnet-5.5")
		if !ok1 || !ok2 {
			t.Fatalf("expected both implementers credited, got %+v", rep.Implementers)
		}
		if gpt.Commits != 1 || claude.Commits != 1 {
			t.Errorf("expected both implementers to have 1 commit, got gpt=%d claude=%d", gpt.Commits, claude.Commits)
		}
		if gpt.Lines == 0 || claude.Lines == 0 {
			t.Errorf("expected both implementers to receive non-zero LOC credit, got gpt=%d claude=%d", gpt.Lines, claude.Lines)
		}
	})

	t.Run("T1-F16-04_And_T1-F16-05_HarnessAndModelNormalization", func(t *testing.T) {
		repo := env.InitRepo("f16-norm")
		repo.CommitDated(t, "n1.go", "a\nb\n", "feat: n1", "Alice Lovelace", "alice@example.com", "2026-02-01T10:00:00Z",
			"Assisted-by: pi:claude-sonnet-5.5",
			"X-Agent-Harness: pi@1.0.0",
		)
		repo.CommitDated(t, "n2.go", "c\nd\n", "feat: n2", "Alice Lovelace", "alice@example.com", "2026-02-02T10:00:00Z",
			"Assisted-by: pi:claude-sonnet-5.5",
			"X-Agent-Implementer: anthropic/claude-sonnet-5.5",
			"X-Agent-Harness: pi@1.2.0",
		)

		helpRes := env.RunBinary(env.WorkRoot, nil, "", "stats", "--help")
		helpRes.RequireSuccess(t, "stats --help")
		args := []string{"stats", "--json"}
		if hasFlagToken(helpRes.Combined(), "--normalize") {
			args = append(args, "--normalize")
		}

		res := repo.GitBy(args...)
		res.RequireSuccess(t, "stats normalization")
		rep := decodeStatsJSON(t, res.Stdout)

		// Harness normalization: pi@1.0.0 + pi@1.2.0 -> pi (commits=2)
		piEntry, ok := findModelEntry(rep.Harnesses, "pi")
		if !ok || piEntry.Commits != 2 {
			t.Errorf("expected normalized harness 'pi' with 2 commits, got %+v (all harnesses: %+v)", piEntry, rep.Harnesses)
		}

		// Model normalization: claude-sonnet-5.5 + anthropic/claude-sonnet-5.5 -> single canonical entry with 2 commits.
		totalClaudeCommits := 0
		matchingEntries := 0
		for _, impl := range rep.Implementers {
			if strings.Contains(impl.Model, "claude-sonnet-5.5") {
				matchingEntries++
				totalClaudeCommits += impl.Commits
			}
		}
		if matchingEntries != 1 || totalClaudeCommits != 2 {
			t.Errorf("expected claude-sonnet-5.5 + anthropic/claude-sonnet-5.5 aggregated into 1 entry with 2 commits; got entries=%d commits=%d list=%+v",
				matchingEntries, totalClaudeCommits, rep.Implementers)
		}
	})
}

func TestF16_StatsBoundaryCases(t *testing.T) {
	env := NewTestEnv(t)

	t.Run("T2-F16-01_BinaryFileYieldsZeroLOC", func(t *testing.T) {
		repo := env.InitRepo("f16-binary")
		binPath := filepath.Join(repo.Dir, "image.png")
		pngBytes := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52}
		if err := os.WriteFile(binPath, pngBytes, 0o644); err != nil {
			t.Fatalf("write binary file: %v", err)
		}
		repo.MustGit(t, "add", "image.png")
		repo.MustGit(t, "commit", "-m", "feat: add image\n\nAssisted-by: pi:gpt-6-astra\nX-Agent-Implementer: openai/gpt-6-astra")

		res := repo.GitBy("stats", "--json")
		res.RequireSuccess(t, "stats --json binary commit")
		rep := decodeStatsJSON(t, res.Stdout)
		if rep.TotalCommits != 1 || rep.AI.Commits != 1 || rep.TotalLines != 0 || rep.AI.Additions != 0 || rep.AI.Deletions != 0 {
			t.Errorf("binary commit unexpected metrics: %+v", rep)
		}
		if gpt, ok := findModelEntry(rep.Implementers, "openai/gpt-6-astra"); !ok || gpt.Commits != 1 || gpt.Lines != 0 {
			t.Errorf("binary commit model LOC unexpected: %+v", gpt)
		}
	})

	t.Run("T2-F16-02_And_T2-F16-03_ToolTokenEdgeCases", func(t *testing.T) {
		repo := env.InitRepo("f16-tool-edges")
		// Duplicate [go-test], unclosed [broken, and <bot@local> email metadata
		repo.CommitDated(t, "t.go", "package t\n", "feat: edge tools", "Alice Lovelace", "alice@example.com", "2026-02-01T10:00:00Z",
			"Assisted-by: pi:gpt-6-astra <bot@local> [go-test] [go-test] [broken",
			"X-Agent-Implementer: openai/gpt-6-astra",
		)

		res := repo.GitBy("stats", "--json")
		res.RequireSuccess(t, "stats --json tool edge cases")
		rep := decodeStatsJSON(t, res.Stdout)

		goTest, ok := findModelEntry(rep.Tools, "go-test")
		if !ok || goTest.Commits != 1 {
			t.Errorf("duplicate [go-test] in 1 commit should count once (commits=1), got %+v (tools=%+v)", goTest, rep.Tools)
		}
		for _, tool := range rep.Tools {
			if strings.Contains(tool.Model, "bot@local") || strings.Contains(tool.Model, "<") {
				t.Errorf("email metadata polluted tools list: %+v", rep.Tools)
			}
			if strings.Contains(tool.Model, "broken") {
				t.Errorf("unclosed bracket polluted tools list: %+v", rep.Tools)
			}
		}
	})

	t.Run("T2-F16-04_NormalizationDoesNotMergeDistinctModels", func(t *testing.T) {
		repo := env.InitRepo("f16-norm-edges")
		repo.CommitDated(t, "e1.go", "a\n", "feat: e1", "Alice Lovelace", "alice@example.com", "2026-02-01T10:00:00Z",
			"Assisted-by: pi:gpt-6-astra",
			"X-Agent-Implementer: openai/gpt-6-astra",
			"X-Agent-Harness: pi@",
		)
		repo.CommitDated(t, "e2.go", "b\n", "feat: e2", "Alice Lovelace", "alice@example.com", "2026-02-02T10:00:00Z",
			"Assisted-by: PI:gpt-6.2-astra",
			"X-Agent-Implementer: openai/gpt-6.2-astra",
			"X-Agent-Harness: PI@1.0.0",
		)

		helpRes := env.RunBinary(env.WorkRoot, nil, "", "stats", "--help")
		helpRes.RequireSuccess(t, "stats --help")
		args := []string{"stats", "--json"}
		if hasFlagToken(helpRes.Combined(), "--normalize") {
			args = append(args, "--normalize")
		}

		res := repo.GitBy(args...)
		res.RequireSuccess(t, "stats --json normalization edge cases")
		rep := decodeStatsJSON(t, res.Stdout)

		var m1Entries, m2Entries []statsModelCountJSON
		for _, impl := range rep.Implementers {
			if impl.Model == "gpt-6-astra" || strings.HasSuffix(impl.Model, "/gpt-6-astra") {
				m1Entries = append(m1Entries, impl)
			}
			if impl.Model == "gpt-6.2-astra" || strings.HasSuffix(impl.Model, "/gpt-6.2-astra") {
				m2Entries = append(m2Entries, impl)
			}
		}
		if len(m1Entries) != 1 || m1Entries[0].Commits != 1 || len(m2Entries) != 1 || m2Entries[0].Commits != 1 {
			t.Errorf("distinct models gpt-6-astra and gpt-6.2-astra must remain separate (1 entry each with 1 commit), got %+v", rep.Implementers)
		}
		if piEntry, ok := findModelEntry(rep.Harnesses, "pi"); !ok || piEntry.Commits != 2 {
			t.Errorf("expected pi@ and PI@1.0.0 to normalize to 'pi' (commits=2), got %+v", rep.Harnesses)
		}
	})

	t.Run("T2-F16-05_AllowEmptyCommitZeroLOCNoNaN", func(t *testing.T) {
		repo := env.InitRepo("f16-empty-commit")
		repo.MustGit(t, "commit", "--allow-empty", "-m", "chore: empty ai\n\nAssisted-by: pi:gpt-6-astra\nX-Agent-Implementer: openai/gpt-6-astra")

		res := repo.GitBy("stats", "--json")
		res.RequireSuccess(t, "stats --json --allow-empty commit")
		rep := decodeStatsJSON(t, res.Stdout)
		if rep.TotalCommits != 1 || rep.AI.Commits != 1 || rep.TotalLines != 0 {
			t.Errorf("allow-empty AI commit unexpected metrics: %+v", rep)
		}
		if gpt, ok := findModelEntry(rep.Implementers, "openai/gpt-6-astra"); !ok || gpt.Commits != 1 || gpt.Lines != 0 {
			t.Errorf("allow-empty model entry unexpected: %+v", gpt)
		}
	})
}

// --- F17: `stats` Trends, Multi-Repo, Shields & `--format md` ---

func TestF17_StatsTrendsMultiRepoShieldsAndMarkdown(t *testing.T) {
	env := NewTestEnv(t)
	trendFlag := discoverTrendFlag(t, env)

	// Build a multi-month, multi-week repo.
	repo1 := env.InitRepo("f17-repo-alpha")
	repo1.CommitDated(t, "w1.go", "a\nb\n", "chore: w1 human", "Alice Lovelace", "alice@example.com", "2026-01-05T10:00:00Z")
	repo1.CommitDated(t, "w2.go", "c\nd\ne\n", "feat: w2 ai", "Alice Lovelace", "alice@example.com", "2026-01-19T10:00:00Z",
		"Assisted-by: pi:gpt-6-astra [go-test]",
		"X-Agent-Implementer: openai/gpt-6-astra",
		"X-Agent-Harness: pi@1.0.0",
	)
	repo1.CommitDated(t, "w3.go", "f\ng\nh\ni\n", "feat: w3 ai", "Alice Lovelace", "alice@example.com", "2026-02-09T10:00:00Z",
		"Assisted-by: claude-code:claude-sonnet-5.5 [golangci-lint]",
		"X-Agent-Implementer: anthropic/claude-sonnet-5.5",
		"X-Agent-Harness: claude-code@1.0.0",
	)

	t.Run("T1-F17-01_WeeklyAndMonthlyTrendsSparklineAndJSON", func(t *testing.T) {
		for _, gran := range []string{"week", "month"} {
			termRes := repo1.GitBy("stats", trendFlag, gran, "--no-color")
			termRes.RequireSuccess(t, fmt.Sprintf("stats %s %s", trendFlag, gran))
			if !ContainsSparkline(termRes.Stdout) {
				t.Errorf("stats %s %s terminal output missing Unicode sparkline (▁..█):\n%s", trendFlag, gran, termRes.Stdout)
			}

			jsonRes := repo1.GitBy("stats", trendFlag, gran, "--json")
			jsonRes.RequireSuccess(t, fmt.Sprintf("stats %s %s --json", trendFlag, gran))
			rep := decodeStatsJSON(t, jsonRes.Stdout)
			if len(rep.Trends) < 2 {
				t.Errorf("stats %s %s --json expected >=2 trend buckets, got %d (%+v)", trendFlag, gran, len(rep.Trends), rep.Trends)
			}
		}
	})

	t.Run("T1-F17-02_BadgeSVGWithTrendsAndThemes", func(t *testing.T) {
		for _, theme := range []string{"auto", "dark", "light"} {
			svgPath := filepath.Join(env.Root, fmt.Sprintf("card-%s.svg", theme))
			res := repo1.GitBy("stats", trendFlag, "week", "--badge", svgPath, "--theme", theme)
			res.RequireSuccess(t, "stats --badge --theme "+theme)

			data, err := os.ReadFile(svgPath)
			if err != nil {
				t.Fatalf("read %s: %v", svgPath, err)
			}
			AssertValidXML(t, data)
			svgStr := string(data)
			if !strings.Contains(svgStr, "<svg") || !strings.Contains(svgStr, "f17-repo-alpha") {
				t.Errorf("SVG card missing <svg> or repo name:\n%s", svgStr)
			}
			// Verify trend geometry/section is present when trend flag is enabled.
			low := strings.ToLower(svgStr)
			if !strings.Contains(low, "trend") && !strings.Contains(low, "<polyline") && !strings.Contains(low, "<path") {
				t.Errorf("SVG card with %s week missing trend visualization elements:\n%s", trendFlag, svgStr)
			}
			if theme == "auto" && !strings.Contains(svgStr, "prefers-color-scheme: light") {
				t.Errorf("auto theme SVG missing prefers-color-scheme: light media query")
			}
		}
	})

	t.Run("T1-F17-03_MultiRepoAggregation", func(t *testing.T) {
		repo2 := env.InitRepo("f17-repo-beta")
		repo2.CommitDated(t, "beta.go", "package beta\nvar B = 1\n", "feat: beta ai", "Alice Lovelace", "alice@example.com", "2026-02-15T10:00:00Z",
			"Assisted-by: cursor:gpt-6-astra [vitest]",
			"X-Agent-Implementer: openai/gpt-6-astra",
			"X-Agent-Harness: cursor@1.0.0",
		)
		repo2.CommitDated(t, "beta_h.go", "package beta\nvar H = 2\n", "chore: beta human", "Alice Lovelace", "alice@example.com", "2026-02-16T10:00:00Z")

		multiArgs := discoverMultiRepoArgs(t, env, repo1.Dir, repo2.Dir)

		// Combined JSON
		jsonArgs := append([]string{"stats", "--json"}, multiArgs...)
		jsonRes := env.RunGitBy(env.WorkRoot, nil, "", jsonArgs...)
		jsonRes.RequireSuccess(t, "multi-repo stats --json")
		rep := decodeStatsJSON(t, jsonRes.Stdout)

		if rep.TotalCommits != 5 || rep.AI.Commits != 3 || rep.Human.Commits != 2 {
			t.Errorf("multi-repo totals=(total=%d, ai=%d, human=%d), want (5, 3, 2)",
				rep.TotalCommits, rep.AI.Commits, rep.Human.Commits)
		}
		if rep.TotalLines != 13 {
			t.Errorf("multi-repo TotalLines=%d, want 13", rep.TotalLines)
		}
		if _, ok := findModelEntry(rep.Tools, "vitest"); !ok {
			t.Errorf("multi-repo missing tool 'vitest' from repo2: %+v", rep.Tools)
		}
		if _, ok := findModelEntry(rep.Tools, "go-test"); !ok {
			t.Errorf("multi-repo missing tool 'go-test' from repo1: %+v", rep.Tools)
		}

		// Combined Markdown & SVG card
		mdArgs := append([]string{"stats", "--format", "md"}, multiArgs...)
		mdRes := env.RunGitBy(env.WorkRoot, nil, "", mdArgs...)
		mdRes.RequireSuccess(t, "multi-repo stats --format md")
		if HasANSI(mdRes.Stdout) {
			t.Errorf("multi-repo --format md emitted ANSI escapes")
		}
		if !strings.Contains(mdRes.Stdout, "5") || !strings.Contains(mdRes.Stdout, "gpt-6-astra") {
			t.Errorf("multi-repo markdown missing combined metrics:\n%s", mdRes.Stdout)
		}

		svgPath := filepath.Join(env.Root, "multi-repo.svg")
		svgArgs := append([]string{"stats", "--badge", svgPath}, multiArgs...)
		svgRes := env.RunGitBy(env.WorkRoot, nil, "", svgArgs...)
		svgRes.RequireSuccess(t, "multi-repo stats --badge")
		svgBytes, err := os.ReadFile(svgPath)
		if err != nil {
			t.Fatalf("read multi-repo svg: %v", err)
		}
		AssertValidXML(t, svgBytes)
	})

	t.Run("T1-F17-04_ShieldsIOCompactBadge", func(t *testing.T) {
		shieldsPath := filepath.Join(env.Root, "shields.svg")
		svgBytes := runShieldsBadge(t, env, repo1.Dir, shieldsPath)
		assertCompactShieldsSVG(t, svgBytes)
		low := strings.ToLower(string(svgBytes))
		if !strings.Contains(low, "ai") && !strings.Contains(low, "%") {
			t.Errorf("Shields badge SVG missing AI ratio/metric text:\n%s", string(svgBytes))
		}
	})

	t.Run("T1-F17-05_FormatMarkdownCleanNoANSI", func(t *testing.T) {
		res := repo1.GitBy("stats", "--format", "md")
		res.RequireSuccess(t, "stats --format md")
		out := NormalizeNewlines(res.Stdout)
		if HasANSI(out) {
			t.Errorf("stats --format md must not emit ANSI escape sequences:\n%q", out)
		}
		if !strings.Contains(out, "#") || !strings.Contains(out, "|") {
			t.Errorf("stats --format md missing Markdown headings/tables:\n%s", out)
		}
		if !strings.Contains(out, "gpt-6-astra") || !strings.Contains(out, "claude-sonnet-5.5") {
			t.Errorf("stats --format md missing model breakdown:\n%s", out)
		}
	})
}

func TestF17_StatsVizBoundaryCases(t *testing.T) {
	env := NewTestEnv(t)
	trendFlag := discoverTrendFlag(t, env)

	t.Run("T2-F17-01_EmptyRepoAcrossAllFormats", func(t *testing.T) {
		emptyRepo := env.InitRepo("f17-empty")

		jsonRes := emptyRepo.GitBy("stats", trendFlag, "week", "--json")
		jsonRes.RequireSuccess(t, "empty repo stats --json")
		rep := decodeStatsJSON(t, jsonRes.Stdout)
		if rep.TotalCommits != 0 || rep.TotalLines != 0 {
			t.Errorf("empty repo unexpected totals: %+v", rep)
		}

		mdRes := emptyRepo.GitBy("stats", "--format", "md")
		mdRes.RequireSuccess(t, "empty repo stats --format md")
		if HasANSI(mdRes.Stdout) || strings.Contains(mdRes.Stdout, "NaN") {
			t.Errorf("empty repo markdown invalid:\n%s", mdRes.Stdout)
		}

		cardPath := filepath.Join(env.Root, "empty-card.svg")
		cardRes := emptyRepo.GitBy("stats", trendFlag, "week", "--badge", cardPath)
		cardRes.RequireSuccess(t, "empty repo stats --badge")
		cardBytes, err := os.ReadFile(cardPath)
		if err != nil {
			t.Fatalf("read empty-card.svg: %v", err)
		}
		AssertValidXML(t, cardBytes)
		if strings.Contains(string(cardBytes), "NaN") {
			t.Errorf("empty-card.svg contains NaN:\n%s", string(cardBytes))
		}

		shieldsPath := filepath.Join(env.Root, "empty-shields.svg")
		shieldsBytes := runShieldsBadge(t, env, emptyRepo.Dir, shieldsPath)
		assertCompactShieldsSVG(t, shieldsBytes)
		if strings.Contains(string(shieldsBytes), "NaN") {
			t.Errorf("empty-shields.svg contains NaN:\n%s", string(shieldsBytes))
		}
	})

	t.Run("T2-F17-02_SingleCommitSingleBucketTrend", func(t *testing.T) {
		single := env.InitRepo("f17-single")
		single.CommitDated(t, "only.go", "package only\n", "feat: solo", "Alice Lovelace", "alice@example.com", "2026-02-10T10:00:00Z",
			"Assisted-by: pi:gpt-6-astra",
			"X-Agent-Implementer: openai/gpt-6-astra",
		)

		termRes := single.GitBy("stats", trendFlag, "month", "--no-color")
		termRes.RequireSuccess(t, "single-bucket trend terminal")
		if !ContainsSparkline(termRes.Stdout) {
			t.Errorf("single-bucket trend missing sparkline:\n%s", termRes.Stdout)
		}
		if strings.Contains(termRes.Stdout, "NaN") || strings.Contains(termRes.Stdout, "Inf") {
			t.Errorf("single-bucket trend contains NaN/Inf:\n%s", termRes.Stdout)
		}

		svgPath := filepath.Join(env.Root, "single-trend.svg")
		svgRes := single.GitBy("stats", trendFlag, "month", "--badge", svgPath)
		svgRes.RequireSuccess(t, "single-bucket trend SVG")
		svgBytes, err := os.ReadFile(svgPath)
		if err != nil {
			t.Fatalf("read single-trend.svg: %v", err)
		}
		AssertValidXML(t, svgBytes)
		if strings.Contains(string(svgBytes), "NaN") {
			t.Errorf("single-trend.svg contains NaN:\n%s", string(svgBytes))
		}
	})

	t.Run("T2-F17-03_MultiRepoWithNonGitDirFailsCleanly", func(t *testing.T) {
		validRepo := env.InitRepo("f17-valid")
		validRepo.CommitHuman(t, "a.txt", "a\n", "init")
		nonGit := filepath.Join(env.WorkRoot, "not-a-repo")
		if err := os.MkdirAll(nonGit, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", nonGit, err)
		}

		multiArgs := discoverMultiRepoArgs(t, env, validRepo.Dir, nonGit)
		args := append([]string{"stats"}, multiArgs...)
		res := env.RunGitBy(env.WorkRoot, nil, "", args...)
		res.RequireFailure(t, "multi-repo with non-git dir")
		if strings.Contains(res.Combined(), "panic:") {
			t.Fatalf("multi-repo panicked on non-git dir:\n%s", res.Combined())
		}
		if !strings.Contains(res.Combined(), "not-a-repo") {
			t.Errorf("expected error mentioning invalid repo path 'not-a-repo', got:\n%s", res.Combined())
		}
	})

	t.Run("T2-F17-04_InvalidFormatAndThemeFailCleanly", func(t *testing.T) {
		repo := env.InitRepo("f17-invalid-flags")
		repo.CommitHuman(t, "a.txt", "a\n", "init")

		rFmt := repo.GitBy("stats", "--format", "xml")
		rFmt.RequireFailure(t, "stats --format xml")
		if strings.Contains(rFmt.Combined(), "panic:") {
			t.Fatalf("stats --format xml panicked:\n%s", rFmt.Combined())
		}

		rTheme := repo.GitBy("stats", "--badge", filepath.Join(env.Root, "bad.svg"), "--theme", "sepia")
		rTheme.RequireFailure(t, "stats --theme sepia")
		if strings.Contains(rTheme.Combined(), "panic:") {
			t.Fatalf("stats --theme sepia panicked:\n%s", rTheme.Combined())
		}
	})

	t.Run("T2-F17-05_XMLSpecialCharsEscapedInCardAndShieldsSVG", func(t *testing.T) {
		// NTFS forbids '<', '>', '"' in directory names, so test full `foo & <bar> "baz"`
		// on POSIX and `foo & 'bar'` (with & and ') on Windows.
		repoName := `foo & <bar> "baz"`
		if runtime.GOOS == "windows" {
			repoName = `foo & 'bar'`
		}
		specialRepo := env.InitRepo(repoName)
		specialRepo.CommitDated(t, "s.go", "package s\n", "feat: special", "Alice & <Bob>", "alice@example.com", "2026-02-10T10:00:00Z",
			"Assisted-by: pi:gpt-6-astra",
			"X-Agent-Implementer: openai/gpt-6-astra",
		)

		cardPath := filepath.Join(env.Root, "special-card.svg")
		cardRes := specialRepo.GitBy("stats", "--badge", cardPath)
		cardRes.RequireSuccess(t, "special repo name stats --badge")
		cardBytes, err := os.ReadFile(cardPath)
		if err != nil {
			t.Fatalf("read special-card.svg: %v", err)
		}
		AssertValidXML(t, cardBytes)
		if !strings.Contains(string(cardBytes), "&amp;") {
			t.Errorf("expected XML-escaped '&amp;' in card SVG for repo %q:\n%s", repoName, string(cardBytes))
		}

		shieldsPath := filepath.Join(env.Root, "special-shields.svg")
		shieldsBytes := runShieldsBadge(t, env, specialRepo.Dir, shieldsPath)
		assertCompactShieldsSVG(t, shieldsBytes)
	})
}
