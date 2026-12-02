package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/XYZ1024-alt/git-by/internal/git"
	"github.com/XYZ1024-alt/git-by/internal/stats"
)

func (a *App) cmdStats(args []string) int {
	var (
		since         string
		until         string
		author        string
		revRange      string
		hasRevRange   bool
		paths         []string
		repoInputs    []string
		trendGran     string
		normalize     bool
		format        = "terminal"
		formatSet     bool
		jsonFlag      bool
		badgePath     string
		badgeStyle    = "card"
		badgeStyleSet bool
		shieldsPath   string
		theme         = stats.ThemeAuto
		topN          = 5
		noColor       bool
		endOfFlags    bool
	)

	requireVal := func(flag string, idx *int) (string, bool) {
		if *idx+1 >= len(args) {
			fmt.Fprintf(a.stderr, "git-by stats: %s requires a value\n", flag)
			return "", false
		}
		*idx++
		v := strings.TrimSpace(args[*idx])
		if v == "" {
			fmt.Fprintf(a.stderr, "git-by stats: %s requires a non-empty value\n", flag)
			return "", false
		}
		return v, true
	}

	splitVal := func(flag, raw string) (string, bool) {
		v := strings.TrimSpace(raw)
		if v == "" {
			fmt.Fprintf(a.stderr, "git-by stats: %s requires a non-empty value\n", flag)
			return "", false
		}
		return v, true
	}

	for i := 0; i < len(args); i++ {
		tok := args[i]
		if endOfFlags {
			if hasRevRange {
				fmt.Fprintf(a.stderr, "git-by stats: unexpected extra positional argument %q\n", tok)
				return 1
			}
			revRange = tok
			hasRevRange = true
			continue
		}
		if tok == "--" {
			endOfFlags = true
			continue
		}

		switch {
		case tok == "-h" || tok == "--help":
			a.printStatsHelp(a.stdout)
			return 0
		case tok == "--json":
			if formatSet && format != "json" {
				fmt.Fprintf(a.stderr, "git-by stats: --json conflicts with --format %s\n", format)
				return 1
			}
			jsonFlag = true
			format = "json"
		case tok == "--format":
			raw, ok := requireVal("--format", &i)
			if !ok {
				return 1
			}
			parsed, err := parseStatsFormat(raw)
			if err != nil {
				fmt.Fprintf(a.stderr, "git-by stats: %v\n", err)
				return 1
			}
			if jsonFlag && parsed != "json" {
				fmt.Fprintf(a.stderr, "git-by stats: --format %s conflicts with --json\n", parsed)
				return 1
			}
			format = parsed
			formatSet = true
		case strings.HasPrefix(tok, "--format="):
			raw, ok := splitVal("--format", strings.TrimPrefix(tok, "--format="))
			if !ok {
				return 1
			}
			parsed, err := parseStatsFormat(raw)
			if err != nil {
				fmt.Fprintf(a.stderr, "git-by stats: %v\n", err)
				return 1
			}
			if jsonFlag && parsed != "json" {
				fmt.Fprintf(a.stderr, "git-by stats: --format %s conflicts with --json\n", parsed)
				return 1
			}
			format = parsed
			formatSet = true
		case tok == "--no-color":
			noColor = true
		case tok == "--normalize":
			normalize = true
		case tok == "--since":
			if i+1 >= len(args) {
				fmt.Fprintln(a.stderr, "git-by stats: --since requires a value")
				return 1
			}
			i++
			since = strings.TrimSpace(args[i])
		case strings.HasPrefix(tok, "--since="):
			since = strings.TrimSpace(strings.TrimPrefix(tok, "--since="))
		case tok == "--until":
			v, ok := requireVal("--until", &i)
			if !ok {
				return 1
			}
			until = v
		case strings.HasPrefix(tok, "--until="):
			v, ok := splitVal("--until", strings.TrimPrefix(tok, "--until="))
			if !ok {
				return 1
			}
			until = v
		case tok == "--path":
			v, ok := requireVal("--path", &i)
			if !ok {
				return 1
			}
			paths = append(paths, v)
		case strings.HasPrefix(tok, "--path="):
			v, ok := splitVal("--path", strings.TrimPrefix(tok, "--path="))
			if !ok {
				return 1
			}
			paths = append(paths, v)
		case tok == "--author":
			v, ok := requireVal("--author", &i)
			if !ok {
				return 1
			}
			author = v
		case strings.HasPrefix(tok, "--author="):
			v, ok := splitVal("--author", strings.TrimPrefix(tok, "--author="))
			if !ok {
				return 1
			}
			author = v
		case tok == "--trend" || tok == "--trends":
			raw, ok := requireVal(tok, &i)
			if !ok {
				return 1
			}
			parsed, err := stats.ParseTrendGranularity(raw)
			if err != nil || parsed == "" {
				fmt.Fprintf(a.stderr, "git-by stats: invalid trend granularity %q (expected week or month)\n", raw)
				return 1
			}
			trendGran = parsed
		case strings.HasPrefix(tok, "--trend=") || strings.HasPrefix(tok, "--trends="):
			var raw string
			if strings.HasPrefix(tok, "--trend=") {
				raw = strings.TrimPrefix(tok, "--trend=")
			} else {
				raw = strings.TrimPrefix(tok, "--trends=")
			}
			v, ok := splitVal("--trend", raw)
			if !ok {
				return 1
			}
			parsed, err := stats.ParseTrendGranularity(v)
			if err != nil || parsed == "" {
				fmt.Fprintf(a.stderr, "git-by stats: invalid trend granularity %q (expected week or month)\n", v)
				return 1
			}
			trendGran = parsed
		case tok == "--repo":
			v, ok := requireVal("--repo", &i)
			if !ok {
				return 1
			}
			repoInputs = append(repoInputs, v)
		case strings.HasPrefix(tok, "--repo="):
			v, ok := splitVal("--repo", strings.TrimPrefix(tok, "--repo="))
			if !ok {
				return 1
			}
			repoInputs = append(repoInputs, v)
		case tok == "--repos":
			v, ok := requireVal("--repos", &i)
			if !ok {
				return 1
			}
			parts, err := splitCSVRepos(v)
			if err != nil {
				fmt.Fprintf(a.stderr, "git-by stats: %v\n", err)
				return 1
			}
			repoInputs = append(repoInputs, parts...)
		case strings.HasPrefix(tok, "--repos="):
			v, ok := splitVal("--repos", strings.TrimPrefix(tok, "--repos="))
			if !ok {
				return 1
			}
			parts, err := splitCSVRepos(v)
			if err != nil {
				fmt.Fprintf(a.stderr, "git-by stats: %v\n", err)
				return 1
			}
			repoInputs = append(repoInputs, parts...)
		case tok == "--badge":
			if i+1 >= len(args) {
				fmt.Fprintln(a.stderr, "git-by stats: --badge requires an output path")
				return 1
			}
			i++
			badgePath = strings.TrimSpace(args[i])
			if badgePath == "" {
				fmt.Fprintln(a.stderr, "git-by stats: --badge requires a non-empty output path")
				return 1
			}
		case strings.HasPrefix(tok, "--badge="):
			badgePath = strings.TrimSpace(strings.TrimPrefix(tok, "--badge="))
			if badgePath == "" {
				fmt.Fprintln(a.stderr, "git-by stats: --badge requires a non-empty output path")
				return 1
			}
		case tok == "--badge-style":
			raw, ok := requireVal("--badge-style", &i)
			if !ok {
				return 1
			}
			parsed, err := parseBadgeStyle(raw)
			if err != nil {
				fmt.Fprintf(a.stderr, "git-by stats: %v\n", err)
				return 1
			}
			badgeStyle = parsed
			badgeStyleSet = true
		case strings.HasPrefix(tok, "--badge-style="):
			raw, ok := splitVal("--badge-style", strings.TrimPrefix(tok, "--badge-style="))
			if !ok {
				return 1
			}
			parsed, err := parseBadgeStyle(raw)
			if err != nil {
				fmt.Fprintf(a.stderr, "git-by stats: %v\n", err)
				return 1
			}
			badgeStyle = parsed
			badgeStyleSet = true
		case tok == "--shields":
			v, ok := requireVal("--shields", &i)
			if !ok {
				return 1
			}
			shieldsPath = v
		case strings.HasPrefix(tok, "--shields="):
			v, ok := splitVal("--shields", strings.TrimPrefix(tok, "--shields="))
			if !ok {
				return 1
			}
			shieldsPath = v
		case tok == "--theme":
			if i+1 >= len(args) {
				fmt.Fprintln(a.stderr, "git-by stats: --theme requires a value (auto, dark, or light)")
				return 1
			}
			i++
			raw := strings.TrimSpace(args[i])
			if raw == "" {
				fmt.Fprintln(a.stderr, "git-by stats: --theme requires a non-empty value (auto, dark, or light)")
				return 1
			}
			parsed, err := stats.ParseBadgeTheme(raw)
			if err != nil {
				fmt.Fprintf(a.stderr, "git-by stats: %v\n", err)
				return 1
			}
			theme = parsed
		case strings.HasPrefix(tok, "--theme="):
			raw := strings.TrimSpace(strings.TrimPrefix(tok, "--theme="))
			if raw == "" {
				fmt.Fprintln(a.stderr, "git-by stats: --theme requires a non-empty value (auto, dark, or light)")
				return 1
			}
			parsed, err := stats.ParseBadgeTheme(raw)
			if err != nil {
				fmt.Fprintf(a.stderr, "git-by stats: %v\n", err)
				return 1
			}
			theme = parsed
		case tok == "--top":
			if i+1 >= len(args) {
				fmt.Fprintln(a.stderr, "git-by stats: --top requires an integer value")
				return 1
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n <= 0 {
				fmt.Fprintf(a.stderr, "git-by stats: --top must be a positive integer, got %q\n", args[i])
				return 1
			}
			topN = n
		case strings.HasPrefix(tok, "--top="):
			raw := strings.TrimPrefix(tok, "--top=")
			n, err := strconv.Atoi(raw)
			if err != nil || n <= 0 {
				fmt.Fprintf(a.stderr, "git-by stats: --top must be a positive integer, got %q\n", raw)
				return 1
			}
			topN = n
		case strings.HasPrefix(tok, "-"):
			fmt.Fprintf(a.stderr, "git-by stats: unknown argument %q\n", tok)
			return 1
		default:
			if hasRevRange {
				fmt.Fprintf(a.stderr, "git-by stats: unexpected extra positional argument %q\n", tok)
				return 1
			}
			revRange = tok
			hasRevRange = true
		}
	}

	if badgeStyleSet && badgeStyle == "shields" && badgePath == "" && shieldsPath == "" {
		fmt.Fprintln(a.stderr, "git-by stats: --badge-style shields requires --badge <output.svg>")
		return 1
	}

	opts := stats.Options{
		Since:            since,
		Until:            until,
		RevRange:         revRange,
		Author:           author,
		TrendGranularity: trendGran,
		Normalize:        normalize,
		TopN:             topN,
	}
	for _, p := range paths {
		opts.Paths = append(opts.Paths, filepath.ToSlash(p))
	}

	var report *stats.Report
	if len(repoInputs) > 0 {
		resolvedRepos := make([]string, 0, len(repoInputs))
		for _, rp := range repoInputs {
			resolved := rp
			if !filepath.IsAbs(resolved) {
				resolved = filepath.Join(a.workDir, resolved)
			}
			resolvedRepos = append(resolvedRepos, resolved)
		}
		var err error
		report, err = stats.CollectMulti(resolvedRepos, opts)
		if err != nil {
			fmt.Fprintf(a.stderr, "git-by stats: %v\n", err)
			return 1
		}
	} else {
		repo, err := git.Discover(a.workDir)
		if err != nil {
			fmt.Fprintf(a.stderr, "git-by stats: %v\n", err)
			return 1
		}
		repo.LookupEnv = a.lookupEnv

		report, err = stats.Collect(repo.WorkDir, opts)
		if err != nil {
			fmt.Fprintf(a.stderr, "git-by stats: %v\n", err)
			return 1
		}
	}

	resolveOut := func(p string) string {
		if filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(a.workDir, p)
	}

	if badgePath != "" {
		resolvedBadge := resolveOut(badgePath)
		if dir := filepath.Dir(resolvedBadge); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				fmt.Fprintf(a.stderr, "git-by stats: failed to create badge directory: %v\n", err)
				return 1
			}
		}
		if badgeStyle == "shields" {
			if err := stats.WriteShieldsSVG(resolvedBadge, report, stats.ShieldsOptions{
				Style: stats.ShieldsFlat,
				Theme: theme,
			}); err != nil {
				fmt.Fprintf(a.stderr, "git-by stats: failed to write Shields SVG badge: %v\n", err)
				return 1
			}
		} else {
			if err := stats.WriteBadgeSVGWithTheme(resolvedBadge, report, theme); err != nil {
				fmt.Fprintf(a.stderr, "git-by stats: failed to write SVG badge: %v\n", err)
				return 1
			}
		}
	}

	if shieldsPath != "" {
		resolvedShields := resolveOut(shieldsPath)
		if dir := filepath.Dir(resolvedShields); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				fmt.Fprintf(a.stderr, "git-by stats: failed to create shields directory: %v\n", err)
				return 1
			}
		}
		if err := stats.WriteShieldsSVG(resolvedShields, report, stats.ShieldsOptions{
			Style: stats.ShieldsFlat,
			Theme: theme,
		}); err != nil {
			fmt.Fprintf(a.stderr, "git-by stats: failed to write Shields SVG badge: %v\n", err)
			return 1
		}
	}

	switch format {
	case "json":
		if err := stats.RenderJSON(a.stdout, report); err != nil {
			fmt.Fprintf(a.stderr, "git-by stats: failed to render JSON: %v\n", err)
			return 1
		}
		return 0
	case "md":
		if err := stats.RenderMarkdown(a.stdout, report); err != nil {
			fmt.Fprintf(a.stderr, "git-by stats: failed to render Markdown: %v\n", err)
			return 1
		}
		return 0
	default:
		if err := stats.RenderTerminal(a.stdout, report, a.useColor(noColor)); err != nil {
			fmt.Fprintf(a.stderr, "git-by stats: failed to render stats: %v\n", err)
			return 1
		}
		if badgePath != "" {
			fmt.Fprintf(a.stdout, "\nSaved SVG badge to %s\n", badgePath)
		}
		if shieldsPath != "" {
			fmt.Fprintf(a.stdout, "\nSaved Shields SVG badge to %s\n", shieldsPath)
		}
		return 0
	}
}

func parseStatsFormat(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "terminal", "term":
		return "terminal", nil
	case "json":
		return "json", nil
	case "md", "markdown":
		return "md", nil
	default:
		return "", fmt.Errorf("invalid format %q (expected terminal, json, or md)", raw)
	}
}

func parseBadgeStyle(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "card":
		return "card", nil
	case "shields":
		return "shields", nil
	default:
		return "", fmt.Errorf("invalid badge style %q (expected card or shields)", raw)
	}
}

func splitCSVRepos(raw string) ([]string, error) {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			return nil, fmt.Errorf("--repos contains an empty repository path in %q", raw)
		}
		out = append(out, trimmed)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("--repos requires at least one repository path")
	}
	return out, nil
}

func (a *App) printStatsHelp(w io.Writer) {
	fmt.Fprint(w, `Usage:
  git by stats [flags] [<rev-range>]

Flags:
  --since <date>            Analyze commits since date/ref (passed to git log --since)
  --until <date>            Analyze commits until date/ref (passed to git log --until)
  --path <dir>              Scope commits and LOC to path/dir (repeatable)
  --author <pattern>        Filter commits by author name/email pattern
  --trend <week|month>      Compute AI provenance ratio trends (week or month)
  --repo <dir>              Include repository directory (repeatable)
  --repos <d1,d2,...>       Aggregate multiple repositories (comma-separated)
  --normalize               Canonicalize model provider prefixes and harness versions
  --format <type>           Output format: terminal (default), json, or md
  --json                    Shorthand for --format json
  --badge <output.svg>      Write standalone adaptive SVG provenance card
  --badge-style <style>     Badge style for --badge: card (default) or shields
  --shields <output.svg>    Write compact single-line Shields.io SVG badge
  --theme <mode>            SVG badge theme: auto (default), dark, or light
  --top <n>                 Number of top entries per leaderboard (default: 5)
  --no-color                Disable ANSI colors in terminal dashboard
  -h, --help                Show this help
`)
}
