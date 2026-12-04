package provenance

import (
	"errors"
	"fmt"
	"strings"
)

var harnessAliases = map[string]string{
	"agy":                           "agy",
	"antigravity-cli":               "agy",
	"antigravity":                   "antigravity",
	"antigravity-ide":               "antigravity",
	"pi":                            "pi",
	"pi-agent":                      "pi",
	"pi_agent":                      "pi",
	"pi-coding-agent":               "pi",
	"@mariozechner/pi-coding-agent": "pi",
	"claude":                        "claude-code",
	"claude-code":                   "claude-code",
	"claude_code":                   "claude-code",
	"@anthropic-ai/claude-code":     "claude-code",
	"codex":                         "codex",
	"openai-codex":                  "codex",
	"codex-cli":                     "codex",
	"@openai/codex":                 "codex",
	"opencode":                      "opencode",
	"open-code":                     "opencode",
	"dsh":                           "dsh",
	"deepseek-harness":              "dsh",
	"cursor":                        "cursor",
	"windsurf":                      "windsurf",
	"codeium-windsurf":              "windsurf",
	"omp":                           "omp",
	"oh-my-pi":                      "omp",
	"gemini":                        "gemini-cli",
	"gemini-cli":                    "gemini-cli",
	"gemini_cli":                    "gemini-cli",
	"@google/gemini-cli":            "gemini-cli",
	"copilot":                       "copilot",
	"github-copilot":                "copilot",
	"gh-copilot":                    "copilot",
	"copilot-cli":                   "copilot",
	"cline":                         "cline",
	"roo":                           "roo-code",
	"roo-code":                      "roo-code",
	"roo_code":                      "roo-code",
	"roocode":                       "roo-code",
	"roo-cline":                     "roo-code",
	"kilo":                          "kilocode",
	"kilocode":                      "kilocode",
	"kilo-code":                     "kilocode",
	"droid":                         "droid",
	"factory":                       "droid",
	"factory-droid":                 "droid",
	"amp":                           "amp",
	"ampcode":                       "amp",
	"amp-code":                      "amp",
	"goose":                         "goose",
	"block-goose":                   "goose",
	"crush":                         "crush",
	"charm-crush":                   "crush",
	"kiro":                          "kiro",
	"kiro-cli":                      "kiro",
	"aws-kiro":                      "kiro",
	"continue":                      "continue",
	"continue-dev":                  "continue",
	"cn":                            "continue",
	"trae":                          "trae",
	"trae-ide":                      "trae",
	"augment":                       "augment",
	"auggie":                        "augment",
	"augment-code":                  "augment",
	"qwen":                          "qwen-code",
	"qwen-code":                     "qwen-code",
	"qwen_code":                     "qwen-code",
	"kimi":                          "kimi-code",
	"kimi-code":                     "kimi-code",
	"kimi_code":                     "kimi-code",
	"kimi-cli":                      "kimi-code",
	"codebuddy":                     "codebuddy",
	"codebuddy-code":                "codebuddy",
	"tencent-codebuddy":             "codebuddy",
	"junie":                         "junie",
	"jetbrains-junie":               "junie",
	"zed":                           "zed",
	"zed-editor":                    "zed",
	"aider":                         "aider",
	"openhands":                     "openhands",
	"open-hands":                    "openhands",
	"hermes":                        "hermes",
	"hermes-agent":                  "hermes",
}

var knownModelProviders = map[string]struct{}{
	"anthropic":    {},
	"claude":       {},
	"openai":       {},
	"google":       {},
	"google-genai": {},
	"google-ai":    {},
	"deepseek":     {},
	"xai":          {},
	"x-ai":         {},
	"meta-llama":   {},
	"meta":         {},
	"mistralai":    {},
	"mistral":      {},
	"cohere":       {},
	"qwen":         {},
	"moonshotai":   {},
	"kimi":         {},
	"zhipu":        {},
	"zai":          {},
	"alibaba":      {},
	"amazon":       {},
	"nvidia":       {},
	"perplexity":   {},
	"minimax":      {},
	"baidu":        {},
	"stepfun":      {},
	"01-ai":        {},
}

var gatewayPrefixes = map[string]struct{}{
	"openrouter": {},
	"bedrock":    {},
	"vertex":     {},
	"azure":      {},
}

// NormalizeHarness strips @version suffixes, lowercases, and maps known
// harness aliases and scoped npm package names to canonical harness IDs.
func NormalizeHarness(raw string) string {
	base := strings.ToLower(harnessBase(raw))
	if base == "" {
		return ""
	}
	if canonical, ok := harnessAliases[base]; ok {
		return canonical
	}
	return base
}

func isKnownHarness(raw string) bool {
	base := strings.ToLower(harnessBase(raw))
	if base == "" {
		return false
	}
	_, ok := harnessAliases[base]
	return ok
}

// NormalizeModel canonicalizes model strings: trims whitespace, lowercases,
// normalizes slash spacing, unwraps gateway prefixes when followed by a known
// provider, maps provider aliases, and prepends unambiguous first-party providers.
func NormalizeModel(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}

	if strings.Contains(s, "/") {
		parts := strings.Split(s, "/")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		s = strings.Join(parts, "/")
	}

	// Unwrap aggregator/gateway prefixes when followed by <known-provider>/<model>.
	for {
		firstSlash := strings.IndexByte(s, '/')
		if firstSlash <= 0 {
			break
		}
		gw := s[:firstSlash]
		if _, isGateway := gatewayPrefixes[gw]; !isGateway {
			break
		}
		rest := s[firstSlash+1:]
		secondSlash := strings.IndexByte(rest, '/')
		if secondSlash <= 0 {
			break
		}
		nextProvider := rest[:secondSlash]
		if _, isKnown := knownModelProviders[nextProvider]; !isKnown {
			break
		}
		s = rest
	}

	if slashIdx := strings.IndexByte(s, '/'); slashIdx > 0 {
		provider := s[:slashIdx]
		rest := s[slashIdx+1:]
		if canonicalProvider := canonicalProviderAlias(provider); canonicalProvider != provider {
			s = canonicalProvider + "/" + rest
		}
		return s
	}

	// No provider prefix: prepend unambiguous first-party provider.
	switch {
	case strings.HasPrefix(s, "claude-"):
		return "anthropic/" + s
	case strings.HasPrefix(s, "gpt-"),
		s == "o1", strings.HasPrefix(s, "o1-"),
		s == "o3", strings.HasPrefix(s, "o3-"),
		s == "o4", strings.HasPrefix(s, "o4-"):
		return "openai/" + s
	case strings.HasPrefix(s, "gemini-"):
		return "google/" + s
	case strings.HasPrefix(s, "deepseek-"):
		return "deepseek/" + s
	case strings.HasPrefix(s, "grok-"):
		return "xai/" + s
	default:
		return s
	}
}

func canonicalProviderAlias(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "x-ai":
		return "xai"
	case "claude":
		return "anthropic"
	case "google-genai", "google-ai", "gemini":
		return "google"
	default:
		return strings.ToLower(strings.TrimSpace(provider))
	}
}

// ValidateModelID validates that model follows `<provider>/<model-id>` with
// >=2 non-empty segments, no whitespace, and valid token characters.
func ValidateModelID(model string) error {
	if model == "" {
		return errors.New("model ID cannot be empty")
	}
	if strings.ContainsAny(model, " \t\r\n") {
		return fmt.Errorf("model ID %q must not contain whitespace", model)
	}
	if !strings.Contains(model, "/") {
		return fmt.Errorf("model ID %q must use <provider>/<model-id> format", model)
	}

	segments := strings.Split(model, "/")
	if len(segments) < 2 {
		return fmt.Errorf("model ID %q must use <provider>/<model-id> format", model)
	}
	for _, seg := range segments {
		if seg == "" {
			return fmt.Errorf("model ID %q contains an empty path segment", model)
		}
		if !isValidModelSegment(seg) {
			return fmt.Errorf("model ID %q contains invalid characters in segment %q", model, seg)
		}
	}
	return nil
}

func isValidModelSegment(seg string) bool {
	if seg == "" {
		return false
	}
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		isLower := c >= 'a' && c <= 'z'
		isUpper := c >= 'A' && c <= 'Z'
		isDigit := c >= '0' && c <= '9'
		isPunct := c == '-' || c == '_' || c == '.' || c == ':' || c == '+' || c == '@'
		if i == 0 && !isLower && !isUpper && !isDigit {
			return false
		}
		if !isLower && !isUpper && !isDigit && !isPunct {
			return false
		}
	}
	return true
}

const maxSanitizedLen = 128

// hasForbiddenRawChars rejects CR/LF, other ASCII control characters (except horizontal tab),
// and angle brackets before whitespace trimming so trailing newlines or angle brackets
// from untrusted inputs cannot slip past sanitization.
func hasForbiddenRawChars(raw string) bool {
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c == '<' || c == '>' || c == 0x7f || (c < 0x20 && c != '\t') {
			return true
		}
	}
	return false
}

// SanitizeToken validates an untrusted external token (such as a tool name or identifier).
// It trims surrounding horizontal whitespace, enforces 1..128 bytes with no whitespace,
// CR/LF, angle brackets, or control characters, and checks isValidProvenanceModelToken.
func SanitizeToken(raw string) (string, bool) {
	if hasForbiddenRawChars(raw) {
		return "", false
	}
	s := strings.TrimSpace(raw)
	if len(s) == 0 || len(s) > maxSanitizedLen {
		return "", false
	}
	if !isValidProvenanceModelToken(s) {
		return "", false
	}
	return s, true
}

// SanitizeModel validates and canonicalizes an untrusted external model string.
// It rejects control characters, whitespace, angle brackets, and values >128 bytes,
// normalizes via NormalizeModel, and validates with ValidateModelID (when '/' is present)
// or isValidProvenanceModelToken.
func SanitizeModel(raw string) (string, bool) {
	if hasForbiddenRawChars(raw) {
		return "", false
	}
	s := strings.TrimSpace(raw)
	if len(s) == 0 || len(s) > maxSanitizedLen {
		return "", false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '<' || c == '>' || c < 0x20 || c == 0x7f {
			return "", false
		}
	}

	norm := NormalizeModel(s)
	if len(norm) == 0 || len(norm) > maxSanitizedLen {
		return "", false
	}
	if strings.Contains(norm, "/") {
		if err := ValidateModelID(norm); err != nil {
			return "", false
		}
		return norm, true
	}
	if !isValidProvenanceModelToken(norm) {
		return "", false
	}
	return norm, true
}

// SanitizeHarness validates and canonicalizes an untrusted external harness string
// ("name" or "name@ver"). It enforces <=128 bytes and safe token characters, normalizes
// the base harness via NormalizeHarness, and preserves a valid "@ver" suffix when present.
func SanitizeHarness(raw string) (string, bool) {
	if hasForbiddenRawChars(raw) {
		return "", false
	}
	s := strings.TrimSpace(raw)
	if len(s) == 0 || len(s) > maxSanitizedLen {
		return "", false
	}

	rawBase := s
	ver := ""
	if idx := strings.LastIndexByte(s, '@'); idx > 0 {
		rawBase = s[:idx]
		ver = s[idx+1:]
		if ver == "" || strings.ContainsAny(ver, "@/") || !isValidProvenanceModelToken(ver) {
			return "", false
		}
	}

	if rawBase == "" || strings.Contains(rawBase[1:], "@") {
		return "", false
	}
	if !isValidProvenanceModelToken(rawBase) {
		if !(strings.HasPrefix(rawBase, "@") && isKnownHarness(rawBase)) {
			return "", false
		}
	}

	normBase := NormalizeHarness(rawBase)
	if normBase == "" || !isValidProvenanceModelToken(normBase) {
		return "", false
	}

	out := normBase
	if ver != "" {
		out = normBase + "@" + ver
	}
	if len(out) > maxSanitizedLen || !isValidProvenanceModelToken(out) {
		return "", false
	}
	return out, true
}
