package probe

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	reverseChunkSize     = 64 * 1024       // 64 KiB per backward chunk
	reverseMaxScanSize   = 4 * 1024 * 1024 // 4 MiB maximum tail scan window
	maxSessionHeadBytes  = 64 * 1024       // 64 KiB cap for line-1 session_meta
	maxOpenCodeMsgFiles  = 32              // cap per-session message JSON reads
	maxOpenCodeJSONBytes = 64 * 1024
)

type sessionProbeResult struct {
	model   string
	source  string
	version string
}

// resolveSessionModel performs strictly session-ID-bound log inspection.
// When the harness's unique session/thread ID is absent or unsafe, it returns
// immediately without scanning directories by mtime.
func resolveSessionModel(harnessBase, homeDir, repoRoot string, lookupEnv func(string) (string, bool)) (sessionProbeResult, bool) {
	switch harnessBase {
	case "agy", "antigravity":
		return resolveAntigravitySession(harnessBase, homeDir, lookupEnv)
	case "claude-code":
		return resolveClaudeSession(homeDir, repoRoot, lookupEnv)
	case "codex":
		return resolveCodexSession(homeDir, lookupEnv)
	case "opencode":
		return resolveOpenCodeSession(homeDir, lookupEnv)
	case "omp", "pi":
		return resolveOmpOrPiSession(harnessBase, homeDir, lookupEnv)
	default:
		return sessionProbeResult{}, false
	}
}

func resolveAntigravitySession(harnessBase, homeDir string, lookupEnv func(string) (string, bool)) (sessionProbeResult, bool) {
	convID, ok := lookupEnv("ANTIGRAVITY_CONVERSATION_ID")
	if !ok {
		return sessionProbeResult{}, false
	}
	convID = strings.TrimSpace(convID)
	if !isSafeSessionToken(convID) {
		return sessionProbeResult{}, false
	}

	paths := resolveAntigravityTranscriptPaths(harnessBase, convID, homeDir, lookupEnv)
	if len(paths) == 0 {
		return sessionProbeResult{}, false
	}

	type antigravityTranscriptEntry struct {
		Source string `json:"source"`
		Type   string `json:"type"`
		Model  string `json:"model"`
	}

	needle := []byte(`"model"`)
	for _, path := range paths {
		var out sessionProbeResult
		scanFileLinesReverse(path, needle, func(line []byte) bool {
			var entry antigravityTranscriptEntry
			if err := json.Unmarshal(line, &entry); err != nil {
				return false
			}
			if entry.Model == "" {
				return false
			}
			isModelStep := strings.EqualFold(strings.TrimSpace(entry.Source), "MODEL") ||
				strings.EqualFold(strings.TrimSpace(entry.Type), "PLANNER_RESPONSE")
			if !isModelStep {
				return false
			}
			model, valid := sanitizeHarnessModel(harnessBase, entry.Model)
			if !valid {
				return false
			}
			out.model = model
			out.source = "session:ANTIGRAVITY_CONVERSATION_ID"
			return true
		})
		if out.model != "" {
			return out, true
		}
	}
	return sessionProbeResult{}, false
}

func resolveAntigravityTranscriptPaths(harnessBase, convID, homeDir string, lookupEnv func(string) (string, bool)) []string {
	var appDirs []string
	seen := make(map[string]struct{}, 4)
	addAppDir := func(dir string) {
		trimmed := strings.TrimSpace(dir)
		if trimmed == "" || containsControlOrLineBreak(trimmed) {
			return
		}
		cleaned := filepath.Clean(trimmed)
		key := normalizeSlashPathLower(cleaned)
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		appDirs = append(appDirs, cleaned)
	}

	if rawAppDir, ok := lookupEnv("ANTIGRAVITY_APP_DATA_DIR"); ok {
		addAppDir(rawAppDir)
	}

	geminiDir := resolveAntigravityGeminiDir(homeDir, lookupEnv)
	if geminiDir != "" {
		subDirs := []string{"antigravity", "antigravity-ide", "antigravity-cli"}
		if harnessBase == "agy" {
			subDirs = []string{"antigravity-cli", "antigravity", "antigravity-ide"}
		}
		for _, sub := range subDirs {
			addAppDir(filepath.Join(geminiDir, sub))
		}
	}

	out := make([]string, 0, len(appDirs))
	for _, appDir := range appDirs {
		candidate := filepath.Join(appDir, "brain", convID, ".system_generated", "logs", "transcript.jsonl")
		if st, err := os.Stat(candidate); err == nil && st.Mode().IsRegular() {
			out = append(out, candidate)
		}
	}
	return out
}

func resolveAntigravityGeminiDir(homeDir string, lookupEnv func(string) (string, bool)) string {
	if lookupEnv != nil {
		if envDir, ok := lookupEnv("ANTIGRAVITY_GEMINI_DIR"); ok && !containsControlOrLineBreak(envDir) && strings.TrimSpace(envDir) != "" {
			return strings.TrimSpace(envDir)
		}
	}
	if homeDir != "" {
		return filepath.Join(homeDir, ".gemini")
	}
	return ""
}

func resolveClaudeSession(homeDir, repoRoot string, lookupEnv func(string) (string, bool)) (sessionProbeResult, bool) {
	sessionID, ok := lookupEnv("CLAUDE_CODE_SESSION_ID")
	if !ok {
		return sessionProbeResult{}, false
	}
	sessionID = strings.TrimSpace(sessionID)
	if !isSafeSessionToken(sessionID) || homeDir == "" {
		return sessionProbeResult{}, false
	}

	pattern := filepath.Join(homeDir, ".claude", "projects", "*", sessionID+".jsonl")
	matches, err := filepath.Glob(pattern)
	if err != nil || len(matches) == 0 {
		return sessionProbeResult{}, false
	}

	expectedBase := sessionID + ".jsonl"
	filtered := make([]string, 0, len(matches))
	for _, p := range matches {
		if filepath.Base(p) == expectedBase {
			filtered = append(filtered, p)
		}
	}
	if len(filtered) == 0 {
		return sessionProbeResult{}, false
	}
	sort.Strings(filtered)
	// Prefer a project directory matching repoRoot slug if multiple exist.
	if repoRoot != "" && len(filtered) > 1 {
		repoBase := strings.ToLower(pathBaseCrossPlatform(repoRoot))
		if repoBase != "" {
			sort.SliceStable(filtered, func(i, j int) bool {
				iMatch := strings.Contains(strings.ToLower(filepath.Base(filepath.Dir(filtered[i]))), repoBase)
				jMatch := strings.Contains(strings.ToLower(filepath.Base(filepath.Dir(filtered[j]))), repoBase)
				return iMatch && !jMatch
			})
		}
	}

	type claudeEntry struct {
		Type    string `json:"type"`
		Version string `json:"version"`
		Message struct {
			Model string `json:"model"`
		} `json:"message"`
	}

	needle := []byte(`"model"`)
	for _, path := range filtered {
		var out sessionProbeResult
		scanFileLinesReverse(path, needle, func(line []byte) bool {
			var entry claudeEntry
			if err := json.Unmarshal(line, &entry); err != nil {
				return false
			}
			if entry.Type != "assistant" || entry.Message.Model == "" {
				return false
			}
			model, valid := sanitizeHarnessModel("claude-code", entry.Message.Model)
			if !valid {
				return false
			}
			out.model = model
			out.source = "session:CLAUDE_CODE_SESSION_ID"
			if ver, ok := sanitizeVersion(entry.Version); ok {
				out.version = ver
			}
			return true
		})
		if out.model != "" {
			return out, true
		}
	}
	return sessionProbeResult{}, false
}

func resolveCodexSession(homeDir string, lookupEnv func(string) (string, bool)) (sessionProbeResult, bool) {
	threadID, ok := lookupEnv("CODEX_THREAD_ID")
	if !ok {
		return sessionProbeResult{}, false
	}
	threadID = strings.TrimSpace(threadID)
	if !isSafeSessionToken(threadID) {
		return sessionProbeResult{}, false
	}

	codexHome := resolveCodexHome(homeDir, lookupEnv)
	if codexHome == "" {
		return sessionProbeResult{}, false
	}

	pattern := filepath.Join(codexHome, "sessions", "*", "*", "*", "rollout-*-"+threadID+".jsonl")
	matches, err := filepath.Glob(pattern)
	if err != nil || len(matches) == 0 {
		return sessionProbeResult{}, false
	}

	expectedSuffix := "-" + threadID + ".jsonl"
	filtered := make([]string, 0, len(matches))
	for _, p := range matches {
		base := filepath.Base(p)
		if strings.HasPrefix(base, "rollout-") && strings.HasSuffix(base, expectedSuffix) {
			filtered = append(filtered, p)
		}
	}
	if len(filtered) == 0 {
		return sessionProbeResult{}, false
	}
	sort.Strings(filtered)

	type codexMetaLine struct {
		Type    string `json:"type"`
		Payload struct {
			ModelProvider string `json:"model_provider"`
			CLIVersion    string `json:"cli_version"`
		} `json:"payload"`
	}
	type codexTurnContextLine struct {
		Type    string `json:"type"`
		Payload struct {
			Model         string `json:"model"`
			ModelProvider string `json:"model_provider"`
		} `json:"payload"`
	}

	needle := []byte(`"model"`)
	// Iterate in reverse sorted order so later rollout timestamps win if multiple
	// rollout files share the exact same thread ID.
	for i := len(filtered) - 1; i >= 0; i-- {
		path := filtered[i]
		var metaProvider, cliVersion string
		if firstLine := readFirstLineLimited(path, maxSessionHeadBytes); len(firstLine) > 0 {
			var meta codexMetaLine
			if err := json.Unmarshal(firstLine, &meta); err == nil && meta.Type == "session_meta" {
				metaProvider = meta.Payload.ModelProvider
				if ver, ok := sanitizeVersion(meta.Payload.CLIVersion); ok {
					cliVersion = ver
				}
			}
		}

		var out sessionProbeResult
		scanFileLinesReverse(path, needle, func(line []byte) bool {
			var tc codexTurnContextLine
			if err := json.Unmarshal(line, &tc); err != nil {
				return false
			}
			if tc.Type != "turn_context" || tc.Payload.Model == "" {
				return false
			}
			provider := tc.Payload.ModelProvider
			if provider == "" {
				provider = metaProvider
			}
			model, valid := sanitizeModelWithProvider(provider, tc.Payload.Model)
			if !valid {
				return false
			}
			out.model = model
			out.source = "session:CODEX_THREAD_ID"
			out.version = cliVersion
			return true
		})
		if out.model != "" {
			return out, true
		}
		if cliVersion != "" {
			// Return discovered version even if no turn_context model existed yet.
			return sessionProbeResult{version: cliVersion}, true
		}
	}
	return sessionProbeResult{}, false
}

func resolveOpenCodeSession(homeDir string, lookupEnv func(string) (string, bool)) (sessionProbeResult, bool) {
	sessionID, ok := lookupEnv("OPENCODE_SESSION_ID")
	if !ok {
		return sessionProbeResult{}, false
	}
	sessionID = strings.TrimSpace(sessionID)
	if !isSafeSessionToken(sessionID) {
		return sessionProbeResult{}, false
	}

	var storageDir string
	if xdgData, exists := lookupEnv("XDG_DATA_HOME"); exists && strings.TrimSpace(xdgData) != "" {
		storageDir = filepath.Join(strings.TrimSpace(xdgData), "opencode", "storage")
	} else if homeDir != "" {
		storageDir = filepath.Join(homeDir, ".local", "share", "opencode", "storage")
	}
	if storageDir == "" {
		return sessionProbeResult{}, false
	}

	// Only inspect pure JSON session files bound to sessionID; silently ignore
	// SQLite opencode.db to preserve zero external dependencies.
	msgDir := filepath.Join(storageDir, "message", sessionID)
	if entries, err := os.ReadDir(msgDir); err == nil && len(entries) > 0 {
		jsonNames := make([]string, 0, len(entries))
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
				jsonNames = append(jsonNames, e.Name())
			}
		}
		sort.Strings(jsonNames)
		checked := 0
		for i := len(jsonNames) - 1; i >= 0 && checked < maxOpenCodeMsgFiles; i-- {
			checked++
			data, ok := readFileLimited(filepath.Join(msgDir, jsonNames[i]), maxOpenCodeJSONBytes)
			if !ok {
				continue
			}
			if model, ver, found := parseOpenCodeJSONModel(data); found {
				return sessionProbeResult{
					model:   model,
					source:  "session:OPENCODE_SESSION_ID",
					version: ver,
				}, true
			}
		}
	}

	candidates := []string{
		filepath.Join(storageDir, "session", sessionID+".json"),
	}
	if globbed, err := filepath.Glob(filepath.Join(storageDir, "session", "*", sessionID+".json")); err == nil {
		sort.Strings(globbed)
		for _, p := range globbed {
			if filepath.Base(p) == sessionID+".json" {
				candidates = append(candidates, p)
			}
		}
	}
	for _, path := range candidates {
		data, ok := readFileLimited(path, maxOpenCodeJSONBytes)
		if !ok {
			continue
		}
		if model, ver, found := parseOpenCodeJSONModel(data); found {
			return sessionProbeResult{
				model:   model,
				source:  "session:OPENCODE_SESSION_ID",
				version: ver,
			}, true
		}
	}

	return sessionProbeResult{}, false
}

func parseOpenCodeJSONModel(data []byte) (model, version string, ok bool) {
	type opencodeModelObj struct {
		ProviderID string `json:"providerID"`
		ModelID    string `json:"modelID"`
		Provider   string `json:"provider"`
		Model      string `json:"model"`
	}
	type opencodeRecord struct {
		ProviderID string          `json:"providerID"`
		ModelID    string          `json:"modelID"`
		Version    string          `json:"version"`
		Model      json.RawMessage `json:"model"`
	}

	var rec opencodeRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return "", "", false
	}

	ver, _ := sanitizeVersion(rec.Version)

	if rec.ModelID != "" {
		if m, valid := sanitizeModelWithProvider(rec.ProviderID, rec.ModelID); valid {
			return m, ver, true
		}
	}

	if len(rec.Model) > 0 {
		var modelStr string
		if err := json.Unmarshal(rec.Model, &modelStr); err == nil && modelStr != "" {
			if m, valid := sanitizeModelWithProvider(rec.ProviderID, modelStr); valid {
				return m, ver, true
			}
		}
		var obj opencodeModelObj
		if err := json.Unmarshal(rec.Model, &obj); err == nil {
			prov := obj.ProviderID
			if prov == "" {
				prov = obj.Provider
			}
			mod := obj.ModelID
			if mod == "" {
				mod = obj.Model
			}
			if mod != "" {
				if m, valid := sanitizeModelWithProvider(prov, mod); valid {
					return m, ver, true
				}
			}
		}
	}
	return "", "", false
}

func resolveOmpOrPiAgentDir(harnessBase, homeDir string, lookupEnv func(string) (string, bool)) (dir, sourcePrefix string) {
	switch harnessBase {
	case "omp":
		if envDir, ok := lookupEnv("OMP_CODING_AGENT_DIR"); ok && !containsControlOrLineBreak(envDir) && strings.TrimSpace(envDir) != "" {
			return strings.TrimSpace(envDir), "$OMP_CODING_AGENT_DIR"
		}
		if homeDir != "" {
			return filepath.Join(homeDir, ".omp", "agent"), "~/.omp/agent"
		}
	case "pi":
		if envDir, ok := lookupEnv("PI_CODING_AGENT_DIR"); ok && !containsControlOrLineBreak(envDir) && strings.TrimSpace(envDir) != "" {
			return strings.TrimSpace(envDir), "$PI_CODING_AGENT_DIR"
		}
		if homeDir != "" {
			return filepath.Join(homeDir, ".pi", "agent"), "~/.pi/agent"
		}
	}
	return "", ""
}

func resolveOmpOrPiSessionPaths(harnessBase, homeDir string, lookupEnv func(string) (string, bool)) (paths []string, source string) {
	if rawFile, ok := lookupEnv("PI_SESSION_FILE"); ok && !containsControlOrLineBreak(rawFile) {
		trimmed := strings.TrimSpace(rawFile)
		if trimmed != "" && strings.HasSuffix(strings.ToLower(trimmed), ".jsonl") {
			if st, err := os.Stat(trimmed); err == nil && st.Mode().IsRegular() {
				return []string{trimmed}, "session:PI_SESSION_FILE"
			}
		}
	}

	sessionID, ok := lookupEnv("PI_SESSION_ID")
	if !ok {
		return nil, ""
	}
	sessionID = strings.TrimSpace(sessionID)
	if !isSafeSessionToken(sessionID) {
		return nil, ""
	}

	agentDir, _ := resolveOmpOrPiAgentDir(harnessBase, homeDir, lookupEnv)
	if agentDir == "" {
		return nil, ""
	}

	pattern := filepath.Join(agentDir, "sessions", "*", "*_"+sessionID+".jsonl")
	matches, err := filepath.Glob(pattern)
	if err != nil || len(matches) == 0 {
		return nil, ""
	}

	expectedSuffix := "_" + sessionID + ".jsonl"
	filtered := make([]string, 0, len(matches))
	for _, p := range matches {
		if !strings.HasSuffix(filepath.Base(p), expectedSuffix) {
			continue
		}
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			filtered = append(filtered, p)
		}
	}
	if len(filtered) == 0 {
		return nil, ""
	}
	sort.Strings(filtered)
	for i, j := 0, len(filtered)-1; i < j; i, j = i+1, j-1 {
		filtered[i], filtered[j] = filtered[j], filtered[i]
	}
	return filtered, "session:PI_SESSION_ID"
}

func extractOmpRuntimeVersion(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var rt struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &rt); err != nil {
		return ""
	}
	if ver, ok := sanitizeVersion(rt.Version); ok {
		return ver
	}
	return ""
}

func scanOmpOrPiVersion(path string) string {
	type runtimeLine struct {
		Runtime json.RawMessage `json:"runtime"`
	}
	var found string
	scanFileLinesReverse(path, []byte(`"runtime"`), func(line []byte) bool {
		var rec runtimeLine
		if err := json.Unmarshal(line, &rec); err != nil {
			return false
		}
		if ver := extractOmpRuntimeVersion(rec.Runtime); ver != "" {
			found = ver
			return true
		}
		return false
	})
	return found
}

func resolveOmpOrPiVersion(harnessBase, homeDir string, lookupEnv func(string) (string, bool)) string {
	paths, _ := resolveOmpOrPiSessionPaths(harnessBase, homeDir, lookupEnv)
	for _, path := range paths {
		if ver := scanOmpOrPiVersion(path); ver != "" {
			return ver
		}
	}
	return ""
}

func resolveOmpOrPiSession(harnessBase, homeDir string, lookupEnv func(string) (string, bool)) (sessionProbeResult, bool) {
	paths, source := resolveOmpOrPiSessionPaths(harnessBase, homeDir, lookupEnv)
	if len(paths) == 0 {
		return sessionProbeResult{}, false
	}

	type ompEntry struct {
		Type     string          `json:"type"`
		Model    string          `json:"model"`
		ModelID  string          `json:"modelId"`
		Provider string          `json:"provider"`
		Role     string          `json:"role"`
		Runtime  json.RawMessage `json:"runtime"`
		Message  json.RawMessage `json:"message"`
	}
	type ompMessage struct {
		Role     string `json:"role"`
		Model    string `json:"model"`
		Provider string `json:"provider"`
	}

	needle := []byte("model")
	var fallbackVersion string
	for _, path := range paths {
		var out sessionProbeResult
		scanFileLinesReverse(path, needle, func(line []byte) bool {
			var entry ompEntry
			if err := json.Unmarshal(line, &entry); err != nil {
				return false
			}
			if out.version == "" {
				if ver := extractOmpRuntimeVersion(entry.Runtime); ver != "" {
					out.version = ver
				}
			}

			switch entry.Type {
			case "model_change":
				role := strings.ToLower(strings.TrimSpace(entry.Role))
				if role != "" && role != "default" {
					return false
				}
				rawModel := entry.Model
				if rawModel == "" {
					rawModel = entry.ModelID
				}
				if rawModel == "" {
					return false
				}
				if model, valid := sanitizeHarnessModelWithProvider(harnessBase, entry.Provider, rawModel); valid {
					out.model = model
					out.source = source
					return true
				}
			case "message":
				if len(entry.Message) == 0 {
					return false
				}
				var msg ompMessage
				if err := json.Unmarshal(entry.Message, &msg); err != nil {
					return false
				}
				if !strings.EqualFold(strings.TrimSpace(msg.Role), "assistant") || msg.Model == "" {
					return false
				}
				prov := msg.Provider
				if prov == "" {
					prov = entry.Provider
				}
				if model, valid := sanitizeHarnessModelWithProvider(harnessBase, prov, msg.Model); valid {
					out.model = model
					out.source = source
					return true
				}
			case "assistant":
				rawModel := entry.Model
				prov := entry.Provider
				if len(entry.Message) > 0 {
					var msg ompMessage
					if err := json.Unmarshal(entry.Message, &msg); err == nil {
						if msg.Model != "" {
							rawModel = msg.Model
						}
						if msg.Provider != "" {
							prov = msg.Provider
						}
					}
				}
				if rawModel == "" {
					return false
				}
				if model, valid := sanitizeHarnessModelWithProvider(harnessBase, prov, rawModel); valid {
					out.model = model
					out.source = source
					return true
				}
			}
			return false
		})

		if out.version == "" {
			out.version = scanOmpOrPiVersion(path)
		}
		if out.model != "" {
			return out, true
		}
		if out.version != "" && fallbackVersion == "" {
			fallbackVersion = out.version
		}
	}

	if fallbackVersion != "" {
		return sessionProbeResult{version: fallbackVersion}, true
	}
	return sessionProbeResult{}, false
}

func resolveCodexHome(homeDir string, lookupEnv func(string) (string, bool)) string {
	if envHome, ok := lookupEnv("CODEX_HOME"); ok && strings.TrimSpace(envHome) != "" {
		return strings.TrimSpace(envHome)
	}
	if homeDir == "" {
		return ""
	}
	return filepath.Join(homeDir, ".codex")
}

func readFirstLineLimited(path string, maxBytes int64) []byte {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil || st.IsDir() {
		return nil
	}
	buf, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil || len(buf) == 0 {
		return nil
	}
	if nl := bytes.IndexByte(buf, '\n'); nl >= 0 {
		buf = buf[:nl]
	}
	return bytes.TrimRight(buf, "\r")
}

// scanFileLinesReverse reads backwards from EOF in 64 KiB chunks up to 4 MiB,
// invoking fn on each complete line (newest first) that matches prefilter.
// It handles multi-chunk lines (e.g., >128 KiB tool_result entries) in O(N) time
// and fails silently on missing or unreadable files.
func scanFileLinesReverse(path string, prefilter []byte, fn func(line []byte) bool) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil || st.IsDir() || st.Size() <= 0 {
		return
	}

	offset := st.Size()
	var totalRead int64
	// carryParts stores fragments of an in-progress line in reverse order
	// (most recent / rightmost fragment at index 0) for O(N) assembly.
	var carryParts [][]byte
	carryLen := 0

	assembleLine := func(prefix []byte) []byte {
		if len(carryParts) == 0 {
			return prefix
		}
		buf := make([]byte, len(prefix)+carryLen)
		pos := copy(buf, prefix)
		for i := len(carryParts) - 1; i >= 0; i-- {
			pos += copy(buf[pos:], carryParts[i])
		}
		carryParts = nil
		carryLen = 0
		return buf
	}

	emitLine := func(line []byte) bool {
		line = bytes.TrimRight(line, "\r")
		if len(line) == 0 {
			return false
		}
		if len(prefilter) > 0 && !bytes.Contains(line, prefilter) {
			return false
		}
		return fn(line)
	}

	for offset > 0 && totalRead < reverseMaxScanSize {
		toRead := int64(reverseChunkSize)
		if toRead > offset {
			toRead = offset
		}
		remaining := reverseMaxScanSize - totalRead
		if toRead > remaining {
			toRead = remaining
		}
		offset -= toRead

		chunk := make([]byte, toRead)
		n, err := f.ReadAt(chunk, offset)
		if n <= 0 {
			break
		}
		chunk = chunk[:n]
		totalRead += int64(n)

		end := len(chunk)
		for {
			nl := bytes.LastIndexByte(chunk[:end], '\n')
			if nl < 0 {
				break
			}
			line := assembleLine(chunk[nl+1 : end])
			if emitLine(line) {
				return
			}
			end = nl
		}

		if end > 0 {
			frag := make([]byte, end)
			copy(frag, chunk[:end])
			carryParts = append(carryParts, frag)
			carryLen += end
		}

		if err != nil && err != io.EOF {
			break
		}
	}

	// Only emit the leading carried line if we reached byte 0; otherwise it is truncated.
	if offset == 0 && carryLen > 0 {
		emitLine(assembleLine(nil))
	}
}
