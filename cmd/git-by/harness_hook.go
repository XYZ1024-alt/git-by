package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/XYZ1024-alt/git-by/internal/git"
	"github.com/XYZ1024-alt/git-by/internal/provenance"
	"github.com/XYZ1024-alt/git-by/internal/session"
)

type hookHarnessKind int

const (
	harnessUnknown hookHarnessKind = iota
	harnessClaude
	harnessCursor
	harnessGemini
	harnessWindsurf
	harnessCodex
	harnessOpenCode
	harnessPi
	harnessGeneric
)

type rawHookPayload struct {
	HookEventName   string          `json:"hook_event_name"`
	AgentActionName string          `json:"agent_action_name"`
	ToolName        string          `json:"tool_name"`
	Command         string          `json:"command"`
	Cmd             string          `json:"cmd"`
	CommandLine     string          `json:"command_line"`
	CWD             string          `json:"cwd"`
	WorkspaceRoots  []string        `json:"workspace_roots"`
	SessionID       string          `json:"session_id"`
	ConversationID  string          `json:"conversation_id"`
	Model           json.RawMessage `json:"model"`
	ModelID         string          `json:"model_id"`
	ModelName       string          `json:"modelName"`
	ToolInput       json.RawMessage `json:"tool_input"`
	ToolInfo        *struct {
		CommandLine string          `json:"command_line"`
		Command     string          `json:"command"`
		Cmd         string          `json:"cmd"`
		CWD         string          `json:"cwd"`
		Model       json.RawMessage `json:"model"`
	} `json:"tool_info"`
}

func (a *App) cmdHarnessHook(args []string) int {
	var pos []string
	for _, tok := range args {
		switch {
		case tok == "-h" || tok == "--help":
			a.printHarnessHookHelp(a.stdout)
			return 0
		case strings.HasPrefix(tok, "-"):
			fmt.Fprintf(a.stderr, "git-by harness-hook: unknown flag %q\n", tok)
			return 1
		default:
			pos = append(pos, tok)
		}
	}

	if len(pos) == 1 && pos[0] == "help" {
		a.printHarnessHookHelp(a.stdout)
		return 0
	}
	if len(pos) != 1 {
		fmt.Fprintln(a.stderr, "git-by harness-hook: expected exactly 1 argument <harness>")
		a.printHarnessHookHelp(a.stderr)
		return 1
	}

	return handleHarnessHook(pos[0], a.stdin, a.stdout, a.stderr, a.lookupEnv, a.workDir)
}

func (a *App) printHarnessHookHelp(w io.Writer) {
	fmt.Fprint(w, `Usage:
  git by harness-hook <harness>

Deterministic runtime pre-commit hook handler for AI coding harnesses. Reads the
harness JSON event payload from stdin, detects plain 'git commit' commands,
records runtime provenance into the worktree by-session.json, and either rewrites
the command to 'git by commit' or blocks the plain commit with native hook output.

Supported Harnesses:
  claude       Claude Code PreToolUse hook
  cursor       Cursor beforeShellExecution hook
  gemini       Gemini CLI BeforeTool hook
  windsurf     Windsurf pre_run_command hook
  codex        Codex PreToolUse hook
  opencode     OpenCode tool.execute.before plugin
  pi           Pi Agent tool_call extension
  generic      Generic shell pre-command hook

Flags:
  -h, --help   Show this help
`)
}

func resolveHookHarness(raw string) (kind hookHarnessKind, canonical string, ok bool) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	switch norm {
	case "claude", "claude-code", "claude_code", "@anthropic-ai/claude-code":
		return harnessClaude, "claude-code", true
	case "cursor":
		return harnessCursor, "cursor", true
	case "gemini", "gemini-cli", "gemini_cli", "@google/gemini-cli":
		return harnessGemini, "gemini-cli", true
	case "windsurf", "codeium-windsurf":
		return harnessWindsurf, "windsurf", true
	case "codex", "openai-codex", "codex-cli", "@openai/codex":
		return harnessCodex, "codex", true
	case "opencode", "open-code":
		return harnessOpenCode, "opencode", true
	case "pi", "pi-agent", "pi_agent", "pi-coding-agent", "@mariozechner/pi-coding-agent":
		return harnessPi, "pi", true
	case "generic":
		return harnessGeneric, "", true
	default:
		return harnessUnknown, "", false
	}
}

func handleHarnessHook(harness string, stdin io.Reader, stdout, stderr io.Writer, lookupEnv func(string) (string, bool), workDir string) int {
	kind, canonicalHarness, ok := resolveHookHarness(harness)
	if !ok {
		fmt.Fprintf(stderr, "git-by harness-hook: unsupported harness %q (supported: claude, cursor, gemini, windsurf, codex, opencode, pi, generic)\n", harness)
		return 1
	}

	if stdin == nil {
		return 0
	}
	const (
		legacyHookPayloadCap = 1 << 20
		maxHookPayloadBytes  = 16 << 20
	)
	rawBytes, err := io.ReadAll(io.LimitReader(stdin, maxHookPayloadBytes+1))
	if err != nil {
		return emitHookDenyOrBlock(kind, stdout, stderr, fmt.Sprintf("Plain 'git commit' blocked by git-by: failed to read hook payload: %v", err))
	}
	if len(rawBytes) > maxHookPayloadBytes {
		return emitHookDenyOrBlock(kind, stdout, stderr, "Plain 'git commit' blocked by git-by: hook payload exceeded 16 MiB limit. Run 'git by commit' directly.")
	}
	trimmed := bytes.TrimSpace(rawBytes)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0
	}

	var payload rawHookPayload
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		// Fail-closed if an oversized (>1 MiB) payload is unparseable; keep fail-open
		// on small malformed payloads without mutating by-session.json.
		if len(rawBytes) > legacyHookPayloadCap {
			return emitHookDenyOrBlock(kind, stdout, stderr, "Plain 'git commit' blocked by git-by: oversized hook payload could not be parsed. Run 'git by commit' directly.")
		}
		return 0
	}

	var toolInputMap map[string]any
	if tiTrim := bytes.TrimSpace(payload.ToolInput); len(tiTrim) > 0 && !bytes.Equal(tiTrim, []byte("null")) {
		_ = json.Unmarshal(tiTrim, &toolInputMap)
	}

	// Non-shell tool events are allowed immediately without touching session state.
	switch kind {
	case harnessClaude, harnessGemini, harnessCodex, harnessOpenCode, harnessPi:
		if strings.TrimSpace(payload.ToolName) != "" && !isShellToolName(payload.ToolName) {
			return emitHookAllow(kind, stdout)
		}
	case harnessWindsurf:
		if strings.TrimSpace(payload.AgentActionName) != "" && !strings.EqualFold(strings.TrimSpace(payload.AgentActionName), "pre_run_command") {
			return emitHookAllow(kind, stdout)
		}
	}

	command := extractHookCommand(kind, payload, toolInputMap)
	if strings.TrimSpace(command) == "" {
		return emitHookAllow(kind, stdout)
	}

	analysis := analyzeCommand(command, 0)
	if !analysis.matched {
		return emitHookAllow(kind, stdout)
	}

	cwd := extractHookCWD(payload, toolInputMap)
	targets := analysis.targets
	if len(targets) == 0 {
		targets = []repoTargetSpec{{
			gitCDir:         analysis.gitCDir,
			gitWorkTree:     analysis.gitWorkTree,
			ambiguousTarget: analysis.ambiguousTarget,
		}}
	}

	type discoveredTarget struct {
		sessionPath string
	}
	seenSessions := make(map[string]struct{}, len(targets))
	var discovered []discoveredTarget
	hasAmbiguousTarget := analysis.ambiguousTarget
	for _, spec := range targets {
		if spec.ambiguousTarget {
			hasAmbiguousTarget = true
			continue
		}
		if strings.TrimSpace(spec.cdDir) != "" {
			resolvedCD := joinHookDir(resolveHookBaseDir(cwd, workDir), spec.cdDir)
			if info, statErr := os.Stat(resolvedCD); statErr != nil || !info.IsDir() {
				hasAmbiguousTarget = true
				continue
			}
		}
		repo, err := discoverHookTargetRepo(cwd, workDir, spec)
		if err != nil {
			continue
		}
		repo.LookupEnv = lookupEnv
		sessionPath, err := repo.SessionPath()
		if err != nil {
			return emitHookDenyOrBlock(kind, stdout, stderr, fmt.Sprintf("Failed to resolve git-by session path: %v", err))
		}
		cleanSessionPath := filepath.Clean(sessionPath)
		if _, dup := seenSessions[cleanSessionPath]; dup {
			continue
		}
		seenSessions[cleanSessionPath] = struct{}{}
		discovered = append(discovered, discoveredTarget{sessionPath: sessionPath})
	}
	if hasAmbiguousTarget {
		return emitHookDenyOrBlock(kind, stdout, stderr, "Plain 'git commit' blocked by git-by: target repository directory is dynamic or unresolvable. Run 'git by commit' directly.")
	}
	if len(discovered) == 0 {
		// Not inside a git repository: fail-open so native git surfaces its own error.
		return emitHookAllow(kind, stdout)
	}
	if analysis.suppressSession {
		return emitHookDenyOrBlock(kind, stdout, stderr, "Plain 'git commit' blocked by git-by: run 'git by commit' directly.")
	}

	envMeta := session.FromEnv(lookupEnv)
	payloadModel := extractHookModel(payload, toolInputMap)

	resolvedHarness := strings.TrimSpace(envMeta.Harness)
	if resolvedHarness == "" {
		resolvedHarness = canonicalHarness
	}
	if resolvedHarness == "" {
		resolvedHarness = "generic"
	}

	hasModel := true
	for _, target := range discovered {
		fileMeta, exists, err := session.Load(target.sessionPath)
		if err != nil {
			return emitHookDenyOrBlock(kind, stdout, stderr, fmt.Sprintf("Failed to load by-session.json: %v", err))
		}

		updatedMeta := fileMeta
		if strings.TrimSpace(updatedMeta.Harness) == "" {
			updatedMeta.Harness = resolvedHarness
		} else if strings.TrimSpace(envMeta.Harness) != "" {
			updatedMeta.Harness = strings.TrimSpace(envMeta.Harness)
		}

		if len(updatedMeta.Implementers) == 0 {
			if nm := provenance.NormalizeModel(payloadModel); nm != "" {
				updatedMeta.Implementers = []string{nm}
			} else if len(envMeta.Implementers) > 0 {
				var normImpls []string
				for _, m := range envMeta.Implementers {
					if nm := provenance.NormalizeModel(m); nm != "" {
						normImpls = appendUniqueHookStrings(normImpls, nm)
					}
				}
				if len(normImpls) > 0 {
					updatedMeta.Implementers = normImpls
				}
			}
			if len(updatedMeta.Implementers) == 0 {
				if nm := provenance.NormalizeModel(lookupHarnessModelEnv(kind, lookupEnv)); nm != "" {
					updatedMeta.Implementers = []string{nm}
				}
			}
		}

		if strings.TrimSpace(updatedMeta.Orchestrator) == "" && strings.TrimSpace(envMeta.Orchestrator) != "" {
			updatedMeta.Orchestrator = provenance.NormalizeModel(envMeta.Orchestrator)
		}
		if strings.TrimSpace(updatedMeta.Planner) == "" && strings.TrimSpace(envMeta.Planner) != "" {
			updatedMeta.Planner = provenance.NormalizeModel(envMeta.Planner)
		}
		if strings.TrimSpace(updatedMeta.Reviewer) == "" && strings.TrimSpace(envMeta.Reviewer) != "" {
			updatedMeta.Reviewer = provenance.NormalizeModel(envMeta.Reviewer)
		}
		if strings.TrimSpace(updatedMeta.Committer) == "" && strings.TrimSpace(envMeta.Committer) != "" {
			updatedMeta.Committer = provenance.NormalizeModel(envMeta.Committer)
		}
		if len(envMeta.Tools) > 0 {
			updatedMeta.Tools = appendUniqueHookStrings(updatedMeta.Tools, envMeta.Tools...)
		}

		if !updatedMeta.IsEmpty() && (!exists || !reflect.DeepEqual(fileMeta, updatedMeta)) {
			if err := session.Save(target.sessionPath, updatedMeta); err != nil {
				return emitHookDenyOrBlock(kind, stdout, stderr, fmt.Sprintf("Failed to save by-session.json: %v", err))
			}
		}

		effectiveMeta := session.Merge(updatedMeta, envMeta)
		repoHasModel := strings.TrimSpace(effectiveMeta.Orchestrator) != "" ||
			strings.TrimSpace(effectiveMeta.Planner) != "" ||
			len(effectiveMeta.Implementers) > 0 ||
			strings.TrimSpace(effectiveMeta.Reviewer) != "" ||
			strings.TrimSpace(effectiveMeta.Committer) != ""
		if !repoHasModel {
			hasModel = false
		}
	}

	switch kind {
	case harnessClaude:
		if hasModel && analysis.canRewrite && analysis.rewritten != "" && toolInputMap != nil {
			cloned := make(map[string]any, len(toolInputMap)+1)
			for k, v := range toolInputMap {
				cloned[k] = v
			}
			cloned["command"] = analysis.rewritten
			resp := map[string]any{
				"hookSpecificOutput": map[string]any{
					"hookEventName":            "PreToolUse",
					"permissionDecision":       "allow",
					"permissionDecisionReason": "Rewritten to 'git by commit' with AI provenance.",
					"updatedInput":             cloned,
				},
			}
			writeJSONLine(stdout, resp)
			return 0
		}
		reason := "Plain 'git commit' blocked by git-by: use 'git by commit' to record AI provenance."
		if !hasModel {
			reason = "Plain 'git commit' blocked by git-by: no AI model staged. Run 'git by commit --impl <provider>/<model-id> -m \"...\"' or stage a role with 'git by set'."
		}
		return emitHookDenyOrBlock(kind, stdout, stderr, reason)

	case harnessOpenCode, harnessPi:
		if hasModel && analysis.canRewrite && analysis.rewritten != "" {
			resp := map[string]any{
				"updatedInput": map[string]any{
					"command": analysis.rewritten,
				},
			}
			writeJSONLine(stdout, resp)
			return 0
		}
		reason := "Plain 'git commit' blocked by git-by: use 'git by commit' to record AI provenance."
		if !hasModel {
			reason = "Plain 'git commit' blocked by git-by: no AI model staged. Run 'git by commit --impl <provider>/<model-id> -m \"...\"'."
		}
		return emitHookDenyOrBlock(kind, stdout, stderr, reason)

	default:
		reason := "Plain 'git commit' blocked by git-by: provenance has been staged in by-session.json. Run 'git by commit' instead."
		if !hasModel {
			reason = "Plain 'git commit' blocked by git-by: run 'git by commit --impl <provider>/<model-id> -m \"...\"' instead."
		}
		return emitHookDenyOrBlock(kind, stdout, stderr, reason)
	}
}

func emitHookAllow(kind hookHarnessKind, stdout io.Writer) int {
	switch kind {
	case harnessCursor:
		writeJSONLine(stdout, map[string]any{"permission": "allow"})
	case harnessGemini:
		writeJSONLine(stdout, map[string]any{"decision": "allow"})
	}
	return 0
}

func emitHookDenyOrBlock(kind hookHarnessKind, stdout, stderr io.Writer, reason string) int {
	switch kind {
	case harnessClaude:
		writeJSONLine(stdout, map[string]any{
			"hookSpecificOutput": map[string]any{
				"hookEventName":            "PreToolUse",
				"permissionDecision":       "deny",
				"permissionDecisionReason": reason,
			},
		})
		return 0
	case harnessCursor:
		writeJSONLine(stdout, map[string]any{
			"permission":    "deny",
			"user_message":  reason,
			"agent_message": reason,
		})
		return 0
	case harnessGemini:
		writeJSONLine(stdout, map[string]any{
			"decision":      "deny",
			"reason":        reason,
			"systemMessage": reason,
		})
		return 0
	default:
		fmt.Fprintln(stderr, reason)
		return 2
	}
}

func writeJSONLine(w io.Writer, v any) {
	if w == nil {
		return
	}
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	_, _ = w.Write(append(b, '\n'))
}

func isShellToolName(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "bash", "run_shell_command", "shell", "execute_command", "terminal", "command", "sh", "zsh", "powershell", "pwsh", "cmd":
		return true
	default:
		return false
	}
}

func extractHookCommand(kind hookHarnessKind, p rawHookPayload, toolInput map[string]any) string {
	tiStr := func(keys ...string) string {
		for _, k := range keys {
			if s, ok := toolInput[k].(string); ok && strings.TrimSpace(s) != "" {
				return s
			}
		}
		return ""
	}
	firstNonEmpty := func(vals ...string) string {
		for _, v := range vals {
			if strings.TrimSpace(v) != "" {
				return v
			}
		}
		return ""
	}
	var infoCmdLine, infoCmd, infoCmdShort string
	if p.ToolInfo != nil {
		infoCmdLine = p.ToolInfo.CommandLine
		infoCmd = p.ToolInfo.Command
		infoCmdShort = p.ToolInfo.Cmd
	}

	switch kind {
	case harnessWindsurf:
		return firstNonEmpty(infoCmdLine, infoCmd, infoCmdShort, tiStr("command", "cmd", "command_line"), p.Command, p.Cmd, p.CommandLine)
	case harnessCursor:
		return firstNonEmpty(p.Command, p.Cmd, p.CommandLine, tiStr("command", "cmd", "command_line"), infoCmdLine, infoCmd)
	default:
		return firstNonEmpty(tiStr("command", "cmd", "command_line"), p.Command, p.Cmd, p.CommandLine, infoCmdLine, infoCmd, infoCmdShort)
	}
}

func extractHookCWD(p rawHookPayload, toolInput map[string]any) string {
	if s := strings.TrimSpace(p.CWD); s != "" {
		return s
	}
	if p.ToolInfo != nil {
		if s := strings.TrimSpace(p.ToolInfo.CWD); s != "" {
			return s
		}
	}
	for _, k := range []string{"cwd", "dir_path", "workdir"} {
		if s, ok := toolInput[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	for _, root := range p.WorkspaceRoots {
		if s := strings.TrimSpace(root); s != "" {
			return s
		}
	}
	return ""
}

func extractHookModel(p rawHookPayload, toolInput map[string]any) string {
	if m := extractModelJSON(p.Model); m != "" {
		return m
	}
	if s := strings.TrimSpace(p.ModelID); s != "" {
		return s
	}
	if s := strings.TrimSpace(p.ModelName); s != "" {
		return s
	}
	if toolInput != nil {
		if m := extractModelAny(toolInput["model"]); m != "" {
			return m
		}
		if m := extractModelAny(toolInput["model_id"]); m != "" {
			return m
		}
	}
	if p.ToolInfo != nil {
		if m := extractModelJSON(p.ToolInfo.Model); m != "" {
			return m
		}
	}
	return ""
}

func extractModelJSON(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var v any
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return ""
	}
	return extractModelAny(v)
}

func extractModelAny(v any) string {
	switch node := v.(type) {
	case string:
		return strings.TrimSpace(node)
	case map[string]any:
		provider := firstMapStr(node, "provider", "providerID", "providerId")
		id := firstMapStr(node, "id", "model", "modelID", "modelId", "name")
		if provider != "" && id != "" && !strings.Contains(id, "/") {
			return provider + "/" + id
		}
		if id != "" {
			return id
		}
	}
	return ""
}

func firstMapStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func lookupHarnessModelEnv(kind hookHarnessKind, lookup func(string) (string, bool)) string {
	if lookup == nil {
		return ""
	}
	var keys []string
	switch kind {
	case harnessClaude:
		keys = []string{"CLAUDE_MODEL", "ANTHROPIC_MODEL", "CLAUDE_CODE_MODEL"}
	case harnessCursor:
		keys = []string{"CURSOR_MODEL"}
	case harnessGemini:
		keys = []string{"GEMINI_MODEL", "GOOGLE_GEMINI_MODEL"}
	case harnessWindsurf:
		keys = []string{"WINDSURF_MODEL", "CODEIUM_MODEL"}
	case harnessCodex:
		keys = []string{"CODEX_MODEL", "OPENAI_MODEL"}
	case harnessOpenCode:
		keys = []string{"OPENCODE_MODEL"}
	case harnessPi:
		keys = []string{"PI_MODEL", "PI_CODING_AGENT_MODEL"}
	default:
		keys = []string{
			"CLAUDE_MODEL", "ANTHROPIC_MODEL",
			"CURSOR_MODEL",
			"GEMINI_MODEL",
			"WINDSURF_MODEL",
			"CODEX_MODEL",
			"OPENCODE_MODEL",
			"PI_MODEL",
		}
	}
	for _, k := range keys {
		if v, ok := lookup(k); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func resolveHookBaseDir(cwd, workDir string) string {
	isDir := func(p string) bool {
		if strings.TrimSpace(p) == "" {
			return false
		}
		info, err := os.Stat(p)
		return err == nil && info.IsDir()
	}

	if isDir(cwd) {
		return cwd
	}
	if isDir(workDir) {
		return workDir
	}
	if strings.TrimSpace(workDir) != "" {
		return workDir
	}
	return "."
}

func joinHookDir(baseDir, sub string) string {
	if filepath.IsAbs(sub) {
		return filepath.Clean(sub)
	}
	return filepath.Join(baseDir, sub)
}

func discoverHookTargetRepo(cwd, workDir string, spec repoTargetSpec) (*git.Repo, error) {
	baseDir := resolveHookBaseDir(cwd, workDir)
	if strings.TrimSpace(spec.cdDir) != "" {
		baseDir = joinHookDir(baseDir, spec.cdDir)
	}
	if strings.TrimSpace(spec.gitCDir) != "" {
		baseDir = joinHookDir(baseDir, spec.gitCDir)
	}
	if strings.TrimSpace(spec.gitDir) != "" {
		gd := joinHookDir(baseDir, spec.gitDir)
		info, err := os.Stat(gd)
		if err != nil {
			return nil, err
		}
		if info.IsDir() {
			if !isValidGitDir(gd) {
				return nil, fmt.Errorf("not a valid git-dir %q", gd)
			}
			return git.Discover(gd)
		}
		raw, readErr := os.ReadFile(gd)
		if readErr != nil {
			return nil, readErr
		}
		line := strings.TrimSpace(string(raw))
		if strings.HasPrefix(strings.ToLower(line), "gitdir:") {
			target := strings.TrimSpace(line[len("gitdir:"):])
			if target != "" {
				resolvedTarget := joinHookDir(filepath.Dir(gd), target)
				if !isValidGitDir(resolvedTarget) {
					return nil, fmt.Errorf("not a valid git-dir %q", resolvedTarget)
				}
				return git.Discover(resolvedTarget)
			}
		}
		return nil, fmt.Errorf("invalid git-dir %q", gd)
	}
	if strings.TrimSpace(spec.gitWorkTree) != "" {
		return git.Discover(joinHookDir(baseDir, spec.gitWorkTree))
	}
	return git.Discover(baseDir)
}

func isValidGitDir(gd string) bool {
	headInfo, err := os.Stat(filepath.Join(gd, "HEAD"))
	if err != nil || headInfo.IsDir() {
		return false
	}
	if objInfo, err := os.Stat(filepath.Join(gd, "objects")); err == nil && objInfo.IsDir() {
		return true
	}
	commonRaw, err := os.ReadFile(filepath.Join(gd, "commondir"))
	if err != nil {
		return false
	}
	commonRel := strings.TrimSpace(string(commonRaw))
	if commonRel == "" {
		return false
	}
	commonDir := joinHookDir(gd, commonRel)
	objInfo, err := os.Stat(filepath.Join(commonDir, "objects"))
	return err == nil && objInfo.IsDir()
}

func appendUniqueHookStrings(base []string, extra ...string) []string {
	seen := make(map[string]struct{}, len(base)+len(extra))
	var out []string
	for _, s := range base {
		t := strings.TrimSpace(s)
		if t == "" {
			continue
		}
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	for _, s := range extra {
		t := strings.TrimSpace(s)
		if t == "" {
			continue
		}
		if _, dup := seen[t]; dup {
			continue
		}
		seen[t] = struct{}{}
		out = append(out, t)
	}
	return out
}

// --- Shell Lexer & git commit Detector / Rewriter ---

const maxShellAnalyzeDepth = 4

type shellToken struct {
	text                string
	posixText           string
	start               int
	end                 int
	quoted              bool
	hasUnquotedEscape   bool
	parenDepth          int
	hasDynamicExpansion bool
}

type shellSegmentKind int

const (
	segCommand shellSegmentKind = iota
	segSubshellEnter
	segSubshellExit
)

type shellSegment struct {
	kind           shellSegmentKind
	tokens         []shellToken
	subCommands    []string
	heredocScripts []string
	hereStrings    []string
	pipedToNext    bool
}

type textSpan struct {
	start int
	end   int
}

type repoTargetSpec struct {
	cdDir           string
	gitCDir         string
	gitDir          string
	gitWorkTree     string
	ambiguousTarget bool
}

type commitDetection struct {
	matched         bool
	canRewrite      bool
	suppressSession bool
	rewritten       string
	gitCDir         string
	gitWorkTree     string
	ambiguousTarget bool
	targets         []repoTargetSpec
}

type dirStackEntry struct {
	dir       string
	ambiguous bool
}

type shellDirState struct {
	curDir                string
	prevDir               string
	dirAmbiguous          bool
	dirStack              []dirStackEntry
	envGitDir             string
	envGitWorkTree        string
	envDirAmbiguous       bool
	controlFlowDepth      int
	controlFlowDirTainted bool
}

func (s *shellDirState) clone() shellDirState {
	cp := *s
	if len(s.dirStack) > 0 {
		cp.dirStack = append([]dirStackEntry(nil), s.dirStack...)
	}
	return cp
}

func analyzeCommand(cmd string, depth int) commitDetection {
	return analyzeCommandWithState(cmd, depth, shellDirState{})
}

func analyzeCommandWithState(cmd string, depth int, initialState shellDirState) commitDetection {
	if depth > maxShellAnalyzeDepth || strings.TrimSpace(cmd) == "" {
		return commitDetection{}
	}

	segments := splitShellSegments(cmd)
	var spans []textSpan
	res := commitDetection{canRewrite: true}

	stateStack := []shellDirState{initialState.clone()}

	for _, seg := range segments {
		switch seg.kind {
		case segSubshellEnter:
			top := stateStack[len(stateStack)-1]
			stateStack = append(stateStack, top.clone())
			continue
		case segSubshellExit:
			if len(stateStack) > 1 {
				stateStack = stateStack[:len(stateStack)-1]
			}
			continue
		}

		curState := &stateStack[len(stateStack)-1]

		for _, subCmd := range seg.subCommands {
			if depth >= maxShellAnalyzeDepth {
				continue
			}
			nested := analyzeCommandWithState(subCmd, depth+1, curState.clone())
			if nested.matched {
				res.matched = true
				res.canRewrite = false
				res.suppressSession = true
				if nested.ambiguousTarget {
					res.ambiguousTarget = true
				}
				res.targets = append(res.targets, nested.targets...)
			}
		}

		for _, hdScript := range seg.heredocScripts {
			if depth >= maxShellAnalyzeDepth {
				continue
			}
			nested := analyzeCommandWithState(hdScript, depth+1, curState.clone())
			if nested.matched {
				res.matched = true
				res.canRewrite = false
				res.suppressSession = true
				if nested.ambiguousTarget {
					res.ambiguousTarget = true
				}
				res.targets = append(res.targets, nested.targets...)
			}
		}

		trimmedTokens, inControlFlow := consumeControlFlowPrefix(seg.tokens, curState)
		segForAnalysis := seg
		segForAnalysis.tokens = trimmedTokens

		det, span := analyzeSegment(segForAnalysis, cmd, depth, curState, inControlFlow)
		updateShellStateFromSegment(segForAnalysis, curState)
		if !det.matched {
			continue
		}
		res.matched = true
		if res.gitCDir == "" && det.gitCDir != "" {
			res.gitCDir = det.gitCDir
		}
		if res.gitWorkTree == "" && det.gitWorkTree != "" {
			res.gitWorkTree = det.gitWorkTree
		}
		if det.ambiguousTarget {
			res.ambiguousTarget = true
		}
		if det.suppressSession {
			res.suppressSession = true
		}
		res.targets = append(res.targets, det.targets...)
		if !det.canRewrite || span == nil {
			res.canRewrite = false
		} else {
			spans = append(spans, *span)
		}
	}

	if res.matched && res.canRewrite && !res.ambiguousTarget && len(spans) > 0 {
		out := cmd
		for i := len(spans) - 1; i >= 0; i-- {
			s := spans[i]
			out = out[:s.start] + "by " + out[s.start:]
		}
		res.rewritten = out
	} else {
		res.canRewrite = false
	}
	return res
}

func consumeControlFlowPrefix(tokens []shellToken, state *shellDirState) ([]shellToken, bool) {
	inControlFlow := state.controlFlowDepth > 0
	k := 0
	for k < len(tokens) {
		tok := tokens[k]
		if tok.quoted {
			break
		}
		switch tok.text {
		case "if", "for", "select", "while", "until", "case":
			state.controlFlowDepth++
			inControlFlow = true
			k++
		case "then", "elif", "else", "do":
			inControlFlow = true
			k++
		case "fi", "done", "esac":
			if state.controlFlowDepth > 0 {
				state.controlFlowDepth--
				if state.controlFlowDepth == 0 && state.controlFlowDirTainted {
					state.dirAmbiguous = true
					state.controlFlowDirTainted = false
				}
			}
			k++
		case "!":
			k++
		default:
			return tokens[k:], inControlFlow
		}
	}
	return tokens[k:], inControlFlow
}

func updateShellStateFromSegment(seg shellSegment, state *shellDirState) {
	tokens := seg.tokens
	i := 0
	for i < len(tokens) && isEnvAssign(tokens[i].text) {
		i++
	}
	for i < len(tokens) {
		base, _ := normalizeCommandToken(tokens[i])
		if base == "builtin" || base == "command" {
			i++
			for i < len(tokens) && strings.HasPrefix(posixTokenText(tokens[i]), "-") && posixTokenText(tokens[i]) != "--" {
				i++
			}
			if i < len(tokens) && posixTokenText(tokens[i]) == "--" {
				i++
			}
			continue
		}
		break
	}
	if i >= len(tokens) {
		return
	}

	markDirMutation := func() {
		if state.controlFlowDepth > 0 {
			state.controlFlowDirTainted = true
		}
	}

	cmdName, _ := normalizeCommandToken(tokens[i])
	switch cmdName {
	case "cd":
		markDirMutation()
		idx := i + 1
		for idx < len(tokens) {
			t := tokens[idx].text
			if t == "--" {
				idx++
				break
			}
			if t == "-" || !strings.HasPrefix(t, "-") {
				break
			}
			idx++
		}
		if idx >= len(tokens) {
			state.dirAmbiguous = true
			return
		}
		target := tokens[idx]
		if target.text == "-" {
			if state.prevDir == "" || state.dirAmbiguous {
				state.dirAmbiguous = true
				return
			}
			state.curDir, state.prevDir = state.prevDir, state.curDir
			return
		}
		if target.hasDynamicExpansion || strings.TrimSpace(target.text) == "" {
			state.dirAmbiguous = true
			return
		}
		if filepath.IsAbs(target.text) {
			state.prevDir = state.curDir
			state.curDir = filepath.Clean(target.text)
			state.dirAmbiguous = false
			return
		}
		state.prevDir = state.curDir
		if state.curDir == "" {
			state.curDir = filepath.Clean(target.text)
		} else {
			state.curDir = filepath.Join(state.curDir, target.text)
		}

	case "pushd":
		markDirMutation()
		idx := i + 1
		for idx < len(tokens) {
			t := tokens[idx].text
			if t == "--" {
				idx++
				break
			}
			if t == "-n" {
				idx++
				continue
			}
			break
		}
		if idx >= len(tokens) {
			state.dirAmbiguous = true
			return
		}
		target := tokens[idx]
		if target.hasDynamicExpansion || strings.TrimSpace(target.text) == "" {
			state.dirAmbiguous = true
			return
		}
		state.dirStack = append(state.dirStack, dirStackEntry{dir: state.curDir, ambiguous: state.dirAmbiguous})
		state.prevDir = state.curDir
		if filepath.IsAbs(target.text) {
			state.curDir = filepath.Clean(target.text)
			state.dirAmbiguous = false
			return
		}
		if state.curDir == "" {
			state.curDir = filepath.Clean(target.text)
		} else {
			state.curDir = filepath.Join(state.curDir, target.text)
		}

	case "popd":
		markDirMutation()
		if len(state.dirStack) == 0 {
			state.dirAmbiguous = true
			return
		}
		top := state.dirStack[len(state.dirStack)-1]
		state.dirStack = state.dirStack[:len(state.dirStack)-1]
		state.prevDir = state.curDir
		state.curDir = top.dir
		state.dirAmbiguous = top.ambiguous

	case "export":
		for j := i + 1; j < len(tokens); j++ {
			tok := tokens[j]
			if strings.HasPrefix(tok.text, "-") {
				continue
			}
			if strings.HasPrefix(tok.text, "GIT_DIR=") {
				markDirMutation()
				state.envGitDir = strings.TrimPrefix(tok.text, "GIT_DIR=")
				state.envDirAmbiguous = tok.hasDynamicExpansion
			} else if strings.HasPrefix(tok.text, "GIT_WORK_TREE=") {
				markDirMutation()
				state.envGitWorkTree = strings.TrimPrefix(tok.text, "GIT_WORK_TREE=")
				if tok.hasDynamicExpansion {
					state.envDirAmbiguous = true
				}
			}
		}

	case "unset":
		for j := i + 1; j < len(tokens); j++ {
			switch tokens[j].text {
			case "GIT_DIR":
				markDirMutation()
				state.envGitDir = ""
				state.envDirAmbiguous = false
			case "GIT_WORK_TREE":
				markDirMutation()
				state.envGitWorkTree = ""
			}
		}
	}
}

type wrapperSkipResult struct {
	nextIdx        int
	cdDir          string
	ambiguous      bool
	gitDir         string
	gitWorkTree    string
	envSplitScript string
	posixEscaped   bool
}

func isSignedDigits(s string) bool {
	if s == "" {
		return false
	}
	if s[0] == '+' || s[0] == '-' {
		s = s[1:]
	}
	return isAllASCIIDigits(s)
}

func looksLikeWindowsPath(s string) bool {
	if !strings.ContainsRune(s, '\\') {
		return false
	}
	if len(s) >= 2 && ((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z')) && s[1] == ':' {
		return true
	}
	if strings.HasPrefix(s, `\\`) || strings.HasPrefix(s, `.\`) || strings.HasPrefix(s, `..\`) {
		return true
	}
	low := strings.ToLower(s)
	for _, ext := range []string{".exe", ".cmd", ".bat", ".com", ".ps1"} {
		if strings.HasSuffix(low, ext) {
			return true
		}
	}
	return false
}

func posixTokenText(tok shellToken) string {
	if tok.hasUnquotedEscape && !looksLikeWindowsPath(tok.text) && tok.posixText != "" {
		return tok.posixText
	}
	return tok.text
}

func normalizeCommandToken(tok shellToken) (string, bool) {
	baseRaw := normalizeExecutableBase(tok.text)
	if !tok.hasUnquotedEscape || looksLikeWindowsPath(tok.text) {
		return baseRaw, false
	}
	basePosix := normalizeExecutableBase(tok.posixText)
	if baseRaw == "git" && basePosix != "git" && !strings.HasPrefix(tok.text, `\`) {
		return baseRaw, false
	}
	if basePosix != "" && (basePosix != baseRaw || strings.HasPrefix(tok.text, `\`)) {
		return basePosix, true
	}
	return baseRaw, false
}

func matchCommitSubcommand(tok shellToken) (isCommit bool, posixEscaped bool) {
	if tok.text == "by" || posixTokenText(tok) == "by" {
		return false, false
	}
	if tok.text == "commit" {
		return true, false
	}
	if tok.hasUnquotedEscape && !looksLikeWindowsPath(tok.text) && tok.posixText == "commit" {
		return true, true
	}
	return false, false
}

func skipSegmentWrappers(tokens []shellToken, initCDDir string, initAmbiguous bool, initGitDir, initGitWorkTree string) wrapperSkipResult {
	res := wrapperSkipResult{
		cdDir:       initCDDir,
		ambiguous:   initAmbiguous,
		gitDir:      initGitDir,
		gitWorkTree: initGitWorkTree,
	}
	i := 0

	applyEnvToken := func(tok shellToken) {
		if strings.HasPrefix(tok.text, "GIT_DIR=") {
			res.gitDir = strings.TrimPrefix(tok.text, "GIT_DIR=")
			if tok.hasDynamicExpansion {
				res.ambiguous = true
			}
		} else if strings.HasPrefix(tok.text, "GIT_WORK_TREE=") {
			res.gitWorkTree = strings.TrimPrefix(tok.text, "GIT_WORK_TREE=")
			if tok.hasDynamicExpansion {
				res.ambiguous = true
			}
		}
	}

	// 1. Skip leading NAME=VALUE env assignments.
	for i < len(tokens) && isEnvAssign(tokens[i].text) {
		applyEnvToken(tokens[i])
		i++
	}

	// 2. Skip transparent wrapper commands (env, command, exec, nohup, time, nice).
	for i < len(tokens) {
		base, escaped := normalizeCommandToken(tokens[i])
		if escaped {
			res.posixEscaped = true
		}
		switch base {
		case "command", "nohup", "time":
			i++
			for i < len(tokens) {
				t := posixTokenText(tokens[i])
				if t == "--" {
					i++
					break
				}
				if !strings.HasPrefix(t, "-") || t == "-" {
					break
				}
				i++
			}
			continue
		case "exec":
			i++
			for i < len(tokens) {
				t := posixTokenText(tokens[i])
				if t == "--" {
					i++
					break
				}
				if !strings.HasPrefix(t, "-") || len(t) == 1 {
					break
				}
				if strings.HasPrefix(t, "--") {
					i++
					continue
				}
				if strings.HasSuffix(t, "a") && i+1 < len(tokens) {
					i += 2
					continue
				}
				i++
			}
			continue
		case "nice":
			i++
			for i < len(tokens) {
				t := posixTokenText(tokens[i])
				if t == "--" {
					i++
					break
				}
				if (t == "-n" || t == "--adjustment") && i+1 < len(tokens) {
					i += 2
					continue
				}
				if strings.HasPrefix(t, "--adjustment=") {
					i++
					continue
				}
				if strings.HasPrefix(t, "-n") && len(t) > 2 && isSignedDigits(t[2:]) {
					i++
					continue
				}
				if strings.HasPrefix(t, "--") && len(t) > 2 && isAllASCIIDigits(t[2:]) {
					i++
					continue
				}
				if strings.HasPrefix(t, "-") && len(t) > 1 && isAllASCIIDigits(t[1:]) {
					i++
					continue
				}
				break
			}
			continue
		case "env":
			i++
			for i < len(tokens) {
				t := posixTokenText(tokens[i])
				if t == "--" {
					i++
					break
				}
				if t == "-i" || t == "--ignore-environment" {
					res.gitDir = ""
					res.gitWorkTree = ""
					i++
					continue
				}
				if t == "-0" || t == "--null" || t == "-v" || t == "--debug" {
					i++
					continue
				}
				if (t == "-u" || t == "--unset") && i+1 < len(tokens) {
					switch tokens[i+1].text {
					case "GIT_DIR":
						res.gitDir = ""
					case "GIT_WORK_TREE":
						res.gitWorkTree = ""
					}
					i += 2
					continue
				}
				if strings.HasPrefix(t, "-u") && len(t) > 2 {
					switch t[2:] {
					case "GIT_DIR":
						res.gitDir = ""
					case "GIT_WORK_TREE":
						res.gitWorkTree = ""
					}
					i++
					continue
				}
				if strings.HasPrefix(t, "--unset=") {
					name := strings.TrimPrefix(t, "--unset=")
					if name == "GIT_DIR" {
						res.gitDir = ""
					} else if name == "GIT_WORK_TREE" {
						res.gitWorkTree = ""
					}
					i++
					continue
				}
				if (t == "-C" || t == "--chdir") && i+1 < len(tokens) {
					if tokens[i+1].hasDynamicExpansion {
						res.ambiguous = true
					} else {
						res.cdDir = joinDirIfRelative(res.cdDir, tokens[i+1].text)
					}
					i += 2
					continue
				}
				if strings.HasPrefix(t, "-C") && len(t) > 2 {
					if tokens[i].hasDynamicExpansion {
						res.ambiguous = true
					} else {
						res.cdDir = joinDirIfRelative(res.cdDir, tokens[i].text[2:])
					}
					i++
					continue
				}
				if strings.HasPrefix(t, "--chdir=") {
					val := strings.TrimPrefix(tokens[i].text, "--chdir=")
					if tokens[i].hasDynamicExpansion {
						res.ambiguous = true
					} else {
						res.cdDir = joinDirIfRelative(res.cdDir, val)
					}
					i++
					continue
				}
				if (t == "-S" || t == "--split-string") && i+1 < len(tokens) {
					res.envSplitScript = tokens[i+1].text
					i += 2
					continue
				}
				if strings.HasPrefix(t, "--split-string=") {
					res.envSplitScript = strings.TrimPrefix(tokens[i].text, "--split-string=")
					i++
					continue
				}
				if strings.HasPrefix(t, "-S=") {
					res.envSplitScript = strings.TrimPrefix(tokens[i].text, "-S=")
					i++
					continue
				}
				if strings.HasPrefix(t, "-S") && len(t) > 2 {
					res.envSplitScript = tokens[i].text[2:]
					i++
					continue
				}
				if strings.HasPrefix(t, "-") && !strings.HasPrefix(t, "--") && len(t) > 2 {
					clearEnv := false
					handled := false
					validCluster := true
					consumed := 1
					for k := 1; k < len(t); k++ {
						switch t[k] {
						case 'i':
							clearEnv = true
						case '0', 'v':
						case 'u':
							var name string
							if k+1 < len(t) {
								name = t[k+1:]
							} else if i+1 < len(tokens) {
								name = tokens[i+1].text
								consumed = 2
							} else {
								validCluster = false
							}
							if validCluster {
								if clearEnv {
									res.gitDir = ""
									res.gitWorkTree = ""
								}
								if name == "GIT_DIR" {
									res.gitDir = ""
								} else if name == "GIT_WORK_TREE" {
									res.gitWorkTree = ""
								}
								handled = true
							}
						case 'C':
							if k+1 < len(t) {
								val := t[k+1:]
								if !tokens[i].hasUnquotedEscape && k+1 < len(tokens[i].text) {
									val = tokens[i].text[k+1:]
								}
								if clearEnv {
									res.gitDir = ""
									res.gitWorkTree = ""
								}
								if tokens[i].hasDynamicExpansion {
									res.ambiguous = true
								} else {
									res.cdDir = joinDirIfRelative(res.cdDir, val)
								}
								handled = true
							} else if i+1 < len(tokens) {
								if clearEnv {
									res.gitDir = ""
									res.gitWorkTree = ""
								}
								if tokens[i+1].hasDynamicExpansion {
									res.ambiguous = true
								} else {
									res.cdDir = joinDirIfRelative(res.cdDir, tokens[i+1].text)
								}
								consumed = 2
								handled = true
							} else {
								validCluster = false
							}
						case 'S':
							if k+1 < len(t) {
								val := t[k+1:]
								if !tokens[i].hasUnquotedEscape && k+1 < len(tokens[i].text) {
									val = tokens[i].text[k+1:]
								}
								if clearEnv {
									res.gitDir = ""
									res.gitWorkTree = ""
								}
								res.envSplitScript = val
								handled = true
							} else if i+1 < len(tokens) {
								if clearEnv {
									res.gitDir = ""
									res.gitWorkTree = ""
								}
								res.envSplitScript = tokens[i+1].text
								consumed = 2
								handled = true
							} else {
								validCluster = false
							}
						default:
							validCluster = false
						}
						if !validCluster || handled {
							break
						}
					}
					if validCluster {
						if !handled && clearEnv {
							res.gitDir = ""
							res.gitWorkTree = ""
						}
						i += consumed
						continue
					}
				}
				if isEnvAssign(tokens[i].text) {
					applyEnvToken(tokens[i])
					i++
					continue
				}
				break
			}
			if res.envSplitScript != "" {
				res.nextIdx = i
				return res
			}
			continue
		}
		break
	}
	res.nextIdx = i
	return res
}

func analyzeSegment(seg shellSegment, rawCmd string, depth int, state *shellDirState, inControlFlow bool) (commitDetection, *textSpan) {
	tokens := seg.tokens
	wrapped := skipSegmentWrappers(tokens, state.curDir, state.dirAmbiguous || state.envDirAmbiguous, state.envGitDir, state.envGitWorkTree)

	i := wrapped.nextIdx
	segCDDir := wrapped.cdDir
	segAmbiguous := wrapped.ambiguous
	segGitDir := wrapped.gitDir
	segGitWorkTree := wrapped.gitWorkTree
	usedPosixEscape := wrapped.posixEscaped

	if wrapped.envSplitScript != "" && depth < maxShellAnalyzeDepth {
		fullSplitCmd := wrapped.envSplitScript
		if i < len(tokens) {
			start := tokens[i].start
			end := tokens[len(tokens)-1].end
			if start >= 0 && end <= len(rawCmd) && start < end {
				fullSplitCmd += " " + rawCmd[start:end]
			} else {
				fullSplitCmd += " " + joinShellTokenTexts(tokens[i:])
			}
		}
		if strings.HasPrefix(strings.TrimLeft(fullSplitCmd, " \t"), "-") {
			fullSplitCmd = "env " + fullSplitCmd
		}
		nestedState := state.clone()
		nestedState.curDir = segCDDir
		nestedState.dirAmbiguous = segAmbiguous
		nestedState.envGitDir = segGitDir
		nestedState.envGitWorkTree = segGitWorkTree
		nested := analyzeCommandWithState(fullSplitCmd, depth+1, nestedState)
		if nested.matched {
			nested.canRewrite = false
			nested.rewritten = ""
			nested.suppressSession = true
			return nested, nil
		}
		return commitDetection{}, nil
	}

	if i >= len(tokens) {
		return commitDetection{}, nil
	}

	exe, exeEscaped := normalizeCommandToken(tokens[i])
	if exeEscaped {
		usedPosixEscape = true
	}

	// 3. Handle eval and nested shell invocations (sh/bash/zsh/dash/ash/ksh/pwsh/powershell/cmd).
	if exe == "eval" && depth < maxShellAnalyzeDepth {
		j := i + 1
		if j < len(tokens) && posixTokenText(tokens[j]) == "--" {
			j++
		}
		if j < len(tokens) {
			var script string
			if len(tokens) == j+1 {
				script = tokens[j].text
			} else {
				script = joinShellTokenTexts(tokens[j:])
			}
			nestedState := state.clone()
			nestedState.curDir = segCDDir
			nestedState.dirAmbiguous = segAmbiguous
			nestedState.envGitDir = segGitDir
			nestedState.envGitWorkTree = segGitWorkTree
			nested := analyzeCommandWithState(script, depth+1, nestedState)
			if nested.matched {
				nested.canRewrite = false
				nested.rewritten = ""
				nested.suppressSession = true
				return nested, nil
			}
		}
		return commitDetection{}, nil
	}

	if isShellInterpreter(exe) && depth < maxShellAnalyzeDepth {
		if script, ok := extractShellInterpreterScript(exe, tokens, i, rawCmd); ok {
			nestedState := state.clone()
			nestedState.curDir = segCDDir
			nestedState.dirAmbiguous = segAmbiguous
			nestedState.envGitDir = segGitDir
			nestedState.envGitWorkTree = segGitWorkTree
			nested := analyzeCommandWithState(script, depth+1, nestedState)
			if nested.matched {
				nested.canRewrite = false
				nested.rewritten = ""
				nested.suppressSession = true
				return nested, nil
			}
		}
		return commitDetection{}, nil
	}

	// 4. Executable must be git.
	if exe != "git" {
		return commitDetection{}, nil
	}
	i++

	// 5. Walk git global options before the subcommand.
	var gitCDir string
	for i < len(tokens) {
		t := posixTokenText(tokens[i])
		if t == "--" {
			return commitDetection{}, nil
		}
		if !strings.HasPrefix(t, "-") || t == "-" {
			break
		}
		switch {
		case t == "-C" && i+1 < len(tokens):
			if tokens[i+1].hasDynamicExpansion {
				segAmbiguous = true
			} else {
				gitCDir = joinDirIfRelative(gitCDir, tokens[i+1].text)
			}
			i += 2
			continue
		case strings.HasPrefix(t, "-C") && len(t) > 2:
			if tokens[i].hasDynamicExpansion {
				segAmbiguous = true
			} else {
				gitCDir = joinDirIfRelative(gitCDir, tokens[i].text[2:])
			}
			i++
			continue
		case t == "--work-tree" && i+1 < len(tokens):
			if tokens[i+1].hasDynamicExpansion {
				segAmbiguous = true
			} else {
				segGitWorkTree = tokens[i+1].text
			}
			i += 2
			continue
		case strings.HasPrefix(t, "--work-tree="):
			if tokens[i].hasDynamicExpansion {
				segAmbiguous = true
			} else {
				segGitWorkTree = strings.TrimPrefix(tokens[i].text, "--work-tree=")
			}
			i++
			continue
		case t == "--git-dir" && i+1 < len(tokens):
			if tokens[i+1].hasDynamicExpansion {
				segAmbiguous = true
			} else {
				segGitDir = tokens[i+1].text
			}
			i += 2
			continue
		case strings.HasPrefix(t, "--git-dir="):
			if tokens[i].hasDynamicExpansion {
				segAmbiguous = true
			} else {
				segGitDir = strings.TrimPrefix(tokens[i].text, "--git-dir=")
			}
			i++
			continue
		case t == "-c" || t == "--namespace" || t == "--super-prefix" || t == "--config-env" || t == "--attr-source":
			if i+1 < len(tokens) {
				i += 2
			} else {
				i++
			}
			continue
		default:
			i++
			continue
		}
	}

	if i >= len(tokens) {
		return commitDetection{}, nil
	}

	subTok := tokens[i]
	isCommit, subEscaped := matchCommitSubcommand(subTok)
	if !isCommit {
		return commitDetection{}, nil
	}
	if subEscaped {
		usedPosixEscape = true
	}

	// Allow `git commit --help` / `git commit -h` only when unquoted and not an option value.
	if hasGitCommitHelpFlag(tokens[i+1:]) {
		return commitDetection{}, nil
	}

	spec := repoTargetSpec{
		cdDir:           segCDDir,
		gitCDir:         gitCDir,
		gitDir:          segGitDir,
		gitWorkTree:     segGitWorkTree,
		ambiguousTarget: segAmbiguous,
	}
	det := commitDetection{
		matched:         true,
		suppressSession: inControlFlow || usedPosixEscape,
		gitCDir:         gitCDir,
		gitWorkTree:     segGitWorkTree,
		ambiguousTarget: segAmbiguous,
		targets:         []repoTargetSpec{spec},
	}
	if !subTok.quoted && !usedPosixEscape && subTok.parenDepth == 0 && !segAmbiguous && !inControlFlow {
		det.canRewrite = true
		span := textSpan{start: subTok.start, end: subTok.end}
		return det, &span
	}
	return det, nil
}

func joinShellTokenTexts(tokens []shellToken) string {
	parts := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		parts = append(parts, tok.text)
	}
	return strings.Join(parts, " ")
}

func extractCommandTrailingScript(tokens []shellToken, argIdx int, rawCmd string) (string, bool) {
	if argIdx >= len(tokens) {
		return "", false
	}
	if len(tokens) == argIdx+1 {
		return tokens[argIdx].text, true
	}
	if tokens[argIdx].quoted {
		// Preserve outer quotes only when the quoted token itself is a space-containing git path
		// (e.g. `"C:\Program Files\Git\bin\git.exe" commit -m x > NUL`).
		if normalizeExecutableBase(tokens[argIdx].text) == "git" && strings.ContainsAny(tokens[argIdx].text, " \t") {
			start := tokens[argIdx].start
			end := tokens[len(tokens)-1].end
			if start >= 0 && end <= len(rawCmd) && start < end {
				return rawCmd[start:end], true
			}
			return joinShellTokenTexts(tokens[argIdx:]), true
		}
		restStart := tokens[argIdx+1].start
		restEnd := tokens[len(tokens)-1].end
		if restStart >= 0 && restEnd <= len(rawCmd) && restStart < restEnd {
			return tokens[argIdx].text + " " + rawCmd[restStart:restEnd], true
		}
		return tokens[argIdx].text + " " + joinShellTokenTexts(tokens[argIdx+1:]), true
	}
	start := tokens[argIdx].start
	end := tokens[len(tokens)-1].end
	if start >= 0 && end <= len(rawCmd) && start < end {
		return rawCmd[start:end], true
	}
	return joinShellTokenTexts(tokens[argIdx:]), true
}

func extractShellInterpreterScript(exe string, tokens []shellToken, cmdIdx int, rawCmd string) (string, bool) {
	switch exe {
	case "cmd":
		for j := cmdIdx + 1; j < len(tokens); j++ {
			tok := tokens[j].text
			low := strings.ToLower(tok)
			if low == "/c" || low == "/k" {
				return extractCommandTrailingScript(tokens, j+1, rawCmd)
			}
			if (strings.HasPrefix(low, "/c") || strings.HasPrefix(low, "/k")) && len(tok) > 2 {
				rest := tok[2:]
				if len(tokens) > j+1 {
					rest += " " + joinShellTokenTexts(tokens[j+1:])
				}
				return rest, true
			}
			if strings.HasPrefix(low, "/") {
				continue
			}
			break
		}
		return "", false

	case "pwsh", "powershell":
		for j := cmdIdx + 1; j < len(tokens); j++ {
			low := strings.ToLower(tokens[j].text)
			if low == "--" {
				break
			}
			if isPowerShellCommandFlag(low) {
				return extractCommandTrailingScript(tokens, j+1, rawCmd)
			}
			if pwshFlagConsumesNext(low) {
				j++
				continue
			}
			if strings.HasPrefix(low, "-") {
				continue
			}
			break
		}
		return "", false

	default:
		sawC := false
		afterDoubleDash := false
		for j := cmdIdx + 1; j < len(tokens); j++ {
			flag := posixTokenText(tokens[j])
			if !afterDoubleDash {
				if flag == "--" || flag == "-" {
					afterDoubleDash = true
					continue
				}
				if flag == "--rcfile" || flag == "--init-file" {
					j++
					continue
				}
				if strings.HasPrefix(flag, "--") {
					continue
				}
				if (strings.HasPrefix(flag, "-") || strings.HasPrefix(flag, "+")) && len(flag) > 1 {
					isMinus := strings.HasPrefix(flag, "-")
					oCount := 0
					for k := 1; k < len(flag); k++ {
						ch := flag[k]
						if isMinus && ch == 'c' {
							sawC = true
						}
						if ch == 'o' || ch == 'O' {
							oCount++
						}
					}
					j += oCount
					continue
				}
			}
			if sawC {
				return tokens[j].text, true
			}
			break
		}
		return "", false
	}
}

func isPowerShellCommandFlag(low string) bool {
	if low == "-cwa" || (len(low) > len("-command") && strings.HasPrefix("-commandwithargs", low)) {
		return true
	}
	return len(low) >= 2 && strings.HasPrefix("-command", low)
}

func pwshFlagConsumesNext(low string) bool {
	if strings.ContainsAny(low, ":=") {
		return false
	}
	switch low {
	case "-windowstyle", "-w",
		"-executionpolicy", "-ep", "-ex",
		"-workingdirectory", "-wd",
		"-inputformat", "-if",
		"-outputformat", "-of",
		"-settingsfile",
		"-configurationname", "-config",
		"-configurationfile", "-custompipename":
		return true
	}
	if len(low) >= 2 && (strings.HasPrefix("-windowstyle", low) ||
		strings.HasPrefix("-workingdirectory", low) ||
		strings.HasPrefix("-outputformat", low)) {
		return true
	}
	if len(low) >= 3 && (strings.HasPrefix("-executionpolicy", low) ||
		strings.HasPrefix("-inputformat", low) ||
		strings.HasPrefix("-settingsfile", low) ||
		strings.HasPrefix("-configurationname", low) ||
		strings.HasPrefix("-configurationfile", low) ||
		strings.HasPrefix("-custompipename", low)) {
		return true
	}
	return false
}

func joinDirIfRelative(base, next string) string {
	if base != "" && !filepath.IsAbs(next) {
		return filepath.Join(base, next)
	}
	return next
}

func hasGitCommitHelpFlag(args []shellToken) bool {
	for j := 0; j < len(args); j++ {
		tok := args[j]
		txt := posixTokenText(tok)
		if txt == "--" && !tok.quoted {
			break
		}
		if !tok.quoted && (txt == "-h" || txt == "--help") {
			return true
		}
		var next *shellToken
		if j+1 < len(args) {
			next = &args[j+1]
		}
		if gitCommitFlagConsumesNext(txt, next) {
			j++
		}
	}
	return false
}

func gitCommitFlagConsumesNext(flag string, next *shellToken) bool {
	if next == nil {
		return false
	}
	switch flag {
	case "--message", "--file", "--reuse-message", "--reedit-message",
		"--template", "--author", "--date", "--trailer",
		"--fixup", "--squash", "--cleanup", "--pathspec-from-file",
		"--unified", "--inter-hunk-context":
		return true
	case "--gpg-sign", "--untracked-files":
		// Optional-argument long flags: don't swallow subsequent flags such as -m or --help.
		return !strings.HasPrefix(next.text, "-")
	}
	if !strings.HasPrefix(flag, "-") || strings.HasPrefix(flag, "--") || len(flag) < 2 {
		return false
	}
	for k := 1; k < len(flag); k++ {
		switch flag[k] {
		case 'm', 'F', 'C', 'c', 't', 'U':
			return k == len(flag)-1
		case 'S', 'u':
			if k == len(flag)-1 {
				return !strings.HasPrefix(next.text, "-")
			}
			return false
		}
	}
	return false
}

type pendingHeredoc struct {
	delimiter string
	stripTabs bool
}

type caseParsePhase int

const (
	caseExpectWord caseParsePhase = iota
	caseExpectIn
	caseExpectPattern
	caseInPattern
	caseInBody
)

type caseParseFrame struct {
	phase             caseParsePhase
	parenDepth        int
	patternParenDepth int
}

type shellCaseTracker struct {
	frames []caseParseFrame
}

func (t *shellCaseTracker) top() *caseParseFrame {
	if len(t.frames) == 0 {
		return nil
	}
	return &t.frames[len(t.frames)-1]
}

func (t *shellCaseTracker) inPatternAt(parenDepth int) bool {
	f := t.top()
	return f != nil && f.parenDepth == parenDepth && (f.phase == caseExpectPattern || f.phase == caseInPattern)
}

func (t *shellCaseTracker) onToken(text string, quoted bool, atCmdPos bool, parenDepth int) {
	f := t.top()
	if f != nil && f.parenDepth == parenDepth {
		switch f.phase {
		case caseExpectWord:
			f.phase = caseExpectIn
			return
		case caseExpectIn:
			if !quoted && text == "in" {
				f.phase = caseExpectPattern
			} else {
				t.frames = t.frames[:len(t.frames)-1]
			}
			return
		case caseExpectPattern:
			if !quoted && text == "esac" {
				t.frames = t.frames[:len(t.frames)-1]
				return
			}
			f.phase = caseInPattern
			return
		case caseInPattern:
			return
		case caseInBody:
			if atCmdPos && !quoted && text == "esac" {
				t.frames = t.frames[:len(t.frames)-1]
				return
			}
		}
	}
	if atCmdPos && !quoted && text == "case" {
		t.frames = append(t.frames, caseParseFrame{
			phase:      caseExpectWord,
			parenDepth: parenDepth,
		})
	}
}

func (t *shellCaseTracker) onClauseTerminator(parenDepth int) {
	if f := t.top(); f != nil && f.parenDepth == parenDepth && f.phase == caseInBody {
		f.phase = caseExpectPattern
		f.patternParenDepth = 0
	}
}

func (t *shellCaseTracker) onOpenParen(inToken bool, parenDepth int) bool {
	f := t.top()
	if f == nil || f.parenDepth != parenDepth {
		return false
	}
	switch f.phase {
	case caseExpectPattern:
		f.phase = caseInPattern
		if inToken {
			f.patternParenDepth = 1
		} else {
			f.patternParenDepth = 0
		}
		return true
	case caseInPattern:
		f.patternParenDepth++
		return true
	default:
		return false
	}
}

func (t *shellCaseTracker) onCloseParen(parenDepth int) bool {
	f := t.top()
	if f == nil || f.parenDepth != parenDepth || f.phase != caseInPattern {
		return false
	}
	if f.patternParenDepth > 0 {
		f.patternParenDepth--
		return true
	}
	f.phase = caseInBody
	return true
}

func isShellCommandPosition(curTokens []shellToken) bool {
	for _, tok := range curTokens {
		if tok.quoted {
			return false
		}
		switch tok.text {
		case "if", "then", "elif", "else", "while", "until", "do", "!":
			continue
		default:
			return false
		}
	}
	return true
}

func splitShellSegments(cmd string) []shellSegment {
	var segments []shellSegment
	var curTokens []shellToken
	var curSubCommands []string
	var curHereStrings []string
	var lineHeredocs []pendingHeredoc
	lineStartSegIdx := 0

	var tokBuf strings.Builder
	var posixBuf strings.Builder
	inToken := false
	tokStart := -1
	tokQuoted := false
	tokUnquotedEscape := false
	tokDepth := 0
	tokDynamic := false
	expectHereStringWord := false

	inSingle := false
	inDouble := false
	parenDepth := 0
	braceDepth := 0
	var caseTracker shellCaseTracker

	resetToken := func() {
		tokBuf.Reset()
		posixBuf.Reset()
		inToken = false
		tokStart = -1
		tokQuoted = false
		tokUnquotedEscape = false
		tokDepth = 0
		tokDynamic = false
	}

	flushToken := func(endPos int) {
		if !inToken {
			return
		}
		tok := shellToken{
			text:                tokBuf.String(),
			posixText:           posixBuf.String(),
			start:               tokStart,
			end:                 endPos,
			quoted:              tokQuoted,
			hasUnquotedEscape:   tokUnquotedEscape,
			parenDepth:          tokDepth,
			hasDynamicExpansion: tokDynamic,
		}
		if expectHereStringWord {
			curHereStrings = append(curHereStrings, tok.text)
			expectHereStringWord = false
			resetToken()
			return
		}
		atCmdPos := isShellCommandPosition(curTokens)
		curTokens = append(curTokens, tok)
		caseTracker.onToken(tok.text, tok.quoted, atCmdPos, tok.parenDepth)
		resetToken()
	}

	flushSegment := func(endPos int, piped bool) {
		flushToken(endPos)
		expectHereStringWord = false
		if len(curTokens) > 0 || len(curSubCommands) > 0 || len(curHereStrings) > 0 {
			segments = append(segments, shellSegment{
				kind:        segCommand,
				tokens:      curTokens,
				subCommands: curSubCommands,
				hereStrings: curHereStrings,
				pipedToNext: piped,
			})
			curTokens = nil
			curSubCommands = nil
			curHereStrings = nil
		} else if piped && len(segments) > 0 && segments[len(segments)-1].kind == segSubshellExit {
			segments[len(segments)-1].pipedToNext = true
		}
	}

	startTok := func(pos int, quoted bool) {
		if !inToken {
			inToken = true
			tokStart = pos
			tokDepth = parenDepth
		}
		if quoted {
			tokQuoted = true
		}
	}

	writeBothByte := func(c byte) {
		tokBuf.WriteByte(c)
		posixBuf.WriteByte(c)
	}

	writeBothString := func(s string) {
		tokBuf.WriteString(s)
		posixBuf.WriteString(s)
	}

	for i := 0; i < len(cmd); i++ {
		b := cmd[i]

		if inSingle {
			if b == '\'' {
				inSingle = false
			} else {
				writeBothByte(b)
			}
			continue
		}

		if inDouble {
			if b == '"' {
				inDouble = false
				continue
			}
			if b == '\\' {
				if i+1 < len(cmd) && cmd[i+1] == '\n' {
					i++
					continue
				}
				if i+2 < len(cmd) && cmd[i+1] == '\r' && cmd[i+2] == '\n' {
					i += 2
					continue
				}
				if i+1 < len(cmd) {
					next := cmd[i+1]
					if next == '"' || next == '\\' || next == '$' || next == '`' {
						writeBothByte(next)
						i++
						continue
					}
				}
			}
			if b == '`' {
				subCmd, closeIdx, _ := scanBacktickCommandSub(cmd, i, true)
				if strings.TrimSpace(subCmd) != "" {
					curSubCommands = append(curSubCommands, subCmd)
				}
				tokDynamic = true
				writeBothString(cmd[i : closeIdx+1])
				i = closeIdx
				continue
			}
			if b == '$' && i+1 < len(cmd) {
				if cmd[i+1] == '(' {
					subCmd, closeIdx, _ := scanDoubleQuotedCommandSub(cmd, i+1)
					if strings.TrimSpace(subCmd) != "" {
						curSubCommands = append(curSubCommands, subCmd)
					}
					tokDynamic = true
					writeBothString(cmd[i : closeIdx+1])
					i = closeIdx
					continue
				}
				if cmd[i+1] != '"' && cmd[i+1] != ' ' && cmd[i+1] != '\t' {
					tokDynamic = true
				}
			}
			writeBothByte(b)
			continue
		}

		// Outside quotes: handle POSIX line continuation and backslash escapes while preserving Windows paths.
		if b == '\\' {
			if i+1 < len(cmd) && cmd[i+1] == '\n' {
				i++
				continue
			}
			if i+2 < len(cmd) && cmd[i+1] == '\r' && cmd[i+2] == '\n' {
				i += 2
				continue
			}
			if i+1 < len(cmd) {
				next := cmd[i+1]
				if isShellEscapeTarget(next) {
					startTok(i, true)
					writeBothByte(next)
					i++
					continue
				}
				startTok(i, false)
				tokUnquotedEscape = true
				tokBuf.WriteByte('\\')
				tokBuf.WriteByte(next)
				posixBuf.WriteByte(next)
				i++
				continue
			}
		}

		if b == '#' && !inToken {
			for i+1 < len(cmd) && cmd[i+1] != '\n' {
				i++
			}
			continue
		}

		if b == '$' && i+1 < len(cmd) && cmd[i+1] == '\'' {
			decoded, closeIdx := scanAnsiCSingleQuote(cmd, i)
			startTok(i, true)
			writeBothString(decoded)
			i = closeIdx
			continue
		}

		if b == '$' && i+1 < len(cmd) && cmd[i+1] == '(' {
			startTok(i, false)
			subCmd, closeIdx, _ := scanDoubleQuotedCommandSub(cmd, i+1)
			if strings.TrimSpace(subCmd) != "" {
				curSubCommands = append(curSubCommands, subCmd)
			}
			tokDynamic = true
			writeBothString(cmd[i : closeIdx+1])
			i = closeIdx
			continue
		}

		if b == '<' && i+1 < len(cmd) && cmd[i+1] == '<' {
			if i+2 < len(cmd) && cmd[i+2] == '<' {
				if inToken && isAllASCIIDigits(tokBuf.String()) {
					resetToken()
				} else {
					flushToken(i)
				}
				expectHereStringWord = true
				i += 2
				continue
			}
			if inToken {
				if isAllASCIIDigits(tokBuf.String()) {
					resetToken()
				} else {
					flushToken(i)
				}
			}
			expectHereStringWord = false
			j := i + 2
			stripTabs := false
			if j < len(cmd) && cmd[j] == '-' {
				stripTabs = true
				j++
			}
			if delim, nextIdx, ok := readHeredocDelimiter(cmd, j); ok {
				lineHeredocs = append(lineHeredocs, pendingHeredoc{
					delimiter: delim,
					stripTabs: stripTabs,
				})
				i = nextIdx - 1
				continue
			}
		}

		if b == '{' && isBraceOpenerAt(cmd, i, inToken, curTokens) {
			braceDepth++
			continue
		}

		if b == '}' && isBraceCloserAt(cmd, i, inToken, braceDepth, curTokens) {
			braceDepth--
			continue
		}

		if b == '(' && !inToken && i+1 < len(cmd) && cmd[i+1] == '(' && !caseTracker.inPatternAt(parenDepth) {
			if closeIdx, subCmds, ok := scanArithmeticParens(cmd, i); ok {
				curSubCommands = append(curSubCommands, subCmds...)
				startTok(i, false)
				writeBothString("((arith))")
				flushToken(closeIdx + 1)
				i = closeIdx
				continue
			}
		}

		switch b {
		case '\'':
			startTok(i, true)
			inSingle = true
		case '"':
			startTok(i, true)
			inDouble = true
		case '`':
			startTok(i, false)
			subCmd, closeIdx, _ := scanBacktickCommandSub(cmd, i, false)
			if strings.TrimSpace(subCmd) != "" {
				curSubCommands = append(curSubCommands, subCmd)
			}
			tokDynamic = true
			writeBothString(cmd[i : closeIdx+1])
			i = closeIdx
		case ' ', '\t', '\r':
			flushToken(i)
		case ';':
			flushSegment(i, false)
			if i+1 < len(cmd) && cmd[i+1] == ';' {
				i++
				if i+1 < len(cmd) && cmd[i+1] == '&' {
					i++
				}
				caseTracker.onClauseTerminator(parenDepth)
			} else if i+1 < len(cmd) && cmd[i+1] == '&' {
				i++
				caseTracker.onClauseTerminator(parenDepth)
			}
		case '\n':
			flushSegment(i, false)
			if len(lineHeredocs) > 0 {
				lineHasShell := false
				lastShellSegIdx := -1
				for segIdx := lineStartSegIdx; segIdx < len(segments); segIdx++ {
					if segmentHasShellInterpreter(segments[segIdx]) {
						lineHasShell = true
						lastShellSegIdx = segIdx
					}
				}
				pos := i + 1
				for _, hd := range lineHeredocs {
					var bodyBuf strings.Builder
					for pos < len(cmd) {
						lineEnd := strings.IndexByte(cmd[pos:], '\n')
						var rawLine string
						var nextPos int
						if lineEnd < 0 {
							rawLine = cmd[pos:]
							nextPos = len(cmd)
						} else {
							rawLine = cmd[pos : pos+lineEnd]
							nextPos = pos + lineEnd + 1
						}
						cmpLine := strings.TrimSuffix(rawLine, "\r")
						if hd.stripTabs {
							cmpLine = strings.TrimLeft(cmpLine, "\t")
						}
						pos = nextPos
						if cmpLine == hd.delimiter {
							break
						}
						bodyBuf.WriteString(rawLine)
						bodyBuf.WriteByte('\n')
					}
					if lineHasShell && lastShellSegIdx >= 0 && strings.TrimSpace(bodyBuf.String()) != "" {
						segments[lastShellSegIdx].heredocScripts = append(segments[lastShellSegIdx].heredocScripts, bodyBuf.String())
					}
				}
				lineHeredocs = nil
				i = pos - 1
			}
			lineStartSegIdx = len(segments)
		case '&':
			flushSegment(i, false)
			if i+1 < len(cmd) && cmd[i+1] == '&' {
				i++
			}
		case '|':
			if (i+1 >= len(cmd) || cmd[i+1] != '|') && caseTracker.inPatternAt(parenDepth) {
				flushToken(i)
				continue
			}
			isOr := i+1 < len(cmd) && cmd[i+1] == '|'
			flushSegment(i, !isOr)
			if isOr {
				i++
			}
		case '(':
			if f := caseTracker.top(); f != nil && f.parenDepth == parenDepth && f.phase == caseExpectIn && inToken && !tokQuoted && tokBuf.String() == "in" {
				flushToken(i)
			}
			if f := caseTracker.top(); f != nil && f.parenDepth == parenDepth && (f.phase == caseInPattern || (f.phase == caseExpectPattern && inToken)) {
				caseTracker.onOpenParen(inToken, parenDepth)
				startTok(i, false)
				writeBothByte(b)
				continue
			}
			flushToken(i)
			if caseTracker.onOpenParen(inToken, parenDepth) {
				continue
			}
			flushSegment(i, false)
			segments = append(segments, shellSegment{kind: segSubshellEnter})
			parenDepth++
		case ')':
			if f := caseTracker.top(); f != nil && f.parenDepth == parenDepth && f.phase == caseInPattern && f.patternParenDepth > 0 {
				caseTracker.onCloseParen(parenDepth)
				startTok(i, false)
				writeBothByte(b)
				continue
			}
			flushToken(i)
			if caseTracker.onCloseParen(parenDepth) {
				flushSegment(i, false)
				continue
			}
			flushSegment(i, false)
			segments = append(segments, shellSegment{kind: segSubshellExit})
			if parenDepth > 0 {
				parenDepth--
			}
		default:
			atValStart := !inToken || strings.HasSuffix(tokBuf.String(), "=")
			startTok(i, false)
			if b == '*' || b == '?' {
				tokDynamic = true
			} else if b == '~' && atValStart {
				tokDynamic = true
			} else if b == '$' && i+1 < len(cmd) && cmd[i+1] != ' ' && cmd[i+1] != '\t' && cmd[i+1] != ';' {
				tokDynamic = true
			}
			writeBothByte(b)
		}
	}

	flushSegment(len(cmd), false)

	for idx := range segments {
		if len(segments[idx].hereStrings) == 0 {
			continue
		}
		if segmentHasShellInterpreter(segments[idx]) {
			segments[idx].heredocScripts = append(segments[idx].heredocScripts, segments[idx].hereStrings...)
			continue
		}
		// Handle subshell-wrapped shell here-strings: `(bash) <<< "..."`
		if idx > 0 && segments[idx-1].kind == segSubshellExit {
			if enterIdx, ok := findSubshellGroupForExit(segments, idx-1); ok {
				attached := false
				for j := enterIdx + 1; j < idx-1; j++ {
					if segmentHasShellInterpreter(segments[j]) {
						segments[j].heredocScripts = append(segments[j].heredocScripts, segments[idx].hereStrings...)
						attached = true
					}
				}
				if attached {
					continue
				}
			}
		}
		// Walk downstream pipeline stages, including subshell-wrapped interpreters like `cat <<< "..." | (bash)`.
		k := idx
		for {
			nextIdx := -1
			if segments[k].pipedToNext {
				nextIdx = k + 1
			} else {
				for j := k + 1; j < len(segments); j++ {
					if segments[j].kind == segSubshellExit {
						if segments[j].pipedToNext {
							nextIdx = j + 1
						}
						break
					}
					if segments[j].kind == segCommand || segments[j].kind == segSubshellEnter {
						break
					}
				}
			}
			if nextIdx < 0 || nextIdx >= len(segments) {
				break
			}
			if segments[nextIdx].kind == segSubshellEnter {
				exitIdx, ok := findSubshellGroupForEnter(segments, nextIdx)
				if !ok {
					break
				}
				attached := false
				for j := nextIdx + 1; j < exitIdx; j++ {
					if segmentHasShellInterpreter(segments[j]) {
						segments[j].heredocScripts = append(segments[j].heredocScripts, segments[idx].hereStrings...)
						attached = true
					}
				}
				if attached {
					break
				}
				k = exitIdx
				continue
			}
			if segmentHasShellInterpreter(segments[nextIdx]) {
				segments[nextIdx].heredocScripts = append(segments[nextIdx].heredocScripts, segments[idx].hereStrings...)
				break
			}
			k = nextIdx
		}
	}

	return segments
}

func findSubshellGroupForExit(segments []shellSegment, exitIdx int) (int, bool) {
	if exitIdx < 0 || exitIdx >= len(segments) || segments[exitIdx].kind != segSubshellExit {
		return -1, false
	}
	depth := 0
	for j := exitIdx; j >= 0; j-- {
		switch segments[j].kind {
		case segSubshellExit:
			depth++
		case segSubshellEnter:
			depth--
			if depth == 0 {
				return j, true
			}
		}
	}
	return -1, false
}

func findSubshellGroupForEnter(segments []shellSegment, enterIdx int) (int, bool) {
	if enterIdx < 0 || enterIdx >= len(segments) || segments[enterIdx].kind != segSubshellEnter {
		return -1, false
	}
	depth := 0
	for j := enterIdx; j < len(segments); j++ {
		switch segments[j].kind {
		case segSubshellEnter:
			depth++
		case segSubshellExit:
			depth--
			if depth == 0 {
				return j, true
			}
		}
	}
	return -1, false
}

func scanAnsiCSingleQuote(cmd string, dollarIdx int) (string, int) {
	var sb strings.Builder
	for j := dollarIdx + 2; j < len(cmd); j++ {
		c := cmd[j]
		if c == '\'' {
			return sb.String(), j
		}
		if c == '\\' && j+1 < len(cmd) {
			next := cmd[j+1]
			switch next {
			case 'n':
				sb.WriteByte('\n')
			case 'r':
				sb.WriteByte('\r')
			case 't':
				sb.WriteByte('\t')
			case 'a':
				sb.WriteByte('\a')
			case 'b':
				sb.WriteByte('\b')
			case 'f':
				sb.WriteByte('\f')
			case 'v':
				sb.WriteByte('\v')
			case '\\', '\'', '"':
				sb.WriteByte(next)
			default:
				sb.WriteByte(next)
			}
			j++
			continue
		}
		sb.WriteByte(c)
	}
	return sb.String(), len(cmd) - 1
}

func scanArithmeticParens(cmd string, openIdx int) (closeIdx int, subCmds []string, ok bool) {
	innerDepth := 0
	inS := false
	inD := false
	for j := openIdx + 2; j < len(cmd); j++ {
		c := cmd[j]
		if inS {
			if c == '\'' {
				inS = false
			}
			continue
		}
		if inD {
			if c == '\\' && j+1 < len(cmd) {
				j++
				continue
			}
			if c == '"' {
				inD = false
				continue
			}
			if c == '`' {
				subCmd, closeTick, _ := scanBacktickCommandSub(cmd, j, true)
				if strings.TrimSpace(subCmd) != "" {
					subCmds = append(subCmds, subCmd)
				}
				j = closeTick
				continue
			}
			if c == '$' && j+1 < len(cmd) && cmd[j+1] == '(' {
				subCmd, closeSub, _ := scanDoubleQuotedCommandSub(cmd, j+1)
				if strings.TrimSpace(subCmd) != "" {
					subCmds = append(subCmds, subCmd)
				}
				j = closeSub
				continue
			}
			continue
		}
		if c == '\\' && j+1 < len(cmd) {
			j++
			continue
		}
		if c == '$' && j+1 < len(cmd) && cmd[j+1] == '(' {
			subCmd, closeSub, _ := scanDoubleQuotedCommandSub(cmd, j+1)
			if strings.TrimSpace(subCmd) != "" {
				subCmds = append(subCmds, subCmd)
			}
			j = closeSub
			continue
		}
		switch c {
		case '\'':
			inS = true
		case '"':
			inD = true
		case '`':
			subCmd, closeTick, _ := scanBacktickCommandSub(cmd, j, false)
			if strings.TrimSpace(subCmd) != "" {
				subCmds = append(subCmds, subCmd)
			}
			j = closeTick
		case '(':
			innerDepth++
		case ')':
			if innerDepth > 0 {
				innerDepth--
				continue
			}
			if j+1 < len(cmd) && cmd[j+1] == ')' {
				return j + 1, subCmds, true
			}
			return 0, nil, false
		}
	}
	return 0, nil, false
}

func isBraceOpenerAt(cmd string, pos int, inToken bool, curTokens []shellToken) bool {
	if inToken || pos+1 >= len(cmd) {
		return false
	}
	next := cmd[pos+1]
	if next != ' ' && next != '\t' && next != '\r' && next != '\n' {
		return false
	}
	for _, tok := range curTokens {
		if tok.quoted {
			return false
		}
		switch tok.text {
		case "if", "then", "elif", "else", "for", "select", "while", "until", "do", "!":
		default:
			return false
		}
	}
	return true
}

func isBraceCloserAt(cmd string, pos int, inToken bool, braceDepth int, curTokens []shellToken) bool {
	if braceDepth <= 0 || inToken || len(curTokens) > 0 {
		return false
	}
	if pos+1 >= len(cmd) {
		return true
	}
	switch cmd[pos+1] {
	case ' ', '\t', '\r', '\n', ';', '&', '|', ')', '}', '<', '>':
		return true
	default:
		return false
	}
}

func isAllASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func readHeredocDelimiter(cmd string, start int) (string, int, bool) {
	j := start
	for j < len(cmd) && (cmd[j] == ' ' || cmd[j] == '\t') {
		j++
	}
	if j >= len(cmd) {
		return "", start, false
	}
	var sb strings.Builder
	hasToken := false
	inS := false
	inD := false
	for j < len(cmd) {
		c := cmd[j]
		if inS {
			if c == '\'' {
				inS = false
			} else {
				sb.WriteByte(c)
			}
			j++
			continue
		}
		if inD {
			if c == '"' {
				inD = false
				j++
				continue
			}
			if c == '\\' && j+1 < len(cmd) {
				next := cmd[j+1]
				if next == '"' || next == '\\' || next == '$' || next == '`' {
					sb.WriteByte(next)
					j += 2
					continue
				}
			}
			sb.WriteByte(c)
			j++
			continue
		}
		if c == '\\' && j+1 < len(cmd) {
			hasToken = true
			sb.WriteByte(cmd[j+1])
			j += 2
			continue
		}
		switch c {
		case '\'':
			hasToken = true
			inS = true
			j++
		case '"':
			hasToken = true
			inD = true
			j++
		case ' ', '\t', '\r', '\n', ';', '&', '|', '(', ')', '<', '>':
			if !hasToken {
				return "", start, false
			}
			return sb.String(), j, true
		default:
			hasToken = true
			sb.WriteByte(c)
			j++
		}
	}
	if !hasToken {
		return "", start, false
	}
	return sb.String(), j, true
}

func segmentHasShellInterpreter(seg shellSegment) bool {
	return segmentHasShellInterpreterDepth(seg, 0)
}

func segmentHasShellInterpreterDepth(seg shellSegment, depth int) bool {
	if seg.kind != segCommand || depth > maxShellAnalyzeDepth {
		return false
	}
	tokens := seg.tokens
	i := 0
	for i < len(tokens) {
		tok := tokens[i]
		if !tok.quoted {
			switch tok.text {
			case "if", "then", "elif", "else", "fi", "for", "select", "while", "until", "do", "done", "case", "esac", "!":
				i++
				continue
			}
		}
		break
	}
	wrapped := skipSegmentWrappers(tokens[i:], "", false, "", "")
	if wrapped.envSplitScript != "" {
		splitCmd := wrapped.envSplitScript
		if strings.HasPrefix(strings.TrimLeft(splitCmd, " \t"), "-") {
			splitCmd = "env " + splitCmd
		}
		for _, subSeg := range splitShellSegments(splitCmd) {
			if segmentHasShellInterpreterDepth(subSeg, depth+1) {
				return true
			}
		}
		return false
	}
	idx := i + wrapped.nextIdx
	if idx >= len(tokens) {
		return false
	}
	exe, _ := normalizeCommandToken(tokens[idx])
	return isShellInterpreter(exe)
}

func scanBacktickCommandSub(cmd string, openTickIdx int, inDouble bool) (inner string, closeTickIdx int, ok bool) {
	var sb strings.Builder
	for j := openTickIdx + 1; j < len(cmd); {
		c := cmd[j]
		if c == '\\' && j+1 < len(cmd) {
			next := cmd[j+1]
			if next == '`' || next == '\\' || next == '$' || (inDouble && next == '"') {
				sb.WriteByte(next)
				j += 2
				continue
			}
		}
		if c == '`' {
			return sb.String(), j, true
		}
		sb.WriteByte(c)
		j++
	}
	return sb.String(), len(cmd) - 1, false
}

func scanDoubleQuotedCommandSub(cmd string, openParenIdx int) (inner string, closeParenIdx int, ok bool) {
	return scanDoubleQuotedCommandSubWithDepth(cmd, openParenIdx, 0)
}

func scanDoubleQuotedCommandSubWithDepth(cmd string, openParenIdx int, nestDepth int) (inner string, closeParenIdx int, ok bool) {
	depth := 1
	inS := false
	inD := false
	var tokBuf strings.Builder
	inToken := false
	tokQuoted := false
	atCmdPos := true
	var caseTracker shellCaseTracker

	startTok := func(quoted bool) {
		if !inToken {
			inToken = true
		}
		if quoted {
			tokQuoted = true
		}
	}

	flushTok := func() {
		if !inToken {
			return
		}
		text := tokBuf.String()
		caseTracker.onToken(text, tokQuoted, atCmdPos, depth)
		if atCmdPos && !tokQuoted {
			switch text {
			case "if", "then", "elif", "else", "while", "until", "do", "!":
				// Remain at command position for following command.
			default:
				atCmdPos = false
			}
		} else {
			atCmdPos = false
		}
		tokBuf.Reset()
		inToken = false
		tokQuoted = false
	}

	for j := openParenIdx + 1; j < len(cmd); j++ {
		c := cmd[j]
		if inS {
			if c == '\'' {
				inS = false
			} else {
				tokBuf.WriteByte(c)
			}
			continue
		}
		if inD {
			if c == '\\' {
				if j+1 < len(cmd) && cmd[j+1] == '\n' {
					j++
					continue
				}
				if j+2 < len(cmd) && cmd[j+1] == '\r' && cmd[j+2] == '\n' {
					j += 2
					continue
				}
				if j+1 < len(cmd) {
					tokBuf.WriteByte(cmd[j+1])
					j++
					continue
				}
			}
			if c == '"' {
				inD = false
				continue
			}
			if c == '`' {
				_, closeTick, _ := scanBacktickCommandSub(cmd, j, true)
				tokBuf.WriteString(cmd[j : closeTick+1])
				j = closeTick
				continue
			}
			if c == '$' && j+1 < len(cmd) && cmd[j+1] == '(' && nestDepth < 64 {
				_, closeSub, _ := scanDoubleQuotedCommandSubWithDepth(cmd, j+1, nestDepth+1)
				tokBuf.WriteString(cmd[j : closeSub+1])
				j = closeSub
				continue
			}
			tokBuf.WriteByte(c)
			continue
		}
		if c == '\\' {
			if j+1 < len(cmd) && cmd[j+1] == '\n' {
				j++
				continue
			}
			if j+2 < len(cmd) && cmd[j+1] == '\r' && cmd[j+2] == '\n' {
				j += 2
				continue
			}
			if j+1 < len(cmd) {
				startTok(isShellEscapeTarget(cmd[j+1]))
				tokBuf.WriteByte(cmd[j+1])
				j++
				continue
			}
		}
		if c == '#' && !inToken {
			for j+1 < len(cmd) && cmd[j+1] != '\n' {
				j++
			}
			continue
		}
		if c == '$' && j+1 < len(cmd) && cmd[j+1] == '(' && nestDepth < 64 {
			startTok(false)
			_, closeSub, _ := scanDoubleQuotedCommandSubWithDepth(cmd, j+1, nestDepth+1)
			tokBuf.WriteString(cmd[j : closeSub+1])
			j = closeSub
			continue
		}
		if c == '{' && !inToken && atCmdPos && j+1 < len(cmd) {
			next := cmd[j+1]
			if next == ' ' || next == '\t' || next == '\r' || next == '\n' {
				continue
			}
		}
		if c == '}' && !inToken && atCmdPos {
			if j+1 >= len(cmd) || strings.ContainsRune(" \t\r\n;|&)}", rune(cmd[j+1])) {
				continue
			}
		}
		switch c {
		case '\'':
			startTok(true)
			inS = true
		case '"':
			startTok(true)
			inD = true
		case '`':
			startTok(false)
			_, closeTick, _ := scanBacktickCommandSub(cmd, j, false)
			tokBuf.WriteString(cmd[j : closeTick+1])
			j = closeTick
		case ' ', '\t', '\r':
			flushTok()
		case '\n':
			flushTok()
			atCmdPos = true
		case ';':
			flushTok()
			if j+1 < len(cmd) && cmd[j+1] == ';' {
				j++
				if j+1 < len(cmd) && cmd[j+1] == '&' {
					j++
				}
				caseTracker.onClauseTerminator(depth)
				atCmdPos = false
			} else if j+1 < len(cmd) && cmd[j+1] == '&' {
				j++
				caseTracker.onClauseTerminator(depth)
				atCmdPos = false
			} else {
				atCmdPos = true
			}
		case '&':
			flushTok()
			if j+1 < len(cmd) && cmd[j+1] == '&' {
				j++
			}
			atCmdPos = true
		case '|':
			if (j+1 >= len(cmd) || cmd[j+1] != '|') && caseTracker.inPatternAt(depth) {
				flushTok()
				atCmdPos = false
				continue
			}
			flushTok()
			if j+1 < len(cmd) && cmd[j+1] == '|' {
				j++
			}
			atCmdPos = true
		case '(':
			if f := caseTracker.top(); f != nil && f.parenDepth == depth && f.phase == caseExpectIn && inToken && !tokQuoted && tokBuf.String() == "in" {
				flushTok()
			}
			if f := caseTracker.top(); f != nil && f.parenDepth == depth && (f.phase == caseInPattern || (f.phase == caseExpectPattern && inToken)) {
				caseTracker.onOpenParen(inToken, depth)
				startTok(false)
				tokBuf.WriteByte(c)
				continue
			}
			flushTok()
			if caseTracker.onOpenParen(inToken, depth) {
				atCmdPos = false
				continue
			}
			depth++
			atCmdPos = true
		case ')':
			if f := caseTracker.top(); f != nil && f.parenDepth == depth && f.phase == caseInPattern && f.patternParenDepth > 0 {
				caseTracker.onCloseParen(depth)
				startTok(false)
				tokBuf.WriteByte(c)
				continue
			}
			flushTok()
			if caseTracker.onCloseParen(depth) {
				atCmdPos = true
				continue
			}
			depth--
			if depth == 0 {
				return cmd[openParenIdx+1 : j], j, true
			}
			atCmdPos = false
		default:
			startTok(false)
			tokBuf.WriteByte(c)
		}
	}
	return cmd[openParenIdx+1:], len(cmd) - 1, false
}

func isShellEscapeTarget(b byte) bool {
	switch b {
	case ' ', '\t', '\'', '"', '\\', ';', '&', '|', '(', ')', '$', '`':
		return true
	default:
		return false
	}
}

func isEnvAssign(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	name := tok[:eq]
	for i := 0; i < len(name); i++ {
		c := name[i]
		isLetter := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLetter {
			return false
		}
		if !isLetter && !isDigit {
			return false
		}
	}
	return true
}

func normalizeExecutableBase(tok string) string {
	s := strings.ReplaceAll(strings.TrimSpace(tok), `\`, "/")
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 {
		s = s[idx+1:]
	}
	s = strings.ToLower(s)
	return strings.TrimSuffix(s, ".exe")
}

func isShellInterpreter(base string) bool {
	switch base {
	case "sh", "bash", "zsh", "dash", "ash", "ksh", "pwsh", "powershell", "cmd":
		return true
	default:
		return false
	}
}
