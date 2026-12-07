package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/XYZ1024-alt/git-by/internal/provenance"
	"github.com/XYZ1024-alt/git-by/internal/session"
	"github.com/XYZ1024-alt/git-by/internal/setup"
)

type doctorJSONShim struct {
	setup.Diagnosis
	RealGitVersion string `json:"real_git_version,omitempty"`
}

type doctorJSONProbe struct {
	Detected      bool   `json:"detected"`
	Harness       string `json:"harness,omitempty"`
	HarnessSource string `json:"harness_source,omitempty"`
	Model         string `json:"model,omitempty"`
	ModelSource   string `json:"model_source,omitempty"`
	DisabledByEnv bool   `json:"disabled_by_env,omitempty"`
}

type doctorJSONSession struct {
	Path         string              `json:"path,omitempty"`
	Exists       bool                `json:"exists"`
	Expired      bool                `json:"expired"`
	UpdatedAt    string              `json:"updated_at,omitempty"`
	TTL          string              `json:"ttl,omitempty"`
	RemainingTTL string              `json:"remaining_ttl,omitempty"`
	LoadError    string              `json:"load_error,omitempty"`
	EnvActive    bool                `json:"env_active"`
	ByEnabled    string              `json:"by_enabled,omitempty"`
	ByAuthor     string              `json:"by_author,omitempty"`
	BySessionTTL string              `json:"by_session_ttl,omitempty"`
	Metadata     provenance.Metadata `json:"metadata"`
}

type doctorJSONReport struct {
	InRepo       bool              `json:"in_repo"`
	WorkDir      string            `json:"work_dir"`
	RepoTopLevel string            `json:"repo_top_level,omitempty"`
	BinInPath    bool              `json:"bin_in_path"`
	BinPath      string            `json:"bin_path,omitempty"`
	Shim         doctorJSONShim    `json:"shim"`
	Probe        doctorJSONProbe   `json:"probe"`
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
	lookup := a.envLookup()

	homeDir, homeErr := a.resolveHomeDir()
	if homeErr != nil {
		issues = append(issues, fmt.Sprintf("failed to resolve home directory: %v", homeErr))
	}

	diag := a.runDiagnose(setup.DiagnoseOptions{
		HomeDir:    homeDir,
		AppVersion: version,
		LookupEnv:  lookup,
		SelfExe:    a.currentExePath(),
		GOOS:       runtime.GOOS,
	})

	var realGitVersion string
	if diag.RealGitPath != "" {
		realGitVersion = queryGitVersion(diag.RealGitPath, lookup)
	}

	if !diag.GitByInPath {
		issues = append(issues, "git-by binary not found in $PATH")
	}
	if diag.RealGitPath == "" {
		msg := "downstream real git binary not found in $PATH"
		if diag.RealGitError != "" {
			msg += ": " + diag.RealGitError
		}
		issues = append(issues, msg)
	}
	if !diag.ShimExists {
		issues = append(issues, fmt.Sprintf("git shim not installed at %s (run 'git by setup')", diag.ShimBinaryPath))
	} else {
		if !diag.ShimRunnable {
			issues = append(issues, fmt.Sprintf("git shim is not runnable or has a broken target: %s", diag.ShimBinaryPath))
		}
		if diag.GOOS == "windows" && diag.ShimIsSymlink {
			issues = append(issues, fmt.Sprintf("git shim on Windows is a legacy symlink (%s); run 'git by setup' to replace with a sandbox-safe binary copy", diag.ShimBinaryPath))
		}
		if !diag.VersionMatch {
			installedVer := diag.InstalledVersion
			if installedVer == "" {
				installedVer = "unknown"
			}
			issues = append(issues, fmt.Sprintf("git shim version mismatch (installed=%s, current=%s; run 'git by setup')", installedVer, diag.AppVersion))
		}
		if !diag.ActiveInCurrentShell {
			if diag.GOOS == "windows" && diag.ShadowedBySystemGit {
				issues = append(issues, fmt.Sprintf("git shim is shadowed by %s in $PATH (load your PowerShell/Git Bash profile or run 'git by setup --system')", diag.FirstGitInPath))
			} else if diag.ShadowedBySystemGit {
				issues = append(issues, fmt.Sprintf("git shim is shadowed by %s in $PATH (run 'hash -r', restart your terminal/IDE, or run 'git by setup')", diag.FirstGitInPath))
			} else {
				issues = append(issues, "git shim directory is not active in current $PATH (run 'git by setup' and restart your terminal/IDE)")
			}
		}
	}

	if diag.GlobalHooksActive && !diag.CommitMsgHookExists {
		issues = append(issues, fmt.Sprintf("global core.hooksPath points to %s but managed commit-msg hook is missing (run 'git by setup')", diag.HooksDir))
	} else if !diag.GlobalHooksActive && diag.CommitMsgHookExists {
		if diag.GlobalHooksPath != "" {
			issues = append(issues, fmt.Sprintf("global hooks exist at %s but git config --global core.hooksPath is set to %s (run 'git by setup')", diag.HooksDir, diag.GlobalHooksPath))
		} else {
			issues = append(issues, fmt.Sprintf("global hooks exist at %s but git config --global core.hooksPath is unset (run 'git by setup')", diag.HooksDir))
		}
	}

	repo, discoverErr := a.discoverRepo()
	inRepo := discoverErr == nil

	repoRoot := ""
	if inRepo {
		repoRoot = strings.TrimSpace(repo.TopLevel)
		if repoRoot == "" {
			repoRoot = repo.WorkDir
		}
	}
	probeRes := a.runProbe(repoRoot)
	disabledByEnv := envFlagEnabled(lookup, "GIT_BY_DISABLE")

	envMeta := sanitizeMetadata(session.FromEnv(lookup), envFieldLabels, func(envName string) {
		issues = append(issues, fmt.Sprintf("invalid value in environment variable %s", envName))
	})

	var (
		sessionPath   string
		sessionState  session.LoadState
		sessionMeta   provenance.Metadata
		sessionErr    error
		ttl           = session.DefaultTTL
		ttlDesc       = "default (12h)"
		ttlErr        error
		byEnabledDesc = "not applicable (outside git repo)"
		byEnabledErr  error
		byAuthorDesc  = "not applicable (outside git repo)"
		byAuthorErr   error
	)
	now := a.nowTime()

	if inRepo {
		var rawTTL string
		ttl, rawTTL, ttlErr = resolveSessionTTL(repo, nil)
		if ttlErr != nil {
			ttlDesc = fmt.Sprintf("invalid (%v)", ttlErr)
			issues = append(issues, fmt.Sprintf("invalid git config by.sessionTTL: %v", ttlErr))
			ttl = session.DefaultTTL
		} else if strings.TrimSpace(rawTTL) == "" {
			ttlDesc = "default (12h)"
		} else if ttl == 0 {
			ttlDesc = fmt.Sprintf("disabled (%s)", strings.TrimSpace(rawTTL))
		} else {
			ttlDesc = strings.TrimSpace(rawTTL)
		}

		sessionPath, sessionErr = repo.SessionPath()
		if sessionErr == nil {
			var rawFileMeta provenance.Metadata
			rawFileMeta, sessionState, sessionErr = session.LoadWithTTL(sessionPath, ttl, now)
			if sessionErr != nil {
				issues = append(issues, fmt.Sprintf("by-session.json is corrupt: %v", sessionErr))
			} else if sessionState.Expired {
				issues = append(issues, "staged by-session.json is expired (run 'git by clear' or 'git by commit')")
				sessionMeta = envMeta
			} else {
				cleanFileMeta := sanitizeMetadata(rawFileMeta, sessionFieldLabels, func(field string) {
					issues = append(issues, fmt.Sprintf("staged session contains invalid %s token", field))
				})
				sessionMeta = session.Merge(cleanFileMeta, envMeta)
			}
		} else {
			issues = append(issues, fmt.Sprintf("session path lookup failed: %v", sessionErr))
		}

		byEnabledVal, byEnabledSet, cfgErr := repo.ConfigBool("by.enabled")
		if cfgErr != nil {
			byEnabledErr = cfgErr
			byEnabledDesc = fmt.Sprintf("invalid (%v)", cfgErr)
			issues = append(issues, fmt.Sprintf("invalid git config by.enabled: %v", cfgErr))
		} else if byEnabledSet {
			if byEnabledVal {
				byEnabledDesc = "on"
			} else {
				byEnabledDesc = "off (passive shim disabled in this repo)"
			}
		} else {
			byEnabledDesc = "default (on)"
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

	remainingTTL := ""
	updatedAtStr := ""
	if sessionState.Exists && !sessionState.UpdatedAt.IsZero() {
		updatedAtStr = sessionState.UpdatedAt.UTC().Format(time.RFC3339)
		if ttl > 0 {
			if rem := ttl - now.Sub(sessionState.UpdatedAt); rem > 0 {
				remainingTTL = formatShortDuration(rem)
			} else {
				remainingTTL = "expired"
			}
		}
	}

	if jsonOut {
		rep := doctorJSONReport{
			InRepo:    inRepo,
			WorkDir:   a.workDir,
			BinInPath: diag.GitByInPath,
			BinPath:   diag.GitByPath,
			Shim: doctorJSONShim{
				Diagnosis:      diag,
				RealGitVersion: realGitVersion,
			},
			Probe: doctorJSONProbe{
				Detected:      probeRes.Detected,
				Harness:       probeRes.Harness,
				HarnessSource: probeRes.HarnessSource,
				Model:         probeRes.Model,
				ModelSource:   probeRes.ModelSource,
				DisabledByEnv: disabledByEnv,
			},
			Session: doctorJSONSession{
				Path:         sessionPath,
				Exists:       sessionState.Exists,
				Expired:      sessionState.Expired,
				UpdatedAt:    updatedAtStr,
				TTL:          ttl.String(),
				RemainingTTL: remainingTTL,
				EnvActive:    !envMeta.IsEmpty(),
				ByEnabled:    byEnabledDesc,
				ByAuthor:     byAuthorDesc,
				BySessionTTL: ttlDesc,
				Metadata:     sessionMeta,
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

	// 1. Binary & PATH Shim
	fmt.Fprintf(a.stdout, "  %s\n", p.bold("1. Binary & PATH Shim"))
	if diag.GitByInPath {
		fmt.Fprintf(a.stdout, "    %s git-by in $PATH: %s\n", p.boldGreen("[OK]"), diag.GitByPath)
	} else {
		fmt.Fprintf(a.stdout, "    %s git-by not found in $PATH\n", p.yellow("[WARN]"))
	}
	if !diag.ShimExists {
		fmt.Fprintf(a.stdout, "    %s Shim binary: not installed at %s (run 'git by setup')\n", p.yellow("[WARN]"), diag.ShimBinaryPath)
	} else if !diag.ShimRunnable {
		fmt.Fprintf(a.stdout, "    %s Shim binary: broken or not executable (%s)\n", p.yellow("[FAIL]"), diag.ShimBinaryPath)
		if diag.GOOS == "windows" && diag.ShimIsSymlink {
			fmt.Fprintf(a.stdout, "    %s Windows symlink shims can fail inside AppContainer sandboxes; run 'git by setup' to replace with a binary copy\n", p.yellow("[WARN]"))
		}
	} else if diag.GOOS == "windows" && diag.ShimIsSymlink {
		targetNote := "legacy symlink"
		if diag.ShimTarget != "" {
			targetNote = "legacy symlink -> " + diag.ShimTarget
		}
		fmt.Fprintf(a.stdout, "    %s Shim binary: %s (%s; can fail inside Windows AppContainer sandboxes — run 'git by setup' to replace with a binary copy)\n", p.yellow("[WARN]"), diag.ShimBinaryPath, targetNote)
	} else {
		kind := "copy"
		if diag.ShimIsSymlink {
			kind = "symlink -> " + diag.ShimTarget
		}
		fmt.Fprintf(a.stdout, "    %s Shim binary: %s (%s)\n", p.boldGreen("[OK]"), diag.ShimBinaryPath, kind)
	}
	if diag.ShimExists {
		if diag.VersionMatch {
			fmt.Fprintf(a.stdout, "    %s Shim version: %s (matches git-by %s)\n", p.boldGreen("[OK]"), diag.InstalledVersion, diag.AppVersion)
		} else {
			installedVer := diag.InstalledVersion
			if installedVer == "" {
				installedVer = "unknown"
			}
			fmt.Fprintf(a.stdout, "    %s Shim version: %s (mismatch with git-by %s; run 'git by setup' to update)\n", p.yellow("[WARN]"), installedVer, diag.AppVersion)
		}
	}
	if diag.ActiveInCurrentShell {
		fmt.Fprintf(a.stdout, "    %s Active in $PATH: first 'git' resolves to shim (%s)\n", p.boldGreen("[OK]"), diag.FirstGitInPath)
	} else if diag.ShadowedBySystemGit {
		hint := "run 'hash -r', restart your terminal/IDE, or run 'git by setup'"
		if diag.GOOS == "windows" {
			hint = "ensure your PowerShell/Git Bash profile is loaded, restart your terminal/IDE, or run 'git by setup --system'"
		}
		fmt.Fprintf(a.stdout, "    %s Active in $PATH: shadowed by %s (%s)\n", p.yellow("[WARN]"), diag.FirstGitInPath, hint)
	} else {
		fmt.Fprintf(a.stdout, "    %s Active in $PATH: %s not found ahead of system git\n", p.yellow("[WARN]"), diag.ShimDir)
	}

	// 2. Downstream Real Git, Global Hooks & Shell Profiles
	fmt.Fprintf(a.stdout, "\n  %s\n", p.bold("2. Real Git, Global Hooks & Shell Profiles"))
	if diag.RealGitPath != "" {
		verSuffix := ""
		if realGitVersion != "" {
			verSuffix = " (" + realGitVersion + ")"
		}
		fmt.Fprintf(a.stdout, "    %s Real git: %s%s\n", p.boldGreen("[OK]"), diag.RealGitPath, verSuffix)
	} else {
		fmt.Fprintf(a.stdout, "    %s Real git: not found (%s)\n", p.yellow("[FAIL]"), diag.RealGitError)
	}
	switch {
	case diag.GlobalHooksActive && diag.CommitMsgHookExists:
		chainNote := ""
		if diag.PreviousHooksPath != "" {
			chainNote = "; chaining " + diag.PreviousHooksPath
		}
		fmt.Fprintf(a.stdout, "    %s Global hooks: %s (core.hooksPath active%s)\n", p.boldGreen("[OK]"), diag.HooksDir, chainNote)
	case diag.GlobalHooksActive && !diag.CommitMsgHookExists:
		fmt.Fprintf(a.stdout, "    %s Global hooks: %s (commit-msg missing; run 'git by setup')\n", p.yellow("[FAIL]"), diag.HooksDir)
	case !diag.GlobalHooksActive && diag.CommitMsgHookExists:
		cur := "unset"
		if diag.GlobalHooksPath != "" {
			cur = diag.GlobalHooksPath
		}
		fmt.Fprintf(a.stdout, "    %s Global hooks: %s (installed, but core.hooksPath is %s; run 'git by setup')\n", p.yellow("[WARN]"), diag.HooksDir, cur)
	default:
		fmt.Fprintf(a.stdout, "    %s Global hooks: not configured (run 'git by setup' for gitoxide/libgit2 fallback)\n", p.dim("[INFO]"))
	}
	configuredProfiles := 0
	for _, prof := range diag.Profiles {
		if prof.Configured {
			configuredProfiles++
			fmt.Fprintf(a.stdout, "    %s Profile %-18s %s (configured)\n", p.boldGreen("[OK]"), prof.Name+":", prof.Path)
		} else if prof.Exists {
			fmt.Fprintf(a.stdout, "    %s Profile %-18s %s (not configured)\n", p.dim("[INFO]"), prof.Name+":", prof.Path)
		}
	}
	if configuredProfiles == 0 && len(diag.Profiles) > 0 {
		fmt.Fprintf(a.stdout, "    %s No shell profiles contain managed git-by PATH blocks (run 'git by setup')\n", p.dim("[INFO]"))
	}

	// 3. Passive Environment Probe
	fmt.Fprintf(a.stdout, "\n  %s\n", p.bold("3. Passive Environment Probe"))
	if disabledByEnv {
		fmt.Fprintf(a.stdout, "    %s GIT_BY_DISABLE=1 is set (passive shim bypassed in this shell)\n", p.yellow("[INFO]"))
	}
	if !probeRes.Detected {
		fmt.Fprintf(a.stdout, "    %s No AI agent detected in current terminal (plain human commits untouched)\n", p.dim("[INFO]"))
	} else {
		fmt.Fprintf(a.stdout, "    %s Harness: %s (source: %s)\n", p.boldGreen("[OK]"), probeRes.Harness, probeRes.HarnessSource)
		if probeRes.Model != "" {
			fmt.Fprintf(a.stdout, "    %s Model:   %s (source: %s)\n", p.boldGreen("[OK]"), probeRes.Model, probeRes.ModelSource)
		} else {
			fmt.Fprintf(a.stdout, "    %s Model:   (none — harness-only fallback)\n", p.dim("[INFO]"))
		}
	}

	// 4. Worktree Session & Config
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
		case sessionState.Exists && sessionState.Expired:
			fmt.Fprintf(a.stdout, "    %s Session: %s (expired; run 'git by clear' or 'git by commit')\n", p.yellow("[WARN]"), displayPath)
		case sessionState.Exists && !envMeta.IsEmpty():
			fmt.Fprintf(a.stdout, "    %s Session: %s%s + GIT_BY_* env (%s)\n", p.boldGreen("[OK]"), displayPath, formatSessionTTLNote(sessionState, ttl, now), summarizeDoctorMeta(sessionMeta))
		case sessionState.Exists:
			fmt.Fprintf(a.stdout, "    %s Session: %s (staged%s: %s)\n", p.boldGreen("[OK]"), displayPath, formatSessionTTLDetail(sessionState, ttl, now), summarizeDoctorMeta(sessionMeta))
		case !envMeta.IsEmpty():
			fmt.Fprintf(a.stdout, "    %s Session: %s (clean) + GIT_BY_* env (%s)\n", p.boldGreen("[OK]"), displayPath, summarizeDoctorMeta(sessionMeta))
		default:
			fmt.Fprintf(a.stdout, "    %s Session: %s (clean)\n", p.boldGreen("[OK]"), displayPath)
		}

		if byEnabledErr != nil {
			fmt.Fprintf(a.stdout, "    %s by.enabled:    %s\n", p.yellow("[FAIL]"), byEnabledDesc)
		} else {
			fmt.Fprintf(a.stdout, "    %s by.enabled:    %s\n", p.boldGreen("[OK]"), byEnabledDesc)
		}
		if byAuthorErr != nil {
			fmt.Fprintf(a.stdout, "    %s by.author:     %s\n", p.yellow("[FAIL]"), byAuthorDesc)
		} else {
			fmt.Fprintf(a.stdout, "    %s by.author:     %s\n", p.boldGreen("[OK]"), byAuthorDesc)
		}
		if ttlErr != nil {
			fmt.Fprintf(a.stdout, "    %s by.sessionTTL: %s\n", p.yellow("[FAIL]"), ttlDesc)
		} else {
			fmt.Fprintf(a.stdout, "    %s by.sessionTTL: %s\n", p.boldGreen("[OK]"), ttlDesc)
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

func queryGitVersion(gitBin string, lookup func(string) (string, bool)) string {
	cmd := exec.Command(gitBin, "--version")
	cmd.Env = buildGitCmdEnv(lookup)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return ""
	}
	line, _, _ := strings.Cut(strings.TrimSpace(out.String()), "\n")
	return strings.TrimSpace(line)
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

func (a *App) printDoctorHelp(w io.Writer) {
	fmt.Fprint(w, `Usage:
  git by doctor [--json] [--no-color] [--strict] [-h | --help]

Diagnoses git-by PATH shim and global hooks fallback health:
  1. Checks git-by and ~/.git-by/shims/git presence, version match, and $PATH precedence
  2. Verifies downstream real git binary, ~/.git-by/hooks global fallback, and shell profiles
  3. Reports live passive environment probe results (sanitized: keys/names only)
  4. Reports worktree by-session.json (with TTL), GIT_BY_* env, by.enabled, and by.author

Flags:
  --json       Output structured JSON diagnostic report
  --no-color   Disable ANSI colors
  --strict     Exit with code 1 if any warning or health issue is detected
  -h, --help   Show this help
`)
}
