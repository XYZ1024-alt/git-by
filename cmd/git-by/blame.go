package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/XYZ1024-alt/git-by/internal/git"
	"github.com/XYZ1024-alt/git-by/internal/provenance"
)

type blameOptions struct {
	blameOpts git.BlameOptions
	noColor   bool
	jsonOut   bool
	showHelp  bool
}

func parseBlameArgs(args []string) (blameOptions, error) {
	var (
		opts        blameOptions
		preDashPos  []string
		postDashPos []string
		usedDash    bool
	)

	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "--" {
			usedDash = true
			postDashPos = append(postDashPos, args[i+1:]...)
			break
		}

		switch {
		case tok == "-h" || tok == "--help":
			opts.showHelp = true
			return opts, nil
		case tok == "--no-color":
			opts.noColor = true
		case tok == "--json":
			opts.jsonOut = true
		case tok == "-L":
			if i+1 >= len(args) {
				return blameOptions{}, fmt.Errorf("-L requires a line range specification")
			}
			i++
			spec := strings.TrimSpace(args[i])
			if spec == "" {
				return blameOptions{}, fmt.Errorf("-L requires a non-empty line range specification")
			}
			opts.blameOpts.LineRanges = append(opts.blameOpts.LineRanges, spec)
		case strings.HasPrefix(tok, "-L") && len(tok) > 2:
			spec := strings.TrimSpace(tok[2:])
			if spec == "" {
				return blameOptions{}, fmt.Errorf("-L requires a non-empty line range specification")
			}
			opts.blameOpts.LineRanges = append(opts.blameOpts.LineRanges, spec)
		case tok == "-w" || tok == "--first-parent" || tok == "--root":
			opts.blameOpts.ExtraArgs = append(opts.blameOpts.ExtraArgs, tok)
		case isBlameMoveCopyFlag(tok):
			opts.blameOpts.ExtraArgs = append(opts.blameOpts.ExtraArgs, tok)
		case strings.HasPrefix(tok, "-"):
			return blameOptions{}, fmt.Errorf("unknown flag %q", tok)
		default:
			preDashPos = append(preDashPos, tok)
		}
	}

	if usedDash {
		switch {
		case len(preDashPos) == 0 && len(postDashPos) == 1:
			opts.blameOpts.File = postDashPos[0]
		case len(preDashPos) == 1 && len(postDashPos) == 1:
			opts.blameOpts.Rev = preDashPos[0]
			opts.blameOpts.File = postDashPos[0]
		default:
			return blameOptions{}, fmt.Errorf("expected [<rev>] -- <file>")
		}
	} else {
		switch len(preDashPos) {
		case 1:
			opts.blameOpts.File = preDashPos[0]
		case 2:
			opts.blameOpts.Rev = preDashPos[0]
			opts.blameOpts.File = preDashPos[1]
		default:
			return blameOptions{}, fmt.Errorf("expected [<rev>] <file>")
		}
	}

	if strings.TrimSpace(opts.blameOpts.File) == "" {
		return blameOptions{}, fmt.Errorf("file path cannot be empty")
	}
	return opts, nil
}

func isBlameMoveCopyFlag(tok string) bool {
	if tok == "-M" || tok == "-C" {
		return true
	}
	if strings.HasPrefix(tok, "-M") || strings.HasPrefix(tok, "-C") {
		rest := tok[2:]
		for _, r := range rest {
			if !unicode.IsDigit(r) {
				return false
			}
		}
		return rest != ""
	}
	return false
}

type blameJSONLine struct {
	SHA          string   `json:"sha"`
	Uncommitted  bool     `json:"uncommitted"`
	Line         int      `json:"line"`
	OrigLine     int      `json:"orig_line"`
	Filename     string   `json:"filename,omitempty"`
	Author       string   `json:"author"`
	Date         string   `json:"date,omitempty"`
	IsAI         bool     `json:"is_ai"`
	Owner        string   `json:"owner"`
	PrimaryModel string   `json:"primary_model,omitempty"`
	Orchestrator string   `json:"orchestrator,omitempty"`
	Planner      string   `json:"planner,omitempty"`
	Implementers []string `json:"implementers,omitempty"`
	Reviewer     string   `json:"reviewer,omitempty"`
	Committer    string   `json:"committer,omitempty"`
	Harness      string   `json:"harness,omitempty"`
	Tools        []string `json:"tools,omitempty"`
	Content      string   `json:"content"`
}

type blameJSONReport struct {
	File  string          `json:"file"`
	Rev   string          `json:"rev,omitempty"`
	Lines []blameJSONLine `json:"lines"`
}

func (a *App) cmdBlame(args []string) int {
	opts, err := parseBlameArgs(args)
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by blame: %v\n", err)
		return 1
	}
	if opts.showHelp {
		a.printBlameHelp(a.stdout)
		return 0
	}

	repo, err := git.Discover(a.workDir)
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by blame: %v\n", err)
		return 1
	}
	repo.LookupEnv = a.lookupEnv

	lines, err := repo.BlameFile(opts.blameOpts)
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by blame: %v\n", err)
		return 1
	}

	if opts.jsonOut {
		return a.renderBlameJSON(opts.blameOpts, lines)
	}
	return a.renderBlameTerminal(lines, opts.noColor)
}

func (a *App) renderBlameJSON(bOpts git.BlameOptions, lines []git.BlameLine) int {
	report := blameJSONReport{
		File:  bOpts.File,
		Rev:   bOpts.Rev,
		Lines: make([]blameJSONLine, 0, len(lines)),
	}
	for _, line := range lines {
		tag, primary, isAI, isUncommitted := formatBlameOwner(line)
		author := strings.TrimSpace(line.Attribution.AuthorBaseName)
		if author == "" {
			author = strings.TrimSpace(line.AuthorName)
		}
		date := ""
		if !line.AuthorTime.IsZero() {
			date = line.AuthorTime.Format("2006-01-02")
		}
		m := line.Attribution.Metadata
		report.Lines = append(report.Lines, blameJSONLine{
			SHA:          line.SHA,
			Uncommitted:  isUncommitted,
			Line:         line.FinalLine,
			OrigLine:     line.OrigLine,
			Filename:     line.Filename,
			Author:       author,
			Date:         date,
			IsAI:         isAI,
			Owner:        tag,
			PrimaryModel: primary,
			Orchestrator: m.Orchestrator,
			Planner:      m.Planner,
			Implementers: m.Implementers,
			Reviewer:     m.Reviewer,
			Committer:    m.Committer,
			Harness:      m.Harness,
			Tools:        m.Tools,
			Content:      line.Content,
		})
	}
	enc := json.NewEncoder(a.stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(report); err != nil {
		fmt.Fprintf(a.stderr, "git-by blame: failed to encode JSON: %v\n", err)
		return 1
	}
	return 0
}

type formattedBlameRow struct {
	shortSHA      string
	ownerTag      string
	author        string
	date          string
	lineNum       string
	content       string
	isAI          bool
	isUncommitted bool
}

func (a *App) renderBlameTerminal(lines []git.BlameLine, noColor bool) int {
	if len(lines) == 0 {
		return 0
	}

	rows := make([]formattedBlameRow, 0, len(lines))
	ownerWidth := 0
	authorWidth := 0
	lineNumWidth := 0

	for _, line := range lines {
		shortSHA := line.SHA
		if len(shortSHA) > 8 {
			shortSHA = shortSHA[:8]
		}
		if line.Uncommitted || shortSHA == "" {
			shortSHA = "00000000"
		}
		tag, _, isAI, isUncommitted := formatBlameOwner(line)

		author := strings.TrimSpace(line.Attribution.AuthorBaseName)
		if author == "" {
			author = strings.TrimSpace(line.AuthorName)
		}
		if author == "" {
			author = "unknown"
		}
		date := "-"
		if !line.AuthorTime.IsZero() && !isUncommitted {
			date = line.AuthorTime.Format("2006-01-02")
		}
		lineNum := strconv.Itoa(line.FinalLine)

		if w := utf8.RuneCountInString(tag); w > ownerWidth {
			ownerWidth = w
		}
		if w := utf8.RuneCountInString(author); w > authorWidth {
			authorWidth = w
		}
		if w := utf8.RuneCountInString(lineNum); w > lineNumWidth {
			lineNumWidth = w
		}

		rows = append(rows, formattedBlameRow{
			shortSHA:      shortSHA,
			ownerTag:      tag,
			author:        author,
			date:          date,
			lineNum:       lineNum,
			content:       line.Content,
			isAI:          isAI,
			isUncommitted: isUncommitted,
		})
	}

	if ownerWidth > 44 {
		ownerWidth = 44
	}
	if authorWidth > 22 {
		authorWidth = 22
	}

	p := ansiPalette{enabled: a.useColor(noColor)}
	for _, r := range rows {
		shaStr := p.dim(r.shortSHA)
		if r.isUncommitted {
			shaStr = p.yellow(r.shortSHA)
		}

		paddedOwner := padRight(r.ownerTag, ownerWidth)
		var ownerStr string
		switch {
		case r.isUncommitted:
			ownerStr = p.yellow(paddedOwner)
		case r.isAI:
			ownerStr = p.cyan(paddedOwner)
		default:
			ownerStr = p.green(paddedOwner)
		}

		paddedAuthor := padRight(truncateText(r.author, authorWidth), authorWidth)
		paddedDate := padRight(r.date, 10)
		paddedLine := padLeft(r.lineNum, lineNumWidth)

		fmt.Fprintf(a.stdout, "%s  %s  %s  %s  %s | %s\n",
			shaStr,
			ownerStr,
			paddedAuthor,
			p.dim(paddedDate),
			p.dim(paddedLine),
			r.content,
		)
	}
	return 0
}

func formatBlameOwner(line git.BlameLine) (tag string, primaryModel string, isAI bool, isUncommitted bool) {
	if line.Uncommitted {
		return "[uncommitted]", "", false, true
	}
	if !line.Attribution.IsAI {
		return "[human]", "", false, false
	}

	m := line.Attribution.Metadata
	var detail string
	switch {
	case len(m.Implementers) > 0:
		primaryModel = m.Implementers[0]
		detail = "impl:" + primaryModel
		if len(m.Implementers) > 1 {
			detail += fmt.Sprintf("+%d", len(m.Implementers)-1)
		}
	case m.Planner != "":
		primaryModel = m.Planner
		detail = "plan:" + primaryModel
	case m.Orchestrator != "":
		primaryModel = m.Orchestrator
		detail = "orch:" + primaryModel
	case m.Committer != "":
		primaryModel = m.Committer
		detail = "commit:" + primaryModel
	case m.Reviewer != "":
		primaryModel = m.Reviewer
		detail = "rev:" + primaryModel
	case line.Attribution.AuthorModel != "":
		primaryModel = line.Attribution.AuthorModel
		detail = "ai:" + primaryModel
	default:
		detail = "ai"
	}

	if m.Reviewer != "" && len(m.Implementers) > 0 {
		detail += ", rev:" + provenance.ShortModelID(m.Reviewer)
	}
	return "[AI " + detail + "]", primaryModel, true, false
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

func truncateText(s string, max int) string {
	if max <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	if max <= 3 {
		return string(runes[:max])
	}
	return string(runes[:max-3]) + "..."
}

func (a *App) printBlameHelp(w io.Writer) {
	fmt.Fprint(w, `Usage:
  git by blame [flags] [<rev>] [--] <file>

Annotates each line of a file with commit SHA, Human vs AI model ownership
(from Assisted-by / X-Agent-* trailers and author attribution), author, and date.

Flags:
  -L <start>,<end>   Restrict blame to a line range or :funcname (repeatable)
  -w                 Ignore whitespace when comparing lines
  -M[<n>]            Detect moved or copied lines within the file
  -C[<n>]            Detect lines moved or copied from other files
  --first-parent     Follow only the first parent commit upon seeing a merge
  --root             Do not treat root commits as boundaries
  --json             Output structured JSON report
  --no-color         Disable ANSI colors
  -h, --help         Show this help
`)
}
