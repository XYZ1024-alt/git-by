package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/XYZ1024-alt/git-by/internal/git"
	"github.com/XYZ1024-alt/git-by/internal/provenance"
)

type checkOptions struct {
	revRange          string
	strict            bool
	requireProvenance bool
	requireTrailers   bool
	requireHarness    bool
	requireReviewer   bool
	allowedProviders  []string
	allowedModels     []string
	allowedHarnesses  []string
	requiredTools     []string
	noMerges          bool
	jsonOut           bool
	noColor           bool
	showHelp          bool
}

func parseCheckArgs(args []string) (checkOptions, error) {
	var (
		opts checkOptions
		pos  []string
	)

	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}

		switch {
		case tok == "-h" || tok == "--help":
			opts.showHelp = true
			return opts, nil
		case tok == "--strict":
			opts.strict = true
		case tok == "--require-provenance":
			opts.requireProvenance = true
		case tok == "--require-trailers" || tok == "--require-trailers-on-ai":
			opts.requireTrailers = true
		case tok == "--require-harness":
			opts.requireHarness = true
		case tok == "--require-reviewer":
			opts.requireReviewer = true
		case tok == "--no-merges":
			opts.noMerges = true
		case tok == "--json":
			opts.jsonOut = true
		case tok == "--no-color":
			opts.noColor = true
		case tok == "--allow-provider":
			vals, err := readCheckListFlagVal(args, &i, "--allow-provider")
			if err != nil {
				return checkOptions{}, err
			}
			opts.allowedProviders = append(opts.allowedProviders, vals...)
		case strings.HasPrefix(tok, "--allow-provider="):
			vals := splitCommaValues(strings.TrimPrefix(tok, "--allow-provider="))
			if len(vals) == 0 {
				return checkOptions{}, fmt.Errorf("--allow-provider requires a non-empty value")
			}
			opts.allowedProviders = append(opts.allowedProviders, vals...)
		case tok == "--allow-model":
			vals, err := readCheckListFlagVal(args, &i, "--allow-model")
			if err != nil {
				return checkOptions{}, err
			}
			opts.allowedModels = append(opts.allowedModels, vals...)
		case strings.HasPrefix(tok, "--allow-model="):
			vals := splitCommaValues(strings.TrimPrefix(tok, "--allow-model="))
			if len(vals) == 0 {
				return checkOptions{}, fmt.Errorf("--allow-model requires a non-empty value")
			}
			opts.allowedModels = append(opts.allowedModels, vals...)
		case tok == "--allow-harness":
			vals, err := readCheckListFlagVal(args, &i, "--allow-harness")
			if err != nil {
				return checkOptions{}, err
			}
			opts.allowedHarnesses = append(opts.allowedHarnesses, vals...)
		case strings.HasPrefix(tok, "--allow-harness="):
			vals := splitCommaValues(strings.TrimPrefix(tok, "--allow-harness="))
			if len(vals) == 0 {
				return checkOptions{}, fmt.Errorf("--allow-harness requires a non-empty value")
			}
			opts.allowedHarnesses = append(opts.allowedHarnesses, vals...)
		case tok == "--require-tool":
			vals, err := readCheckListFlagVal(args, &i, "--require-tool")
			if err != nil {
				return checkOptions{}, err
			}
			opts.requiredTools = append(opts.requiredTools, vals...)
		case strings.HasPrefix(tok, "--require-tool="):
			vals := splitCommaValues(strings.TrimPrefix(tok, "--require-tool="))
			if len(vals) == 0 {
				return checkOptions{}, fmt.Errorf("--require-tool requires a non-empty value")
			}
			opts.requiredTools = append(opts.requiredTools, vals...)
		case strings.HasPrefix(tok, "-"):
			return checkOptions{}, fmt.Errorf("unknown flag %q", tok)
		default:
			pos = append(pos, tok)
		}
	}

	if len(pos) > 1 {
		return checkOptions{}, fmt.Errorf("expected at most 1 [range] argument, got %d", len(pos))
	}
	if len(pos) == 1 {
		opts.revRange = strings.TrimSpace(pos[0])
		if opts.revRange == "" {
			return checkOptions{}, fmt.Errorf("revision range cannot be empty")
		}
		if strings.HasPrefix(opts.revRange, "-") {
			return checkOptions{}, fmt.Errorf("invalid revision range %q: cannot start with '-'", opts.revRange)
		}
	}
	return opts, nil
}

func readCheckListFlagVal(args []string, idx *int, flagName string) ([]string, error) {
	if *idx+1 >= len(args) {
		return nil, fmt.Errorf("%s requires a value", flagName)
	}
	*idx++
	vals := splitCommaValues(args[*idx])
	if len(vals) == 0 {
		return nil, fmt.Errorf("%s requires a non-empty value", flagName)
	}
	return vals, nil
}

type checkCommitFailure struct {
	entry      git.CommitLogEntry
	violations []provenance.Violation
}

type checkJSONViolation struct {
	Rule    string `json:"rule"`
	Trailer string `json:"trailer,omitempty"`
	Message string `json:"message"`
}

type checkJSONCommit struct {
	SHA        string               `json:"sha"`
	ShortSHA   string               `json:"short_sha"`
	Subject    string               `json:"subject"`
	Violations []checkJSONViolation `json:"violations"`
}

type checkJSONReport struct {
	Range           string            `json:"range"`
	Checked         int               `json:"checked"`
	FailedCommits   int               `json:"failed_commits"`
	TotalViolations int               `json:"total_violations"`
	OK              bool              `json:"ok"`
	Failures        []checkJSONCommit `json:"failures"`
}

func (a *App) cmdCheck(args []string) int {
	opts, err := parseCheckArgs(args)
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by check: %v\n", err)
		return 1
	}
	if opts.showHelp {
		a.printCheckHelp(a.stdout)
		return 0
	}

	repo, err := a.discoverRepo()
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by check: %v\n", err)
		return 1
	}

	policy, err := loadCheckPolicy(repo, opts)
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by check: %v\n", err)
		return 1
	}

	revRange := opts.revRange
	if revRange == "" {
		revRange = resolveDefaultCheckRange(repo, a.lookupEnv)
	}

	var (
		checkedCount    int
		totalViolations int
		failures        []checkCommitFailure
	)

	err = repo.StreamLog(git.LogQueryOptions{
		RevRange: revRange,
		NoMerges: opts.noMerges,
	}, func(entry git.CommitLogEntry) error {
		checkedCount++
		input := provenance.CommitCheckInput{
			Hash:        entry.SHA,
			Subject:     entry.Subject,
			AuthorName:  entry.AuthorName,
			AuthorEmail: entry.AuthorEmail,
			Body:        entry.Body,
		}
		vs := provenance.CheckCommitCompliance(input, policy)
		if len(vs) > 0 {
			totalViolations += len(vs)
			failures = append(failures, checkCommitFailure{
				entry:      entry,
				violations: vs,
			})
		}
		return nil
	})
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by check: %v\n", err)
		return 1
	}

	if opts.jsonOut {
		return a.renderCheckJSON(revRange, checkedCount, totalViolations, failures)
	}
	return a.renderCheckTerminal(revRange, checkedCount, totalViolations, failures, opts.noColor)
}

func loadCheckPolicy(repo *git.Repo, opts checkOptions) (provenance.CheckPolicy, error) {
	var policy provenance.CheckPolicy

	readBoolWithFallback := func(primary, fallback string) (bool, error) {
		v, set, err := repo.ConfigBool(primary)
		if err != nil {
			return false, err
		}
		if set {
			return v, nil
		}
		if fallback != "" {
			v2, set2, err2 := repo.ConfigBool(fallback)
			if err2 != nil {
				return false, err2
			}
			if set2 {
				return v2, nil
			}
		}
		return false, nil
	}

	var err error
	if policy.RequireProvenance, err = readBoolWithFallback("by.check.require-provenance", ""); err != nil {
		return provenance.CheckPolicy{}, err
	}
	if policy.RequireTrailersOnAI, err = readBoolWithFallback("by.check.require-trailers-on-ai", "by.check.require-trailers"); err != nil {
		return provenance.CheckPolicy{}, err
	}
	if policy.RequireHarness, err = readBoolWithFallback("by.check.require-harness", ""); err != nil {
		return provenance.CheckPolicy{}, err
	}
	if policy.RequireReviewer, err = readBoolWithFallback("by.check.require-reviewer", "by.check.require-review"); err != nil {
		return provenance.CheckPolicy{}, err
	}

	readList := func(key string) ([]string, error) {
		raw, cfgErr := repo.ConfigGet(false, key)
		if cfgErr != nil {
			return nil, cfgErr
		}
		if strings.TrimSpace(raw) == "" {
			return nil, nil
		}
		return splitCommaValues(raw), nil
	}

	if policy.AllowedProviders, err = readList("by.check.allowed-providers"); err != nil {
		return provenance.CheckPolicy{}, err
	}
	if policy.AllowedModels, err = readList("by.check.allowed-models"); err != nil {
		return provenance.CheckPolicy{}, err
	}
	if policy.AllowedHarnesses, err = readList("by.check.allowed-harnesses"); err != nil {
		return provenance.CheckPolicy{}, err
	}
	if policy.RequiredTools, err = readList("by.check.required-tools"); err != nil {
		return provenance.CheckPolicy{}, err
	}

	// Apply CLI overrides.
	if opts.strict {
		policy.RequireTrailersOnAI = true
		policy.RequireHarness = true
	}
	if opts.requireProvenance {
		policy.RequireProvenance = true
	}
	if opts.requireTrailers {
		policy.RequireTrailersOnAI = true
	}
	if opts.requireHarness {
		policy.RequireHarness = true
	}
	if opts.requireReviewer {
		policy.RequireReviewer = true
	}
	if len(opts.allowedProviders) > 0 {
		policy.AllowedProviders = opts.allowedProviders
	}
	if len(opts.allowedModels) > 0 {
		policy.AllowedModels = opts.allowedModels
	}
	if len(opts.allowedHarnesses) > 0 {
		policy.AllowedHarnesses = opts.allowedHarnesses
	}
	if len(opts.requiredTools) > 0 {
		policy.RequiredTools = append(policy.RequiredTools, opts.requiredTools...)
	}

	return policy, nil
}

func resolveDefaultCheckRange(repo *git.Repo, lookupEnv func(string) (string, bool)) string {
	gitBin := repo.GitBin
	if gitBin == "" {
		gitBin = "git"
	}
	runGit := func(args ...string) (string, bool) {
		cmd := exec.Command(gitBin, args...)
		cmd.Dir = repo.WorkDir
		cmd.Env = buildGitCmdEnv(lookupEnv)
		var stdout bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = io.Discard
		if err := cmd.Run(); err != nil {
			return "", false
		}
		return strings.TrimSpace(stdout.String()), true
	}

	if _, ok := runGit("rev-parse", "--verify", "--quiet", "@{u}"); ok {
		return "@{u}..HEAD"
	}

	branch, ok := runGit("rev-parse", "--abbrev-ref", "HEAD")
	if !ok {
		return "HEAD"
	}

	if branch != "main" {
		if _, hasMain := runGit("rev-parse", "--verify", "--quiet", "origin/main"); hasMain {
			return "origin/main..HEAD"
		}
	}
	if branch != "master" {
		if _, hasMaster := runGit("rev-parse", "--verify", "--quiet", "origin/master"); hasMaster {
			return "origin/master..HEAD"
		}
	}
	return "HEAD"
}

func (a *App) renderCheckJSON(revRange string, checkedCount, totalViolations int, failures []checkCommitFailure) int {
	rep := checkJSONReport{
		Range:           revRange,
		Checked:         checkedCount,
		FailedCommits:   len(failures),
		TotalViolations: totalViolations,
		OK:              len(failures) == 0,
		Failures:        make([]checkJSONCommit, 0, len(failures)),
	}
	for _, f := range failures {
		shortSHA := f.entry.ShortSHA
		if shortSHA == "" && len(f.entry.SHA) >= 7 {
			shortSHA = f.entry.SHA[:7]
		}
		c := checkJSONCommit{
			SHA:        f.entry.SHA,
			ShortSHA:   shortSHA,
			Subject:    f.entry.Subject,
			Violations: make([]checkJSONViolation, 0, len(f.violations)),
		}
		for _, v := range f.violations {
			c.Violations = append(c.Violations, checkJSONViolation{
				Rule:    string(v.Rule),
				Trailer: v.Trailer,
				Message: v.Message,
			})
		}
		rep.Failures = append(rep.Failures, c)
	}

	enc := json.NewEncoder(a.stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(rep); err != nil {
		fmt.Fprintf(a.stderr, "git-by check: failed to encode JSON: %v\n", err)
		return 1
	}
	if len(failures) > 0 {
		return 1
	}
	return 0
}

func (a *App) renderCheckTerminal(revRange string, checkedCount, totalViolations int, failures []checkCommitFailure, noColor bool) int {
	p := ansiPalette{enabled: a.useColor(noColor)}

	if len(failures) == 0 {
		fmt.Fprintf(a.stdout, "%s Checked %d commit(s) (%s): 0 violations.\n",
			p.boldGreen("✓"), checkedCount, revRange)
		return 0
	}

	for _, f := range failures {
		shortSHA := f.entry.ShortSHA
		if shortSHA == "" && len(f.entry.SHA) >= 7 {
			shortSHA = f.entry.SHA[:7]
		}
		fmt.Fprintf(a.stdout, "%s %s %s\n",
			p.yellow("✗"), p.bold(shortSHA), f.entry.Subject)
		for _, v := range f.violations {
			fmt.Fprintf(a.stdout, "  %s %s\n",
				p.cyan("["+string(v.Rule)+"]"), v.Message)
		}
	}

	fmt.Fprintf(a.stdout, "\n%s Checked %d commit(s) (%s): %d violation(s) in %d commit(s).\n",
		p.yellow("✗"), checkedCount, revRange, totalViolations, len(failures))
	return 1
}

func (a *App) printCheckHelp(w io.Writer) {
	fmt.Fprint(w, `Usage:
  git by check [flags] [range]

Validates commit provenance in [range] (defaults to @{u}..HEAD, origin/main..HEAD,
origin/master..HEAD, or HEAD). Checks for forbidden AI Co-authored-by/Signed-off-by
trailers, invalid <provider>/<model-id> syntax, X-Agent-* vs Assisted-by mismatches,
and optional by.check.* team policy rules.

Flags:
  --strict                    Require trailers on AI commits and X-Agent-Harness
  --require-provenance        Require AI provenance on every commit in range
  --require-trailers          Require trailers on AI-attributed commits
  --require-trailers-on-ai    Alias for --require-trailers
  --require-harness           Require X-Agent-Harness on AI commits
  --require-reviewer          Require X-Agent-Reviewer on AI commits
  --allow-provider <name>     Restrict AI models to provider(s) (repeatable/CSV)
  --allow-model <id>          Restrict AI models to model ID(s) (repeatable/CSV)
  --allow-harness <name>      Restrict harnesses to name(s) (repeatable/CSV)
  --require-tool <tool>       Require [tool] in Assisted-by on AI commits
  --no-merges                 Skip merge commits
  --json                      Output structured JSON report
  --no-color                  Disable ANSI colors
  -h, --help                  Show this help

Git Config Policy Keys (by.check.*):
  by.check.require-provenance, by.check.require-trailers-on-ai,
  by.check.require-harness, by.check.require-reviewer,
  by.check.allowed-providers, by.check.allowed-models,
  by.check.allowed-harnesses, by.check.required-tools
`)
}
