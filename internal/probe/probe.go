// Package probe implements zero-intrusion passive AI agent and model detection
// using process-tree ancestry, verified environment fingerprints, exact
// session-ID log lookup, and sanitized static config fallback.
package probe

import (
	"os"
	"strings"
	"time"

	"github.com/XYZ1024-alt/git-by/internal/provenance"
)

const (
	defaultMaxProcessDepth = 16
	pidReuseTolerance      = int64(2 * time.Second)
	maxSanitizedTokenLen   = 128
	maxVersionLen          = 64
)

// ProcessInfo describes a process node in an ancestor chain.
type ProcessInfo struct {
	PID               int
	PPID              int
	StartTimeUnixNano int64    // 0 if unavailable; monotonic/epoch comparable units per OS
	Name              string   // base executable name, e.g. "claude", "Antigravity.exe"
	Exe               string   // full path if available
	Args              []string // command line argv if available
}

// Options configures passive environment and process-tree probing.
type Options struct {
	LookupEnv    func(string) (string, bool) // nil defaults to os.LookupEnv
	HomeDir      string                      // optional override; empty resolves from HOME/USERPROFILE/os.UserHomeDir
	RepoRoot     string                      // optional repository top-level dir for repo-local static configs
	ProcessChain []ProcessInfo               // optional injected ancestor chain (nearest parent first) for deterministic tests; nil collects live chain starting from os.Getppid()
}

// Result holds the detected AI harness and optional resolved model with
// non-sensitive source metadata (keys/names/paths only, never raw env values).
type Result struct {
	Detected      bool
	Harness       string // canonical harness ID (e.g. "claude-code", "codex", "antigravity", "cursor") or with @version when safely discovered
	HarnessSource string // e.g. "process:claude", "env:ANTIGRAVITY_AGENT" — KEY/NAME ONLY, NEVER INCLUDE ENV VALUES!
	Model         string // canonical "<provider>/<model-id>" or sanitized model token, empty on harness-only fallback
	ModelSource   string // e.g. "env:ANTHROPIC_MODEL", "arg:--model", "session:CLAUDE_CODE_SESSION_ID", "config:~/.claude/settings.json", ""
}

func resolveLookupEnv(opts Options) func(string) (string, bool) {
	if opts.LookupEnv != nil {
		return opts.LookupEnv
	}
	return os.LookupEnv
}

func resolveHomeDir(opts Options, lookupEnv func(string) (string, bool)) string {
	if h := strings.TrimSpace(opts.HomeDir); h != "" {
		return h
	}
	if h, ok := lookupEnv("HOME"); ok && strings.TrimSpace(h) != "" {
		return strings.TrimSpace(h)
	}
	if h, ok := lookupEnv("USERPROFILE"); ok && strings.TrimSpace(h) != "" {
		return strings.TrimSpace(h)
	}
	// Only fall back to host OS home dir when using the live environment,
	// keeping tests with an injected LookupEnv isolated from the host.
	if opts.LookupEnv == nil {
		if h, err := os.UserHomeDir(); err == nil && strings.TrimSpace(h) != "" {
			return strings.TrimSpace(h)
		}
	}
	return ""
}

// isPIDReused reports whether parent started significantly later than child,
// indicating the original parent exited and the OS recycled its PID.
func isPIDReused(child, parent ProcessInfo) bool {
	return child.StartTimeUnixNano > 0 &&
		parent.StartTimeUnixNano > 0 &&
		parent.StartTimeUnixNano > child.StartTimeUnixNano+pidReuseTolerance
}

// sanitizeProcessChain applies depth limiting, cycle protection, and PID-reuse
// cutoff to an ancestor chain ordered nearest-parent-first.
func sanitizeProcessChain(chain []ProcessInfo, maxDepth int) []ProcessInfo {
	if len(chain) == 0 || maxDepth <= 0 {
		return nil
	}
	limit := len(chain)
	if limit > maxDepth {
		limit = maxDepth
	}
	out := make([]ProcessInfo, 0, limit)
	seen := make(map[int]struct{}, limit)
	for i := 0; i < limit; i++ {
		cur := chain[i]
		if cur.PID > 0 {
			if _, dup := seen[cur.PID]; dup {
				break
			}
			seen[cur.PID] = struct{}{}
		}
		if len(out) > 0 && isPIDReused(out[len(out)-1], cur) {
			break
		}
		out = append(out, cur)
	}
	return out
}

// sanitizeModel strictly validates and canonicalizes an untrusted model string.
// It rejects control characters, whitespace, angle brackets, overly long tokens,
// and malformed provider/model IDs.
func sanitizeModel(raw string) (string, bool) {
	if containsControlOrLineBreak(raw) {
		return "", false
	}
	s := strings.Trim(raw, " \t")
	if len(s) == 0 || len(s) > maxSanitizedTokenLen {
		return "", false
	}
	if !isSafeModelToken(s) {
		return "", false
	}
	normalized := provenance.NormalizeModel(s)
	if len(normalized) == 0 || len(normalized) > maxSanitizedTokenLen {
		return "", false
	}
	if !isSafeModelToken(normalized) {
		return "", false
	}
	if strings.Contains(normalized, "/") {
		if err := provenance.ValidateModelID(normalized); err != nil {
			return "", false
		}
	}
	return normalized, true
}

// sanitizeModelWithProvider optionally qualifies a bare model name with a
// validated provider prefix before running standard model sanitization.
func sanitizeModelWithProvider(provider, rawModel string) (string, bool) {
	if containsControlOrLineBreak(rawModel) {
		return "", false
	}
	m := strings.Trim(rawModel, " \t")
	if m == "" {
		return "", false
	}
	if !strings.Contains(m, "/") && !containsControlOrLineBreak(provider) {
		p := strings.Trim(provider, " \t")
		if p != "" && isSafeProviderToken(p) {
			if combined, ok := sanitizeModel(p + "/" + m); ok {
				return combined, true
			}
		}
	}
	return sanitizeModel(m)
}

// sanitizeVersion validates a discovered harness CLI version token for safe
// attachment as "<harness>@<version>".
func sanitizeVersion(raw string) (string, bool) {
	if containsControlOrLineBreak(raw) {
		return "", false
	}
	s := strings.Trim(raw, " \t")
	if len(s) == 0 || len(s) > maxVersionLen {
		return "", false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		isPunct := c == '.' || c == '-' || c == '_' || c == '+'
		if i == 0 && !isAlphaNum {
			return "", false
		}
		if !isAlphaNum && !isPunct {
			return "", false
		}
	}
	return s, true
}

// attachHarnessVersion appends @version to a canonical harness ID when valid
// and within the overall token length cap.
func attachHarnessVersion(harness, rawVersion string) string {
	if harness == "" || strings.Contains(harness, "@") {
		return harness
	}
	ver, ok := sanitizeVersion(rawVersion)
	if !ok {
		return harness
	}
	combined := harness + "@" + ver
	if len(combined) > maxSanitizedTokenLen {
		return harness
	}
	return combined
}

// isSafeSessionToken ensures session/thread IDs contain only safe identifier
// characters and cannot inject path separators or glob wildcards.
func isSafeSessionToken(raw string) bool {
	if len(raw) == 0 || len(raw) > maxSanitizedTokenLen {
		return false
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func containsControlOrLineBreak(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\r' || c == '\n' || c == 0 || (c < 0x20 && c != '\t') || c == 0x7f {
			return true
		}
	}
	return false
}

func isSafeModelToken(tok string) bool {
	if len(tok) == 0 || len(tok) > maxSanitizedTokenLen {
		return false
	}
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		isPunct := c == '.' || c == '_' || c == ':' || c == '+' || c == '/' || c == '@' || c == '-'
		if i == 0 && !isAlphaNum {
			return false
		}
		if !isAlphaNum && !isPunct {
			return false
		}
	}
	return true
}

func isSafeProviderToken(tok string) bool {
	if len(tok) == 0 || len(tok) > 64 {
		return false
	}
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		isPunct := c == '-' || c == '_' || c == '.'
		if i == 0 && !isAlphaNum {
			return false
		}
		if !isAlphaNum && !isPunct {
			return false
		}
	}
	return true
}

func isGenericModelPlaceholder(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "default", "auto", "none", "null":
		return true
	default:
		return false
	}
}
