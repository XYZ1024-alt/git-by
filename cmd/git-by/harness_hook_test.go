package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/XYZ1024-alt/git-by/internal/git"
	"github.com/XYZ1024-alt/git-by/internal/provenance"
	"github.com/XYZ1024-alt/git-by/internal/session"
)

func TestAnalyzeShellCommandDetectionAndRewrite(t *testing.T) {
	t.Parallel()

	shouldMatch := []struct {
		name        string
		cmd         string
		wantRewrite bool
		wantText    string
		wantCDir    string
	}{
		{
			name:        "plain_git_commit",
			cmd:         `git commit -m "feat: x"`,
			wantRewrite: true,
			wantText:    `git by commit -m "feat: x"`,
		},
		{
			name:        "amend_no_edit",
			cmd:         `git commit --amend --no-edit`,
			wantRewrite: true,
			wantText:    `git by commit --amend --no-edit`,
		},
		{
			name:        "git_dash_c_dir",
			cmd:         `git -C sub/repo commit -m "x"`,
			wantRewrite: true,
			wantText:    `git -C sub/repo by commit -m "x"`,
			wantCDir:    "sub/repo",
		},
		{
			name:        "git_config_flag",
			cmd:         `git -c user.name=A commit -am "x"`,
			wantRewrite: true,
			wantText:    `git -c user.name=A by commit -am "x"`,
		},
		{
			name:        "leading_env_assignments",
			cmd:         `FOO=1 BAR="a b" git commit -m "x"`,
			wantRewrite: true,
			wantText:    `FOO=1 BAR="a b" git by commit -m "x"`,
		},
		{
			name:        "chained_add_and_commit",
			cmd:         `git add . && git commit -m "x"`,
			wantRewrite: true,
			wantText:    `git add . && git by commit -m "x"`,
		},
		{
			name:        "semicolon_chain",
			cmd:         `cd dir; git commit -m "x"`,
			wantRewrite: true,
			wantText:    `cd dir; git by commit -m "x"`,
		},
		{
			name:        "env_wrapper",
			cmd:         `env FOO=1 -u BAR git commit -m "x"`,
			wantRewrite: true,
			wantText:    `env FOO=1 -u BAR git by commit -m "x"`,
		},
		{
			name:        "posix_full_path_git",
			cmd:         `/usr/bin/git commit -m "x"`,
			wantRewrite: true,
			wantText:    `/usr/bin/git by commit -m "x"`,
		},
		{
			name:        "windows_quoted_git_exe",
			cmd:         `"C:\Program Files\Git\bin\git.exe" commit -m "x"`,
			wantRewrite: true,
			wantText:    `"C:\Program Files\Git\bin\git.exe" by commit -m "x"`,
		},
		{
			name:        "windows_unquoted_git_exe",
			cmd:         `C:\Git\bin\git.exe commit -m "x"`,
			wantRewrite: true,
			wantText:    `C:\Git\bin\git.exe by commit -m "x"`,
		},
		{
			name:        "nested_sh_c_blocks_without_rewrite",
			cmd:         `sh -c "git commit -m x"`,
			wantRewrite: false,
		},
		{
			name:        "nested_bash_lc_blocks_without_rewrite",
			cmd:         `bash -lc 'git add . && git commit -m "y"'`,
			wantRewrite: false,
		},
		{
			name:        "subshell_command_substitution_blocks_without_rewrite",
			cmd:         `echo $(git commit -m x)`,
			wantRewrite: false,
		},
		{
			name:        "commit_message_quoted_dash_h",
			cmd:         `git commit -m "-h"`,
			wantRewrite: true,
			wantText:    `git by commit -m "-h"`,
		},
		{
			name:        "commit_am_quoted_dash_h",
			cmd:         `git commit -am "-h"`,
			wantRewrite: true,
			wantText:    `git by commit -am "-h"`,
		},
		{
			name:        "commit_message_quoted_dash_dash_help",
			cmd:         `git commit -m "--help"`,
			wantRewrite: true,
			wantText:    `git by commit -m "--help"`,
		},
		{
			name:        "commit_file_unquoted_dash_dash_help",
			cmd:         `git commit -F --help`,
			wantRewrite: true,
			wantText:    `git by commit -F --help`,
		},
		{
			name:        "commit_message_unquoted_dash_h",
			cmd:         `git commit -m -h`,
			wantRewrite: true,
			wantText:    `git by commit -m -h`,
		},
		{
			name:        "commit_long_message_quoted_dash_h",
			cmd:         `git commit --message "-h"`,
			wantRewrite: true,
			wantText:    `git by commit --message "-h"`,
		},
		{
			name:        "commit_gpg_sign_then_message_dash_h",
			cmd:         `git commit -S -m -h`,
			wantRewrite: true,
			wantText:    `git by commit -S -m -h`,
		},
		{
			name:        "commit_untracked_then_message_dash_dash_help",
			cmd:         `git commit -u all -m "--help"`,
			wantRewrite: true,
			wantText:    `git by commit -u all -m "--help"`,
		},
		{
			name:        "commit_after_double_dash_h",
			cmd:         `git commit -m "ok" -- -h`,
			wantRewrite: true,
			wantText:    `git by commit -m "ok" -- -h`,
		},
		{
			name:        "commit_quoted_dash_dash_help_arg",
			cmd:         `git commit "--help"`,
			wantRewrite: true,
			wantText:    `git by commit "--help"`,
		},
	}

	for _, tc := range shouldMatch {
		t.Run("match/"+tc.name, func(t *testing.T) {
			t.Parallel()
			det := analyzeCommand(tc.cmd, 0)
			if !det.matched {
				t.Fatalf("expected analyzeCommand(%q) to match", tc.cmd)
			}
			if det.canRewrite != tc.wantRewrite {
				t.Fatalf("analyzeCommand(%q).canRewrite = %v, want %v (rewritten=%q)", tc.cmd, det.canRewrite, tc.wantRewrite, det.rewritten)
			}
			if tc.wantRewrite && det.rewritten != tc.wantText {
				t.Fatalf("analyzeCommand(%q).rewritten = %q, want %q", tc.cmd, det.rewritten, tc.wantText)
			}
			if tc.wantCDir != "" && det.gitCDir != tc.wantCDir {
				t.Fatalf("analyzeCommand(%q).gitCDir = %q, want %q", tc.cmd, det.gitCDir, tc.wantCDir)
			}
		})
	}

	shouldIgnore := []struct {
		name string
		cmd  string
	}{
		{name: "already_git_by_commit", cmd: `git by commit -m "x"`},
		{name: "already_git_by_commit_with_flags", cmd: `git by commit --impl anthropic/claude-sonnet-5.5 -m "x"`},
		{name: "chained_git_by_commit", cmd: `git add . && git by commit -m "x"`},
		{name: "git_commit_tree", cmd: `git commit-tree HEAD^{tree} -m "tree"`},
		{name: "git_status", cmd: `git status`},
		{name: "git_diff", cmd: `git diff --stat`},
		{name: "echo_git_commit", cmd: `echo "git commit"`},
		{name: "echo_semicolon_git_commit", cmd: `echo "foo; git commit -m x"`},
		{name: "grep_git_commit", cmd: `grep 'git commit' README.md`},
		{name: "git_commit_help", cmd: `git commit --help`},
		{name: "git_commit_h", cmd: `git commit -h`},
		{name: "git_commit_a_h", cmd: `git commit -a -h`},
		{name: "git_commit_S_h", cmd: `git commit -S -h`},
		{name: "git_commit_msg_then_help", cmd: `git commit -m "ok" --help`},
		{name: "git_by_hyphen_binary", cmd: `git-by commit -m "x"`},
		{name: "sh_c_echo", cmd: `sh -c "echo git commit"`},
	}

	for _, tc := range shouldIgnore {
		t.Run("ignore/"+tc.name, func(t *testing.T) {
			t.Parallel()
			det := analyzeCommand(tc.cmd, 0)
			if det.matched {
				t.Fatalf("expected analyzeCommand(%q) NOT to match, got %+v", tc.cmd, det)
			}
		})
	}
}

func runHarnessHookDirect(t *testing.T, workDir string, envOverrides map[string]string, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	lookup := func(key string) (string, bool) {
		if envOverrides != nil {
			if v, ok := envOverrides[key]; ok {
				if v == "" {
					return "", false
				}
				return v, true
			}
		}
		// Block ambient model/GIT_BY env vars from host shell so tests stay isolated.
		if strings.HasPrefix(key, "GIT_BY_") || strings.HasSuffix(key, "_MODEL") {
			return "", false
		}
		return os.LookupEnv(key)
	}
	app := &App{
		stdin:     strings.NewReader(stdin),
		stdout:    &stdout,
		stderr:    &stderr,
		lookupEnv: lookup,
		workDir:   workDir,
	}
	code := app.Run(append([]string{"harness-hook"}, args...))
	return code, stdout.String(), stderr.String()
}

func readRepoSession(t *testing.T, repoDir string) (provenance.Metadata, bool) {
	t.Helper()
	repo, err := git.Discover(repoDir)
	if err != nil {
		t.Fatalf("git.Discover(%s): %v", repoDir, err)
	}
	sp, err := repo.SessionPath()
	if err != nil {
		t.Fatalf("SessionPath: %v", err)
	}
	meta, exists, err := session.Load(sp)
	if err != nil {
		t.Fatalf("session.Load(%s): %v", sp, err)
	}
	return meta, exists
}

func TestHarnessHookPerHarnessContractsAndSession(t *testing.T) {
	t.Run("claude_updatedInput_preserves_extra_fields", func(t *testing.T) {
		env := newTestRepo(t)
		env.applyProcessEnv(nil)
		repo := env.repoDir
		env.writeFile(repo, "a.txt", "a\n")
		env.mustGit(repo, nil, "add", "a.txt")
		env.mustGit(repo, nil, "commit", "-m", "init")

		payload, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input": map[string]any{
				"command":     `git commit -m "feat: claude"`,
				"description": "Commit feature",
				"timeout":     30000,
			},
			"cwd":   repo,
			"model": "anthropic/claude-sonnet-5.5",
		})
		code, out, errOut := runHarnessHookDirect(t, repo, nil, string(payload), "claude")
		if code != 0 || errOut != "" {
			t.Fatalf("claude hook failed: code=%d stderr=%q stdout=%q", code, errOut, out)
		}

		var resp map[string]any
		if err := json.Unmarshal([]byte(out), &resp); err != nil {
			t.Fatalf("invalid JSON from claude hook: %v\n%s", err, out)
		}
		hso := resp["hookSpecificOutput"].(map[string]any)
		if hso["permissionDecision"] != "allow" {
			t.Fatalf("expected permissionDecision=allow with updatedInput, got %v", hso)
		}
		updated := hso["updatedInput"].(map[string]any)
		if updated["command"] != `git by commit -m "feat: claude"` {
			t.Fatalf("unexpected rewritten command: %v", updated["command"])
		}
		if updated["description"] != "Commit feature" || updated["timeout"] != float64(30000) {
			t.Fatalf("updatedInput dropped original fields: %v", updated)
		}

		meta, ok := readRepoSession(t, repo)
		if !ok || meta.Harness != "claude-code" || len(meta.Implementers) != 1 || meta.Implementers[0] != "anthropic/claude-sonnet-5.5" {
			t.Fatalf("unexpected session metadata: ok=%v meta=%+v", ok, meta)
		}
	})

	t.Run("claude_env_only_model_and_missing_model_deny", func(t *testing.T) {
		env := newTestRepo(t)
		env.applyProcessEnv(nil)
		repo := env.repoDir

		// Env-only model
		payload, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": `git commit -m "feat: env"`},
			"cwd":             repo,
		})
		code, out, _ := runHarnessHookDirect(t, repo, map[string]string{"CLAUDE_MODEL": "claude-sonnet-5.5"}, string(payload), "claude")
		if code != 0 || !strings.Contains(out, "updatedInput") {
			t.Fatalf("expected updatedInput with CLAUDE_MODEL, got code=%d out=%s", code, out)
		}
		meta, ok := readRepoSession(t, repo)
		if !ok || meta.Implementers[0] != "anthropic/claude-sonnet-5.5" {
			t.Fatalf("expected normalized model in session, got %+v", meta)
		}

		// Fresh repo with NO model anywhere -> must deny, NOT rewrite to human commit!
		env2 := newTestRepo(t)
		env2.applyProcessEnv(nil)
		payload2, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": `git commit -m "feat: nomodel"`},
			"cwd":             env2.repoDir,
		})
		code2, out2, _ := runHarnessHookDirect(t, env2.repoDir, nil, string(payload2), "claude")
		if code2 != 0 || !strings.Contains(out2, `"deny"`) || strings.Contains(out2, "updatedInput") {
			t.Fatalf("expected deny without model, got code=%d out=%s", code2, out2)
		}
	})

	t.Run("claude_non_bash_tool_ignored", func(t *testing.T) {
		env := newTestRepo(t)
		env.applyProcessEnv(nil)
		payload := `{"hook_event_name":"PreToolUse","tool_name":"Edit","tool_input":{"file_path":"a.go"},"cwd":` + mustJSONQuote(env.repoDir) + `}`
		code, out, errOut := runHarnessHookDirect(t, env.repoDir, nil, payload, "claude")
		if code != 0 || out != "" || errOut != "" {
			t.Fatalf("expected silent allow for Edit tool, got code=%d out=%q err=%q", code, out, errOut)
		}
		if _, ok := readRepoSession(t, env.repoDir); ok {
			t.Fatal("non-Bash tool must not create by-session.json")
		}
	})

	t.Run("cursor_gemini_windsurf_codex_opencode_pi_generic", func(t *testing.T) {
		cases := []struct {
			name        string
			harnessArg  string
			wantHarness string
			wantModel   string
			env         map[string]string
			commitStdin func(dir string) string
			allowStdin  func(dir string) string
			checkCommit func(t *testing.T, code int, out, errOut string)
			checkAllow  func(t *testing.T, code int, out, errOut string)
		}{
			{
				name:        "cursor",
				harnessArg:  "cursor",
				wantHarness: "cursor",
				wantModel:   "openai/gpt-6-astra",
				env:         map[string]string{"CURSOR_MODEL": "openai/gpt-6-astra"},
				commitStdin: func(dir string) string {
					return `{"hook_event_name":"beforeShellExecution","command":"git commit -m x","workspace_roots":[` + mustJSONQuote(dir) + `]}`
				},
				allowStdin: func(dir string) string {
					return `{"hook_event_name":"beforeShellExecution","command":"git status","cwd":` + mustJSONQuote(dir) + `}`
				},
				checkCommit: func(t *testing.T, code int, out, _ string) {
					if code != 0 || !strings.Contains(out, `"permission":"deny"`) {
						t.Fatalf("cursor commit expected deny JSON, got code=%d out=%s", code, out)
					}
				},
				checkAllow: func(t *testing.T, code int, out, _ string) {
					if code != 0 || !strings.Contains(out, `"permission":"allow"`) {
						t.Fatalf("cursor allow expected allow JSON, got code=%d out=%s", code, out)
					}
				},
			},
			{
				name:        "gemini",
				harnessArg:  "gemini",
				wantHarness: "gemini-cli",
				wantModel:   "google/gemini-4-carbon",
				env:         map[string]string{"GEMINI_MODEL": "gemini-4-carbon"},
				commitStdin: func(dir string) string {
					return `{"hook_event_name":"BeforeTool","tool_name":"run_shell_command","tool_input":{"command":"git commit -m x"},"cwd":` + mustJSONQuote(dir) + `}`
				},
				allowStdin: func(dir string) string {
					return `{"hook_event_name":"BeforeTool","tool_name":"run_shell_command","tool_input":{"command":"git diff"},"cwd":` + mustJSONQuote(dir) + `}`
				},
				checkCommit: func(t *testing.T, code int, out, _ string) {
					if code != 0 || !strings.Contains(out, `"decision":"deny"`) {
						t.Fatalf("gemini commit expected deny JSON, got code=%d out=%s", code, out)
					}
				},
				checkAllow: func(t *testing.T, code int, out, _ string) {
					if code != 0 || !strings.Contains(out, `"decision":"allow"`) {
						t.Fatalf("gemini allow expected allow JSON, got code=%d out=%s", code, out)
					}
				},
			},
			{
				name:        "windsurf",
				harnessArg:  "windsurf",
				wantHarness: "windsurf",
				wantModel:   "anthropic/claude-sonnet-5.5",
				env:         map[string]string{"WINDSURF_MODEL": "anthropic/claude-sonnet-5.5"},
				commitStdin: func(dir string) string {
					return `{"agent_action_name":"pre_run_command","tool_info":{"command_line":"git commit -m x","cwd":` + mustJSONQuote(dir) + `}}`
				},
				allowStdin: func(dir string) string {
					return `{"agent_action_name":"pre_write_code","tool_info":{"command_line":"git commit -m x","cwd":` + mustJSONQuote(dir) + `}}`
				},
				checkCommit: func(t *testing.T, code int, _, errOut string) {
					if code != 2 || strings.TrimSpace(errOut) == "" {
						t.Fatalf("windsurf commit expected exit 2 + stderr, got code=%d err=%q", code, errOut)
					}
				},
				checkAllow: func(t *testing.T, code int, out, _ string) {
					if code != 0 || out != "" {
						t.Fatalf("windsurf non-pre_run_command expected silent exit 0, got code=%d out=%q", code, out)
					}
				},
			},
			{
				name:        "codex",
				harnessArg:  "codex",
				wantHarness: "codex",
				wantModel:   "openai/gpt-6-astra",
				env:         map[string]string{"CODEX_MODEL": "gpt-6-astra"},
				commitStdin: func(dir string) string {
					return `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"git commit -m x"},"cwd":` + mustJSONQuote(dir) + `}`
				},
				allowStdin: func(dir string) string {
					return `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"git by commit -m x"},"cwd":` + mustJSONQuote(dir) + `}`
				},
				checkCommit: func(t *testing.T, code int, _, errOut string) {
					if code != 2 || strings.TrimSpace(errOut) == "" {
						t.Fatalf("codex commit expected exit 2 + stderr, got code=%d err=%q", code, errOut)
					}
				},
				checkAllow: func(t *testing.T, code int, _, _ string) {
					if code != 0 {
						t.Fatalf("codex allow expected exit 0, got %d", code)
					}
				},
			},
			{
				name:        "opencode",
				harnessArg:  "opencode",
				wantHarness: "opencode",
				wantModel:   "anthropic/claude-sonnet-5.5",
				commitStdin: func(dir string) string {
					return `{"hook_event_name":"tool.execute.before","tool_name":"bash","tool_input":{"command":"git commit -m x"},"cwd":` + mustJSONQuote(dir) + `,"model":{"provider":"anthropic","id":"claude-sonnet-5.5"}}`
				},
				allowStdin: func(dir string) string {
					return `{"hook_event_name":"tool.execute.before","tool_name":"bash","tool_input":{"command":"git status"},"cwd":` + mustJSONQuote(dir) + `}`
				},
				checkCommit: func(t *testing.T, code int, out, _ string) {
					if code != 0 || !strings.Contains(out, `"updatedInput"`) || !strings.Contains(out, `git by commit -m x`) {
						t.Fatalf("opencode commit expected updatedInput, got code=%d out=%s", code, out)
					}
				},
				checkAllow: func(t *testing.T, code int, out, _ string) {
					if code != 0 || out != "" {
						t.Fatalf("opencode allow expected exit 0 empty, got code=%d out=%q", code, out)
					}
				},
			},
			{
				name:        "pi",
				harnessArg:  "pi",
				wantHarness: "pi",
				wantModel:   "openai/gpt-6-astra",
				env:         map[string]string{"PI_MODEL": "openai/gpt-6-astra"},
				commitStdin: func(dir string) string {
					return `{"hook_event_name":"tool_call","tool_name":"bash","tool_input":{"command":"git commit -m x"},"cwd":` + mustJSONQuote(dir) + `}`
				},
				allowStdin: func(dir string) string {
					return `{"hook_event_name":"tool_call","tool_name":"read","tool_input":{"command":"git commit -m x"},"cwd":` + mustJSONQuote(dir) + `}`
				},
				checkCommit: func(t *testing.T, code int, out, _ string) {
					if code != 0 || !strings.Contains(out, `"updatedInput"`) || !strings.Contains(out, `git by commit -m x`) {
						t.Fatalf("pi commit expected updatedInput, got code=%d out=%s", code, out)
					}
				},
				checkAllow: func(t *testing.T, code int, out, _ string) {
					if code != 0 || out != "" {
						t.Fatalf("pi allow expected exit 0 empty, got code=%d out=%q", code, out)
					}
				},
			},
			{
				name:        "generic",
				harnessArg:  "generic",
				wantHarness: "generic",
				wantModel:   "openai/gpt-6-astra",
				commitStdin: func(dir string) string {
					return `{"command":"git commit -m x","cwd":` + mustJSONQuote(dir) + `,"model":"gpt-6-astra"}`
				},
				allowStdin: func(dir string) string {
					return `{"command":"echo git commit","cwd":` + mustJSONQuote(dir) + `}`
				},
				checkCommit: func(t *testing.T, code int, _, errOut string) {
					if code != 2 || strings.TrimSpace(errOut) == "" {
						t.Fatalf("generic commit expected exit 2 + stderr, got code=%d err=%q", code, errOut)
					}
				},
				checkAllow: func(t *testing.T, code int, _, _ string) {
					if code != 0 {
						t.Fatalf("generic allow expected exit 0, got %d", code)
					}
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				env := newTestRepo(t)
				env.applyProcessEnv(nil)

				cCode, cOut, cErr := runHarnessHookDirect(t, env.repoDir, tc.env, tc.commitStdin(env.repoDir), tc.harnessArg)
				tc.checkCommit(t, cCode, cOut, cErr)

				meta, ok := readRepoSession(t, env.repoDir)
				if !ok {
					t.Fatalf("%s did not create by-session.json", tc.name)
				}
				if meta.Harness != tc.wantHarness {
					t.Fatalf("%s harness = %q, want %q", tc.name, meta.Harness, tc.wantHarness)
				}
				if len(meta.Implementers) == 0 || meta.Implementers[0] != tc.wantModel {
					t.Fatalf("%s implementers = %v, want [%s]", tc.name, meta.Implementers, tc.wantModel)
				}

				// Allow test on a fresh repo to confirm zero session mutation.
				envAllow := newTestRepo(t)
				envAllow.applyProcessEnv(nil)
				aCode, aOut, aErr := runHarnessHookDirect(t, envAllow.repoDir, tc.env, tc.allowStdin(envAllow.repoDir), tc.harnessArg)
				tc.checkAllow(t, aCode, aOut, aErr)
				if _, ok := readRepoSession(t, envAllow.repoDir); ok {
					t.Fatalf("%s allow unexpectedly created by-session.json", tc.name)
				}
			})
		}
	})
}

func TestHarnessHookSessionPreservationAndNormalization(t *testing.T) {
	env := newTestRepo(t)
	env.applyProcessEnv(nil)
	repo := env.repoDir

	// Stage planner + reviewer first.
	env.mustRunApp(repo, nil, "set", "plan", "openai/o3")
	env.mustRunApp(repo, nil, "set", "rev", "google/gemini-4-carbon")

	payload := `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"git commit -m x"},"cwd":` + mustJSONQuote(repo) + `,"model":"claude-sonnet-5.5"}`
	code, _, _ := runHarnessHookDirect(t, repo, map[string]string{"GIT_BY_HARNESS": "claude-code@1.2.3"}, payload, "claude")
	if code != 0 {
		t.Fatalf("unexpected exit %d", code)
	}

	meta, ok := readRepoSession(t, repo)
	if !ok {
		t.Fatal("expected session")
	}
	if meta.Planner != "openai/o3" || meta.Reviewer != "google/gemini-4-carbon" {
		t.Fatalf("hook clobbered pre-staged roles: %+v", meta)
	}
	if meta.Harness != "claude-code@1.2.3" {
		t.Fatalf("expected GIT_BY_HARNESS override, got %q", meta.Harness)
	}
	if len(meta.Implementers) != 1 || meta.Implementers[0] != "anthropic/claude-sonnet-5.5" {
		t.Fatalf("expected normalized implementer, got %v", meta.Implementers)
	}

	// Pre-staged implementer must NOT be overwritten by hook payload.
	env.mustRunApp(repo, nil, "set", "impl", "openai/gpt-6-astra", "--replace")
	code2, _, _ := runHarnessHookDirect(t, repo, nil, payload, "claude")
	if code2 != 0 {
		t.Fatalf("unexpected exit %d", code2)
	}
	meta2, _ := readRepoSession(t, repo)
	if len(meta2.Implementers) != 1 || meta2.Implementers[0] != "openai/gpt-6-astra" {
		t.Fatalf("hook overwrote pre-staged implementer: %v", meta2.Implementers)
	}

	// Multiple GIT_BY_IMPLEMENTER entries must all be persisted normalized when payloadModel is empty.
	env3 := newTestRepo(t)
	env3.applyProcessEnv(nil)
	payloadNoModel := `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"git commit -m x"},"cwd":` + mustJSONQuote(env3.repoDir) + `}`
	code3, out3, _ := runHarnessHookDirect(t, env3.repoDir, map[string]string{"GIT_BY_IMPLEMENTER": "claude-sonnet-5.5,gpt-6-astra"}, payloadNoModel, "claude")
	if code3 != 0 || !strings.Contains(out3, "updatedInput") {
		t.Fatalf("expected updatedInput for multi GIT_BY_IMPLEMENTER, got code=%d out=%s", code3, out3)
	}
	meta3, ok3 := readRepoSession(t, env3.repoDir)
	if !ok3 || len(meta3.Implementers) != 2 || meta3.Implementers[0] != "anthropic/claude-sonnet-5.5" || meta3.Implementers[1] != "openai/gpt-6-astra" {
		t.Fatalf("expected both normalized implementers in session, got ok=%v impls=%v", ok3, meta3.Implementers)
	}
}

func TestHarnessHookWorktreeAndGitCDirIsolation(t *testing.T) {
	t.Run("linked_worktree_isolation", func(t *testing.T) {
		env := newTestRepo(t)
		env.applyProcessEnv(nil)
		env.writeFile(env.repoDir, "README.md", "hi\n")
		env.mustGit(env.repoDir, nil, "add", "README.md")
		env.mustGit(env.repoDir, nil, "commit", "-m", "init")

		wtDir := filepath.Join(env.rootDir, "wt-hook")
		env.mustGit(env.repoDir, nil, "worktree", "add", "-b", "feat/hook", wtDir)

		payload := `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"git commit -m x"},"cwd":` + mustJSONQuote(wtDir) + `,"model":"anthropic/claude-sonnet-5.5"}`
		code, _, _ := runHarnessHookDirect(t, env.repoDir, nil, payload, "claude")
		if code != 0 {
			t.Fatalf("unexpected exit %d", code)
		}

		if _, ok := readRepoSession(t, env.repoDir); ok {
			t.Fatal("main worktree by-session.json should remain empty")
		}
		wtMeta, wtOk := readRepoSession(t, wtDir)
		if !wtOk || len(wtMeta.Implementers) != 1 {
			t.Fatalf("linked worktree missing session: ok=%v meta=%+v", wtOk, wtMeta)
		}
	})

	t.Run("git_dash_c_targets_other_repo", func(t *testing.T) {
		env := newTestRepo(t)
		env.applyProcessEnv(nil)
		otherRepo := filepath.Join(env.rootDir, "other-repo")
		if err := os.MkdirAll(otherRepo, 0o755); err != nil {
			t.Fatal(err)
		}
		env.mustGit(otherRepo, nil, "init", "-b", "main")
		env.mustGit(otherRepo, nil, "config", "user.name", "Bob")
		env.mustGit(otherRepo, nil, "config", "user.email", "bob@example.com")

		payload, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": "git -C " + filepath.ToSlash(otherRepo) + ` commit -m "x"`},
			"cwd":             env.repoDir,
			"model":           "anthropic/claude-sonnet-5.5",
		})
		code, _, _ := runHarnessHookDirect(t, env.repoDir, nil, string(payload), "claude")
		if code != 0 {
			t.Fatalf("unexpected exit %d", code)
		}

		if _, ok := readRepoSession(t, env.repoDir); ok {
			t.Fatal("base repo should not get by-session.json when git -C targets other repo")
		}
		otherMeta, ok := readRepoSession(t, otherRepo)
		if !ok || len(otherMeta.Implementers) != 1 {
			t.Fatalf("other repo missing session: ok=%v meta=%+v", ok, otherMeta)
		}
	})

	t.Run("chained_multi_git_dash_c_seeds_all_repos", func(t *testing.T) {
		env := newTestRepo(t)
		env.applyProcessEnv(nil)

		repo1 := filepath.Join(env.rootDir, "repo-one")
		repo2 := filepath.Join(env.rootDir, "repo-two")
		for _, r := range []string{repo1, repo2} {
			if err := os.MkdirAll(r, 0o755); err != nil {
				t.Fatal(err)
			}
			env.mustGit(r, nil, "init", "-b", "main")
			env.mustGit(r, nil, "config", "user.name", "Bob")
			env.mustGit(r, nil, "config", "user.email", "bob@example.com")
		}

		cmd := "git -C " + filepath.ToSlash(repo1) + " commit -m a && git -C " + filepath.ToSlash(repo2) + " commit -m b"
		payload, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": cmd},
			"cwd":             env.repoDir,
			"model":           "anthropic/claude-sonnet-5.5",
		})
		code, out, errOut := runHarnessHookDirect(t, env.repoDir, nil, string(payload), "claude")
		if code != 0 || errOut != "" {
			t.Fatalf("chained git -C hook failed: code=%d err=%q out=%s", code, errOut, out)
		}
		wantRewritten := "git -C " + filepath.ToSlash(repo1) + " by commit -m a && git -C " + filepath.ToSlash(repo2) + " by commit -m b"
		if !strings.Contains(out, mustJSONQuote(wantRewritten)) {
			t.Fatalf("expected both chained commits rewritten to %q, got:\n%s", wantRewritten, out)
		}

		if _, ok := readRepoSession(t, env.repoDir); ok {
			t.Fatal("base repo should not get by-session.json when all git -C target other repos")
		}
		for _, r := range []string{repo1, repo2} {
			meta, ok := readRepoSession(t, r)
			if !ok || len(meta.Implementers) != 1 || meta.Implementers[0] != "anthropic/claude-sonnet-5.5" {
				t.Fatalf("repo %s missing expected session: ok=%v meta=%+v", r, ok, meta)
			}
		}
	})

	t.Run("help_flag_bypass_regression_runtime", func(t *testing.T) {
		for _, tc := range []struct {
			name    string
			command string
			wantHit bool
		}{
			{name: "msg_dash_h", command: `git commit -m "-h"`, wantHit: true},
			{name: "am_dash_h", command: `git commit -am "-h"`, wantHit: true},
			{name: "msg_dash_dash_help", command: `git commit -m "--help"`, wantHit: true},
			{name: "file_dash_dash_help", command: `git commit -F --help`, wantHit: true},
			{name: "long_message_dash_h", command: `git commit --message "-h"`, wantHit: true},
			{name: "genuine_dash_dash_help", command: `git commit --help`, wantHit: false},
			{name: "genuine_dash_h", command: `git commit -h`, wantHit: false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				env := newTestRepo(t)
				env.applyProcessEnv(nil)
				payload, _ := json.Marshal(map[string]any{
					"hook_event_name": "PreToolUse",
					"tool_name":       "Bash",
					"tool_input":      map[string]any{"command": tc.command},
					"cwd":             env.repoDir,
					"model":           "anthropic/claude-sonnet-5.5",
				})
				code, out, errOut := runHarnessHookDirect(t, env.repoDir, nil, string(payload), "claude")
				if code != 0 || errOut != "" {
					t.Fatalf("unexpected error: code=%d err=%q out=%s", code, errOut, out)
				}
				_, ok := readRepoSession(t, env.repoDir)
				if tc.wantHit {
					if !strings.Contains(out, `"updatedInput"`) || !strings.Contains(out, "by commit") {
						t.Fatalf("expected %q to be intercepted & rewritten, got out=%q", tc.command, out)
					}
					if !ok {
						t.Fatalf("expected %q to create by-session.json", tc.command)
					}
				} else {
					if out != "" || ok {
						t.Fatalf("expected genuine help %q to be allowed silently without session, got out=%q sess=%v", tc.command, out, ok)
					}
				}
			})
		}
	})
}

func TestHarnessHookBoundaryAndErrors(t *testing.T) {
	t.Run("malformed_empty_null_stdin_safe", func(t *testing.T) {
		env := newTestRepo(t)
		env.applyProcessEnv(nil)

		for _, in := range []string{"", "   \n", "{broken json", "null", "{}"} {
			code, out, errOut := runHarnessHookDirect(t, env.repoDir, nil, in, "claude")
			if code != 0 || errOut != "" || strings.Contains(strings.ToLower(out), "deny") {
				t.Fatalf("unexpected result on stdin %q: code=%d out=%q err=%q", in, code, out, errOut)
			}
			if _, ok := readRepoSession(t, env.repoDir); ok {
				t.Fatalf("stdin %q unexpectedly created by-session.json", in)
			}
		}
	})

	t.Run("non_git_dir_fails_open", func(t *testing.T) {
		nonGit := t.TempDir()
		payload := `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"git commit -m x"},"cwd":` + mustJSONQuote(nonGit) + `,"model":"anthropic/claude-sonnet-5.5"}`
		code, out, errOut := runHarnessHookDirect(t, nonGit, nil, payload, "claude")
		if code != 0 || out != "" || errOut != "" {
			t.Fatalf("non-git dir expected silent allow, got code=%d out=%q err=%q", code, out, errOut)
		}
	})

	t.Run("corrupt_session_blocks_without_overwrite", func(t *testing.T) {
		env := newTestRepo(t)
		env.applyProcessEnv(nil)
		repo, err := git.Discover(env.repoDir)
		if err != nil {
			t.Fatal(err)
		}
		sp, err := repo.SessionPath()
		if err != nil {
			t.Fatal(err)
		}
		const corrupt = "{broken session"
		if err := os.WriteFile(sp, []byte(corrupt), 0o644); err != nil {
			t.Fatal(err)
		}

		payload := `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"git commit -m x"},"cwd":` + mustJSONQuote(env.repoDir) + `,"model":"anthropic/claude-sonnet-5.5"}`
		code, out, _ := runHarnessHookDirect(t, env.repoDir, nil, payload, "claude")
		if code != 0 || !strings.Contains(out, `"deny"`) {
			t.Fatalf("expected deny on corrupt session, got code=%d out=%s", code, out)
		}
		after, err := os.ReadFile(sp)
		if err != nil || string(after) != corrupt {
			t.Fatalf("corrupt session file was modified: %q", string(after))
		}
	})

	t.Run("cli_errors_and_help_zero_forbidden", func(t *testing.T) {
		dir := t.TempDir()
		for _, args := range [][]string{
			{"unknown-agent"},
			{},
			{"claude", "extra"},
			{"--unknown-flag", "claude"},
		} {
			code, _, errOut := runHarnessHookDirect(t, dir, nil, "", args...)
			if code != 1 || strings.TrimSpace(errOut) == "" {
				t.Fatalf("args %v expected exit 1 + stderr, got code=%d err=%q", args, code, errOut)
			}
		}

		for _, args := range [][]string{
			{"--help"},
			{"-h"},
			{"help"},
		} {
			code, out, _ := runHarnessHookDirect(t, dir, nil, "", args...)
			if code != 0 || !strings.Contains(out, "harness-hook") {
				t.Fatalf("help args %v expected exit 0 + usage, got code=%d out=%q", args, code, out)
			}
		}
	})

	t.Run("compiled_binary_setup_with_hooks_and_commit", func(t *testing.T) {
		env := newTestRepo(t)
		binPath := ensureTestBinary(t)
		env.applyProcessEnv(nil)

		setupCmd := exec.Command(binPath, "setup", "--with-hooks", "--project", "--agent", "claude", "--yes")
		setupCmd.Dir = env.repoDir
		if out, err := setupCmd.CombinedOutput(); err != nil {
			t.Fatalf("setup --with-hooks failed: %v\n%s", err, out)
		}
		settingsBytes, err := os.ReadFile(filepath.Join(env.repoDir, ".claude", "settings.json"))
		if err != nil {
			t.Fatalf("read .claude/settings.json: %v", err)
		}
		if !strings.Contains(string(settingsBytes), "git-by harness-hook claude") {
			t.Fatalf("unexpected settings.json:\n%s", settingsBytes)
		}

		// Execute `git by harness-hook claude` via compiled binary and verify rewritten `git by commit` works.
		payload := `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"git commit -m \"feat: hook\""},"cwd":` + mustJSONQuote(env.repoDir) + `,"model":"anthropic/claude-sonnet-5.5"}`
		hookCmd := exec.Command(binPath, "harness-hook", "claude")
		hookCmd.Dir = env.repoDir
		hookCmd.Stdin = strings.NewReader(payload)
		hookOut, err := hookCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("compiled binary harness-hook failed: %v\n%s", err, hookOut)
		}
		if !strings.Contains(string(hookOut), `git by commit -m`) {
			t.Fatalf("expected rewritten command in stdout, got:\n%s", hookOut)
		}

		env.writeFile(env.repoDir, "main.go", "package main\nfunc main() {}\n")
		env.mustGit(env.repoDir, nil, "add", "main.go")
		env.mustRunApp(env.repoDir, nil, "commit", "-m", "feat: from hook")

		if _, ok := readRepoSession(t, env.repoDir); ok {
			t.Fatal("expected git by commit to clear by-session.json")
		}
		body := env.mustGit(env.repoDir, nil, "log", "-1", "--format=%B")
		if !strings.Contains(body, "Assisted-by: claude-code:claude-sonnet-5.5") {
			t.Fatalf("commit missing Assisted-by trailer:\n%s", body)
		}
	})
}

func mustJSONQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestHarnessHook_BypassVectors(t *testing.T) {
	t.Run("cd_subrepo_from_nongit_and_enclosing_parent", func(t *testing.T) {
		parent := t.TempDir()
		mainRepo := filepath.Join(parent, "main-repo")
		subRepo := filepath.Join(mainRepo, "sub-repo")
		standaloneSub := filepath.Join(parent, "standalone-sub")

		for _, dir := range []string{mainRepo, subRepo, standaloneSub} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("git", "init", "-b", "main")
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git init %s: %v\n%s", dir, err, out)
			}
			for _, cfg := range [][]string{{"user.name", "Alice"}, {"user.email", "alice@example.com"}} {
				c := exec.Command("git", append([]string{"config"}, cfg...)...)
				c.Dir = dir
				if out, err := c.CombinedOutput(); err != nil {
					t.Fatalf("git config %s: %v\n%s", dir, err, out)
				}
			}
		}

		// Case 1: cd standalone-sub && git commit from non-git parent
		p1, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": `cd standalone-sub && git commit -m "sub"`},
			"cwd":             parent,
			"model":           "anthropic/claude-sonnet-5.5",
		})
		code1, out1, err1 := runHarnessHookDirect(t, parent, nil, string(p1), "claude")
		if code1 != 0 || err1 != "" || !strings.Contains(out1, `"updatedInput"`) || !strings.Contains(out1, "git by commit") {
			t.Fatalf("cd from non-git parent failed to rewrite: code=%d err=%q out=%s", code1, err1, out1)
		}
		if meta, ok := readRepoSession(t, standaloneSub); !ok || len(meta.Implementers) == 0 {
			t.Fatalf("standalone-sub missing by-session.json: ok=%v meta=%+v", ok, meta)
		}

		// Case 2: cd sub-repo && git commit from enclosing main-repo (must NOT pollute main-repo)
		p2, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": `cd sub-repo && git commit -m "nested"`},
			"cwd":             mainRepo,
			"model":           "anthropic/claude-sonnet-5.5",
		})
		code2, out2, err2 := runHarnessHookDirect(t, mainRepo, nil, string(p2), "claude")
		if code2 != 0 || err2 != "" || !strings.Contains(out2, `"updatedInput"`) {
			t.Fatalf("cd into nested sub-repo failed: code=%d err=%q out=%s", code2, err2, out2)
		}
		if _, ok := readRepoSession(t, mainRepo); ok {
			t.Fatal("enclosing main-repo must NOT get by-session.json when command cd'd into sub-repo")
		}
		if meta, ok := readRepoSession(t, subRepo); !ok || len(meta.Implementers) == 0 {
			t.Fatalf("nested sub-repo missing by-session.json: ok=%v meta=%+v", ok, meta)
		}

		// Case 3: Subshell (cd sub-repo) && git commit -m x from main-repo must NOT attribute sub-repo;
		// instead git commit runs in main-repo.
		mainRepo2 := filepath.Join(parent, "main-repo2")
		subRepo2 := filepath.Join(mainRepo2, "sub-repo2")
		for _, dir := range []string{mainRepo2, subRepo2} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			_ = exec.Command("git", "-C", dir, "init", "-b", "main").Run()
		}
		p3, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": `(cd sub-repo2) && git commit -m "outer"`},
			"cwd":             mainRepo2,
			"model":           "anthropic/claude-sonnet-5.5",
		})
		code3, out3, _ := runHarnessHookDirect(t, mainRepo2, nil, string(p3), "claude")
		if code3 != 0 || !strings.Contains(out3, `"updatedInput"`) {
			t.Fatalf("post-subshell commit failed: code=%d out=%s", code3, out3)
		}
		if _, ok := readRepoSession(t, subRepo2); ok {
			t.Fatal("sub-repo2 must NOT be mutated after subshell exited")
		}
		if _, ok := readRepoSession(t, mainRepo2); !ok {
			t.Fatal("main-repo2 should receive by-session.json after subshell exited")
		}

		// Case 4: Dynamic cd $DIR && git commit must block deterministically without polluting main-repo.
		mainRepo3 := filepath.Join(parent, "main-repo3")
		_ = os.MkdirAll(mainRepo3, 0o755)
		_ = exec.Command("git", "-C", mainRepo3, "init", "-b", "main").Run()
		for _, dynCmd := range []string{
			`cd $DIR && git commit -m "dyn"`,
			`pushd "$TARGET" && git commit -m "dyn"`,
			`cd && git commit -m "home"`,
		} {
			pd, _ := json.Marshal(map[string]any{
				"hook_event_name": "PreToolUse",
				"tool_name":       "Bash",
				"tool_input":      map[string]any{"command": dynCmd},
				"cwd":             mainRepo3,
				"model":           "anthropic/claude-sonnet-5.5",
			})
			cCode, cOut, _ := runHarnessHookDirect(t, mainRepo3, nil, string(pd), "claude")
			if cCode != 0 || !strings.Contains(cOut, `"deny"`) || strings.Contains(cOut, "updatedInput") {
				t.Fatalf("dynamic cd %q should deny without rewrite, got code=%d out=%s", dynCmd, cCode, cOut)
			}
			if _, ok := readRepoSession(t, mainRepo3); ok {
				t.Fatalf("dynamic cd %q polluted main-repo3 session", dynCmd)
			}
		}

		// Case 5: Subshell (cd standalone-sub && git commit) from non-git parent blocks deterministically
		// and writes session to standalone-sub (not parent).
		sub4 := filepath.Join(parent, "sub4")
		_ = os.MkdirAll(sub4, 0o755)
		_ = exec.Command("git", "-C", sub4, "init", "-b", "main").Run()
		p5, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": `(cd sub4 && git commit -m "subshell")`},
			"cwd":             parent,
			"model":           "anthropic/claude-sonnet-5.5",
		})
		code5, out5, _ := runHarnessHookDirect(t, parent, nil, string(p5), "claude")
		if code5 != 0 || !strings.Contains(out5, `"deny"`) || strings.Contains(out5, "updatedInput") {
			t.Fatalf("subshell cd+commit expected deny without rewrite, got code=%d out=%s", code5, out5)
		}
		if _, ok := readRepoSession(t, sub4); !ok {
			t.Fatal("subshell cd+commit should discover and seed sub4 session")
		}
	})

	t.Run("git_dir_flag_and_env_targeting", func(t *testing.T) {
		parent := t.TempDir()
		mainRepo := filepath.Join(parent, "main")
		subRepo := filepath.Join(parent, "sub")
		for _, dir := range []string{mainRepo, subRepo} {
			_ = os.MkdirAll(dir, 0o755)
			_ = exec.Command("git", "-C", dir, "init", "-b", "main").Run()
		}

		for _, cmdStr := range []string{
			`git --git-dir=sub/.git commit -m "flag-eq"`,
			`git --git-dir sub/.git commit -m "flag-space"`,
			`GIT_DIR=sub/.git git commit -m "env"`,
			`env GIT_DIR=sub/.git git commit -m "env-wrapper"`,
		} {
			// Clear any previous session in sub/.git.
			_ = os.Remove(filepath.Join(subRepo, ".git", "by-session.json"))
			_ = os.Remove(filepath.Join(mainRepo, ".git", "by-session.json"))

			payload, _ := json.Marshal(map[string]any{
				"hook_event_name": "PreToolUse",
				"tool_name":       "Bash",
				"tool_input":      map[string]any{"command": cmdStr},
				"cwd":             parent,
				"model":           "anthropic/claude-sonnet-5.5",
			})
			code, out, _ := runHarnessHookDirect(t, parent, nil, string(payload), "claude")
			if code != 0 || !strings.Contains(out, `"updatedInput"`) || !strings.Contains(out, "by commit") {
				t.Fatalf("%q expected rewrite, got code=%d out=%s", cmdStr, code, out)
			}
			if _, ok := readRepoSession(t, subRepo); !ok {
				t.Fatalf("%q did not seed sub/.git/by-session.json", cmdStr)
			}
		}

		// From mainRepo, GIT_DIR=../sub/.git must NOT pollute mainRepo.
		_ = os.Remove(filepath.Join(subRepo, ".git", "by-session.json"))
		_ = os.Remove(filepath.Join(mainRepo, ".git", "by-session.json"))
		pRel, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": `GIT_DIR=../sub/.git git commit -m "rel"`},
			"cwd":             mainRepo,
			"model":           "anthropic/claude-sonnet-5.5",
		})
		codeRel, outRel, _ := runHarnessHookDirect(t, mainRepo, nil, string(pRel), "claude")
		if codeRel != 0 || !strings.Contains(outRel, `"updatedInput"`) {
			t.Fatalf("relative GIT_DIR failed: code=%d out=%s", codeRel, outRel)
		}
		if _, ok := readRepoSession(t, mainRepo); ok {
			t.Fatal("mainRepo must NOT get by-session.json when GIT_DIR targets ../sub/.git")
		}
		if _, ok := readRepoSession(t, subRepo); !ok {
			t.Fatal("subRepo missing by-session.json for GIT_DIR=../sub/.git")
		}
	})

	t.Run("backtick_and_double_quoted_subshell_blocked", func(t *testing.T) {
		env := newTestRepo(t)
		env.applyProcessEnv(nil)

		for _, blockedCmd := range []string{
			"echo `git commit -m bt`",
			"echo \"`git commit -m bt`\"",
			"FOO=`git commit -m bt`",
			"echo \"$(git commit -m dq)\"",
		} {
			det := analyzeCommand(blockedCmd, 0)
			if !det.matched || det.canRewrite {
				t.Fatalf("analyzeCommand(%q) = %+v, want matched=true canRewrite=false", blockedCmd, det)
			}
			payload, _ := json.Marshal(map[string]any{
				"hook_event_name": "PreToolUse",
				"tool_name":       "Bash",
				"tool_input":      map[string]any{"command": blockedCmd},
				"cwd":             env.repoDir,
				"model":           "anthropic/claude-sonnet-5.5",
			})
			code, out, _ := runHarnessHookDirect(t, env.repoDir, nil, string(payload), "claude")
			if code != 0 || !strings.Contains(out, `"deny"`) || strings.Contains(out, "updatedInput") {
				t.Fatalf("%q expected deny without rewrite, got code=%d out=%s", blockedCmd, code, out)
			}
		}

		// Legitimate backtick inside -m and single-quoted literal backtick stay handled properly.
		legitDet := analyzeCommand("git commit -m \"`date`\"", 0)
		if !legitDet.matched || !legitDet.canRewrite || legitDet.rewritten != "git by commit -m \"`date`\"" {
			t.Fatalf("legitimate backtick in -m broken: %+v", legitDet)
		}
		ignoredDet := analyzeCommand("echo '`git commit -m literal`'", 0)
		if ignoredDet.matched {
			t.Fatalf("single-quoted backtick should be ignored, got %+v", ignoredDet)
		}
	})

	t.Run("oversized_payload_handled_safely_and_fails_closed", func(t *testing.T) {
		env := newTestRepo(t)
		env.applyProcessEnv(nil)

		// 1.5 MiB valid JSON payload must NOT be silently ignored due to >1 MiB cap.
		bigMsg := strings.Repeat("A", (1<<20)+512*1024)
		bigPayload, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": `git commit -m "` + bigMsg + `"`},
			"cwd":             env.repoDir,
			"model":           "anthropic/claude-sonnet-5.5",
		})
		codeBig, outBig, _ := runHarnessHookDirect(t, env.repoDir, nil, string(bigPayload), "claude")
		if codeBig != 0 || !strings.Contains(outBig, `"updatedInput"`) || !strings.Contains(outBig, "git by commit") {
			t.Fatalf("1.5 MiB valid payload should be rewritten, got code=%d len(out)=%d", codeBig, len(outBig))
		}
		if _, ok := readRepoSession(t, env.repoDir); !ok {
			t.Fatal("1.5 MiB valid payload did not create by-session.json")
		}

		// >16 MiB payload must fail-closed (deny/block), NOT silent exit 0.
		huge := `{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"git commit -m \"` + strings.Repeat("B", (16<<20)+1024) + `\""}}`
		codeHuge, outHuge, _ := runHarnessHookDirect(t, env.repoDir, nil, huge, "claude")
		if codeHuge != 0 || !strings.Contains(outHuge, `"deny"`) {
			t.Fatalf(">16 MiB payload should fail-closed with deny, got code=%d out=%s", codeHuge, outHuge)
		}
		codeGeneric, _, errGeneric := runHarnessHookDirect(t, env.repoDir, nil, huge, "generic")
		if codeGeneric != 2 || strings.TrimSpace(errGeneric) == "" {
			t.Fatalf(">16 MiB generic payload should exit 2 with stderr, got code=%d err=%q", codeGeneric, errGeneric)
		}
	})
}

func TestHarnessHook_CompoundControlFlowWrappersGitDirAndHeredocs(t *testing.T) {
	t.Run("brace_groups_and_negation", func(t *testing.T) {
		parent := t.TempDir()
		mainRepo := filepath.Join(parent, "main-repo")
		subRepo := filepath.Join(mainRepo, "sub-repo")
		extSub := filepath.Join(parent, "ext-sub")
		for _, dir := range []string{mainRepo, subRepo, extSub} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			_ = exec.Command("git", "-C", dir, "init", "-b", "main").Run()
		}

		// 1. { git commit -m "x"; } in mainRepo -> rewrites cleanly and seeds mainRepo.
		pBrace, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": `{ git commit -m "x"; }`},
			"cwd":             mainRepo,
			"model":           "anthropic/claude-sonnet-5.5",
		})
		code, out, _ := runHarnessHookDirect(t, mainRepo, nil, string(pBrace), "claude")
		if code != 0 || !strings.Contains(out, `"updatedInput"`) || !strings.Contains(out, mustJSONQuote(`{ git by commit -m "x"; }`)) {
			t.Fatalf("brace group rewrite unexpected: code=%d out=%s", code, out)
		}
		if _, ok := readRepoSession(t, mainRepo); !ok {
			t.Fatal("brace group did not seed mainRepo session")
		}

		// 2. { cd sub-repo && git commit -m "x"; } from mainRepo must target sub-repo ONLY (never pollute main-repo).
		_ = os.Remove(filepath.Join(mainRepo, ".git", "by-session.json"))
		_ = os.Remove(filepath.Join(subRepo, ".git", "by-session.json"))
		pBraceSub, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": `{ cd sub-repo && git commit -m "x"; }`},
			"cwd":             mainRepo,
			"model":           "anthropic/claude-sonnet-5.5",
		})
		code2, out2, _ := runHarnessHookDirect(t, mainRepo, nil, string(pBraceSub), "claude")
		if code2 != 0 || !strings.Contains(out2, `"updatedInput"`) {
			t.Fatalf("brace group sub-repo unexpected: code=%d out=%s", code2, out2)
		}
		if _, ok := readRepoSession(t, mainRepo); ok {
			t.Fatal("brace group cd sub-repo polluted main-repo by-session.json")
		}
		if _, ok := readRepoSession(t, subRepo); !ok {
			t.Fatal("brace group cd sub-repo did not seed sub-repo by-session.json")
		}

		// 3. { cd ext-sub && git commit -m "x"; } from non-git parent -> targets ext-sub.
		pBraceExt, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": `{ cd ext-sub && git commit -m "x"; }`},
			"cwd":             parent,
			"model":           "anthropic/claude-sonnet-5.5",
		})
		code3, out3, _ := runHarnessHookDirect(t, parent, nil, string(pBraceExt), "claude")
		if code3 != 0 || !strings.Contains(out3, `"updatedInput"`) {
			t.Fatalf("brace group from non-git parent failed: code=%d out=%s", code3, out3)
		}
		if _, ok := readRepoSession(t, extSub); !ok {
			t.Fatal("brace group from non-git parent did not seed ext-sub")
		}

		// 4. ! git commit -m "x" -> rewrites cleanly.
		_ = os.Remove(filepath.Join(mainRepo, ".git", "by-session.json"))
		pNeg, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": `! git commit -m "x"`},
			"cwd":             mainRepo,
			"model":           "anthropic/claude-sonnet-5.5",
		})
		code4, out4, _ := runHarnessHookDirect(t, mainRepo, nil, string(pNeg), "claude")
		if code4 != 0 || !strings.Contains(out4, mustJSONQuote(`! git by commit -m "x"`)) {
			t.Fatalf("negated git commit rewrite unexpected: code=%d out=%s", code4, out4)
		}
	})

	t.Run("compound_control_flow_and_wrappers_fail_closed_no_session_pollution", func(t *testing.T) {
		parent := t.TempDir()
		mainRepo := filepath.Join(parent, "main")
		subRepo := filepath.Join(mainRepo, "sub_repo")
		for _, dir := range []string{mainRepo, subRepo} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			_ = exec.Command("git", "-C", dir, "init", "-b", "main").Run()
		}

		vectors := []string{
			`if true; then git commit -m "x"; fi`,
			`if false; then echo ok; else git commit -m x; fi`,
			`if true; then cd sub_repo && git commit -m "x"; fi`,
			`if false; then cd sub_repo; fi; git commit -m "x"`,
			`for i in 1; do git commit -m x; done`,
			`for d in sub_repo; do cd $d && git commit -m "x"; done`,
			`while false; do git commit -m x; done`,
			`until true; do git commit -m x; done`,
			`case "$x" in a) git commit -m x;; esac`,
			`eval "git commit -m x"`,
			`eval git commit -m x`,
			`bash -ce "git commit -m x"`,
			`sh -xc "git commit -m x"`,
			`bash -o errexit -c "git commit -m x"`,
			`sh +e -c "git commit -m x"`,
			`pwsh -NoProfile -Command git commit -m x`,
			`powershell -Command "git commit -m x"`,
			`cmd /c "git commit -m x"`,
			`cmd.exe /c git commit -m x`,
			`cmd /k "git commit -m x"`,
			`sh -c 'bash -c "echo \"$(git commit -m deep)\""'`,
			"echo `git commit -m deep`",
			`bash -c -e "git commit -m x"`,
			`bash -c -- "git commit -m x"`,
			`sh -c -x "git commit -m x"`,
			`bash -c -o errexit -- "git commit -m x"`,
			`bash -co errexit "git commit -m x"`,
			`bash -c "git commit -m x" arg0 arg1`,
			`(case "$x" in a) git commit -m x;; esac)`,
			`(case "$x" in (a|b) git commit -m x;; esac)`,
			`(case "$x" in a) cd sub_repo && git commit -m x;; esac)`,
			`(case "$x" in a) (cd sub_repo && git commit -m x);; esac)`,
			`(case "$x" in a) echo ok;; b) git commit -m x;;& esac)`,
			`(case "$x" in a) git commit -m x; esac)`,
			`(case "$x" in a) cd sub_repo;; esac; git commit -m x)`,
			`echo $(case x in a) git commit -m x;; esac)`,
			`echo "$(case x in a) git commit -m x;; esac)"`,
			`echo "$(case "$x" in (a|b) git commit -m x;; esac)"`,
			`echo $(case "$x" in a) echo ok;; b) git commit -m x;; esac)`,
		}

		for _, cmdStr := range vectors {
			_ = os.Remove(filepath.Join(mainRepo, ".git", "by-session.json"))
			_ = os.Remove(filepath.Join(subRepo, ".git", "by-session.json"))

			payload, _ := json.Marshal(map[string]any{
				"hook_event_name": "PreToolUse",
				"tool_name":       "Bash",
				"tool_input":      map[string]any{"command": cmdStr},
				"cwd":             mainRepo,
				"model":           "anthropic/claude-sonnet-5.5",
			})
			code, out, _ := runHarnessHookDirect(t, mainRepo, nil, string(payload), "claude")
			if code != 0 || !strings.Contains(out, `"deny"`) || strings.Contains(out, "updatedInput") {
				t.Fatalf("vector %q expected deny without rewrite, got code=%d out=%s", cmdStr, code, out)
			}
			if _, ok := readRepoSession(t, mainRepo); ok {
				t.Fatalf("vector %q polluted mainRepo by-session.json", cmdStr)
			}
			if _, ok := readRepoSession(t, subRepo); ok {
				t.Fatalf("vector %q polluted subRepo by-session.json", cmdStr)
			}
		}
	})

	t.Run("git_dir_non_git_subdir_no_upward_pollution", func(t *testing.T) {
		env := newTestRepo(t)
		env.applyProcessEnv(nil)
		plainSub := filepath.Join(env.repoDir, "plain_subdir")
		if err := os.MkdirAll(plainSub, 0o755); err != nil {
			t.Fatal(err)
		}

		for _, cmdStr := range []string{
			`git --git-dir=plain_subdir commit -m "x"`,
			`GIT_DIR=plain_subdir git commit -m "x"`,
		} {
			payload, _ := json.Marshal(map[string]any{
				"hook_event_name": "PreToolUse",
				"tool_name":       "Bash",
				"tool_input":      map[string]any{"command": cmdStr},
				"cwd":             env.repoDir,
				"model":           "anthropic/claude-sonnet-5.5",
			})
			code, out, _ := runHarnessHookDirect(t, env.repoDir, nil, string(payload), "claude")
			if code != 0 || strings.Contains(out, "updatedInput") {
				t.Fatalf("non-git --git-dir %q should not rewrite, got code=%d out=%s", cmdStr, code, out)
			}
			if _, ok := readRepoSession(t, env.repoDir); ok {
				t.Fatalf("non-git --git-dir %q polluted enclosing repo by-session.json", cmdStr)
			}
		}

		// Linked worktree .git gitfile via --git-dir=wt/.git still targets the linked worktree.
		env.writeFile(env.repoDir, "f.txt", "1\n")
		env.mustGit(env.repoDir, nil, "add", "f.txt")
		env.mustGit(env.repoDir, nil, "commit", "-m", "init")
		wtDir := filepath.Join(env.rootDir, "wt-gd")
		env.mustGit(env.repoDir, nil, "worktree", "add", "-b", "wt-gd", wtDir)

		pWT, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input":      map[string]any{"command": "git --git-dir=" + filepath.ToSlash(filepath.Join(wtDir, ".git")) + ` commit -m "wt"`},
			"cwd":             env.repoDir,
			"model":           "anthropic/claude-sonnet-5.5",
		})
		codeWT, outWT, _ := runHarnessHookDirect(t, env.repoDir, nil, string(pWT), "claude")
		if codeWT != 0 || !strings.Contains(outWT, `"updatedInput"`) {
			t.Fatalf("linked worktree --git-dir failed: code=%d out=%s", codeWT, outWT)
		}
		if _, ok := readRepoSession(t, env.repoDir); ok {
			t.Fatal("linked worktree --git-dir polluted main repo")
		}
		if _, ok := readRepoSession(t, wtDir); !ok {
			t.Fatal("linked worktree --git-dir did not seed worktree session")
		}
	})

	t.Run("heredocs_ignored_for_non_shell_and_blocked_for_shell", func(t *testing.T) {
		env := newTestRepo(t)
		env.applyProcessEnv(nil)

		for _, benign := range []string{
			"cat <<EOF\ngit commit -m not_a_cmd\nEOF",
			"cat <<-EOF\n\tgit commit -m indented\n\tEOF",
			"cat <<'EOF'\ngit commit -m quoted\nEOF",
			"cat <<\"EOF\"\ngit commit -m dquoted\nEOF",
		} {
			payload, _ := json.Marshal(map[string]any{
				"hook_event_name": "PreToolUse",
				"tool_name":       "Bash",
				"tool_input":      map[string]any{"command": benign},
				"cwd":             env.repoDir,
				"model":           "anthropic/claude-sonnet-5.5",
			})
			code, out, errOut := runHarnessHookDirect(t, env.repoDir, nil, string(payload), "claude")
			if code != 0 || out != "" || errOut != "" {
				t.Fatalf("benign heredoc %q expected silent allow, got code=%d out=%q err=%q", benign, code, out, errOut)
			}
			if _, ok := readRepoSession(t, env.repoDir); ok {
				t.Fatalf("benign heredoc %q created by-session.json", benign)
			}
		}

		// Non-shell heredoc followed by real git commit rewrites ONLY the real git commit.
		mixed := "cat <<EOF > msg.txt && git commit -F msg.txt\ngit commit -m fake\nEOF"
		detMixed := analyzeCommand(mixed, 0)
		wantMixed := "cat <<EOF > msg.txt && git by commit -F msg.txt\ngit commit -m fake\nEOF"
		if !detMixed.matched || !detMixed.canRewrite || detMixed.rewritten != wantMixed {
			t.Fatalf("mixed heredoc rewrite = %+v, want %q", detMixed, wantMixed)
		}

		// Shell interpreter heredocs must block deterministically without writing session.
		for _, shellHD := range []string{
			"sh <<EOF\ngit commit -m x\nEOF",
			"bash -s <<'EOF'\ngit commit -m x\nEOF",
			"cat <<EOF | bash\ngit commit -m x\nEOF",
		} {
			payload, _ := json.Marshal(map[string]any{
				"hook_event_name": "PreToolUse",
				"tool_name":       "Bash",
				"tool_input":      map[string]any{"command": shellHD},
				"cwd":             env.repoDir,
				"model":           "anthropic/claude-sonnet-5.5",
			})
			code, out, _ := runHarnessHookDirect(t, env.repoDir, nil, string(payload), "claude")
			if code != 0 || !strings.Contains(out, `"deny"`) || strings.Contains(out, "updatedInput") {
				t.Fatalf("shell heredoc %q expected deny without rewrite, got code=%d out=%s", shellHD, code, out)
			}
			if _, ok := readRepoSession(t, env.repoDir); ok {
				t.Fatalf("shell heredoc %q polluted by-session.json", shellHD)
			}
		}
	})

	t.Run("posix_c_flags_and_case_subshell_preservation", func(t *testing.T) {
		parent := t.TempDir()
		mainRepo := filepath.Join(parent, "main")
		subRepo := filepath.Join(mainRepo, "sub_repo")
		for _, dir := range []string{mainRepo, subRepo} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			_ = exec.Command("git", "-C", dir, "init", "-b", "main").Run()
		}

		// Non-commit commands with -c + flags or case inside $(...) must remain silent allow with no session.
		for _, benign := range []string{
			`bash -c -e "echo git commit"`,
			`bash -c -- "git status"`,
			`sh -c -x "echo ok"`,
			`echo "$(case x in a) echo ok;; esac)"`,
			`(case "$x" in a) echo ok;; esac)`,
		} {
			payload, _ := json.Marshal(map[string]any{
				"hook_event_name": "PreToolUse",
				"tool_name":       "Bash",
				"tool_input":      map[string]any{"command": benign},
				"cwd":             mainRepo,
				"model":           "anthropic/claude-sonnet-5.5",
			})
			code, out, errOut := runHarnessHookDirect(t, mainRepo, nil, string(payload), "claude")
			if code != 0 || out != "" || errOut != "" {
				t.Fatalf("benign %q expected silent allow, got code=%d out=%q err=%q", benign, code, out, errOut)
			}
			if _, ok := readRepoSession(t, mainRepo); ok {
				t.Fatalf("benign %q created mainRepo by-session.json", benign)
			}
		}

		// Subshell `(git commit -m x)` and `(cd sub_repo && git commit -m x)` preserve existing behavior.
		pSub := mustHarnessClaudePayload(mainRepo, `(git commit -m x)`)
		code1, out1, _ := runHarnessHookDirect(t, mainRepo, nil, pSub, "claude")
		if code1 != 0 || !strings.Contains(out1, `"deny"`) || strings.Contains(out1, "updatedInput") {
			t.Fatalf("(git commit -m x) expected deny without rewrite, got code=%d out=%s", code1, out1)
		}
		if _, ok := readRepoSession(t, mainRepo); !ok {
			t.Fatal("(git commit -m x) should seed mainRepo by-session.json")
		}
		_ = os.Remove(filepath.Join(mainRepo, ".git", "by-session.json"))

		pSubCD := mustHarnessClaudePayload(mainRepo, `(cd sub_repo && git commit -m x)`)
		code2, out2, _ := runHarnessHookDirect(t, mainRepo, nil, pSubCD, "claude")
		if code2 != 0 || !strings.Contains(out2, `"deny"`) || strings.Contains(out2, "updatedInput") {
			t.Fatalf("(cd sub_repo && git commit -m x) expected deny without rewrite, got code=%d out=%s", code2, out2)
		}
		if _, ok := readRepoSession(t, mainRepo); ok {
			t.Fatal("(cd sub_repo && git commit -m x) must NOT pollute mainRepo")
		}
		if _, ok := readRepoSession(t, subRepo); !ok {
			t.Fatal("(cd sub_repo && git commit -m x) should seed sub_repo")
		}
		_ = os.Remove(filepath.Join(subRepo, ".git", "by-session.json"))

		// `(case "$x" in a) cd sub_repo;; esac) && git commit -m x` exits subshell cleanly before outer commit.
		pAfter := mustHarnessClaudePayload(mainRepo, `(case "$x" in a) cd sub_repo;; esac) && git commit -m x`)
		code3, out3, _ := runHarnessHookDirect(t, mainRepo, nil, pAfter, "claude")
		if code3 != 0 || !strings.Contains(out3, `"updatedInput"`) || !strings.Contains(out3, `git by commit -m x`) {
			t.Fatalf("post-case-subshell commit expected rewrite, got code=%d out=%s", code3, out3)
		}
		if _, ok := readRepoSession(t, subRepo); ok {
			t.Fatal("post-case-subshell commit must NOT pollute subRepo")
		}
		if _, ok := readRepoSession(t, mainRepo); !ok {
			t.Fatal("post-case-subshell commit should seed mainRepo")
		}
	})
}

func mustHarnessClaudePayload(cwd, cmd string) string {
	b, _ := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"tool_input":      map[string]any{"command": cmd},
		"cwd":             cwd,
		"model":           "anthropic/claude-sonnet-5.5",
	})
	return string(b)
}

func TestHarnessHook_Iter4AdversarialBypasses(t *testing.T) {
	t.Run("here_strings_clustered_flags_pwsh_env_escapes_deny_without_session", func(t *testing.T) {
		env := newTestRepo(t)
		env.applyProcessEnv(nil)

		denyVectors := []string{
			// (1a) Here-strings into shell interpreters
			`bash <<< "git commit -m x"`,
			`sh <<< 'git commit -m x'`,
			`env -i bash <<< "git commit -m x"`,
			`exec -a mysh bash <<< "git commit -m x"`,
			`nice -10 bash <<< "git commit -m x"`,
			`cat <<< "git commit -m x" | bash`,
			`bash <<< $'git commit -m x'`,
			// (1b) Clustered POSIX -o/-O + -c flags
			`bash -oc errexit "git commit -m x"`,
			`env -i bash -oc errexit "git commit -m x"`,
			`bash -Oc globstar "git commit -m x"`,
			`bash -eoc errexit "git commit -m x"`,
			`bash -oO errexit globstar -c "git commit -m x"`,
			// (1c) env -S / pwsh -WindowStyle / -w
			`env -S "git commit -m x"`,
			`env -S="git commit -m x"`,
			`env --split-string="git commit -m x"`,
			`env --split-string "git commit -m x"`,
			`env -S "bash -c 'git commit -m x'"`,
			`pwsh -WindowStyle Hidden -c "git commit -m x"`,
			`pwsh -w Hidden -c "git commit -m x"`,
			`pwsh -wd . -if Text -of Text -SettingsFile s.json -c "git commit -m x"`,
			// (1d) Backslash-escaped command/subcommand letters & arithmetic control flow
			`g\it commit -m x`,
			`git c\ommit -m x`,
			`g\it c\ommit -m x`,
			`\git commit -m x`,
			`git \commit -m x`,
			`b\ash -c "git commit -m x"`,
			"if (( a << 1 )); then git commit -m x; fi",
		}

		for _, cmdStr := range denyVectors {
			_ = os.Remove(filepath.Join(env.repoDir, ".git", "by-session.json"))
			code, out, errOut := runHarnessHookDirect(t, env.repoDir, nil, mustHarnessClaudePayload(env.repoDir, cmdStr), "claude")
			if code != 0 || errOut != "" {
				t.Fatalf("%q failed: code=%d err=%q out=%s", cmdStr, code, errOut, out)
			}
			if !strings.Contains(out, `"deny"`) || strings.Contains(out, "updatedInput") {
				t.Fatalf("%q expected deny without updatedInput, got:\n%s", cmdStr, out)
			}
			if _, ok := readRepoSession(t, env.repoDir); ok {
				t.Fatalf("%q unexpectedly wrote by-session.json", cmdStr)
			}
		}

		benignAllow := []string{
			`bash <<< "echo ok"`,
			`cat <<< "git commit -m x"`,
			`bash -oc errexit "echo ok"`,
			`env -S "echo ok"`,
			`pwsh -WindowStyle Hidden -c "echo ok"`,
		}
		for _, cmdStr := range benignAllow {
			code, out, errOut := runHarnessHookDirect(t, env.repoDir, nil, mustHarnessClaudePayload(env.repoDir, cmdStr), "claude")
			if code != 0 || out != "" || errOut != "" {
				t.Fatalf("benign %q expected silent allow, got code=%d out=%q err=%q", cmdStr, code, out, errOut)
			}
			if _, ok := readRepoSession(t, env.repoDir); ok {
				t.Fatalf("benign %q unexpectedly wrote by-session.json", cmdStr)
			}
		}
	})

	t.Run("wrappers_line_cont_attr_source_arithmetic_and_windows_paths_rewrite_cleanly", func(t *testing.T) {
		parent := t.TempDir()
		mainRepo := filepath.Join(parent, "main")
		subWin := filepath.Join(mainRepo, "sub", "win")
		for _, dir := range []string{mainRepo, subWin} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			_ = exec.Command("git", "-C", dir, "init", "-b", "main").Run()
		}

		rewriteCases := []struct {
			name        string
			cmd         string
			wantRewrite string
		}{
			{
				name:        "env_double_dash",
				cmd:         `env -- git commit -m x`,
				wantRewrite: `env -- git by commit -m x`,
			},
			{
				name:        "exec_dash_a",
				cmd:         `exec -a mygit git commit -m x`,
				wantRewrite: `exec -a mygit git by commit -m x`,
			},
			{
				name:        "nice_dash_10",
				cmd:         `nice -10 git commit -m x`,
				wantRewrite: `nice -10 git by commit -m x`,
			},
			{
				name:        "nice_adjustment_eq",
				cmd:         `nice --adjustment=10 git commit -m x`,
				wantRewrite: `nice --adjustment=10 git by commit -m x`,
			},
			{
				name:        "nice_adjustment_space",
				cmd:         `nice --adjustment 10 git commit -m x`,
				wantRewrite: `nice --adjustment 10 git by commit -m x`,
			},
			{
				name:        "nice_double_dash",
				cmd:         `nice -- git commit -m x`,
				wantRewrite: `nice -- git by commit -m x`,
			},
			{
				name:        "posix_line_continuation_lf",
				cmd:         "git \\\ncommit -m x",
				wantRewrite: "git \\\nby commit -m x",
			},
			{
				name:        "posix_line_continuation_crlf",
				cmd:         "git \\\r\ncommit -m x",
				wantRewrite: "git \\\r\nby commit -m x",
			},
			{
				name:        "git_attr_source_space",
				cmd:         `git --attr-source HEAD commit -m x`,
				wantRewrite: `git --attr-source HEAD by commit -m x`,
			},
			{
				name:        "git_attr_source_eq",
				cmd:         `git --attr-source=HEAD commit -m x`,
				wantRewrite: `git --attr-source=HEAD by commit -m x`,
			},
			{
				name:        "arithmetic_left_shift_before_commit",
				cmd:         "(( a << 1 ))\ngit commit -m x",
				wantRewrite: "(( a << 1 ))\ngit by commit -m x",
			},
			{
				name:        "windows_quoted_git_exe",
				cmd:         `"C:\Program Files\Git\bin\git.exe" commit -m x`,
				wantRewrite: `"C:\Program Files\Git\bin\git.exe" by commit -m x`,
			},
			{
				name:        "windows_dot_rel_git_exe",
				cmd:         `.\git.exe commit -m x`,
				wantRewrite: `.\git.exe by commit -m x`,
			},
		}

		for _, tc := range rewriteCases {
			t.Run(tc.name, func(t *testing.T) {
				_ = os.Remove(filepath.Join(mainRepo, ".git", "by-session.json"))
				code, out, errOut := runHarnessHookDirect(t, mainRepo, nil, mustHarnessClaudePayload(mainRepo, tc.cmd), "claude")
				if code != 0 || errOut != "" {
					t.Fatalf("%s failed: code=%d err=%q out=%s", tc.name, code, errOut, out)
				}
				if !strings.Contains(out, `"updatedInput"`) || !strings.Contains(out, mustJSONQuote(tc.wantRewrite)) {
					t.Fatalf("%s expected rewrite %q, got:\n%s", tc.name, tc.wantRewrite, out)
				}
				if _, ok := readRepoSession(t, mainRepo); !ok {
					t.Fatalf("%s did not seed by-session.json", tc.name)
				}
			})
		}

		if runtime.GOOS == "windows" {
			// Windows relative path `cd sub\win` must remain intact and target subWin without polluting mainRepo.
			_ = os.Remove(filepath.Join(mainRepo, ".git", "by-session.json"))
			_ = os.Remove(filepath.Join(subWin, ".git", "by-session.json"))
			codeWin, outWin, _ := runHarnessHookDirect(t, mainRepo, nil, mustHarnessClaudePayload(mainRepo, `cd sub\win && git commit -m x`), "claude")
			if codeWin != 0 || !strings.Contains(outWin, mustJSONQuote(`cd sub\win && git by commit -m x`)) {
				t.Fatalf("cd sub\\win failed: code=%d out=%s", codeWin, outWin)
			}
			if _, ok := readRepoSession(t, mainRepo); ok {
				t.Fatal("cd sub\\win polluted mainRepo")
			}
			if _, ok := readRepoSession(t, subWin); !ok {
				t.Fatal("cd sub\\win did not seed subWin")
			}
		}
	})
}

func TestHarnessHook_Iter5AdversarialBypasses(t *testing.T) {
	t.Run("cmd_pwsh_trailing_redirs_and_subshell_here_strings_deny_without_session", func(t *testing.T) {
		env := newTestRepo(t)
		env.applyProcessEnv(nil)

		denyVectors := []string{
			// Finding 1: cmd / pwsh quoted scripts with redirections or extra args
			`cmd /c "git commit -m x" > NUL`,
			`cmd /c "git commit -m x" 2>&1`,
			`cmd /c "git" commit -m x > NUL`,
			`cmd /c "git" "commit" "-m" "x" > NUL`,
			`cmd /c "C:\Program Files\Git\bin\git.exe" commit -m x > NUL`,
			`pwsh -NoProfile -Command "git commit -m x" > NUL`,
			`pwsh -NoProfile -c "git commit -m x" 2>&1`,
			`pwsh -NoProfile -c "git commit -m x" extra`,
			`powershell -NoProfile -Command "git commit -m x" > NUL`,
			// Finding 2: subshell-wrapped here-strings and heredocs
			`(bash) <<< "git commit -m x"`,
			`(sh) <<< 'git commit -m x'`,
			`(bash) > /dev/null <<< "git commit -m x"`,
			`(env -i bash) <<< "git commit -m x"`,
			`cat <<< "git commit -m x" | (bash)`,
			`cat <<< "git commit -m x" | (cat) | (bash)`,
			`(cat <<< "git commit -m x") | (bash)`,
			"(sh) <<EOF\ngit commit -m x\nEOF",
			"cat <<EOF | (sh)\ngit commit -m x\nEOF",
			// Dynamic attached env -C must fail closed
			`env -C$TARGET_DIR git commit -m x`,
		}

		for _, cmdStr := range denyVectors {
			_ = os.Remove(filepath.Join(env.repoDir, ".git", "by-session.json"))
			code, out, errOut := runHarnessHookDirect(t, env.repoDir, nil, mustHarnessClaudePayload(env.repoDir, cmdStr), "claude")
			if code != 0 || errOut != "" {
				t.Fatalf("%q failed: code=%d err=%q out=%s", cmdStr, code, errOut, out)
			}
			if !strings.Contains(out, `"deny"`) || strings.Contains(out, "updatedInput") {
				t.Fatalf("%q expected deny without updatedInput, got:\n%s", cmdStr, out)
			}
			if _, ok := readRepoSession(t, env.repoDir); ok {
				t.Fatalf("%q unexpectedly wrote by-session.json", cmdStr)
			}
		}

		benignAllow := []string{
			`cmd /c "echo ok" > NUL`,
			`cmd /c "echo ok" 2>&1`,
			`pwsh -NoProfile -c "echo ok" 2>&1`,
			`pwsh -NoProfile -c "echo ok" extra`,
			`(bash) <<< "echo ok"`,
			`cat <<< "echo ok" | (bash)`,
			"(sh) <<EOF\necho ok\nEOF",
		}
		for _, cmdStr := range benignAllow {
			_ = os.Remove(filepath.Join(env.repoDir, ".git", "by-session.json"))
			code, out, errOut := runHarnessHookDirect(t, env.repoDir, nil, mustHarnessClaudePayload(env.repoDir, cmdStr), "claude")
			if code != 0 || out != "" || errOut != "" {
				t.Fatalf("benign %q expected silent allow, got code=%d out=%q err=%q", cmdStr, code, out, errOut)
			}
			if _, ok := readRepoSession(t, env.repoDir); ok {
				t.Fatalf("benign %q unexpectedly wrote by-session.json", cmdStr)
			}
		}
	})

	t.Run("env_attached_C_and_u_rewrite_and_target_cleanly", func(t *testing.T) {
		parent := t.TempDir()
		mainRepo := filepath.Join(parent, "main")
		subRepo := filepath.Join(parent, "main", "sub_repo")
		for _, dir := range []string{mainRepo, subRepo} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			_ = exec.Command("git", "-C", dir, "init", "-b", "main").Run()
		}

		cases := []struct {
			name        string
			cmd         string
			wantRewrite string
			wantTarget  string
			otherRepo   string
		}{
			{
				name:        "env_attached_C_dot",
				cmd:         `env -C. git commit -m x`,
				wantRewrite: `env -C. git by commit -m x`,
				wantTarget:  mainRepo,
				otherRepo:   subRepo,
			},
			{
				name:        "env_attached_C_sub_repo",
				cmd:         `env -Csub_repo git commit -m x`,
				wantRewrite: `env -Csub_repo git by commit -m x`,
				wantTarget:  subRepo,
				otherRepo:   mainRepo,
			},
			{
				name:        "env_clustered_iC_sub_repo",
				cmd:         `env -iCsub_repo git commit -m x`,
				wantRewrite: `env -iCsub_repo git by commit -m x`,
				wantTarget:  subRepo,
				otherRepo:   mainRepo,
			},
			{
				name:        "env_attached_u_var",
				cmd:         `env -uFOO git commit -m x`,
				wantRewrite: `env -uFOO git by commit -m x`,
				wantTarget:  mainRepo,
				otherRepo:   subRepo,
			},
			{
				name:        "env_attached_u_clears_exported_GIT_DIR",
				cmd:         `export GIT_DIR=sub_repo/.git && env -uGIT_DIR git commit -m x`,
				wantRewrite: `export GIT_DIR=sub_repo/.git && env -uGIT_DIR git by commit -m x`,
				wantTarget:  mainRepo,
				otherRepo:   subRepo,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_ = os.Remove(filepath.Join(mainRepo, ".git", "by-session.json"))
				_ = os.Remove(filepath.Join(subRepo, ".git", "by-session.json"))
				code, out, errOut := runHarnessHookDirect(t, mainRepo, nil, mustHarnessClaudePayload(mainRepo, tc.cmd), "claude")
				if code != 0 || errOut != "" {
					t.Fatalf("%s failed: code=%d err=%q out=%s", tc.name, code, errOut, out)
				}
				if !strings.Contains(out, `"updatedInput"`) || !strings.Contains(out, mustJSONQuote(tc.wantRewrite)) {
					t.Fatalf("%s expected rewrite %q, got:\n%s", tc.name, tc.wantRewrite, out)
				}
				if _, ok := readRepoSession(t, tc.wantTarget); !ok {
					t.Fatalf("%s did not seed target repo %s", tc.name, tc.wantTarget)
				}
				if _, ok := readRepoSession(t, tc.otherRepo); ok {
					t.Fatalf("%s unexpectedly polluted non-target repo %s", tc.name, tc.otherRepo)
				}
			})
		}
	})
}
