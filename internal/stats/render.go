package stats

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	ansiReset   = "\x1b[0m"
	ansiBold    = "\x1b[1m"
	ansiDim     = "\x1b[90m"
	ansiCyan    = "\x1b[36m"
	ansiMagenta = "\x1b[35m"
	ansiGreen   = "\x1b[32m"
	ansiRed     = "\x1b[31m"
	ansiYellow  = "\x1b[33m"
	ansiBlue    = "\x1b[34m"
)

// RenderJSON writes r as formatted JSON to w.
func RenderJSON(w io.Writer, r *Report) error {
	if w == nil {
		return fmt.Errorf("nil writer")
	}
	norm := normalizeReport(r)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(norm)
}

// RenderTerminal writes an aligned Unicode dashboard of r to w, optionally styled with ANSI colors.
func RenderTerminal(w io.Writer, r *Report, color bool) error {
	if w == nil {
		return fmt.Errorf("nil writer")
	}
	norm := normalizeReport(r)
	p := palette{enabled: color}

	var buf bytes.Buffer
	const innerWidth = 68

	// Header Box
	topBorder := "╭" + strings.Repeat("─", innerWidth) + "╮"
	midBorder := "├" + strings.Repeat("─", innerWidth) + "┤"
	botBorder := "╰" + strings.Repeat("─", innerWidth) + "╯"

	fmt.Fprintln(&buf, p.wrap(ansiDim, topBorder))
	titlePlain := "  git-by · AI Provenance Analytics"
	titlePad := maxInt(0, innerWidth-utf8.RuneCountInString(titlePlain))
	fmt.Fprintf(&buf, "%s%s%s%s\n",
		p.wrap(ansiDim, "│"),
		p.wrap(ansiBold+ansiCyan, titlePlain),
		strings.Repeat(" ", titlePad),
		p.wrap(ansiDim, "│"),
	)

	subPlain := fmt.Sprintf("  Repo: %s", truncateRunes(norm.RepoName, 30))
	if len(norm.Repos) > 0 {
		names := make([]string, 0, len(norm.Repos))
		for _, repo := range norm.Repos {
			if repo.RepoName != "" {
				names = append(names, repo.RepoName)
			}
		}
		repoList := strings.Join(names, ", ")
		if repoList != "" {
			subPlain = fmt.Sprintf("  Repos (%d): %s", len(norm.Repos), truncateRunes(repoList, 50))
		} else {
			subPlain = fmt.Sprintf("  Repos: %d", len(norm.Repos))
		}
	}

	scopeTokens := buildScopeTokens(norm)
	if len(scopeTokens) == 0 {
		combined := subPlain + "  ·  Window: all non-merge commits"
		if utf8.RuneCountInString(combined) <= innerWidth-1 {
			subPlain = combined
			scopeTokens = nil
		}
	} else if len(scopeTokens) == 1 && norm.Since != "" && len(norm.Repos) == 0 {
		combined := subPlain + "  ·  Since: " + truncateRunes(norm.Since, 22)
		if utf8.RuneCountInString(combined) <= innerWidth-1 {
			subPlain = combined
			scopeTokens = nil
		}
	}

	subPlain = truncateRunes(subPlain, innerWidth-1)
	subPad := maxInt(0, innerWidth-utf8.RuneCountInString(subPlain))
	fmt.Fprintf(&buf, "%s%s%s%s\n",
		p.wrap(ansiDim, "│"),
		subPlain,
		strings.Repeat(" ", subPad),
		p.wrap(ansiDim, "│"),
	)
	if len(scopeTokens) > 0 {
		scopeLine := "  " + strings.Join(scopeTokens, "  ·  ")
		scopeLine = truncateRunes(scopeLine, innerWidth-1)
		scopePad := maxInt(0, innerWidth-utf8.RuneCountInString(scopeLine))
		fmt.Fprintf(&buf, "%s%s%s%s\n",
			p.wrap(ansiDim, "│"),
			scopeLine,
			strings.Repeat(" ", scopePad),
			p.wrap(ansiDim, "│"),
		)
	}
	fmt.Fprintln(&buf, p.wrap(ansiDim, midBorder))

	totalAdd := norm.Human.Additions + norm.AI.Additions
	totalDel := norm.Human.Deletions + norm.AI.Deletions
	summaryLeft := fmt.Sprintf("  Total Commits: %s", formatInt(norm.TotalCommits))
	summaryMid := fmt.Sprintf("  Changed LOC: %s", formatInt(norm.TotalLines))
	summaryRight := fmt.Sprintf("(+%s / -%s)", formatInt(totalAdd), formatInt(totalDel))
	summaryPlainLen := utf8.RuneCountInString(summaryLeft) + utf8.RuneCountInString(summaryMid) + 1 + utf8.RuneCountInString(summaryRight)
	summaryPad := maxInt(0, innerWidth-summaryPlainLen)

	coloredRight := fmt.Sprintf("(%s / %s)",
		p.wrap(ansiGreen, "+"+formatInt(totalAdd)),
		p.wrap(ansiRed, "-"+formatInt(totalDel)),
	)
	fmt.Fprintf(&buf, "%s%s%s %s%s%s\n",
		p.wrap(ansiDim, "│"),
		p.wrap(ansiBold, summaryLeft),
		summaryMid,
		coloredRight,
		strings.Repeat(" ", summaryPad),
		p.wrap(ansiDim, "│"),
	)
	fmt.Fprintln(&buf, p.wrap(ansiDim, botBorder))
	fmt.Fprintln(&buf)

	// Human vs AI Breakdown
	fmt.Fprintln(&buf, p.wrap(ansiBold, "▸ Human vs AI Breakdown"))
	const barWidth = 24

	fmt.Fprintf(&buf, "  %-14s %s  %6.1f%%  %s commits\n",
		"AI Commits",
		renderProgressBar(norm.AI.CommitPercent, barWidth, p, ansiMagenta),
		safeFloat(norm.AI.CommitPercent),
		padLeft(formatInt(norm.AI.Commits), 6),
	)
	fmt.Fprintf(&buf, "  %-14s %s  %6.1f%%  %s commits\n",
		"Human Commits",
		renderProgressBar(norm.Human.CommitPercent, barWidth, p, ansiGreen),
		safeFloat(norm.Human.CommitPercent),
		padLeft(formatInt(norm.Human.Commits), 6),
	)
	fmt.Fprintf(&buf, "  %-14s %s  %6.1f%%  %s  %s\n",
		"AI Lines",
		renderProgressBar(norm.AI.LinesPercent, barWidth, p, ansiCyan),
		safeFloat(norm.AI.LinesPercent),
		p.wrap(ansiGreen, padLeft("+"+formatInt(norm.AI.Additions), 8)),
		p.wrap(ansiRed, padLeft("-"+formatInt(norm.AI.Deletions), 8)),
	)
	fmt.Fprintf(&buf, "  %-14s %s  %6.1f%%  %s  %s\n",
		"Human Lines",
		renderProgressBar(norm.Human.LinesPercent, barWidth, p, ansiBlue),
		safeFloat(norm.Human.LinesPercent),
		p.wrap(ansiGreen, padLeft("+"+formatInt(norm.Human.Additions), 8)),
		p.wrap(ansiRed, padLeft("-"+formatInt(norm.Human.Deletions), 8)),
	)

	// Role Leaderboards
	renderRoleSection(&buf, "Top Implementer Models", norm.Implementers, true, p, ansiCyan)
	renderRoleSection(&buf, "Top Planner Models", norm.Planners, true, p, ansiMagenta)
	renderRoleSection(&buf, "Top Orchestrator Models", norm.Orchestrators, false, p, ansiYellow)
	renderRoleSection(&buf, "Top Reviewer Models", norm.Reviewers, false, p, ansiGreen)
	renderRoleSection(&buf, "Top Committer Models", norm.Committers, false, p, ansiBlue)
	renderRoleSection(&buf, "Top Agent Harnesses", norm.Harnesses, false, p, ansiCyan)
	renderRoleSection(&buf, "Top Verification Tools", norm.Tools, false, p, ansiYellow)

	if len(norm.Trends) > 0 {
		renderTrendSection(&buf, norm, p)
	}
	if len(norm.Repos) > 0 {
		renderRepoBreakdownSection(&buf, norm.Repos, p)
	}

	_, err := w.Write(buf.Bytes())
	return err
}

// RenderMarkdown writes r as GitHub-Flavored Markdown (without ANSI escape sequences) to w.
func RenderMarkdown(w io.Writer, r *Report) error {
	if w == nil {
		return fmt.Errorf("nil writer")
	}
	norm := normalizeReport(r)

	var buf bytes.Buffer
	fmt.Fprintf(&buf, "# AI Provenance Report — %s\n\n", mdInlineEscape(norm.RepoName))

	scope := buildScopeTokens(norm)
	if len(norm.Repos) > 0 {
		scope = append([]string{fmt.Sprintf("Repositories: %d", len(norm.Repos))}, scope...)
	}
	if len(scope) > 0 {
		fmt.Fprintf(&buf, "> %s\n\n", mdInlineEscape(strings.Join(scope, " · ")))
	}

	totalAdd := norm.Human.Additions + norm.AI.Additions
	totalDel := norm.Human.Deletions + norm.AI.Deletions

	buf.WriteString("## Summary\n\n")
	buf.WriteString("| Metric | Commits | Commit % | Additions | Deletions | LOC % |\n")
	buf.WriteString("|---|---:|---:|---:|---:|---:|\n")
	fmt.Fprintf(&buf, "| AI-Assisted | %s | %.1f%% | +%s | -%s | %.1f%% |\n",
		formatInt(norm.AI.Commits), safeFloat(norm.AI.CommitPercent),
		formatInt(norm.AI.Additions), formatInt(norm.AI.Deletions), safeFloat(norm.AI.LinesPercent))
	fmt.Fprintf(&buf, "| Human Solo | %s | %.1f%% | +%s | -%s | %.1f%% |\n",
		formatInt(norm.Human.Commits), safeFloat(norm.Human.CommitPercent),
		formatInt(norm.Human.Additions), formatInt(norm.Human.Deletions), safeFloat(norm.Human.LinesPercent))
	totalCommitPct := 0.0
	if norm.TotalCommits > 0 {
		totalCommitPct = 100.0
	}
	totalLinesPct := 0.0
	if norm.TotalLines > 0 {
		totalLinesPct = 100.0
	}
	fmt.Fprintf(&buf, "| **Total** | **%s** | **%.1f%%** | **+%s** | **-%s** | **%.1f%%** |\n\n",
		formatInt(norm.TotalCommits), totalCommitPct, formatInt(totalAdd), formatInt(totalDel), totalLinesPct)

	if len(norm.Repos) > 0 {
		buf.WriteString("## Repositories\n\n")
		buf.WriteString("| Repository | Total Commits | AI Commits | AI % | Changed LOC | AI LOC % |\n")
		buf.WriteString("|---|---:|---:|---:|---:|---:|\n")
		for _, repo := range norm.Repos {
			fmt.Fprintf(&buf, "| %s | %s | %s | %.1f%% | %s | %.1f%% |\n",
				mdCell(repo.RepoName),
				formatInt(repo.TotalCommits),
				formatInt(repo.AICommits),
				safeFloat(repo.AICommitPercent),
				formatInt(repo.TotalLines),
				safeFloat(repo.AILinesPercent),
			)
		}
		buf.WriteByte('\n')
	}

	writeMDRoleTable(&buf, "Top Implementer Models", "Model", norm.Implementers, true)
	writeMDRoleTable(&buf, "Top Planner Models", "Model", norm.Planners, true)
	writeMDRoleTable(&buf, "Top Orchestrator Models", "Model", norm.Orchestrators, false)
	writeMDRoleTable(&buf, "Top Reviewer Models", "Model", norm.Reviewers, false)
	writeMDRoleTable(&buf, "Top Committer Models", "Model", norm.Committers, false)
	writeMDRoleTable(&buf, "Top Agent Harnesses", "Harness", norm.Harnesses, false)
	writeMDRoleTable(&buf, "Top Verification Tools", "Tool", norm.Tools, false)

	if len(norm.Trends) > 0 {
		title := "AI Ratio Trend"
		switch norm.TrendGranularity {
		case "week":
			title += " (Weekly)"
		case "month":
			title += " (Monthly)"
		}
		fmt.Fprintf(&buf, "## %s\n\n", title)
		fmt.Fprintf(&buf, "Sparkline: `%s`\n\n", Sparkline(norm.Trends))
		buf.WriteString("| Period | Total Commits | AI Commits | Human Commits | AI Commit % | Additions | Deletions | AI LOC % |\n")
		buf.WriteString("|---|---:|---:|---:|---:|---:|---:|---:|\n")
		for _, tb := range norm.Trends {
			fmt.Fprintf(&buf, "| %s | %s | %s | %s | %.1f%% | +%s | -%s | %.1f%% |\n",
				mdCell(tb.Period),
				formatInt(tb.TotalCommits),
				formatInt(tb.AICommits),
				formatInt(tb.HumanCommits),
				safeFloat(tb.AICommitPercent),
				formatInt(tb.Additions),
				formatInt(tb.Deletions),
				safeFloat(tb.AILinesPercent),
			)
		}
		buf.WriteByte('\n')
	}

	_, err := w.Write(buf.Bytes())
	return err
}

func writeMDRoleTable(buf *bytes.Buffer, heading, colHeader string, items []ModelCount, alwaysShow bool) {
	if len(items) == 0 && !alwaysShow {
		return
	}
	fmt.Fprintf(buf, "### %s\n\n", heading)
	if len(items) == 0 {
		buf.WriteString("_None recorded._\n\n")
		return
	}
	fmt.Fprintf(buf, "| %s | Commits | Commit %% | Additions | Deletions | Lines | LOC %% |\n", colHeader)
	buf.WriteString("|---|---:|---:|---:|---:|---:|---:|\n")
	for _, it := range items {
		fmt.Fprintf(buf, "| %s | %s | %.1f%% | +%s | -%s | %s | %.1f%% |\n",
			mdCell(it.Model),
			formatInt(it.Commits),
			safeFloat(it.Percent),
			formatInt(it.Additions),
			formatInt(it.Deletions),
			formatInt(it.Lines),
			safeFloat(it.LinesPercent),
		)
	}
	buf.WriteByte('\n')
}

// Sparkline renders a Unicode block sparkline (`▁▂▃▄▅▆▇█`) for trend AI commit ratios.
func Sparkline(trends []TrendBucket) string {
	if len(trends) == 0 {
		return ""
	}
	blocks := []rune("▁▂▃▄▅▆▇█")
	out := make([]rune, len(trends))
	for i, b := range trends {
		pct := safeFloat(b.AICommitPercent)
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		idx := int(math.Round(pct / 100.0 * float64(len(blocks)-1)))
		if idx < 0 {
			idx = 0
		}
		if idx >= len(blocks) {
			idx = len(blocks) - 1
		}
		out[i] = blocks[idx]
	}
	return string(out)
}

func buildScopeTokens(r *Report) []string {
	var tokens []string
	if r.RevRange != "" {
		tokens = append(tokens, "Range: "+mdInlineEscape(r.RevRange))
	}
	if r.Since != "" {
		tokens = append(tokens, "Since: "+mdInlineEscape(r.Since))
	}
	if r.Until != "" {
		tokens = append(tokens, "Until: "+mdInlineEscape(r.Until))
	}
	if r.Author != "" {
		tokens = append(tokens, "Author: "+mdInlineEscape(r.Author))
	}
	if len(r.Paths) > 0 {
		escaped := make([]string, 0, len(r.Paths))
		for _, p := range r.Paths {
			escaped = append(escaped, mdInlineEscape(p))
		}
		tokens = append(tokens, "Paths: "+strings.Join(escaped, ", "))
	}
	if r.Normalized {
		tokens = append(tokens, "Normalized: yes")
	}
	return tokens
}

func renderRoleSection(buf *bytes.Buffer, title string, items []ModelCount, alwaysShow bool, p palette, barColor string) {
	if len(items) == 0 && !alwaysShow {
		return
	}
	fmt.Fprintln(buf)
	fmt.Fprintln(buf, p.wrap(ansiBold, "▸ "+title))
	if len(items) == 0 {
		fmt.Fprintln(buf, p.wrap(ansiDim, "  (none recorded)"))
		return
	}

	modelColWidth := 28
	showLOC := false
	addColWidth := 0
	delColWidth := 0
	for _, it := range items {
		l := utf8.RuneCountInString(it.Model)
		if l > modelColWidth {
			modelColWidth = l
		}
		if it.Additions > 0 || it.Deletions > 0 || it.Lines > 0 {
			showLOC = true
		}
		if aw := utf8.RuneCountInString("+" + formatInt(it.Additions)); aw > addColWidth {
			addColWidth = aw
		}
		if dw := utf8.RuneCountInString("-" + formatInt(it.Deletions)); dw > delColWidth {
			delColWidth = dw
		}
	}
	if modelColWidth > 38 {
		modelColWidth = 38
	}

	const roleBarWidth = 18
	for idx, it := range items {
		rankStr := fmt.Sprintf("%d.", idx+1)
		name := padRight(truncateRunes(it.Model, modelColWidth), modelColWidth)
		bar := renderProgressBar(it.Percent, roleBarWidth, p, barColor)
		unit := "commits"
		if it.Commits == 1 {
			unit = "commit "
		}
		if showLOC {
			addStr := padLeft("+"+formatInt(it.Additions), addColWidth)
			delStr := padLeft("-"+formatInt(it.Deletions), delColWidth)
			fmt.Fprintf(buf, "  %s %s  %s  %6.1f%%  %s %s  (%s / %s)\n",
				p.wrap(ansiDim, padLeft(rankStr, 2)),
				name,
				bar,
				safeFloat(it.Percent),
				padLeft(formatInt(it.Commits), 5),
				unit,
				p.wrap(ansiGreen, addStr),
				p.wrap(ansiRed, delStr),
			)
		} else {
			fmt.Fprintf(buf, "  %s %s  %s  %6.1f%%  %s %s\n",
				p.wrap(ansiDim, padLeft(rankStr, 2)),
				name,
				bar,
				safeFloat(it.Percent),
				padLeft(formatInt(it.Commits), 5),
				unit,
			)
		}
	}
}

func renderTrendSection(buf *bytes.Buffer, norm *Report, p palette) {
	fmt.Fprintln(buf)
	title := "▸ AI Ratio Trend"
	switch norm.TrendGranularity {
	case "week":
		title += " (Weekly)"
	case "month":
		title += " (Monthly)"
	}
	fmt.Fprintln(buf, p.wrap(ansiBold, title))

	spark := Sparkline(norm.Trends)
	first := norm.Trends[0]
	last := norm.Trends[len(norm.Trends)-1]
	periodSpan := first.Period
	if len(norm.Trends) > 1 {
		periodSpan = first.Period + " .. " + last.Period
	}
	fmt.Fprintf(buf, "  Sparkline: %s  (%s, latest %.1f%%)\n",
		p.wrap(ansiCyan, spark),
		periodSpan,
		safeFloat(last.AICommitPercent),
	)

	display := norm.Trends
	if len(display) > 12 {
		display = display[len(display)-12:]
	}
	const trendBarWidth = 14
	for _, tb := range display {
		bar := renderProgressBar(tb.AICommitPercent, trendBarWidth, p, ansiCyan)
		countStr := padLeft(fmt.Sprintf("%s/%s", formatInt(tb.AICommits), formatInt(tb.TotalCommits)), 9)
		addStr := padLeft("+"+formatInt(tb.Additions), 6)
		delStr := padLeft("-"+formatInt(tb.Deletions), 6)
		fmt.Fprintf(buf, "  %-10s %s  %6.1f%%  %s commits  %s %s\n",
			tb.Period,
			bar,
			safeFloat(tb.AICommitPercent),
			countStr,
			p.wrap(ansiGreen, addStr),
			p.wrap(ansiRed, delStr),
		)
	}
}

func renderRepoBreakdownSection(buf *bytes.Buffer, repos []RepoSummary, p palette) {
	fmt.Fprintln(buf)
	fmt.Fprintln(buf, p.wrap(ansiBold, "▸ Repository Breakdown"))

	nameColW := 22
	for _, repo := range repos {
		if l := utf8.RuneCountInString(repo.RepoName); l > nameColW {
			nameColW = l
		}
	}
	if nameColW > 34 {
		nameColW = 34
	}

	const repoBarWidth = 16
	for _, repo := range repos {
		name := padRight(truncateRunes(repo.RepoName, nameColW), nameColW)
		bar := renderProgressBar(repo.AICommitPercent, repoBarWidth, p, ansiMagenta)
		countStr := padLeft(fmt.Sprintf("%s/%s", formatInt(repo.AICommits), formatInt(repo.TotalCommits)), 9)
		addStr := padLeft("+"+formatInt(repo.Additions), 7)
		delStr := padLeft("-"+formatInt(repo.Deletions), 7)
		fmt.Fprintf(buf, "  %s  %s  %6.1f%%  %s commits  %s %s\n",
			name,
			bar,
			safeFloat(repo.AICommitPercent),
			countStr,
			p.wrap(ansiGreen, addStr),
			p.wrap(ansiRed, delStr),
		)
	}
}

func mdCell(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "|", "\\|")
	return s
}

func mdInlineEscape(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return s
}

func safeFloat(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

func renderProgressBar(percent float64, width int, p palette, fillColor string) string {
	percent = safeFloat(percent)
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	filled := int(math.Round(percent / 100.0 * float64(width)))
	if percent > 0 && filled == 0 {
		filled = 1
	}
	if filled > width {
		filled = width
	}
	empty := width - filled

	filledStr := strings.Repeat("█", filled)
	emptyStr := strings.Repeat("░", empty)
	if !p.enabled {
		return filledStr + emptyStr
	}
	var out strings.Builder
	if filled > 0 {
		out.WriteString(p.wrap(fillColor, filledStr))
	}
	if empty > 0 {
		out.WriteString(p.wrap(ansiDim, emptyStr))
	}
	return out.String()
}

type palette struct {
	enabled bool
}

func (p palette) wrap(code, text string) string {
	if !p.enabled || text == "" {
		return text
	}
	return code + text + ansiReset
}

func formatInt(n int) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := strconv.Itoa(n)
	if len(s) <= 3 {
		if neg {
			return "-" + s
		}
		return s
	}
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
		if len(s) > rem {
			b.WriteByte(',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		b.WriteString(s[i : i+3])
		if i+3 < len(s) {
			b.WriteByte(',')
		}
	}
	return b.String()
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return "…"
	}
	runes := []rune(s)
	return string(runes[:maxRunes-1]) + "…"
}

func padRight(s string, width int) string {
	n := utf8.RuneCountInString(s)
	if n >= width {
		return s
	}
	return s + strings.Repeat(" ", width-n)
}

func padLeft(s string, width int) string {
	n := utf8.RuneCountInString(s)
	if n >= width {
		return s
	}
	return strings.Repeat(" ", width-n) + s
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
