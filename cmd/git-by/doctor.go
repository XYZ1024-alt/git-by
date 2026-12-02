package main

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/XYZ1024-alt/git-by/internal/git"
	"github.com/XYZ1024-alt/git-by/internal/provenance"
	"github.com/XYZ1024-alt/git-by/internal/session"
	"github.com/XYZ1024-alt/git-by/internal/setup"
)

type doctorJSONHookSlot struct {
	Name         string `json:"name"`
	Path         string `json:"path"`
	Exists       bool   `json:"exists"`
	Runnable     bool   `json:"runnable"`
	Managed      bool   `json:"managed"`
	OrigPath     string `json:"orig_path,omitempty"`
	OrigExists   bool   `json:"orig_exists"`
	OrigRunnable bool   `json:"orig_runnable"`
	Chained      bool   `json:"chained"`
	Warning      string `json:"warning,omitempty"`
}

type doctorJSONHooks struct {
	ConfiguredPath       string               `json:"configured_path,omitempty"`
	HooksDir             string               `json:"hooks_dir,omitempty"`
	HooksDirExists       bool                 `json:"hooks_dir_exists"`
	Manager              string               `json:"manager"`
	HuskyDetected        bool                 `json:"husky_detected"`
	LefthookDetected     bool                 `json:"lefthook_detected"`
	AllManaged           bool                 `json:"all_managed"`
	AnyManaged           bool                 `json:"any_managed"`
	HasUnchainedConflict bool                 `json:"has_unchained_conflict"`
	Hooks                []doctorJSONHookSlot `json:"hooks"`
}

type doctorJSONRule struct {
	AgentID         string `json:"agent_id"`
	DisplayName     string `json:"display_name"`
	Path            string `json:"path"`
	DisplayPath     string `json:"display_path"`
	FileExists      bool   `json:"file_exists"`
	HasManagedBlock bool   `json:"has_managed_block"`
	Status          string `json:"status"`
	InstalledVer    int    `json:"installed_version"`
	ExpectedVer     int    `json:"expected_version"`
	Reason          string `json:"reason,omitempty"`
}

type doctorJSONSession struct {
	Path      string              `json:"path,omitempty"`
	Exists    bool                `json:"exists"`
	LoadError string              `json:"load_error,omitempty"`
	EnvActive bool                `json:"env_active"`
	ByAuthor  string              `json:"by_author,omitempty"`
	Metadata  provenance.Metadata `json:"metadata"`
}

type doctorJSONReport struct {
	InRepo       bool              `json:"in_repo"`
	WorkDir      string            `json:"work_dir"`
	RepoTopLevel string            `json:"repo_top_level,omitempty"`
	BinInPath    bool              `json:"bin_in_path"`
	BinPath      string            `json:"bin_path,omitempty"`
	GlobalHooks  *doctorJSONHooks  `json:"global_hooks,omitempty"`
	LocalHooks   *doctorJSONHooks  `json:"local_hooks,omitempty"`
	GlobalRules  []doctorJSONRule  `json:"global_rules,omitempty"`
	ProjectRules []doctorJSONRule  `json:"project_rules,omitempty"`
	Session      doctorJSONSession `json:"session"`
	Issues       []string          `json:"issues,omitempty"`
	Healthy      bool              `json:"healthy"`
}

func (a *App) cmdDoctor(args []string) int {
	var (
		noColor bool
		jsonOut bool
		strict  bool
	)

	for _, tok := range args {
		switch tok {
		case "-h", "--help":
			a.printDoctorHelp(a.stdout)
			return 0
		case "--no-color":
			noColor = true
		case "--json":
			jsonOut = true
		case "--strict":
			strict = true
		default:
			fmt.Fprintf(a.stderr, "git-by doctor: unknown argument %q\n", tok)
			return 1
		}
	}

	var issues []string

	repo, discoverErr := git.Discover(a.workDir)
	inRepo := discoverErr == nil
	if inRepo {
		repo.LookupEnv = a.lookupEnv
	}

	probeRepo := &git.Repo{LookupEnv: a.lookupEnv}
	globalHealth, globalHookErr := probeRepo.InspectHooks(true)
	if globalHookErr != nil {
		issues = append(issues, fmt.Sprintf("global hook inspection failed: %v", globalHookErr))
	} else {
		if !globalHealth.BinInPath {
			issues = append(issues, "git-by binary not found in $PATH")
		}
		if globalHealth.HasUnchainedConflict {
			issues = append(issues, "global hooks directory has unchained hook conflicts")
		}
		for _, slot := range globalHealth.Hooks {
			if slot.Warning != "" {
				issues = append(issues, fmt.Sprintf("global hook %s: %s", slot.Name, slot.Warning))
			}
		}
	}

	var (
		localHealth  git.HookHealth
		localHookErr error
	)
	if inRepo {
		localHealth, localHookErr = repo.InspectHooks(false)
		if localHookErr != nil {
			issues = append(issues, fmt.Sprintf("local hook inspection failed: %v", localHookErr))
		} else {
			if localHealth.HasUnchainedConflict {
				issues = append(issues, "local hooks directory has unchained hook conflicts")
			}
			if localHealth.AnyManaged && !localHealth.AllManaged {
				issues = append(issues, "partial git-by hook installation in local repository")
			}
			for _, slot := range localHealth.Hooks {
				if slot.Warning != "" {
					issues = append(issues, fmt.Sprintf("local hook %s: %s", slot.Name, slot.Warning))
				}
			}
		}
	}

	var (
		globalDiags  []setup.TargetDiagnostic
		globalDiagEr error
	)
	homeDir, homeErr := a.resolveHomeDir()
	if homeErr != nil {
		globalDiagEr = homeErr
		issues = append(issues, fmt.Sprintf("failed to resolve home directory: %v", homeErr))
	} else {
		globalOpts := setup.Options{
			Scope:   setup.ScopeGlobal,
			HomeDir: homeDir,
		}
		a.populateSetupEnvDirs(&globalOpts)
		globalDiags, globalDiagEr = setup.DiagnoseTargets(globalOpts)
		if globalDiagEr != nil {
			issues = append(issues, fmt.Sprintf("global agent rule check failed: %v", globalDiagEr))
		}
	}

	var (
		projectDiags  []setup.TargetDiagnostic
		projectDiagEr error
	)
	if inRepo {
		projectRoot := strings.TrimSpace(repo.TopLevel)
		if projectRoot == "" {
			projectRoot = repo.WorkDir
		}
		projectDiags, projectDiagEr = setup.DiagnoseTargets(setup.Options{
			Scope:       setup.ScopeProject,
			ProjectRoot: projectRoot,
		})
		if projectDiagEr != nil {
			issues = append(issues, fmt.Sprintf("project agent rule check failed: %v", projectDiagEr))
		}
	}

	for _, d := range globalDiags {
		if d.Status == setup.StatusOutdated || d.Status == setup.StatusDrifted {
			issues = append(issues, fmt.Sprintf("global rule %s (%s): %s (%s)", d.DisplayName, d.DisplayPath, d.Status, d.Reason))
		}
	}
	for _, d := range projectDiags {
		if d.Status == setup.StatusOutdated || d.Status == setup.StatusDrifted {
			issues = append(issues, fmt.Sprintf("project rule %s (%s): %s (%s)", d.DisplayName, d.DisplayPath, d.Status, d.Reason))
		}
	}

	envMeta := session.FromEnv(a.lookupEnv)
	var (
		sessionPath   string
		sessionExists bool
		sessionMeta   provenance.Metadata
		sessionErr    error
		byAuthorDesc  = "not applicable (outside git repo)"
		byAuthorErr   error
	)

	if inRepo {
		sessionPath, sessionErr = repo.SessionPath()
		if sessionErr == nil {
			var fileMeta provenance.Metadata
			fileMeta, sessionExists, sessionErr = session.Load(sessionPath)
			if sessionErr != nil {
				issues = append(issues, fmt.Sprintf("by-session.json is corrupt: %v", sessionErr))
			} else {
				sessionMeta = session.Merge(fileMeta, envMeta)
			}
		} else {
			issues = append(issues, fmt.Sprintf("session path lookup failed: %v", sessionErr))
		}

		byAuthorVal, byAuthorSet, cfgErr := repo.ConfigBool("by.author")
		if cfgErr != nil {
			byAuthorErr = cfgErr
			byAuthorDesc = fmt.Sprintf("invalid (%v)", cfgErr)
			issues = append(issues, fmt.Sprintf("invalid git config by.author: %v", cfgErr))
		} else if byAuthorSet {
			if byAuthorVal {
				byAuthorDesc = "on (author + trailers)"
			} else {
				byAuthorDesc = "off (trailers-only mode)"
			}
		} else {
			byAuthorDesc = "default (on)"
		}
	} else {
		sessionMeta = envMeta
	}

	if jsonOut {
		rep := doctorJSONReport{
			InRepo:       inRepo,
			WorkDir:      a.workDir,
			BinInPath:    globalHealth.BinInPath,
			BinPath:      globalHealth.BinPath,
			GlobalRules:  toDoctorJSONRules(globalDiags),
			ProjectRules: toDoctorJSONRules(projectDiags),
			Session: doctorJSONSession{
				Path:      sessionPath,
				Exists:    sessionExists,
				EnvActive: !envMeta.IsEmpty(),
				ByAuthor:  byAuthorDesc,
				Metadata:  sessionMeta,
			},
			Issues:  issues,
			Healthy: len(issues) == 0,
		}
		if inRepo {
			rep.RepoTopLevel = repo.TopLevel
		}
		if sessionErr != nil {
			rep.Session.LoadError = sessionErr.Error()
		}
		if globalHookErr == nil {
			gh := toDoctorJSONHooks(globalHealth)
			rep.GlobalHooks = &gh
		}
		if inRepo && localHookErr == nil {
			lh := toDoctorJSONHooks(localHealth)
			rep.LocalHooks = &lh
		}

		enc := json.NewEncoder(a.stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			fmt.Fprintf(a.stderr, "git-by doctor: failed to encode JSON: %v\n", err)
			return 1
		}
		if strict && len(issues) > 0 {
			return 1
		}
		return 0
	}

	p := ansiPalette{enabled: a.useColor(noColor)}
	border := p.dim("──────────────────────────────────────────────────────────────────")
	fmt.Fprintf(a.stdout, "%s %s\n", p.boldCyan("╭─"), p.boldCyan("git-by Doctor"))
	fmt.Fprintf(a.stdout, "%s\n", border)

	// 1. $PATH check
	fmt.Fprintf(a.stdout, "  %s\n", p.bold("1. Binary & PATH"))
	if globalHealth.BinInPath {
		fmt.Fprintf(a.stdout, "    %s git-by in $PATH: %s\n", p.boldGreen("[OK]"), globalHealth.BinPath)
	} else {
		fmt.Fprintf(a.stdout, "    %s git-by not found in $PATH (hooks require git-by in $PATH unless --bin is used)\n", p.yellow("[WARN]"))
	}

	// 2. Hooks check
	fmt.Fprintf(a.stdout, "\n  %s\n", p.bold("2. Git Hooks & Chaining"))
	if globalHookErr != nil {
		fmt.Fprintf(a.stdout, "    %s Global hooks: %v\n", p.yellow("[FAIL]"), globalHookErr)
	} else {
		a.printHookHealthSection(p, "Global", globalHealth)
	}
	if !inRepo {
		fmt.Fprintf(a.stdout, "    %s Local repository: not inside a Git repository (skipped)\n", p.dim("[INFO]"))
	} else if localHookErr != nil {
		fmt.Fprintf(a.stdout, "    %s Local hooks: %v\n", p.yellow("[FAIL]"), localHookErr)
	} else {
		a.printHookHealthSection(p, "Local", localHealth)
	}

	// 3. Agent rules check
	fmt.Fprintf(a.stdout, "\n  %s\n", p.bold(fmt.Sprintf("3. Agent Rule Blocks (Template v%d)", setup.TemplateVersion)))
	if globalDiagEr != nil {
		fmt.Fprintf(a.stdout, "    %s Global rules: %v\n", p.yellow("[WARN]"), globalDiagEr)
	} else {
		a.printRuleDiagnostics(p, "Global", globalDiags)
	}
	if inRepo {
		if projectDiagEr != nil {
			fmt.Fprintf(a.stdout, "    %s Project rules: %v\n", p.yellow("[WARN]"), projectDiagEr)
		} else {
			a.printRuleDiagnostics(p, "Project", projectDiags)
		}
	}

	// 4. Worktree session & by.author check
	fmt.Fprintf(a.stdout, "\n  %s\n", p.bold("4. Worktree Session & Config"))
	if !inRepo {
		fmt.Fprintf(a.stdout, "    %s Worktree session: not inside a Git repository\n", p.dim("[INFO]"))
		if !envMeta.IsEmpty() {
			fmt.Fprintf(a.stdout, "    %s GIT_BY_* env active: %s\n", p.cyan("[INFO]"), summarizeDoctorMeta(envMeta))
		}
	} else {
		displayPath := sessionPath
		if sessionPath != "" {
			if rel, relErr := filepath.Rel(repo.WorkDir, sessionPath); relErr == nil && !strings.HasPrefix(rel, "..") {
				displayPath = rel
			}
		}
		switch {
		case sessionErr != nil:
			fmt.Fprintf(a.stdout, "    %s Session (%s): corrupt (%v)\n", p.yellow("[FAIL]"), displayPath, sessionErr)
		case sessionExists && !envMeta.IsEmpty():
			fmt.Fprintf(a.stdout, "    %s Session: %s + GIT_BY_* env (%s)\n", p.boldGreen("[OK]"), displayPath, summarizeDoctorMeta(sessionMeta))
		case sessionExists:
			fmt.Fprintf(a.stdout, "    %s Session: %s (staged: %s)\n", p.boldGreen("[OK]"), displayPath, summarizeDoctorMeta(sessionMeta))
		case !envMeta.IsEmpty():
			fmt.Fprintf(a.stdout, "    %s Session: %s (clean) + GIT_BY_* env (%s)\n", p.boldGreen("[OK]"), displayPath, summarizeDoctorMeta(sessionMeta))
		default:
			fmt.Fprintf(a.stdout, "    %s Session: %s (clean)\n", p.boldGreen("[OK]"), displayPath)
		}

		if byAuthorErr != nil {
			fmt.Fprintf(a.stdout, "    %s by.author: %s\n", p.yellow("[FAIL]"), byAuthorDesc)
		} else {
			fmt.Fprintf(a.stdout, "    %s by.author: %s\n", p.boldGreen("[OK]"), byAuthorDesc)
		}
	}

	fmt.Fprintf(a.stdout, "%s\n", border)
	if len(issues) == 0 {
		fmt.Fprintf(a.stdout, "%s All health checks passed.\n", p.boldGreen("✓"))
	} else {
		fmt.Fprintf(a.stdout, "%s %d warning(s)/issue(s) detected.\n", p.yellow("!"), len(issues))
	}

	if strict && len(issues) > 0 {
		return 1
	}
	return 0
}

func (a *App) populateSetupEnvDirs(opts *setup.Options) {
	if a.lookupEnv == nil {
		return
	}
	envTrim := func(key string) string {
		if v, ok := a.lookupEnv(key); ok {
			return strings.TrimSpace(v)
		}
		return ""
	}
	opts.DSHHome = envTrim("DSH_HOME")
	opts.PiAgentDir = envTrim("PI_CODING_AGENT_DIR")
	opts.OmpAgentDir = envTrim("OMP_CODING_AGENT_DIR")
	opts.CodexHome = envTrim("CODEX_HOME")
	opts.CopilotHome = envTrim("COPILOT_HOME")
	opts.ClineDir = envTrim("CLINE_DIR")
	opts.KimiHome = envTrim("KIMI_CODE_HOME")
	opts.HermesHome = envTrim("HERMES_HOME")
}

func (a *App) printHookHealthSection(p ansiPalette, label string, h git.HookHealth) {
	cfgDisplay := h.ConfiguredPath
	if cfgDisplay == "" {
		cfgDisplay = "(unset)"
	}
	var extras []string
	if h.HuskyDetected {
		extras = append(extras, "husky detected")
	}
	if h.LefthookDetected {
		extras = append(extras, "lefthook detected")
	}
	extraText := ""
	if len(extras) > 0 {
		extraText = " [" + strings.Join(extras, ", ") + "]"
	}

	fmt.Fprintf(a.stdout, "    %s %s hooks: manager=%s core.hooksPath=%s dir=%s%s\n",
		p.cyan("•"), label, h.Manager, cfgDisplay, h.HooksDir, extraText)

	for _, slot := range h.Hooks {
		var statusTag string
		var details []string
		switch {
		case slot.Warning != "":
			statusTag = p.yellow("[WARN]")
		case slot.Managed && slot.Runnable:
			statusTag = p.boldGreen("[OK]")
		case !slot.Exists:
			statusTag = p.dim("[NONE]")
		default:
			statusTag = p.cyan("[INFO]")
		}

		if !slot.Exists {
			details = append(details, "not installed")
		} else {
			if slot.Managed {
				details = append(details, "git-by managed")
			} else {
				details = append(details, "unmanaged hook")
			}
			if slot.Runnable {
				details = append(details, "runnable")
			} else {
				details = append(details, "not runnable")
			}
			if slot.Chained {
				details = append(details, "chained (.git-by-orig)")
			} else if slot.OrigExists {
				details = append(details, ".git-by-orig present (not runnable)")
			}
		}
		if slot.Warning != "" {
			details = append(details, slot.Warning)
		}
		fmt.Fprintf(a.stdout, "      %s %-19s %s\n", statusTag, slot.Name, strings.Join(details, "; "))
	}
}

func (a *App) printRuleDiagnostics(p ansiPalette, label string, diags []setup.TargetDiagnostic) {
	absentTools := 0
	reported := 0
	for _, d := range diags {
		isAbsentToolDir := d.Status == setup.StatusMissing && !d.FileExists && strings.HasPrefix(d.Reason, "(")
		if isAbsentToolDir {
			absentTools++
			continue
		}
		reported++
		switch d.Status {
		case setup.StatusCurrent:
			fmt.Fprintf(a.stdout, "    %s %s: %s (%s) — current (v%d)\n",
				p.boldGreen("[OK]"), label, d.DisplayName, d.DisplayPath, d.InstalledVer)
		case setup.StatusOutdated:
			fmt.Fprintf(a.stdout, "    %s %s: %s (%s) — outdated (%s)\n",
				p.yellow("[WARN]"), label, d.DisplayName, d.DisplayPath, d.Reason)
		case setup.StatusDrifted:
			fmt.Fprintf(a.stdout, "    %s %s: %s (%s) — drifted (%s)\n",
				p.yellow("[WARN]"), label, d.DisplayName, d.DisplayPath, d.Reason)
		case setup.StatusMissing:
			fmt.Fprintf(a.stdout, "    %s %s: %s (%s) — not configured (%s)\n",
				p.dim("[INFO]"), label, d.DisplayName, d.DisplayPath, d.Reason)
		}
	}
	if absentTools > 0 {
		fmt.Fprintf(a.stdout, "    %s %s: %d undetected tool directory/directories skipped\n",
			p.dim("[INFO]"), label, absentTools)
	} else if reported == 0 {
		fmt.Fprintf(a.stdout, "    %s %s: no targets diagnosed\n", p.dim("[INFO]"), label)
	}
}

func summarizeDoctorMeta(m provenance.Metadata) string {
	var parts []string
	if m.Orchestrator != "" {
		parts = append(parts, "orch="+m.Orchestrator)
	}
	if m.Planner != "" {
		parts = append(parts, "plan="+m.Planner)
	}
	if len(m.Implementers) > 0 {
		parts = append(parts, "impl="+strings.Join(m.Implementers, ","))
	}
	if m.Reviewer != "" {
		parts = append(parts, "rev="+m.Reviewer)
	}
	if m.Committer != "" {
		parts = append(parts, "commit="+m.Committer)
	}
	if m.Harness != "" {
		parts = append(parts, "harness="+m.Harness)
	}
	if len(m.Tools) > 0 {
		parts = append(parts, "tools="+strings.Join(m.Tools, ","))
	}
	if len(parts) == 0 {
		return "empty"
	}
	return strings.Join(parts, " ")
}

func toDoctorJSONHooks(h git.HookHealth) doctorJSONHooks {
	out := doctorJSONHooks{
		ConfiguredPath:       h.ConfiguredPath,
		HooksDir:             h.HooksDir,
		HooksDirExists:       h.HooksDirExists,
		Manager:              string(h.Manager),
		HuskyDetected:        h.HuskyDetected,
		LefthookDetected:     h.LefthookDetected,
		AllManaged:           h.AllManaged,
		AnyManaged:           h.AnyManaged,
		HasUnchainedConflict: h.HasUnchainedConflict,
		Hooks:                make([]doctorJSONHookSlot, 0, len(h.Hooks)),
	}
	for _, s := range h.Hooks {
		out.Hooks = append(out.Hooks, doctorJSONHookSlot{
			Name:         s.Name,
			Path:         s.Path,
			Exists:       s.Exists,
			Runnable:     s.Runnable,
			Managed:      s.Managed,
			OrigPath:     s.OrigPath,
			OrigExists:   s.OrigExists,
			OrigRunnable: s.OrigRunnable,
			Chained:      s.Chained,
			Warning:      s.Warning,
		})
	}
	return out
}

func toDoctorJSONRules(diags []setup.TargetDiagnostic) []doctorJSONRule {
	if len(diags) == 0 {
		return nil
	}
	out := make([]doctorJSONRule, 0, len(diags))
	for _, d := range diags {
		out = append(out, doctorJSONRule{
			AgentID:         d.AgentID,
			DisplayName:     d.DisplayName,
			Path:            d.Path,
			DisplayPath:     d.DisplayPath,
			FileExists:      d.FileExists,
			HasManagedBlock: d.HasManagedBlock,
			Status:          string(d.Status),
			InstalledVer:    d.InstalledVer,
			ExpectedVer:     d.ExpectedVer,
			Reason:          d.Reason,
		})
	}
	return out
}

func (a *App) printDoctorHelp(w io.Writer) {
	fmt.Fprint(w, `Usage:
  git by doctor [--json] [--no-color] [--strict] [-h | --help]

Diagnoses git-by installation health:
  1. Checks whether 'git-by' is discoverable in $PATH
  2. Inspects global & repo-local core.hooksPath, Husky/Lefthook, and .git-by-orig chaining
  3. Checks installed Agent rule blocks for outdated template versions or drift
  4. Reports worktree by-session.json, GIT_BY_* env state, and by.author setting

Flags:
  --json       Output structured JSON diagnostic report
  --no-color   Disable ANSI colors
  --strict     Exit with code 1 if any warning or health issue is detected
  -h, --help   Show this help
`)
}
