package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/XYZ1024-alt/git-by/internal/setup"
)

func TestCompletionAllShellsAndSyntax(t *testing.T) {
	env := newTestRepo(t)
	nonGitDir := t.TempDir()

	shells := []struct {
		arg        string
		alias      string
		mustHave   []string
		syntaxTool string
	}{
		{
			arg:        "bash",
			mustHave:   []string{"_git_by()", "complete -o default -F _git_by git-by", "compgen -W"},
			syntaxTool: "bash",
		},
		{
			arg:        "zsh",
			mustHave:   []string{"#compdef git-by", "_git-by()", "compdef _git-by git-by"},
			syntaxTool: "zsh",
		},
		{
			arg:        "fish",
			mustHave:   []string{"complete -c git-by", "complete -c git", "__fish_use_subcommand"},
			syntaxTool: "fish",
		},
		{
			arg:        "powershell",
			alias:      "pwsh",
			mustHave:   []string{"Register-ArgumentCompleter", "CompletionResult", "git-by"},
			syntaxTool: "pwsh",
		},
	}

	requiredCommands := []string{
		"set", "unset", "status", "clear", "commit",
		"blame", "log", "check", "doctor", "stats",
		"setup", "hook", "harness-hook", "completion", "init-skill", "prompt", "version", "help",
	}
	requiredRoles := []string{
		"orchestrator", "orch", "planner", "plan",
		"implementer", "impl", "code", "reviewer", "rev",
		"committer", "commit", "harness", "tools",
	}
	forbiddenProtoRe := regexp.MustCompile(`(?i)\b` + "mc" + `p\b`)

	for _, tc := range shells {
		t.Run(tc.arg, func(t *testing.T) {
			// Works outside a git repository.
			out := env.mustRunApp(nonGitDir, nil, "completion", tc.arg)
			if strings.TrimSpace(out) == "" {
				t.Fatalf("completion %s returned empty output", tc.arg)
			}
			if forbiddenProtoRe.MatchString(out) {
				t.Fatalf("completion %s unexpectedly contains forbidden protocol reference:\n%s", tc.arg, out)
			}
			for _, token := range tc.mustHave {
				if !strings.Contains(out, token) {
					t.Fatalf("completion %s missing %q", tc.arg, token)
				}
			}
			for _, cmd := range requiredCommands {
				if !strings.Contains(out, cmd) {
					t.Fatalf("completion %s missing subcommand %q", tc.arg, cmd)
				}
			}
			for _, role := range requiredRoles {
				if !strings.Contains(out, role) {
					t.Fatalf("completion %s missing role/target %q", tc.arg, role)
				}
			}
			m3m4Flags := []string{
				"with-hooks", "native-hooks",
				"until", "path", "author", "trend", "trends",
				"repo", "repos", "normalize", "format", "badge-style", "shields",
			}
			if tc.arg == "fish" {
				if !strings.Contains(out, "-l trailers-only") {
					t.Fatalf("completion fish missing -l trailers-only flag")
				}
				for _, fl := range m3m4Flags {
					if !strings.Contains(out, "-l "+fl) {
						t.Fatalf("completion fish missing -l %s flag", fl)
					}
				}
				for _, sub := range []string{"set", "unset", "blame", "hook", "harness-hook", "completion", "help"} {
					want := "__fish_git_using_command by; and __fish_seen_subcommand_from " + sub
					if !strings.Contains(out, want) {
						t.Fatalf("completion fish missing git-by subcommand positional completion %q", want)
					}
				}
			} else {
				if !strings.Contains(out, "--trailers-only") {
					t.Fatalf("completion %s missing --trailers-only flag", tc.arg)
				}
				for _, fl := range m3m4Flags {
					if !strings.Contains(out, "--"+fl) {
						t.Fatalf("completion %s missing --%s flag", tc.arg, fl)
					}
				}
			}
			for _, h := range []string{"claude", "cursor", "gemini", "windsurf", "codex", "opencode", "pi", "generic"} {
				if !strings.Contains(out, h) {
					t.Fatalf("completion %s missing harness-hook target %q", tc.arg, h)
				}
			}
			for _, val := range []string{"terminal", "json", "md", "week", "month", "card", "shields"} {
				if !strings.Contains(out, val) {
					t.Fatalf("completion %s missing stats option value %q", tc.arg, val)
				}
			}
			for _, agent := range setup.SupportedAgentIDs() {
				if !strings.Contains(out, agent) {
					t.Fatalf("completion %s missing supported agent %q", tc.arg, agent)
				}
			}

			// Case-insensitivity & alias check.
			upperOut := env.mustRunApp(nonGitDir, nil, "completion", strings.ToUpper(tc.arg))
			if upperOut != out {
				t.Fatalf("completion %s case-insensitive mismatch", tc.arg)
			}
			if tc.alias != "" {
				aliasOut := env.mustRunApp(nonGitDir, nil, "completion", tc.alias)
				if aliasOut != out {
					t.Fatalf("completion alias %s did not match %s", tc.alias, tc.arg)
				}
			}

			// Native syntax validation when shell binary is available.
			switch tc.syntaxTool {
			case "bash":
				if bashPath, err := exec.LookPath("bash"); err == nil {
					cmd := exec.Command(bashPath, "-n")
					cmd.Stdin = strings.NewReader(out)
					if res, err := cmd.CombinedOutput(); err != nil {
						t.Fatalf("bash -n failed: %v\n%s", err, string(res))
					}
				}
			case "zsh":
				if zshPath, err := exec.LookPath("zsh"); err == nil {
					scriptPath := filepath.Join(t.TempDir(), "_git-by")
					if err := os.WriteFile(scriptPath, []byte(out), 0o644); err != nil {
						t.Fatal(err)
					}
					cmd := exec.Command(zshPath, "-n", scriptPath)
					if res, err := cmd.CombinedOutput(); err != nil {
						t.Fatalf("zsh -n failed: %v\n%s", err, string(res))
					}
				}
				if strings.Count(out, "{") != strings.Count(out, "}") {
					t.Fatalf("zsh script has unbalanced braces")
				}
			case "fish":
				if fishPath, err := exec.LookPath("fish"); err == nil {
					scriptPath := filepath.Join(t.TempDir(), "git-by.fish")
					if err := os.WriteFile(scriptPath, []byte(out), 0o644); err != nil {
						t.Fatal(err)
					}
					cmd := exec.Command(fishPath, "-n", scriptPath)
					if res, err := cmd.CombinedOutput(); err != nil {
						t.Fatalf("fish -n failed: %v\n%s", err, string(res))
					}
				}
			case "pwsh":
				psBin := ""
				if p, err := exec.LookPath("pwsh"); err == nil {
					psBin = p
				} else if p, err := exec.LookPath("powershell"); err == nil {
					psBin = p
				}
				if psBin != "" {
					scriptPath := filepath.Join(t.TempDir(), "git-by.ps1")
					if err := os.WriteFile(scriptPath, []byte(out), 0o644); err != nil {
						t.Fatal(err)
					}
					psCmd := "$errs = $null; $null = [System.Management.Automation.Language.Parser]::ParseFile('" +
						strings.ReplaceAll(scriptPath, "'", "''") +
						"', [ref]$null, [ref]$errs); if ($errs.Count -gt 0) { $errs | ForEach-Object { $_.Message }; exit 1 }"
					cmd := exec.Command(psBin, "-NoProfile", "-NonInteractive", "-Command", psCmd)
					var stderr bytes.Buffer
					cmd.Stderr = &stderr
					if outBytes, err := cmd.Output(); err != nil {
						t.Fatalf("PowerShell AST parse failed: %v\nstdout:\n%s\nstderr:\n%s", err, string(outBytes), stderr.String())
					}
				}
			}
		})
	}
}

func TestCompletionErrorsAndHelp(t *testing.T) {
	env := newTestRepo(t)

	helpOut := env.mustRunApp(env.repoDir, nil, "completion", "--help")
	if !strings.Contains(helpOut, "bash|zsh|fish|powershell") {
		t.Fatalf("unexpected completion help:\n%s", helpOut)
	}

	for _, badArgs := range [][]string{
		{},
		{"tcsh"},
		{"bash", "zsh"},
		{"--unknown"},
	} {
		code, _, errOut := env.runApp(env.repoDir, nil, append([]string{"completion"}, badArgs...)...)
		if code == 0 || strings.TrimSpace(errOut) == "" {
			t.Fatalf("completion %v expected non-zero exit with stderr, got code=%d stderr=%q", badArgs, code, errOut)
		}
	}
}
