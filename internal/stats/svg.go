package stats

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// BadgeTheme selects the color palette embedded in the generated SVG card.
type BadgeTheme string

const (
	ThemeAuto  BadgeTheme = "auto"
	ThemeDark  BadgeTheme = "dark"
	ThemeLight BadgeTheme = "light"
)

// ParseBadgeTheme parses "auto", "dark", or "light" (case-insensitive; empty defaults to ThemeAuto).
func ParseBadgeTheme(s string) (BadgeTheme, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", string(ThemeAuto):
		return ThemeAuto, nil
	case string(ThemeDark):
		return ThemeDark, nil
	case string(ThemeLight):
		return ThemeLight, nil
	default:
		return "", fmt.Errorf("invalid badge theme %q (expected auto, dark, or light)", s)
	}
}

const (
	svgDarkVars = `      --bg-card: #0d1117;
      --bg-panel: #161b22;
      --bg-track: #21262d;
      --border: #30363d;
      --divider: #21262d;
      --text-primary: #f0f6fc;
      --text-body: #c9d1d9;
      --text-muted: #8b949e;
      --text-empty: #6e7681;
      --accent-blue: #58a6ff;
      --accent-blue-2: #79c0ff;
      --accent-blue-3: #a5d6ff;
      --accent-blue-4: #388bfd;
      --accent-purple: #a371f7;
      --accent-purple-2: #d2a8ff;
      --accent-purple-3: #bc8cff;
      --accent-purple-4: #8957e5;
      --accent-green: #3fb950;
      --accent-green-bar: #2ea043;
      --grad-commit-start: #388bfd;
      --grad-commit-end: #58a6ff;
      --grad-loc-start: #8957e5;
      --grad-loc-end: #a371f7;`

	svgLightVars = `      --bg-card: #ffffff;
      --bg-panel: #f6f8fa;
      --bg-track: #eaeef2;
      --border: #d0d7de;
      --divider: #d8dee4;
      --text-primary: #1f2328;
      --text-body: #24292f;
      --text-muted: #656d76;
      --text-empty: #6e7781;
      --accent-blue: #0969da;
      --accent-blue-2: #218bff;
      --accent-blue-3: #54aeff;
      --accent-blue-4: #0550ae;
      --accent-purple: #8250df;
      --accent-purple-2: #a475f9;
      --accent-purple-3: #c297ff;
      --accent-purple-4: #6639ba;
      --accent-green: #1a7f37;
      --accent-green-bar: #2da44e;
      --grad-commit-start: #0969da;
      --grad-commit-end: #218bff;
      --grad-loc-start: #8250df;
      --grad-loc-end: #a475f9;`
)

type svgGradientFallbacks struct {
	accentBlue   string
	accentPurple string
	accentGreen  string
	commitStart  string
	commitEnd    string
	locStart     string
	locEnd       string
}

func gradientFallbacksForTheme(theme BadgeTheme) svgGradientFallbacks {
	if theme == ThemeLight {
		return svgGradientFallbacks{
			accentBlue:   "#0969da",
			accentPurple: "#8250df",
			accentGreen:  "#1a7f37",
			commitStart:  "#0969da",
			commitEnd:    "#218bff",
			locStart:     "#8250df",
			locEnd:       "#a475f9",
		}
	}
	return svgGradientFallbacks{
		accentBlue:   "#58a6ff",
		accentPurple: "#a371f7",
		accentGreen:  "#3fb950",
		commitStart:  "#388bfd",
		commitEnd:    "#58a6ff",
		locStart:     "#8957e5",
		locEnd:       "#a371f7",
	}
}

// RenderBadgeSVG renders r as an 840px standalone SVG card using ThemeAuto.
func RenderBadgeSVG(r *Report) ([]byte, error) {
	return RenderBadgeSVGWithTheme(r, ThemeAuto)
}

// RenderBadgeSVGWithTheme renders r as an 840px standalone SVG card using theme.
func RenderBadgeSVGWithTheme(r *Report, theme BadgeTheme) ([]byte, error) {
	resolvedTheme, err := ParseBadgeTheme(string(theme))
	if err != nil {
		return nil, err
	}
	norm := normalizeReport(r)

	const (
		cardWidth    = 840
		maxSVGRows   = 10
		section2TopY = 198
		rowStepY     = 32
		harnessH     = 40
	)

	implRows := norm.Implementers
	if len(implRows) > maxSVGRows {
		implRows = implRows[:maxSVGRows]
	}
	planRows := norm.Planners
	if len(planRows) > maxSVGRows {
		planRows = planRows[:maxSVGRows]
	}

	maxRows := maxInt(1, maxInt(len(implRows), len(planRows)))
	modelCardH := 44 + maxRows*rowStepY + 10
	harnessY := section2TopY + modelCardH + 12
	curY := harnessY + harnessH

	toolsY := 0
	const toolsH = 40
	if len(norm.Tools) > 0 {
		toolsY = curY + 12
		curY = toolsY + toolsH
	}

	trendY := 0
	const trendH = 116
	if len(norm.Trends) > 0 {
		trendY = curY + 12
		curY = trendY + trendH
	}

	reposY := 0
	reposH := 0
	var displayRepos []RepoSummary
	if len(norm.Repos) > 0 {
		displayRepos = norm.Repos
		if len(displayRepos) > 6 {
			displayRepos = displayRepos[:6]
		}
		reposY = curY + 12
		reposH = 44 + len(displayRepos)*24 + 8
		curY = reposY + reposH
	}

	footerY := curY + 26
	cardHeight := footerY + 18
	outerInnerH := cardHeight - 2

	var b bytes.Buffer
	b.Grow(6144)

	titleEsc := xmlEscape(fmt.Sprintf("%s — AI Provenance Analytics", norm.RepoName))
	descEsc := xmlEscape(fmt.Sprintf(
		"AI provenance report for %s: %d commits (AI %.1f%%, Human %.1f%%), %d LOC changed.",
		norm.RepoName, norm.TotalCommits, safeFloat(norm.AI.CommitPercent), safeFloat(norm.Human.CommitPercent), norm.TotalLines,
	))

	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d" role="img" aria-labelledby="git-by-card-title git-by-card-desc">`+"\n",
		cardWidth, cardHeight, cardWidth, cardHeight)
	fmt.Fprintf(&b, `  <title id="git-by-card-title">%s</title>`+"\n", titleEsc)
	fmt.Fprintf(&b, `  <desc id="git-by-card-desc">%s</desc>`+"\n\n", descEsc)

	// Gradients & clip paths (CSS variable classes + static base-theme hex fallbacks on every <stop>).
	fb := gradientFallbacksForTheme(resolvedTheme)
	fmt.Fprintf(&b, `  <defs>
    <linearGradient id="header-accent" x1="0%%" y1="0%%" x2="100%%" y2="0%%">
      <stop offset="0%%" class="stop-accent-blue" stop-color="%s"/>
      <stop offset="50%%" class="stop-accent-purple" stop-color="%s"/>
      <stop offset="100%%" class="stop-accent-green" stop-color="%s"/>
    </linearGradient>
    <linearGradient id="ai-commit-grad" x1="0%%" y1="0%%" x2="100%%" y2="0%%">
      <stop offset="0%%" class="stop-commit-start" stop-color="%s"/>
      <stop offset="100%%" class="stop-commit-end" stop-color="%s"/>
    </linearGradient>
    <linearGradient id="ai-loc-grad" x1="0%%" y1="0%%" x2="100%%" y2="0%%">
      <stop offset="0%%" class="stop-loc-start" stop-color="%s"/>
      <stop offset="100%%" class="stop-loc-end" stop-color="%s"/>
    </linearGradient>
    <clipPath id="outer-clip">
      <rect x="1" y="1" width="838" height="%d" rx="12"/>
    </clipPath>
    <clipPath id="commit-bar-clip">
      <rect x="36" y="114" width="768" height="10" rx="5"/>
    </clipPath>
    <clipPath id="loc-bar-clip">
      <rect x="36" y="160" width="768" height="10" rx="5"/>
    </clipPath>
  </defs>
`,
		fb.accentBlue, fb.accentPurple, fb.accentGreen,
		fb.commitStart, fb.commitEnd,
		fb.locStart, fb.locEnd,
		outerInnerH,
	)

	writeSVGThemeStyle(&b, resolvedTheme)

	// Outer Card Background & Header
	fmt.Fprintf(&b, `
  <!-- Outer Card Background &amp; Header -->
  <g clip-path="url(#outer-clip)">
    <rect x="1" y="1" width="838" height="%d" class="card-bg"/>
    <rect x="1" y="1" width="838" height="64" class="panel-bg"/>
    <rect x="1" y="1" width="838" height="3" fill="url(#header-accent)"/>
    <line x1="1" y1="65" x2="839" y2="65" class="header-divider"/>
  </g>
  <rect x="1" y="1" width="838" height="%d" rx="12" class="card-border"/>
`, outerInnerH, outerInnerH)

	// Header Content: 3-node Git topology icon + repo name + dynamic AI PROVENANCE pill + right summary
	b.WriteString(`
  <!-- Header Content -->
  <g transform="translate(24, 22)">
    <circle cx="6" cy="6" r="3" class="icon-blue"/>
    <circle cx="18" cy="6" r="3" class="icon-purple"/>
    <circle cx="6" cy="18" r="3" class="icon-green"/>
    <path d="M6 9 L6 15 M18 9 C18 13, 6 11, 6 15" class="icon-edge"/>
  </g>
`)
	repoDisplay := truncateRunes(norm.RepoName, 22)
	pillX := 54 + utf8.RuneCountInString(repoDisplay)*11 + 14
	if pillX < 112 {
		pillX = 112
	}
	if pillX > 310 {
		pillX = 310
	}
	headerMeta := fmt.Sprintf("%s Commits · %s LOC · Kernel Assisted-by Spec",
		formatInt(norm.TotalCommits), formatInt(norm.TotalLines))
	switch {
	case len(norm.Repos) > 0:
		headerMeta = fmt.Sprintf("%s Commits · %s LOC · %d Repos",
			formatInt(norm.TotalCommits), formatInt(norm.TotalLines), len(norm.Repos))
	case norm.RevRange != "":
		headerMeta = fmt.Sprintf("%s Commits · %s LOC · %s",
			formatInt(norm.TotalCommits), formatInt(norm.TotalLines), truncateRunes(norm.RevRange, 22))
	case norm.Since != "":
		headerMeta = fmt.Sprintf("%s Commits · %s LOC · Since %s",
			formatInt(norm.TotalCommits), formatInt(norm.TotalLines), truncateRunes(norm.Since, 18))
	}

	fmt.Fprintf(&b, `  <text x="54" y="40" class="mono title">%s</text>`+"\n", xmlEscape(repoDisplay))
	fmt.Fprintf(&b, `  <rect x="%d" y="23" width="124" height="22" rx="11" class="pill-bg"/>`+"\n", pillX)
	fmt.Fprintf(&b, `  <text x="%d" y="38" text-anchor="middle" class="sans badge-txt">AI PROVENANCE</text>`+"\n", pillX+62)
	fmt.Fprintf(&b, `  <text x="816" y="39" text-anchor="end" class="mono meta">%s</text>`+"\n", xmlEscape(headerMeta))

	// Section 1: Human vs AI Commit & LOC Ratio
	b.WriteString(`
  <!-- Section 1: Human vs AI Commit and LOC Ratio -->
  <rect x="20" y="80" width="800" height="106" rx="8" class="panel-card"/>
`)

	// Commit Ratio Row
	aiCommitLegend := fmt.Sprintf("AI-Assisted: %s (%.1f%%)", formatInt(norm.AI.Commits), safeFloat(norm.AI.CommitPercent))
	humanCommitLegend := fmt.Sprintf("Human Solo: %s (%.1f%%)", formatInt(norm.Human.Commits), safeFloat(norm.Human.CommitPercent))
	b.WriteString(`  <text x="36" y="105" class="sans sec-label">COMMITS</text>` + "\n")
	b.WriteString(`  <circle cx="110" cy="101" r="4" class="dot-blue"/>` + "\n")
	fmt.Fprintf(&b, `  <text x="120" y="105" class="mono model-name">%s</text>`+"\n", xmlEscape(aiCommitLegend))
	fmt.Fprintf(&b, `  <text x="792" y="105" text-anchor="end" class="mono model-name">%s</text>`+"\n", xmlEscape(humanCommitLegend))
	b.WriteString(`  <circle cx="800" cy="101" r="4" class="dot-green"/>` + "\n")
	writeRatioBar(&b, 36, 114, 768, 10, "commit-bar-clip", "ai-commit-grad", norm.TotalCommits > 0, norm.AI.Commits, norm.Human.Commits, norm.AI.CommitPercent)

	// LOC Ratio Row
	aiLOCLegend := fmt.Sprintf("AI: +%s / -%s (%.1f%%)", formatInt(norm.AI.Additions), formatInt(norm.AI.Deletions), safeFloat(norm.AI.LinesPercent))
	humanLOCLegend := fmt.Sprintf("Human: +%s / -%s (%.1f%%)", formatInt(norm.Human.Additions), formatInt(norm.Human.Deletions), safeFloat(norm.Human.LinesPercent))
	b.WriteString(`  <text x="36" y="151" class="sans sec-label">LOC CHANGED</text>` + "\n")
	b.WriteString(`  <circle cx="136" cy="147" r="4" class="dot-purple"/>` + "\n")
	fmt.Fprintf(&b, `  <text x="146" y="151" class="mono model-name">%s</text>`+"\n", xmlEscape(aiLOCLegend))
	fmt.Fprintf(&b, `  <text x="792" y="151" text-anchor="end" class="mono model-name">%s</text>`+"\n", xmlEscape(humanLOCLegend))
	b.WriteString(`  <circle cx="800" cy="147" r="4" class="dot-green"/>` + "\n")
	writeRatioBar(&b, 36, 160, 768, 10, "loc-bar-clip", "ai-loc-grad", norm.TotalLines > 0, norm.AI.Additions+norm.AI.Deletions, norm.Human.Additions+norm.Human.Deletions, norm.AI.LinesPercent)

	// Section 2: Equal-Height Model Leaderboard Cards
	writeModelCard(&b, 20, section2TopY, 392, modelCardH, "TOP IMPLEMENTERS", "X-Agent-Implementer", implRows, "impl-bar-")
	writeModelCard(&b, 428, section2TopY, 392, modelCardH, "TOP PLANNERS", "X-Agent-Planner", planRows, "plan-bar-")

	// Section 3: Dedicated Full-Width HARNESSES Bar
	harnessTextY := harnessY + 24
	fmt.Fprintf(&b, `
  <!-- Section 3: Harnesses Bar -->
  <rect x="20" y="%d" width="800" height="%d" rx="8" class="panel-card"/>
  <text x="36" y="%d" class="sans sec-label">HARNESSES</text>
`, harnessY, harnessH, harnessTextY)
	if summary := formatHarnessesSummary(norm.Harnesses); summary != "" {
		fmt.Fprintf(&b, `  <text x="128" y="%d" class="mono model-name">%s</text>`+"\n", harnessTextY, xmlEscape(summary))
	} else {
		fmt.Fprintf(&b, `  <text x="128" y="%d" class="sans empty-note">none recorded</text>`+"\n", harnessTextY)
	}
	fmt.Fprintf(&b, `  <text x="804" y="%d" text-anchor="end" class="mono sec-tag">X-Agent-Harness</text>`+"\n", harnessTextY)

	if len(norm.Tools) > 0 {
		toolsTextY := toolsY + 24
		fmt.Fprintf(&b, `
  <!-- Section 4: Verification Tools Bar -->
  <rect x="20" y="%d" width="800" height="%d" rx="8" class="panel-card"/>
  <text x="36" y="%d" class="sans sec-label">TOOLS</text>
  <text x="128" y="%d" class="mono model-name">%s</text>
  <text x="804" y="%d" text-anchor="end" class="mono sec-tag">Assisted-by [tool]</text>
`, toolsY, toolsH, toolsTextY, toolsTextY, xmlEscape(formatToolsSummary(norm.Tools)), toolsTextY)
	}

	if len(norm.Trends) > 0 {
		writeTrendSVGSection(&b, trendY, trendH, norm.TrendGranularity, norm.Trends)
	}

	if len(displayRepos) > 0 {
		writeReposSVGSection(&b, reposY, reposH, displayRepos, len(norm.Repos))
	}

	// Bottom Footer
	fmt.Fprintf(&b, `
  <!-- Bottom Footer -->
  <text x="24" y="%d" class="mono foot">$ git by stats --badge</text>
  <text x="804" y="%d" text-anchor="end" class="mono foot">GPG/SSH Intact · Worktree Safe · Zero Fake Co-Authors</text>
  <circle cx="812" cy="%d" r="3.5" class="dot-green"/>
</svg>
`, footerY, footerY, footerY-4)

	return b.Bytes(), nil
}

func writeSVGThemeStyle(b *bytes.Buffer, theme BadgeTheme) {
	b.WriteString("  <style>\n")
	switch theme {
	case ThemeDark:
		b.WriteString("    svg {\n")
		b.WriteString(svgDarkVars)
		b.WriteString("\n    }\n")
	case ThemeLight:
		b.WriteString("    svg {\n")
		b.WriteString(svgLightVars)
		b.WriteString("\n    }\n")
	default:
		b.WriteString("    svg {\n")
		b.WriteString(svgDarkVars)
		b.WriteString("\n    }\n")
		b.WriteString("    @media (prefers-color-scheme: light) {\n")
		b.WriteString("      svg {\n")
		b.WriteString(svgLightVars)
		b.WriteString("\n      }\n")
		b.WriteString("    }\n")
	}
	b.WriteString(`    .sans { font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", "Noto Sans", Helvetica, Arial, sans-serif; }
    .mono { font-family: ui-monospace, SFMono-Regular, "SF Mono", Menlo, Consolas, "Liberation Mono", monospace; }
    .card-bg { fill: var(--bg-card); }
    .panel-bg { fill: var(--bg-panel); }
    .panel-card { fill: var(--bg-panel); stroke: var(--border); stroke-width: 1; }
    .card-border { fill: none; stroke: var(--border); stroke-width: 1.5; }
    .header-divider { stroke: var(--border); stroke-width: 1; }
    .inner-divider { stroke: var(--divider); stroke-width: 1; }
    .pill-bg { fill: var(--bg-card); stroke: var(--border); stroke-width: 1; }
    .track { fill: var(--bg-track); }
    .bar-human { fill: var(--accent-green-bar); }
    .dot-blue { fill: var(--accent-blue); }
    .dot-purple { fill: var(--accent-purple); }
    .dot-green { fill: var(--accent-green); }
    .icon-blue { fill: none; stroke: var(--accent-blue); stroke-width: 1.8; }
    .icon-purple { fill: none; stroke: var(--accent-purple); stroke-width: 1.8; }
    .icon-green { fill: none; stroke: var(--accent-green); stroke-width: 1.8; }
    .icon-edge { fill: none; stroke: var(--text-muted); stroke-width: 1.6; stroke-linecap: round; }
    .impl-bar-0 { fill: var(--accent-blue); }
    .impl-bar-1 { fill: var(--accent-blue-2); }
    .impl-bar-2 { fill: var(--accent-blue-3); }
    .impl-bar-3 { fill: var(--accent-blue-4); }
    .plan-bar-0 { fill: var(--accent-purple); }
    .plan-bar-1 { fill: var(--accent-purple-2); }
    .plan-bar-2 { fill: var(--accent-purple-3); }
    .plan-bar-3 { fill: var(--accent-purple-4); }
    .stop-accent-blue { stop-color: var(--accent-blue); }
    .stop-accent-purple { stop-color: var(--accent-purple); }
    .stop-accent-green { stop-color: var(--accent-green); }
    .stop-commit-start { stop-color: var(--grad-commit-start); }
    .stop-commit-end { stop-color: var(--grad-commit-end); }
    .stop-loc-start { stop-color: var(--grad-loc-start); }
    .stop-loc-end { stop-color: var(--grad-loc-end); }
    .title { fill: var(--text-primary); font-size: 18px; font-weight: 700; }
    .badge-txt { fill: var(--accent-blue); font-size: 10.5px; font-weight: 600; letter-spacing: 0.6px; }
    .meta { fill: var(--text-muted); font-size: 12px; }
    .sec-label { fill: var(--text-muted); font-size: 11px; font-weight: 700; letter-spacing: 0.5px; }
    .sec-head { fill: var(--text-primary); font-size: 11.5px; font-weight: 700; letter-spacing: 0.5px; }
    .sec-tag { fill: var(--text-muted); font-size: 10.5px; }
    .model-name { fill: var(--text-body); font-size: 12px; }
    .model-stat { fill: var(--text-muted); font-size: 11.5px; }
    .empty-note { fill: var(--text-empty); font-size: 11.5px; font-style: italic; }
    .foot { fill: var(--text-muted); font-size: 11.5px; }
    .trend-grid { stroke: var(--divider); stroke-width: 1; stroke-dasharray: 3 3; }
    .trend-axis { fill: var(--text-muted); font-size: 10px; }
    .trend-area { fill: var(--accent-blue); fill-opacity: 0.16; }
    .trend-line { fill: none; stroke: var(--accent-blue); stroke-width: 2.2; stroke-linecap: round; stroke-linejoin: round; }
    .trend-dot { fill: var(--accent-blue); stroke: var(--bg-panel); stroke-width: 1.5; }
    .repo-bar { fill: var(--accent-purple); }
  </style>
`)
}

func writeRatioBar(b *bytes.Buffer, x, y, width, height int, clipID, aiGradID string, hasData bool, aiValue, humanValue int, aiPercent float64) {
	fmt.Fprintf(b, `  <g clip-path="url(#%s)">`+"\n", clipID)
	fmt.Fprintf(b, `    <rect x="%d" y="%d" width="%d" height="%d" class="track"/>`+"\n", x, y, width, height)
	if !hasData {
		b.WriteString("  </g>\n")
		return
	}
	aiPercent = safeFloat(aiPercent)
	if aiPercent < 0 {
		aiPercent = 0
	}
	if aiPercent > 100 {
		aiPercent = 100
	}

	hasAI := aiValue > 0 || (aiValue == 0 && humanValue == 0 && aiPercent > 0)
	hasHuman := humanValue > 0 || (aiValue == 0 && humanValue == 0 && aiPercent < 100)

	const (
		gap     = 2.0
		minSegW = 4.0
	)
	totalW := float64(width)
	switch {
	case hasAI && hasHuman:
		avail := totalW - gap
		aiW := avail * (aiPercent / 100.0)
		if aiW < minSegW {
			aiW = minSegW
		}
		if aiW > avail-minSegW {
			aiW = avail - minSegW
		}
		aiW = math.Round(aiW*100) / 100
		humanX := float64(x) + aiW + gap
		humanW := math.Round((avail-aiW)*100) / 100
		fmt.Fprintf(b, `    <rect x="%d" y="%d" width="%.2f" height="%d" fill="url(#%s)"/>`+"\n", x, y, aiW, height, aiGradID)
		fmt.Fprintf(b, `    <rect x="%.2f" y="%d" width="%.2f" height="%d" class="bar-human"/>`+"\n", humanX, y, humanW, height)
	case hasAI:
		fmt.Fprintf(b, `    <rect x="%d" y="%d" width="%d" height="%d" fill="url(#%s)"/>`+"\n", x, y, width, height, aiGradID)
	case hasHuman:
		fmt.Fprintf(b, `    <rect x="%d" y="%d" width="%d" height="%d" class="bar-human"/>`+"\n", x, y, width, height)
	}
	b.WriteString("  </g>\n")
}

func writeModelCard(b *bytes.Buffer, colX, cardTop, cardW, cardH int, heading, trailerTag string, rows []ModelCount, barClassPrefix string) {
	fmt.Fprintf(b, `
  <rect x="%d" y="%d" width="%d" height="%d" rx="8" class="panel-card"/>
  <text x="%d" y="%d" class="sans sec-head">%s</text>
  <text x="%d" y="%d" text-anchor="end" class="mono sec-tag">%s</text>
  <line x1="%d" y1="%d" x2="%d" y2="%d" class="inner-divider"/>
`,
		colX, cardTop, cardW, cardH,
		colX+16, cardTop+23, xmlEscape(heading),
		colX+376, cardTop+23, xmlEscape(trailerTag),
		colX, cardTop+34, colX+cardW, cardTop+34,
	)

	if len(rows) == 0 {
		fmt.Fprintf(b, `  <text x="%d" y="%d" class="sans empty-note">No models recorded yet</text>`+"\n",
			colX+16, cardTop+58)
		return
	}

	const barW = 118
	for i, row := range rows {
		rowY := cardTop + 58 + i*32
		barY := rowY - 9
		displayModel := shortModelID(row.Model)
		if displayModel == "" {
			displayModel = strings.TrimSpace(row.Model)
		}
		displayModel = truncateRunes(displayModel, 20)
		rowPct := safeFloat(row.Percent)
		stat := fmt.Sprintf("%s (%.1f%%)", formatInt(row.Commits), rowPct)

		fmt.Fprintf(b, `  <text x="%d" y="%d" class="mono model-name">%s</text>`+"\n", colX+16, rowY, xmlEscape(displayModel))
		fmt.Fprintf(b, `  <rect x="%d" y="%d" width="%d" height="8" rx="4" class="track"/>`+"\n", colX+168, barY, barW)

		pct := rowPct
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		fillW := float64(barW) * (pct / 100.0)
		if pct > 0 && fillW < 4 {
			fillW = 4
		}
		if fillW > float64(barW) {
			fillW = float64(barW)
		}
		if fillW > 0 {
			fillW = math.Round(fillW*100) / 100
			fmt.Fprintf(b, `  <rect x="%d" y="%d" width="%.2f" height="8" rx="4" class="%s%d"/>`+"\n",
				colX+168, barY, fillW, barClassPrefix, i%4)
		}
		fmt.Fprintf(b, `  <text x="%d" y="%d" text-anchor="end" class="mono model-stat">%s</text>`+"\n",
			colX+376, rowY, xmlEscape(stat))
	}
}

func harnessBaseName(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if idx := strings.LastIndexByte(s, '@'); idx > 0 {
		s = strings.TrimSpace(s[:idx])
	}
	return s
}

func formatHarnessesSummary(harnesses []ModelCount) string {
	if len(harnesses) == 0 {
		return ""
	}
	seen := make(map[string]struct{}, len(harnesses))
	names := make([]string, 0, len(harnesses))
	for _, h := range harnesses {
		name := harnessBaseName(h.Model)
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}
	if len(names) == 0 {
		return ""
	}
	return truncateRunes(strings.Join(names, " · "), 66)
}

func formatToolsSummary(tools []ModelCount) string {
	if len(tools) == 0 {
		return ""
	}
	seen := make(map[string]struct{}, len(tools))
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		name := strings.TrimSpace(t.Model)
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}
	if len(names) == 0 {
		return ""
	}
	return truncateRunes(strings.Join(names, " · "), 66)
}

func writeTrendSVGSection(b *bytes.Buffer, topY, height int, gran string, trends []TrendBucket) {
	if len(trends) == 0 {
		return
	}
	granLabel := "Periods"
	switch gran {
	case "week":
		granLabel = "Weekly"
	case "month":
		granLabel = "Monthly"
	}
	tag := fmt.Sprintf("%s · %d buckets", granLabel, len(trends))

	fmt.Fprintf(b, `
  <!-- Trend Visualization -->
  <rect x="20" y="%d" width="800" height="%d" rx="8" class="panel-card"/>
  <text x="36" y="%d" class="sans sec-head">AI RATIO TREND</text>
  <text x="804" y="%d" text-anchor="end" class="mono sec-tag">%s</text>
  <line x1="20" y1="%d" x2="820" y2="%d" class="inner-divider"/>
`, topY, height, topY+23, topY+23, xmlEscape(tag), topY+34, topY+34)

	const (
		plotX = 64.0
		plotW = 736.0
		plotH = 50.0
	)
	plotTop := float64(topY + 42)
	plotBottom := plotTop + plotH
	plotMid := plotTop + plotH/2.0

	fmt.Fprintf(b, `  <line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" class="trend-grid"/>`+"\n", plotX, plotTop, plotX+plotW, plotTop)
	fmt.Fprintf(b, `  <line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" class="trend-grid"/>`+"\n", plotX, plotMid, plotX+plotW, plotMid)
	fmt.Fprintf(b, `  <line x1="%.1f" y1="%.1f" x2="%.1f" y2="%.1f" class="trend-grid"/>`+"\n", plotX, plotBottom, plotX+plotW, plotBottom)
	fmt.Fprintf(b, `  <text x="58" y="%.1f" text-anchor="end" class="mono trend-axis">100%%</text>`+"\n", plotTop+3)
	fmt.Fprintf(b, `  <text x="58" y="%.1f" text-anchor="end" class="mono trend-axis">50%%</text>`+"\n", plotMid+3)
	fmt.Fprintf(b, `  <text x="58" y="%.1f" text-anchor="end" class="mono trend-axis">0%%</text>`+"\n", plotBottom+3)

	clampPct := func(v float64) float64 {
		v = safeFloat(v)
		if v < 0 {
			return 0
		}
		if v > 100 {
			return 100
		}
		return v
	}

	if len(trends) == 1 {
		pct := clampPct(trends[0].AICommitPercent)
		y := plotBottom - (pct/100.0)*plotH
		cx := plotX + plotW/2.0
		fmt.Fprintf(b, `  <path d="M %.2f,%.2f L %.2f,%.2f L %.2f,%.2f L %.2f,%.2f Z" class="trend-area"/>`+"\n",
			plotX, y, plotX+plotW, y, plotX+plotW, plotBottom, plotX, plotBottom)
		fmt.Fprintf(b, `  <polyline points="%.2f,%.2f %.2f,%.2f" class="trend-line"/>`+"\n",
			plotX, y, plotX+plotW, y)
		fmt.Fprintf(b, `  <circle cx="%.2f" cy="%.2f" r="3.5" class="trend-dot"/>`+"\n", cx, y)
		label := fmt.Sprintf("%s (%.1f%%)", trends[0].Period, pct)
		fmt.Fprintf(b, `  <text x="%.2f" y="%.1f" text-anchor="middle" class="mono trend-axis">%s</text>`+"\n",
			cx, plotBottom+16, xmlEscape(label))
		return
	}

	type pt struct{ x, y float64 }
	pts := make([]pt, len(trends))
	for i, tb := range trends {
		pct := clampPct(tb.AICommitPercent)
		x := plotX + (float64(i)/float64(len(trends)-1))*plotW
		y := plotBottom - (pct/100.0)*plotH
		pts[i] = pt{x: x, y: y}
	}

	var areaPath strings.Builder
	var linePts strings.Builder
	for i, p := range pts {
		if i == 0 {
			fmt.Fprintf(&areaPath, "M %.2f,%.2f", p.x, p.y)
		} else {
			fmt.Fprintf(&areaPath, " L %.2f,%.2f", p.x, p.y)
			linePts.WriteByte(' ')
		}
		fmt.Fprintf(&linePts, "%.2f,%.2f", p.x, p.y)
	}
	fmt.Fprintf(&areaPath, " L %.2f,%.2f L %.2f,%.2f Z", pts[len(pts)-1].x, plotBottom, pts[0].x, plotBottom)

	fmt.Fprintf(b, `  <path d="%s" class="trend-area"/>`+"\n", areaPath.String())
	fmt.Fprintf(b, `  <polyline points="%s" class="trend-line"/>`+"\n", linePts.String())
	if len(pts) <= 24 {
		for _, p := range pts {
			fmt.Fprintf(b, `  <circle cx="%.2f" cy="%.2f" r="3" class="trend-dot"/>`+"\n", p.x, p.y)
		}
	}

	labelY := plotBottom + 16
	fmt.Fprintf(b, `  <text x="%.2f" y="%.1f" class="mono trend-axis">%s</text>`+"\n",
		plotX, labelY, xmlEscape(trends[0].Period))
	if len(trends) >= 3 {
		mid := len(trends) / 2
		fmt.Fprintf(b, `  <text x="%.2f" y="%.1f" text-anchor="middle" class="mono trend-axis">%s</text>`+"\n",
			pts[mid].x, labelY, xmlEscape(trends[mid].Period))
	}
	fmt.Fprintf(b, `  <text x="%.2f" y="%.1f" text-anchor="end" class="mono trend-axis">%s</text>`+"\n",
		plotX+plotW, labelY, xmlEscape(trends[len(trends)-1].Period))
}

func writeReposSVGSection(b *bytes.Buffer, topY, height int, displayRepos []RepoSummary, totalRepos int) {
	tag := fmt.Sprintf("%d repositories", totalRepos)
	if totalRepos > len(displayRepos) {
		tag = fmt.Sprintf("top %d of %d repositories", len(displayRepos), totalRepos)
	}
	fmt.Fprintf(b, `
  <!-- Multi-Repo Breakdown -->
  <rect x="20" y="%d" width="800" height="%d" rx="8" class="panel-card"/>
  <text x="36" y="%d" class="sans sec-head">REPOSITORIES</text>
  <text x="804" y="%d" text-anchor="end" class="mono sec-tag">%s</text>
  <line x1="20" y1="%d" x2="820" y2="%d" class="inner-divider"/>
`, topY, height, topY+23, topY+23, xmlEscape(tag), topY+34, topY+34)

	const barW = 240
	for i, repo := range displayRepos {
		rowY := topY + 54 + i*24
		barY := rowY - 8
		name := truncateRunes(repo.RepoName, 26)
		pct := safeFloat(repo.AICommitPercent)
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		fillW := float64(barW) * (pct / 100.0)
		if pct > 0 && fillW < 4 {
			fillW = 4
		}
		if fillW > float64(barW) {
			fillW = float64(barW)
		}
		stat := fmt.Sprintf("%s/%s commits (%.1f%%) · %s LOC",
			formatInt(repo.AICommits), formatInt(repo.TotalCommits), pct, formatInt(repo.TotalLines))

		fmt.Fprintf(b, `  <text x="36" y="%d" class="mono model-name">%s</text>`+"\n", rowY, xmlEscape(name))
		fmt.Fprintf(b, `  <rect x="250" y="%d" width="%d" height="8" rx="4" class="track"/>`+"\n", barY, barW)
		if fillW > 0 {
			fmt.Fprintf(b, `  <rect x="250" y="%d" width="%.2f" height="8" rx="4" class="repo-bar"/>`+"\n", barY, math.Round(fillW*100)/100)
		}
		fmt.Fprintf(b, `  <text x="804" y="%d" text-anchor="end" class="mono model-stat">%s</text>`+"\n", rowY, xmlEscape(stat))
	}
}

// ShieldsStyle selects the visual style for compact Shields.io badges.
type ShieldsStyle string

const (
	ShieldsFlat       ShieldsStyle = "flat"
	ShieldsFlatSquare ShieldsStyle = "flat-square"
)

// ParseShieldsStyle parses "flat" or "flat-square" (empty defaults to ShieldsFlat).
func ParseShieldsStyle(s string) (ShieldsStyle, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", string(ShieldsFlat):
		return ShieldsFlat, nil
	case string(ShieldsFlatSquare):
		return ShieldsFlatSquare, nil
	default:
		return "", fmt.Errorf("invalid shields style %q (expected flat or flat-square)", s)
	}
}

// ShieldsOptions configures compact single-line Shields.io SVG badge rendering.
type ShieldsOptions struct {
	Label string       // default "AI Provenance"
	Style ShieldsStyle // "flat" (default) or "flat-square"
	Theme BadgeTheme   // optional
}

// RenderShieldsSVG renders r as a compact 20px-high Shields.io-style single-line SVG badge.
func RenderShieldsSVG(r *Report, opts ShieldsOptions) ([]byte, error) {
	style, err := ParseShieldsStyle(string(opts.Style))
	if err != nil {
		return nil, err
	}
	if _, err := ParseBadgeTheme(string(opts.Theme)); err != nil {
		return nil, err
	}

	norm := normalizeReport(r)
	label := strings.TrimSpace(opts.Label)
	if label == "" {
		label = "AI Provenance"
	}

	pct := safeFloat(norm.AI.CommitPercent)
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}

	valText := fmt.Sprintf("%.1f%% AI (%s/%s)", pct, formatInt(norm.AI.Commits), formatInt(norm.TotalCommits))
	if norm.TotalCommits == 0 {
		valText = "0.0% AI (0)"
	}

	rightColor := "#9f9f9f"
	if norm.TotalCommits > 0 {
		switch {
		case pct >= 50:
			rightColor = "#007ec6"
		case pct >= 20:
			rightColor = "#4c1"
		default:
			rightColor = "#dfb317"
		}
	}

	leftW := maxInt(56, utf8.RuneCountInString(label)*7+16)
	rightW := maxInt(64, utf8.RuneCountInString(valText)*7+16)
	totalW := leftW + rightW
	const badgeH = 20

	ariaLabel := label + ": " + valText
	ariaEsc := xmlEscape(ariaLabel)
	titleEsc := xmlEscape(norm.RepoName + " — " + ariaLabel)
	labelEsc := xmlEscape(label)
	valEsc := xmlEscape(valText)

	var b bytes.Buffer
	b.Grow(1536)
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d" role="img" aria-label="%s">`+"\n",
		totalW, badgeH, totalW, badgeH, ariaEsc)
	fmt.Fprintf(&b, `  <title>%s</title>`+"\n", titleEsc)

	if style == ShieldsFlat {
		fmt.Fprintf(&b, `  <linearGradient id="s" x2="0" y2="100%%">
    <stop offset="0" stop-color="#bbb" stop-opacity=".1"/>
    <stop offset="1" stop-opacity=".1"/>
  </linearGradient>
  <clipPath id="r">
    <rect width="%d" height="%d" rx="3" fill="#fff"/>
  </clipPath>
  <g clip-path="url(#r)">
    <rect width="%d" height="%d" fill="#555"/>
    <rect x="%d" width="%d" height="%d" fill="%s"/>
    <rect width="%d" height="%d" fill="url(#s)"/>
  </g>
`, totalW, badgeH, leftW, badgeH, leftW, rightW, badgeH, rightColor, totalW, badgeH)
	} else {
		fmt.Fprintf(&b, `  <g shape-rendering="crispEdges">
    <rect width="%d" height="%d" fill="#555"/>
    <rect x="%d" width="%d" height="%d" fill="%s"/>
  </g>
`, leftW, badgeH, leftW, rightW, badgeH, rightColor)
	}

	leftMidX := float64(leftW) / 2.0
	rightMidX := float64(leftW) + float64(rightW)/2.0
	b.WriteString(`  <g fill="#fff" text-anchor="middle" font-family="Verdana,Geneva,DejaVu Sans,sans-serif" font-size="11">` + "\n")
	if style == ShieldsFlat {
		fmt.Fprintf(&b, `    <text x="%.1f" y="15" fill="#010101" fill-opacity=".3">%s</text>`+"\n", leftMidX, labelEsc)
	}
	fmt.Fprintf(&b, `    <text x="%.1f" y="14">%s</text>`+"\n", leftMidX, labelEsc)
	if style == ShieldsFlat {
		fmt.Fprintf(&b, `    <text x="%.1f" y="15" fill="#010101" fill-opacity=".3">%s</text>`+"\n", rightMidX, valEsc)
	}
	fmt.Fprintf(&b, `    <text x="%.1f" y="14">%s</text>`+"\n", rightMidX, valEsc)
	b.WriteString("  </g>\n</svg>\n")

	return b.Bytes(), nil
}

// WriteShieldsSVG renders r as a compact Shields.io SVG badge and writes it atomically to outputPath.
func WriteShieldsSVG(outputPath string, r *Report, opts ShieldsOptions) error {
	trimmed := strings.TrimSpace(outputPath)
	if trimmed == "" {
		return fmt.Errorf("empty shields badge output path")
	}
	data, err := RenderShieldsSVG(r, opts)
	if err != nil {
		return err
	}
	return writeAtomicSVG(trimmed, data)
}

// WriteBadgeSVG renders r with ThemeAuto and writes it atomically to outputPath.
func WriteBadgeSVG(outputPath string, r *Report) error {
	return WriteBadgeSVGWithTheme(outputPath, r, ThemeAuto)
}

// WriteBadgeSVGWithTheme renders r with theme and writes it atomically to outputPath.
func WriteBadgeSVGWithTheme(outputPath string, r *Report, theme BadgeTheme) error {
	trimmed := strings.TrimSpace(outputPath)
	if trimmed == "" {
		return fmt.Errorf("empty badge output path")
	}
	data, err := RenderBadgeSVGWithTheme(r, theme)
	if err != nil {
		return err
	}
	return writeAtomicSVG(trimmed, data)
}

func writeAtomicSVG(trimmed string, data []byte) error {

	dir := filepath.Dir(trimmed)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create badge output directory: %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".git-by-badge-*.svg")
	if err != nil {
		return fmt.Errorf("create temp badge file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp badge file: %w", err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp badge file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp badge file: %w", err)
	}
	if err := os.Rename(tmpName, trimmed); err != nil {
		return fmt.Errorf("rename badge file to %q: %w", trimmed, err)
	}
	cleanup = false
	return nil
}

func xmlEscape(s string) string {
	var buf bytes.Buffer
	buf.Grow(len(s))
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}
