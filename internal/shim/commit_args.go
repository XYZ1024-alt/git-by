package shim

import "strings"

// CommitArgInspection holds the result of scanning `git commit` sub-arguments
// for git-by's `--no-by` opt-out flag, read-only preview flags, and message
// reuse flags.
type CommitArgInspection struct {
	CleanArgs         []string
	StrippedNoBy      bool
	IsReadOnlyPreview bool
	HasReuseMessage   bool
}

var commitValueLongFlags = map[string]struct{}{
	"--message":            {},
	"--file":               {},
	"--reedit-message":     {},
	"--reuse-message":      {},
	"--template":           {},
	"--author":             {},
	"--date":               {},
	"--cleanup":            {},
	"--fixup":              {},
	"--squash":             {},
	"--trailer":            {},
	"--pathspec-from-file": {},
}

// InspectCommitSubArgs scans sub-arguments passed to `git commit` before `--`,
// stripping standalone `--no-by` while respecting native value-consuming flags
// and short-option clusters so flag values or pathspecs are never corrupted.
func InspectCommitSubArgs(subArgs []string) CommitArgInspection {
	out := CommitArgInspection{
		CleanArgs: make([]string, 0, len(subArgs)),
	}

	for i := 0; i < len(subArgs); i++ {
		arg := subArgs[i]

		// End-of-options separator: copy everything from `--` onward verbatim.
		if arg == "--" {
			out.CleanArgs = append(out.CleanArgs, subArgs[i:]...)
			break
		}

		// Standalone git-by opt-out flag.
		if arg == "--no-by" {
			out.StrippedNoBy = true
			continue
		}

		// Long options (--...).
		if strings.HasPrefix(arg, "--") {
			name, _, hasEq := strings.Cut(arg, "=")
			switch name {
			case "--help", "--dry-run", "--short", "--porcelain", "--long":
				out.IsReadOnlyPreview = true
			case "--reuse-message", "--reedit-message":
				out.HasReuseMessage = true
			}

			out.CleanArgs = append(out.CleanArgs, arg)
			if _, takesVal := commitValueLongFlags[name]; takesVal && !hasEq && i+1 < len(subArgs) {
				i++
				out.CleanArgs = append(out.CleanArgs, subArgs[i])
			}
			continue
		}

		// Short options and short-option clusters (-x, -am, -cm, -aC, ...).
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			out.CleanArgs = append(out.CleanArgs, arg)
			chars := arg[1:]
			consumesNext := false
			for j := 0; j < len(chars); j++ {
				ch := chars[j]
				switch ch {
				case 'c', 'C':
					out.HasReuseMessage = true
					if j == len(chars)-1 {
						consumesNext = true
					}
					j = len(chars) // remaining characters are the flag's inline value
				case 'm', 'F', 't':
					if j == len(chars)-1 {
						consumesNext = true
					}
					j = len(chars) // remaining characters are the flag's inline value
				case 'u', 'S':
					// Optional-value short flags: any attached trailing chars are the value,
					// never consume the next standalone token.
					j = len(chars)
				case 'h':
					out.IsReadOnlyPreview = true
				}
			}
			if consumesNext && i+1 < len(subArgs) {
				i++
				out.CleanArgs = append(out.CleanArgs, subArgs[i])
			}
			continue
		}

		out.CleanArgs = append(out.CleanArgs, arg)
	}

	return out
}
