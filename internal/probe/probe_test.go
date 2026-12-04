package probe

import (
	"encoding/binary"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

func envMap(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

func TestCollectProcessChainLiveSmoke(t *testing.T) {
	if got := CollectProcessChain(0); got != nil {
		t.Fatalf("CollectProcessChain(0) = %v, want nil", got)
	}
	if got := CollectProcessChain(-5); got != nil {
		t.Fatalf("CollectProcessChain(-5) = %v, want nil", got)
	}

	chain := CollectProcessChain(defaultMaxProcessDepth)
	if len(chain) == 0 {
		t.Fatalf("CollectProcessChain(%d) returned empty chain on %s", defaultMaxProcessDepth, runtime.GOOS)
	}
	if len(chain) > defaultMaxProcessDepth {
		t.Fatalf("CollectProcessChain returned %d entries, exceeds maxDepth %d", len(chain), defaultMaxProcessDepth)
	}

	if ppid := os.Getppid(); ppid > 0 && chain[0].PID != ppid {
		t.Errorf("chain[0].PID = %d, want os.Getppid() = %d", chain[0].PID, ppid)
	}

	seen := make(map[int]bool, len(chain))
	for i, p := range chain {
		if p.PID <= 0 {
			t.Errorf("chain[%d].PID = %d, want > 0", i, p.PID)
		}
		if seen[p.PID] {
			t.Errorf("duplicate PID %d in process chain", p.PID)
		}
		seen[p.PID] = true
		if strings.TrimSpace(p.Name) == "" {
			t.Errorf("chain[%d] (PID %d) has empty Name", i, p.PID)
		}
		if i > 0 && isPIDReused(chain[i-1], p) {
			t.Errorf("chain[%d] -> chain[%d] violates PID reuse guard: child start=%d parent start=%d",
				i-1, i, chain[i-1].StartTimeUnixNano, p.StartTimeUnixNano)
		}
		t.Logf("ancestor[%d]: pid=%d ppid=%d name=%q hasStart=%v hasExe=%v argc=%d",
			i, p.PID, p.PPID, p.Name, p.StartTimeUnixNano > 0, p.Exe != "", len(p.Args))
	}

	if runtime.GOOS == "windows" || runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
		if chain[0].StartTimeUnixNano <= 0 {
			t.Errorf("chain[0].StartTimeUnixNano = %d, want > 0 on %s", chain[0].StartTimeUnixNano, runtime.GOOS)
		}
	}

	one := CollectProcessChain(1)
	if len(one) != 1 {
		t.Fatalf("CollectProcessChain(1) returned %d entries, want 1", len(one))
	}
}

func TestProcParsers(t *testing.T) {
	t.Run("linux stat with spaces and parens in comm", func(t *testing.T) {
		// Fields after (comm): state(3) ppid(4) ... starttime(22)
		raw := "12345 (my (weird) proc) S 6789 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 987654 19 20\n"
		comm, ppid, startNano, ok := parseLinuxProcStat(raw, 100)
		if !ok {
			t.Fatal("parseLinuxProcStat failed")
		}
		if comm != "my (weird) proc" {
			t.Errorf("comm = %q, want %q", comm, "my (weird) proc")
		}
		if ppid != 6789 {
			t.Errorf("ppid = %d, want 6789", ppid)
		}
		wantStart := int64(987654) * int64(10*time.Millisecond)
		if startNano != wantStart {
			t.Errorf("startNano = %d, want %d", startNano, wantStart)
		}
	})

	t.Run("linux stat malformed", func(t *testing.T) {
		if _, _, _, ok := parseLinuxProcStat("123 no-parens S 1", 100); ok {
			t.Error("expected malformed stat to fail")
		}
		if _, _, _, ok := parseLinuxProcStat("123 (short) S 1 2 3", 100); ok {
			t.Error("expected truncated stat to fail")
		}
	})

	t.Run("linux nul cmdline", func(t *testing.T) {
		got := parseNulSeparatedArgs([]byte("/usr/bin/claude\x00--model\x00claude-sonnet-4\x00\x00"))
		want := []string{"/usr/bin/claude", "--model", "claude-sonnet-4"}
		if len(got) != len(want) {
			t.Fatalf("args = %#v, want %#v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("args[%d] = %q, want %q", i, got[i], want[i])
			}
		}
	})

	t.Run("darwin kinfo_proc 64-bit layout", func(t *testing.T) {
		buf := make([]byte, darwinKinfoProcSize)
		binary.LittleEndian.PutUint64(buf[darwinOffStartSec:], uint64(1700000000))
		binary.LittleEndian.PutUint32(buf[darwinOffStartUsec:], uint32(123456))
		binary.LittleEndian.PutUint32(buf[darwinOffPID:], uint32(4242))
		copy(buf[darwinOffComm:], "claude\x00extra")
		binary.LittleEndian.PutUint32(buf[darwinOffPPID:], uint32(1010))

		pid, ppid, comm, startNano, ok := parseDarwinKinfoProc(buf)
		if !ok {
			t.Fatal("parseDarwinKinfoProc failed")
		}
		if pid != 4242 || ppid != 1010 || comm != "claude" {
			t.Errorf("got pid=%d ppid=%d comm=%q, want 4242, 1010, claude", pid, ppid, comm)
		}
		wantNano := int64(1700000000)*int64(time.Second) + int64(123456)*int64(time.Microsecond)
		if startNano != wantNano {
			t.Errorf("startNano = %d, want %d", startNano, wantNano)
		}
		if _, _, _, _, ok := parseDarwinKinfoProc(buf[:100]); ok {
			t.Error("expected short buffer to fail")
		}
	})

	t.Run("darwin KERN_PROCARGS2 stops before envp", func(t *testing.T) {
		var buf []byte
		argcBytes := make([]byte, 4)
		binary.LittleEndian.PutUint32(argcBytes, 3)
		buf = append(buf, argcBytes...)
		buf = append(buf, []byte("/usr/local/bin/claude\x00\x00\x00\x00")...)
		buf = append(buf, []byte("claude\x00--model\x00claude-opus-4-6\x00")...)
		buf = append(buf, []byte("SECRET_API_KEY=do-not-read\x00")...)

		exe, args := parseDarwinProcArgs2(buf)
		if exe != "/usr/local/bin/claude" {
			t.Errorf("exe = %q, want /usr/local/bin/claude", exe)
		}
		wantArgs := []string{"claude", "--model", "claude-opus-4-6"}
		if len(args) != len(wantArgs) {
			t.Fatalf("args = %#v, want %#v", args, wantArgs)
		}
		for i, a := range args {
			if a != wantArgs[i] {
				t.Errorf("args[%d] = %q, want %q", i, a, wantArgs[i])
			}
			if strings.Contains(a, "SECRET_API_KEY") {
				t.Errorf("envp leaked into args: %q", a)
			}
		}
	})

	t.Run("windows command line splitting", func(t *testing.T) {
		cmd := `"C:\Program Files\Claude\claude.exe" --model "anthropic/claude-sonnet-4" --path C:\Users\alice\repo`
		got := splitWindowsCommandLine(cmd)
		want := []string{
			`C:\Program Files\Claude\claude.exe`,
			"--model",
			"anthropic/claude-sonnet-4",
			"--path",
			`C:\Users\alice\repo`,
		}
		if len(got) != len(want) {
			t.Fatalf("got %#v, want %#v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("got[%d] = %q, want %q", i, got[i], want[i])
			}
		}
	})
}

func TestDetectPIDReuseCutoff(t *testing.T) {
	baseTime := int64(1_700_000_000) * int64(time.Second)

	tests := []struct {
		name        string
		chain       []ProcessInfo
		wantDetect  bool
		wantHarness string
	}{
		{
			name: "parent started 5s after child stops immediately",
			chain: []ProcessInfo{
				{PID: 200, PPID: 100, StartTimeUnixNano: baseTime, Name: "bash"},
				{PID: 100, PPID: 1, StartTimeUnixNano: baseTime + int64(5*time.Second), Name: "claude"},
			},
			wantDetect: false,
		},
		{
			name: "parent within 2s tolerance still matches ancestor",
			chain: []ProcessInfo{
				{PID: 300, PPID: 200, StartTimeUnixNano: baseTime, Name: "bash"},
				{PID: 200, PPID: 100, StartTimeUnixNano: baseTime + int64(1500*time.Millisecond), Name: "pwsh"},
				{PID: 100, PPID: 1, StartTimeUnixNano: baseTime - int64(10*time.Second), Name: "claude"},
			},
			wantDetect:  true,
			wantHarness: "claude-code",
		},
		{
			name: "grandparent PID reuse cuts off IDE above normal parent",
			chain: []ProcessInfo{
				{PID: 300, PPID: 200, StartTimeUnixNano: baseTime, Name: "bash"},
				{PID: 200, PPID: 100, StartTimeUnixNano: baseTime - int64(10*time.Second), Name: "pwsh"},
				{PID: 100, PPID: 1, StartTimeUnixNano: baseTime - int64(5*time.Second), Name: "Antigravity.exe"},
			},
			wantDetect: false,
		},
		{
			name: "zero start time does not falsely cut off",
			chain: []ProcessInfo{
				{PID: 200, PPID: 100, StartTimeUnixNano: 0, Name: "bash"},
				{PID: 100, PPID: 1, StartTimeUnixNano: baseTime, Name: "codex"},
			},
			wantDetect:  true,
			wantHarness: "codex",
		},
		{
			name: "cyclic PIDs terminate safely",
			chain: []ProcessInfo{
				{PID: 200, PPID: 100, StartTimeUnixNano: baseTime, Name: "bash"},
				{PID: 100, PPID: 200, StartTimeUnixNano: baseTime - int64(time.Second), Name: "zsh"},
				{PID: 200, PPID: 100, StartTimeUnixNano: baseTime, Name: "claude"},
			},
			wantDetect: false,
		},
		{
			name: "max depth 16 ignores agent at depth 17",
			chain: func() []ProcessInfo {
				c := make([]ProcessInfo, 0, 17)
				for i := 0; i < 16; i++ {
					c = append(c, ProcessInfo{
						PID:               1000 - i,
						PPID:              999 - i,
						StartTimeUnixNano: baseTime - int64(i)*int64(time.Second),
						Name:              "bash",
					})
				}
				c = append(c, ProcessInfo{
					PID:               10,
					PPID:              1,
					StartTimeUnixNano: baseTime - int64(20*time.Second),
					Name:              "claude",
				})
				return c
			}(),
			wantDetect: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := Detect(Options{
				LookupEnv:    envMap(nil),
				ProcessChain: tc.chain,
			})
			if res.Detected != tc.wantDetect {
				t.Fatalf("Detected = %v, want %v (result=%+v)", res.Detected, tc.wantDetect, res)
			}
			if res.Harness != tc.wantHarness {
				t.Errorf("Harness = %q, want %q", res.Harness, tc.wantHarness)
			}
		})
	}
}

func TestDetectInnermostAgentWins(t *testing.T) {
	now := int64(1_700_000_000) * int64(time.Second)

	t.Run("claude inside Antigravity ignores outer IDE and env", func(t *testing.T) {
		res := Detect(Options{
			LookupEnv: envMap(map[string]string{
				"ANTIGRAVITY_AGENT":           "1",
				"ANTIGRAVITY_CONVERSATION_ID": "conv-secret-id",
				"ANTIGRAVITY_CSRF_TOKEN":      "csrf-super-secret",
			}),
			ProcessChain: []ProcessInfo{
				{PID: 500, PPID: 400, StartTimeUnixNano: now, Name: "bash"},
				{PID: 400, PPID: 300, StartTimeUnixNano: now - int64(time.Second), Name: "claude", Args: []string{"claude", "--model", "claude-sonnet-4-5"}},
				{PID: 300, PPID: 200, StartTimeUnixNano: now - int64(2*time.Second), Name: "pwsh.exe"},
				{PID: 200, PPID: 100, StartTimeUnixNano: now - int64(3*time.Second), Name: "language_server_windows_x64.exe", Exe: `C:\Users\u\AppData\Local\Programs\Antigravity\resources\language_server_windows_x64.exe`},
				{PID: 100, PPID: 1, StartTimeUnixNano: now - int64(4*time.Second), Name: "Antigravity.exe"},
			},
		})
		if !res.Detected {
			t.Fatal("expected detection")
		}
		if res.Harness != "claude-code" {
			t.Errorf("Harness = %q, want claude-code", res.Harness)
		}
		if res.HarnessSource != "process:claude" {
			t.Errorf("HarnessSource = %q, want process:claude", res.HarnessSource)
		}
		if res.Model != "anthropic/claude-sonnet-4-5" {
			t.Errorf("Model = %q, want anthropic/claude-sonnet-4-5", res.Model)
		}
		if res.ModelSource != "arg:--model" {
			t.Errorf("ModelSource = %q, want arg:--model", res.ModelSource)
		}
	})

	t.Run("agy CLI inside Antigravity IDE wins as agy with --model", func(t *testing.T) {
		res := Detect(Options{
			LookupEnv: envMap(map[string]string{
				"ANTIGRAVITY_AGENT": "1",
			}),
			ProcessChain: []ProcessInfo{
				{PID: 500, PPID: 400, StartTimeUnixNano: now, Name: "pwsh.exe"},
				{PID: 400, PPID: 300, StartTimeUnixNano: now - int64(time.Second), Name: "agy.exe", Args: []string{`C:\Users\u\AppData\Local\agy\bin\agy.exe`, "--model", "gemini-4-neon-xhigh"}},
				{PID: 300, PPID: 200, StartTimeUnixNano: now - int64(2*time.Second), Name: "pwsh.exe"},
				{PID: 200, PPID: 100, StartTimeUnixNano: now - int64(3*time.Second), Name: "language_server.exe", Exe: `C:\Users\u\AppData\Local\Programs\Antigravity\resources\bin\language_server.exe`},
				{PID: 100, PPID: 1, StartTimeUnixNano: now - int64(4*time.Second), Name: "Antigravity.exe"},
			},
		})
		if !res.Detected || res.Harness != "agy" || res.HarnessSource != "process:agy" || res.Model != "google/gemini-4-neon-xhigh" || res.ModelSource != "arg:--model" {
			t.Fatalf("unexpected agy inside Antigravity IDE result: %+v", res)
		}
	})

	t.Run("node gemini-cli inside Cursor wins over Cursor", func(t *testing.T) {
		res := Detect(Options{
			LookupEnv: envMap(map[string]string{"CURSOR_TRACE_ID": "trace-xyz"}),
			ProcessChain: []ProcessInfo{
				{PID: 300, PPID: 200, StartTimeUnixNano: now, Name: "zsh"},
				{PID: 200, PPID: 100, StartTimeUnixNano: now - int64(time.Second), Name: "node", Args: []string{"node", "/usr/local/lib/node_modules/@google/gemini-cli/dist/index.js", "-m", "gemini-2.5-pro"}},
				{PID: 100, PPID: 1, StartTimeUnixNano: now - int64(2*time.Second), Name: "Cursor"},
			},
		})
		if !res.Detected || res.Harness != "gemini-cli" || res.Model != "google/gemini-2.5-pro" || res.ModelSource != "arg:-m" {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	t.Run("python -m aider does not confuse -m module with model flag", func(t *testing.T) {
		res := Detect(Options{
			LookupEnv: envMap(nil),
			ProcessChain: []ProcessInfo{
				{PID: 200, PPID: 100, StartTimeUnixNano: now, Name: "python3", Args: []string{"python3", "-m", "aider", "--model=openai/gpt-4o"}},
			},
		})
		if !res.Detected || res.Harness != "aider" || res.Model != "openai/gpt-4o" || res.ModelSource != "arg:--model" {
			t.Fatalf("unexpected result: %+v", res)
		}

		resNoModel := Detect(Options{
			LookupEnv: envMap(nil),
			ProcessChain: []ProcessInfo{
				{PID: 200, PPID: 100, StartTimeUnixNano: now, Name: "python3", Args: []string{"python3", "-m", "aider"}},
			},
		})
		if !resNoModel.Detected || resNoModel.Harness != "aider" || resNoModel.Model != "" {
			t.Fatalf("python -m aider without model should be harness-only, got %+v", resNoModel)
		}
	})
}

func TestDetectProcessFingerprintsTable(t *testing.T) {
	tests := []struct {
		name        string
		proc        ProcessInfo
		wantDetect  bool
		wantHarness string
	}{
		// CLI agents (direct binary)
		{name: "agy binary", proc: ProcessInfo{PID: 10, Name: "agy.exe"}, wantDetect: true, wantHarness: "agy"},
		{name: "antigravity-cli helper under .gemini/antigravity-cli", proc: ProcessInfo{PID: 10, Name: "language_server", Exe: "/home/u/.gemini/antigravity-cli/bin/language_server"}, wantDetect: true, wantHarness: "agy"},
		{name: "claude binary", proc: ProcessInfo{PID: 10, Name: "claude"}, wantDetect: true, wantHarness: "claude-code"},
		{name: "codex binary", proc: ProcessInfo{PID: 10, Name: "codex.exe"}, wantDetect: true, wantHarness: "codex"},
		{name: "gemini binary", proc: ProcessInfo{PID: 10, Name: "gemini"}, wantDetect: true, wantHarness: "gemini-cli"},
		{name: "opencode binary", proc: ProcessInfo{PID: 10, Name: "opencode"}, wantDetect: true, wantHarness: "opencode"},
		{name: "pi binary", proc: ProcessInfo{PID: 10, Name: "pi"}, wantDetect: true, wantHarness: "pi"},
		{name: "pi-coding-agent", proc: ProcessInfo{PID: 10, Name: "pi-coding-agent"}, wantDetect: true, wantHarness: "pi"},
		{name: "omp binary", proc: ProcessInfo{PID: 10, Name: "omp"}, wantDetect: true, wantHarness: "omp"},
		{name: "oh-my-pi script", proc: ProcessInfo{PID: 10, Name: "bun", Args: []string{"bun", "/opt/oh-my-pi/index.ts"}}, wantDetect: true, wantHarness: "omp"},
		{name: "oh-my-pi scoped package", proc: ProcessInfo{PID: 10, Name: "bun", Args: []string{"bun", "/usr/lib/node_modules/@oh-my-pi/pi-coding-agent/dist/cli.js"}}, wantDetect: true, wantHarness: "omp"},
		{name: "aider binary", proc: ProcessInfo{PID: 10, Name: "aider"}, wantDetect: true, wantHarness: "aider"},
		{name: "goose binary", proc: ProcessInfo{PID: 10, Name: "goose"}, wantDetect: true, wantHarness: "goose"},
		{name: "crush binary", proc: ProcessInfo{PID: 10, Name: "crush"}, wantDetect: true, wantHarness: "crush"},
		{name: "droid binary", proc: ProcessInfo{PID: 10, Name: "droid"}, wantDetect: true, wantHarness: "droid"},
		{name: "amp binary", proc: ProcessInfo{PID: 10, Name: "amp"}, wantDetect: true, wantHarness: "amp"},
		{name: "qwen binary", proc: ProcessInfo{PID: 10, Name: "qwen"}, wantDetect: true, wantHarness: "qwen-code"},
		{name: "kimi binary", proc: ProcessInfo{PID: 10, Name: "kimi"}, wantDetect: true, wantHarness: "kimi-code"},
		{name: "dsh binary", proc: ProcessInfo{PID: 10, Name: "dsh"}, wantDetect: true, wantHarness: "dsh"},
		{name: "openhands binary", proc: ProcessInfo{PID: 10, Name: "openhands"}, wantDetect: true, wantHarness: "openhands"},
		{name: "hermes binary", proc: ProcessInfo{PID: 10, Name: "hermes"}, wantDetect: true, wantHarness: "hermes"},

		// AI-Native IDEs
		{name: "Antigravity Windows", proc: ProcessInfo{PID: 10, Name: "Antigravity.exe"}, wantDetect: true, wantHarness: "antigravity"},
		{name: "Cursor macOS app", proc: ProcessInfo{PID: 10, Name: "Electron", Exe: "/Applications/Cursor.app/Contents/MacOS/Electron"}, wantDetect: true, wantHarness: "cursor"},
		{name: "cursor-server", proc: ProcessInfo{PID: 10, Name: "cursor-server"}, wantDetect: true, wantHarness: "cursor"},
		{name: "Windsurf", proc: ProcessInfo{PID: 10, Name: "Windsurf"}, wantDetect: true, wantHarness: "windsurf"},
		{name: "windsurf-server", proc: ProcessInfo{PID: 10, Name: "windsurf-server"}, wantDetect: true, wantHarness: "windsurf"},
		{name: "Trae", proc: ProcessInfo{PID: 10, Name: "Trae.exe"}, wantDetect: true, wantHarness: "trae"},
		{name: "Kiro", proc: ProcessInfo{PID: 10, Name: "Kiro"}, wantDetect: true, wantHarness: "kiro"},

		// Plain IDEs must NOT match without AI extension IDs
		{name: "plain VS Code does not match", proc: ProcessInfo{PID: 10, Name: "Code.exe", Exe: `C:\Users\u\AppData\Local\Programs\Microsoft VS Code\Code.exe`}, wantDetect: false},
		{name: "plain Code Linux does not match", proc: ProcessInfo{PID: 10, Name: "Code"}, wantDetect: false},
		{name: "plain IntelliJ does not match", proc: ProcessInfo{PID: 10, Name: "idea64"}, wantDetect: false},
		{name: "node eval mentioning claude does not match", proc: ProcessInfo{PID: 10, Name: "node", Args: []string{"node", "-e", "console.log('claude')"}}, wantDetect: false},

		// Plain IDEs WITH specific AI extension IDs match
		{name: "VS Code with cline", proc: ProcessInfo{PID: 10, Name: "Code.exe", Args: []string{"Code.exe", `C:\Users\u\.vscode\extensions\saoudrizwan.claude-dev-3.0.0\dist\extension.js`}}, wantDetect: true, wantHarness: "cline"},
		{name: "VS Code with roo-code", proc: ProcessInfo{PID: 10, Name: "Code", Args: []string{"Code", "/home/u/.vscode/extensions/rooveterinaryinc.roo-cline-1.2/ext.js"}}, wantDetect: true, wantHarness: "roo-code"},
		{name: "VS Code with kilocode", proc: ProcessInfo{PID: 10, Name: "Code", Args: []string{"Code", "/home/u/.vscode/extensions/kilocode.kilo-code/ext.js"}}, wantDetect: true, wantHarness: "kilocode"},
		{name: "VS Code with copilot", proc: ProcessInfo{PID: 10, Name: "Code", Args: []string{"Code", "/home/u/.vscode/extensions/github.copilot-chat/ext.js"}}, wantDetect: true, wantHarness: "copilot"},
		{name: "VS Code with continue", proc: ProcessInfo{PID: 10, Name: "Code", Args: []string{"Code", "/home/u/.vscode/extensions/continue.continue/ext.js"}}, wantDetect: true, wantHarness: "continue"},
		{name: "JetBrains with augment", proc: ProcessInfo{PID: 10, Name: "idea64", Args: []string{"idea64", "-Dplugin=augment.jetbrains"}}, wantDetect: true, wantHarness: "augment"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := Detect(Options{
				LookupEnv:    envMap(nil),
				ProcessChain: []ProcessInfo{tc.proc},
			})
			if res.Detected != tc.wantDetect {
				t.Fatalf("Detected = %v, want %v (result=%+v)", res.Detected, tc.wantDetect, res)
			}
			if res.Harness != tc.wantHarness {
				t.Errorf("Harness = %q, want %q", res.Harness, tc.wantHarness)
			}
		})
	}
}

func TestDetectEnvAndMultiplexerDetainting(t *testing.T) {
	tests := []struct {
		name        string
		env         map[string]string
		chain       []ProcessInfo
		wantDetect  bool
		wantHarness string
		wantSource  string
	}{
		{
			name:        "CLI env prioritized over GUI IDE env",
			env:         map[string]string{"CLAUDECODE": "1", "ANTIGRAVITY_AGENT": "1"},
			chain:       []ProcessInfo{{PID: 10, PPID: 1, Name: "bash"}},
			wantDetect:  true,
			wantHarness: "claude-code",
			wantSource:  "env:CLAUDECODE",
		},
		{
			name:       "falsey bool env flags ignored",
			env:        map[string]string{"CLAUDECODE": "0", "ANTIGRAVITY_AGENT": "false", "GEMINI_CLI": "no"},
			chain:      []ProcessInfo{{PID: 10, PPID: 1, Name: "bash"}},
			wantDetect: false,
		},
		{
			name: "detached tmux server suppresses stale GUI IDE env vars",
			env: map[string]string{
				"ANTIGRAVITY_AGENT": "1",
				"CURSOR_TRACE_ID":   "stale-trace",
				"WINDSURF_AGENT":    "1",
			},
			chain: []ProcessInfo{
				{PID: 200, PPID: 100, Name: "bash"},
				{PID: 100, PPID: 1, Name: "tmux: server", Exe: "/usr/bin/tmux"},
			},
			wantDetect: false,
		},
		{
			name: "detached screen suppresses stale Cursor env",
			env:  map[string]string{"CURSOR_AGENT": "1"},
			chain: []ProcessInfo{
				{PID: 200, PPID: 100, Name: "zsh"},
				{PID: 100, PPID: 1, Name: "screen"},
			},
			wantDetect: false,
		},
		{
			name: "detached zellij with absent parent suppresses stale Antigravity env",
			env:  map[string]string{"ANTIGRAVITY_CONVERSATION_ID": "conv-1"},
			chain: []ProcessInfo{
				{PID: 200, PPID: 100, Name: "fish"},
				{PID: 100, PPID: 0, Name: "zellij"},
			},
			wantDetect: false,
		},
		{
			name: "CLI agent inside detached tmux still detected",
			env:  map[string]string{"ANTIGRAVITY_AGENT": "1", "CODEX_SANDBOX": "workspace-write"},
			chain: []ProcessInfo{
				{PID: 200, PPID: 100, Name: "bash"},
				{PID: 100, PPID: 1, Name: "tmux"},
			},
			wantDetect:  true,
			wantHarness: "codex",
			wantSource:  "env:CODEX_SANDBOX",
		},
		{
			name: "agy CLI env via ANTIGRAVITY_APP_DATA_DIR works even inside detached tmux",
			env: map[string]string{
				"ANTIGRAVITY_AGENT":        "1",
				"ANTIGRAVITY_APP_DATA_DIR": "/home/alice/.gemini/antigravity-cli",
			},
			chain: []ProcessInfo{
				{PID: 200, PPID: 100, Name: "bash"},
				{PID: 100, PPID: 1, Name: "tmux"},
			},
			wantDetect:  true,
			wantHarness: "agy",
			wantSource:  "env:ANTIGRAVITY_AGENT",
		},
		{
			name: "GUI IDE env works when no multiplexer daemon present",
			env:  map[string]string{"ANTIGRAVITY_AGENT": "1"},
			chain: []ProcessInfo{
				{PID: 200, PPID: 100, Name: "pwsh.exe"},
				{PID: 100, PPID: 1, Name: "conhost.exe"},
			},
			wantDetect:  true,
			wantHarness: "antigravity",
			wantSource:  "env:ANTIGRAVITY_AGENT",
		},
		{
			name:        "OMP_MODEL maps to omp",
			env:         map[string]string{"OMP_MODEL": "magpie/claude-opus-5-5:high"},
			chain:       []ProcessInfo{{PID: 10, PPID: 1, Name: "pwsh.exe"}},
			wantDetect:  true,
			wantHarness: "omp",
			wantSource:  "env:OMP_MODEL",
		},
		{
			name: "PI_SESSION_FILE containing .omp maps to omp case-insensitively",
			env: map[string]string{
				"PI_SESSION_FILE": `C:\Users\alice\.OMP\agent\sessions\proj\s.jsonl`,
			},
			chain:       []ProcessInfo{{PID: 10, PPID: 1, Name: "pwsh.exe"}},
			wantDetect:  true,
			wantHarness: "omp",
			wantSource:  "env:PI_SESSION_FILE",
		},
		{
			name: "PI_SESSION_FILE under .pi maps to pi",
			env: map[string]string{
				"PI_SESSION_FILE": `/home/alice/.pi/agent/sessions/proj/s.jsonl`,
			},
			chain:       []ProcessInfo{{PID: 10, PPID: 1, Name: "bash"}},
			wantDetect:  true,
			wantHarness: "pi",
			wantSource:  "env:PI_SESSION_FILE",
		},
		{
			name:        "PI_CODING_AGENT bool flag enabled maps to pi",
			env:         map[string]string{"PI_CODING_AGENT": "1"},
			chain:       []ProcessInfo{{PID: 10, PPID: 1, Name: "bash"}},
			wantDetect:  true,
			wantHarness: "pi",
			wantSource:  "env:PI_CODING_AGENT",
		},
		{
			name:       "PI_CODING_AGENT falsey flag ignored",
			env:        map[string]string{"PI_CODING_AGENT": "false"},
			chain:      []ProcessInfo{{PID: 10, PPID: 1, Name: "bash"}},
			wantDetect: false,
		},
		{
			name:        "PI_SESSION_ID maps to pi when PI_SESSION_FILE absent",
			env:         map[string]string{"PI_SESSION_ID": "sess-123"},
			chain:       []ProcessInfo{{PID: 10, PPID: 1, Name: "bash"}},
			wantDetect:  true,
			wantHarness: "pi",
			wantSource:  "env:PI_SESSION_ID",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := Detect(Options{
				LookupEnv:    envMap(tc.env),
				ProcessChain: tc.chain,
			})
			if res.Detected != tc.wantDetect {
				t.Fatalf("Detected = %v, want %v (result=%+v)", res.Detected, tc.wantDetect, res)
			}
			if res.Harness != tc.wantHarness {
				t.Errorf("Harness = %q, want %q", res.Harness, tc.wantHarness)
			}
			if res.HarnessSource != tc.wantSource {
				t.Errorf("HarnessSource = %q, want %q", res.HarnessSource, tc.wantSource)
			}
		})
	}
}

func TestSecretEnvValueNeverLeaks(t *testing.T) {
	secrets := []string{
		"SUPER_SECRET_ANTIGRAVITY_VAL",
		"SUPER_SECRET_CSRF_TOKEN",
		"SUPER_SECRET_SESSION_999",
		"SUPER_SECRET_CURSOR_TRACE",
		"SUPER_SECRET_THREAD_888",
		"SUPER_SECRET_CODEX_SANDBOX",
	}

	cases := []map[string]string{
		{
			"ANTIGRAVITY_AGENT":           "SUPER_SECRET_ANTIGRAVITY_VAL",
			"ANTIGRAVITY_CONVERSATION_ID": "SUPER_SECRET_SESSION_999",
			"ANTIGRAVITY_CSRF_TOKEN":      "SUPER_SECRET_CSRF_TOKEN",
		},
		{
			"CURSOR_TRACE_ID": "SUPER_SECRET_CURSOR_TRACE",
		},
		{
			"CLAUDE_CODE_SESSION_ID": "SUPER_SECRET_SESSION_999",
			"ANTHROPIC_MODEL":        "anthropic/claude-opus-4-6",
		},
		{
			"CODEX_THREAD_ID": "SUPER_SECRET_THREAD_888",
			"CODEX_SANDBOX":   "SUPER_SECRET_CODEX_SANDBOX",
			"CODEX_MODEL":     "gpt-5",
		},
	}

	for i, env := range cases {
		res := Detect(Options{
			LookupEnv:    envMap(env),
			ProcessChain: []ProcessInfo{},
		})
		if !res.Detected {
			t.Fatalf("case %d: expected detection", i)
		}
		for _, secret := range secrets {
			if strings.Contains(res.HarnessSource, secret) {
				t.Errorf("case %d: HarnessSource %q leaked secret %q", i, res.HarnessSource, secret)
			}
			if strings.Contains(res.ModelSource, secret) {
				t.Errorf("case %d: ModelSource %q leaked secret %q", i, res.ModelSource, secret)
			}
			if strings.Contains(res.Harness, secret) {
				t.Errorf("case %d: Harness %q leaked secret %q", i, res.Harness, secret)
			}
			if strings.Contains(res.Model, secret) {
				t.Errorf("case %d: Model %q leaked secret %q", i, res.Model, secret)
			}
		}
		if res.Model != "" && strings.Contains(res.ModelSource, res.Model) {
			t.Errorf("case %d: ModelSource %q should contain key/source only, not model value %q", i, res.ModelSource, res.Model)
		}
	}
}

func TestOmpAndPiEnvModelPairingAndThinkingSuffix(t *testing.T) {
	t.Run("stripThinkingLevelSuffix strips only known levels", func(t *testing.T) {
		cases := []struct {
			in   string
			want string
		}{
			{"magpie/claude-opus-5-5:off", "magpie/claude-opus-5-5"},
			{"magpie/claude-opus-5-5:minimal", "magpie/claude-opus-5-5"},
			{"magpie/claude-opus-5-5:low", "magpie/claude-opus-5-5"},
			{"magpie/claude-opus-5-5:medium", "magpie/claude-opus-5-5"},
			{"magpie/claude-opus-5-5:high", "magpie/claude-opus-5-5"},
			{"magpie/claude-opus-5-5:xhigh", "magpie/claude-opus-5-5"},
			{"magpie/claude-opus-5-5:max", "magpie/claude-opus-5-5"},
			{"magpie/claude-opus-5-5:HIGH", "magpie/claude-opus-5-5"},
			{"openrouter/deepseek/deepseek-r1:free", "openrouter/deepseek/deepseek-r1:free"},
			{"ollama/llama3:8b", "ollama/llama3:8b"},
			{":high", ":high"},
		}
		for _, tc := range cases {
			if got := stripThinkingLevelSuffix(tc.in); got != tc.want {
				t.Errorf("stripThinkingLevelSuffix(%q) = %q, want %q", tc.in, got, tc.want)
			}
		}
	})

	t.Run("omp with PI_PROVIDER and PI_MODEL", func(t *testing.T) {
		res := Detect(Options{
			LookupEnv: envMap(map[string]string{
				"PI_PROVIDER": "magpie",
				"PI_MODEL":    "claude-opus-5-5",
			}),
			ProcessChain: []ProcessInfo{{PID: 100, Name: "omp.exe"}},
		})
		if !res.Detected || res.Harness != "omp" || res.Model != "magpie/claude-opus-5-5" || res.ModelSource != "env:PI_MODEL" {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	t.Run("omp with bare deepseek PI_MODEL", func(t *testing.T) {
		res := Detect(Options{
			LookupEnv: envMap(map[string]string{
				"PI_MODEL": "deepseek-v4-1-flash-1017",
			}),
			ProcessChain: []ProcessInfo{{PID: 100, Name: "omp.exe"}},
		})
		if !res.Detected || res.Harness != "omp" || res.Model != "deepseek/deepseek-v4-1-flash-1017" || res.ModelSource != "env:PI_MODEL" {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	t.Run("OMP_MODEL takes precedence over PI_MODEL and strips thinking suffix", func(t *testing.T) {
		res := Detect(Options{
			LookupEnv: envMap(map[string]string{
				"OMP_PROVIDER": "magpie",
				"OMP_MODEL":    "claude-opus-5-5:xhigh",
				"PI_MODEL":     "deepseek-v4-1-flash-1017",
			}),
			ProcessChain: []ProcessInfo{{PID: 100, Name: "omp"}},
		})
		if !res.Detected || res.Harness != "omp" || res.Model != "magpie/claude-opus-5-5" || res.ModelSource != "env:OMP_MODEL" {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	t.Run("omp CLI --model strips thinking suffix", func(t *testing.T) {
		res := Detect(Options{
			LookupEnv: envMap(nil),
			ProcessChain: []ProcessInfo{
				{PID: 100, Name: "omp", Args: []string{"omp", "--model", "magpie/claude-opus-5-5:max"}},
			},
		})
		if !res.Detected || res.Harness != "omp" || res.Model != "magpie/claude-opus-5-5" || res.ModelSource != "arg:--model" {
			t.Fatalf("unexpected result: %+v", res)
		}
	})
}
