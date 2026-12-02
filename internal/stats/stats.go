package stats

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/XYZ1024-alt/git-by/internal/provenance"
)

// Options configures repository provenance collection.
type Options struct {
	Since            string   // optional --since=<date>
	Until            string   // optional --until=<date>
	RevRange         string   // optional revision or range (e.g. "v0.1.0..HEAD")
	Paths            []string // optional pathspecs passed after "--"
	Author           string   // optional --author=<pattern>
	TrendGranularity string   // "", "week", or "month"
	Normalize        bool     // canonicalize model provider prefixes and harness versions
	Repos            []string // optional multi-repo directories (used by CollectMulti)
	TopN             int      // default 5 when <= 0
}

// ModelCount represents commit and LOC participation metrics for a single model, harness, or tool.
type ModelCount struct {
	Model        string  `json:"model"`
	Commits      int     `json:"commits"`
	Percent      float64 `json:"percent"`
	Additions    int     `json:"additions"`
	Deletions    int     `json:"deletions"`
	Lines        int     `json:"lines"`
	LinesPercent float64 `json:"lines_percent"`
}

// Breakdown holds commit and line-change totals and percentages for Human or AI commits.
type Breakdown struct {
	Commits       int     `json:"commits"`
	CommitPercent float64 `json:"commit_percent"`
	Additions     int     `json:"additions"`
	Deletions     int     `json:"deletions"`
	LinesPercent  float64 `json:"lines_percent"`
}

// TrendBucket summarizes Human vs AI commit and LOC metrics for a single time period.
type TrendBucket struct {
	Period          string  `json:"period"`
	TotalCommits    int     `json:"total_commits"`
	AICommits       int     `json:"ai_commits"`
	HumanCommits    int     `json:"human_commits"`
	AICommitPercent float64 `json:"ai_commit_percent"`
	Additions       int     `json:"additions"`
	Deletions       int     `json:"deletions"`
	AILines         int     `json:"ai_lines"`
	TotalLines      int     `json:"total_lines"`
	AILinesPercent  float64 `json:"ai_lines_percent"`
}

// RepoSummary summarizes Human vs AI provenance metrics for one repository in a multi-repo report.
type RepoSummary struct {
	RepoName        string  `json:"repo_name"`
	RepoDir         string  `json:"repo_dir,omitempty"`
	TotalCommits    int     `json:"total_commits"`
	AICommits       int     `json:"ai_commits"`
	HumanCommits    int     `json:"human_commits"`
	AICommitPercent float64 `json:"ai_commit_percent"`
	Additions       int     `json:"additions"`
	Deletions       int     `json:"deletions"`
	TotalLines      int     `json:"total_lines"`
	AILines         int     `json:"ai_lines"`
	AILinesPercent  float64 `json:"ai_lines_percent"`
}

// Report summarizes Human vs AI commit provenance and per-role leaderboards.
type Report struct {
	RepoName         string        `json:"repo_name"`
	Since            string        `json:"since,omitempty"`
	Until            string        `json:"until,omitempty"`
	RevRange         string        `json:"rev_range,omitempty"`
	Author           string        `json:"author,omitempty"`
	Paths            []string      `json:"paths,omitempty"`
	TrendGranularity string        `json:"trend_granularity,omitempty"`
	TotalCommits     int           `json:"total_commits"`
	TotalLines       int           `json:"total_lines"`
	Human            Breakdown     `json:"human"`
	AI               Breakdown     `json:"ai"`
	Implementers     []ModelCount  `json:"implementers"`
	Planners         []ModelCount  `json:"planners"`
	Orchestrators    []ModelCount  `json:"orchestrators,omitempty"`
	Reviewers        []ModelCount  `json:"reviewers,omitempty"`
	Committers       []ModelCount  `json:"committers,omitempty"`
	Harnesses        []ModelCount  `json:"harnesses,omitempty"`
	Tools            []ModelCount  `json:"tools,omitempty"`
	Trends           []TrendBucket `json:"trends,omitempty"`
	Repos            []RepoSummary `json:"repos,omitempty"`
	Normalized       bool          `json:"normalized"`
}

// ParseTrendGranularity parses "" (disabled), "week"/"weekly", or "month"/"monthly".
func ParseTrendGranularity(s string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "":
		return "", nil
	case "week", "weekly":
		return "week", nil
	case "month", "monthly":
		return "month", nil
	default:
		return "", fmt.Errorf("invalid trend granularity %q (expected week or month)", s)
	}
}

const (
	commitStartMarker = "\x00GITBY_COMMIT_START\x00"
	bodyEndMarker     = "\x00GITBY_BODY_END\x00"

	streamBufSize      = 64 * 1024
	maxRetainedBodyCap = 256 * 1024
)

var (
	commitStartMarkerBytes = []byte(commitStartMarker)
	bodyEndMarkerBytes     = []byte(bodyEndMarker)
	numstatDashBytes       = []byte("-")
)

// Collect analyzes non-merge commit history in repoDir and computes AI provenance statistics.
func Collect(repoDir string, opts Options) (*Report, error) {
	if strings.TrimSpace(repoDir) == "" && len(opts.Repos) > 0 {
		return CollectMulti(opts.Repos, opts)
	}
	if _, err := ParseTrendGranularity(opts.TrendGranularity); err != nil {
		return nil, err
	}
	revRange := strings.TrimSpace(opts.RevRange)
	if strings.HasPrefix(revRange, "-") {
		return nil, fmt.Errorf("invalid revision range %q: cannot start with '-'", revRange)
	}

	absRepoDir, _, _, err := validateGitRepoDir(repoDir)
	if err != nil {
		return nil, err
	}

	topN := opts.TopN
	if topN <= 0 {
		topN = 5
	}
	trendGran, _ := ParseTrendGranularity(opts.TrendGranularity)
	cleanPaths := sanitizePaths(opts.Paths)

	acc := newStatsAccumulator(trendGran, opts.Normalize)
	summary, err := collectInto(absRepoDir, opts, acc)
	if err != nil {
		return nil, err
	}

	report := acc.finalizeReport(summary.RepoName, opts, cleanPaths, topN)
	return report, nil
}

// CollectMulti aggregates non-merge commit provenance across multiple repositories.
// Raw per-model, harness, tool, and trend counts are combined before TopN truncation.
func CollectMulti(repoDirs []string, opts Options) (*Report, error) {
	if len(repoDirs) == 0 {
		return nil, errors.New("no repositories specified")
	}
	trendGran, err := ParseTrendGranularity(opts.TrendGranularity)
	if err != nil {
		return nil, err
	}
	revRange := strings.TrimSpace(opts.RevRange)
	if strings.HasPrefix(revRange, "-") {
		return nil, fmt.Errorf("invalid revision range %q: cannot start with '-'", revRange)
	}

	absDirs := make([]string, 0, len(repoDirs))
	seen := make(map[string]struct{}, len(repoDirs))
	for _, dir := range repoDirs {
		_, rootDir, canonicalKey, err := validateGitRepoDir(dir)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[canonicalKey]; dup {
			continue
		}
		seen[canonicalKey] = struct{}{}
		absDirs = append(absDirs, rootDir)
	}

	topN := opts.TopN
	if topN <= 0 {
		topN = 5
	}
	cleanPaths := sanitizePaths(opts.Paths)
	acc := newStatsAccumulator(trendGran, opts.Normalize)
	summaries := make([]RepoSummary, 0, len(absDirs))

	for _, absDir := range absDirs {
		summary, err := collectInto(absDir, opts, acc)
		if err != nil {
			return nil, err
		}
		summaries = append(summaries, summary)
	}

	repoLabel := fmt.Sprintf("multi-repo (%d)", len(summaries))
	if len(summaries) == 1 {
		repoLabel = summaries[0].RepoName
	}
	report := acc.finalizeReport(repoLabel, opts, cleanPaths, topN)
	report.Repos = summaries
	return report, nil
}

func validateGitRepoDir(repoDir string) (absRepoDir string, rootDir string, canonicalKey string, err error) {
	raw := strings.TrimSpace(repoDir)
	if raw == "" {
		raw = "."
	}
	absRepoDir, err = filepath.Abs(raw)
	if err != nil {
		return "", "", "", fmt.Errorf("resolve repo path %q: %w", repoDir, err)
	}
	info, err := os.Stat(absRepoDir)
	if err != nil {
		return "", "", "", fmt.Errorf("stat repo path %q: %w", absRepoDir, err)
	}
	if !info.IsDir() {
		return "", "", "", fmt.Errorf("repo path %q is not a directory", absRepoDir)
	}

	// 1. Resolve canonical worktree root if inside a worktree.
	var topLevel string
	if topOut, _, topErr := runGit(absRepoDir, "rev-parse", "--show-toplevel"); topErr == nil {
		if topRaw := strings.TrimSpace(string(topOut)); topRaw != "" {
			topLevel = resolveGitPath(absRepoDir, topRaw)
		}
	}

	// 2. Resolve canonical .git directory (--absolute-git-dir dereferences POSIX symlinks
	//    and Windows NTFS junctions even for subdirs, bare repos, and .git metadata dirs).
	var absGitDir string
	if absOut, _, absErr := runGit(absRepoDir, "rev-parse", "--absolute-git-dir"); absErr == nil {
		absRaw := strings.TrimSpace(string(absOut))
		if absRaw != "" && absRaw != "--absolute-git-dir" {
			absGitDir = resolveGitPath(absRepoDir, absRaw)
		}
	}
	if absGitDir == "" {
		// Fallback for Git < 2.13: prefer resolving --git-dir from topLevel when available
		// so relative paths like "../.git" are not joined onto a Windows junction subdir.
		baseDir := absRepoDir
		if topLevel != "" {
			baseDir = topLevel
		}
		gdOut, gdStderr, gdErr := runGit(baseDir, "rev-parse", "--git-dir")
		if gdErr != nil {
			msg := strings.TrimSpace(gdStderr)
			if msg == "" {
				msg = gdErr.Error()
			}
			return "", "", "", fmt.Errorf("not a git repository (%s): %s", absRepoDir, msg)
		}
		gdRaw := strings.TrimSpace(string(gdOut))
		if gdRaw == "" {
			return "", "", "", fmt.Errorf("not a git repository (%s): empty git-dir", absRepoDir)
		}
		absGitDir = resolveGitPath(baseDir, gdRaw)
	}

	// 3. Resolve --git-common-dir from inside the canonicalized absGitDir so relative
	//    outputs ("." or "../..") always resolve against the real repository location.
	commonPath := absGitDir
	if commonOut, _, commonErr := runGit(absGitDir, "rev-parse", "--git-common-dir"); commonErr == nil {
		commonRaw := strings.TrimSpace(string(commonOut))
		if commonRaw != "" && commonRaw != "--git-common-dir" {
			commonPath = resolveGitPath(absGitDir, commonRaw)
		}
	}

	canonicalKey = commonPath
	if runtime.GOOS == "windows" {
		canonicalKey = strings.ToLower(canonicalKey)
	}

	// 4. Determine canonical repository root directory (fixes Defect 1C for .git / bare.git/refs
	//    and bare-junction inputs).
	if topLevel != "" {
		rootDir = topLevel
	} else {
		rootDir = deriveRootFromGitDir(absGitDir, commonPath)
	}

	return absRepoDir, rootDir, canonicalKey, nil
}

func resolveGitPath(baseDir, rawPath string) string {
	p := filepath.FromSlash(strings.TrimSpace(rawPath))
	if !filepath.IsAbs(p) {
		p = filepath.Join(baseDir, p)
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if eval, err := filepath.EvalSymlinks(p); err == nil {
		p = eval
	}
	return filepath.Clean(p)
}

func deriveRootFromGitDir(absGitDir, commonPath string) string {
	if bareOut, _, bareErr := runGit(absGitDir, "rev-parse", "--is-bare-repository"); bareErr == nil {
		if strings.EqualFold(strings.TrimSpace(string(bareOut)), "true") {
			return absGitDir
		}
	}
	if filepath.Base(absGitDir) == ".git" {
		return filepath.Dir(absGitDir)
	}
	// Linked worktree gitdir (e.g. repo/.git/worktrees/wt1) stores "<worktree>/.git" in gitdir file.
	if rawGitdir, err := os.ReadFile(filepath.Join(absGitDir, "gitdir")); err == nil {
		target := strings.TrimSpace(string(rawGitdir))
		if target != "" {
			resolvedTarget := resolveGitPath(absGitDir, target)
			if filepath.Base(resolvedTarget) == ".git" {
				wtRoot := filepath.Dir(resolvedTarget)
				if info, statErr := os.Stat(wtRoot); statErr == nil && info.IsDir() {
					return wtRoot
				}
			}
		}
	}
	if filepath.Base(commonPath) == ".git" {
		return filepath.Dir(commonPath)
	}
	return absGitDir
}

func sanitizePaths(paths []string) []string {
	if len(paths) == 0 {
		return nil
	}
	var out []string
	for _, p := range paths {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		out = append(out, filepath.ToSlash(trimmed))
	}
	return out
}

type modelStat struct {
	commits   int
	additions int
	deletions int
}

type trendAcc struct {
	totalCommits int
	aiCommits    int
	humanCommits int
	additions    int
	deletions    int
	aiLines      int
	totalLines   int
}

type statsAccumulator struct {
	trendGran string
	normalize bool

	totalCommits int
	totalLines   int
	human        Breakdown
	ai           Breakdown

	impls     map[string]modelStat
	plans     map[string]modelStat
	orchs     map[string]modelStat
	revs      map[string]modelStat
	comms     map[string]modelStat
	harnesses map[string]modelStat
	tools     map[string]modelStat
	trends    map[string]*trendAcc
}

func newStatsAccumulator(trendGran string, normalize bool) *statsAccumulator {
	return &statsAccumulator{
		trendGran: trendGran,
		normalize: normalize,
		impls:     make(map[string]modelStat),
		plans:     make(map[string]modelStat),
		orchs:     make(map[string]modelStat),
		revs:      make(map[string]modelStat),
		comms:     make(map[string]modelStat),
		harnesses: make(map[string]modelStat),
		tools:     make(map[string]modelStat),
		trends:    make(map[string]*trendAcc),
	}
}

func addModelStats(dst map[string]modelStat, items []string, add, del int) {
	for _, item := range items {
		st := dst[item]
		st.commits++
		st.additions += add
		st.deletions += del
		dst[item] = st
	}
}

func normalizeModelsList(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	var out []string
	for _, m := range items {
		norm := provenance.NormalizeModel(m)
		if norm == "" {
			norm = m
		}
		out = appendUnique(out, norm)
	}
	return out
}

func normalizeHarnessesList(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	var out []string
	for _, h := range items {
		norm := provenance.NormalizeHarness(h)
		if norm == "" {
			norm = h
		}
		out = appendUnique(out, norm)
	}
	return out
}

func trendPeriodKey(t time.Time, gran string) string {
	if t.IsZero() || gran == "" {
		return ""
	}
	utc := t.UTC()
	switch gran {
	case "week":
		y, w := utc.ISOWeek()
		return fmt.Sprintf("%04d-W%02d", y, w)
	case "month":
		return utc.Format("2006-01")
	default:
		return ""
	}
}

func collectInto(absRepoDir string, opts Options, acc *statsAccumulator) (RepoSummary, error) {
	repoName := detectRepoName(absRepoDir)
	since := strings.TrimSpace(opts.Since)
	until := strings.TrimSpace(opts.Until)
	author := strings.TrimSpace(opts.Author)
	revRange := strings.TrimSpace(opts.RevRange)
	cleanPaths := sanitizePaths(opts.Paths)

	const logFormat = "%x00GITBY_COMMIT_START%x00%H %cI%x00%an%x00%B%x00GITBY_BODY_END%x00"
	args := []string{
		"--no-pager",
		"log",
		"--no-merges",
		"--no-ext-diff",
		"--numstat",
		"--format=" + logFormat,
	}
	if since != "" {
		args = append(args, "--since="+since)
	}
	if until != "" {
		args = append(args, "--until="+until)
	}
	if author != "" {
		args = append(args, "--author="+author)
	}
	if revRange != "" {
		args = append(args, revRange)
	}
	if len(cleanPaths) > 0 {
		args = append(args, "--")
		args = append(args, cleanPaths...)
	}

	summary := RepoSummary{
		RepoName: repoName,
		RepoDir:  absRepoDir,
	}

	stderr, err := streamGitLog(absRepoDir, args, func(rec commitRecord) {
		commitLines := rec.additions + rec.deletions

		summary.TotalCommits++
		summary.Additions += rec.additions
		summary.Deletions += rec.deletions
		summary.TotalLines += commitLines

		acc.totalCommits++
		acc.totalLines += commitLines

		parsed := parseProvenance(rec.authorName, rec.body)
		if parsed.isAI {
			summary.AICommits++
			summary.AILines += commitLines

			acc.ai.Commits++
			acc.ai.Additions += rec.additions
			acc.ai.Deletions += rec.deletions

			impls := parsed.implementers
			plans := parsed.planners
			orchs := parsed.orchestrators
			revs := parsed.reviewers
			comms := parsed.committers
			harnesses := parsed.harnesses
			tools := parsed.tools

			if acc.normalize {
				impls = normalizeModelsList(impls)
				plans = normalizeModelsList(plans)
				orchs = normalizeModelsList(orchs)
				revs = normalizeModelsList(revs)
				comms = normalizeModelsList(comms)
				harnesses = normalizeHarnessesList(harnesses)
			}

			addModelStats(acc.impls, impls, rec.additions, rec.deletions)
			addModelStats(acc.plans, plans, rec.additions, rec.deletions)
			addModelStats(acc.orchs, orchs, rec.additions, rec.deletions)
			addModelStats(acc.revs, revs, rec.additions, rec.deletions)
			addModelStats(acc.comms, comms, rec.additions, rec.deletions)
			addModelStats(acc.harnesses, harnesses, rec.additions, rec.deletions)
			addModelStats(acc.tools, tools, rec.additions, rec.deletions)
		} else {
			summary.HumanCommits++

			acc.human.Commits++
			acc.human.Additions += rec.additions
			acc.human.Deletions += rec.deletions
		}

		if period := trendPeriodKey(rec.committedAt, acc.trendGran); period != "" {
			tb := acc.trends[period]
			if tb == nil {
				tb = &trendAcc{}
				acc.trends[period] = tb
			}
			tb.totalCommits++
			tb.additions += rec.additions
			tb.deletions += rec.deletions
			tb.totalLines += commitLines
			if parsed.isAI {
				tb.aiCommits++
				tb.aiLines += commitLines
			} else {
				tb.humanCommits++
			}
		}
	})
	if err != nil {
		if (revRange == "" || revRange == "HEAD") && isEmptyRepoStderr(stderr) {
			return summary, nil
		}
		msg := strings.TrimSpace(stderr)
		if msg == "" {
			msg = err.Error()
		}
		return RepoSummary{}, fmt.Errorf("git log failed in %s: %s", absRepoDir, msg)
	}

	if summary.TotalCommits > 0 {
		summary.AICommitPercent = round2(float64(summary.AICommits) / float64(summary.TotalCommits) * 100.0)
	}
	if summary.TotalLines > 0 {
		summary.AILinesPercent = round2(float64(summary.AILines) / float64(summary.TotalLines) * 100.0)
	}
	return summary, nil
}

func (acc *statsAccumulator) finalizeReport(repoName string, opts Options, cleanPaths []string, topN int) *Report {
	report := &Report{
		RepoName:         repoName,
		Since:            strings.TrimSpace(opts.Since),
		Until:            strings.TrimSpace(opts.Until),
		RevRange:         strings.TrimSpace(opts.RevRange),
		Author:           strings.TrimSpace(opts.Author),
		Paths:            cleanPaths,
		TrendGranularity: acc.trendGran,
		TotalCommits:     acc.totalCommits,
		TotalLines:       acc.totalLines,
		Human:            acc.human,
		AI:               acc.ai,
		Implementers:     []ModelCount{},
		Planners:         []ModelCount{},
		Normalized:       acc.normalize,
	}

	if report.TotalCommits == 0 {
		return report
	}

	report.Human.CommitPercent = round2(float64(report.Human.Commits) / float64(report.TotalCommits) * 100.0)
	report.AI.CommitPercent = round2(float64(report.AI.Commits) / float64(report.TotalCommits) * 100.0)

	aiLines := report.AI.Additions + report.AI.Deletions
	humanLines := report.Human.Additions + report.Human.Deletions
	if report.TotalLines > 0 {
		report.Human.LinesPercent = round2(float64(humanLines) / float64(report.TotalLines) * 100.0)
		report.AI.LinesPercent = round2(float64(aiLines) / float64(report.TotalLines) * 100.0)
	}

	report.Implementers = buildLeaderboard(acc.impls, report.AI.Commits, aiLines, topN, false)
	report.Planners = buildLeaderboard(acc.plans, report.AI.Commits, aiLines, topN, false)
	report.Orchestrators = buildLeaderboard(acc.orchs, report.AI.Commits, aiLines, topN, true)
	report.Reviewers = buildLeaderboard(acc.revs, report.AI.Commits, aiLines, topN, true)
	report.Committers = buildLeaderboard(acc.comms, report.AI.Commits, aiLines, topN, true)
	report.Harnesses = buildLeaderboard(acc.harnesses, report.AI.Commits, aiLines, topN, true)
	report.Tools = buildLeaderboard(acc.tools, report.AI.Commits, aiLines, topN, true)

	if len(acc.trends) > 0 {
		periods := make([]string, 0, len(acc.trends))
		for p := range acc.trends {
			periods = append(periods, p)
		}
		sort.Strings(periods)

		trends := make([]TrendBucket, 0, len(periods))
		for _, p := range periods {
			tb := acc.trends[p]
			var commitPct, linesPct float64
			if tb.totalCommits > 0 {
				commitPct = round2(float64(tb.aiCommits) / float64(tb.totalCommits) * 100.0)
			}
			if tb.totalLines > 0 {
				linesPct = round2(float64(tb.aiLines) / float64(tb.totalLines) * 100.0)
			}
			trends = append(trends, TrendBucket{
				Period:          p,
				TotalCommits:    tb.totalCommits,
				AICommits:       tb.aiCommits,
				HumanCommits:    tb.humanCommits,
				AICommitPercent: commitPct,
				Additions:       tb.additions,
				Deletions:       tb.deletions,
				AILines:         tb.aiLines,
				TotalLines:      tb.totalLines,
				AILinesPercent:  linesPct,
			})
		}
		report.Trends = trends
	}

	return report
}

type commitRecord struct {
	hash        string
	committedAt time.Time
	authorName  string
	body        string
	additions   int
	deletions   int
}

func streamGitLog(dir string, args []string, onRecord func(commitRecord)) (stderr string, err error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")

	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", err
	}

	parseErr := streamCommitRecords(stdoutPipe, onRecord)
	if parseErr != nil {
		// Drain any unread output so git cannot block writing to the pipe before Wait.
		_, _ = io.Copy(io.Discard, stdoutPipe)
	}

	waitErr := cmd.Wait()
	if waitErr != nil {
		return stderrBuf.String(), waitErr
	}
	if parseErr != nil {
		return stderrBuf.String(), parseErr
	}
	return stderrBuf.String(), nil
}

func streamCommitRecords(r io.Reader, onRecord func(commitRecord)) error {
	br := bufio.NewReaderSize(r, streamBufSize)

	found, err := readUntilMarker(br, commitStartMarkerBytes, nil)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}

	var headerBodyBuf bytes.Buffer
	var lineBuf bytes.Buffer

	for {
		headerBodyBuf.Reset()
		found, err := readUntilMarker(br, bodyEndMarkerBytes, &headerBodyBuf)
		if err != nil {
			return err
		}
		if !found {
			return nil
		}

		raw := headerBodyBuf.Bytes()
		valid := false
		var hash, authorName, body string
		var committedAt time.Time
		if firstNul := bytes.IndexByte(raw, '\x00'); firstNul >= 0 {
			rest := raw[firstNul+1:]
			if secondNul := bytes.IndexByte(rest, '\x00'); secondNul >= 0 {
				rawHeader := string(raw[:firstNul])
				if spIdx := strings.IndexByte(rawHeader, ' '); spIdx > 0 {
					hash = rawHeader[:spIdx]
					committedAt = parseGitISO8601(rawHeader[spIdx+1:])
				} else {
					hash = rawHeader
				}
				authorName = string(rest[:secondNul])
				body = string(rest[secondNul+1:])
				valid = true
			}
		}

		// Release oversized backing buffers after processing an unusually large commit.
		if headerBodyBuf.Cap() > maxRetainedBodyCap {
			headerBodyBuf = bytes.Buffer{}
		}

		additions, deletions, hasNext, err := streamNumstatUntilNextCommit(br, &lineBuf)
		if lineBuf.Cap() > maxRetainedBodyCap {
			lineBuf = bytes.Buffer{}
		}
		if err != nil {
			return err
		}

		if valid && onRecord != nil {
			onRecord(commitRecord{
				hash:        hash,
				committedAt: committedAt,
				authorName:  authorName,
				body:        body,
				additions:   additions,
				deletions:   deletions,
			})
		}

		if !hasNext {
			return nil
		}
	}
}

func parseGitISO8601(s string) time.Time {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return t
	}
	return time.Time{}
}

func readUntilMarker(br *bufio.Reader, marker []byte, dst *bytes.Buffer) (found bool, err error) {
	if len(marker) == 0 {
		return true, nil
	}
	first := marker[0]
	rest := marker[1:]

	for {
		chunk, err := br.ReadSlice(first)
		if errors.Is(err, bufio.ErrBufferFull) {
			if dst != nil {
				dst.Write(chunk)
			}
			continue
		}
		if err == nil {
			if dst != nil && len(chunk) > 1 {
				dst.Write(chunk[:len(chunk)-1])
			}
			if len(rest) == 0 {
				return true, nil
			}
			peeked, peekErr := br.Peek(len(rest))
			if len(peeked) == len(rest) && bytes.Equal(peeked, rest) {
				if _, discErr := br.Discard(len(rest)); discErr != nil {
					return false, discErr
				}
				return true, nil
			}
			if dst != nil {
				dst.WriteByte(first)
			}
			if peekErr != nil && !errors.Is(peekErr, io.EOF) {
				return false, peekErr
			}
			continue
		}
		if errors.Is(err, io.EOF) {
			if dst != nil && len(chunk) > 0 {
				dst.Write(chunk)
			}
			return false, nil
		}
		return false, err
	}
}

func streamNumstatUntilNextCommit(br *bufio.Reader, lineBuf *bytes.Buffer) (additions int, deletions int, hasNext bool, err error) {
	lineBuf.Reset()

	for {
		if br.Buffered() == 0 {
			if _, peekErr := br.Peek(1); peekErr != nil {
				if errors.Is(peekErr, io.EOF) {
					if lineBuf.Len() > 0 {
						a, d := parseNumstatLine(lineBuf.Bytes())
						additions += a
						deletions += d
						lineBuf.Reset()
					}
					return additions, deletions, false, nil
				}
				return additions, deletions, false, peekErr
			}
		}

		avail, _ := br.Peek(br.Buffered())
		nlIdx := bytes.IndexByte(avail, '\n')
		nulIdx := bytes.IndexByte(avail, '\x00')

		if nulIdx >= 0 && (nlIdx < 0 || nulIdx < nlIdx) {
			if nulIdx > 0 {
				lineBuf.Write(avail[:nulIdx])
				if _, discErr := br.Discard(nulIdx); discErr != nil {
					return additions, deletions, false, discErr
				}
			}
			peeked, mErr := br.Peek(len(commitStartMarkerBytes))
			if len(peeked) == len(commitStartMarkerBytes) && bytes.Equal(peeked, commitStartMarkerBytes) {
				if lineBuf.Len() > 0 {
					a, d := parseNumstatLine(lineBuf.Bytes())
					additions += a
					deletions += d
					lineBuf.Reset()
				}
				if _, discErr := br.Discard(len(commitStartMarkerBytes)); discErr != nil {
					return additions, deletions, false, discErr
				}
				return additions, deletions, true, nil
			}
			if mErr != nil && !errors.Is(mErr, io.EOF) {
				return additions, deletions, false, mErr
			}
			lineBuf.WriteByte('\x00')
			if _, discErr := br.Discard(1); discErr != nil {
				return additions, deletions, false, discErr
			}
			continue
		}

		if nlIdx >= 0 {
			if lineBuf.Len() == 0 {
				a, d := parseNumstatLine(avail[:nlIdx])
				additions += a
				deletions += d
			} else {
				lineBuf.Write(avail[:nlIdx])
				a, d := parseNumstatLine(lineBuf.Bytes())
				additions += a
				deletions += d
				lineBuf.Reset()
			}
			if _, discErr := br.Discard(nlIdx + 1); discErr != nil {
				return additions, deletions, false, discErr
			}
			continue
		}

		lineBuf.Write(avail)
		if _, discErr := br.Discard(len(avail)); discErr != nil {
			return additions, deletions, false, discErr
		}
	}
}

func parseNumstatLine(line []byte) (additions int, deletions int) {
	line = bytes.TrimRight(line, "\r")
	if len(bytes.TrimSpace(line)) == 0 {
		return 0, 0
	}
	firstTab := bytes.IndexByte(line, '\t')
	if firstTab < 0 {
		return 0, 0
	}
	rest := line[firstTab+1:]
	secondTab := bytes.IndexByte(rest, '\t')
	if secondTab < 0 {
		return 0, 0
	}
	addBytes := bytes.TrimSpace(line[:firstTab])
	delBytes := bytes.TrimSpace(rest[:secondTab])
	if bytes.Equal(addBytes, numstatDashBytes) || bytes.Equal(delBytes, numstatDashBytes) {
		return 0, 0
	}
	add, errAdd := strconv.Atoi(string(addBytes))
	del, errDel := strconv.Atoi(string(delBytes))
	if errAdd != nil || errDel != nil {
		return 0, 0
	}
	return add, del
}

type commitProvenance struct {
	isAI          bool
	implementers  []string
	planners      []string
	orchestrators []string
	reviewers     []string
	committers    []string
	harnesses     []string
	tools         []string
}

func bodyAfterSubject(body string) string {
	normalized := strings.ReplaceAll(body, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	idx := strings.IndexByte(normalized, '\n')
	if idx < 0 {
		return ""
	}
	return normalized[idx+1:]
}

func parseProvenance(authorName string, body string) commitProvenance {
	attr := provenance.ParseCommitAttribution(authorName, bodyAfterSubject(body))
	out := commitProvenance{
		isAI:         attr.IsAI,
		implementers: appendUnique(nil, attr.Metadata.Implementers...),
		tools:        appendUnique(nil, attr.Metadata.Tools...),
	}

	hasExplicitImpl := false
	for _, tr := range attr.Trailers {
		switch strings.ToLower(tr.Key) {
		case "x-agent-implementer":
			if len(splitModels(tr.Value)) > 0 {
				hasExplicitImpl = true
			}
		case "x-agent-planner":
			out.planners = appendUnique(out.planners, splitModels(tr.Value)...)
		case "x-agent-orchestrator":
			out.orchestrators = appendUnique(out.orchestrators, splitModels(tr.Value)...)
		case "x-agent-reviewer":
			out.reviewers = appendUnique(out.reviewers, splitModels(tr.Value)...)
		case "x-agent-committer":
			out.committers = appendUnique(out.committers, splitModels(tr.Value)...)
		case "x-agent-harness":
			out.harnesses = appendUnique(out.harnesses, splitModels(tr.Value)...)
		}
	}
	if len(out.harnesses) == 0 {
		for _, ab := range attr.AssistedBy {
			if h := strings.TrimSpace(ab.Harness); h != "" {
				out.harnesses = appendUnique(out.harnesses, h)
			}
		}
	}

	if !hasExplicitImpl && len(out.implementers) > 0 &&
		(len(out.planners) > 1 || len(out.orchestrators) > 1 || len(out.reviewers) > 1 || len(out.committers) > 1) {
		var filtered []string
		for _, m := range out.implementers {
			if !matchesOtherRoleModel(m, out) {
				filtered = append(filtered, m)
			}
		}
		out.implementers = filtered
	}

	return out
}

func matchesOtherRoleModel(candidate string, p commitProvenance) bool {
	hasOtherRoles := len(p.planners) > 0 || len(p.orchestrators) > 0 || len(p.reviewers) > 0 || len(p.committers) > 0
	if !hasOtherRoles {
		return false
	}
	check := func(list []string) bool {
		for _, m := range list {
			if m == candidate || shortModelID(m) == candidate {
				return true
			}
		}
		return false
	}
	return check(p.planners) || check(p.orchestrators) || check(p.reviewers) || check(p.committers)
}

func shortModelID(model string) string {
	return provenance.ShortModelID(model)
}

// hasProvenanceAuthor checks if AuthorName matches "<name> by <model>" (or "by <model>"),
// including multi-model "<name> by <model> & <N> more" and legacy "+N" suffixes,
// following git-by's provenance author convention.
func hasProvenanceAuthor(authorName string) bool {
	return provenance.ParseCommitAttribution(authorName, "").IsAI
}

func splitModels(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		m := strings.TrimSpace(p)
		if m != "" {
			out = appendUnique(out, m)
		}
	}
	return out
}

func appendUnique(dst []string, items ...string) []string {
	for _, item := range items {
		if item == "" {
			continue
		}
		exists := false
		for _, cur := range dst {
			if cur == item {
				exists = true
				break
			}
		}
		if !exists {
			dst = append(dst, item)
		}
	}
	return dst
}

func buildLeaderboard(counts map[string]modelStat, aiCommits int, aiLines int, topN int, nilIfEmpty bool) []ModelCount {
	if len(counts) == 0 {
		if nilIfEmpty {
			return nil
		}
		return []ModelCount{}
	}
	items := make([]ModelCount, 0, len(counts))
	for model, st := range counts {
		pct := 0.0
		if aiCommits > 0 {
			pct = round2(float64(st.commits) / float64(aiCommits) * 100.0)
		}
		lines := st.additions + st.deletions
		linesPct := 0.0
		if aiLines > 0 {
			linesPct = round2(float64(lines) / float64(aiLines) * 100.0)
		}
		items = append(items, ModelCount{
			Model:        model,
			Commits:      st.commits,
			Percent:      pct,
			Additions:    st.additions,
			Deletions:    st.deletions,
			Lines:        lines,
			LinesPercent: linesPct,
		})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Commits != items[j].Commits {
			return items[i].Commits > items[j].Commits
		}
		return items[i].Model < items[j].Model
	})
	if topN > 0 && len(items) > topN {
		items = items[:topN]
	}
	return items
}

func detectRepoName(absRepoDir string) string {
	stdout, _, err := runGit(absRepoDir, "rev-parse", "--show-toplevel")
	if err == nil {
		top := strings.TrimSpace(string(stdout))
		if top != "" {
			if !filepath.IsAbs(top) {
				top = filepath.Join(absRepoDir, top)
			}
			base := filepath.Base(filepath.Clean(top))
			if base != "" && base != "." && base != string(filepath.Separator) {
				return base
			}
		}
	}
	if absOut, _, absErr := runGit(absRepoDir, "rev-parse", "--absolute-git-dir"); absErr == nil {
		if absRaw := strings.TrimSpace(string(absOut)); absRaw != "" && absRaw != "--absolute-git-dir" {
			absGitDir := resolveGitPath(absRepoDir, absRaw)
			commonPath := absGitDir
			if commonOut, _, commonErr := runGit(absGitDir, "rev-parse", "--git-common-dir"); commonErr == nil {
				if commonRaw := strings.TrimSpace(string(commonOut)); commonRaw != "" && commonRaw != "--git-common-dir" {
					commonPath = resolveGitPath(absGitDir, commonRaw)
				}
			}
			derived := deriveRootFromGitDir(absGitDir, commonPath)
			base := filepath.Base(derived)
			if base != "" && base != "." && base != string(filepath.Separator) {
				return base
			}
		}
	}
	return filepath.Base(filepath.Clean(absRepoDir))
}

func isEmptyRepoStderr(stderr string) bool {
	lower := strings.ToLower(stderr)
	return strings.Contains(lower, "does not have any commits yet") ||
		strings.Contains(lower, "bad default revision 'head'") ||
		strings.Contains(lower, "ambiguous argument 'head'")
}

func runGit(dir string, args ...string) ([]byte, string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return nil, stderr.String(), err
		}
		return nil, stderr.String(), err
	}
	return stdout.Bytes(), stderr.String(), nil
}

func round2(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*100.0) / 100.0
}

func normalizeReport(r *Report) *Report {
	if r == nil {
		return &Report{
			RepoName:     "repository",
			Implementers: []ModelCount{},
			Planners:     []ModelCount{},
		}
	}
	cp := *r
	if strings.TrimSpace(cp.RepoName) == "" {
		cp.RepoName = "repository"
	}
	if cp.Implementers == nil {
		cp.Implementers = []ModelCount{}
	}
	if cp.Planners == nil {
		cp.Planners = []ModelCount{}
	}
	return &cp
}
