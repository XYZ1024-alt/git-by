package main

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/XYZ1024-alt/git-by/internal/git"
	"github.com/XYZ1024-alt/git-by/internal/provenance"
	"github.com/XYZ1024-alt/git-by/internal/session"
	"github.com/XYZ1024-alt/git-by/internal/setup"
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
	modelArg := pos[1]

	repo, err := git.Discover(a.workDir)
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

	if err := session.ApplyRole(&meta, role, modelArg, harness, tools, replace); err != nil {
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

	repo, err := git.Discover(a.workDir)
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by status: %v\n", err)
		return 1
	}
	repo.LookupEnv = a.lookupEnv

	byAuthorVal, byAuthorSet, err := repo.ConfigBool("by.author")
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by status: %v\n", err)
		return 1
	}
	authorEnabled := true
	if byAuthorSet {
		authorEnabled = byAuthorVal
	}

	sessionPath, err := repo.SessionPath()
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by status: %v\n", err)
		return 1
	}

	fileMeta, exists, err := session.Load(sessionPath)
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by status: failed to load session: %v\n", err)
		return 1
	}

	envMeta := session.FromEnv(a.lookupEnv)
	meta := session.Merge(fileMeta, envMeta)

	ident, _ := repo.UserIdentity()
	committerName := ident.Name
	if cn, ok := a.lookupEnv("GIT_COMMITTER_NAME"); ok && strings.TrimSpace(cn) != "" {
		committerName = strings.TrimSpace(cn)
	}
	committerEmail := ident.Email
	if ce, ok := a.lookupEnv("GIT_COMMITTER_EMAIL"); ok && strings.TrimSpace(ce) != "" {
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
	case exists && !envMeta.IsEmpty():
		sourceDesc = fmt.Sprintf("%s + GIT_BY_* env", displaySessionPath)
	case exists:
		sourceDesc = fmt.Sprintf("%s (staged)", displaySessionPath)
	case !envMeta.IsEmpty():
		sourceDesc = "GIT_BY_* environment (stateless)"
	default:
		sourceDesc = fmt.Sprintf("%s (clean)", displaySessionPath)
	}
	fmt.Fprintf(a.stdout, "  %-15s %s\n\n", p.dim("Session"), sourceDesc)

	fmt.Fprintf(a.stdout, "  %s\n", p.bold("Staged Roles"))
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

	repo, err := git.Discover(a.workDir)
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by unset: %v\n", err)
		return 1
	}
	repo.LookupEnv = a.lookupEnv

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

	repo, err := git.Discover(a.workDir)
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

func (a *App) cmdHook(args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		a.printHookHelp(a.stdout)
		return 0
	}

	action := args[0]
	rest := args[1:]

	switch action {
	case "install", "uninstall":
		global := false
		binCmd := ""
		for i := 0; i < len(rest); i++ {
			tok := rest[i]
			switch {
			case tok == "-h" || tok == "--help":
				a.printHookHelp(a.stdout)
				return 0
			case tok == "--global":
				global = true
			case tok == "--bin":
				if i+1 >= len(rest) {
					fmt.Fprintf(a.stderr, "git-by hook %s: --bin requires a value\n", action)
					return 1
				}
				i++
				binCmd = strings.TrimSpace(rest[i])
			case strings.HasPrefix(tok, "--bin="):
				binCmd = strings.TrimSpace(strings.TrimPrefix(tok, "--bin="))
			default:
				fmt.Fprintf(a.stderr, "git-by hook %s: unknown argument %q\n", action, tok)
				return 1
			}
		}

		scope := git.HookScope{
			Global:    global,
			BinCmd:    binCmd,
			LookupEnv: a.lookupEnv,
		}
		if action == "install" {
			hooksDir, err := git.InstallHooks(a.workDir, scope)
			if err != nil {
				fmt.Fprintf(a.stderr, "git-by hook install: %v\n", err)
				return 1
			}
			fmt.Fprintf(a.stdout, "Installed git-by hooks in %s\n", hooksDir)
			return 0
		}
		hooksDir, err := git.UninstallHooks(a.workDir, scope)
		if err != nil {
			fmt.Fprintf(a.stderr, "git-by hook uninstall: %v\n", err)
			return 1
		}
		fmt.Fprintf(a.stdout, "Uninstalled git-by hooks from %s\n", hooksDir)
		return 0

	case "run":
		if len(rest) == 0 {
			fmt.Fprintln(a.stderr, "git-by hook run: missing hook name")
			return 1
		}
		return a.cmdHookRun(rest[0], rest[1:])

	default:
		fmt.Fprintf(a.stderr, "git-by hook: unknown subcommand %q\n", action)
		a.printHookHelp(a.stderr)
		return 1
	}
}

func (a *App) cmdHookRun(hookName string, hookArgs []string) int {
	if active, ok := a.lookupEnv("GIT_BY_ACTIVE"); ok && active == "1" {
		return 0
	}

	switch hookName {
	case "prepare-commit-msg":
		if len(hookArgs) < 1 || strings.TrimSpace(hookArgs[0]) == "" {
			return 0
		}
		msgFile := hookArgs[0]

		repo, err := git.Discover(a.workDir)
		if err != nil {
			fmt.Fprintf(a.stderr, "git-by hook prepare-commit-msg: %v\n", err)
			return 1
		}
		sessionPath, err := repo.SessionPath()
		if err != nil {
			fmt.Fprintf(a.stderr, "git-by hook prepare-commit-msg: %v\n", err)
			return 1
		}
		fileMeta, _, err := session.Load(sessionPath)
		if err != nil {
			fmt.Fprintf(a.stderr, "git-by hook prepare-commit-msg: %v\n", err)
			return 1
		}
		envMeta := session.FromEnv(a.lookupEnv)
		meta := session.Merge(fileMeta, envMeta)

		rawTrailers := meta.Trailers()
		if len(rawTrailers) == 0 {
			return 0
		}
		trailers := make([]string, 0, len(rawTrailers))
		for _, t := range rawTrailers {
			trailers = append(trailers, t.String())
		}
		if err := git.ApplyTrailersToFile(repo.WorkDir, msgFile, trailers); err != nil {
			fmt.Fprintf(a.stderr, "git-by hook prepare-commit-msg: %v\n", err)
			return 1
		}
		return 0

	case "post-commit":
		repo, err := git.Discover(a.workDir)
		if err != nil {
			return 0
		}
		sessionPath, err := repo.SessionPath()
		if err != nil {
			return 0
		}
		if err := session.Clear(sessionPath); err != nil {
			fmt.Fprintf(a.stderr, "git-by hook post-commit: warning: %v\n", err)
		}
		return 0

	default:
		return 0
	}
}

func (a *App) cmdInitSkill(args []string) int {
	for _, tok := range args {
		switch tok {
		case "-h", "--help":
			a.printInitSkillHelp(a.stdout)
			return 0
		default:
			fmt.Fprintf(a.stderr, "git-by init-skill: unexpected argument %q\n", tok)
			return 1
		}
	}

	fmt.Fprint(a.stdout, setup.RenderManagedBlock("")+"\n")
	return 0
}
