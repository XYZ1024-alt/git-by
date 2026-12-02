package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/XYZ1024-alt/git-by/internal/setup"
)

func (a *App) cmdCompletion(args []string) int {
	var pos []string
	for _, tok := range args {
		switch tok {
		case "-h", "--help":
			a.printCompletionHelp(a.stdout)
			return 0
		default:
			if strings.HasPrefix(tok, "-") {
				fmt.Fprintf(a.stderr, "git-by completion: unknown flag %q\n", tok)
				return 1
			}
			pos = append(pos, tok)
		}
	}

	if len(pos) != 1 {
		fmt.Fprintln(a.stderr, "git-by completion: expected <bash|zsh|fish|powershell>")
		a.printCompletionHelp(a.stderr)
		return 1
	}

	shell := strings.ToLower(strings.TrimSpace(pos[0]))
	agents := setup.SupportedAgentIDs()

	switch shell {
	case "bash":
		fmt.Fprint(a.stdout, renderBashCompletion(agents))
	case "zsh":
		fmt.Fprint(a.stdout, renderZshCompletion(agents))
	case "fish":
		fmt.Fprint(a.stdout, renderFishCompletion(agents))
	case "powershell", "pwsh":
		fmt.Fprint(a.stdout, renderPowerShellCompletion(agents))
	default:
		fmt.Fprintf(a.stderr, "git-by completion: unsupported shell %q (expected bash, zsh, fish, or powershell)\n", pos[0])
		return 1
	}
	return 0
}

const (
	completionSubcommands = "set unset status clear commit blame log check doctor stats setup hook harness-hook completion init-skill prompt version help"
	completionRoles       = "orchestrator orch planner plan implementer impl code reviewer rev committer commit"
	completionUnsetTarget = "orchestrator orch planner plan implementer impl code reviewer rev committer commit harness tools tool"
	completionThemes      = "auto dark light"
	completionStatsFormat = "terminal json md"
	completionTrendGran   = "week month"
	completionBadgeStyle  = "card shields"
	completionHookHarness = "claude cursor gemini windsurf codex opencode pi generic"
	completionShells      = "bash zsh fish powershell"
)

func renderBashCompletion(agents []string) string {
	agentList := strings.Join(agents, " ")
	return fmt.Sprintf(`# bash completion for git-by / git by
_git_by() {
    local cur prev subcmd
    cur="${COMP_WORDS[COMP_CWORD]}"
    prev=""
    if [ "${COMP_CWORD}" -gt 0 ]; then
        prev="${COMP_WORDS[COMP_CWORD-1]}"
    fi

    local sub_idx=1
    if [ "${COMP_WORDS[0]}" = "git" ]; then
        if [ "${COMP_CWORD}" -eq 1 ]; then
            return 0
        fi
        sub_idx=2
    fi

    if [ "${COMP_CWORD}" -eq "${sub_idx}" ]; then
        COMPREPLY=($(compgen -W "%s" -- "${cur}"))
        return 0
    fi

    subcmd="${COMP_WORDS[${sub_idx}]}"
    case "${subcmd}" in
        set)
            case "${prev}" in
                --harness|--tool)
                    return 0
                    ;;
            esac
            if [[ "${cur}" == -* ]]; then
                COMPREPLY=($(compgen -W "--harness --tool --replace -h --help" -- "${cur}"))
            elif [ "${COMP_CWORD}" -eq "$((sub_idx + 1))" ]; then
                COMPREPLY=($(compgen -W "%s" -- "${cur}"))
            fi
            ;;
        unset)
            if [[ "${cur}" == -* ]]; then
                COMPREPLY=($(compgen -W "--tool -h --help" -- "${cur}"))
            elif [ "${COMP_CWORD}" -eq "$((sub_idx + 1))" ]; then
                COMPREPLY=($(compgen -W "%s" -- "${cur}"))
            fi
            ;;
        status)
            COMPREPLY=($(compgen -W "--no-color -h --help" -- "${cur}"))
            ;;
        clear|init-skill|prompt|version)
            COMPREPLY=($(compgen -W "-h --help" -- "${cur}"))
            ;;
        commit)
            if [[ "${cur}" == -* ]]; then
                COMPREPLY=($(compgen -W "--orch --orchestrator --plan --planner --impl --implementer --rev --reviewer --committer --harness --tool --trailers-only --clear-trailers -m --message --amend --no-edit --author --no-verify -S -h --help" -- "${cur}"))
            fi
            ;;
        blame)
            if [[ "${cur}" == -* ]]; then
                COMPREPLY=($(compgen -W "-L -w -M -C --first-parent --root --json --no-color -h --help" -- "${cur}"))
            fi
            ;;
        log)
            if [[ "${cur}" == -* ]]; then
                COMPREPLY=($(compgen -W "--impl --plan --orch --rev --committer --harness --tool --ai --human --no-color -n --max-count --oneline --format --pretty --stat -p --since --until --author --no-merges --reverse -h --help" -- "${cur}"))
            fi
            ;;
        check)
            if [[ "${cur}" == -* ]]; then
                COMPREPLY=($(compgen -W "--strict --require-provenance --require-trailers --require-trailers-on-ai --require-harness --require-reviewer --allow-provider --allow-model --allow-harness --require-tool --no-merges --json --no-color -h --help" -- "${cur}"))
            fi
            ;;
        doctor)
            COMPREPLY=($(compgen -W "--json --no-color --strict -h --help" -- "${cur}"))
            ;;
        stats)
            case "${prev}" in
                --theme)
                    COMPREPLY=($(compgen -W "%s" -- "${cur}"))
                    return 0
                    ;;
                --format)
                    COMPREPLY=($(compgen -W "%s" -- "${cur}"))
                    return 0
                    ;;
                --trend|--trends)
                    COMPREPLY=($(compgen -W "%s" -- "${cur}"))
                    return 0
                    ;;
                --badge-style)
                    COMPREPLY=($(compgen -W "%s" -- "${cur}"))
                    return 0
                    ;;
            esac
            if [[ "${cur}" == -* ]]; then
                COMPREPLY=($(compgen -W "--since --until --path --author --trend --trends --repo --repos --normalize --format --json --badge --badge-style --shields --theme --top --no-color -h --help" -- "${cur}"))
            fi
            ;;
        setup)
            case "${prev}" in
                --agent)
                    COMPREPLY=($(compgen -W "%s" -- "${cur}"))
                    return 0
                    ;;
            esac
            if [[ "${cur}" == -* ]]; then
                COMPREPLY=($(compgen -W "--global --project --agent --with-hooks --native-hooks -y --yes --uninstall --remove --dry-run --no-color -h --help" -- "${cur}"))
            fi
            ;;
        hook)
            if [[ "${cur}" == -* ]]; then
                COMPREPLY=($(compgen -W "--global --bin -h --help" -- "${cur}"))
            elif [ "${COMP_CWORD}" -eq "$((sub_idx + 1))" ]; then
                COMPREPLY=($(compgen -W "install uninstall -h --help" -- "${cur}"))
            fi
            ;;
        harness-hook)
            if [[ "${cur}" == -* ]]; then
                COMPREPLY=($(compgen -W "-h --help" -- "${cur}"))
            elif [ "${COMP_CWORD}" -eq "$((sub_idx + 1))" ]; then
                COMPREPLY=($(compgen -W "%s" -- "${cur}"))
            fi
            ;;
        completion)
            if [[ "${cur}" == -* ]]; then
                COMPREPLY=($(compgen -W "-h --help" -- "${cur}"))
            else
                COMPREPLY=($(compgen -W "%s" -- "${cur}"))
            fi
            ;;
        help)
            COMPREPLY=($(compgen -W "%s" -- "${cur}"))
            ;;
    esac
    return 0
}

complete -o default -F _git_by git-by
`, completionSubcommands, completionRoles, completionUnsetTarget, completionThemes, completionStatsFormat, completionTrendGran, completionBadgeStyle, agentList, completionHookHarness, completionShells, completionSubcommands)
}

func renderZshCompletion(agents []string) string {
	agentList := strings.Join(agents, " ")
	return fmt.Sprintf(`#compdef git-by

_git-by() {
    local -a subcommands roles unset_targets agents shells themes stats_formats trend_grans badge_styles harnesses
    subcommands=(
        'set:Stage AI model provenance for the current worktree'
        'unset:Remove a staged role, harness, or tool from session'
        'status:Preview staged roles, Git identity, and Trailers'
        'clear:Clear staged AI provenance for the current worktree'
        'commit:Commit with AI Author & Trailers'
        'blame:Annotate file lines with human vs AI ownership'
        'log:Filter commit history by AI provenance'
        'check:Validate commit provenance compliance'
        'doctor:Diagnose git-by PATH, hooks, rules, and session health'
        'stats:Analyze Human vs AI provenance and generate SVG badges'
        'setup:Configure AI coding agent provenance rules'
        'hook:Manage prepare-commit-msg and post-commit hooks'
        'harness-hook:Deterministic runtime pre-commit hook for AI harnesses'
        'completion:Generate shell completion script'
        'init-skill:Output Markdown rules for AI coding agents'
        'prompt:Alias for init-skill'
        'version:Print git-by version'
        'help:Show help for any command'
    )
    roles=(%s)
    unset_targets=(%s)
    agents=(%s)
    shells=(%s)
    themes=(%s)
    stats_formats=(%s)
    trend_grans=(%s)
    badge_styles=(%s)
    harnesses=(%s)

    if (( CURRENT == 2 )); then
        _describe -t subcommands 'git-by command' subcommands
        return 0
    fi

    local subcmd="${words[2]}"
    case "${subcmd}" in
        set)
            _arguments \
                '1:role:('"${(j: :)roles}"')' \
                '2:model: ' \
                '--harness[Record agent harness]:harness: ' \
                '--tool[Record external tool]:tool: ' \
                '--replace[Replace existing implementers/tools]' \
                '(-h --help)'{-h,--help}'[Show help]'
            ;;
        unset)
            _arguments \
                '1:target:('"${(j: :)unset_targets}"')' \
                '*--tool[Remove specific tool]:tool: ' \
                '(-h --help)'{-h,--help}'[Show help]'
            ;;
        status)
            _arguments '--no-color[Disable ANSI colors]' '(-h --help)'{-h,--help}'[Show help]'
            ;;
        clear|init-skill|prompt|version)
            _arguments '(-h --help)'{-h,--help}'[Show help]'
            ;;
        commit)
            _arguments \
                '--orch[Override orchestrator model]:model: ' \
                '--orchestrator[Override orchestrator model]:model: ' \
                '--plan[Override planner model]:model: ' \
                '--planner[Override planner model]:model: ' \
                '*--impl[Override implementer model]:model: ' \
                '*--implementer[Override implementer model]:model: ' \
                '--rev[Override reviewer model]:model: ' \
                '--reviewer[Override reviewer model]:model: ' \
                '--committer[Override committer model]:model: ' \
                '--harness[Override harness]:harness: ' \
                '*--tool[Append tool]:tool: ' \
                '--trailers-only[Keep original Git Author untouched]' \
                '--clear-trailers[Strip managed AI trailers and author attribution]' \
                '(-h --help)'{-h,--help}'[Show help]' \
                '*:git args:_files'
            ;;
        blame)
            _arguments \
                '*-L[Line range spec]:range: ' \
                '-w[Ignore whitespace]' \
                '-M[Detect moved lines]' \
                '-C[Detect copied lines]' \
                '--first-parent[Follow only first parent]' \
                '--root[Do not treat root commits as boundaries]' \
                '--json[Output JSON]' \
                '--no-color[Disable ANSI colors]' \
                '(-h --help)'{-h,--help}'[Show help]' \
                '*:file:_files'
            ;;
        log)
            _arguments \
                '*--impl[Filter by implementer]:model: ' \
                '*--plan[Filter by planner]:model: ' \
                '*--orch[Filter by orchestrator]:model: ' \
                '*--rev[Filter by reviewer]:model: ' \
                '*--committer[Filter by committer]:model: ' \
                '*--harness[Filter by harness]:harness: ' \
                '*--tool[Filter by tool]:tool: ' \
                '--ai[Only AI commits]' \
                '--human[Only human commits]' \
                '--no-color[Disable ANSI colors]' \
                '-n[Limit commit count]:count: ' \
                '--max-count[Limit commit count]:count: ' \
                '--oneline[One line per commit]' \
                '--format[Pretty format]:format: ' \
                '--pretty[Pretty format]:format: ' \
                '--stat[Show diffstat]' \
                '-p[Show patch]' \
                '--since[Since date]:date: ' \
                '--until[Until date]:date: ' \
                '--author[Filter by author]:author: ' \
                '--no-merges[Skip merge commits]' \
                '--reverse[Reverse order]' \
                '(-h --help)'{-h,--help}'[Show help]' \
                '*:git args:_files'
            ;;
        check)
            _arguments \
                '--strict[Require trailers on AI commits and X-Agent-Harness]' \
                '--require-provenance[Require AI provenance on every commit]' \
                '--require-trailers[Require trailers on AI commits]' \
                '--require-trailers-on-ai[Require trailers on AI commits]' \
                '--require-harness[Require harness on AI commits]' \
                '--require-reviewer[Require reviewer on AI commits]' \
                '*--allow-provider[Allowed provider]:provider: ' \
                '*--allow-model[Allowed model]:model: ' \
                '*--allow-harness[Allowed harness]:harness: ' \
                '*--require-tool[Required tool]:tool: ' \
                '--no-merges[Skip merge commits]' \
                '--json[Output JSON]' \
                '--no-color[Disable ANSI colors]' \
                '(-h --help)'{-h,--help}'[Show help]' \
                '1:range: '
            ;;
        doctor)
            _arguments \
                '--json[Output JSON]' \
                '--no-color[Disable ANSI colors]' \
                '--strict[Exit non-zero on warnings]' \
                '(-h --help)'{-h,--help}'[Show help]'
            ;;
        stats)
            _arguments \
                '--since[Analyze commits since]:date: ' \
                '--until[Analyze commits until]:date: ' \
                '*--path[Scope commits and LOC to path]:dir:_files -/' \
                '--author[Filter commits by author]:author: ' \
                '(--trend --trends)'{--trend,--trends}'[Compute AI provenance ratio trends]:granularity:('"${(j: :)trend_grans}"')' \
                '*--repo[Include repository directory]:dir:_files -/' \
                '--repos[Aggregate comma-separated repositories]:dirs: ' \
                '--normalize[Canonicalize model prefixes and harness versions]' \
                '--format[Output format]:format:('"${(j: :)stats_formats}"')' \
                '--json[Output JSON]' \
                '--badge[Write SVG badge]:file:_files' \
                '--badge-style[SVG badge style]:style:('"${(j: :)badge_styles}"')' \
                '--shields[Write compact Shields.io SVG badge]:file:_files' \
                '--theme[SVG badge theme]:theme:('"${(j: :)themes}"')' \
                '--top[Top N models]:count: ' \
                '--no-color[Disable ANSI colors]' \
                '(-h --help)'{-h,--help}'[Show help]' \
                '*:rev-range: '
            ;;
        setup)
            _arguments \
                '--global[Configure global agent rules]' \
                '--project[Configure project agent rules]' \
                '*--agent[Target agent ID]:agent:('"${(j: :)agents}"')' \
                '(--with-hooks --native-hooks)'{--with-hooks,--native-hooks}'[Install/remove deterministic native harness hooks and extensions]' \
                '(-y --yes)'{-y,--yes}'[Skip interactive picker]' \
                '(--uninstall --remove)'{--uninstall,--remove}'[Remove managed rules]' \
                '--dry-run[Preview changes]' \
                '--no-color[Disable ANSI colors]' \
                '(-h --help)'{-h,--help}'[Show help]'
            ;;
        hook)
            _arguments \
                '1:action:(install uninstall)' \
                '--global[Configure global hooks]' \
                '--bin[Binary path]:bin:_files' \
                '(-h --help)'{-h,--help}'[Show help]'
            ;;
        harness-hook)
            _arguments \
                '1:harness:('"${(j: :)harnesses}"')' \
                '(-h --help)'{-h,--help}'[Show help]'
            ;;
        completion)
            _arguments \
                '1:shell:('"${(j: :)shells}"')' \
                '(-h --help)'{-h,--help}'[Show help]'
            ;;
        help)
            _describe -t subcommands 'git-by command' subcommands
            ;;
    esac
}

if [ "$funcstack[1]" = "_git-by" ]; then
    _git-by "$@"
else
    compdef _git-by git-by
fi
`, completionRoles, completionUnsetTarget, agentList, completionShells, completionThemes, completionStatsFormat, completionTrendGran, completionBadgeStyle, completionHookHarness)
}

func renderFishCompletion(agents []string) string {
	var sb strings.Builder
	sb.WriteString("# fish completion for git-by / git by\n")

	subDescs := [][2]string{
		{"set", "Stage AI model provenance for the current worktree"},
		{"unset", "Remove a staged role, harness, or tool from session"},
		{"status", "Preview staged roles, Git identity, and Trailers"},
		{"clear", "Clear staged AI provenance for the current worktree"},
		{"commit", "Commit with AI Author & Trailers"},
		{"blame", "Annotate file lines with human vs AI ownership"},
		{"log", "Filter commit history by AI provenance"},
		{"check", "Validate commit provenance compliance"},
		{"doctor", "Diagnose git-by PATH, hooks, rules, and session health"},
		{"stats", "Analyze Human vs AI provenance and generate SVG badges"},
		{"setup", "Configure AI coding agent provenance rules"},
		{"hook", "Manage prepare-commit-msg and post-commit hooks"},
		{"harness-hook", "Deterministic runtime pre-commit hook for AI harnesses"},
		{"completion", "Generate shell completion script"},
		{"init-skill", "Output Markdown rules for AI coding agents"},
		{"prompt", "Alias for init-skill"},
		{"version", "Print git-by version"},
		{"help", "Show help for any command"},
	}

	sb.WriteString("complete -c git-by -f\n")
	for _, sd := range subDescs {
		fmt.Fprintf(&sb, "complete -c git-by -n '__fish_use_subcommand' -a %q -d %q\n", sd[0], sd[1])
		fmt.Fprintf(&sb, "complete -c git -n '__fish_git_using_command by; and not __fish_seen_subcommand_from %s' -a %q -d %q\n", completionSubcommands, sd[0], sd[1])
	}

	writeFlag := func(sub, long, short, desc, extra string) {
		var flags string
		if long != "" {
			flags += " -l " + long
		}
		if short != "" {
			flags += " -s " + short
		}
		if extra != "" {
			flags += " " + extra
		}
		fmt.Fprintf(&sb, "complete -c git-by -n '__fish_seen_subcommand_from %s'%s -d %q\n", sub, flags, desc)
		fmt.Fprintf(&sb, "complete -c git -n '__fish_git_using_command by; and __fish_seen_subcommand_from %s'%s -d %q\n", sub, flags, desc)
	}
	writeSubArg := func(sub, extra string) {
		fmt.Fprintf(&sb, "complete -c git-by -n '__fish_seen_subcommand_from %s' %s\n", sub, extra)
		fmt.Fprintf(&sb, "complete -c git -n '__fish_git_using_command by; and __fish_seen_subcommand_from %s' %s\n", sub, extra)
	}

	// set
	for _, role := range strings.Fields(completionRoles) {
		writeSubArg("set", fmt.Sprintf("-a %q -d 'Provenance role'", role))
	}
	writeFlag("set", "harness", "", "Record agent harness", "-r")
	writeFlag("set", "tool", "", "Record external tool", "-r")
	writeFlag("set", "replace", "", "Replace existing implementers/tools", "")
	writeFlag("set", "help", "h", "Show help", "")

	// unset
	for _, tgt := range strings.Fields(completionUnsetTarget) {
		writeSubArg("unset", fmt.Sprintf("-a %q -d 'Unset target'", tgt))
	}
	writeFlag("unset", "tool", "", "Remove specific tool", "-r")
	writeFlag("unset", "help", "h", "Show help", "")

	// status, clear, init-skill, prompt, version
	writeFlag("status", "no-color", "", "Disable ANSI colors", "")
	writeFlag("status", "help", "h", "Show help", "")
	for _, s := range []string{"clear", "init-skill", "prompt", "version"} {
		writeFlag(s, "help", "h", "Show help", "")
	}

	// commit
	for _, fl := range []string{"orch", "orchestrator", "plan", "planner", "impl", "implementer", "rev", "reviewer", "committer", "harness", "tool"} {
		writeFlag("commit", fl, "", "Provenance override", "-r")
	}
	writeFlag("commit", "trailers-only", "", "Keep original Git Author untouched", "")
	writeFlag("commit", "clear-trailers", "", "Strip managed AI trailers and author attribution", "")
	writeFlag("commit", "help", "h", "Show help", "")

	// blame (enable file completion)
	writeSubArg("blame", "-F")
	writeFlag("blame", "", "L", "Line range specification", "-r")
	writeFlag("blame", "", "w", "Ignore whitespace", "")
	writeFlag("blame", "", "M", "Detect moved lines", "")
	writeFlag("blame", "", "C", "Detect copied lines", "")
	writeFlag("blame", "first-parent", "", "Follow only first parent", "")
	writeFlag("blame", "root", "", "Do not treat root commits as boundaries", "")
	writeFlag("blame", "json", "", "Output JSON report", "")
	writeFlag("blame", "no-color", "", "Disable ANSI colors", "")
	writeFlag("blame", "help", "h", "Show help", "")

	// log
	for _, fl := range []string{"impl", "plan", "orch", "rev", "committer", "harness", "tool"} {
		writeFlag("log", fl, "", "Filter by provenance", "-r")
	}
	writeFlag("log", "ai", "", "Show only AI-attributed commits", "")
	writeFlag("log", "human", "", "Show only human commits", "")
	writeFlag("log", "no-color", "", "Disable ANSI colors", "")
	writeFlag("log", "max-count", "n", "Limit number of commits", "-r")
	writeFlag("log", "oneline", "", "One line per commit", "")
	writeFlag("log", "format", "", "Pretty format", "-r")
	writeFlag("log", "pretty", "", "Pretty format", "-r")
	writeFlag("log", "stat", "", "Show diffstat", "")
	writeFlag("log", "", "p", "Show patch", "")
	writeFlag("log", "since", "", "Since date", "-r")
	writeFlag("log", "until", "", "Until date", "-r")
	writeFlag("log", "author", "", "Filter by author", "-r")
	writeFlag("log", "no-merges", "", "Skip merge commits", "")
	writeFlag("log", "reverse", "", "Reverse commit order", "")
	writeFlag("log", "help", "h", "Show help", "")

	// check
	writeFlag("check", "strict", "", "Require trailers on AI commits and harness", "")
	writeFlag("check", "require-provenance", "", "Require AI provenance on every commit", "")
	writeFlag("check", "require-trailers", "", "Require trailers on AI commits", "")
	writeFlag("check", "require-trailers-on-ai", "", "Require trailers on AI commits", "")
	writeFlag("check", "require-harness", "", "Require harness on AI commits", "")
	writeFlag("check", "require-reviewer", "", "Require reviewer on AI commits", "")
	writeFlag("check", "allow-provider", "", "Allowed provider", "-r")
	writeFlag("check", "allow-model", "", "Allowed model", "-r")
	writeFlag("check", "allow-harness", "", "Allowed harness", "-r")
	writeFlag("check", "require-tool", "", "Required verification tool", "-r")
	writeFlag("check", "no-merges", "", "Skip merge commits", "")
	writeFlag("check", "json", "", "Output JSON report", "")
	writeFlag("check", "no-color", "", "Disable ANSI colors", "")
	writeFlag("check", "help", "h", "Show help", "")

	// doctor
	writeFlag("doctor", "json", "", "Output JSON report", "")
	writeFlag("doctor", "no-color", "", "Disable ANSI colors", "")
	writeFlag("doctor", "strict", "", "Exit non-zero on warnings", "")
	writeFlag("doctor", "help", "h", "Show help", "")

	// stats
	writeFlag("stats", "since", "", "Analyze commits since date", "-r")
	writeFlag("stats", "until", "", "Analyze commits until date", "-r")
	writeFlag("stats", "path", "", "Scope commits and LOC to path", "-r -F")
	writeFlag("stats", "author", "", "Filter commits by author", "-r")
	writeFlag("stats", "trend", "", "Compute AI provenance ratio trends", "-r -a '"+completionTrendGran+"'")
	writeFlag("stats", "trends", "", "Alias for --trend", "-r -a '"+completionTrendGran+"'")
	writeFlag("stats", "repo", "", "Include repository directory", "-r -F")
	writeFlag("stats", "repos", "", "Aggregate comma-separated repositories", "-r")
	writeFlag("stats", "normalize", "", "Canonicalize model prefixes and harness versions", "")
	writeFlag("stats", "format", "", "Output format", "-r -a '"+completionStatsFormat+"'")
	writeFlag("stats", "json", "", "Output JSON report", "")
	writeFlag("stats", "badge", "", "Write SVG badge", "-r -F")
	writeFlag("stats", "badge-style", "", "SVG badge style", "-r -a '"+completionBadgeStyle+"'")
	writeFlag("stats", "shields", "", "Write compact Shields.io SVG badge", "-r -F")
	writeFlag("stats", "theme", "", "SVG badge theme", "-r -a '"+completionThemes+"'")
	writeFlag("stats", "top", "", "Top N models", "-r")
	writeFlag("stats", "no-color", "", "Disable ANSI colors", "")
	writeFlag("stats", "help", "h", "Show help", "")

	// setup
	writeFlag("setup", "global", "", "Configure global agent rules", "")
	writeFlag("setup", "project", "", "Configure project agent rules", "")
	writeFlag("setup", "agent", "", "Target agent ID", "-r -a '"+strings.Join(agents, " ")+"'")
	writeFlag("setup", "with-hooks", "", "Install/remove deterministic native harness hooks", "")
	writeFlag("setup", "native-hooks", "", "Alias for --with-hooks", "")
	writeFlag("setup", "yes", "y", "Skip interactive picker", "")
	writeFlag("setup", "uninstall", "", "Remove managed rules", "")
	writeFlag("setup", "remove", "", "Alias for --uninstall", "")
	writeFlag("setup", "dry-run", "", "Preview changes", "")
	writeFlag("setup", "no-color", "", "Disable ANSI colors", "")
	writeFlag("setup", "help", "h", "Show help", "")

	// hook
	writeSubArg("hook", "-a 'install uninstall' -d 'Hook action'")
	writeFlag("hook", "global", "", "Configure global hooks", "")
	writeFlag("hook", "bin", "", "Binary command path", "-r")
	writeFlag("hook", "help", "h", "Show help", "")

	// harness-hook
	writeSubArg("harness-hook", fmt.Sprintf("-a '%s' -d 'Harness name'", completionHookHarness))
	writeFlag("harness-hook", "help", "h", "Show help", "")

	// completion
	writeSubArg("completion", fmt.Sprintf("-a '%s' -d 'Target shell'", completionShells))
	writeFlag("completion", "help", "h", "Show help", "")

	// help
	writeSubArg("help", fmt.Sprintf("-a '%s' -d 'Subcommand'", completionSubcommands))
	return sb.String()
}

func renderPowerShellCompletion(agents []string) string {
	quoted := func(items []string) string {
		parts := make([]string, len(items))
		for i, item := range items {
			parts[i] = "'" + strings.ReplaceAll(item, "'", "''") + "'"
		}
		return strings.Join(parts, ", ")
	}

	subcommands := strings.Fields(completionSubcommands)
	roles := strings.Fields(completionRoles)
	unsetTargets := strings.Fields(completionUnsetTarget)
	shells := strings.Fields(completionShells)
	themes := strings.Fields(completionThemes)
	statsFormats := strings.Fields(completionStatsFormat)
	trendGrans := strings.Fields(completionTrendGran)
	badgeStyles := strings.Fields(completionBadgeStyle)
	hookHarnesses := strings.Fields(completionHookHarness)

	return fmt.Sprintf(`# PowerShell completion for git-by / git by
Register-ArgumentCompleter -Native -CommandName @('git-by', 'git') -ScriptBlock {
    param($wordToComplete, $commandAst, $cursorPosition)

    $tokens = @($commandAst.CommandElements | ForEach-Object { $_.Extent.Text })
    if ($tokens.Count -eq 0) { return }

    $offset = 1
    if ($tokens[0] -eq 'git') {
        if ($tokens.Count -lt 2 -or $tokens[1] -ne 'by') {
            return
        }
        $offset = 2
    }

    $subcommands = @(%s)
    $roles = @(%s)
    $unsetTargets = @(%s)
    $agents = @(%s)
    $shells = @(%s)
    $themes = @(%s)
    $statsFormats = @(%s)
    $trendGrans = @(%s)
    $badgeStyles = @(%s)
    $hookHarnesses = @(%s)

    $trailingSpace = $commandAst.Extent.Text.Length -lt $cursorPosition
    $argCount = $tokens.Count - $offset
    if ($trailingSpace) { $argCount++ }

    if ($argCount -le 1) {
        $subcommands | Where-Object { $_ -like "$wordToComplete*" } | ForEach-Object {
            [System.Management.Automation.CompletionResult]::new($_, $_, 'ParameterValue', $_)
        }
        return
    }

    $sub = $tokens[$offset]
    $prev = ''
    if ($tokens.Count -ge 2) {
        if ($trailingSpace) {
            $prev = $tokens[$tokens.Count - 1]
        } else {
            $prev = $tokens[$tokens.Count - 2]
        }
    }

    $candidates = @()
    switch ($sub) {
        'set' {
            if ($argCount -eq 2 -and -not $wordToComplete.StartsWith('-')) {
                $candidates = $roles
            } else {
                $candidates = @('--harness', '--tool', '--replace', '-h', '--help')
            }
        }
        'unset' {
            if ($wordToComplete.StartsWith('-')) {
                $candidates = @('--tool', '-h', '--help')
            } else {
                $candidates = $unsetTargets
            }
        }
        'status' {
            $candidates = @('--no-color', '-h', '--help')
        }
        { $_ -in @('clear', 'init-skill', 'prompt', 'version') } {
            $candidates = @('-h', '--help')
        }
        'commit' {
            $candidates = @('--orch', '--orchestrator', '--plan', '--planner', '--impl', '--implementer', '--rev', '--reviewer', '--committer', '--harness', '--tool', '--trailers-only', '--clear-trailers', '-m', '--message', '--amend', '--no-edit', '--author', '--no-verify', '-S', '-h', '--help')
        }
        'blame' {
            $candidates = @('-L', '-w', '-M', '-C', '--first-parent', '--root', '--json', '--no-color', '-h', '--help')
        }
        'log' {
            $candidates = @('--impl', '--plan', '--orch', '--rev', '--committer', '--harness', '--tool', '--ai', '--human', '--no-color', '-n', '--max-count', '--oneline', '--format', '--pretty', '--stat', '-p', '--since', '--until', '--author', '--no-merges', '--reverse', '-h', '--help')
        }
        'check' {
            $candidates = @('--strict', '--require-provenance', '--require-trailers', '--require-trailers-on-ai', '--require-harness', '--require-reviewer', '--allow-provider', '--allow-model', '--allow-harness', '--require-tool', '--no-merges', '--json', '--no-color', '-h', '--help')
        }
        'doctor' {
            $candidates = @('--json', '--no-color', '--strict', '-h', '--help')
        }
        'stats' {
            switch ($prev) {
                '--theme' { $candidates = $themes }
                '--format' { $candidates = $statsFormats }
                { $_ -in @('--trend', '--trends') } { $candidates = $trendGrans }
                '--badge-style' { $candidates = $badgeStyles }
                default {
                    $candidates = @('--since', '--until', '--path', '--author', '--trend', '--trends', '--repo', '--repos', '--normalize', '--format', '--json', '--badge', '--badge-style', '--shields', '--theme', '--top', '--no-color', '-h', '--help')
                }
            }
        }
        'setup' {
            if ($prev -eq '--agent') {
                $candidates = $agents
            } else {
                $candidates = @('--global', '--project', '--agent', '--with-hooks', '--native-hooks', '-y', '--yes', '--uninstall', '--remove', '--dry-run', '--no-color', '-h', '--help')
            }
        }
        'hook' {
            if ($wordToComplete.StartsWith('-')) {
                $candidates = @('--global', '--bin', '-h', '--help')
            } else {
                $candidates = @('install', 'uninstall', '--global', '--bin', '-h', '--help')
            }
        }
        'harness-hook' {
            if ($wordToComplete.StartsWith('-')) {
                $candidates = @('-h', '--help')
            } else {
                $candidates = $hookHarnesses
            }
        }
        'completion' {
            if ($wordToComplete.StartsWith('-')) {
                $candidates = @('-h', '--help')
            } else {
                $candidates = $shells
            }
        }
        'help' {
            $candidates = $subcommands
        }
    }

    $candidates | Where-Object { $_ -like "$wordToComplete*" } | ForEach-Object {
        [System.Management.Automation.CompletionResult]::new($_, $_, 'ParameterValue', $_)
    }
}
`, quoted(subcommands), quoted(roles), quoted(unsetTargets), quoted(agents), quoted(shells), quoted(themes), quoted(statsFormats), quoted(trendGrans), quoted(badgeStyles), quoted(hookHarnesses))
}

func (a *App) printCompletionHelp(w io.Writer) {
	fmt.Fprint(w, `Usage:
  git by completion <bash|zsh|fish|powershell>

Generates shell completion scripts for git-by and 'git by'.

Examples:
  git by completion bash > ~/.local/share/bash-completion/completions/git-by
  git by completion zsh > "${fpath[1]}/_git-by"
  git by completion fish > ~/.config/fish/completions/git-by.fish
  git by completion powershell | Out-String | Invoke-Expression
`)
}
