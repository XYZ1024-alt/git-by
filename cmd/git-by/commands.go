package main

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/XYZ1024-alt/git-by/internal/provenance"
	"github.com/XYZ1024-alt/git-by/internal/session"
)

func (a *App) cmdSet(args []string) int {
	var (
		harness string
		tools   []string
		replace bool
		pos     []string
	)

	for i := 0; i < len(args); i++ {
		tok := args[i]
		switch {
		case tok == "-h" || tok == "--help":
			a.printSetHelp(a.stdout)
			return 0
		case tok == "--replace":
			replace = true
		case strings.HasPrefix(tok, "--replace="):
			val := strings.TrimPrefix(tok, "--replace=")
			b, err := strconv.ParseBool(val)
			if err != nil {
				fmt.Fprintf(a.stderr, "git-by set: invalid boolean for --replace: %q\n", val)
				return 1
			}
			replace = b
		case tok == "--harness":
			if i+1 >= len(args) {
				fmt.Fprintln(a.stderr, "git-by set: --harness requires a value")
				return 1
			}
			i++
			harness = strings.TrimSpace(args[i])
			if harness == "" {
				fmt.Fprintln(a.stderr, "git-by set: --harness requires a non-empty value")
				return 1
			}
		case strings.HasPrefix(tok, "--harness="):
			harness = strings.TrimSpace(strings.TrimPrefix(tok, "--harness="))
			if harness == "" {
				fmt.Fprintln(a.stderr, "git-by set: --harness requires a non-empty value")
				return 1
			}
		case tok == "--tool":
			if i+1 >= len(args) {
				fmt.Fprintln(a.stderr, "git-by set: --tool requires a value")
				return 1
			}
			i++
			t := strings.TrimSpace(args[i])
			if t == "" {
				fmt.Fprintln(a.stderr, "git-by set: --tool requires a non-empty value")
				return 1
			}
			tools = append(tools, t)
		case strings.HasPrefix(tok, "--tool="):
			t := strings.TrimSpace(strings.TrimPrefix(tok, "--tool="))
			if t == "" {
				fmt.Fprintln(a.stderr, "git-by set: --tool requires a non-empty value")
				return 1
			}
			tools = append(tools, t)
		case tok == "--":
			pos = append(pos, args[i+1:]...)
			i = len(args)
		case strings.HasPrefix(tok, "-"):
			fmt.Fprintf(a.stderr, "git-by set: unknown flag %q\n", tok)
			return 1
		default:
			pos = append(pos, tok)
		}
	}

	if len(pos) != 2 {
		fmt.Fprintln(a.stderr, "git-by set: expected <role> <model>")
		a.printSetHelp(a.stderr)
		return 1
	}

	role, err := provenance.ParseRole(pos[0])
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by set: %v\n", err)
		return 1
	}

	modelArg, err := sanitizeCLIModelList("<model>", pos[1])
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by set: %v\n", err)
		return 1
	}

	if harness != "" {
		cleanHarness, ok := provenance.SanitizeHarness(harness)
		if !ok {
			fmt.Fprintln(a.stderr, "git-by set: --harness has invalid harness token")
			return 1
		}
		harness = cleanHarness
	}

	var sanitizedTools []string
	for _, rawTool := range tools {
		for _, part := range strings.Split(rawTool, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" {
				continue
			}
			cleanTool, ok := provenance.SanitizeToken(trimmed)
			if !ok {
				fmt.Fprintln(a.stderr, "git-by set: --tool has invalid tool token")
				return 1
			}
			sanitizedTools = append(sanitizedTools, cleanTool)
		}
	}

	repo, err := a.discoverRepo()
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by set: %v\n", err)
		return 1
	}

	sessionPath, err := repo.SessionPath()
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by set: %v\n", err)
		return 1
	}

	meta, _, err := session.Load(sessionPath)
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by set: failed to load session: %v\n", err)
		return 1
	}

	if err := session.ApplyRole(&meta, role, modelArg, harness, sanitizedTools, replace); err != nil {
		fmt.Fprintf(a.stderr, "git-by set: %v\n", err)
		return 1
	}

	if err := session.Save(sessionPath, meta); err != nil {
		fmt.Fprintf(a.stderr, "git-by set: failed to save session: %v\n", err)
		return 1
	}

	p := ansiPalette{enabled: a.useColor(false)}
	fmt.Fprintf(a.stdout, "%s Staged %s = %s\n",
		p.boldGreen("✓"),
		p.cyan(string(role)),
		p.bold(roleSummaryValue(meta, role)),
	)
	return 0
}

func roleSummaryValue(meta provenance.Metadata, role provenance.Role) string {
	switch role {
	case provenance.RoleOrchestrator:
		return meta.Orchestrator
	case provenance.RolePlanner:
		return meta.Planner
	case provenance.RoleImplementer:
		return strings.Join(meta.Implementers, ", ")
	case provenance.RoleReviewer:
		return meta.Reviewer
	case provenance.RoleCommitter:
		return meta.Committer
	default:
		return ""
	}
}

func (a *App) cmdStatus(args []string) int {
	noColorFlag := false
	for _, tok := range args {
		switch tok {
		case "-h", "--help":
			a.printStatusHelp(a.stdout)
			return 0
		case "--no-color":
			noColorFlag = true
		default:
			fmt.Fprintf(a.stderr, "git-by status: unexpected argument %q\n", tok)
			return 1
		}
	}

	repo, err := a.discoverRepo()
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by status: %v\n", err)
		return 1
	}

	byEnabledVal, byEnabledSet, err := repo.ConfigBool("by.enabled")
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by status: %v\n", err)
		return 1
	}
	byEnabled := true
	if byEnabledSet {
		byEnabled = byEnabledVal
	}

	byAuthorVal, byAuthorSet, err := repo.ConfigBool("by.author")
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by status: %v\n", err)
		return 1
	}
	authorEnabled := true
	if byAuthorSet {
		authorEnabled = byAuthorVal
	}

	ttl, _, ttlErr := resolveSessionTTL(repo, nil)
	if ttlErr != nil {
		fmt.Fprintln(a.stderr, "git-by status: warning: invalid by.sessionTTL config; using default 12h")
		ttl = session.DefaultTTL
	}

	sessionPath, err := repo.SessionPath()
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by status: %v\n", err)
		return 1
	}

	now := a.nowTime()
	rawFileMeta, state, err := session.LoadWithTTL(sessionPath, ttl, now)
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by status: failed to load session: %v\n", err)
		return 1
	}

	var effectiveFileMeta provenance.Metadata
	if state.Exists && !state.Expired {
		effectiveFileMeta = sanitizeMetadata(rawFileMeta, sessionFieldLabels, func(field string) {
			fmt.Fprintf(a.stderr, "git-by status: warning: ignoring invalid %s value in staged session\n", field)
		})
	}

	lookup := a.envLookup()
	envMeta := sanitizeMetadata(session.FromEnv(lookup), envFieldLabels, func(envName string) {
		fmt.Fprintf(a.stderr, "git-by status: warning: ignoring invalid %s value\n", envName)
	})

	repoRoot := strings.TrimSpace(repo.TopLevel)
	if repoRoot == "" {
		repoRoot = repo.WorkDir
	}
	probeRes := a.runProbe(repoRoot)

	meta := mergeWithProbe(session.Merge(effectiveFileMeta, envMeta), probeRes)

	ident, _ := repo.UserIdentity()
	committerName := ident.Name
	if cn, ok := lookup("GIT_COMMITTER_NAME"); ok && strings.TrimSpace(cn) != "" {
		committerName = strings.TrimSpace(cn)
	}
	committerEmail := ident.Email
	if ce, ok := lookup("GIT_COMMITTER_EMAIL"); ok && strings.TrimSpace(ce) != "" {
		committerEmail = strings.TrimSpace(ce)
	}

	var authorName string
	if authorEnabled {
		authorName = meta.FormatAuthorName(ident.Name)
	} else {
		authorName = provenance.StripAuthorAttribution(ident.Name)
	}
	authorPreview := formatIdentityPreview(authorName, ident.Email)
	committerPreview := formatIdentityPreview(committerName, committerEmail)

	displaySessionPath := sessionPath
	if rel, err := filepath.Rel(repo.WorkDir, sessionPath); err == nil && !strings.HasPrefix(rel, "..") {
		displaySessionPath = rel
	}

	p := ansiPalette{enabled: a.useColor(noColorFlag)}
	border := p.dim("──────────────────────────────────────────────────────────────────")

	fmt.Fprintf(a.stdout, "%s %s\n", p.boldCyan("╭─"), p.boldCyan("git-by Provenance Status"))
	fmt.Fprintf(a.stdout, "%s\n", border)

	var sourceDesc string
	switch {
	case state.Exists && state.Expired:
		sourceDesc = fmt.Sprintf("%s %s", displaySessionPath, p.yellow("(expired — ignored by passive shim; run 'git by clear' or 'git by commit')"))
		if !envMeta.IsEmpty() {
			sourceDesc += " + GIT_BY_* env"
		}
	case state.Exists && !envMeta.IsEmpty():
		sourceDesc = fmt.Sprintf("%s%s + GIT_BY_* env", displaySessionPath, formatSessionTTLNote(state, ttl, now))
	case state.Exists:
		sourceDesc = fmt.Sprintf("%s (staged%s)", displaySessionPath, formatSessionTTLDetail(state, ttl, now))
	case !envMeta.IsEmpty():
		sourceDesc = "GIT_BY_* environment (stateless)"
	default:
		sourceDesc = fmt.Sprintf("%s (clean)", displaySessionPath)
	}
	fmt.Fprintf(a.stdout, "  %-15s %s\n", p.dim("Session"), sourceDesc)
	if !byEnabled {
		fmt.Fprintf(a.stdout, "  %-15s %s\n", p.dim("Passive Shim"), p.yellow("disabled (git config by.enabled=false)"))
	} else if envFlagEnabled(lookup, "GIT_BY_DISABLE") {
		fmt.Fprintf(a.stdout, "  %-15s %s\n", p.dim("Passive Shim"), p.yellow("disabled (GIT_BY_DISABLE=1)"))
	}

	fmt.Fprintf(a.stdout, "\n  %s\n", p.bold("Environment Probe"))
	if !probeRes.Detected {
		fmt.Fprintf(a.stdout, "    %s\n", p.dim("(no AI agent detected — plain terminal)"))
	} else {
		harnessLine := probeRes.Harness
		if probeRes.HarnessSource != "" {
			harnessLine += " " + p.dim("(via "+probeRes.HarnessSource+")")
		}
		fmt.Fprintf(a.stdout, "    %-14s %s\n", p.cyan("Harness"), p.bold(harnessLine))
		if probeRes.Model != "" {
			modelLine := probeRes.Model
			if probeRes.ModelSource != "" {
				modelLine += " " + p.dim("(via "+probeRes.ModelSource+")")
			}
			fmt.Fprintf(a.stdout, "    %-14s %s\n", p.cyan("Model"), p.bold(modelLine))
		} else {
			fmt.Fprintf(a.stdout, "    %-14s %s\n", p.cyan("Model"), p.dim("(none — harness-only fallback)"))
		}
	}

	fmt.Fprintf(a.stdout, "\n  %s\n", p.bold("Staged Roles"))
	if meta.IsEmpty() {
		fmt.Fprintf(a.stdout, "    %s\n", p.dim("(none staged — run 'git by set <role> <model>')"))
	} else {
		printRoleRow := func(label, val string) {
			if val == "" {
				return
			}
			fmt.Fprintf(a.stdout, "    %-14s %s\n", p.cyan(label), p.bold(val))
		}
		printRoleRow("Orchestrator", meta.Orchestrator)
		printRoleRow("Planner", meta.Planner)
		if len(meta.Implementers) > 0 {
			printRoleRow("Implementer", strings.Join(meta.Implementers, ", "))
		}
		printRoleRow("Reviewer", meta.Reviewer)
		printRoleRow("Committer", meta.Committer)
		printRoleRow("Harness", meta.Harness)
		if len(meta.Tools) > 0 {
			printRoleRow("Tools", strings.Join(meta.Tools, ", "))
		}
	}

	fmt.Fprintf(a.stdout, "\n  %s\n", p.bold("Git Identity Preview"))
	if authorEnabled {
		fmt.Fprintf(a.stdout, "    %-14s %s\n", p.cyan("Git Author"), p.boldGreen(authorPreview))
	} else {
		fmt.Fprintf(a.stdout, "    %-14s %s %s\n", p.cyan("Git Author"), p.boldGreen(authorPreview), p.dim("(by.author off)"))
	}
	fmt.Fprintf(a.stdout, "    %-14s %s %s\n", p.cyan("Git Committer"), committerPreview, p.dim("(untouched)"))

	trailers := meta.Trailers()
	fmt.Fprintf(a.stdout, "\n  %s\n", p.bold("Git Trailers Preview"))
	if len(trailers) == 0 {
		fmt.Fprintf(a.stdout, "    %s\n", p.dim("(none)"))
	} else {
		for _, t := range trailers {
			// Keep full "Key: Value" contiguous inside a single color span for clean grep/assertions.
			fmt.Fprintf(a.stdout, "    %s\n", p.yellow(t.String()))
		}
	}

	fmt.Fprintf(a.stdout, "%s\n", border)
	return 0
}

func formatSessionTTLNote(state session.LoadState, ttl time.Duration, now time.Time) string {
	detail := formatSessionTTLDetail(state, ttl, now)
	if detail == "" {
		return ""
	}
	return " (" + strings.TrimPrefix(detail, ", ") + ")"
}

func formatSessionTTLDetail(state session.LoadState, ttl time.Duration, now time.Time) string {
	if !state.Exists || state.UpdatedAt.IsZero() {
		return ""
	}
	if ttl <= 0 {
		return ", TTL disabled"
	}
	rem := ttl - now.Sub(state.UpdatedAt)
	if rem <= 0 {
		return ", expired"
	}
	return ", expires in " + formatShortDuration(rem)
}

func formatShortDuration(d time.Duration) string {
	if d < time.Minute {
		return "<1m"
	}
	d = d.Round(time.Minute)
	days := d / (24 * time.Hour)
	d -= days * 24 * time.Hour
	hours := d / time.Hour
	d -= hours * time.Hour
	mins := d / time.Minute

	switch {
	case days > 0 && hours > 0:
		return fmt.Sprintf("%dd%dh", days, hours)
	case days > 0:
		return fmt.Sprintf("%dd", days)
	case hours > 0 && mins > 0:
		return fmt.Sprintf("%dh%dm", hours, mins)
	case hours > 0:
		return fmt.Sprintf("%dh", hours)
	default:
		return fmt.Sprintf("%dm", mins)
	}
}

func formatIdentityPreview(name, email string) string {
	switch {
	case name != "" && email != "":
		return fmt.Sprintf("%s <%s>", name, email)
	case name != "":
		return name
	case email != "":
		return fmt.Sprintf("<%s>", email)
	default:
		return "<unconfigured>"
	}
}

func (a *App) cmdUnset(args []string) int {
	var (
		tools []string
		pos   []string
	)

	for i := 0; i < len(args); i++ {
		tok := args[i]
		switch {
		case tok == "-h" || tok == "--help":
			a.printUnsetHelp(a.stdout)
			return 0
		case tok == "--tool":
			if i+1 >= len(args) {
				fmt.Fprintln(a.stderr, "git-by unset: --tool requires a value")
				return 1
			}
			i++
			t := strings.TrimSpace(args[i])
			if t == "" {
				fmt.Fprintln(a.stderr, "git-by unset: --tool requires a non-empty value")
				return 1
			}
			tools = append(tools, t)
		case strings.HasPrefix(tok, "--tool="):
			t := strings.TrimSpace(strings.TrimPrefix(tok, "--tool="))
			if t == "" {
				fmt.Fprintln(a.stderr, "git-by unset: --tool requires a non-empty value")
				return 1
			}
			tools = append(tools, t)
		case tok == "--":
			pos = append(pos, args[i+1:]...)
			i = len(args)
		case strings.HasPrefix(tok, "-"):
			fmt.Fprintf(a.stderr, "git-by unset: unknown flag %q\n", tok)
			return 1
		default:
			pos = append(pos, tok)
		}
	}

	if len(pos) == 0 && len(tools) == 0 {
		fmt.Fprintln(a.stderr, "git-by unset: expected <role|harness|tools> or --tool <name>")
		a.printUnsetHelp(a.stderr)
		return 1
	}

	var (
		target  string
		toolArg string
	)
	switch len(pos) {
	case 0:
		toolArg = strings.Join(tools, ",")
	case 1:
		target = pos[0]
		if len(tools) > 0 {
			toolArg = strings.Join(tools, ",")
		}
	case 2:
		if len(tools) > 0 || (!strings.EqualFold(pos[0], "tool") && !strings.EqualFold(pos[0], "tools")) {
			fmt.Fprintf(a.stderr, "git-by unset: unexpected arguments %v\n", pos)
			a.printUnsetHelp(a.stderr)
			return 1
		}
		target = pos[0]
		toolArg = pos[1]
	default:
		fmt.Fprintf(a.stderr, "git-by unset: too many arguments\n")
		a.printUnsetHelp(a.stderr)
		return 1
	}

	repo, err := a.discoverRepo()
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by unset: %v\n", err)
		return 1
	}

	sessionPath, err := repo.SessionPath()
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by unset: %v\n", err)
		return 1
	}

	meta, exists, err := session.Load(sessionPath)
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by unset: failed to load session: %v\n", err)
		return 1
	}

	// Validate target/tool even if by-session.json does not exist yet.
	changed, err := session.UnsetRole(&meta, target, toolArg)
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by unset: %v\n", err)
		return 1
	}

	p := ansiPalette{enabled: a.useColor(false)}
	if !exists {
		fmt.Fprintf(a.stdout, "%s No active git-by session; nothing to unset.\n", p.dim("•"))
		return 0
	}

	if meta.IsEmpty() {
		if err := session.Clear(sessionPath); err != nil {
			fmt.Fprintf(a.stderr, "git-by unset: failed to clear empty session: %v\n", err)
			return 1
		}
		fmt.Fprintf(a.stdout, "%s Unset %s (session cleared).\n", p.boldGreen("✓"), describeUnsetTarget(target, toolArg))
		return 0
	}

	if changed {
		if err := session.Save(sessionPath, meta); err != nil {
			fmt.Fprintf(a.stderr, "git-by unset: failed to save session: %v\n", err)
			return 1
		}
		fmt.Fprintf(a.stdout, "%s Unset %s.\n", p.boldGreen("✓"), describeUnsetTarget(target, toolArg))
		return 0
	}

	fmt.Fprintf(a.stdout, "%s %s was not set in current session.\n", p.dim("•"), describeUnsetTarget(target, toolArg))
	return 0
}

func describeUnsetTarget(target, toolArg string) string {
	if toolArg != "" && (target == "" || strings.EqualFold(target, "tool") || strings.EqualFold(target, "tools")) {
		return "tool " + toolArg
	}
	return target
}

func (a *App) cmdClear(args []string) int {
	for _, tok := range args {
		switch tok {
		case "-h", "--help":
			a.printClearHelp(a.stdout)
			return 0
		default:
			fmt.Fprintf(a.stderr, "git-by clear: unexpected argument %q\n", tok)
			return 1
		}
	}

	repo, err := a.discoverRepo()
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by clear: %v\n", err)
		return 1
	}

	sessionPath, err := repo.SessionPath()
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by clear: %v\n", err)
		return 1
	}

	if err := session.Clear(sessionPath); err != nil {
		fmt.Fprintf(a.stderr, "git-by clear: %v\n", err)
		return 1
	}

	p := ansiPalette{enabled: a.useColor(false)}
	fmt.Fprintf(a.stdout, "%s Cleared staged git-by session.\n", p.boldGreen("✓"))
	return 0
}
