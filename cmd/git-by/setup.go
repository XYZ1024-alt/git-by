package main

import (
	"errors"
	"fmt"
	"io"

	"github.com/XYZ1024-alt/git-by/internal/setup"
)

func (a *App) cmdSetup(args []string) int {
	var (
		noPath    bool
		system    bool
		uninstall bool
		dryRun    bool
		noColor   bool
	)

	for _, tok := range args {
		switch tok {
		case "-h", "--help":
			a.printSetupHelp(a.stdout)
			return 0
		case "--no-path":
			noPath = true
		case "--system":
			system = true
		case "--uninstall", "--remove":
			uninstall = true
		case "--dry-run":
			dryRun = true
		case "--no-color":
			noColor = true
		default:
			fmt.Fprintf(a.stderr, "git-by setup: unknown argument %q\n", tok)
			return 1
		}
	}

	homeDir, err := a.resolveHomeDir()
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by setup: failed to resolve home directory: %v\n", err)
		return 1
	}

	summary, err := setup.Run(setup.Options{
		HomeDir:    homeDir,
		AppVersion: version,
		LookupEnv:  a.envLookup(),
		NoPath:     noPath,
		System:     system,
		Uninstall:  uninstall,
		DryRun:     dryRun,
	})
	if err != nil {
		if errors.Is(err, setup.ErrAccessDenied) {
			fmt.Fprintf(a.stderr, "git-by setup: %v (re-run in an elevated Administrator terminal for --system, or run 'git by setup' without --system to configure user shell profiles)\n", err)
			return 1
		}
		fmt.Fprintf(a.stderr, "git-by setup: %v\n", err)
		return 1
	}

	a.renderSetupSummary(summary, noPath, a.useColor(noColor))
	return 0
}

func (a *App) renderSetupSummary(summary setup.Summary, noPath bool, useColor bool) {
	p := ansiPalette{enabled: useColor}
	border := p.dim("──────────────────────────────────────────────────────────────────")

	title := "git-by PATH Shim Setup"
	if summary.Uninstall {
		title = "git-by PATH Shim Uninstall"
	}
	if summary.DryRun {
		title += " (dry-run)"
	}

	fmt.Fprintf(a.stdout, "%s %s\n", p.boldCyan("╭─"), p.boldCyan(title))
	fmt.Fprintf(a.stdout, "%s\n", border)
	fmt.Fprintf(a.stdout, "  %-12s %s\n", p.dim("Shim"), summary.ShimPath)
	if summary.TargetBin != "" {
		fmt.Fprintf(a.stdout, "  %-12s %s\n", p.dim("Target"), summary.TargetBin)
	}
	fmt.Fprintf(a.stdout, "\n")

	for _, res := range summary.Results {
		var tag string
		switch res.Action {
		case setup.ActionInstalled:
			tag = p.boldGreen("[installed]")
		case setup.ActionUpdated:
			tag = p.cyan("[updated]  ")
		case setup.ActionRemoved:
			tag = p.yellow("[removed]  ")
		default:
			tag = p.dim("[skipped]  ")
		}
		line := fmt.Sprintf("  %s %-20s %s", tag, res.Name, res.Path)
		if res.Reason != "" {
			line += " " + p.dim("("+res.Reason+")")
		}
		fmt.Fprintln(a.stdout, line)
	}

	fmt.Fprintf(a.stdout, "%s\n", border)
	if summary.DryRun {
		fmt.Fprintf(a.stdout, "%s Dry-run complete (%d planned change(s); no files modified).\n", p.cyan("•"), summary.ActiveCount)
		return
	}
	if summary.Uninstall {
		fmt.Fprintf(a.stdout, "%s Uninstall complete. Run 'hash -r' or restart your terminal/IDE.\n", p.boldGreen("✓"))
		return
	}
	if noPath {
		fmt.Fprintf(a.stdout, "%s Shim ready. Prepend %s to your PATH manually, then run 'hash -r' or restart your terminal/IDE.\n", p.boldGreen("✓"), summary.ShimDir)
		return
	}
	if summary.GOOS == "windows" {
		fmt.Fprintf(a.stdout, "%s Shim ready. Restart your terminal/IDE (or run '. $PROFILE' in PowerShell / 'hash -r' in Git Bash) to activate.\n", p.boldGreen("✓"))
		return
	}
	fmt.Fprintf(a.stdout, "%s Shim ready. Run 'hash -r' (or restart your terminal/IDE) to activate.\n", p.boldGreen("✓"))
}

func (a *App) printSetupHelp(w io.Writer) {
	fmt.Fprint(w, `Usage:
  git by setup [--no-path] [--system] [--uninstall | --remove] [--dry-run] [--no-color] [-h | --help]

Installs, updates, or removes the ~/.git-by/shims/git PATH wrapper and configures
your shell profiles so plain 'git commit' automatically attributes AI sessions
with zero repository hooks or agent prompt files.

Flags:
  --no-path            Install or remove only the shim binary without editing shell profiles
  --system             Windows only: also prepend/remove the shim dir in Machine PATH (requires Administrator)
  --uninstall          Remove the shim binary and managed shell profile PATH blocks
  --remove             Alias for --uninstall
  --dry-run            Preview planned changes without writing to disk
  --no-color           Disable ANSI colors in output
  -h, --help           Show this help
`)
}
