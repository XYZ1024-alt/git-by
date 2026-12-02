package stats

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestCollect_QueryRangeAndScopeFilters(t *testing.T) {
	t.Parallel()

	repoDir := filepath.Join(t.TempDir(), "f15-repo")
	initTempRepo(t, repoDir)

	// Commit 1 (pre-tag): Alice, packages/api
	writeTestFile(t, filepath.Join(repoDir, "packages", "api", "base.go"), []byte("package api\nfunc Base() {}\n"))
	commitWithEnv(t, repoDir, "Alice Lovelace", "2026-01-05T10:00:00Z", "chore: base api")
	runGitTest(t, repoDir, nil, "tag", "v0.1.0")

	// Commit 2 (post-tag): Bob, packages/web, AI
	writeTestFile(t, filepath.Join(repoDir, "packages", "web", "app.ts"), []byte("export const a = 1;\nexport const b = 2;\n"))
	commitWithEnv(t, repoDir, "Bob Builder", "2026-02-05T10:00:00Z",
		"feat: web app\n\nAssisted-by: cursor:claude-sonnet-5.5 [vitest]\nX-Agent-Implementer: anthropic/claude-sonnet-5.5")

	// Commit 3 (post-tag): Alice, touches BOTH packages/api (+3) and packages/web (+5), AI
	writeTestFile(t, filepath.Join(repoDir, "packages", "api", "svc.go"), []byte("package api\nfunc Svc() int {\n\treturn 1\n}\n"))
	writeTestFile(t, filepath.Join(repoDir, "packages", "web", "extra.ts"), []byte("1\n2\n3\n4\n5\n"))
	commitWithEnv(t, repoDir, "Alice Lovelace", "2026-02-15T10:00:00Z",
		"feat: shared api+web\n\nAssisted-by: pi:gpt-6-astra [go-test]\nX-Agent-Implementer: openai/gpt-6-astra")

	// Commit 4 (post-tag, later date): Alice, dir with spaces/sub dir, human
	writeTestFile(t, filepath.Join(repoDir, "dir with spaces", "sub dir", "note.txt"), []byte("hello\nworld\n"))
	commitWithEnv(t, repoDir, "Alice Lovelace", "2026-04-01T10:00:00Z", "docs: space path")

	// 1) RevRange v0.1.0..HEAD excludes Commit 1
	repRange, err := Collect(repoDir, Options{RevRange: "v0.1.0..HEAD"})
	if err != nil {
		t.Fatalf("Collect RevRange failed: %v", err)
	}
	if repRange.TotalCommits != 3 || repRange.AI.Commits != 2 || repRange.Human.Commits != 1 {
		t.Errorf("RevRange counts = (total=%d, ai=%d, human=%d), want (3, 2, 1)",
			repRange.TotalCommits, repRange.AI.Commits, repRange.Human.Commits)
	}
	if repRange.RevRange != "v0.1.0..HEAD" {
		t.Errorf("Report.RevRange = %q, want v0.1.0..HEAD", repRange.RevRange)
	}

	// 2) Reject leading '-' option injection in RevRange
	if _, err := Collect(repoDir, Options{RevRange: "--all"}); err == nil {
		t.Error("expected error for RevRange starting with '-'")
	}

	// 3) Invalid rev range must fail cleanly (not swallowed by isEmptyRepoStderr)
	if _, err := Collect(repoDir, Options{RevRange: "v9.9.9..HEAD"}); err == nil {
		t.Error("expected error for non-existent RevRange v9.9.9..HEAD")
	}

	// 4) Since + Until window
	repWindow, err := Collect(repoDir, Options{
		Since: "2026-02-01T00:00:00Z",
		Until: "2026-03-01T00:00:00Z",
	})
	if err != nil {
		t.Fatalf("Collect Since+Until failed: %v", err)
	}
	if repWindow.TotalCommits != 2 || repWindow.AI.Commits != 2 || repWindow.Until != "2026-03-01T00:00:00Z" {
		t.Errorf("Since+Until unexpected report: %+v", repWindow)
	}

	// 5) Path scoping scopes commits AND numstat LOC (Commit 3 touched both api (+4) and web (+5))
	repPath, err := Collect(repoDir, Options{Paths: []string{"packages/api"}})
	if err != nil {
		t.Fatalf("Collect Paths failed: %v", err)
	}
	if repPath.TotalCommits != 2 || repPath.Human.Commits != 1 || repPath.AI.Commits != 1 {
		t.Errorf("Paths packages/api commits = (total=%d, ai=%d, human=%d), want (2, 1, 1)",
			repPath.TotalCommits, repPath.AI.Commits, repPath.Human.Commits)
	}
	// Commit 1 = 2 lines, Commit 3 packages/api/svc.go = 4 lines -> total 6 (NOT 6+5=11)
	if repPath.TotalLines != 6 || repPath.AI.Additions != 4 || repPath.Human.Additions != 2 {
		t.Errorf("Paths packages/api LOC leaked other dirs: total=%d aiAdd=%d humanAdd=%d",
			repPath.TotalLines, repPath.AI.Additions, repPath.Human.Additions)
	}

	// 6) Spaces & Windows separator path
	spacePath := "dir with spaces/sub dir"
	if runtime.GOOS == "windows" {
		spacePath = `dir with spaces\sub dir`
	}
	repSpace, err := Collect(repoDir, Options{Paths: []string{spacePath}})
	if err != nil {
		t.Fatalf("Collect space path failed: %v", err)
	}
	if repSpace.TotalCommits != 1 || repSpace.TotalLines != 2 {
		t.Errorf("space path report = (commits=%d, lines=%d), want (1, 2)", repSpace.TotalCommits, repSpace.TotalLines)
	}

	// 7) Nonexistent path returns zero report cleanly
	repMissingPath, err := Collect(repoDir, Options{Paths: []string{"does-not-exist/"}})
	if err != nil {
		t.Fatalf("Collect nonexistent path failed: %v", err)
	}
	if repMissingPath.TotalCommits != 0 || repMissingPath.TotalLines != 0 {
		t.Errorf("nonexistent path expected zero report, got %+v", repMissingPath)
	}

	// 8) Author filtering
	repAuthor, err := Collect(repoDir, Options{Author: "Bob"})
	if err != nil {
		t.Fatalf("Collect Author failed: %v", err)
	}
	if repAuthor.TotalCommits != 1 || repAuthor.AI.Commits != 1 || repAuthor.Author != "Bob" {
		t.Errorf("Author=Bob unexpected report: %+v", repAuthor)
	}
}

func TestCollect_ToolsPerModelLOCAndNormalization(t *testing.T) {
	t.Parallel()

	repoDir := filepath.Join(t.TempDir(), "f16-repo")
	initTempRepo(t, repoDir)

	// Commit 1: Multi-implementer commit (+6/-0), tools with duplicates, email, unclosed bracket
	writeTestFile(t, filepath.Join(repoDir, "a.go"), []byte("1\n2\n3\n4\n5\n6\n"))
	commitWithEnv(t, repoDir, "Alice", "2026-02-01T10:00:00Z",
		"feat: pair\n\nAssisted-by: pi:claude-sonnet-5.5 <bot@local> [go-test] [go-test] [golangci-lint] [unclosed\nX-Agent-Implementer: claude-sonnet-5.5, anthropic/claude-sonnet-5.5, openai/gpt-6-astra\nX-Agent-Harness: pi@1.0.0")

	// Commit 2: Normalized alias commit (+2/-1), harness uppercase + alias
	writeTestFile(t, filepath.Join(repoDir, "a.go"), []byte("1\n2-edit\n3\n4\n5\n6\n7\n"))
	commitWithEnv(t, repoDir, "Alice", "2026-02-02T10:00:00Z",
		"feat: norm\n\nAssisted-by: claude:claude-sonnet-5.5 [go-test]\nX-Agent-Implementer: openrouter/anthropic/claude-sonnet-5.5\nX-Agent-Harness: PI@1.2.0")

	// Commit 3: Distinct model version (+2/-0) + binary file (0 LOC)
	writeTestFile(t, filepath.Join(repoDir, "b.go"), []byte("x\ny\n"))
	writeTestFile(t, filepath.Join(repoDir, "img.bin"), []byte{0x00, 0x01, 0x02, 0x00, 0xff})
	commitWithEnv(t, repoDir, "Alice", "2026-02-03T10:00:00Z",
		"feat: distinct\n\nAssisted-by: claude-code:gpt-6.2-astra\nX-Agent-Implementer: openai/gpt-6.2-astra\nX-Agent-Harness: claude")

	// Without normalization
	rawRep, err := Collect(repoDir, Options{Normalize: false, TopN: 10})
	if err != nil {
		t.Fatalf("Collect raw failed: %v", err)
	}
	if rawRep.Normalized {
		t.Errorf("expected Normalized=false when Options.Normalize=false")
	}
	// Multi-implementer commit 1 must NOT inflate TotalLines (6 + 3 + 2 = 11 total lines)
	if rawRep.TotalLines != 11 || rawRep.AI.Additions != 10 || rawRep.AI.Deletions != 1 {
		t.Errorf("multi-implementer inflated totals: TotalLines=%d AI=(+%d/-%d), want 11 (+10/-1)",
			rawRep.TotalLines, rawRep.AI.Additions, rawRep.AI.Deletions)
	}
	if len(rawRep.Tools) != 2 {
		t.Fatalf("expected 2 clean tools (go-test, golangci-lint), got %+v", rawRep.Tools)
	}
	if rawRep.Tools[0].Model != "go-test" || rawRep.Tools[0].Commits != 2 || rawRep.Tools[0].Lines != 9 {
		t.Errorf("go-test tool stats = %+v, want commits=2 lines=9", rawRep.Tools[0])
	}

	// With normalization
	normRep, err := Collect(repoDir, Options{Normalize: true, TopN: 10})
	if err != nil {
		t.Fatalf("Collect normalized failed: %v", err)
	}
	if !normRep.Normalized {
		t.Errorf("expected Normalized=true")
	}

	// claude-sonnet-5.5 + anthropic/claude-sonnet-5.5 (same commit) + openrouter/anthropic/claude-sonnet-5.5 (commit 2)
	// => single entry anthropic/claude-sonnet-5.5 with 2 commits (deduped in commit 1!) and 9 lines (6 + 3)
	var claudeEntry *ModelCount
	var gpt6, gpt62 *ModelCount
	for i := range normRep.Implementers {
		it := &normRep.Implementers[i]
		switch it.Model {
		case "anthropic/claude-sonnet-5.5":
			claudeEntry = it
		case "openai/gpt-6-astra":
			gpt6 = it
		case "openai/gpt-6.2-astra":
			gpt62 = it
		}
	}
	if claudeEntry == nil || claudeEntry.Commits != 2 || claudeEntry.Additions != 8 || claudeEntry.Deletions != 1 || claudeEntry.Lines != 9 {
		t.Errorf("normalized claude-sonnet-5.5 mismatch: %+v (all=%+v)", claudeEntry, normRep.Implementers)
	}
	if gpt6 == nil || gpt6.Commits != 1 || gpt62 == nil || gpt62.Commits != 1 {
		t.Errorf("distinct models merged or missing: gpt6=%+v gpt62=%+v", gpt6, gpt62)
	}

	// Harnesses: pi@1.0.0 + PI@1.2.0 -> pi (2 commits); claude -> claude-code (1 commit)
	var piH, claudeH *ModelCount
	for i := range normRep.Harnesses {
		h := &normRep.Harnesses[i]
		if h.Model == "pi" {
			piH = h
		} else if h.Model == "claude-code" {
			claudeH = h
		}
	}
	if piH == nil || piH.Commits != 2 || claudeH == nil || claudeH.Commits != 1 {
		t.Errorf("normalized harnesses mismatch: pi=%+v claude-code=%+v (all=%+v)", piH, claudeH, normRep.Harnesses)
	}
}

func TestCollect_ZeroLOCAllowEmptyNoNaN(t *testing.T) {
	t.Parallel()

	repoDir := filepath.Join(t.TempDir(), "empty-loc")
	initTempRepo(t, repoDir)
	runGitTest(t, repoDir, []string{"GIT_AUTHOR_DATE=2026-02-01T10:00:00Z", "GIT_COMMITTER_DATE=2026-02-01T10:00:00Z"},
		"commit", "--allow-empty", "-m", "chore: empty ai\n\nAssisted-by: pi:gpt-6-astra\nX-Agent-Implementer: openai/gpt-6-astra")

	rep, err := Collect(repoDir, Options{TrendGranularity: "month"})
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if rep.TotalCommits != 1 || rep.TotalLines != 0 || len(rep.Implementers) != 1 {
		t.Fatalf("unexpected report: %+v", rep)
	}
	if math.IsNaN(rep.Implementers[0].LinesPercent) || math.IsInf(rep.Implementers[0].LinesPercent, 0) {
		t.Errorf("LinesPercent is NaN/Inf: %v", rep.Implementers[0].LinesPercent)
	}
	if len(rep.Trends) != 1 || math.IsNaN(rep.Trends[0].AILinesPercent) {
		t.Errorf("single-bucket zero-LOC trend invalid: %+v", rep.Trends)
	}
}

func TestCollect_TrendsAndCollectMulti(t *testing.T) {
	parent := t.TempDir()
	r1 := filepath.Join(parent, "alpha")
	r2 := filepath.Join(parent, "beta")
	r3 := filepath.Join(parent, "gamma")
	initTempRepo(t, r1)
	initTempRepo(t, r2)
	initTempRepo(t, r3)

	// r1: model-A (2 commits in r1) across Jan & Feb
	writeTestFile(t, filepath.Join(r1, "a1.go"), []byte("1\n2\n"))
	commitWithEnv(t, r1, "Alice", "2026-01-05T10:00:00Z", "chore: human")
	writeTestFile(t, filepath.Join(r1, "a2.go"), []byte("1\n2\n3\n"))
	commitWithEnv(t, r1, "Alice", "2026-01-19T10:00:00Z",
		"feat: a2\n\nAssisted-by: pi:model-a [go-test]\nX-Agent-Implementer: org/model-a")
	writeTestFile(t, filepath.Join(r1, "a3.go"), []byte("1\n"))
	commitWithEnv(t, r1, "Alice", "2026-02-09T10:00:00Z",
		"feat: a3\n\nAssisted-by: pi:model-a [go-test]\nX-Agent-Implementer: org/model-a")

	// r2 & r3: model-B appears 1 time in r1? No, 2 times in r2 and 1 time in r3 => 3 commits total > model-A's 2!
	// Even with TopN=1, CollectMulti MUST aggregate raw counts before TopN truncation.
	writeTestFile(t, filepath.Join(r2, "b1.go"), []byte("1\n2\n"))
	commitWithEnv(t, r2, "Alice", "2026-02-10T10:00:00Z",
		"feat: b1\n\nAssisted-by: cursor:model-b [vitest]\nX-Agent-Implementer: org/model-b")
	writeTestFile(t, filepath.Join(r2, "b2.go"), []byte("1\n2\n"))
	commitWithEnv(t, r2, "Alice", "2026-02-11T10:00:00Z",
		"feat: b2\n\nAssisted-by: cursor:model-b [vitest]\nX-Agent-Implementer: org/model-b")
	writeTestFile(t, filepath.Join(r3, "c1.go"), []byte("1\n2\n"))
	commitWithEnv(t, r3, "Alice", "2026-02-12T10:00:00Z",
		"feat: c1\n\nAssisted-by: cursor:model-b [vitest]\nX-Agent-Implementer: org/model-b")

	// Invalid trend granularity errors
	if _, err := Collect(r1, Options{TrendGranularity: "day"}); err == nil {
		t.Error("expected error for invalid TrendGranularity")
	}
	if _, err := CollectMulti(nil, Options{}); err == nil {
		t.Error("expected error for empty repoDirs")
	}

	// Non-git dir fails cleanly mentioning path
	nonGit := filepath.Join(parent, "plain-not-git")
	if err := os.MkdirAll(nonGit, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CEILING_DIRECTORIES", parent)
	if _, err := CollectMulti([]string{r1, nonGit}, Options{}); err == nil || !strings.Contains(err.Error(), "plain-not-git") {
		t.Errorf("expected error mentioning non-git dir, got %v", err)
	}

	// Monthly trends + TopN=1 multi-repo aggregation
	rep, err := CollectMulti([]string{r1, r2, r3}, Options{TrendGranularity: "month", TopN: 1})
	if err != nil {
		t.Fatalf("CollectMulti failed: %v", err)
	}
	if rep.TotalCommits != 6 || rep.AI.Commits != 5 || rep.Human.Commits != 1 || rep.TotalLines != 12 {
		t.Errorf("multi-repo totals mismatch: %+v", rep)
	}
	if len(rep.Repos) != 3 || rep.Repos[0].RepoName != "alpha" || rep.Repos[1].RepoName != "beta" || rep.Repos[2].RepoName != "gamma" {
		t.Errorf("Repos breakdown mismatch: %+v", rep.Repos)
	}
	if len(rep.Implementers) != 1 || rep.Implementers[0].Model != "org/model-b" || rep.Implementers[0].Commits != 3 {
		t.Errorf("expected org/model-b (3 commits) to win TopN=1 across repos, got %+v", rep.Implementers)
	}
	if len(rep.Trends) != 2 || rep.Trends[0].Period != "2026-01" || rep.Trends[1].Period != "2026-02" {
		t.Errorf("monthly Trends mismatch: %+v", rep.Trends)
	}
	if rep.Trends[0].AICommitPercent != 50 || rep.Trends[1].AICommitPercent != 100 {
		t.Errorf("monthly trend percentages = (%.2f, %.2f), want (50, 100)",
			rep.Trends[0].AICommitPercent, rep.Trends[1].AICommitPercent)
	}

	// Weekly trends
	wRep, err := Collect(r1, Options{TrendGranularity: "weekly"})
	if err != nil {
		t.Fatalf("Collect weekly failed: %v", err)
	}
	if wRep.TrendGranularity != "week" || len(wRep.Trends) != 3 {
		t.Errorf("weekly trends = %+v (gran=%q)", wRep.Trends, wRep.TrendGranularity)
	}
}

func TestRenderTerminal_M4SectionsAndANSIParity(t *testing.T) {
	t.Parallel()

	rep := &Report{
		RepoName:         "multi-repo (2)",
		RevRange:         "v0.1.0..HEAD",
		Since:            "2026-01-01",
		Until:            "2026-03-01",
		Author:           "Alice",
		Paths:            []string{"packages/api"},
		TrendGranularity: "week",
		Normalized:       true,
		TotalCommits:     4,
		TotalLines:       40,
		Human:            Breakdown{Commits: 1, CommitPercent: 25, Additions: 8, Deletions: 2, LinesPercent: 25},
		AI:               Breakdown{Commits: 3, CommitPercent: 75, Additions: 25, Deletions: 5, LinesPercent: 75},
		Implementers: []ModelCount{
			{Model: "anthropic/claude-sonnet-5.5", Commits: 2, Percent: 66.67, Additions: 18, Deletions: 4, Lines: 22, LinesPercent: 73.33},
			{Model: "openai/gpt-6-astra", Commits: 1, Percent: 33.33, Additions: 7, Deletions: 1, Lines: 8, LinesPercent: 26.67},
		},
		Planners: []ModelCount{},
		Tools: []ModelCount{
			{Model: "go-test", Commits: 3, Percent: 100, Additions: 25, Deletions: 5, Lines: 30, LinesPercent: 100},
		},
		Trends: []TrendBucket{
			{Period: "2026-W02", TotalCommits: 2, AICommits: 1, HumanCommits: 1, AICommitPercent: 50, Additions: 10, Deletions: 2, AILines: 8, TotalLines: 12, AILinesPercent: 66.67},
			{Period: "2026-W03", TotalCommits: 2, AICommits: 2, HumanCommits: 0, AICommitPercent: 100, Additions: 23, Deletions: 5, AILines: 28, TotalLines: 28, AILinesPercent: 100},
		},
		Repos: []RepoSummary{
			{RepoName: "alpha", TotalCommits: 2, AICommits: 1, HumanCommits: 1, AICommitPercent: 50, Additions: 10, Deletions: 2, TotalLines: 12},
			{RepoName: "beta", TotalCommits: 2, AICommits: 2, HumanCommits: 0, AICommitPercent: 100, Additions: 23, Deletions: 5, TotalLines: 28},
		},
	}

	var plainBuf, colorBuf bytes.Buffer
	if err := RenderTerminal(&plainBuf, rep, false); err != nil {
		t.Fatalf("RenderTerminal plain failed: %v", err)
	}
	if err := RenderTerminal(&colorBuf, rep, true); err != nil {
		t.Fatalf("RenderTerminal color failed: %v", err)
	}

	plainOut := plainBuf.String()
	colorOut := colorBuf.String()
	if strings.Contains(plainOut, "\x1b[") {
		t.Errorf("plain terminal output contained ANSI escape")
	}
	for _, want := range []string{
		"Top Verification Tools",
		"go-test",
		"+18 / -4",
		"AI Ratio Trend (Weekly)",
		"▅",
		"█",
		"Repository Breakdown",
		"alpha",
		"beta",
	} {
		if !strings.Contains(plainOut, want) {
			t.Errorf("plain terminal output missing %q:\n%s", want, plainOut)
		}
	}

	ansiRe := regexp.MustCompile(`\x1b\[[0-9;]*m`)
	if stripped := ansiRe.ReplaceAllString(colorOut, ""); stripped != plainOut {
		t.Errorf("stripANSI(color) != plain!\n--- stripped ---\n%s\n--- plain ---\n%s", stripped, plainOut)
	}
}

func TestRenderMarkdown_F15ToF17(t *testing.T) {
	t.Parallel()

	if err := RenderMarkdown(nil, &Report{}); err == nil {
		t.Error("expected error on nil writer")
	}

	rep := &Report{
		RepoName:         "org|repo",
		RevRange:         "v0.1.0..HEAD",
		TrendGranularity: "month",
		Normalized:       true,
		TotalCommits:     2,
		TotalLines:       10,
		Human:            Breakdown{Commits: 1, CommitPercent: 50, Additions: 4, Deletions: 0, LinesPercent: 40},
		AI:               Breakdown{Commits: 1, CommitPercent: 50, Additions: 5, Deletions: 1, LinesPercent: 60},
		Implementers: []ModelCount{
			{Model: "anthropic/claude-sonnet-5.5", Commits: 1, Percent: 100, Additions: 5, Deletions: 1, Lines: 6, LinesPercent: 100},
		},
		Tools: []ModelCount{
			{Model: "go-test", Commits: 1, Percent: 100, Additions: 5, Deletions: 1, Lines: 6, LinesPercent: 100},
		},
		Trends: []TrendBucket{
			{Period: "2026-02", TotalCommits: 2, AICommits: 1, HumanCommits: 1, AICommitPercent: 50, Additions: 9, Deletions: 1, AILines: 6, TotalLines: 10, AILinesPercent: 60},
		},
		Repos: []RepoSummary{
			{RepoName: "alpha|one", TotalCommits: 2, AICommits: 1, AICommitPercent: 50, TotalLines: 10, AILinesPercent: 60},
		},
	}

	var buf bytes.Buffer
	if err := RenderMarkdown(&buf, rep); err != nil {
		t.Fatalf("RenderMarkdown failed: %v", err)
	}
	out := buf.String()
	if strings.Contains(out, "\x1b[") {
		t.Errorf("RenderMarkdown emitted ANSI escapes:\n%s", out)
	}
	if strings.Contains(out, "NaN") || strings.Contains(out, "Inf") {
		t.Errorf("RenderMarkdown emitted NaN/Inf:\n%s", out)
	}
	for _, want := range []string{
		"# AI Provenance Report — org|repo",
		"## Summary",
		"## Repositories",
		`alpha\|one`,
		"### Top Implementer Models",
		"### Top Verification Tools",
		"go-test",
		"## AI Ratio Trend (Monthly)",
		"2026-02",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Markdown output missing %q:\n%s", want, out)
		}
	}
}

func TestRenderSVG_M4ToolsTrendsReposAndShields(t *testing.T) {
	t.Parallel()

	// 1) Single-bucket trend + Tools + Repos across all themes
	rep := &Report{
		RepoName:         `foo & <bar> "baz"`,
		TrendGranularity: "month",
		TotalCommits:     3,
		TotalLines:       30,
		Human:            Breakdown{Commits: 1, CommitPercent: 33.33, Additions: 10, Deletions: 0, LinesPercent: 33.33},
		AI:               Breakdown{Commits: 2, CommitPercent: 66.67, Additions: 15, Deletions: 5, LinesPercent: 66.67},
		Implementers:     []ModelCount{{Model: "openai/gpt-6-astra", Commits: 2, Percent: 100}},
		Tools:            []ModelCount{{Model: "go-test", Commits: 2, Percent: 100}},
		Trends:           []TrendBucket{{Period: "2026-02", TotalCommits: 3, AICommits: 2, AICommitPercent: 66.67}},
		Repos:            []RepoSummary{{RepoName: "repo-1", TotalCommits: 3, AICommits: 2, AICommitPercent: 66.67, TotalLines: 30}},
	}

	for _, theme := range []BadgeTheme{ThemeAuto, ThemeDark, ThemeLight} {
		data, err := RenderBadgeSVGWithTheme(rep, theme)
		if err != nil {
			t.Fatalf("RenderBadgeSVGWithTheme(%s) failed: %v", theme, err)
		}
		validateStrictSVG(t, data)
		s := string(data)
		if strings.Contains(s, "NaN") || strings.Contains(s, "Inf") || strings.Contains(s, "textLength") {
			t.Errorf("SVG(%s) contains NaN/Inf/textLength:\n%s", theme, s)
		}
		for _, want := range []string{"TOOLS", "go-test", "AI RATIO TREND", "<polyline", "REPOSITORIES", "repo-1", "&amp;"} {
			if !strings.Contains(s, want) {
				t.Errorf("SVG(%s) missing %q", theme, want)
			}
		}
		if theme == ThemeDark && strings.Contains(s, "#ffffff") {
			t.Errorf("ThemeDark SVG leaked light hex #ffffff")
		}
		if theme == ThemeLight && strings.Contains(s, "#0d1117") {
			t.Errorf("ThemeLight SVG leaked dark hex #0d1117")
		}
	}

	// 2) Multi-bucket trend (>=3 buckets)
	rep.Trends = []TrendBucket{
		{Period: "2026-01", AICommitPercent: 25},
		{Period: "2026-02", AICommitPercent: 50},
		{Period: "2026-03", AICommitPercent: 100},
	}
	multiSVG, err := RenderBadgeSVGWithTheme(rep, ThemeAuto)
	if err != nil {
		t.Fatalf("RenderBadgeSVGWithTheme(multi-bucket) failed: %v", err)
	}
	validateStrictSVG(t, multiSVG)
	if !strings.Contains(string(multiSVG), "2026-01") || !strings.Contains(string(multiSVG), "2026-03") {
		t.Errorf("multi-bucket SVG missing period labels")
	}

	// 3) Shields.io SVG (flat, flat-square, empty, special chars, invalid style)
	for _, style := range []ShieldsStyle{ShieldsFlat, ShieldsFlatSquare} {
		outPath := filepath.Join(t.TempDir(), "shields-"+string(style)+".svg")
		if err := WriteShieldsSVG(outPath, rep, ShieldsOptions{Style: style}); err != nil {
			t.Fatalf("WriteShieldsSVG(%s) failed: %v", style, err)
		}
		b, err := os.ReadFile(outPath)
		if err != nil {
			t.Fatal(err)
		}
		validateStrictSVG(t, b)
		w, h := parseSVGDimensions(t, b)
		if w <= 0 || h != 20 {
			t.Errorf("Shields(%s) dimensions=(%d,%d), want w>0 h=20", style, w, h)
		}
		s := string(b)
		if !strings.Contains(s, "AI") || !strings.Contains(s, "%") || !strings.Contains(s, "&amp;") {
			t.Errorf("Shields(%s) missing expected text/escaping:\n%s", style, s)
		}
		if strings.Contains(s, "NaN") || strings.Contains(s, "Inf") || strings.Contains(s, "textLength") {
			t.Errorf("Shields(%s) contains NaN/Inf/textLength", style)
		}
	}

	// Empty report Shields badge
	emptyShields, err := RenderShieldsSVG(&Report{RepoName: "empty"}, ShieldsOptions{})
	if err != nil {
		t.Fatalf("RenderShieldsSVG(empty) failed: %v", err)
	}
	validateStrictSVG(t, emptyShields)
	if !strings.Contains(string(emptyShields), "0.0% AI (0)") {
		t.Errorf("empty Shields badge unexpected text:\n%s", string(emptyShields))
	}

	if _, err := RenderShieldsSVG(rep, ShieldsOptions{Style: ShieldsStyle("pill")}); err == nil {
		t.Error("expected error for invalid ShieldsStyle")
	}
	if err := WriteShieldsSVG("   ", rep, ShieldsOptions{}); err == nil {
		t.Error("expected error for empty Shields output path")
	}

	// Ensure strict XML helper handles EOF cleanly
	dec := xml.NewDecoder(bytes.NewReader(emptyShields))
	for {
		if _, err := dec.Token(); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatalf("unexpected xml error: %v", err)
		}
	}
}

func canonicalTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(dir)
}

func TestCollectMulti_DeduplicatesDuplicateAndOverlappingRepos(t *testing.T) {
	t.Parallel()

	parent := canonicalTempDir(t)
	r1 := filepath.Join(parent, "repo-one")
	r2 := filepath.Join(parent, "repo-two")
	initTempRepo(t, r1)
	initTempRepo(t, r2)

	writeTestFile(t, filepath.Join(r1, "root.go"), []byte("package main\nfunc main() {}\n"))
	commitWithEnv(t, r1, "Alice", "2026-02-01T10:00:00Z", "chore: init root")

	subDir := filepath.Join(r1, "sub")
	writeTestFile(t, filepath.Join(subDir, "sub.go"), []byte("package sub\nfunc Sub() int {\n\treturn 1\n}\n"))
	commitWithEnv(t, r1, "Alice", "2026-02-02T10:00:00Z",
		"feat: add sub\n\nAssisted-by: pi:claude-sonnet-5.5 [go-test]\nX-Agent-Implementer: anthropic/claude-sonnet-5.5")

	writeTestFile(t, filepath.Join(r2, "two.go"), []byte("package two\nvar X = 1\n"))
	commitWithEnv(t, r2, "Bob", "2026-02-03T10:00:00Z",
		"feat: repo two\n\nAssisted-by: cursor:gpt-6-astra [vitest]\nX-Agent-Implementer: openai/gpt-6-astra")

	// 1) Duplicate same path: r1, r1
	dupRep, err := CollectMulti([]string{r1, r1}, Options{})
	if err != nil {
		t.Fatalf("CollectMulti(r1, r1) failed: %v", err)
	}
	if dupRep.TotalCommits != 2 || dupRep.AI.Commits != 1 || dupRep.Human.Commits != 1 || dupRep.TotalLines != 6 {
		t.Errorf("duplicate repo double-counted: %+v", dupRep)
	}
	if len(dupRep.Repos) != 1 || dupRep.RepoName != "repo-one" {
		t.Errorf("expected 1 RepoSummary named repo-one, got name=%q repos=%+v", dupRep.RepoName, dupRep.Repos)
	}

	// 2) Overlapping subdir: r1, r1/sub and reversed r1/sub, r1
	subFirstRep, err := CollectMulti([]string{subDir, r1}, Options{})
	if err != nil {
		t.Fatalf("CollectMulti(r1/sub, r1) failed: %v", err)
	}
	if subFirstRep.TotalCommits != 2 || subFirstRep.TotalLines != 6 || len(subFirstRep.Repos) != 1 {
		t.Errorf("overlapping subdir double-counted: %+v", subFirstRep)
	}
	cleanR1 := filepath.Clean(r1)
	if !strings.EqualFold(filepath.Clean(subFirstRep.Repos[0].RepoDir), cleanR1) {
		t.Errorf("RepoDir = %q, want resolved toplevel %q (not subdir)", subFirstRep.Repos[0].RepoDir, cleanR1)
	}

	// 3) Mixed duplicate + distinct repos preserves first occurrence order
	mixRep, err := CollectMulti([]string{r1, subDir, r2, r1}, Options{})
	if err != nil {
		t.Fatalf("CollectMulti(mixed) failed: %v", err)
	}
	if mixRep.TotalCommits != 3 || mixRep.AI.Commits != 2 || mixRep.Human.Commits != 1 || mixRep.TotalLines != 8 {
		t.Errorf("mixed CollectMulti counts mismatch: %+v", mixRep)
	}
	if len(mixRep.Repos) != 2 || mixRep.Repos[0].RepoName != "repo-one" || mixRep.Repos[1].RepoName != "repo-two" {
		t.Errorf("mixed Repos order/count mismatch: %+v", mixRep.Repos)
	}

	// 4) Windows case-insensitive duplicate path
	if runtime.GOOS == "windows" {
		caseRep, err := CollectMulti([]string{strings.ToLower(r1), strings.ToUpper(r1)}, Options{})
		if err != nil {
			t.Fatalf("CollectMulti(case variants) failed: %v", err)
		}
		if caseRep.TotalCommits != 2 || len(caseRep.Repos) != 1 {
			t.Errorf("Windows case variant double-counted: %+v", caseRep)
		}
	}

	// 5) Symlink duplicate path (best-effort on Windows if symlink creation is permitted)
	linkDir := filepath.Join(parent, "repo-one-link")
	if err := os.Symlink(r1, linkDir); err == nil {
		symRep, err := CollectMulti([]string{r1, linkDir}, Options{})
		if err != nil {
			t.Fatalf("CollectMulti(symlink) failed: %v", err)
		}
		if symRep.TotalCommits != 2 || len(symRep.Repos) != 1 {
			t.Errorf("symlink variant double-counted: %+v", symRep)
		}
	}

	// 6) Distinct submodule inside r1 MUST remain distinct (not deduplicated with r1)
	submodSource := filepath.Join(parent, "submod-src")
	initTempRepo(t, submodSource)
	writeTestFile(t, filepath.Join(submodSource, "mod.go"), []byte("package submod\n"))
	commitWithEnv(t, submodSource, "Alice", "2026-02-04T10:00:00Z", "chore: submod")
	runGitTest(t, r1, nil, "-c", "protocol.file.allow=always", "submodule", "add", submodSource, "deps/submod")
	runGitTest(t, r1, nil, "commit", "-m", "chore: add submodule")

	submodDir := filepath.Join(r1, "deps", "submod")
	submodRep, err := CollectMulti([]string{r1, submodDir}, Options{})
	if err != nil {
		t.Fatalf("CollectMulti(r1, submodule) failed: %v", err)
	}
	if len(submodRep.Repos) != 2 {
		t.Errorf("expected parent repo and submodule to remain distinct (2 repos), got %+v", submodRep.Repos)
	}
	if submodRep.TotalCommits != 4 {
		t.Errorf("expected 3 commits in r1 + 1 commit in submodule = 4, got %d", submodRep.TotalCommits)
	}
}

func TestRenderMarkdown_ZeroCommitsAndZeroLOC(t *testing.T) {
	t.Parallel()

	// 1) 0 commits, 0 LOC
	var emptyBuf bytes.Buffer
	if err := RenderMarkdown(&emptyBuf, &Report{RepoName: "empty-repo"}); err != nil {
		t.Fatalf("RenderMarkdown(empty) failed: %v", err)
	}
	emptyMD := emptyBuf.String()
	wantEmptyRow := "| **Total** | **0** | **0.0%** | **+0** | **-0** | **0.0%** |"
	if !strings.Contains(emptyMD, wantEmptyRow) {
		t.Errorf("empty Markdown missing %q:\n%s", wantEmptyRow, emptyMD)
	}
	if strings.Contains(emptyMD, "100.0%") {
		t.Errorf("empty Markdown must not emit 100.0%%:\n%s", emptyMD)
	}

	// 2) Binary-only repo (>0 commits, 0 LOC)
	binRepo := filepath.Join(t.TempDir(), "bin-only")
	initTempRepo(t, binRepo)
	writeTestFile(t, filepath.Join(binRepo, "asset.bin"), []byte{0x00, 0x01, 0x02, 0xff})
	commitWithEnv(t, binRepo, "Alice", "2026-02-01T10:00:00Z",
		"chore: add binary\n\nAssisted-by: pi:gpt-6-astra\nX-Agent-Implementer: openai/gpt-6-astra")

	binRep, err := Collect(binRepo, Options{})
	if err != nil {
		t.Fatalf("Collect(bin-only) failed: %v", err)
	}
	var binBuf bytes.Buffer
	if err := RenderMarkdown(&binBuf, binRep); err != nil {
		t.Fatalf("RenderMarkdown(bin-only) failed: %v", err)
	}
	binMD := binBuf.String()
	wantBinRow := "| **Total** | **1** | **100.0%** | **+0** | **-0** | **0.0%** |"
	if !strings.Contains(binMD, wantBinRow) {
		t.Errorf("binary-only Markdown missing %q:\n%s", wantBinRow, binMD)
	}
}

func TestRenderSVG_NaNAndInfGuards(t *testing.T) {
	t.Parallel()

	nan := math.NaN()
	posInf := math.Inf(1)
	negInf := math.Inf(-1)

	rep := &Report{
		RepoName:         "nan-inf-repo",
		TrendGranularity: "month",
		TotalCommits:     3,
		TotalLines:       20,
		AI: Breakdown{
			Commits:       2,
			CommitPercent: nan,
			Additions:     12,
			Deletions:     3,
			LinesPercent:  posInf,
		},
		Human: Breakdown{
			Commits:       1,
			CommitPercent: negInf,
			Additions:     5,
			Deletions:     0,
			LinesPercent:  nan,
		},
		Implementers: []ModelCount{
			{Model: "anthropic/claude-sonnet-5.5", Commits: 2, Percent: nan, LinesPercent: posInf},
			{Model: "openai/gpt-6-astra", Commits: 1, Percent: posInf, LinesPercent: negInf},
		},
		Planners: []ModelCount{
			{Model: "openai/o3", Commits: 1, Percent: negInf},
		},
		Trends: []TrendBucket{
			{Period: "2026-01", TotalCommits: 1, AICommits: 1, AICommitPercent: nan, AILinesPercent: posInf},
			{Period: "2026-02", TotalCommits: 2, AICommits: 1, AICommitPercent: posInf, AILinesPercent: negInf},
		},
		Repos: []RepoSummary{
			{RepoName: "repo-a", TotalCommits: 3, AICommits: 2, AICommitPercent: nan, TotalLines: 20, AILinesPercent: posInf},
		},
	}

	for _, theme := range []BadgeTheme{ThemeAuto, ThemeDark, ThemeLight} {
		svg, err := RenderBadgeSVGWithTheme(rep, theme)
		if err != nil {
			t.Fatalf("RenderBadgeSVGWithTheme(%s) failed: %v", theme, err)
		}
		validateStrictSVG(t, svg)
		s := string(svg)
		if strings.Contains(s, "NaN") || strings.Contains(s, "Inf") {
			t.Errorf("RenderBadgeSVGWithTheme(%s) emitted NaN/Inf:\n%s", theme, s)
		}
	}

	for _, pct := range []float64{nan, posInf, negInf} {
		shieldsRep := &Report{
			RepoName:     "shields-nan",
			TotalCommits: 2,
			AI:           Breakdown{Commits: 1, CommitPercent: pct},
		}
		for _, style := range []ShieldsStyle{ShieldsFlat, ShieldsFlatSquare} {
			svg, err := RenderShieldsSVG(shieldsRep, ShieldsOptions{Style: style})
			if err != nil {
				t.Fatalf("RenderShieldsSVG(%s, %v) failed: %v", style, pct, err)
			}
			validateStrictSVG(t, svg)
			s := string(svg)
			if strings.Contains(s, "NaN") || strings.Contains(s, "Inf") {
				t.Errorf("RenderShieldsSVG(%s, %v) emitted NaN/Inf:\n%s", style, pct, s)
			}
		}
	}

	var termBuf, mdBuf bytes.Buffer
	if err := RenderTerminal(&termBuf, rep, false); err != nil {
		t.Fatalf("RenderTerminal failed: %v", err)
	}
	if strings.Contains(termBuf.String(), "NaN") || strings.Contains(termBuf.String(), "Inf") {
		t.Errorf("RenderTerminal emitted NaN/Inf:\n%s", termBuf.String())
	}
	if err := RenderMarkdown(&mdBuf, rep); err != nil {
		t.Fatalf("RenderMarkdown failed: %v", err)
	}
	if strings.Contains(mdBuf.String(), "NaN") || strings.Contains(mdBuf.String(), "Inf") {
		t.Errorf("RenderMarkdown emitted NaN/Inf:\n%s", mdBuf.String())
	}
}

func TestCollectMulti_MetadataDirsAndWindowsJunctions(t *testing.T) {
	t.Parallel()

	parent := canonicalTempDir(t)
	r1 := filepath.Join(parent, "repo-one")
	initTempRepo(t, r1)

	writeTestFile(t, filepath.Join(r1, "root.go"), []byte("package main\nfunc main() {}\n"))
	commitWithEnv(t, r1, "Alice", "2026-02-01T10:00:00Z", "chore: init root")

	subDir := filepath.Join(r1, "sub")
	writeTestFile(t, filepath.Join(subDir, "sub.go"), []byte("package sub\nfunc Sub() int {\n\treturn 1\n}\n"))
	commitWithEnv(t, r1, "Alice", "2026-02-02T10:00:00Z",
		"feat: add sub\n\nAssisted-by: pi:claude-sonnet-5.5 [go-test]\nX-Agent-Implementer: anthropic/claude-sonnet-5.5")

	cleanR1 := filepath.Clean(r1)
	bareDir := filepath.Join(parent, "alpha-bare.git")
	runGitTest(t, parent, nil, "clone", "--bare", r1, bareDir)
	cleanBare := filepath.Clean(bareDir)

	// 1) Cross-platform .git, .git/refs, and bare.git/refs ordering + single-repo Collect names
	metaCases := []struct {
		name     string
		inputs   []string
		wantName string
		wantDir  string
	}{
		{
			name:     "dot-git-before-root",
			inputs:   []string{filepath.Join(r1, ".git"), r1},
			wantName: "repo-one",
			wantDir:  cleanR1,
		},
		{
			name:     "dot-git-refs-before-root",
			inputs:   []string{filepath.Join(r1, ".git", "refs"), r1},
			wantName: "repo-one",
			wantDir:  cleanR1,
		},
		{
			name:     "bare-refs-before-bare-root",
			inputs:   []string{filepath.Join(bareDir, "refs"), bareDir},
			wantName: "alpha-bare.git",
			wantDir:  cleanBare,
		},
	}
	for _, tc := range metaCases {
		rep, err := CollectMulti(tc.inputs, Options{})
		if err != nil {
			t.Fatalf("%s: CollectMulti(%v) failed: %v", tc.name, tc.inputs, err)
		}
		if len(rep.Repos) != 1 {
			t.Fatalf("%s: expected 1 RepoSummary, got %+v", tc.name, rep.Repos)
		}
		if rep.TotalCommits != 2 {
			t.Errorf("%s: TotalCommits = %d, want 2", tc.name, rep.TotalCommits)
		}
		if rep.RepoName != tc.wantName || rep.Repos[0].RepoName != tc.wantName {
			t.Errorf("%s: RepoName=(%q,%q), want %q", tc.name, rep.RepoName, rep.Repos[0].RepoName, tc.wantName)
		}
		if !strings.EqualFold(filepath.Clean(rep.Repos[0].RepoDir), tc.wantDir) {
			t.Errorf("%s: RepoDir = %q, want %q", tc.name, rep.Repos[0].RepoDir, tc.wantDir)
		}
	}

	for _, single := range []struct {
		dir      string
		wantName string
	}{
		{filepath.Join(r1, ".git"), "repo-one"},
		{filepath.Join(r1, ".git", "refs"), "repo-one"},
		{filepath.Join(bareDir, "refs"), "alpha-bare.git"},
	} {
		rep, err := Collect(single.dir, Options{})
		if err != nil {
			t.Fatalf("Collect(%q) failed: %v", single.dir, err)
		}
		if rep.RepoName != single.wantName || rep.TotalCommits != 2 {
			t.Errorf("Collect(%q) = (name=%q, commits=%d), want (name=%q, commits=2)",
				single.dir, rep.RepoName, rep.TotalCommits, single.wantName)
		}
	}

	// Linked worktree created while r1 has 2 commits.
	wt1 := filepath.Join(parent, "wt1")
	runGitTest(t, r1, nil, "worktree", "add", "-b", "wt-branch", wt1)

	// Submodule added on r1 (3rd commit on r1; wt1 stays at 2 commits).
	submodSource := filepath.Join(parent, "submod-src")
	initTempRepo(t, submodSource)
	writeTestFile(t, filepath.Join(submodSource, "mod.go"), []byte("package submod\n"))
	commitWithEnv(t, submodSource, "Alice", "2026-02-04T10:00:00Z", "chore: submod")
	runGitTest(t, r1, nil, "-c", "protocol.file.allow=always", "submodule", "add", submodSource, "deps/submod")
	runGitTest(t, r1, nil, "commit", "-m", "chore: add submodule")
	submodDir := filepath.Join(r1, "deps", "submod")

	// 2) Deterministic Windows NTFS directory junction tests (NO t.Skip)
	if runtime.GOOS == "windows" {
		mkJunction := func(link, target string) {
			t.Helper()
			out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
			if err != nil {
				t.Fatalf("mklink /J %q %q failed: %v\noutput: %s", link, target, err, string(out))
			}
		}

		alphaJunc := filepath.Join(parent, "alpha-junction")
		subJunc := filepath.Join(parent, "sub-junction")
		bareJunc := filepath.Join(parent, "bare-junction")
		wtJunc := filepath.Join(parent, "wt-junction")
		submodJunc := filepath.Join(parent, "submod-junction")

		mkJunction(alphaJunc, r1)
		mkJunction(subJunc, subDir)
		mkJunction(bareJunc, bareDir)
		mkJunction(wtJunc, wt1)
		mkJunction(submodJunc, submodDir)

		// Junction 1: Repo root junction (both orders)
		for _, pair := range [][]string{{r1, alphaJunc}, {alphaJunc, r1}} {
			rep, err := CollectMulti(pair, Options{})
			if err != nil {
				t.Fatalf("CollectMulti(%v) failed: %v", pair, err)
			}
			if len(rep.Repos) != 1 || rep.TotalCommits != 3 || rep.RepoName != "repo-one" {
				t.Errorf("repo root junction %v double-counted or misnamed: repos=%+v total=%d name=%q",
					pair, rep.Repos, rep.TotalCommits, rep.RepoName)
			}
			if !strings.EqualFold(filepath.Clean(rep.Repos[0].RepoDir), cleanR1) {
				t.Errorf("repo root junction %v RepoDir = %q, want %q", pair, rep.Repos[0].RepoDir, cleanR1)
			}
		}

		// Junction 2: Subdir inside repo root junction
		repSubInJunc, err := CollectMulti([]string{filepath.Join(alphaJunc, "sub"), r1}, Options{})
		if err != nil {
			t.Fatalf("CollectMulti(alpha-junction/sub, r1) failed: %v", err)
		}
		if len(repSubInJunc.Repos) != 1 || repSubInJunc.TotalCommits != 3 || !strings.EqualFold(filepath.Clean(repSubInJunc.Repos[0].RepoDir), cleanR1) {
			t.Errorf("subdir inside junction failed: %+v", repSubInJunc)
		}

		// Junction 3: Direct junction to repo subdirectory
		repDirectSubJunc, err := CollectMulti([]string{subJunc, r1}, Options{})
		if err != nil {
			t.Fatalf("CollectMulti(sub-junction, r1) failed: %v", err)
		}
		if len(repDirectSubJunc.Repos) != 1 || repDirectSubJunc.TotalCommits != 3 || !strings.EqualFold(filepath.Clean(repDirectSubJunc.Repos[0].RepoDir), cleanR1) {
			t.Errorf("direct subdir junction failed: %+v", repDirectSubJunc)
		}

		// Junction 4: Junction to bare repo (both orders)
		for _, pair := range [][]string{{bareJunc, bareDir}, {bareDir, bareJunc}} {
			rep, err := CollectMulti(pair, Options{})
			if err != nil {
				t.Fatalf("CollectMulti(%v) failed: %v", pair, err)
			}
			if len(rep.Repos) != 1 || rep.TotalCommits != 2 || rep.RepoName != "alpha-bare.git" {
				t.Errorf("bare junction %v failed: repos=%+v total=%d name=%q", pair, rep.Repos, rep.TotalCommits, rep.RepoName)
			}
			if !strings.EqualFold(filepath.Clean(rep.Repos[0].RepoDir), cleanBare) {
				t.Errorf("bare junction %v RepoDir = %q, want %q", pair, rep.Repos[0].RepoDir, cleanBare)
			}
		}

		// Junction 5: Junction to linked worktree
		for _, pair := range [][]string{{wtJunc, r1}, {wtJunc, wt1}} {
			rep, err := CollectMulti(pair, Options{})
			if err != nil {
				t.Fatalf("CollectMulti(%v) failed: %v", pair, err)
			}
			if len(rep.Repos) != 1 || rep.TotalCommits != 2 {
				t.Errorf("worktree junction %v double-counted: repos=%+v total=%d", pair, rep.Repos, rep.TotalCommits)
			}
		}

		// Junction 6: Junction to submodule MUST remain 2 distinct repos
		repSubmod, err := CollectMulti([]string{submodJunc, r1}, Options{})
		if err != nil {
			t.Fatalf("CollectMulti(submod-junction, r1) failed: %v", err)
		}
		if len(repSubmod.Repos) != 2 || repSubmod.TotalCommits != 4 {
			t.Errorf("submodule junction must stay 2 distinct repos with 4 total commits, got repos=%+v total=%d",
				repSubmod.Repos, repSubmod.TotalCommits)
		}
	}
}

func TestCollect_AssistedByHarnessWithoutXAgentHarness(t *testing.T) {
	t.Parallel()

	repoDir := filepath.Join(t.TempDir(), "kernel-assisted-harness")
	initTempRepo(t, repoDir)

	writeTestFile(t, filepath.Join(repoDir, "k1.c"), []byte("int k1(void) { return 1; }\n"))
	commitWithEnv(t, repoDir, "Linus", "2026-02-01T10:00:00Z",
		"feat: pure assisted-by\n\nAssisted-by: claude-code:claude-sonnet-5.5 [make]")

	writeTestFile(t, filepath.Join(repoDir, "k2.c"), []byte("int k2(void) { return 2; }\n"))
	commitWithEnv(t, repoDir, "Linus", "2026-02-02T10:00:00Z",
		"feat: alias and multi assisted-by\n\nAssisted-by: claude:claude-sonnet-5.5\nAssisted-by: claude-code:gpt-6-astra")

	rawRep, err := Collect(repoDir, Options{Normalize: false, TopN: 10})
	if err != nil {
		t.Fatalf("Collect raw failed: %v", err)
	}
	if len(rawRep.Harnesses) != 2 {
		t.Fatalf("expected 2 raw harnesses (claude-code, claude), got %+v", rawRep.Harnesses)
	}

	normRep, err := Collect(repoDir, Options{Normalize: true, TopN: 10})
	if err != nil {
		t.Fatalf("Collect normalized failed: %v", err)
	}
	if len(normRep.Harnesses) != 1 || normRep.Harnesses[0].Model != "claude-code" || normRep.Harnesses[0].Commits != 2 {
		t.Fatalf("expected 1 normalized harness claude-code with 2 commits (no double count), got %+v", normRep.Harnesses)
	}
}

func TestRenderMarkdown_EscapesScopeTokens(t *testing.T) {
	t.Parallel()

	rep := &Report{
		RepoName:     "repo",
		RevRange:     "v0.1.0..HEAD\n## InjectedHeading",
		Author:       "Alice\n> InjectedQuote",
		Since:        "2026-01-01\r\n> Split",
		TotalCommits: 1,
		TotalLines:   1,
	}
	var buf bytes.Buffer
	if err := RenderMarkdown(&buf, rep); err != nil {
		t.Fatalf("RenderMarkdown failed: %v", err)
	}
	out := buf.String()
	if strings.Contains(out, "\n> InjectedQuote") || strings.Contains(out, "\n## InjectedHeading") || strings.Contains(out, "\n> Split") {
		t.Fatalf("Markdown scope blockquote split by unescaped newline:\n%s", out)
	}
}
