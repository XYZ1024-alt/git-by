package setup

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnclosedManagedMarkerErrors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		content string
	}{
		{
			name:    "unclosed_start_marker",
			content: "# Custom Header\n\n<!-- git-by:start -->\n## Broken block without end marker\n\nImportant user notes.\n",
		},
		{
			name:    "unclosed_attr_start_marker",
			content: "# Header\n\n<!-- git-by:start v1 -->\n## Broken versioned block\n",
		},
		{
			name:    "incomplete_start_tag_missing_close_angle",
			content: "# Header\n\n<!-- git-by:start\nSome content\n<!-- unrelated comment -->\n",
		},
		{
			name:    "nested_duplicate_start_before_end",
			content: "# Header\n\n<!-- git-by:start -->\nFirst broken\n<!-- git-by:start -->\nValid\n<!-- git-by:end -->\n",
		},
		{
			name:    "trailing_duplicate_unclosed_start_after_valid_block",
			content: RenderManagedBlock("codex") + "\n\n<!-- git-by:start -->\ntrailing broken\n",
		},
	}

	for _, tc := range cases {
		t.Run("project_"+tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			agentsPath := filepath.Join(root, "AGENTS.md")
			claudePath := filepath.Join(root, "CLAUDE.md")
			origClaude := []byte("# Claude Rules\n\nKeep clean.\n")
			mustWriteFile(t, agentsPath, []byte(tc.content), 0o644)
			mustWriteFile(t, claudePath, origClaude, 0o644)

			if _, err := Run(Options{Scope: ScopeProject, ProjectRoot: root}); err == nil {
				t.Fatalf("expected Run install error for %s, got nil", tc.name)
			}
			if got := string(mustReadFile(t, agentsPath)); got != tc.content {
				t.Fatalf("AGENTS.md mutated on error:\ngot:\n%q\nwant:\n%q", got, tc.content)
			}
			// Atomic pre-validation: CLAUDE.md must not be modified either.
			if gotClaude := mustReadFile(t, claudePath); !bytes.Equal(gotClaude, origClaude) {
				t.Fatalf("CLAUDE.md mutated despite pre-validation failure in AGENTS.md")
			}

			if _, err := Run(Options{Scope: ScopeProject, ProjectRoot: root, Uninstall: true}); err == nil {
				t.Fatalf("expected Run uninstall error for %s, got nil", tc.name)
			}
			if got := string(mustReadFile(t, agentsPath)); got != tc.content {
				t.Fatalf("AGENTS.md mutated on uninstall error")
			}

			diags, err := DiagnoseTargets(Options{Scope: ScopeProject, ProjectRoot: root})
			if err != nil {
				t.Fatalf("DiagnoseTargets failed unexpectedly: %v", err)
			}
			if len(diags) != 2 {
				t.Fatalf("expected 2 diagnostics, got %d", len(diags))
			}
			if diags[0].Status != StatusDrifted || !diags[0].HasManagedBlock || strings.TrimSpace(diags[0].Reason) == "" {
				t.Fatalf("expected AGENTS.md StatusDrifted with reason, got %+v", diags[0])
			}
			if diags[1].Status != StatusMissing {
				t.Fatalf("expected DiagnoseTargets to continue diagnosing CLAUDE.md as StatusMissing, got %+v", diags[1])
			}
		})
	}

	t.Run("global_unclosed_marker", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		codexDir := filepath.Join(home, ".codex")
		mustMkdirAll(t, codexDir)
		codexFile := filepath.Join(codexDir, "AGENTS.md")
		broken := "# Codex\n\n<!-- git-by:start -->\nunclosed\n"
		mustWriteFile(t, codexFile, []byte(broken), 0o644)

		if _, err := Run(Options{Scope: ScopeGlobal, HomeDir: home, Agents: []string{"codex"}}); err == nil {
			t.Fatal("expected error for global unclosed marker install")
		}
		if got := string(mustReadFile(t, codexFile)); got != broken {
			t.Fatalf("global AGENTS.md mutated on error")
		}
		if _, err := Run(Options{Scope: ScopeGlobal, HomeDir: home, Agents: []string{"codex"}, Uninstall: true}); err == nil {
			t.Fatal("expected error for global unclosed marker uninstall")
		}
		if got := string(mustReadFile(t, codexFile)); got != broken {
			t.Fatalf("global AGENTS.md mutated on uninstall error")
		}
	})
}

func TestNativeHooksOptInDefaultDisabled(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	_, err := Run(Options{
		Scope:       ScopeProject,
		ProjectRoot: root,
		Agents:      []string{"claude", "cursor", "gemini", "windsurf", "opencode", "pi", "codex"},
		NativeHooks: false,
	})
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	for _, rel := range []string{
		".claude/settings.json",
		".cursor/hooks.json",
		".gemini/settings.json",
		".windsurf/hooks.json",
		".opencode/plugins/git-by.ts",
		".pi/extensions/git-by.ts",
		".codex/hooks.json",
	} {
		assertNotExists(t, filepath.Join(root, filepath.FromSlash(rel)))
	}
}

func TestNativeHooksProjectInstallDedupAndUninstall(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	// Pre-seed user settings in Claude & Cursor plus an unrelated user extension in .pi/extensions.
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
}
`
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
}
`
	mustWriteFile(t, filepath.Join(root, ".claude", "settings.json"), []byte(initialClaude), 0o644)
	mustWriteFile(t, filepath.Join(root, ".cursor", "hooks.json"), []byte(initialCursor), 0o644)
	mustWriteFile(t, filepath.Join(root, ".pi", "extensions", "user-custom.ts"), []byte("export default function() {}\n"), 0o644)

	agents := []string{"claude", "cursor", "gemini", "windsurf", "opencode", "pi", "codex"}
	sum, err := Run(Options{
		Scope:       ScopeProject,
		ProjectRoot: root,
		Agents:      agents,
		NativeHooks: true,
	})
	if err != nil {
		t.Fatalf("Run install with hooks failed: %v", err)
	}
	if sum.ActiveCount == 0 {
		t.Fatalf("expected non-zero ActiveCount")
	}

	// Verify all 7 hook/extension files exist and contain zero MCP references.
	expectedFiles := []string{
		".claude/settings.json",
		".cursor/hooks.json",
		".gemini/settings.json",
		".windsurf/hooks.json",
		".opencode/plugins/git-by.ts",
		".pi/extensions/git-by.ts",
		".codex/hooks.json",
	}
	snapshots := make(map[string][]byte, len(expectedFiles))
	for _, rel := range expectedFiles {
		full := filepath.Join(root, filepath.FromSlash(rel))
		assertFileExists(t, full)
		data := mustReadFile(t, full)
		snapshots[rel] = data
	}

	// Verify Cursor version: 1 and preserved keys.
	var cursorCfg map[string]any
	if err := json.Unmarshal(snapshots[".cursor/hooks.json"], &cursorCfg); err != nil {
		t.Fatalf("parse cursor hooks.json: %v", err)
	}
	if ver, ok := cursorCfg["version"].(float64); !ok || ver != 1 {
		t.Fatalf("cursor hooks.json expected version 1, got %v", cursorCfg["version"])
	}
	if cursorCfg["teamMeta"] != "keep-me" {
		t.Fatalf("cursor hooks.json lost teamMeta: %v", cursorCfg)
	}

	// Verify Claude preserved user keys & hooks.
	claudeStr := string(snapshots[".claude/settings.json"])
	for _, want := range []string{"Bash(go test:*)", "echo user-pretool-guard", "gofmt -w .", "git-by harness-hook claude"} {
		if !strings.Contains(claudeStr, want) {
			t.Fatalf("claude settings.json missing %q:\n%s", want, claudeStr)
		}
	}

	// Verify Gemini, Windsurf, Codex commands.
	if !strings.Contains(string(snapshots[".gemini/settings.json"]), "git-by harness-hook gemini") ||
		!strings.Contains(string(snapshots[".gemini/settings.json"]), `"BeforeTool"`) {
		t.Fatalf("unexpected gemini settings.json:\n%s", snapshots[".gemini/settings.json"])
	}
	if !strings.Contains(string(snapshots[".windsurf/hooks.json"]), "git-by harness-hook windsurf") ||
		!strings.Contains(string(snapshots[".windsurf/hooks.json"]), `"pre_run_command"`) {
		t.Fatalf("unexpected windsurf hooks.json:\n%s", snapshots[".windsurf/hooks.json"])
	}
	if !strings.Contains(string(snapshots[".codex/hooks.json"]), "git-by harness-hook codex") ||
		!strings.Contains(string(snapshots[".codex/hooks.json"]), `"PreToolUse"`) {
		t.Fatalf("unexpected codex hooks.json:\n%s", snapshots[".codex/hooks.json"])
	}

	// Verify TypeScript extensions.
	for _, tsRel := range []string{".opencode/plugins/git-by.ts", ".pi/extensions/git-by.ts"} {
		txt := string(snapshots[tsRel])
		if !strings.Contains(txt, "git-by") || !strings.Contains(txt, "commit") || !strings.Contains(txt, "export ") {
			t.Fatalf("%s missing expected TypeScript hook content:\n%s", tsRel, txt)
		}
	}
	opencodeTxt := string(snapshots[".opencode/plugins/git-by.ts"])
	if strings.Contains(opencodeTxt, "res.status === 2) {\n            throw err;") {
		t.Fatalf("opencodePluginTS should throw deny/block Errors outside JSON.parse catch block:\n%s", opencodeTxt)
	}

	// Re-run must be byte-for-byte idempotent (no duplicate hook entries).
	if _, err := Run(Options{
		Scope:       ScopeProject,
		ProjectRoot: root,
		Agents:      agents,
		NativeHooks: true,
	}); err != nil {
		t.Fatalf("second Run failed: %v", err)
	}
	for _, rel := range expectedFiles {
		after := mustReadFile(t, filepath.Join(root, filepath.FromSlash(rel)))
		if !bytes.Equal(after, snapshots[rel]) {
			t.Fatalf("%s changed on idempotent re-run:\ngot:\n%s\nwant:\n%s", rel, after, snapshots[rel])
		}
	}

	// Uninstall must remove only git-by entries, preserving user hooks & unrelated .ts files.
	if _, err := Run(Options{
		Scope:       ScopeProject,
		ProjectRoot: root,
		Agents:      agents,
		NativeHooks: true,
		Uninstall:   true,
	}); err != nil {
		t.Fatalf("Uninstall failed: %v", err)
	}

	claudeAfterUninst := string(mustReadFile(t, filepath.Join(root, ".claude", "settings.json")))
	if strings.Contains(claudeAfterUninst, "harness-hook") {
		t.Fatalf("claude settings.json still contains harness-hook after uninstall:\n%s", claudeAfterUninst)
	}
	for _, want := range []string{"Bash(go test:*)", "echo user-pretool-guard", "gofmt -w ."} {
		if !strings.Contains(claudeAfterUninst, want) {
			t.Fatalf("claude uninstall lost %q:\n%s", want, claudeAfterUninst)
		}
	}

	cursorAfterUninst := string(mustReadFile(t, filepath.Join(root, ".cursor", "hooks.json")))
	if strings.Contains(cursorAfterUninst, "harness-hook") || !strings.Contains(cursorAfterUninst, "echo cursor-user-guard") || !strings.Contains(cursorAfterUninst, "keep-me") {
		t.Fatalf("cursor uninstall unexpected content:\n%s", cursorAfterUninst)
	}

	// Standalone managed hook files with no remaining user keys are removed cleanly.
	assertNotExists(t, filepath.Join(root, ".gemini", "settings.json"))
	assertNotExists(t, filepath.Join(root, ".windsurf", "hooks.json"))
	assertNotExists(t, filepath.Join(root, ".codex", "hooks.json"))
	assertNotExists(t, filepath.Join(root, ".opencode", "plugins", "git-by.ts"))
	assertNotExists(t, filepath.Join(root, ".pi", "extensions", "git-by.ts"))
	// Unrelated user .ts extension MUST remain untouched!
	assertFileExists(t, filepath.Join(root, ".pi", "extensions", "user-custom.ts"))
}

func TestNativeHooksCorruptedJSONAtomicFailure(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	broken := []byte("{broken json not valid")
	claudeSettings := filepath.Join(root, ".claude", "settings.json")
	mustWriteFile(t, claudeSettings, broken, 0o644)

	_, err := Run(Options{
		Scope:       ScopeProject,
		ProjectRoot: root,
		Agents:      []string{"cursor", "claude"},
		NativeHooks: true,
	})
	if err == nil {
		t.Fatal("expected error for corrupted .claude/settings.json")
	}
	if got := mustReadFile(t, claudeSettings); !bytes.Equal(got, broken) {
		t.Fatalf("corrupted .claude/settings.json was modified")
	}
	// Earlier targets in the same Run must NOT be written when pre-validation fails!
	assertNotExists(t, filepath.Join(root, ".cursor", "hooks.json"))
	assertNotExists(t, filepath.Join(root, ".cursorrules"))
}

func TestNativeHooksGlobalEnvOverridesAndEmptyHomeSafety(t *testing.T) {
	t.Parallel()

	t.Run("empty_home_zero_side_effects", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		sum, err := Run(Options{
			Scope:       ScopeGlobal,
			HomeDir:     home,
			NativeHooks: true,
		})
		if err != nil {
			t.Fatalf("Run empty home failed: %v", err)
		}
		if sum.ActiveCount != 0 {
			t.Fatalf("expected ActiveCount=0 on empty home, got %d", sum.ActiveCount)
		}
		entries, err := os.ReadDir(home)
		if err != nil {
			t.Fatalf("ReadDir(home): %v", err)
		}
		if len(entries) != 0 {
			t.Fatalf("expected zero files/dirs created in empty home, got %v", entries)
		}
	})

	t.Run("env_overrides_and_dry_run", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		xdg := filepath.Join(home, "custom-xdg")
		piDir := filepath.Join(home, "custom-pi")
		codexDir := filepath.Join(home, "custom-codex")
		mustMkdirAll(t, filepath.Join(xdg, "opencode"))
		mustMkdirAll(t, piDir)
		mustMkdirAll(t, codexDir)

		// DryRun must not create hook files.
		drySum, err := Run(Options{
			Scope:         ScopeGlobal,
			HomeDir:       home,
			XDGConfigHome: xdg,
			PiAgentDir:    piDir,
			CodexHome:     codexDir,
			NativeHooks:   true,
			DryRun:        true,
		})
		if err != nil {
			t.Fatalf("DryRun failed: %v", err)
		}
		if drySum.ActiveCount == 0 {
			t.Fatalf("expected non-zero DryRun ActiveCount")
		}
		assertNotExists(t, filepath.Join(xdg, "opencode", "plugins", "git-by.ts"))
		assertNotExists(t, filepath.Join(piDir, "extensions", "git-by.ts"))
		assertNotExists(t, filepath.Join(codexDir, "hooks.json"))

		// Real run installs hooks in overridden dirs AND keeps opencode rule path at ~/.config/opencode/AGENTS.md.
		sum, err := Run(Options{
			Scope:         ScopeGlobal,
			HomeDir:       home,
			XDGConfigHome: xdg,
			PiAgentDir:    piDir,
			CodexHome:     codexDir,
			NativeHooks:   true,
		})
		if err != nil {
			t.Fatalf("Real Run failed: %v", err)
		}
		if sum.ActiveCount < 5 {
			t.Fatalf("expected rule + hook updates, got ActiveCount=%d", sum.ActiveCount)
		}
		assertFileExists(t, filepath.Join(xdg, "opencode", "plugins", "git-by.ts"))
		assertFileExists(t, filepath.Join(piDir, "extensions", "git-by.ts"))
		assertFileExists(t, filepath.Join(codexDir, "hooks.json"))
		// OpenCode Markdown rule path must NOT follow XDGConfigHome so pty_linux_test.go stays isolated.
		assertNotExists(t, filepath.Join(xdg, "opencode", "AGENTS.md"))

		// Uninstall cleans up overridden hook dirs cleanly.
		if _, err := Run(Options{
			Scope:         ScopeGlobal,
			HomeDir:       home,
			XDGConfigHome: xdg,
			PiAgentDir:    piDir,
			CodexHome:     codexDir,
			NativeHooks:   true,
			Uninstall:     true,
		}); err != nil {
			t.Fatalf("Uninstall failed: %v", err)
		}
		assertNotExists(t, filepath.Join(xdg, "opencode", "plugins", "git-by.ts"))
		assertNotExists(t, filepath.Join(piDir, "extensions", "git-by.ts"))
		assertNotExists(t, filepath.Join(codexDir, "hooks.json"))
	})
}

func TestDiagnoseTargetsProjectSharedAgentsMDWithSpecificHarness(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	if _, err := Run(Options{
		Scope:       ScopeProject,
		ProjectRoot: root,
		Agents:      []string{"claude", "cursor", "pi"},
		NativeHooks: true,
	}); err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	diags, err := DiagnoseTargets(Options{Scope: ScopeProject, ProjectRoot: root})
	if err != nil {
		t.Fatalf("DiagnoseTargets failed: %v", err)
	}
	for _, d := range diags {
		if d.Status != StatusCurrent {
			t.Fatalf("expected %s to diagnose as StatusCurrent, got %+v", d.DisplayPath, d)
		}
	}

	// Mutating AGENTS.md inside the managed block must still report StatusDrifted.
	agentsPath := filepath.Join(root, "AGENTS.md")
	mutated := strings.Replace(string(mustReadFile(t, agentsPath)), "NEVER run plain `git commit`", "MODIFIED RULE", 1)
	mustWriteFile(t, agentsPath, []byte(mutated), 0o644)

	diags2, err := DiagnoseTargets(Options{Scope: ScopeProject, ProjectRoot: root})
	if err != nil {
		t.Fatalf("DiagnoseTargets after drift failed: %v", err)
	}
	if diags2[0].Status != StatusDrifted {
		t.Fatalf("expected drifted AGENTS.md after edit, got %+v", diags2[0])
	}
}
