package probe

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const maxConfigFileBytes = 64 * 1024 // 64 KiB cap for static config reads

type configCandidate struct {
	path   string
	source string // display-safe relative or ~-prefixed path, never raw env values
}

// resolveStaticConfigModel reads public static config files for the active
// harness (repo-local before user-global), enforcing a 64 KiB cap and strict
// untrusted-input sanitization.
func resolveStaticConfigModel(harnessBase, homeDir, repoRoot, cliSubcommand string, lookupEnv func(string) (string, bool)) (model, source string, ok bool) {
	switch harnessBase {
	case "agy":
		return resolveAgyConfig(homeDir, lookupEnv)
	case "claude-code":
		return resolveClaudeConfig(homeDir, repoRoot)
	case "codex":
		return resolveCodexConfig(homeDir, lookupEnv)
	case "gemini-cli":
		return resolveGeminiConfig(homeDir, repoRoot)
	case "opencode":
		return resolveOpenCodeConfig(homeDir, repoRoot, lookupEnv)
	case "omp":
		return resolveOmpConfig(homeDir, cliSubcommand, lookupEnv)
	case "pi":
		return resolvePiConfig(homeDir, cliSubcommand, lookupEnv)
	case "aider":
		return resolveAiderConfig(homeDir, repoRoot)
	default:
		return "", "", false
	}
}

func resolveAgyConfig(homeDir string, lookupEnv func(string) (string, bool)) (string, string, bool) {
	var cfgPath, source string
	if lookupEnv != nil {
		if envGemini, exists := lookupEnv("ANTIGRAVITY_GEMINI_DIR"); exists && !containsControlOrLineBreak(envGemini) && strings.TrimSpace(envGemini) != "" {
			cfgPath = filepath.Join(strings.TrimSpace(envGemini), "antigravity-cli", "settings.json")
			source = "config:$ANTIGRAVITY_GEMINI_DIR/antigravity-cli/settings.json"
		}
	}
	if cfgPath == "" {
		if homeDir == "" {
			return "", "", false
		}
		cfgPath = filepath.Join(homeDir, ".gemini", "antigravity-cli", "settings.json")
		source = "config:~/.gemini/antigravity-cli/settings.json"
	}

	data, ok := readFileLimited(cfgPath, maxConfigFileBytes)
	if !ok {
		return "", "", false
	}

	type agySettings struct {
		Model         string `json:"model"`
		ModelProvider string `json:"modelProvider"`
	}
	var cfg agySettings
	if err := json.Unmarshal(data, &cfg); err != nil || strings.TrimSpace(cfg.Model) == "" {
		return "", "", false
	}

	// Only accept valid machine model tokens; human-readable UI labels stored by
	// `/model` (e.g. "Gemini 4 Hydrogen (Medium)", "Orchestrator (Carbon)") contain
	// spaces/parentheses and are intentionally rejected rather than guessed.
	if model, valid := sanitizeHarnessModelWithProvider("agy", cfg.ModelProvider, cfg.Model); valid {
		return model, source, true
	}
	return "", "", false
}

func resolveClaudeConfig(homeDir, repoRoot string) (string, string, bool) {
	var candidates []configCandidate
	if repoRoot != "" {
		candidates = append(candidates,
			configCandidate{
				path:   filepath.Join(repoRoot, ".claude", "settings.local.json"),
				source: "config:.claude/settings.local.json",
			},
			configCandidate{
				path:   filepath.Join(repoRoot, ".claude", "settings.json"),
				source: "config:.claude/settings.json",
			},
		)
	}
	if homeDir != "" {
		candidates = append(candidates, configCandidate{
			path:   filepath.Join(homeDir, ".claude", "settings.json"),
			source: "config:~/.claude/settings.json",
		})
	}

	type claudeSettings struct {
		Model string `json:"model"`
	}
	for _, c := range candidates {
		data, ok := readFileLimited(c.path, maxConfigFileBytes)
		if !ok {
			continue
		}
		var cfg claudeSettings
		if err := json.Unmarshal(data, &cfg); err != nil {
			continue
		}
		if model, valid := sanitizeHarnessModel("claude-code", cfg.Model); valid {
			return model, c.source, true
		}
	}
	return "", "", false
}

func resolveCodexConfig(homeDir string, lookupEnv func(string) (string, bool)) (string, string, bool) {
	var cfgPath, source string
	if envHome, exists := lookupEnv("CODEX_HOME"); exists && strings.TrimSpace(envHome) != "" {
		cfgPath = filepath.Join(strings.TrimSpace(envHome), "config.toml")
		source = "config:$CODEX_HOME/config.toml"
	} else if homeDir != "" {
		cfgPath = filepath.Join(homeDir, ".codex", "config.toml")
		source = "config:~/.codex/config.toml"
	} else {
		return "", "", false
	}

	data, ok := readFileLimited(cfgPath, maxConfigFileBytes)
	if !ok {
		return "", "", false
	}
	rawModel, rawProvider := parseCodexTopLevelTOML(string(data))
	if rawModel == "" {
		return "", "", false
	}
	if model, valid := sanitizeModelWithProvider(rawProvider, rawModel); valid {
		return model, source, true
	}
	return "", "", false
}

func resolveGeminiConfig(homeDir, repoRoot string) (string, string, bool) {
	var candidates []configCandidate
	if repoRoot != "" {
		candidates = append(candidates, configCandidate{
			path:   filepath.Join(repoRoot, ".gemini", "settings.json"),
			source: "config:.gemini/settings.json",
		})
	}
	if homeDir != "" {
		candidates = append(candidates, configCandidate{
			path:   filepath.Join(homeDir, ".gemini", "settings.json"),
			source: "config:~/.gemini/settings.json",
		})
	}

	type geminiSettings struct {
		Model json.RawMessage `json:"model"`
	}
	type geminiModelObj struct {
		Name string `json:"name"`
	}

	for _, c := range candidates {
		data, ok := readFileLimited(c.path, maxConfigFileBytes)
		if !ok {
			continue
		}
		var cfg geminiSettings
		if err := json.Unmarshal(data, &cfg); err != nil || len(cfg.Model) == 0 {
			continue
		}
		var rawModel string
		if err := json.Unmarshal(cfg.Model, &rawModel); err != nil {
			var obj geminiModelObj
			if err := json.Unmarshal(cfg.Model, &obj); err != nil {
				continue
			}
			rawModel = obj.Name
		}
		if model, valid := sanitizeHarnessModel("gemini-cli", rawModel); valid {
			return model, c.source, true
		}
	}
	return "", "", false
}

func resolveOpenCodeConfig(homeDir, repoRoot string, lookupEnv func(string) (string, bool)) (string, string, bool) {
	var candidates []configCandidate
	if repoRoot != "" {
		candidates = append(candidates, configCandidate{
			path:   filepath.Join(repoRoot, "opencode.json"),
			source: "config:opencode.json",
		})
	}
	if xdgCfg, exists := lookupEnv("XDG_CONFIG_HOME"); exists && strings.TrimSpace(xdgCfg) != "" {
		candidates = append(candidates, configCandidate{
			path:   filepath.Join(strings.TrimSpace(xdgCfg), "opencode", "opencode.json"),
			source: "config:$XDG_CONFIG_HOME/opencode/opencode.json",
		})
	} else if homeDir != "" {
		candidates = append(candidates, configCandidate{
			path:   filepath.Join(homeDir, ".config", "opencode", "opencode.json"),
			source: "config:~/.config/opencode/opencode.json",
		})
	}

	type openCodeConfig struct {
		Model string `json:"model"`
	}
	for _, c := range candidates {
		data, ok := readFileLimited(c.path, maxConfigFileBytes)
		if !ok {
			continue
		}
		var cfg openCodeConfig
		if err := json.Unmarshal(data, &cfg); err != nil {
			continue
		}
		if model, valid := sanitizeHarnessModel("opencode", cfg.Model); valid {
			return model, c.source, true
		}
	}
	return "", "", false
}

func ompConfigRoleKeys(cliSubcommand string) []string {
	if strings.EqualFold(strings.TrimSpace(cliSubcommand), "commit") {
		return []string{"commit", "smol", "default"}
	}
	return []string{"default"}
}

func resolveOmpOrPiYAMLModel(harnessBase, content, cliSubcommand string) (string, bool) {
	for _, roleKey := range ompConfigRoleKeys(cliSubcommand) {
		rawModel, found := parseNestedYAMLKey(content, "modelRoles", roleKey)
		if !found {
			continue
		}
		if model, valid := sanitizeHarnessModel(harnessBase, rawModel); valid {
			return model, true
		}
	}
	return "", false
}

func resolveOmpConfig(homeDir, cliSubcommand string, lookupEnv func(string) (string, bool)) (string, string, bool) {
	agentDir, sourcePrefix := resolveOmpOrPiAgentDir("omp", homeDir, lookupEnv)
	if agentDir == "" {
		return "", "", false
	}
	cfgPath := filepath.Join(agentDir, "config.yml")
	data, ok := readFileLimited(cfgPath, maxConfigFileBytes)
	if !ok {
		return "", "", false
	}
	if model, valid := resolveOmpOrPiYAMLModel("omp", string(data), cliSubcommand); valid {
		return model, "config:" + sourcePrefix + "/config.yml", true
	}
	return "", "", false
}

func resolvePiConfig(homeDir, cliSubcommand string, lookupEnv func(string) (string, bool)) (string, string, bool) {
	agentDir, sourcePrefix := resolveOmpOrPiAgentDir("pi", homeDir, lookupEnv)
	if agentDir == "" {
		return "", "", false
	}

	yamlPath := filepath.Join(agentDir, "config.yml")
	if data, ok := readFileLimited(yamlPath, maxConfigFileBytes); ok {
		if model, valid := resolveOmpOrPiYAMLModel("pi", string(data), cliSubcommand); valid {
			return model, "config:" + sourcePrefix + "/config.yml", true
		}
	}

	jsonPath := filepath.Join(agentDir, "settings.json")
	if data, ok := readFileLimited(jsonPath, maxConfigFileBytes); ok {
		type piSettings struct {
			DefaultProvider string `json:"defaultProvider"`
			DefaultModel    string `json:"defaultModel"`
			Model           string `json:"model"`
			ModelRoles      struct {
				Commit  string `json:"commit"`
				Smol    string `json:"smol"`
				Default string `json:"default"`
			} `json:"modelRoles"`
		}
		var cfg piSettings
		if err := json.Unmarshal(data, &cfg); err == nil {
			roleVals := map[string]string{
				"commit":  cfg.ModelRoles.Commit,
				"smol":    cfg.ModelRoles.Smol,
				"default": cfg.ModelRoles.Default,
			}
			for _, roleKey := range ompConfigRoleKeys(cliSubcommand) {
				if raw := roleVals[roleKey]; raw != "" {
					if model, valid := sanitizeHarnessModel("pi", raw); valid {
						return model, "config:" + sourcePrefix + "/settings.json", true
					}
				}
			}
			if cfg.DefaultModel != "" {
				if model, valid := sanitizeHarnessModelWithProvider("pi", cfg.DefaultProvider, cfg.DefaultModel); valid {
					return model, "config:" + sourcePrefix + "/settings.json", true
				}
			}
			if cfg.Model != "" {
				if model, valid := sanitizeHarnessModelWithProvider("pi", cfg.DefaultProvider, cfg.Model); valid {
					return model, "config:" + sourcePrefix + "/settings.json", true
				}
			}
		}
	}
	return "", "", false
}

func resolveAiderConfig(homeDir, repoRoot string) (string, string, bool) {
	var candidates []configCandidate
	if repoRoot != "" {
		candidates = append(candidates, configCandidate{
			path:   filepath.Join(repoRoot, ".aider.conf.yml"),
			source: "config:.aider.conf.yml",
		})
	}
	if homeDir != "" {
		candidates = append(candidates, configCandidate{
			path:   filepath.Join(homeDir, ".aider.conf.yml"),
			source: "config:~/.aider.conf.yml",
		})
	}

	for _, c := range candidates {
		data, ok := readFileLimited(c.path, maxConfigFileBytes)
		if !ok {
			continue
		}
		rawModel, found := parseTopLevelYAMLKey(string(data), "model")
		if !found {
			continue
		}
		if model, valid := sanitizeHarnessModel("aider", rawModel); valid {
			return model, c.source, true
		}
	}
	return "", "", false
}

// readFileLimited reads a regular file only if its size is within maxBytes.
// Oversized, missing, directory, or unreadable files silently return false.
func readFileLimited(path string, maxBytes int64) ([]byte, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil || st.IsDir() || st.Size() > maxBytes {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || int64(len(data)) > maxBytes {
		return nil, false
	}
	return data, true
}

// parseCodexTopLevelTOML extracts top-level `model` and `model_provider` keys
// from a TOML document, stopping at the first [section] header and ignoring
// comments and blank lines.
func parseCodexTopLevelTOML(content string) (model, provider string) {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// In TOML, once any [table] or [[array-of-tables]] begins, no further
		// keys belong to the root document table.
		if strings.HasPrefix(line, "[") {
			break
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		valPart := strings.TrimSpace(line[eq+1:])
		if key != "model" && key != "model_provider" {
			continue
		}
		val, ok := parseTOMLStringValue(valPart)
		if !ok {
			continue
		}
		if key == "model" {
			model = val
		} else {
			provider = val
		}
	}
	return model, provider
}

func parseTOMLStringValue(raw string) (string, bool) {
	if raw == "" {
		return "", false
	}
	// Reject multiline TOML strings (""" or ''').
	if strings.HasPrefix(raw, `"""`) || strings.HasPrefix(raw, `'''`) {
		return "", false
	}
	if raw[0] == '"' {
		return parseDoubleQuotedScalar(raw)
	}
	if raw[0] == '\'' {
		return parseSingleQuotedScalar(raw, false)
	}
	return "", false
}

// parseTopLevelYAMLKey extracts a top-level (zero-indentation) YAML scalar for
// key, ignoring comments, indented keys, and multiline block scalars.
func parseTopLevelYAMLKey(content, targetKey string) (string, bool) {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	prefix := targetKey + ":"
	for _, rawLine := range lines {
		if rawLine == "" || rawLine[0] == ' ' || rawLine[0] == '\t' || rawLine[0] == '#' {
			continue
		}
		if !strings.HasPrefix(rawLine, prefix) {
			continue
		}
		return parseYAMLScalarValue(rawLine[len(prefix):])
	}
	return "", false
}

// parseNestedYAMLKey extracts a second-level indented YAML scalar under a
// top-level mapping section (e.g. `modelRoles:` -> `  default: ...`).
func parseNestedYAMLKey(content, sectionKey, childKey string) (string, bool) {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	sectionPrefix := sectionKey + ":"
	childPrefix := childKey + ":"
	inSection := false
	sectionIndent := -1

	for _, rawLine := range lines {
		trimmedAll := strings.TrimSpace(rawLine)
		if trimmedAll == "" || strings.HasPrefix(trimmedAll, "#") {
			continue
		}
		indent := 0
		for indent < len(rawLine) && (rawLine[indent] == ' ' || rawLine[indent] == '\t') {
			indent++
		}
		if indent == 0 {
			if strings.HasPrefix(rawLine, sectionPrefix) {
				rest := strings.TrimSpace(rawLine[len(sectionPrefix):])
				if rest == "" || strings.HasPrefix(rest, "#") {
					inSection = true
					sectionIndent = -1
					continue
				}
			}
			inSection = false
			sectionIndent = -1
			continue
		}
		if !inSection {
			continue
		}
		if sectionIndent < 0 {
			sectionIndent = indent
		}
		if indent < sectionIndent {
			sectionIndent = indent
		}
		if indent != sectionIndent {
			continue
		}
		body := rawLine[indent:]
		if !strings.HasPrefix(body, childPrefix) {
			continue
		}
		return parseYAMLScalarValue(body[len(childPrefix):])
	}
	return "", false
}

func parseYAMLScalarValue(raw string) (string, bool) {
	rest := strings.TrimSpace(raw)
	if rest == "" {
		return "", false
	}
	// Reject YAML multiline block scalars (|, >, |-, >-).
	if rest[0] == '|' || rest[0] == '>' {
		return "", false
	}
	if rest[0] == '"' {
		return parseDoubleQuotedScalar(rest)
	}
	if rest[0] == '\'' {
		return parseSingleQuotedScalar(rest, true)
	}
	// Unquoted YAML scalar: strip inline comment preceded by whitespace.
	if idx := findInlineHashComment(rest); idx >= 0 {
		rest = strings.TrimSpace(rest[:idx])
	}
	return rest, rest != ""
}

// parseDoubleQuotedScalar parses a single-line double-quoted string with
// standard escape decoding (\n, \r, \t, \", \\) so escaped control characters
// are surfaced to downstream sanitizers and rejected.
func parseDoubleQuotedScalar(raw string) (string, bool) {
	if len(raw) < 2 || raw[0] != '"' {
		return "", false
	}
	var b strings.Builder
	escaped := false
	for i := 1; i < len(raw); i++ {
		c := raw[i]
		if escaped {
			switch c {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case '"':
				b.WriteByte('"')
			case '\\':
				b.WriteByte('\\')
			case 'u':
				if i+4 < len(raw) {
					if r, err := strconv.ParseUint(raw[i+1:i+5], 16, 32); err == nil {
						b.WriteRune(rune(r))
						i += 4
						escaped = false
						continue
					}
				}
				return "", false
			default:
				b.WriteByte(c)
			}
			escaped = false
			continue
		}
		if c == '\\' {
			escaped = true
			continue
		}
		if c == '"' {
			// Verify trailing content is empty or an inline comment.
			tail := strings.TrimSpace(raw[i+1:])
			if tail != "" && !strings.HasPrefix(tail, "#") {
				return "", false
			}
			return b.String(), true
		}
		b.WriteByte(c)
	}
	return "", false
}

func parseSingleQuotedScalar(raw string, yamlDoubledQuote bool) (string, bool) {
	if len(raw) < 2 || raw[0] != '\'' {
		return "", false
	}
	var b strings.Builder
	for i := 1; i < len(raw); i++ {
		if raw[i] == '\'' {
			if yamlDoubledQuote && i+1 < len(raw) && raw[i+1] == '\'' {
				b.WriteByte('\'')
				i++
				continue
			}
			tail := strings.TrimSpace(raw[i+1:])
			if tail != "" && !strings.HasPrefix(tail, "#") {
				return "", false
			}
			return b.String(), true
		}
		b.WriteByte(raw[i])
	}
	return "", false
}

func findInlineHashComment(s string) int {
	for i := 0; i < len(s); i++ {
		if s[i] == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t') {
			return i
		}
	}
	return -1
}
