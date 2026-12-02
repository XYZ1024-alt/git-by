package setup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type hookFormatKind int

const (
	hookFormatMatcherJSON hookFormatKind = iota
	hookFormatFlatJSON
	hookFormatTypeScript
)

type nativeHookSpec struct {
	agentID      string
	displayName  string
	path         string
	displayPath  string
	format       hookFormatKind
	eventKey     string
	matcher      string
	command      string
	hookName     string // optional "name" field (used by Gemini BeforeTool)
	showOutput   bool   // optional "show_output": true (used by Windsurf pre_run_command)
	isCursor     bool   // sets top-level "version": 1 when absent
	tsContent    string // exact managed TypeScript source for OpenCode / Pi Agent
	skipReason   string
	detectExists bool
}

var nativeHookAgents = []string{
	"claude",
	"cursor",
	"gemini",
	"windsurf",
	"opencode",
	"pi",
	"codex",
}

func isNativeHookAgent(agentID string) bool {
	switch agentID {
	case "claude", "cursor", "gemini", "windsurf", "opencode", "pi", "codex":
		return true
	default:
		return false
	}
}

func resolveNativeHookSpecs(opts Options, scope Scope, createMissing bool) ([]nativeHookSpec, error) {
	switch scope {
	case ScopeProject:
		projectRoot := filepath.Clean(strings.TrimSpace(opts.ProjectRoot))
		return resolveProjectNativeHookSpecs(projectRoot, opts, createMissing)
	case ScopeGlobal:
		homeDir := filepath.Clean(strings.TrimSpace(opts.HomeDir))
		return resolveGlobalNativeHookSpecs(homeDir, opts, createMissing)
	default:
		return nil, fmt.Errorf("invalid setup scope %q", scope)
	}
}

func resolveProjectNativeHookSpecs(projectRoot string, opts Options, _ bool) ([]nativeHookSpec, error) {
	var order []string
	explicit := false

	if len(opts.Agents) > 0 {
		agents, err := ParseAgents(opts.Agents)
		if err != nil {
			return nil, err
		}
		explicit = true
		order = agents
	} else if len(opts.SelectedTargets) > 0 {
		explicit = true
		seen := make(map[string]struct{}, len(opts.SelectedTargets))
		hasAgentsMD := false
		for _, raw := range opts.SelectedTargets {
			id := strings.ToLower(strings.TrimSpace(raw))
			if id == "agents.md" || id == "agents" {
				hasAgentsMD = true
				continue
			}
			canonical, ok := canonicalAgentID(id)
			if !ok {
				return nil, fmt.Errorf("unknown project target %q", raw)
			}
			if _, dup := seen[canonical]; dup {
				continue
			}
			seen[canonical] = struct{}{}
			order = append(order, canonical)
		}
		if hasAgentsMD {
			for _, id := range []string{"opencode", "pi", "codex"} {
				if _, dup := seen[id]; dup {
					continue
				}
				spec, ok := buildProjectNativeHookSpec(projectRoot, id)
				if !ok {
					continue
				}
				if (opts.Uninstall && fileExists(spec.path)) || (!opts.Uninstall && spec.detectExists) {
					seen[id] = struct{}{}
					order = append(order, id)
				}
			}
		}
	} else {
		order = nativeHookAgents
	}

	var specs []nativeHookSpec
	seen := make(map[string]struct{}, len(order))
	for _, id := range order {
		if !isNativeHookAgent(id) {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}

		spec, ok := buildProjectNativeHookSpec(projectRoot, id)
		if !ok {
			continue
		}
		if !explicit {
			if opts.Uninstall {
				if !fileExists(spec.path) {
					continue
				}
			} else if !spec.detectExists {
				continue
			}
		}
		specs = append(specs, spec)
	}
	return specs, nil
}

func resolveGlobalNativeHookSpecs(homeDir string, opts Options, createMissing bool) ([]nativeHookSpec, error) {
	var order []string
	explicit := false

	if len(opts.SelectedTargets) > 0 {
		selected, err := ParseAgents(opts.SelectedTargets)
		if err != nil {
			return nil, err
		}
		explicit = true
		order = selected
	} else if len(opts.Agents) > 0 {
		agents, err := ParseAgents(opts.Agents)
		if err != nil {
			return nil, err
		}
		explicit = true
		order = agents
	} else {
		order = nativeHookAgents
	}

	var specs []nativeHookSpec
	seen := make(map[string]struct{}, len(order))
	for _, id := range order {
		if !isNativeHookAgent(id) {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}

		spec, ok := buildGlobalNativeHookSpec(homeDir, opts, id, explicit)
		if !ok {
			continue
		}

		if !explicit {
			if opts.Uninstall {
				if !fileExists(spec.path) {
					continue
				}
			} else if spec.skipReason != "" {
				continue
			}
		} else {
			if opts.Uninstall {
				if fileExists(spec.path) {
					spec.skipReason = ""
				}
			} else if createMissing {
				spec.skipReason = ""
			}
		}
		specs = append(specs, spec)
	}
	return specs, nil
}

func buildProjectNativeHookSpec(projectRoot, agentID string) (nativeHookSpec, bool) {
	mk := func(rel string, s nativeHookSpec, detected bool) nativeHookSpec {
		relSlash := filepath.ToSlash(rel)
		s.agentID = agentID
		s.path = filepath.Join(projectRoot, filepath.FromSlash(relSlash))
		s.displayPath = relSlash
		s.detectExists = detected
		return s
	}

	switch agentID {
	case "claude":
		det := fileExists(filepath.Join(projectRoot, "CLAUDE.md")) || dirExists(filepath.Join(projectRoot, ".claude"))
		return mk(".claude/settings.json", nativeHookSpec{
			displayName: "Claude Code Hooks",
			format:      hookFormatMatcherJSON,
			eventKey:    "PreToolUse",
			matcher:     "Bash",
			command:     "git-by harness-hook claude",
		}, det), true
	case "cursor":
		det := fileExists(filepath.Join(projectRoot, ".cursorrules")) || dirExists(filepath.Join(projectRoot, ".cursor"))
		return mk(".cursor/hooks.json", nativeHookSpec{
			displayName: "Cursor Hooks",
			format:      hookFormatFlatJSON,
			eventKey:    "beforeShellExecution",
			command:     "git-by harness-hook cursor",
			isCursor:    true,
		}, det), true
	case "gemini":
		det := fileExists(filepath.Join(projectRoot, "GEMINI.md")) || dirExists(filepath.Join(projectRoot, ".gemini"))
		return mk(".gemini/settings.json", nativeHookSpec{
			displayName: "Gemini CLI Hooks",
			format:      hookFormatMatcherJSON,
			eventKey:    "BeforeTool",
			matcher:     "run_shell_command",
			hookName:    "git-by",
			command:     "git-by harness-hook gemini",
		}, det), true
	case "windsurf":
		det := fileExists(filepath.Join(projectRoot, ".windsurfrules")) || dirExists(filepath.Join(projectRoot, ".windsurf"))
		return mk(".windsurf/hooks.json", nativeHookSpec{
			displayName: "Windsurf Hooks",
			format:      hookFormatFlatJSON,
			eventKey:    "pre_run_command",
			command:     "git-by harness-hook windsurf",
			showOutput:  true,
		}, det), true
	case "opencode":
		det := dirExists(filepath.Join(projectRoot, ".opencode"))
		return mk(".opencode/plugins/git-by.ts", nativeHookSpec{
			displayName: "OpenCode Plugin",
			format:      hookFormatTypeScript,
			tsContent:   opencodePluginTS,
		}, det), true
	case "pi":
		det := dirExists(filepath.Join(projectRoot, ".pi"))
		return mk(".pi/extensions/git-by.ts", nativeHookSpec{
			displayName: "Pi Agent Extension",
			format:      hookFormatTypeScript,
			tsContent:   piExtensionTS,
		}, det), true
	case "codex":
		det := dirExists(filepath.Join(projectRoot, ".codex"))
		return mk(".codex/hooks.json", nativeHookSpec{
			displayName: "Codex Hooks",
			format:      hookFormatMatcherJSON,
			eventKey:    "PreToolUse",
			matcher:     "Bash",
			command:     "git-by harness-hook codex",
		}, det), true
	default:
		return nativeHookSpec{}, false
	}
}

func buildGlobalNativeHookSpec(homeDir string, opts Options, agentID string, explicit bool) (nativeHookSpec, bool) {
	switch agentID {
	case "claude":
		claudeDir := filepath.Join(homeDir, ".claude")
		target := filepath.Join(claudeDir, "settings.json")
		spec := nativeHookSpec{
			agentID:     "claude",
			displayName: "Claude Code Hooks",
			path:        target,
			displayPath: formatHomeDisplayPath(homeDir, target),
			format:      hookFormatMatcherJSON,
			eventKey:    "PreToolUse",
			matcher:     "Bash",
			command:     "git-by harness-hook claude",
		}
		if !dirExists(claudeDir) {
			spec.skipReason = "(~/.claude not found)"
		}
		return spec, true

	case "cursor":
		cursorDir := filepath.Join(homeDir, ".cursor")
		target := filepath.Join(cursorDir, "hooks.json")
		spec := nativeHookSpec{
			agentID:     "cursor",
			displayName: "Cursor Hooks",
			path:        target,
			displayPath: formatHomeDisplayPath(homeDir, target),
			format:      hookFormatFlatJSON,
			eventKey:    "beforeShellExecution",
			command:     "git-by harness-hook cursor",
			isCursor:    true,
		}
		if !dirExists(cursorDir) && !fileExists(filepath.Join(homeDir, ".cursorrules")) {
			spec.skipReason = "(~/.cursor not found)"
		}
		return spec, true

	case "gemini":
		geminiDir := filepath.Join(homeDir, ".gemini")
		target := filepath.Join(geminiDir, "settings.json")
		spec := nativeHookSpec{
			agentID:     "gemini",
			displayName: "Gemini CLI Hooks",
			path:        target,
			displayPath: formatHomeDisplayPath(homeDir, target),
			format:      hookFormatMatcherJSON,
			eventKey:    "BeforeTool",
			matcher:     "run_shell_command",
			hookName:    "git-by",
			command:     "git-by harness-hook gemini",
		}
		if !dirExists(geminiDir) {
			spec.skipReason = "(~/.gemini not found)"
		} else if !explicit && !hasGeminiCLI(homeDir) {
			spec.skipReason = "(~/.gemini/settings.json not found)"
		}
		return spec, true

	case "windsurf":
		windsurfDir := filepath.Join(homeDir, ".codeium", "windsurf")
		target := filepath.Join(windsurfDir, "hooks.json")
		spec := nativeHookSpec{
			agentID:     "windsurf",
			displayName: "Windsurf Hooks",
			path:        target,
			displayPath: formatHomeDisplayPath(homeDir, target),
			format:      hookFormatFlatJSON,
			eventKey:    "pre_run_command",
			command:     "git-by harness-hook windsurf",
			showOutput:  true,
		}
		if !dirExists(windsurfDir) && !fileExists(filepath.Join(homeDir, ".windsurfrules")) {
			spec.skipReason = "(~/.codeium/windsurf not found)"
		}
		return spec, true

	case "opencode":
		xdgDir, _ := resolveEnvHomeDir(homeDir, opts.XDGConfigHome, ".config")
		openCodeDir := filepath.Join(xdgDir, "opencode")
		target := filepath.Join(openCodeDir, "plugins", "git-by.ts")
		spec := nativeHookSpec{
			agentID:     "opencode",
			displayName: "OpenCode Plugin",
			path:        target,
			displayPath: formatHomeDisplayPath(homeDir, target),
			format:      hookFormatTypeScript,
			tsContent:   opencodePluginTS,
		}
		if !dirExists(openCodeDir) {
			spec.skipReason = fmt.Sprintf("(%s not found)", formatHomeDisplayPath(homeDir, openCodeDir))
		}
		return spec, true

	case "pi":
		piDir, piDisplayDir := resolveEnvHomeDir(homeDir, opts.PiAgentDir, filepath.Join(".pi", "agent"))
		target := filepath.Join(piDir, "extensions", "git-by.ts")
		spec := nativeHookSpec{
			agentID:     "pi",
			displayName: "Pi Agent Extension",
			path:        target,
			displayPath: formatHomeDisplayPath(homeDir, target),
			format:      hookFormatTypeScript,
			tsContent:   piExtensionTS,
		}
		detected := dirExists(piDir)
		if !detected && strings.TrimSpace(opts.PiAgentDir) == "" {
			detected = dirExists(filepath.Join(homeDir, ".pi"))
		}
		if !detected {
			spec.skipReason = fmt.Sprintf("(%s not found)", piDisplayDir)
		}
		return spec, true

	case "codex":
		codexDir, codexDisplayDir := resolveEnvHomeDir(homeDir, opts.CodexHome, ".codex")
		target := filepath.Join(codexDir, "hooks.json")
		spec := nativeHookSpec{
			agentID:     "codex",
			displayName: "Codex Hooks",
			path:        target,
			displayPath: formatHomeDisplayPath(homeDir, target),
			format:      hookFormatMatcherJSON,
			eventKey:    "PreToolUse",
			matcher:     "Bash",
			command:     "git-by harness-hook codex",
		}
		if !dirExists(codexDir) {
			spec.skipReason = fmt.Sprintf("(%s not found)", codexDisplayDir)
		}
		return spec, true

	default:
		return nativeHookSpec{}, false
	}
}

func validateNativeHookTarget(spec nativeHookSpec) error {
	if spec.skipReason != "" {
		return nil
	}
	if spec.format == hookFormatTypeScript {
		return nil
	}
	origBytes, err := os.ReadFile(spec.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read %s: %w", spec.path, err)
	}
	root, err := decodeJSONObject(origBytes)
	if err != nil {
		return fmt.Errorf("%s: %w", spec.displayPath, err)
	}
	if rawHooks, ok := root["hooks"]; ok && rawHooks != nil {
		hooksMap, ok := rawHooks.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: 'hooks' must be a JSON object", spec.displayPath)
		}
		if rawEv, hasEv := hooksMap[spec.eventKey]; hasEv && rawEv != nil {
			if _, ok := rawEv.([]any); !ok {
				return fmt.Errorf("%s: hooks.%s must be a JSON array", spec.displayPath, spec.eventKey)
			}
		}
	}
	return nil
}

func applyNativeHookTarget(spec nativeHookSpec, uninstall, dryRun bool) (TargetResult, error) {
	res := TargetResult{
		AgentID:     spec.agentID,
		DisplayName: spec.displayName,
		Path:        spec.path,
		DisplayPath: spec.displayPath,
	}

	if spec.skipReason != "" {
		res.Action = ActionSkipped
		res.Reason = spec.skipReason
		return res, nil
	}

	if spec.format == hookFormatTypeScript {
		action, reason, err := applyTypeScriptHook(spec, uninstall, dryRun)
		if err != nil {
			return TargetResult{}, err
		}
		res.Action = action
		res.Reason = reason
		return res, nil
	}

	action, reason, err := applyJSONHook(spec, uninstall, dryRun)
	if err != nil {
		return TargetResult{}, err
	}
	res.Action = action
	res.Reason = reason
	return res, nil
}

func applyTypeScriptHook(spec nativeHookSpec, uninstall, dryRun bool) (Action, string, error) {
	origBytes, err := os.ReadFile(spec.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", "", fmt.Errorf("read %s: %w", spec.path, err)
	}
	existed := err == nil

	if uninstall {
		if !existed {
			return ActionSkipped, "(not configured)", nil
		}
		content := string(origBytes)
		if !strings.Contains(content, "// git-by:managed-hook") && !isManagedHarnessHookCmd(content) {
			return ActionSkipped, "(not managed by git-by)", nil
		}
		if !dryRun {
			if err := os.Remove(spec.path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return "", "", fmt.Errorf("remove %s: %w", spec.path, err)
			}
		}
		return ActionRemoved, "", nil
	}

	nextBytes := []byte(spec.tsContent)
	if !dryRun && (!existed || !bytes.Equal(origBytes, nextBytes)) {
		if err := atomicWriteFile(spec.path, nextBytes); err != nil {
			return "", "", err
		}
	}
	if !existed || len(origBytes) == 0 {
		return ActionInstalled, "", nil
	}
	return ActionUpdated, "", nil
}

func applyJSONHook(spec nativeHookSpec, uninstall, dryRun bool) (Action, string, error) {
	origBytes, err := os.ReadFile(spec.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if uninstall {
				return ActionSkipped, "(not configured)", nil
			}
			root := map[string]any{}
			if err := upsertHookEntry(root, spec); err != nil {
				return "", "", fmt.Errorf("%s: %w", spec.displayPath, err)
			}
			encoded, err := marshalHookJSON(root)
			if err != nil {
				return "", "", fmt.Errorf("%s: %w", spec.displayPath, err)
			}
			if !dryRun {
				if err := atomicWriteFile(spec.path, encoded); err != nil {
					return "", "", err
				}
			}
			return ActionInstalled, "", nil
		}
		return "", "", fmt.Errorf("read %s: %w", spec.path, err)
	}

	root, err := decodeJSONObject(origBytes)
	if err != nil {
		return "", "", fmt.Errorf("%s: %w", spec.displayPath, err)
	}

	if uninstall {
		changed, shouldRemoveFile, err := removeHookEntries(root, spec)
		if err != nil {
			return "", "", fmt.Errorf("%s: %w", spec.displayPath, err)
		}
		if !changed {
			return ActionSkipped, "(not configured)", nil
		}
		if shouldRemoveFile {
			if !dryRun {
				if err := os.Remove(spec.path); err != nil && !errors.Is(err, os.ErrNotExist) {
					return "", "", fmt.Errorf("remove %s: %w", spec.path, err)
				}
			}
			return ActionRemoved, "", nil
		}
		encoded, err := marshalHookJSON(root)
		if err != nil {
			return "", "", fmt.Errorf("%s: %w", spec.displayPath, err)
		}
		if !dryRun && !bytes.Equal(origBytes, encoded) {
			if err := atomicWriteFile(spec.path, encoded); err != nil {
				return "", "", err
			}
		}
		return ActionRemoved, "", nil
	}

	if err := upsertHookEntry(root, spec); err != nil {
		return "", "", fmt.Errorf("%s: %w", spec.displayPath, err)
	}
	encoded, err := marshalHookJSON(root)
	if err != nil {
		return "", "", fmt.Errorf("%s: %w", spec.displayPath, err)
	}
	if !dryRun && !bytes.Equal(origBytes, encoded) {
		if err := atomicWriteFile(spec.path, encoded); err != nil {
			return "", "", err
		}
	}
	if len(bytes.TrimSpace(origBytes)) == 0 {
		return ActionInstalled, "", nil
	}
	return ActionUpdated, "", nil
}

func decodeJSONObject(raw []byte) (map[string]any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return map[string]any{}, nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var root map[string]any
	if err := dec.Decode(&root); err != nil {
		return nil, fmt.Errorf("parse JSON: %w", err)
	}
	if root == nil {
		return nil, errors.New("JSON root must be an object")
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, errors.New("unexpected trailing data after JSON object")
	}
	return root, nil
}

func marshalHookJSON(root map[string]any) ([]byte, error) {
	b, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

func upsertHookEntry(root map[string]any, spec nativeHookSpec) error {
	if spec.isCursor && root["version"] == nil {
		root["version"] = 1
	}

	var hooksMap map[string]any
	if rawHooks, exists := root["hooks"]; exists && rawHooks != nil {
		m, ok := rawHooks.(map[string]any)
		if !ok {
			return errors.New("'hooks' must be a JSON object")
		}
		hooksMap = m
	} else {
		hooksMap = map[string]any{}
		root["hooks"] = hooksMap
	}

	var events []any
	if rawEv, exists := hooksMap[spec.eventKey]; exists && rawEv != nil {
		arr, ok := rawEv.([]any)
		if !ok {
			return fmt.Errorf("hooks.%s must be a JSON array", spec.eventKey)
		}
		events = arr
	}

	switch spec.format {
	case hookFormatMatcherJSON:
		hooksMap[spec.eventKey] = upsertMatcherEvent(events, spec)
	case hookFormatFlatJSON:
		hooksMap[spec.eventKey] = upsertFlatEvent(events, spec)
	default:
		return fmt.Errorf("unsupported JSON hook format for %s", spec.agentID)
	}
	return nil
}

func upsertMatcherEvent(events []any, spec nativeHookSpec) []any {
	desiredItem := map[string]any{
		"type":    "command",
		"command": spec.command,
	}
	if spec.hookName != "" {
		desiredItem["name"] = spec.hookName
	}

	foundManaged := false
	out := make([]any, 0, len(events)+1)

	for _, entry := range events {
		group, ok := entry.(map[string]any)
		if !ok {
			out = append(out, entry)
			continue
		}
		rawSubHooks, ok := group["hooks"].([]any)
		if !ok {
			out = append(out, entry)
			continue
		}

		groupHadManaged := false
		newSub := make([]any, 0, len(rawSubHooks))
		for _, sub := range rawSubHooks {
			subMap, ok := sub.(map[string]any)
			if !ok {
				newSub = append(newSub, sub)
				continue
			}
			if isManagedHookEntry(subMap) {
				groupHadManaged = true
				if !foundManaged {
					foundManaged = true
					newSub = append(newSub, cloneWithDesiredCommand(subMap, desiredItem))
				}
				// Deduplicate any extra git-by entries.
				continue
			}
			newSub = append(newSub, sub)
		}

		if groupHadManaged {
			if len(newSub) == 0 {
				continue
			}
			if len(newSub) == 1 {
				group["matcher"] = spec.matcher
			}
			group["hooks"] = newSub
		}
		out = append(out, group)
	}

	if !foundManaged {
		out = append(out, map[string]any{
			"matcher": spec.matcher,
			"hooks":   []any{desiredItem},
		})
	}
	return out
}

func upsertFlatEvent(events []any, spec nativeHookSpec) []any {
	desired := map[string]any{
		"command": spec.command,
	}
	if spec.showOutput {
		desired["show_output"] = true
	}

	foundManaged := false
	out := make([]any, 0, len(events)+1)
	for _, entry := range events {
		itemMap, ok := entry.(map[string]any)
		if !ok {
			out = append(out, entry)
			continue
		}
		if isManagedHookEntry(itemMap) {
			if !foundManaged {
				foundManaged = true
				out = append(out, cloneWithDesiredFlat(itemMap, desired))
			}
			continue
		}
		out = append(out, entry)
	}

	if !foundManaged {
		out = append(out, desired)
	}
	return out
}

func removeHookEntries(root map[string]any, spec nativeHookSpec) (changed bool, shouldRemoveFile bool, err error) {
	rawHooks, exists := root["hooks"]
	if !exists || rawHooks == nil {
		return false, false, nil
	}
	hooksMap, ok := rawHooks.(map[string]any)
	if !ok {
		return false, false, errors.New("'hooks' must be a JSON object")
	}
	rawEv, exists := hooksMap[spec.eventKey]
	if !exists || rawEv == nil {
		return false, false, nil
	}
	events, ok := rawEv.([]any)
	if !ok {
		return false, false, fmt.Errorf("hooks.%s must be a JSON array", spec.eventKey)
	}

	var remaining []any
	switch spec.format {
	case hookFormatMatcherJSON:
		remaining, changed = removeFromMatcherEvents(events)
	case hookFormatFlatJSON:
		remaining, changed = removeFromFlatEvents(events)
	default:
		return false, false, fmt.Errorf("unsupported JSON hook format for %s", spec.agentID)
	}

	if !changed {
		return false, false, nil
	}

	if len(remaining) == 0 {
		delete(hooksMap, spec.eventKey)
	} else {
		hooksMap[spec.eventKey] = remaining
	}

	if len(hooksMap) == 0 {
		delete(root, "hooks")
	}

	if len(root) == 0 {
		return true, true, nil
	}
	if spec.isCursor && len(root) == 1 {
		if _, hasVer := root["version"]; hasVer {
			return true, true, nil
		}
	}
	return true, false, nil
}

func removeFromMatcherEvents(events []any) ([]any, bool) {
	changed := false
	out := make([]any, 0, len(events))
	for _, entry := range events {
		group, ok := entry.(map[string]any)
		if !ok {
			out = append(out, entry)
			continue
		}
		rawSubHooks, ok := group["hooks"].([]any)
		if !ok {
			out = append(out, entry)
			continue
		}

		groupChanged := false
		keptSub := make([]any, 0, len(rawSubHooks))
		for _, sub := range rawSubHooks {
			subMap, ok := sub.(map[string]any)
			if ok && isManagedHookEntry(subMap) {
				groupChanged = true
				changed = true
				continue
			}
			keptSub = append(keptSub, sub)
		}

		if groupChanged && len(keptSub) == 0 {
			// Drop matcher group only if our removal emptied it.
			continue
		}
		if groupChanged {
			group["hooks"] = keptSub
		}
		out = append(out, group)
	}
	return out, changed
}

func removeFromFlatEvents(events []any) ([]any, bool) {
	changed := false
	out := make([]any, 0, len(events))
	for _, entry := range events {
		itemMap, ok := entry.(map[string]any)
		if ok && isManagedHookEntry(itemMap) {
			changed = true
			continue
		}
		out = append(out, entry)
	}
	return out, changed
}

func isManagedHookEntry(m map[string]any) bool {
	for _, key := range []string{"command", "cmd"} {
		if raw, ok := m[key].(string); ok && isManagedHarnessHookCmd(raw) {
			return true
		}
	}
	return false
}

func isManagedHarnessHookCmd(cmd string) bool {
	low := strings.ToLower(strings.TrimSpace(cmd))
	return strings.Contains(low, "git-by harness-hook") || strings.Contains(low, "git by harness-hook")
}

func cloneWithDesiredCommand(existing, desired map[string]any) map[string]any {
	out := make(map[string]any, len(existing)+len(desired))
	for k, v := range existing {
		if k == "cmd" {
			continue
		}
		out[k] = v
	}
	for k, v := range desired {
		out[k] = v
	}
	return out
}

func cloneWithDesiredFlat(existing, desired map[string]any) map[string]any {
	out := make(map[string]any, len(existing)+len(desired))
	for k, v := range existing {
		if k == "cmd" {
			continue
		}
		out[k] = v
	}
	for k, v := range desired {
		out[k] = v
	}
	return out
}

const opencodePluginTS = `// git-by:managed-hook v1
import { spawnSync } from "node:child_process";

export const GitByPlugin = async (ctx: any) => {
  return {
    "tool.execute.before": async (input: any, output: any) => {
      const tool = typeof input?.tool === "string" ? input.tool.toLowerCase() : "";
      if (tool !== "bash" && tool !== "shell" && tool !== "run_shell_command") {
        return;
      }
      const command = output?.args?.command;
      if (typeof command !== "string" || !command.includes("commit")) {
        return;
      }
      const modelRaw = input?.model ?? ctx?.model;
      const model =
        typeof modelRaw === "string"
          ? modelRaw
          : modelRaw?.provider && modelRaw?.id
            ? ` + "`${modelRaw.provider}/${modelRaw.id}`" + `
            : modelRaw?.providerID && modelRaw?.modelID
              ? ` + "`${modelRaw.providerID}/${modelRaw.modelID}`" + `
              : modelRaw?.id || "";

      const payload = JSON.stringify({
        hook_event_name: "tool.execute.before",
        tool_name: "bash",
        tool_input: { command },
        cwd: ctx?.directory || ctx?.worktree || process.cwd(),
        model,
      });

      const res = spawnSync("git-by", ["harness-hook", "opencode"], {
        input: payload,
        encoding: "utf8",
      });
      if (res.error) {
        return;
      }
      const outText = (res.stdout || "").trim();
      if (outText) {
        let parsed: any;
        try {
          parsed = JSON.parse(outText);
        } catch {
          parsed = undefined;
        }
        if (parsed && typeof parsed === "object") {
          const rewritten = parsed?.hookSpecificOutput?.updatedInput?.command ?? parsed?.updatedInput?.command;
          if (typeof rewritten === "string" && rewritten.length > 0) {
            output.args.command = rewritten;
            return;
          }
          const decision = String(
            parsed?.hookSpecificOutput?.permissionDecision ?? parsed?.decision ?? parsed?.permission ?? ""
          ).toLowerCase();
          if (decision === "deny" || decision === "block") {
            throw new Error(parsed?.reason || parsed?.hookSpecificOutput?.permissionDecisionReason || "Blocked by git-by");
          }
        }
      }
      if (res.status === 2) {
        throw new Error((res.stderr || "").trim() || "Blocked by git-by: use 'git by commit' for AI provenance.");
      }
    },
  };
};

export default GitByPlugin;
`

const piExtensionTS = `// git-by:managed-hook v1
import { spawnSync } from "node:child_process";

export default function gitByExtension(pi: any) {
  pi.on("tool_call", async (event: any, ctx: any) => {
    const toolName = typeof event?.toolName === "string" ? event.toolName.toLowerCase() : "";
    if (toolName !== "bash" && toolName !== "shell" && toolName !== "run_shell_command") {
      return;
    }
    const command = event?.input?.command;
    if (typeof command !== "string" || !command.includes("commit")) {
      return;
    }
    const modelObj = ctx?.model;
    const model =
      typeof modelObj === "string"
        ? modelObj
        : modelObj?.provider && modelObj?.id
          ? ` + "`${modelObj.provider}/${modelObj.id}`" + `
          : modelObj?.id || "";

    const payload = JSON.stringify({
      hook_event_name: "tool_call",
      tool_name: "bash",
      tool_input: { command },
      cwd: ctx?.cwd || process.cwd(),
      model,
    });

    const res = spawnSync("git-by", ["harness-hook", "pi"], {
      input: payload,
      encoding: "utf8",
    });
    if (res.error) {
      return;
    }
    const outText = (res.stdout || "").trim();
    if (outText) {
      try {
        const parsed = JSON.parse(outText);
        const rewritten = parsed?.updatedInput?.command ?? parsed?.hookSpecificOutput?.updatedInput?.command;
        if (typeof rewritten === "string" && rewritten.length > 0) {
          event.input.command = rewritten;
          return;
        }
        const decision = String(
          parsed?.decision ?? parsed?.permission ?? parsed?.hookSpecificOutput?.permissionDecision ?? ""
        ).toLowerCase();
        if (decision === "deny" || decision === "block") {
          return {
            block: true,
            reason: parsed?.reason || parsed?.hookSpecificOutput?.permissionDecisionReason || "Blocked by git-by",
          };
        }
      } catch {
        // ignore invalid JSON output
      }
    }
    if (res.status === 2) {
      return {
        block: true,
        reason: (res.stderr || "").trim() || "Blocked by git-by: use 'git by commit' for AI provenance.",
      };
    }
  });
}
`
