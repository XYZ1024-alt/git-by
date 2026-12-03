package main

import (
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"

	"github.com/XYZ1024-alt/git-by/internal/git"
	"github.com/XYZ1024-alt/git-by/internal/provenance"
)

type logOptions struct {
	impls         []string
	plans         []string
	orchs         []string
	revs          []string
	committers    []string
	harnesses     []string
	tools         []string
	onlyAI        bool
	onlyHuman     bool
	noColor       bool
	showHelp      bool
	hasMaxCount   bool
	maxCount      int
	queryArgs     []string
	renderFlags   []string
	postDashPaths []string
}

func parseLogArgs(args []string) (logOptions, error) {
	var opts logOptions

	for i := 0; i < len(args); i++ {
		tok := args[i]

		if tok == "--" {
			opts.postDashPaths = append(opts.postDashPaths, args[i+1:]...)
			opts.queryArgs = append(opts.queryArgs, args[i:]...)
			break
		}

		if tok == "-h" || tok == "--help" {
			opts.showHelp = true
			return opts, nil
		}

		if tok == "--ai" {
			opts.onlyAI = true
			continue
		}
		if tok == "--human" {
			opts.onlyHuman = true
			continue
		}
		if tok == "--no-color" {
			opts.noColor = true
			opts.renderFlags = append(opts.renderFlags, tok)
			continue
		}

		// Provenance filter flags (--flag val or --flag=val, repeatable/comma-separated).
		if consumed, ok, err := tryParseLogFilterFlag(&opts, args, i); err != nil {
			return logOptions{}, err
		} else if ok {
			i += consumed
			continue
		}

		// Count limits (-n <N>, -n<N>, --max-count <N>, --max-count=<N>, -<digits>)
		// are enforced AFTER provenance filtering, not in StreamLog.
		if consumed, ok, err := tryParseLogMaxCount(&opts, args, i); err != nil {
			return logOptions{}, err
		} else if ok {
			i += consumed
			continue
		}

		// --graph is incompatible with --no-walk and breaks StreamLog markers; strip cleanly.
		if tok == "--graph" {
			continue
		}

		// Display/format/diff flags belong in the final render command, not StreamLog.
		if consumed, ok, err := tryParseLogDisplayFlag(&opts, args, i); err != nil {
			return logOptions{}, err
		} else if ok {
			i += consumed
			continue
		}

		// -L line-range log requires walking commit parents and cannot be faithfully
		// combined with --no-walk=unsorted provenance post-filtering.
		if tok == "-L" || (strings.HasPrefix(tok, "-L") && len(tok) > 2) {
			return logOptions{}, fmt.Errorf("-L line-range log is not supported with git by log provenance filtering; use 'git by blame -L' for line-level attribution")
		}

		// Native traversal flags that consume the next argument must keep their
		// value paired in queryArgs so it isn't misparsed as a git-by flag.
		if nativeLogTraversalFlagConsumesNextArg(tok) {
			if i+1 >= len(args) {
				return logOptions{}, fmt.Errorf("flag %s requires a value", tok)
			}
			opts.queryArgs = append(opts.queryArgs, tok, args[i+1])
			i++
			continue
		}

		opts.queryArgs = append(opts.queryArgs, tok)
	}

	if opts.onlyAI && opts.onlyHuman {
		return logOptions{}, fmt.Errorf("cannot combine --ai and --human")
	}
	return opts, nil
}

func tryParseLogFilterFlag(opts *logOptions, args []string, idx int) (consumed int, ok bool, err error) {
	tok := args[idx]
	name := tok
	hasInline := false
	inlineVal := ""
	if eq := strings.IndexByte(tok, '='); eq != -1 {
		name = tok[:eq]
		inlineVal = tok[eq+1:]
		hasInline = true
	}

	var dest *[]string
	switch name {
	case "--impl":
		dest = &opts.impls
	case "--plan":
		dest = &opts.plans
	case "--orch":
		dest = &opts.orchs
	case "--rev":
		dest = &opts.revs
	case "--committer":
		dest = &opts.committers
	case "--harness":
		dest = &opts.harnesses
	case "--tool":
		dest = &opts.tools
	default:
		return 0, false, nil
	}

	val := inlineVal
	if !hasInline {
		if idx+1 >= len(args) {
			return 0, true, fmt.Errorf("flag %s requires a value", name)
		}
		consumed = 1
		val = args[idx+1]
	}

	items := splitCommaValues(val)
	if len(items) == 0 {
		return consumed, true, fmt.Errorf("flag %s requires a non-empty value", name)
	}
	*dest = append(*dest, items...)
	return consumed, true, nil
}

func tryParseLogMaxCount(opts *logOptions, args []string, idx int) (consumed int, ok bool, err error) {
	tok := args[idx]
	var raw string

	switch {
	case tok == "-n" || tok == "--max-count":
		if idx+1 >= len(args) {
			return 0, true, fmt.Errorf("flag %s requires an integer value", tok)
		}
		consumed = 1
		raw = args[idx+1]
	case strings.HasPrefix(tok, "--max-count="):
		raw = strings.TrimPrefix(tok, "--max-count=")
	case strings.HasPrefix(tok, "-n") && len(tok) > 2 && isAllASCII(tok[2:]):
		raw = tok[2:]
	case len(tok) >= 2 && tok[0] == '-' && tok[1] != '-' && isAllASCII(tok[1:]):
		raw = tok[1:]
	default:
		return 0, false, nil
	}

	n, convErr := strconv.Atoi(raw)
	if convErr != nil || n < 0 {
		return consumed, true, fmt.Errorf("invalid commit count %q", raw)
	}
	opts.hasMaxCount = true
	opts.maxCount = n
	return consumed, true, nil
}

func isAllASCII(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func tryParseLogDisplayFlag(opts *logOptions, args []string, idx int) (consumed int, ok bool, err error) {
	tok := args[idx]

	switch tok {
	case "--format", "--date",
		"--decorate-refs", "--decorate-refs-exclude",
		"--diff-filter", "-O", "--output", "--encoding":
		if idx+1 >= len(args) {
			return 0, true, fmt.Errorf("flag %s requires a value", tok)
		}
		opts.renderFlags = append(opts.renderFlags, tok, args[idx+1])
		return 1, true, nil
	}

	for _, prefix := range []string{
		"--format=", "--pretty=", "--date=", "--decorate=",
		"--decorate-refs=", "--decorate-refs-exclude=",
		"--diff-filter=", "--output=", "--encoding=",
		"--abbrev=", "--stat=", "--dirstat=", "--color=",
		"--find-renames=", "--find-copies=",
	} {
		if strings.HasPrefix(tok, prefix) {
			opts.renderFlags = append(opts.renderFlags, tok)
			return 0, true, nil
		}
	}

	switch tok {
	case "--oneline", "--pretty", "--stat", "--shortstat", "--numstat",
		"--summary", "--name-only", "--name-status",
		"-p", "--patch", "-u", "--raw",
		"--abbrev", "--abbrev-commit", "--no-abbrev-commit",
		"--decorate", "--no-decorate", "--dirstat", "--relative-date",
		"--color", "--full-diff", "--no-renames",
		"--find-renames", "--find-copies", "--find-copies-harder":
		opts.renderFlags = append(opts.renderFlags, tok)
		return 0, true, nil
	}

	if tok == "-M" || strings.HasPrefix(tok, "-M") || tok == "-C" || strings.HasPrefix(tok, "-C") {
		opts.renderFlags = append(opts.renderFlags, tok)
		return 0, true, nil
	}

	return 0, false, nil
}

func nativeLogTraversalFlagConsumesNextArg(tok string) bool {
	switch tok {
	case "--since", "--after", "--until", "--before",
		"--author", "--grep", "--grep-reflog",
		"-S", "-G", "--skip":
		return true
	default:
		return false
	}
}

func splitCommaValues(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func (a *App) cmdLog(args []string) int {
	opts, err := parseLogArgs(args)
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by log: %v\n", err)
		return 1
	}
	if opts.showHelp {
		a.printLogHelp(a.stdout)
		return 0
	}

	repo, err := a.discoverRepo()
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by log: %v\n", err)
		return 1
	}

	var matchedSHAs []string
	err = repo.StreamLog(git.LogQueryOptions{Args: opts.queryArgs}, func(entry git.CommitLogEntry) error {
		if opts.hasMaxCount && opts.maxCount == 0 {
			return git.ErrStop
		}
		if !matchesLogEntry(entry, opts) {
			return nil
		}
		matchedSHAs = append(matchedSHAs, entry.SHA)
		if opts.hasMaxCount && len(matchedSHAs) >= opts.maxCount {
			return git.ErrStop
		}
		return nil
	})
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by log: %v\n", err)
		return 1
	}

	if len(matchedSHAs) == 0 {
		return 0
	}

	renderArgs := []string{"--no-pager", "log", "--no-walk=unsorted", "--stdin"}
	if !a.useColor(opts.noColor) && !hasExplicitColorFlag(opts.renderFlags) {
		renderArgs = append(renderArgs, "--no-color")
	}
	renderArgs = append(renderArgs, opts.renderFlags...)
	if len(opts.postDashPaths) > 0 && !hasFollowFlag(opts.queryArgs) {
		renderArgs = append(renderArgs, "--")
		renderArgs = append(renderArgs, opts.postDashPaths...)
	}

	gitBin := repo.GitBin
	if gitBin == "" {
		gitBin = "git"
	}
	cmd := exec.Command(gitBin, renderArgs...)
	cmd.Dir = repo.WorkDir
	cmd.Env = buildGitCmdEnv(a.lookupEnv)
	cmd.Stdin = strings.NewReader(strings.Join(matchedSHAs, "\n") + "\n")
	cmd.Stdout = a.stdout
	cmd.Stderr = a.stderr

	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode()
		}
		fmt.Fprintf(a.stderr, "git-by log: %v\n", err)
		return 1
	}
	return 0
}

func hasExplicitColorFlag(flags []string) bool {
	for _, f := range flags {
		if f == "--no-color" || f == "--color" || strings.HasPrefix(f, "--color=") {
			return true
		}
	}
	return false
}

func hasFollowFlag(queryArgs []string) bool {
	follow := false
	for _, tok := range queryArgs {
		if tok == "--" {
			break
		}
		switch tok {
		case "--follow":
			follow = true
		case "--no-follow":
			follow = false
		}
	}
	return follow
}

func matchesLogEntry(entry git.CommitLogEntry, opts logOptions) bool {
	attr := entry.Attribution
	m := attr.Metadata

	if opts.onlyAI && !attr.IsAI {
		return false
	}
	if opts.onlyHuman && attr.IsAI {
		return false
	}
	if len(opts.impls) > 0 && !anyModelMatches(m.Implementers, opts.impls) {
		return false
	}
	if len(opts.plans) > 0 && (m.Planner == "" || !anyModelMatches([]string{m.Planner}, opts.plans)) {
		return false
	}
	if len(opts.orchs) > 0 && (m.Orchestrator == "" || !anyModelMatches([]string{m.Orchestrator}, opts.orchs)) {
		return false
	}
	if len(opts.revs) > 0 && (m.Reviewer == "" || !anyModelMatches([]string{m.Reviewer}, opts.revs)) {
		return false
	}
	if len(opts.committers) > 0 && (m.Committer == "" || !anyModelMatches([]string{m.Committer}, opts.committers)) {
		return false
	}
	if len(opts.harnesses) > 0 && !anyHarnessMatches(collectEntryHarnesses(attr), opts.harnesses) {
		return false
	}
	if len(opts.tools) > 0 && !anyToolMatches(m.Tools, opts.tools) {
		return false
	}
	return true
}

func anyModelMatches(candidates []string, wants []string) bool {
	for _, c := range candidates {
		if strings.TrimSpace(c) == "" {
			continue
		}
		for _, w := range wants {
			if matchModelFilter(c, w) {
				return true
			}
		}
	}
	return false
}

func matchModelFilter(candidate, want string) bool {
	candidate = strings.TrimSpace(candidate)
	want = strings.TrimSpace(want)
	if candidate == "" || want == "" {
		return false
	}
	if strings.Contains(want, "/") {
		return strings.EqualFold(candidate, want) || provenance.NormalizeModel(candidate) == provenance.NormalizeModel(want)
	}
	return strings.EqualFold(provenance.ShortModelID(candidate), want) ||
		provenance.NormalizeModel(candidate) == provenance.NormalizeModel(want)
}

func collectEntryHarnesses(attr provenance.CommitAttribution) []string {
	var out []string
	if strings.TrimSpace(attr.Metadata.Harness) != "" {
		out = append(out, strings.TrimSpace(attr.Metadata.Harness))
	}
	for _, entry := range attr.AssistedBy {
		if h := strings.TrimSpace(entry.Harness); h != "" {
			out = append(out, h)
		}
	}
	return out
}

func anyHarnessMatches(candidates []string, wants []string) bool {
	for _, c := range candidates {
		for _, w := range wants {
			if matchHarnessFilter(c, w) {
				return true
			}
		}
	}
	return false
}

func matchHarnessFilter(candidate, want string) bool {
	candidate = strings.TrimSpace(candidate)
	want = strings.TrimSpace(want)
	if candidate == "" || want == "" {
		return false
	}
	if idx := strings.LastIndex(want, "@"); idx > 0 {
		return strings.EqualFold(candidate, want)
	}
	return provenance.NormalizeHarness(candidate) == provenance.NormalizeHarness(want)
}

func anyToolMatches(candidates []string, wants []string) bool {
	for _, c := range candidates {
		for _, w := range wants {
			if strings.EqualFold(strings.TrimSpace(c), strings.TrimSpace(w)) {
				return true
			}
		}
	}
	return false
}

func (a *App) printLogHelp(w io.Writer) {
	fmt.Fprint(w, `Usage:
  git by log [git-by filters] [native git log flags/range...] [-- <paths>]

Filters commit history by AI provenance trailers and attribution while
forwarding native git log format, diff, range, and pathspec options.

git-by Filter Flags:
  --impl <model>         Filter by implementer model (repeatable or comma-separated)
  --plan <model>         Filter by planner model
  --orch <model>         Filter by orchestrator model
  --rev <model>          Filter by reviewer model
  --committer <model>    Filter by committer model
  --harness <name>       Filter by agent harness (e.g. pi, claude-code@1.0.0)
  --tool <tool>          Filter by verification tool (e.g. go-test, golangci-lint)
  --ai                   Show only AI-attributed commits
  --human                Show only human-authored commits
  --no-color             Disable ANSI colors
  -h, --help             Show this help

Native git log flags (-n, --oneline, --format=..., --stat, -p, --since,
--until, --author, --no-merges, --reverse, <rev-range>, -- <paths>) are
supported and applied alongside provenance filters.
`)
}
