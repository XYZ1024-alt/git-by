//go:build e2e

package e2e

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// discoverSetupHooksFlag discovers the opt-in native hooks flag supported by `git-by setup`.
// Per spec_matrix.md §3.2 #7, fails explicitly via t.Fatalf if none are supported.
func discoverSetupHooksFlag(t *testing.T, env *TestEnv) string {
	t.Helper()
	return env.DiscoverFlag(t, "setup", "--with-hooks", "--native-hooks", "--hooks", "--harness-hooks", "--hook")
}

var targetHookEventKeys = []string{
	"PreToolUse",
	"beforeShellExecution",
	"BeforeTool",
	"pre_run_command",
}

func collectCommandFieldsDeterministic(v any) []string {
	var out []string
	switch node := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(node))
		for k := range node {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		for _, field := range []string{"command", "cmd"} {
			if raw, ok := node[field].(string); ok && strings.TrimSpace(raw) != "" {
				out = append(out, strings.TrimSpace(raw))
			}
		}
		for _, k := range keys {
			if k == "command" || k == "cmd" {
				continue
			}
			out = append(out, collectCommandFieldsDeterministic(node[k])...)
		}
	case []any:
		for _, item := range node {
			out = append(out, collectCommandFieldsDeterministic(item)...)
		}
	}
	return out
}

// collectHookCommands deterministically extracts "command" (or "cmd") string fields ONLY
// within the target hook event sections (PreToolUse, beforeShellExecution, BeforeTool,
// pre_run_command) using sorted keys when walking maps.
func collectHookCommands(v any) []string {
	switch node := v.(type) {
	case map[string]any:
		if hooksMap, ok := node["hooks"].(map[string]any); ok {
			var out []string
			for _, ev := range targetHookEventKeys {
				if sec, exists := hooksMap[ev]; exists {
					out = append(out, collectCommandFieldsDeterministic(sec)...)
				}
			}
			return out
		}
		hasEventKey := false
		for _, ev := range targetHookEventKeys {
			if _, exists := node[ev]; exists {
				hasEventKey = true
				break
			}
		}
		if hasEventKey {
			var out []string
			for _, ev := range targetHookEventKeys {
				if sec, exists := node[ev]; exists {
					out = append(out, collectCommandFieldsDeterministic(sec)...)
				}
			}
			return out
		}
		return collectCommandFieldsDeterministic(node)
	case []any:
		return collectCommandFieldsDeterministic(node)
	default:
		return nil
	}
}

func containsGitByCommand(cmds []string) bool {
	for _, c := range cmds {
		low := strings.ToLower(c)
		if strings.Contains(low, "git-by") || strings.Contains(low, "git by") {
			return true
		}
	}
	return false
}

func assertNoMCPInConfig(t *testing.T, label string, raw string) {
	t.Helper()
	low := strings.ToLower(raw)
	if strings.Contains(low, "mcpservers") || strings.Contains(low, "mcp_servers") ||
		strings.Contains(low, "git by mcp") || strings.Contains(low, "git-by mcp") ||
		strings.Contains(low, `"mcp"`) {
		t.Errorf("%s contains forbidden MCP reference:\n%s", label, raw)
	}
}

func splitShellCommandTokens(cmd string) []string {
	var tokens []string
	var cur strings.Builder
	var quote rune
	inToken := false

	for _, r := range cmd {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
			inToken = true
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			if inToken {
				tokens = append(tokens, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteRune(r)
			inToken = true
		}
	}
	if inToken {
		tokens = append(tokens, cur.String())
	}
	return tokens
}

// execExtractedHookCommand executes a hook command string extracted from a generated
// harness config file inside workDir with the provided extraEnv and stdin payload.
func execExtractedHookCommand(t *testing.T, env *TestEnv, workDir string, extraEnv map[string]string, stdin string, cmdStr string) CmdResult {
	t.Helper()
	tokens := splitShellCommandTokens(cmdStr)
	if len(tokens) == 0 {
		t.Fatalf("empty extracted hook command")
	}
	exeBase := strings.ToLower(filepath.Base(tokens[0]))
	switch {
	case exeBase == "git" || exeBase == "git.exe":
		if len(tokens) >= 2 && tokens[1] == "by" {
			return env.RunGitBy(workDir, extraEnv, stdin, tokens[2:]...)
		}
		return env.RunGit(workDir, extraEnv, stdin, tokens[1:]...)
	case strings.HasPrefix(exeBase, "git-by"):
		return env.RunBinary(workDir, extraEnv, stdin, tokens[1:]...)
	default:
		t.Fatalf("extracted hook command %q does not invoke git-by or git by", cmdStr)
		return CmdResult{}
	}
}

func inspectHookJSONDecision(v any) (hasBlockOrDeny, hasRewrite, hasAllow bool) {
	switch node := v.(type) {
	case map[string]any:
		for k, val := range node {
			lk := strings.ToLower(k)
			if lk == "continue" {
				if b, ok := val.(bool); ok && !b {
					hasBlockOrDeny = true
				}
			}
			if lk == "updatedinput" || lk == "modifiedinput" || lk == "modified_input" || lk == "modified" || lk == "rewrite" {
				if val != nil {
					if s, ok := val.(string); !ok || strings.TrimSpace(s) != "" {
						hasRewrite = true
					}
				}
			}
			if lk == "decision" || lk == "permissiondecision" || lk == "permission" || lk == "action" || lk == "status" {
				if s, ok := val.(string); ok {
					ls := strings.ToLower(strings.TrimSpace(s))
					switch ls {
					case "deny", "block", "reject", "ask":
						hasBlockOrDeny = true
					case "allow", "approve":
						hasAllow = true
					}
				}
			}
			b, r, a := inspectHookJSONDecision(val)
			hasBlockOrDeny = hasBlockOrDeny || b
			hasRewrite = hasRewrite || r
			hasAllow = hasAllow || a
		}
	case []any:
		for _, item := range node {
			b, r, a := inspectHookJSONDecision(item)
			hasBlockOrDeny = hasBlockOrDeny || b
			hasRewrite = hasRewrite || r
			hasAllow = hasAllow || a
		}
	}
	return hasBlockOrDeny, hasRewrite, hasAllow
}

func assertHookIntercepted(t *testing.T, desc string, res CmdResult) {
	t.Helper()
	if strings.Contains(res.Combined(), "panic:") {
		t.Fatalf("%s panicked:\n%s", desc, res.Combined())
	}
	if res.ExitCode == 2 {
		return
	}
	if res.ExitCode != 0 {
		t.Fatalf("%s failed with unexpected exit code %d (expected 2 or JSON deny/rewrite with exit 0)\nstdout:\n%s\nstderr:\n%s",
			desc, res.ExitCode, res.Stdout, res.Stderr)
	}
	trimmed := strings.TrimSpace(res.Stdout)
	if trimmed == "" {
		t.Fatalf("%s exited 0 with empty stdout (expected deterministic block/deny/updatedInput JSON)", desc)
	}
	var payload map[string]any
	AssertValidJSON(t, []byte(trimmed), &payload)
	hasBlockOrDeny, hasRewrite, hasAllow := inspectHookJSONDecision(payload)
	low := strings.ToLower(trimmed)
	hasSemanticToken := strings.Contains(low, `"deny"`) ||
		strings.Contains(low, `"block"`) ||
		strings.Contains(low, `"updatedinput"`) ||
		strings.Contains(low, `"modified"`) ||
		strings.Contains(low, `"rewrite"`) ||
		strings.Contains(low, `"ask"`) ||
		strings.Contains(low, `"continue":false`) ||
		strings.Contains(low, `"continue": false`)
	// Never treat "allow" without a rewrite as interception.
	hasDecision := hasRewrite || hasBlockOrDeny || (!hasAllow && hasSemanticToken)
	if !hasDecision {
		t.Errorf("%s JSON stdout did not indicate deterministic deny/block/rewrite:\n%s", desc, trimmed)
	}
}

func assertHookAllowed(t *testing.T, desc string, res CmdResult) {
	t.Helper()
	if strings.Contains(res.Combined(), "panic:") {
		t.Fatalf("%s panicked:\n%s", desc, res.Combined())
	}
	if res.ExitCode != 0 {
		t.Fatalf("%s expected exit 0 (allow), got %d\nstdout:\n%s\nstderr:\n%s",
			desc, res.ExitCode, res.Stdout, res.Stderr)
	}
	trimmed := strings.TrimSpace(res.Stdout)
	if trimmed != "" {
		var payload map[string]any
		AssertValidJSON(t, []byte(trimmed), &payload)
		low := strings.ToLower(trimmed)
		if strings.Contains(low, `"deny"`) ||
			strings.Contains(low, `"block"`) ||
			strings.Contains(low, `"continue":false`) ||
			strings.Contains(low, `"continue": false`) {
			t.Errorf("%s unexpectedly blocked/denied allowed command:\n%s", desc, trimmed)
		}
	}
}

// --- F14 Tier 1: Harness Native Deterministic Hooks (NO MCP) ---

func TestF14_SetupClaudeNativeHooksProjectAndGlobal(t *testing.T) {
	env := NewTestEnv(t)
	hookFlag := discoverSetupHooksFlag(t, env)

	t.Run("T1-F14-01_ProjectClaudeSettings", func(t *testing.T) {
		repo := env.InitRepo("claude-proj")
		res := repo.GitBy("setup", hookFlag, "--project", "--agent", "claude", "--yes")
		res.RequireSuccess(t, "setup "+hookFlag+" --project --agent claude --yes")

		raw := repo.ReadFile(t, ".claude/settings.json")
		assertNoMCPInConfig(t, ".claude/settings.json", raw)

		var cfg map[string]any
		AssertValidJSON(t, []byte(raw), &cfg)

		hooksObj, ok := cfg["hooks"].(map[string]any)
		if !ok {
			t.Fatalf(".claude/settings.json missing 'hooks' object:\n%s", raw)
		}
		preToolUse, ok := hooksObj["PreToolUse"]
		if !ok {
			t.Fatalf(".claude/settings.json missing 'hooks.PreToolUse':\n%s", raw)
		}
		cmds := collectHookCommands(preToolUse)
		if !containsGitByCommand(cmds) {
			t.Errorf(".claude/settings.json PreToolUse does not invoke git-by/git by; cmds=%v\nraw:\n%s", cmds, raw)
		}
	})

	t.Run("T1-F14-01_GlobalClaudeSettingsInIsolatedHome", func(t *testing.T) {
		env.MakeDirInHome(t, ".claude")
		res := env.RunGitBy(env.WorkRoot, nil, "", "setup", hookFlag, "--global", "--agent", "claude", "--yes")
		res.RequireSuccess(t, "setup "+hookFlag+" --global --agent claude --yes")

		if !env.HomeFileExists(".claude/settings.json") {
			t.Fatalf("expected isolated ~/.claude/settings.json to be created")
		}
		raw := env.ReadHomeFile(t, ".claude/settings.json")
		assertNoMCPInConfig(t, "~/.claude/settings.json", raw)

		var cfg map[string]any
		AssertValidJSON(t, []byte(raw), &cfg)
		hooksObj, ok := cfg["hooks"].(map[string]any)
		if !ok {
			t.Fatalf("~/.claude/settings.json missing 'hooks' object:\n%s", raw)
		}
		cmds := collectHookCommands(hooksObj["PreToolUse"])
		if !containsGitByCommand(cmds) {
			t.Errorf("~/.claude/settings.json PreToolUse does not invoke git-by/git by; cmds=%v\nraw:\n%s", cmds, raw)
		}
	})
}

func TestF14_SetupCursorNativeHooks(t *testing.T) {
	env := NewTestEnv(t)
	hookFlag := discoverSetupHooksFlag(t, env)
	repo := env.InitRepo("cursor-proj")

	// T1-F14-02: Cursor .cursor/hooks.json with version: 1 and beforeShellExecution.
	res := repo.GitBy("setup", hookFlag, "--project", "--agent", "cursor", "--yes")
	res.RequireSuccess(t, "setup "+hookFlag+" --project --agent cursor --yes")

	raw := repo.ReadFile(t, ".cursor/hooks.json")
	assertNoMCPInConfig(t, ".cursor/hooks.json", raw)

	var cfg map[string]any
	AssertValidJSON(t, []byte(raw), &cfg)

	ver, ok := cfg["version"].(float64)
	if !ok || ver != 1 {
		t.Errorf(".cursor/hooks.json expected version: 1, got %v\nraw:\n%s", cfg["version"], raw)
	}
	hooksObj, ok := cfg["hooks"].(map[string]any)
	if !ok {
		t.Fatalf(".cursor/hooks.json missing 'hooks' object:\n%s", raw)
	}
	beforeShell, ok := hooksObj["beforeShellExecution"]
	if !ok {
		t.Fatalf(".cursor/hooks.json missing 'hooks.beforeShellExecution':\n%s", raw)
	}
	cmds := collectHookCommands(beforeShell)
	if !containsGitByCommand(cmds) {
		t.Errorf(".cursor/hooks.json beforeShellExecution missing git-by command; cmds=%v\nraw:\n%s", cmds, raw)
	}
}

func TestF14_SetupGeminiAndWindsurfNativeHooks(t *testing.T) {
	env := NewTestEnv(t)
	hookFlag := discoverSetupHooksFlag(t, env)

	t.Run("T1-F14-03_GeminiBeforeTool", func(t *testing.T) {
		repo := env.InitRepo("gemini-proj")
		res := repo.GitBy("setup", hookFlag, "--project", "--agent", "gemini", "--yes")
		res.RequireSuccess(t, "setup "+hookFlag+" --project --agent gemini --yes")

		raw := repo.ReadFile(t, ".gemini/settings.json")
		assertNoMCPInConfig(t, ".gemini/settings.json", raw)

		var cfg map[string]any
		AssertValidJSON(t, []byte(raw), &cfg)

		hooksObj, ok := cfg["hooks"].(map[string]any)
		if !ok {
			t.Fatalf(".gemini/settings.json missing 'hooks' object:\n%s", raw)
		}
		beforeTool, ok := hooksObj["BeforeTool"]
		if !ok {
			t.Fatalf(".gemini/settings.json missing 'hooks.BeforeTool':\n%s", raw)
		}
		cmds := collectHookCommands(beforeTool)
		if !containsGitByCommand(cmds) {
			t.Errorf(".gemini/settings.json BeforeTool missing git-by command; cmds=%v\nraw:\n%s", cmds, raw)
		}
	})

	t.Run("T1-F14-03_WindsurfPreRunCommand", func(t *testing.T) {
		repo := env.InitRepo("windsurf-proj")
		res := repo.GitBy("setup", hookFlag, "--project", "--agent", "windsurf", "--yes")
		res.RequireSuccess(t, "setup "+hookFlag+" --project --agent windsurf --yes")

		raw := repo.ReadFile(t, ".windsurf/hooks.json")
		assertNoMCPInConfig(t, ".windsurf/hooks.json", raw)

		var cfg map[string]any
		AssertValidJSON(t, []byte(raw), &cfg)

		hooksObj, ok := cfg["hooks"].(map[string]any)
		if !ok {
			t.Fatalf(".windsurf/hooks.json missing 'hooks' object:\n%s", raw)
		}
		preRun, ok := hooksObj["pre_run_command"]
		if !ok {
			t.Fatalf(".windsurf/hooks.json missing 'hooks.pre_run_command':\n%s", raw)
		}
		cmds := collectHookCommands(preRun)
		if !containsGitByCommand(cmds) {
			t.Errorf(".windsurf/hooks.json pre_run_command missing git-by command; cmds=%v\nraw:\n%s", cmds, raw)
		}
	})
}

func TestF14_SetupOpenCodeAndPiTypeScriptExtensions(t *testing.T) {
	env := NewTestEnv(t)
	hookFlag := discoverSetupHooksFlag(t, env)

	findTSFiles := func(t *testing.T, dir string) []string {
		t.Helper()
		var tsFiles []string
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				if d.Name() == ".git" {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(strings.ToLower(d.Name()), ".ts") {
				tsFiles = append(tsFiles, path)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
		return tsFiles
	}

	// T1-F14-04: OpenCode and Pi Agent write valid .ts plugin/extension files intercepting git commit.
	for _, tc := range []struct {
		name  string
		agent string
		dir   string
	}{
		{name: "OpenCode", agent: "opencode", dir: ".opencode"},
		{name: "PiAgent", agent: "pi", dir: ".pi"},
	} {
		t.Run("T1-F14-04_"+tc.name, func(t *testing.T) {
			repo := env.InitRepo(tc.agent + "-proj")
			res := repo.GitBy("setup", hookFlag, "--project", "--agent", tc.agent, "--yes")
			res.RequireSuccess(t, "setup "+hookFlag+" --project --agent "+tc.agent+" --yes")

			searchRoot := filepath.Join(repo.Dir, tc.dir)
			if _, err := os.Stat(searchRoot); err != nil {
				t.Fatalf("expected %s directory for %s native extension, err=%v", tc.dir, tc.agent, err)
			}
			tsFiles := findTSFiles(t, searchRoot)
			if len(tsFiles) == 0 {
				t.Fatalf("expected at least one .ts plugin/extension file under %s", searchRoot)
			}

			foundHookLogic := false
			for _, f := range tsFiles {
				b, err := os.ReadFile(f)
				if err != nil {
					t.Fatalf("read %s: %v", f, err)
				}
				content := NormalizeNewlines(string(b))
				assertNoMCPInConfig(t, f, content)
				low := strings.ToLower(content)
				if (strings.Contains(low, "git-by") || strings.Contains(low, "git by")) &&
					strings.Contains(low, "commit") &&
					(strings.Contains(low, "export ") || strings.Contains(low, "function")) {
					foundHookLogic = true
				}
			}
			if !foundHookLogic {
				t.Errorf("%s .ts extension files did not contain TypeScript git commit interception + git by logic", tc.agent)
			}
		})
	}
}

func pickGitByHookCommand(t *testing.T, cmds []string, desc string) string {
	t.Helper()
	for _, c := range cmds {
		low := strings.ToLower(c)
		if strings.Contains(low, "git-by") || strings.Contains(low, "git by") {
			return c
		}
	}
	t.Fatalf("%s did not yield any git-by hook command; cmds=%v", desc, cmds)
	return ""
}

func TestF14_SimulatedRuntimeHookExecution(t *testing.T) {
	env := NewTestEnv(t)
	hookFlag := discoverSetupHooksFlag(t, env)

	// T1-F14-05: Extract actual hook command from generated config and execute with simulated
	// harness JSON stdin + runtime model env vars; verify deterministic interception AND by-session.json.
	cases := []struct {
		name             string
		agent            string
		configRel        string
		eventName        string
		expectedHarness  string
		expectedModel    string
		extraEnv         func(repo *TestRepo) map[string]string
		stdinJSON        func(repo *TestRepo) string
		stdinJSONNoModel func(repo *TestRepo) string
	}{
		{
			name:            "ClaudeCode",
			agent:           "claude",
			configRel:       ".claude/settings.json",
			eventName:       "PreToolUse",
			expectedHarness: "claude-code",
			expectedModel:   "anthropic/claude-sonnet-5.5",
			extraEnv: func(repo *TestRepo) map[string]string {
				return map[string]string{
					"CLAUDE_MODEL":    "anthropic/claude-sonnet-5.5",
					"ANTHROPIC_MODEL": "anthropic/claude-sonnet-5.5",
				}
			},
			stdinJSON: func(repo *TestRepo) string {
				b, _ := json.Marshal(map[string]any{
					"hook_event_name": "PreToolUse",
					"tool_name":       "Bash",
					"tool_input": map[string]any{
						"command": `git commit -m "feat: hook"`,
					},
					"cwd":   repo.Dir,
					"model": "anthropic/claude-sonnet-5.5",
				})
				return string(b)
			},
			stdinJSONNoModel: func(repo *TestRepo) string {
				b, _ := json.Marshal(map[string]any{
					"hook_event_name": "PreToolUse",
					"tool_name":       "Bash",
					"tool_input": map[string]any{
						"command": `git commit -m "feat: hook env-only"`,
					},
					"cwd": repo.Dir,
				})
				return string(b)
			},
		},
		{
			name:            "Cursor",
			agent:           "cursor",
			configRel:       ".cursor/hooks.json",
			eventName:       "beforeShellExecution",
			expectedHarness: "cursor",
			expectedModel:   "openai/gpt-6-astra",
			extraEnv: func(repo *TestRepo) map[string]string {
				return map[string]string{
					"CURSOR_MODEL": "openai/gpt-6-astra",
				}
			},
			stdinJSON: func(repo *TestRepo) string {
				b, _ := json.Marshal(map[string]any{
					"hook_event_name": "beforeShellExecution",
					"command":         `git commit -m "feat: hook"`,
					"cwd":             repo.Dir,
					"model":           "openai/gpt-6-astra",
				})
				return string(b)
			},
			stdinJSONNoModel: func(repo *TestRepo) string {
				b, _ := json.Marshal(map[string]any{
					"hook_event_name": "beforeShellExecution",
					"command":         `git commit -m "feat: hook env-only"`,
					"cwd":             repo.Dir,
				})
				return string(b)
			},
		},
		{
			name:            "GeminiCLI",
			agent:           "gemini",
			configRel:       ".gemini/settings.json",
			eventName:       "BeforeTool",
			expectedHarness: "gemini-cli",
			expectedModel:   "google/gemini-4-carbon",
			extraEnv: func(repo *TestRepo) map[string]string {
				return map[string]string{
					"GEMINI_MODEL": "google/gemini-4-carbon",
				}
			},
			stdinJSON: func(repo *TestRepo) string {
				b, _ := json.Marshal(map[string]any{
					"hook_event_name": "BeforeTool",
					"tool_name":       "run_shell_command",
					"tool_input": map[string]any{
						"command": `git commit -m "feat: hook"`,
					},
					"cwd":   repo.Dir,
					"model": "google/gemini-4-carbon",
				})
				return string(b)
			},
			stdinJSONNoModel: func(repo *TestRepo) string {
				b, _ := json.Marshal(map[string]any{
					"hook_event_name": "BeforeTool",
					"tool_name":       "run_shell_command",
					"tool_input": map[string]any{
						"command": `git commit -m "feat: hook env-only"`,
					},
					"cwd": repo.Dir,
				})
				return string(b)
			},
		},
		{
			name:            "Windsurf",
			agent:           "windsurf",
			configRel:       ".windsurf/hooks.json",
			eventName:       "pre_run_command",
			expectedHarness: "windsurf",
			expectedModel:   "anthropic/claude-sonnet-5.5",
			extraEnv: func(repo *TestRepo) map[string]string {
				return map[string]string{
					"WINDSURF_MODEL": "anthropic/claude-sonnet-5.5",
				}
			},
			stdinJSON: func(repo *TestRepo) string {
				b, _ := json.Marshal(map[string]any{
					"agent_action_name": "pre_run_command",
					"tool_info": map[string]any{
						"command_line": `git commit -m "feat: hook"`,
						"cwd":          repo.Dir,
					},
					"model": "anthropic/claude-sonnet-5.5",
				})
				return string(b)
			},
			stdinJSONNoModel: func(repo *TestRepo) string {
				b, _ := json.Marshal(map[string]any{
					"agent_action_name": "pre_run_command",
					"tool_info": map[string]any{
						"command_line": `git commit -m "feat: hook env-only"`,
						"cwd":          repo.Dir,
					},
				})
				return string(b)
			},
		},
	}

	runHookAndVerifySession := func(t *testing.T, repoPrefix string, tc struct {
		name             string
		agent            string
		configRel        string
		eventName        string
		expectedHarness  string
		expectedModel    string
		extraEnv         func(repo *TestRepo) map[string]string
		stdinJSON        func(repo *TestRepo) string
		stdinJSONNoModel func(repo *TestRepo) string
	}, stdinFn func(repo *TestRepo) string) {
		t.Helper()
		repo := env.InitRepo(repoPrefix + tc.agent)
		repo.CommitHuman(t, "README.md", "init\n", "chore: init")

		setupRes := repo.GitBy("setup", hookFlag, "--project", "--agent", tc.agent, "--yes")
		setupRes.RequireSuccess(t, "setup "+hookFlag+" --agent "+tc.agent)

		rawCfg := repo.ReadFile(t, tc.configRel)
		var cfg map[string]any
		AssertValidJSON(t, []byte(rawCfg), &cfg)
		hooksObj, ok := cfg["hooks"].(map[string]any)
		if !ok {
			t.Fatalf("%s missing 'hooks' object:\n%s", tc.configRel, rawCfg)
		}
		eventSection, ok := hooksObj[tc.eventName]
		if !ok {
			t.Fatalf("%s missing 'hooks.%s':\n%s", tc.configRel, tc.eventName, rawCfg)
		}
		cmds := collectHookCommands(eventSection)
		hookCmd := pickGitByHookCommand(t, cmds, tc.configRel+" hooks."+tc.eventName)

		hookRes := execExtractedHookCommand(t, env, repo.Dir, tc.extraEnv(repo), stdinFn(repo), hookCmd)
		assertHookIntercepted(t, tc.name+" hook on plain git commit", hookRes)

		sess, exists := repo.ReadSession(t)
		if !exists {
			t.Fatalf("%s hook did not write by-session.json", tc.name)
		}
		sessJSON, _ := json.Marshal(sess)
		sessLow := strings.ToLower(string(sessJSON))
		if !strings.Contains(sessLow, tc.expectedHarness) {
			t.Errorf("%s by-session.json missing harness %q:\n%s", tc.name, tc.expectedHarness, string(sessJSON))
		}
		if !strings.Contains(sessLow, strings.ToLower(tc.expectedModel)) {
			t.Errorf("%s by-session.json missing model %q:\n%s", tc.name, tc.expectedModel, string(sessJSON))
		}
	}

	for _, tc := range cases {
		t.Run("T1-F14-05_"+tc.name, func(t *testing.T) {
			runHookAndVerifySession(t, "sim-", tc, tc.stdinJSON)
		})
		t.Run("T1-F14-05_EnvOnly_"+tc.name, func(t *testing.T) {
			runHookAndVerifySession(t, "sim-env-", tc, tc.stdinJSONNoModel)
		})
	}
}

func TestF14_UninstallRemovesOnlyGitByHooks(t *testing.T) {
	env := NewTestEnv(t)
	hookFlag := discoverSetupHooksFlag(t, env)

	// T1-F14-06 & T2-F14-04: Pre-existing user hooks & keys preserved on install and uninstall.
	t.Run("T1-F14-06_ClaudePreservesUserHooks", func(t *testing.T) {
		repo := env.InitRepo("uninstall-claude")
		const initialClaude = `{
  "permissions": {
    "allow": ["Bash(go test:*)"]
  },
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {
            "type": "command",
            "command": "echo user-pretool-guard"
          }
        ]
      }
    ],
    "PostToolUse": [
      {
        "matcher": "Write",
        "hooks": [
          {
            "type": "command",
            "command": "gofmt -w ."
          }
        ]
      }
    ]
  },
  "customFlag": true
}`
		repo.WriteFile(t, ".claude/settings.json", initialClaude)

		inst := repo.GitBy("setup", hookFlag, "--project", "--agent", "claude", "--yes")
		inst.RequireSuccess(t, "install claude hooks over existing config")

		afterInstall := repo.ReadFile(t, ".claude/settings.json")
		var cfgInstall map[string]any
		AssertValidJSON(t, []byte(afterInstall), &cfgInstall)
		if !strings.Contains(afterInstall, "echo user-pretool-guard") ||
			!strings.Contains(afterInstall, "gofmt -w .") ||
			!strings.Contains(afterInstall, "Bash(go test:*)") ||
			cfgInstall["customFlag"] != true {
			t.Fatalf("install overwrote pre-existing user keys/hooks in .claude/settings.json:\n%s", afterInstall)
		}
		if !containsGitByCommand(collectHookCommands(cfgInstall)) {
			t.Fatalf("install did not add git-by hook to .claude/settings.json:\n%s", afterInstall)
		}

		uninst := repo.GitBy("setup", hookFlag, "--project", "--agent", "claude", "--uninstall", "--yes")
		uninst.RequireSuccess(t, "uninstall claude hooks")

		afterUninstall := repo.ReadFile(t, ".claude/settings.json")
		var cfgUninst map[string]any
		AssertValidJSON(t, []byte(afterUninstall), &cfgUninst)
		if containsGitByCommand(collectHookCommands(cfgUninst)) {
			t.Errorf("uninstall left git-by hook command in .claude/settings.json:\n%s", afterUninstall)
		}
		if !strings.Contains(afterUninstall, "echo user-pretool-guard") ||
			!strings.Contains(afterUninstall, "gofmt -w .") ||
			!strings.Contains(afterUninstall, "Bash(go test:*)") ||
			cfgUninst["customFlag"] != true {
			t.Errorf("uninstall failed to preserve pre-existing user keys/hooks:\n%s", afterUninstall)
		}
	})

	t.Run("T1-F14-06_CursorPreservesUserHooks", func(t *testing.T) {
		repo := env.InitRepo("uninstall-cursor")
		const initialCursor = `{
  "version": 1,
  "hooks": {
    "beforeShellExecution": [
      {
        "command": "echo cursor-user-guard"
      }
    ]
  },
  "teamMeta": "keep-me"
}`
		repo.WriteFile(t, ".cursor/hooks.json", initialCursor)

		inst := repo.GitBy("setup", hookFlag, "--project", "--agent", "cursor", "--yes")
		inst.RequireSuccess(t, "install cursor hooks over existing config")

		afterInstall := repo.ReadFile(t, ".cursor/hooks.json")
		var cfgInstall map[string]any
		AssertValidJSON(t, []byte(afterInstall), &cfgInstall)
		if !strings.Contains(afterInstall, "echo cursor-user-guard") || cfgInstall["teamMeta"] != "keep-me" {
			t.Fatalf("install lost user hooks/keys in .cursor/hooks.json:\n%s", afterInstall)
		}
		if !containsGitByCommand(collectHookCommands(cfgInstall)) {
			t.Fatalf("install did not add git-by hook to .cursor/hooks.json:\n%s", afterInstall)
		}

		uninst := repo.GitBy("setup", hookFlag, "--project", "--agent", "cursor", "--uninstall", "--yes")
		uninst.RequireSuccess(t, "uninstall cursor hooks")

		afterUninstall := repo.ReadFile(t, ".cursor/hooks.json")
		var cfgUninst map[string]any
		AssertValidJSON(t, []byte(afterUninstall), &cfgUninst)
		if containsGitByCommand(collectHookCommands(cfgUninst)) {
			t.Errorf("uninstall left git-by hook command in .cursor/hooks.json:\n%s", afterUninstall)
		}
		if !strings.Contains(afterUninstall, "echo cursor-user-guard") || cfgUninst["teamMeta"] != "keep-me" {
			t.Errorf("uninstall lost user hooks/keys in .cursor/hooks.json:\n%s", afterUninstall)
		}
	})
}

// --- F14 Tier 2: Boundary & Error Cases ---

func TestF14_Tier2BoundaryAndErrorCases(t *testing.T) {
	env := NewTestEnv(t)
	hookFlag := discoverSetupHooksFlag(t, env)

	t.Run("T2-F14-01_MalformedAndEmptyStdinSafe", func(t *testing.T) {
		repo := env.InitRepo("malformed-stdin")
		repo.CommitHuman(t, "a.txt", "a\n", "init")

		for _, tc := range []struct {
			name  string
			stdin string
		}{
			{name: "Empty", stdin: ""},
			{name: "MalformedJSON", stdin: "{broken json"},
			{name: "NullJSON", stdin: "null"},
			{name: "EmptyObject", stdin: "{}"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				res := repo.GitByEnv(nil, tc.stdin, "harness-hook", "claude")
				if strings.Contains(res.Combined(), "panic:") {
					t.Fatalf("harness-hook panicked on %s stdin:\n%s", tc.name, res.Combined())
				}
				if res.ExitCode == 2 {
					t.Errorf("harness-hook falsely blocked (exit 2) on %s stdin", tc.name)
				}
				lowOut := strings.ToLower(res.Stdout)
				if strings.Contains(lowOut, `"deny"`) || strings.Contains(lowOut, `"block"`) {
					t.Errorf("harness-hook emitted deny/block on %s stdin:\n%s", tc.name, res.Stdout)
				}
				if _, exists := repo.ReadSession(t); exists {
					t.Errorf("harness-hook unexpectedly created by-session.json on %s stdin", tc.name)
				}
			})
		}
	})

	t.Run("T2-F14-02_NonCommitCommandsAllowedWithoutMutatingSession", func(t *testing.T) {
		repo := env.InitRepo("non-commit")
		repo.CommitHuman(t, "a.txt", "a\n", "init")

		for _, cmd := range []string{
			"git status",
			"go test ./...",
			"echo git commit",
			"git diff --stat",
		} {
			payload, _ := json.Marshal(map[string]any{
				"hook_event_name": "PreToolUse",
				"tool_name":       "Bash",
				"tool_input":      map[string]any{"command": cmd},
				"cwd":             repo.Dir,
				"model":           "anthropic/claude-sonnet-5.5",
			})
			res := repo.GitByEnv(map[string]string{"CLAUDE_MODEL": "anthropic/claude-sonnet-5.5"}, string(payload), "harness-hook", "claude")
			assertHookAllowed(t, "non-commit command "+cmd, res)
			if _, exists := repo.ReadSession(t); exists {
				t.Errorf("non-commit command %q mutated/created by-session.json", cmd)
			}
		}
	})

	t.Run("T2-F14-03_AlreadyWrappedGitByCommitAllowed", func(t *testing.T) {
		repo := env.InitRepo("already-wrapped")
		repo.CommitHuman(t, "a.txt", "a\n", "init")

		payload, _ := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"tool_input": map[string]any{
				"command": `git by commit --impl anthropic/claude-sonnet-5.5 -m "feat: ok"`,
			},
			"cwd":   repo.Dir,
			"model": "anthropic/claude-sonnet-5.5",
		})
		res := repo.GitByEnv(map[string]string{"CLAUDE_MODEL": "anthropic/claude-sonnet-5.5"}, string(payload), "harness-hook", "claude")
		assertHookAllowed(t, "already-wrapped git by commit", res)

		// Also verify Cursor format with already-wrapped command.
		cursorPayload, _ := json.Marshal(map[string]any{
			"hook_event_name": "beforeShellExecution",
			"command":         `git by commit -m "feat: already wrapped"`,
			"cwd":             repo.Dir,
		})
		cursorRes := repo.GitByEnv(nil, string(cursorPayload), "harness-hook", "cursor")
		assertHookAllowed(t, "cursor already-wrapped git by commit", cursorRes)
	})

	t.Run("T2-F14-05_CorruptedClaudeSettingsFailsWithoutOverwriting", func(t *testing.T) {
		repo := env.InitRepo("corrupted-claude")
		const broken = "{broken json not valid"
		repo.WriteFile(t, ".claude/settings.json", broken)

		res := repo.GitBy("setup", hookFlag, "--project", "--agent", "claude", "--yes")
		res.RequireFailure(t, "setup "+hookFlag+" on corrupted .claude/settings.json")
		if strings.Contains(res.Combined(), "panic:") {
			t.Fatalf("setup panicked on corrupted .claude/settings.json:\n%s", res.Combined())
		}
		if strings.TrimSpace(res.Stderr) == "" {
			t.Errorf("expected error message on stderr for corrupted JSON")
		}
		after := repo.ReadFile(t, ".claude/settings.json")
		if after != broken {
			t.Errorf("setup overwrote/corrupted user's .claude/settings.json.\nwant: %q\ngot:  %q", broken, after)
		}
	})

	t.Run("T2-F14-06_UnknownHarnessAndDefaultSetupOptInOnly", func(t *testing.T) {
		repo := env.InitRepo("unknown-harness-and-optin")
		repo.CommitHuman(t, "a.txt", "a\n", "init")

		// Unknown harness ID passed to harness-hook must exit non-zero cleanly.
		unk := repo.GitBy("harness-hook", "unknown-agent")
		unk.RequireFailure(t, "git by harness-hook unknown-agent")
		if strings.Contains(unk.Combined(), "panic:") {
			t.Fatalf("harness-hook unknown-agent panicked:\n%s", unk.Combined())
		}
		if strings.TrimSpace(unk.Stderr) == "" {
			t.Errorf("expected error message on stderr for unknown harness")
		}

		// Default `git by setup --project --yes` WITHOUT the opt-in hook flag MUST NOT
		// silently install native hook configs.
		defRes := repo.GitBy("setup", "--project", "--yes")
		defRes.RequireSuccess(t, "default git by setup --project --yes without opt-in hook flag")

		for _, hookFile := range []string{
			".claude/settings.json",
			".cursor/hooks.json",
			".gemini/settings.json",
			".windsurf/hooks.json",
		} {
			full := filepath.Join(repo.Dir, filepath.FromSlash(hookFile))
			if _, err := os.Stat(full); err == nil {
				t.Errorf("default setup without %s silently created native hook file %s", hookFlag, hookFile)
			}
		}
	})
}
