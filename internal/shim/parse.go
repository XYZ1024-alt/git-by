package shim

import "strings"

// Invocation captures the zero-IO parse of a top-level git invocation,
// preserving all global flags verbatim before the subcommand.
type Invocation struct {
	PrefixArgs          []string
	CDDirs              []string
	GitDir              string
	WorkTree            string
	ConfigOverrides     map[string]string
	Subcommand          string
	SubArgs             []string
	IsBuiltinNonCommit  bool
	TopLevelPassthrough bool
}

var builtinNonCommitCommands = map[string]struct{}{
	"status":             {},
	"diff":               {},
	"log":                {},
	"rev-parse":          {},
	"symbolic-ref":       {},
	"for-each-ref":       {},
	"show-ref":           {},
	"ls-files":           {},
	"ls-tree":            {},
	"ls-remote":          {},
	"cat-file":           {},
	"update-index":       {},
	"check-ignore":       {},
	"check-attr":         {},
	"add":                {},
	"reset":              {},
	"rm":                 {},
	"mv":                 {},
	"restore":            {},
	"switch":             {},
	"checkout":           {},
	"branch":             {},
	"tag":                {},
	"stash":              {},
	"fetch":              {},
	"pull":               {},
	"push":               {},
	"remote":             {},
	"submodule":          {},
	"worktree":           {},
	"clone":              {},
	"init":               {},
	"config":             {},
	"blame":              {},
	"grep":               {},
	"show":               {},
	"shortlog":           {},
	"describe":           {},
	"clean":              {},
	"gc":                 {},
	"fsck":               {},
	"reflog":             {},
	"rebase":             {},
	"merge":              {},
	"cherry-pick":        {},
	"revert":             {},
	"bisect":             {},
	"am":                 {},
	"apply":              {},
	"format-patch":       {},
	"notes":              {},
	"archive":            {},
	"bundle":             {},
	"daemon":             {},
	"credential":         {},
	"difftool":           {},
	"mergetool":          {},
	"maintenance":        {},
	"sparse-checkout":    {},
	"interpret-trailers": {},
	"var":                {},
	"version":            {},
	"help":               {},
}

var topLevelBoolFlags = map[string]struct{}{
	"--bare":               {},
	"--no-pager":           {},
	"-p":                   {},
	"--paginate":           {},
	"--no-replace-objects": {},
	"--literal-pathspecs":  {},
	"--glob-pathspecs":     {},
	"--noglob-pathspecs":   {},
	"--icase-pathspecs":    {},
	"--no-optional-locks":  {},
	"--no-advice":          {},
}

// ParseGitArgs performs a zero-IO scan of top-level git arguments to separate
// global prefix options from the subcommand and its arguments.
func ParseGitArgs(args []string) Invocation {
	var inv Invocation
	if len(args) == 0 {
		inv.TopLevelPassthrough = true
		return inv
	}

	for i := 0; i < len(args); i++ {
		arg := args[i]

		if !strings.HasPrefix(arg, "-") || arg == "-" {
			inv.Subcommand = arg
			if i+1 < len(args) {
				inv.SubArgs = append([]string(nil), args[i+1:]...)
			}
			_, inv.IsBuiltinNonCommit = builtinNonCommitCommands[arg]
			return inv
		}

		// Top-level short-circuit flags: git prints info and exits immediately.
		switch arg {
		case "--version", "-v", "--help", "-h", "--exec-path", "--html-path", "--man-path", "--info-path":
			inv.PrefixArgs = append(inv.PrefixArgs, arg)
			inv.TopLevelPassthrough = true
			return inv
		case "--":
			inv.PrefixArgs = append(inv.PrefixArgs, args[i:]...)
			inv.TopLevelPassthrough = true
			return inv
		}

		// Boolean top-level flags.
		if _, ok := topLevelBoolFlags[arg]; ok {
			inv.PrefixArgs = append(inv.PrefixArgs, arg)
			continue
		}

		// -C <dir> or -C<dir>
		if arg == "-C" {
			inv.PrefixArgs = append(inv.PrefixArgs, arg)
			if i+1 < len(args) {
				i++
				inv.PrefixArgs = append(inv.PrefixArgs, args[i])
				inv.CDDirs = append(inv.CDDirs, args[i])
			}
			continue
		}
		if strings.HasPrefix(arg, "-C") && len(arg) > 2 {
			inv.PrefixArgs = append(inv.PrefixArgs, arg)
			inv.CDDirs = append(inv.CDDirs, arg[2:])
			continue
		}

		// -c <key=val> or -c<key=val>
		if arg == "-c" {
			inv.PrefixArgs = append(inv.PrefixArgs, arg)
			if i+1 < len(args) {
				i++
				inv.PrefixArgs = append(inv.PrefixArgs, args[i])
				recordConfigOverride(&inv, args[i])
			}
			continue
		}
		if strings.HasPrefix(arg, "-c") && len(arg) > 2 {
			inv.PrefixArgs = append(inv.PrefixArgs, arg)
			recordConfigOverride(&inv, arg[2:])
			continue
		}

		// Long value-consuming top-level flags (--flag=val or --flag val).
		if flagName, val, hasEq := splitLongFlag(arg); flagName != "" {
			switch flagName {
			case "--git-dir":
				inv.PrefixArgs = append(inv.PrefixArgs, arg)
				if hasEq {
					inv.GitDir = val
				} else if i+1 < len(args) {
					i++
					inv.PrefixArgs = append(inv.PrefixArgs, args[i])
					inv.GitDir = args[i]
				}
				continue
			case "--work-tree":
				inv.PrefixArgs = append(inv.PrefixArgs, arg)
				if hasEq {
					inv.WorkTree = val
				} else if i+1 < len(args) {
					i++
					inv.PrefixArgs = append(inv.PrefixArgs, args[i])
					inv.WorkTree = args[i]
				}
				continue
			case "--exec-path":
				// Only --exec-path=<p> reaches here; bare --exec-path was short-circuited above.
				inv.PrefixArgs = append(inv.PrefixArgs, arg)
				continue
			case "--config-env", "--namespace", "--super-prefix", "--list-cmds", "--attr-source":
				inv.PrefixArgs = append(inv.PrefixArgs, arg)
				if !hasEq && i+1 < len(args) {
					i++
					inv.PrefixArgs = append(inv.PrefixArgs, args[i])
				}
				continue
			}
		}

		// Unknown top-level flag: fail-open by passing through verbatim so we
		// never misinterpret an unknown flag's argument as a subcommand.
		inv.PrefixArgs = append(inv.PrefixArgs, args[i:]...)
		inv.TopLevelPassthrough = true
		return inv
	}

	// Reached end of args without finding a subcommand.
	inv.TopLevelPassthrough = true
	return inv
}

func splitLongFlag(arg string) (name, val string, hasEq bool) {
	if !strings.HasPrefix(arg, "--") {
		return "", "", false
	}
	if n, v, ok := strings.Cut(arg, "="); ok {
		return n, v, true
	}
	return arg, "", false
}

func recordConfigOverride(inv *Invocation, expr string) {
	key, val, ok := strings.Cut(expr, "=")
	key = strings.ToLower(strings.TrimSpace(key))
	if key == "" {
		return
	}
	if !ok {
		val = "true"
	}
	if inv.ConfigOverrides == nil {
		inv.ConfigOverrides = make(map[string]string)
	}
	inv.ConfigOverrides[key] = val
}
