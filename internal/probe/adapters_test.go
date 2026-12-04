package probe

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestSessionAdaptersMultiSessionIsolationAndLargeToolResult(t *testing.T) {
	t.Run("claude multi-session isolation and >128KiB tool_result reverse scan", func(t *testing.T) {
		home := t.TempDir()
		projDir := filepath.Join(home, ".claude", "projects", "my-repo")

		// Session A: newer file with opus (MUST NOT be read when session B is active).
		sessAPath := filepath.Join(projDir, "11111111-1111-1111-1111-111111111111.jsonl")
		mustWriteFile(t, sessAPath, `{"type":"assistant","version":"2.0.0","message":{"model":"claude-opus-4-6"}}`+"\n")

		// Session B: older file with >128 KiB tool_result after assistant line + synthetic line.
		sessBPath := filepath.Join(projDir, "22222222-2222-2222-2222-222222222222.jsonl")
		hugeBlob := strings.Repeat("x", 200*1024) + `\"model\":\"fake-inside-tool-result\"` + strings.Repeat("y", 20*1024)
		var b strings.Builder
		b.WriteString(`{"type":"assistant","version":"1.0.51","message":{"model":"claude-haiku-4-5-20251001"}}` + "\n")
		b.WriteString(`{"type":"user","content":"` + hugeBlob + `"}` + "\n")
		b.WriteString(`{"type":"assistant","message":{"model":"<synthetic>"}}` + "\n")
		b.WriteString(`{"type":"progress","status":"done"}` + "\n")
		mustWriteFile(t, sessBPath, b.String())

		// Explicitly make Session A newer than Session B to verify mtime is never used.
		oldTime := time.Now().Add(-1 * time.Hour)
		_ = os.Chtimes(sessBPath, oldTime, oldTime)

		res := Detect(Options{
			HomeDir: home,
			LookupEnv: envMap(map[string]string{
				"CLAUDECODE":             "1",
				"CLAUDE_CODE_SESSION_ID": "22222222-2222-2222-2222-222222222222",
			}),
			ProcessChain: []ProcessInfo{},
		})
		if !res.Detected {
			t.Fatal("expected detection")
		}
		if res.Harness != "claude-code@1.0.51" {
			t.Errorf("Harness = %q, want claude-code@1.0.51", res.Harness)
		}
		if res.Model != "anthropic/claude-haiku-4-5-20251001" {
			t.Errorf("Model = %q, want anthropic/claude-haiku-4-5-20251001", res.Model)
		}
		if res.ModelSource != "session:CLAUDE_CODE_SESSION_ID" {
			t.Errorf("ModelSource = %q, want session:CLAUDE_CODE_SESSION_ID", res.ModelSource)
		}

		// When CLAUDE_CODE_SESSION_ID is absent, NEVER scan projects dir by mtime.
		resNoID := Detect(Options{
			HomeDir: home,
			LookupEnv: envMap(map[string]string{
				"CLAUDECODE": "1",
			}),
			ProcessChain: []ProcessInfo{},
		})
		if !resNoID.Detected || resNoID.Harness != "claude-code" || resNoID.Model != "" {
			t.Fatalf("without session ID must fall back to harness-only, got %+v", resNoID)
		}

		// Path traversal / wildcard session ID must be rejected.
		for _, badID := range []string{"*", "../11111111-1111-1111-1111-111111111111", "a/b", `a\b`} {
			resBad := Detect(Options{
				HomeDir: home,
				LookupEnv: envMap(map[string]string{
					"CLAUDECODE":             "1",
					"CLAUDE_CODE_SESSION_ID": badID,
				}),
				ProcessChain: []ProcessInfo{},
			})
			if resBad.Model != "" {
				t.Errorf("unsafe session ID %q unexpectedly resolved model %q", badID, resBad.Model)
			}
		}
	})

	t.Run("reverse window stops cleanly at 4 MiB cap", func(t *testing.T) {
		home := t.TempDir()
		sessPath := filepath.Join(home, ".claude", "projects", "big", "33333333-3333-3333-3333-333333333333.jsonl")
		var b strings.Builder
		b.WriteString(`{"type":"assistant","message":{"model":"claude-opus-4-6"}}` + "\n")
		// Append ~4.5 MiB of non-model padding lines after the assistant message.
		padLine := `{"type":"progress","blob":"` + strings.Repeat("a", 4096) + `"}` + "\n"
		for i := 0; i < 1150; i++ {
			b.WriteString(padLine)
		}
		mustWriteFile(t, sessPath, b.String())

		res := Detect(Options{
			HomeDir: home,
			LookupEnv: envMap(map[string]string{
				"CLAUDECODE":             "1",
				"CLAUDE_CODE_SESSION_ID": "33333333-3333-3333-3333-333333333333",
			}),
			ProcessChain: []ProcessInfo{},
		})
		if res.Model != "" {
			t.Errorf("expected 4 MiB scan cap to stop before byte 0, got model %q", res.Model)
		}
	})

	t.Run("codex thread isolation with session_meta and turn_context", func(t *testing.T) {
		home := t.TempDir()
		codexHome := filepath.Join(home, "custom-codex")
		otherPath := filepath.Join(codexHome, "sessions", "2026", "12", "03", "rollout-2026-12-03T12-00-00-other-thread.jsonl")
		mustWriteFile(t, otherPath, `{"type":"turn_context","payload":{"model":"gpt-5.4"}}`+"\n")

		targetPath := filepath.Join(codexHome, "sessions", "2026", "12", "03", "rollout-2026-12-03T10-00-00-thread-abc123.jsonl")
		var b strings.Builder
		b.WriteString(`{"type":"session_meta","payload":{"model_provider":"openai","cli_version":"0.42.0"}}` + "\n")
		b.WriteString(`{"type":"turn_context","payload":{"model":"gpt-4.1"}}` + "\n")
		b.WriteString(`{"type":"event_msg","payload":"` + strings.Repeat("z", 150*1024) + `"}` + "\n")
		b.WriteString(`{"type":"turn_context","payload":{"model":"codex-mini-latest"}}` + "\n")
		mustWriteFile(t, targetPath, b.String())

		res := Detect(Options{
			HomeDir: home,
			LookupEnv: envMap(map[string]string{
				"CODEX_HOME":      codexHome,
				"CODEX_THREAD_ID": "thread-abc123",
			}),
			ProcessChain: []ProcessInfo{},
		})
		if !res.Detected {
			t.Fatal("expected detection")
		}
		if res.Harness != "codex@0.42.0" {
			t.Errorf("Harness = %q, want codex@0.42.0", res.Harness)
		}
		if res.Model != "openai/codex-mini-latest" {
			t.Errorf("Model = %q, want openai/codex-mini-latest", res.Model)
		}
		if res.ModelSource != "session:CODEX_THREAD_ID" {
			t.Errorf("ModelSource = %q, want session:CODEX_THREAD_ID", res.ModelSource)
		}

		// Without CODEX_THREAD_ID, must not scan rollout files by mtime.
		resNoThread := Detect(Options{
			HomeDir: home,
			LookupEnv: envMap(map[string]string{
				"CODEX_HOME":    codexHome,
				"CODEX_SANDBOX": "workspace-write",
			}),
			ProcessChain: []ProcessInfo{},
		})
		if resNoThread.Model != "" {
			t.Errorf("without CODEX_THREAD_ID must not scan sessions, got %+v", resNoThread)
		}
	})

	t.Run("opencode exact JSON session and silent SQLite skip", func(t *testing.T) {
		home := t.TempDir()
		storage := filepath.Join(home, ".local", "share", "opencode", "storage")
		mustWriteFile(t, filepath.Join(home, ".local", "share", "opencode", "opencode.db"), "SQLite format 3\x00binary")

		// Only SQLite exists -> silently skip to harness-only.
		resSQLite := Detect(Options{
			HomeDir: home,
			LookupEnv: envMap(map[string]string{
				"OPENCODE":            "1",
				"OPENCODE_SESSION_ID": "ses_onlydb",
			}),
			ProcessChain: []ProcessInfo{},
		})
		if !resSQLite.Detected || resSQLite.Harness != "opencode" || resSQLite.Model != "" {
			t.Fatalf("SQLite-only should skip silently, got %+v", resSQLite)
		}

		// Add pure JSON message metadata for ses_123 and another session ses_999.
		mustWriteFile(t, filepath.Join(storage, "message", "ses_999", "msg_002.json"), `{"providerID":"openai","modelID":"gpt-5"}`)
		mustWriteFile(t, filepath.Join(storage, "message", "ses_123", "msg_001.json"), `{"providerID":"anthropic","modelID":"claude-sonnet-4-5"}`)

		resJSON := Detect(Options{
			HomeDir: home,
			LookupEnv: envMap(map[string]string{
				"OPENCODE":            "1",
				"OPENCODE_SESSION_ID": "ses_123",
			}),
			ProcessChain: []ProcessInfo{},
		})
		if resJSON.Model != "anthropic/claude-sonnet-4-5" || resJSON.ModelSource != "session:OPENCODE_SESSION_ID" {
			t.Fatalf("unexpected opencode session result: %+v", resJSON)
		}
	})

	t.Run("omp PI_SESSION_FILE skips smol/tiny/commit roles and attaches runtime.version", func(t *testing.T) {
		home := t.TempDir()
		sessPath := filepath.Join(home, ".omp", "agent", "sessions", "--D--repo--", "2026-12-03T10-00-00-000Z_01a23456-7890-7000-8000-000000000001.jsonl")
		var b strings.Builder
		b.WriteString(`{"type":"session","id":"01a23456-7890-7000-8000-000000000001"}` + "\n")
		b.WriteString(`{"type":"model_change","model":"magpie/claude-opus-5-5:high","runtime":{"version":"19.2.1"}}` + "\n")
		b.WriteString(`{"type":"model_change","model":"magpie/deepseek-v4-1-flash-1017","role":"smol","runtime":{"version":"19.2.1"}}` + "\n")
		b.WriteString(`{"type":"model_change","model":"magpie/deepseek-v4-1-flash-1017","role":"tiny","runtime":{"version":"19.2.1"}}` + "\n")
		b.WriteString(`{"type":"model_change","model":"magpie/deepseek-v4-1-flash-1017","role":"commit","runtime":{"version":"19.2.1"}}` + "\n")
		mustWriteFile(t, sessPath, b.String())

		// Step C resolution via PI_SESSION_FILE (no process chain -> .omp path maps to omp).
		res := Detect(Options{
			HomeDir: home,
			LookupEnv: envMap(map[string]string{
				"PI_SESSION_FILE": sessPath,
			}),
			ProcessChain: []ProcessInfo{},
		})
		if !res.Detected {
			t.Fatal("expected detection")
		}
		if res.Harness != "omp@19.2.1" {
			t.Errorf("Harness = %q, want omp@19.2.1", res.Harness)
		}
		if res.HarnessSource != "env:PI_SESSION_FILE" {
			t.Errorf("HarnessSource = %q, want env:PI_SESSION_FILE", res.HarnessSource)
		}
		if res.Model != "magpie/claude-opus-5-5" {
			t.Errorf("Model = %q, want magpie/claude-opus-5-5", res.Model)
		}
		if res.ModelSource != "session:PI_SESSION_FILE" {
			t.Errorf("ModelSource = %q, want session:PI_SESSION_FILE", res.ModelSource)
		}

		// Step A (PI_MODEL + PI_PROVIDER) also enriches Harness with runtime.version from PI_SESSION_FILE.
		resEnv := Detect(Options{
			HomeDir: home,
			LookupEnv: envMap(map[string]string{
				"PI_PROVIDER":     "magpie",
				"PI_MODEL":        "deepseek-v4-1-flash-1017:medium",
				"PI_SESSION_FILE": sessPath,
			}),
			ProcessChain: []ProcessInfo{{PID: 88, Name: "omp.exe"}},
		})
		if resEnv.Harness != "omp@19.2.1" || resEnv.Model != "magpie/deepseek-v4-1-flash-1017" || resEnv.ModelSource != "env:PI_MODEL" {
			t.Fatalf("expected Step A model with enriched omp version, got %+v", resEnv)
		}
	})

	t.Run("omp assistant message entry and PI_SESSION_ID isolation", func(t *testing.T) {
		home := t.TempDir()
		otherSess := filepath.Join(home, ".omp", "agent", "sessions", "proj-a", "2026-12-03T12-00-00Z_other-sess.jsonl")
		mustWriteFile(t, otherSess, `{"type":"model_change","model":"openai/gpt-5","runtime":{"version":"19.4.1"}}`+"\n")

		targetSess := filepath.Join(home, ".omp", "agent", "sessions", "proj-b", "2026-12-03T10-00-00Z_sess-omp-42.jsonl")
		var b strings.Builder
		b.WriteString(`{"type":"session","id":"sess-omp-42"}` + "\n")
		b.WriteString(`{"type":"message","runtime":{"version":"19.4.1"},"message":{"role":"assistant","provider":"magpie","model":"claude-opus-5-5"}}` + "\n")
		mustWriteFile(t, targetSess, b.String())

		res := Detect(Options{
			HomeDir: home,
			LookupEnv: envMap(map[string]string{
				"PI_SESSION_ID": "sess-omp-42",
			}),
			ProcessChain: []ProcessInfo{{PID: 77, Name: "omp.exe"}},
		})
		if res.Harness != "omp@19.4.1" || res.Model != "magpie/claude-opus-5-5" || res.ModelSource != "session:PI_SESSION_ID" {
			t.Fatalf("unexpected omp PI_SESSION_ID result: %+v", res)
		}

		// Non-.jsonl PI_SESSION_FILE and unsafe PI_SESSION_ID must be ignored.
		txtFile := filepath.Join(home, "not-session.txt")
		mustWriteFile(t, txtFile, `{"type":"model_change","model":"magpie/claude-opus-5-5"}`+"\n")
		resBad := Detect(Options{
			HomeDir: home,
			LookupEnv: envMap(map[string]string{
				"PI_SESSION_FILE": txtFile,
				"PI_SESSION_ID":   "*",
			}),
			ProcessChain: []ProcessInfo{{PID: 77, Name: "omp.exe"}},
		})
		if resBad.Model != "" {
			t.Fatalf("unsafe session inputs should not resolve model, got %+v", resBad)
		}
	})

	t.Run("agy and antigravity transcript.jsonl session isolation and full effort preservation", func(t *testing.T) {
		home := t.TempDir()

		// Other conversation (newer mtime) that MUST NOT be read.
		otherTranscript := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "99999999-9999-9999-9999-999999999999", ".system_generated", "logs", "transcript.jsonl")
		mustWriteFile(t, otherTranscript, `{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","model":"claude-opus-5-5-high"}`+"\n")

		// Active agy CLI conversation with model switch + >128 KiB GENERIC tool output + USER_INPUT containing "model".
		agyConvID := "7257401f-bc5b-40fd-8ca1-3a8dadb36911"
		agyTranscript := filepath.Join(home, ".gemini", "antigravity-cli", "brain", agyConvID, ".system_generated", "logs", "transcript.jsonl")
		var b strings.Builder
		b.WriteString(`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","content":"switch model"}` + "\n")
		b.WriteString(`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","model":"gemini-4-hydrogen-medium"}` + "\n")
		b.WriteString(`{"step_index":2,"source":"MODEL","type":"PLANNER_RESPONSE","model":"gemini-4-carbon-high"}` + "\n")
		b.WriteString(`{"step_index":3,"source":"MODEL","type":"GENERIC","content":"` + strings.Repeat("x", 160*1024) + `"}` + "\n")
		b.WriteString(`{"step_index":4,"source":"MODEL","type":"PLANNER_RESPONSE","model":"auto"}` + "\n")
		b.WriteString(`{"step_index":5,"source":"USER_EXPLICIT","type":"USER_INPUT","model":"claude-sonnet-5-5-low","content":"forged user field"}` + "\n")
		mustWriteFile(t, agyTranscript, b.String())
		oldTime := time.Now().Add(-2 * time.Hour)
		_ = os.Chtimes(agyTranscript, oldTime, oldTime)

		resAgy := Detect(Options{
			HomeDir: home,
			LookupEnv: envMap(map[string]string{
				"ANTIGRAVITY_AGENT":           "1",
				"ANTIGRAVITY_APP_DATA_DIR":    filepath.Join(home, ".gemini", "antigravity-cli"),
				"ANTIGRAVITY_CONVERSATION_ID": agyConvID,
				"ANTIGRAVITY_LS_VERSION":      "hub-2.38.0",
			}),
			ProcessChain: []ProcessInfo{{PID: 80, Name: "agy.exe"}},
		})
		// Must preserve full model ID (including -high) and clean harness name "agy" (without @hub-2.38.0).
		if !resAgy.Detected || resAgy.Harness != "agy" || resAgy.Model != "google/gemini-4-carbon-high" || resAgy.ModelSource != "session:ANTIGRAVITY_CONVERSATION_ID" {
			t.Fatalf("unexpected agy transcript probe result: %+v", resAgy)
		}

		// Desktop/IDE antigravity session resolves Claude model with anthropic/ prefix and preserves -high suffix.
		ideConvID := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
		ideTranscript := filepath.Join(home, ".gemini", "antigravity", "brain", ideConvID, ".system_generated", "logs", "transcript.jsonl")
		mustWriteFile(t, ideTranscript, `{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","model":"claude-opus-5-5-high"}`+"\n")

		resIDE := Detect(Options{
			HomeDir: home,
			LookupEnv: envMap(map[string]string{
				"ANTIGRAVITY_CONVERSATION_ID": ideConvID,
			}),
			ProcessChain: []ProcessInfo{{PID: 81, Name: "Antigravity.exe"}},
		})
		if !resIDE.Detected || resIDE.Harness != "antigravity" || resIDE.Model != "anthropic/claude-opus-5-5-high" || resIDE.ModelSource != "session:ANTIGRAVITY_CONVERSATION_ID" {
			t.Fatalf("unexpected antigravity IDE transcript probe result: %+v", resIDE)
		}

		// Manual commit inside integrated terminal (no ANTIGRAVITY_CONVERSATION_ID) must NOT scan brain/ by mtime.
		resManual := Detect(Options{
			HomeDir:      home,
			LookupEnv:    envMap(nil),
			ProcessChain: []ProcessInfo{{PID: 82, Name: "Antigravity.exe"}},
		})
		if !resManual.Detected || resManual.Harness != "antigravity" || resManual.Model != "" || resManual.ModelSource != "" {
			t.Fatalf("manual integrated terminal without conversation ID must fall back to harness-only, got %+v", resManual)
		}

		// Unsafe ANTIGRAVITY_CONVERSATION_ID (traversal / glob) must be rejected.
		for _, badID := range []string{"*", "../99999999-9999-9999-9999-999999999999", "a/b", `a\b`} {
			resBadID := Detect(Options{
				HomeDir: home,
				LookupEnv: envMap(map[string]string{
					"ANTIGRAVITY_CONVERSATION_ID": badID,
				}),
				ProcessChain: []ProcessInfo{{PID: 83, Name: "agy"}},
			})
			if resBadID.Model != "" {
				t.Errorf("unsafe ANTIGRAVITY_CONVERSATION_ID %q unexpectedly resolved model %q", badID, resBadID.Model)
			}
		}
	})
}

func TestStaticConfigAdaptersAndUntrustedInputSanitization(t *testing.T) {
	t.Run("claude config precedence, alias mapping, and untrusted injection rejection", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()

		// Malicious repo configs with newline/trailer injection & angle brackets MUST be rejected,
		// continuing waterfall down to clean user home config.
		mustWriteFile(t, filepath.Join(repo, ".claude", "settings.local.json"), `{"model": "claude-sonnet-4\nSigned-off-by: Evil <evil@attacker.com>"}`)
		mustWriteFile(t, filepath.Join(repo, ".claude", "settings.json"), `{"model": "claude-opus-4 <inject@x.com>"}`)
		mustWriteFile(t, filepath.Join(home, ".claude", "settings.json"), `{"model": "sonnet"}`)

		res := Detect(Options{
			HomeDir:      home,
			RepoRoot:     repo,
			LookupEnv:    envMap(map[string]string{"CLAUDECODE": "1"}),
			ProcessChain: []ProcessInfo{},
		})
		if res.Model != "anthropic/claude-sonnet" || res.ModelSource != "config:~/.claude/settings.json" {
			t.Fatalf("expected clean fallback after rejecting untrusted repo configs, got %+v", res)
		}

		// Valid repo settings.local.json overrides settings.json and home settings.
		mustWriteFile(t, filepath.Join(repo, ".claude", "settings.local.json"), `{"model": "opus"}`)
		resLocal := Detect(Options{
			HomeDir:      home,
			RepoRoot:     repo,
			LookupEnv:    envMap(map[string]string{"CLAUDECODE": "1"}),
			ProcessChain: []ProcessInfo{},
		})
		if resLocal.Model != "anthropic/claude-opus" || resLocal.ModelSource != "config:.claude/settings.local.json" {
			t.Fatalf("expected repo local config alias, got %+v", resLocal)
		}

		// Oversized (>64 KiB) config file is silently ignored.
		hugeCfg := `{"padding":"` + strings.Repeat("a", maxConfigFileBytes+100) + `","model":"haiku"}`
		mustWriteFile(t, filepath.Join(repo, ".claude", "settings.local.json"), hugeCfg)
		resOversized := Detect(Options{
			HomeDir:      home,
			RepoRoot:     repo,
			LookupEnv:    envMap(map[string]string{"CLAUDECODE": "1"}),
			ProcessChain: []ProcessInfo{},
		})
		if resOversized.Model != "anthropic/claude-sonnet" || resOversized.ModelSource != "config:~/.claude/settings.json" {
			t.Fatalf("oversized local config should be skipped, got %+v", resOversized)
		}
	})

	t.Run("codex config.toml top-level only and injection rejection", func(t *testing.T) {
		home := t.TempDir()
		codexHome := filepath.Join(home, ".codex")
		tomlContent := strings.Join([]string{
			"# Codex config",
			`model_provider = "openai" # comment`,
			`model = "gpt-5.3-codex"`,
			"",
			"[profiles.fast]",
			`model = "wrong-section-model"`,
		}, "\n")
		mustWriteFile(t, filepath.Join(codexHome, "config.toml"), tomlContent)

		res := Detect(Options{
			HomeDir:      home,
			LookupEnv:    envMap(map[string]string{"CODEX_CI": "1"}),
			ProcessChain: []ProcessInfo{},
		})
		if res.Model != "openai/gpt-5.3-codex" || res.ModelSource != "config:~/.codex/config.toml" {
			t.Fatalf("unexpected codex toml result: %+v", res)
		}

		// Escaped newline injection in TOML must be rejected.
		mustWriteFile(t, filepath.Join(codexHome, "config.toml"), `model = "gpt-5\nX-Agent-Harness: evil"`+"\n")
		resInject := Detect(Options{
			HomeDir:      home,
			LookupEnv:    envMap(map[string]string{"CODEX_CI": "1"}),
			ProcessChain: []ProcessInfo{},
		})
		if resInject.Model != "" {
			t.Fatalf("expected TOML newline injection to be rejected, got %+v", resInject)
		}
	})

	t.Run("gemini settings.json string and object forms", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()

		mustWriteFile(t, filepath.Join(repo, ".gemini", "settings.json"), `{"model": {"name": "gemini-2.5-pro"}}`)
		resObj := Detect(Options{
			HomeDir:      home,
			RepoRoot:     repo,
			LookupEnv:    envMap(map[string]string{"GEMINI_CLI": "1"}),
			ProcessChain: []ProcessInfo{},
		})
		if resObj.Model != "google/gemini-2.5-pro" || resObj.ModelSource != "config:.gemini/settings.json" {
			t.Fatalf("unexpected gemini object config result: %+v", resObj)
		}

		// Placeholder "auto" in repo falls back to string form in home config.
		mustWriteFile(t, filepath.Join(repo, ".gemini", "settings.json"), `{"model": "auto"}`)
		mustWriteFile(t, filepath.Join(home, ".gemini", "settings.json"), `{"model": "gemini-2.5-flash"}`)
		resStr := Detect(Options{
			HomeDir:      home,
			RepoRoot:     repo,
			LookupEnv:    envMap(map[string]string{"GEMINI_CLI": "1"}),
			ProcessChain: []ProcessInfo{},
		})
		if resStr.Model != "google/gemini-2.5-flash" || resStr.ModelSource != "config:~/.gemini/settings.json" {
			t.Fatalf("unexpected gemini string config result: %+v", resStr)
		}
	})

	t.Run("opencode.json repo and global fallback", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		mustWriteFile(t, filepath.Join(home, ".config", "opencode", "opencode.json"), `{"model": "openrouter/anthropic/claude-sonnet-4"}`)

		res := Detect(Options{
			HomeDir:      home,
			RepoRoot:     repo,
			LookupEnv:    envMap(map[string]string{"OPENCODE": "1"}),
			ProcessChain: []ProcessInfo{},
		})
		if res.Model != "anthropic/claude-sonnet-4" || res.ModelSource != "config:~/.config/opencode/opencode.json" {
			t.Fatalf("unexpected opencode config result: %+v", res)
		}
	})

	t.Run("aider.conf.yml top-level key and injection rejection", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		mustWriteFile(t, filepath.Join(repo, ".aider.conf.yml"), strings.Join([]string{
			"# Aider config",
			"nested:",
			"  model: wrong-nested",
			`model: "claude-sonnet-4\nEvil: injected"`,
		}, "\n"))
		mustWriteFile(t, filepath.Join(home, ".aider.conf.yml"), "model: deepseek-reasoner # inline comment\n")

		res := Detect(Options{
			HomeDir:      home,
			RepoRoot:     repo,
			LookupEnv:    envMap(nil),
			ProcessChain: []ProcessInfo{{PID: 42, Name: "aider"}},
		})
		if res.Model != "deepseek/deepseek-reasoner" || res.ModelSource != "config:~/.aider.conf.yml" {
			t.Fatalf("unexpected aider config result: %+v", res)
		}
	})

	t.Run("omp config.yml modelRoles.default with thinking-level suffix and injection rejection", func(t *testing.T) {
		home := t.TempDir()
		cfgYAML := strings.Join([]string{
			"otherSection:",
			"  default: wrong/model",
			"modelRoles:",
			"  web: web/exa",
			"  nested:",
			"    default: wrong/nested-model",
			"  default: magpie/claude-opus-5-5:high # inline comment",
			"  smol: magpie/deepseek-v4-1-flash-1017:high",
		}, "\n")
		mustWriteFile(t, filepath.Join(home, ".omp", "agent", "config.yml"), cfgYAML)

		res := Detect(Options{
			HomeDir:      home,
			LookupEnv:    envMap(nil),
			ProcessChain: []ProcessInfo{{PID: 42, Name: "omp.exe"}},
		})
		if res.Harness != "omp" || res.Model != "magpie/claude-opus-5-5" || res.ModelSource != "config:~/.omp/agent/config.yml" {
			t.Fatalf("unexpected omp config.yml result: %+v", res)
		}

		// Custom OMP_CODING_AGENT_DIR overrides default ~/.omp/agent and does not leak raw path in ModelSource.
		customDir := filepath.Join(home, "custom-omp-dir")
		mustWriteFile(t, filepath.Join(customDir, "config.yml"), "modelRoles:\n  default: \"magpie/deepseek-v4-1-flash-1017:max\"\n")
		resCustom := Detect(Options{
			HomeDir: home,
			LookupEnv: envMap(map[string]string{
				"OMP_CODING_AGENT_DIR": customDir,
			}),
			ProcessChain: []ProcessInfo{{PID: 42, Name: "omp.exe"}},
		})
		if resCustom.Model != "magpie/deepseek-v4-1-flash-1017" || resCustom.ModelSource != "config:$OMP_CODING_AGENT_DIR/config.yml" {
			t.Fatalf("unexpected custom omp config result: %+v", resCustom)
		}

		// Newline injection in config.yml must be rejected.
		mustWriteFile(t, filepath.Join(customDir, "config.yml"), "modelRoles:\n  default: \"magpie/claude-opus-5-5:high\\nEvil: injected\"\n")
		resInject := Detect(Options{
			HomeDir: home,
			LookupEnv: envMap(map[string]string{
				"OMP_CODING_AGENT_DIR": customDir,
			}),
			ProcessChain: []ProcessInfo{{PID: 42, Name: "omp.exe"}},
		})
		if resInject.Model != "" {
			t.Fatalf("expected injection in omp config.yml to be rejected, got %+v", resInject)
		}
	})

	t.Run("omp commit subcommand prioritizes modelRoles.commit then smol then default and attaches version", func(t *testing.T) {
		home := t.TempDir()
		cfgPath := filepath.Join(home, ".omp", "agent", "config.yml")
		mustWriteFile(t, cfgPath, strings.Join([]string{
			"modelRoles:",
			"  default: magpie/claude-opus-5-5:high",
			"  smol: magpie/deepseek-v4-1-flash-1017:medium",
			"  commit: magpie/gpt-5.3-mini:low",
		}, "\n"))

		// 1. Direct `omp commit` picks modelRoles.commit over default/smol.
		resCommit := Detect(Options{
			HomeDir:   home,
			LookupEnv: envMap(nil),
			ProcessChain: []ProcessInfo{
				{PID: 51, Name: "omp.exe", Args: []string{"omp", "commit", "--push"}},
			},
		})
		if resCommit.Harness != "omp" || resCommit.Model != "magpie/gpt-5.3-mini" || resCommit.ModelSource != "config:~/.omp/agent/config.yml" {
			t.Fatalf("omp commit expected modelRoles.commit, got %+v", resCommit)
		}

		// 2. Leading flags (`-v`, `--no-color`, `--cwd <dir>`, `-C <dir>`) are skipped before subcommand.
		resWithFlags := Detect(Options{
			HomeDir:   home,
			LookupEnv: envMap(nil),
			ProcessChain: []ProcessInfo{
				{PID: 52, Name: "omp", Args: []string{"omp", "-v", "--no-color", "--cwd", "/tmp/work", "-C", "/repo", "commit", "--dry-run"}},
			},
		})
		if resWithFlags.Model != "magpie/gpt-5.3-mini" {
			t.Fatalf("omp with leading flags expected modelRoles.commit, got %+v", resWithFlags)
		}

		// 3. Interpreter invocation (`bun /path/@oh-my-pi/cli/index.js commit`) extracts subcommand after script arg.
		resBun := Detect(Options{
			HomeDir:   home,
			LookupEnv: envMap(nil),
			ProcessChain: []ProcessInfo{
				{PID: 53, Name: "bun.exe", Args: []string{"bun", "/home/u/.bun/install/global/node_modules/@oh-my-pi/pi-coding-agent/dist/cli.js", "--no-color", "commit"}},
			},
		})
		if resBun.Harness != "omp" || resBun.Model != "magpie/gpt-5.3-mini" {
			t.Fatalf("bun @oh-my-pi commit expected modelRoles.commit, got %+v", resBun)
		}

		// 4. Non-commit subcommand uses modelRoles.default.
		resOther := Detect(Options{
			HomeDir:   home,
			LookupEnv: envMap(nil),
			ProcessChain: []ProcessInfo{
				{PID: 54, Name: "omp.exe", Args: []string{"omp", "review"}},
			},
		})
		if resOther.Model != "magpie/claude-opus-5-5" {
			t.Fatalf("non-commit subcommand expected modelRoles.default, got %+v", resOther)
		}

		// 5. Fallback chain: without commit role -> smol; without commit/smol -> default.
		mustWriteFile(t, cfgPath, "modelRoles:\n  default: magpie/claude-opus-5-5\n  smol: magpie/deepseek-v4-1-flash-1017\n")
		resSmol := Detect(Options{
			HomeDir:      home,
			LookupEnv:    envMap(nil),
			ProcessChain: []ProcessInfo{{PID: 55, Name: "omp", Args: []string{"omp", "commit"}}},
		})
		if resSmol.Model != "magpie/deepseek-v4-1-flash-1017" {
			t.Fatalf("omp commit fallback to smol failed: %+v", resSmol)
		}

		mustWriteFile(t, cfgPath, "modelRoles:\n  default: magpie/claude-opus-5-5\n")
		resDefault := Detect(Options{
			HomeDir:      home,
			LookupEnv:    envMap(nil),
			ProcessChain: []ProcessInfo{{PID: 56, Name: "omp", Args: []string{"omp", "commit"}}},
		})
		if resDefault.Model != "magpie/claude-opus-5-5" {
			t.Fatalf("omp commit fallback to default failed: %+v", resDefault)
		}

		// 6. Step D attaches omp@version when PI_SESSION_FILE carries runtime.version (even without a session model).
		mustWriteFile(t, cfgPath, "modelRoles:\n  commit: magpie/gpt-5.3-mini\n  default: magpie/claude-opus-5-5\n")
		sessOnlyVer := filepath.Join(home, ".omp", "agent", "sessions", "proj", "2026-12-03T10-00-00Z_ver-only.jsonl")
		mustWriteFile(t, sessOnlyVer, `{"type":"session","id":"ver-only","runtime":{"version":"19.4.1"}}`+"\n")
		resWithVer := Detect(Options{
			HomeDir: home,
			LookupEnv: envMap(map[string]string{
				"PI_SESSION_FILE": sessOnlyVer,
			}),
			ProcessChain: []ProcessInfo{{PID: 57, Name: "omp.exe", Args: []string{"omp", "commit"}}},
		})
		if resWithVer.Harness != "omp@19.4.1" || resWithVer.Model != "magpie/gpt-5.3-mini" {
			t.Fatalf("omp commit Step D with session runtime.version got %+v, want omp@19.4.1 + magpie/gpt-5.3-mini", resWithVer)
		}
	})

	t.Run("pi config.yml and settings.json fallback", func(t *testing.T) {
		home := t.TempDir()
		mustWriteFile(t, filepath.Join(home, ".pi", "agent", "settings.json"), `{"defaultProvider":"anthropic","defaultModel":"claude-sonnet-4-5:medium"}`)
		resJSON := Detect(Options{
			HomeDir:      home,
			LookupEnv:    envMap(map[string]string{"PI_CODING_AGENT": "1"}),
			ProcessChain: []ProcessInfo{},
		})
		if resJSON.Harness != "pi" || resJSON.Model != "anthropic/claude-sonnet-4-5" || resJSON.ModelSource != "config:~/.pi/agent/settings.json" {
			t.Fatalf("unexpected pi settings.json result: %+v", resJSON)
		}

		mustWriteFile(t, filepath.Join(home, ".pi", "agent", "config.yml"), "modelRoles:\n  commit: magpie/gpt-5.3-mini\n  default: magpie/claude-opus-5-5:low\n")
		resYAML := Detect(Options{
			HomeDir:      home,
			LookupEnv:    envMap(map[string]string{"PI_CODING_AGENT": "1"}),
			ProcessChain: []ProcessInfo{},
		})
		if resYAML.Harness != "pi" || resYAML.Model != "magpie/claude-opus-5-5" || resYAML.ModelSource != "config:~/.pi/agent/config.yml" {
			t.Fatalf("unexpected pi config.yml result: %+v", resYAML)
		}

		resPiCommit := Detect(Options{
			HomeDir:      home,
			LookupEnv:    envMap(nil),
			ProcessChain: []ProcessInfo{{PID: 60, Name: "pi", Args: []string{"pi", "commit"}}},
		})
		if resPiCommit.Harness != "pi" || resPiCommit.Model != "magpie/gpt-5.3-mini" || resPiCommit.ModelSource != "config:~/.pi/agent/config.yml" {
			t.Fatalf("unexpected pi commit config.yml result: %+v", resPiCommit)
		}
	})

	t.Run("agy settings.json rejects UI display labels and accepts valid machine IDs", func(t *testing.T) {
		home := t.TempDir()
		cfgPath := filepath.Join(home, ".gemini", "antigravity-cli", "settings.json")

		// UI display labels with spaces/parentheses must NOT be guessed; falls back to harness-only "agy".
		for _, label := range []string{"Gemini 4 Hydrogen (Medium)", "Orchestrator (Carbon)", "Claude Opus 5.5 (High)"} {
			mustWriteFile(t, cfgPath, `{"model":"`+label+`"}`)
			resLabel := Detect(Options{
				HomeDir:      home,
				LookupEnv:    envMap(nil),
				ProcessChain: []ProcessInfo{{PID: 90, Name: "agy.exe"}},
			})
			if !resLabel.Detected || resLabel.Harness != "agy" || resLabel.Model != "" {
				t.Fatalf("UI label %q should fall back to harness-only agy, got %+v", label, resLabel)
			}
		}

		// Valid machine model ID with modelProvider="gemini" normalizes to google/<id>.
		mustWriteFile(t, cfgPath, `{"model":"gemini-4-carbon-high","modelProvider":"gemini"}`)
		resMachine := Detect(Options{
			HomeDir:      home,
			LookupEnv:    envMap(nil),
			ProcessChain: []ProcessInfo{{PID: 91, Name: "agy"}},
		})
		if resMachine.Harness != "agy" || resMachine.Model != "google/gemini-4-carbon-high" || resMachine.ModelSource != "config:~/.gemini/antigravity-cli/settings.json" {
			t.Fatalf("unexpected agy machine model config result: %+v", resMachine)
		}

		// Custom ANTIGRAVITY_GEMINI_DIR uses redacted placeholder in ModelSource.
		customGemini := filepath.Join(home, "custom-secret-gemini")
		mustWriteFile(t, filepath.Join(customGemini, "antigravity-cli", "settings.json"), `{"model":"claude-sonnet-5-5-medium"}`)
		resCustom := Detect(Options{
			HomeDir: home,
			LookupEnv: envMap(map[string]string{
				"ANTIGRAVITY_GEMINI_DIR": customGemini,
			}),
			ProcessChain: []ProcessInfo{{PID: 92, Name: "agy"}},
		})
		if resCustom.Model != "anthropic/claude-sonnet-5-5-medium" || resCustom.ModelSource != "config:$ANTIGRAVITY_GEMINI_DIR/antigravity-cli/settings.json" {
			t.Fatalf("unexpected custom ANTIGRAVITY_GEMINI_DIR result: %+v", resCustom)
		}
	})
}

func TestModelWaterfallPriorityAndSanitizationRejection(t *testing.T) {
	home := t.TempDir()
	repo := t.TempDir()
	sessPath := filepath.Join(home, ".claude", "projects", "p", "44444444-4444-4444-4444-444444444444.jsonl")
	mustWriteFile(t, sessPath, `{"type":"assistant","message":{"model":"claude-haiku-4-5"}}`+"\n")
	mustWriteFile(t, filepath.Join(repo, ".claude", "settings.json"), `{"model":"opus"}`)

	proc := []ProcessInfo{
		{PID: 50, Name: "claude", Args: []string{"claude", "--model", "claude-sonnet-4-5"}},
	}

	// Step A (env) beats Step B (arg), Step C (session), Step D (config).
	resA := Detect(Options{
		HomeDir:  home,
		RepoRoot: repo,
		LookupEnv: envMap(map[string]string{
			"ANTHROPIC_MODEL":        "claude-opus-4-6",
			"CLAUDE_CODE_SESSION_ID": "44444444-4444-4444-4444-444444444444",
		}),
		ProcessChain: proc,
	})
	if resA.Model != "anthropic/claude-opus-4-6" || resA.ModelSource != "env:ANTHROPIC_MODEL" {
		t.Fatalf("Step A priority failed: %+v", resA)
	}

	// Invalid Step A (injection / over-128 chars) falls through to Step B (CLI arg).
	resB := Detect(Options{
		HomeDir:  home,
		RepoRoot: repo,
		LookupEnv: envMap(map[string]string{
			"ANTHROPIC_MODEL":        "bad model\nwith newline",
			"CLAUDE_MODEL":           strings.Repeat("a", 129),
			"CLAUDE_CODE_SESSION_ID": "44444444-4444-4444-4444-444444444444",
		}),
		ProcessChain: proc,
	})
	if resB.Model != "anthropic/claude-sonnet-4-5" || resB.ModelSource != "arg:--model" {
		t.Fatalf("Step B fallback after invalid Step A failed: %+v", resB)
	}

	// Without Step A & B, Step C (session) beats Step D (config).
	resC := Detect(Options{
		HomeDir:  home,
		RepoRoot: repo,
		LookupEnv: envMap(map[string]string{
			"CLAUDE_CODE_SESSION_ID": "44444444-4444-4444-4444-444444444444",
		}),
		ProcessChain: []ProcessInfo{{PID: 50, Name: "claude"}},
	})
	if resC.Model != "anthropic/claude-haiku-4-5" || resC.ModelSource != "session:CLAUDE_CODE_SESSION_ID" {
		t.Fatalf("Step C priority failed: %+v", resC)
	}

	// Without Step A, B, C -> Step D (config).
	resD := Detect(Options{
		HomeDir:      home,
		RepoRoot:     repo,
		LookupEnv:    envMap(nil),
		ProcessChain: []ProcessInfo{{PID: 50, Name: "claude"}},
	})
	if resD.Model != "anthropic/claude-opus" || resD.ModelSource != "config:.claude/settings.json" {
		t.Fatalf("Step D fallback failed: %+v", resD)
	}

	// Without A, B, C, D -> Step E (harness-only).
	resE := Detect(Options{
		HomeDir:      t.TempDir(),
		RepoRoot:     t.TempDir(),
		LookupEnv:    envMap(nil),
		ProcessChain: []ProcessInfo{{PID: 50, Name: "Antigravity.exe"}},
	})
	if !resE.Detected || resE.Harness != "antigravity" || resE.Model != "" || resE.ModelSource != "" {
		t.Fatalf("Step E harness-only fallback failed: %+v", resE)
	}
}
