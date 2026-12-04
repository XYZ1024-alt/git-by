package probe

import (
	"strings"

	"github.com/XYZ1024-alt/git-by/internal/provenance"
)

type procMatch struct {
	harness        string
	source         string
	isCLI          bool
	isIDE          bool
	scriptArgIndex int
}

type envRule struct {
	key        string
	harness    string
	isBoolFlag bool
}

var cliEnvRules = []envRule{
	{key: "CLAUDECODE", harness: "claude-code", isBoolFlag: true},
	{key: "CLAUDE_CODE_SESSION_ID", harness: "claude-code"},
	{key: "CLAUDE_CODE_ENTRYPOINT", harness: "claude-code"},
	{key: "CODEX_THREAD_ID", harness: "codex"},
	{key: "CODEX_SANDBOX", harness: "codex"},
	{key: "CODEX_CI", harness: "codex", isBoolFlag: true},
	{key: "GEMINI_CLI", harness: "gemini-cli", isBoolFlag: true},
	{key: "OPENCODE", harness: "opencode", isBoolFlag: true},
	{key: "OPENCODE_SESSION_ID", harness: "opencode"},
	{key: "OPENCODE_MODEL", harness: "opencode"},
	{key: "OMP_MODEL", harness: "omp"},
	{key: "PI_SESSION_FILE", harness: "pi"},
	{key: "PI_SESSION_ID", harness: "pi"},
	{key: "PI_CODING_AGENT", harness: "pi", isBoolFlag: true},
	{key: "PI_MODEL", harness: "pi"},
	{key: "AIDER_MODEL", harness: "aider"},
}

var antigravityEnvRules = []envRule{
	{key: "ANTIGRAVITY_AGENT", harness: "antigravity", isBoolFlag: true},
	{key: "ANTIGRAVITY_CONVERSATION_ID", harness: "antigravity"},
}

var guiIDEEnvRules = []envRule{
	{key: "ANTIGRAVITY_AGENT", harness: "antigravity", isBoolFlag: true},
	{key: "ANTIGRAVITY_CONVERSATION_ID", harness: "antigravity"},
	{key: "CURSOR_TRACE_ID", harness: "cursor"},
	{key: "CURSOR_AGENT", harness: "cursor", isBoolFlag: true},
	{key: "WINDSURF_AGENT", harness: "windsurf", isBoolFlag: true},
}

var harnessModelEnvKeys = map[string][]string{
	"claude-code": {"ANTHROPIC_MODEL", "CLAUDE_MODEL"},
	"codex":       {"CODEX_MODEL", "OPENAI_MODEL"},
	"gemini-cli":  {"GEMINI_MODEL"},
	"opencode":    {"OPENCODE_MODEL"},
	"omp":         {"OMP_MODEL", "PI_MODEL"},
	"pi":          {"OMP_MODEL", "PI_MODEL"},
	"aider":       {"AIDER_MODEL"},
}

var cliBinaryToHarness = map[string]string{
	"agy":             "agy",
	"antigravity-cli": "agy",
	"claude":          "claude-code",
	"claude-code":     "claude-code",
	"codex":           "codex",
	"codex-cli":       "codex",
	"gemini":          "gemini-cli",
	"gemini-cli":      "gemini-cli",
	"opencode":        "opencode",
	"open-code":       "opencode",
	"pi":              "pi",
	"pi-coding-agent": "pi",
	"pi-agent":        "pi",
	"omp":             "omp",
	"oh-my-pi":        "omp",
	"aider":           "aider",
	"aider-chat":      "aider",
	"goose":           "goose",
	"crush":           "crush",
	"droid":           "droid",
	"factory-droid":   "droid",
	"amp":             "amp",
	"ampcode":         "amp",
	"qwen":            "qwen-code",
	"qwen-code":       "qwen-code",
	"kimi":            "kimi-code",
	"kimi-code":       "kimi-code",
	"kimi-cli":        "kimi-code",
	"dsh":             "dsh",
	"openhands":       "openhands",
	"hermes":          "hermes",
	"hermes-agent":    "hermes",
}

type scriptPattern struct {
	substr  string
	harness string
	label   string
}

var cliScriptPathPatterns = []scriptPattern{
	{substr: "@anthropic-ai/claude-code", harness: "claude-code", label: "claude"},
	{substr: "/claude-code/", harness: "claude-code", label: "claude"},
	{substr: "@openai/codex", harness: "codex", label: "codex"},
	{substr: "/codex-cli/", harness: "codex", label: "codex"},
	{substr: "@google/gemini-cli", harness: "gemini-cli", label: "gemini"},
	{substr: "/gemini-cli/", harness: "gemini-cli", label: "gemini"},
	{substr: "/opencode/", harness: "opencode", label: "opencode"},
	{substr: "/opencode-ai/", harness: "opencode", label: "opencode"},
	{substr: "@oh-my-pi/", harness: "omp", label: "omp"},
	{substr: "/oh-my-pi/", harness: "omp", label: "omp"},
	{substr: "@mariozechner/pi-coding-agent", harness: "pi", label: "pi"},
	{substr: "/pi-coding-agent/", harness: "pi", label: "pi"},
	{substr: "/aider-chat/", harness: "aider", label: "aider"},
	{substr: "/aider/", harness: "aider", label: "aider"},
	{substr: "/block-goose/", harness: "goose", label: "goose"},
	{substr: "/charm-crush/", harness: "crush", label: "crush"},
	{substr: "/factory-droid/", harness: "droid", label: "droid"},
	{substr: "@sourcegraph/amp", harness: "amp", label: "amp"},
	{substr: "/ampcode/", harness: "amp", label: "amp"},
	{substr: "@qwen-code/qwen-code", harness: "qwen-code", label: "qwen"},
	{substr: "/qwen-code/", harness: "qwen-code", label: "qwen"},
	{substr: "/kimi-code/", harness: "kimi-code", label: "kimi"},
	{substr: "/kimi-cli/", harness: "kimi-code", label: "kimi"},
	{substr: "/deepseek-harness/", harness: "dsh", label: "dsh"},
	{substr: "/openhands/", harness: "openhands", label: "openhands"},
	{substr: "/hermes-agent/", harness: "hermes", label: "hermes"},
}

type ideExtensionRule struct {
	id      string
	harness string
}

var ideExtensionRules = []ideExtensionRule{
	{id: "saoudrizwan.claude-dev", harness: "cline"},
	{id: "rooveterinaryinc.roo-cline", harness: "roo-code"},
	{id: "kilocode", harness: "kilocode"},
	{id: "github.copilot", harness: "copilot"},
	{id: "continue.", harness: "continue"},
	{id: "augment.", harness: "augment"},
}

// Detect runs the passive detection pipeline (process ancestry, verified env
// fingerprints, and model resolution waterfall) without modifying host state.
func Detect(opts Options) Result {
	lookupEnv := resolveLookupEnv(opts)
	homeDir := resolveHomeDir(opts, lookupEnv)

	var chain []ProcessInfo
	if opts.ProcessChain == nil {
		chain = CollectProcessChain(defaultMaxProcessDepth)
	} else {
		chain = sanitizeProcessChain(opts.ProcessChain, defaultMaxProcessDepth)
	}

	var (
		res             Result
		matchedProc     *ProcessInfo
		matchedIsCLI    bool
		matchedArgIndex int
	)

	// Step 1: Innermost Agent Wins across ancestor process chain.
	for i := range chain {
		if m, ok := matchProcess(chain[i]); ok {
			res.Detected = true
			res.Harness = provenance.NormalizeHarness(m.harness)
			res.HarnessSource = m.source
			matchedProc = &chain[i]
			matchedIsCLI = m.isCLI
			matchedArgIndex = m.scriptArgIndex
			break
		}
	}

	// Step 2: Verified environment fingerprints when process chain had no match.
	if !res.Detected {
		if harness, source, ok := matchEnvRules(cliEnvRules, lookupEnv); ok {
			res.Detected = true
			res.Harness = provenance.NormalizeHarness(harness)
			res.HarnessSource = source
		} else if antigravityEnvLooksLikeCLI(lookupEnv) {
			if _, source, ok := matchEnvRules(antigravityEnvRules, lookupEnv); ok {
				res.Detected = true
				res.Harness = "agy"
				res.HarnessSource = source
			}
		} else if !shouldSuppressGUIEnv(chain) {
			if harness, source, ok := matchEnvRules(guiIDEEnvRules, lookupEnv); ok {
				res.Detected = true
				res.Harness = provenance.NormalizeHarness(harness)
				res.HarnessSource = source
			}
		}
	}

	if !res.Detected || res.Harness == "" {
		return Result{}
	}

	harnessBase := provenance.NormalizeHarness(res.Harness)

	// Model Resolution Waterfall (Steps A through E):

	// Step A: Harness-specific model environment variables.
	if keys, ok := harnessModelEnvKeys[harnessBase]; ok {
		for _, key := range keys {
			val, exists := lookupEnv(key)
			if !exists {
				continue
			}
			var (
				model string
				valid bool
			)
			if harnessBase == "omp" || harnessBase == "pi" {
				provider := resolveOmpOrPiEnvProvider(key, lookupEnv)
				model, valid = sanitizeHarnessModelWithProvider(harnessBase, provider, val)
			} else {
				model, valid = sanitizeHarnessModel(harnessBase, val)
			}
			if valid {
				if harnessBase == "omp" || harnessBase == "pi" {
					if ver := resolveOmpOrPiVersion(harnessBase, homeDir, lookupEnv); ver != "" {
						res.Harness = attachHarnessVersion(res.Harness, ver)
					}
				}
				res.Model = model
				res.ModelSource = "env:" + key
				return res
			}
		}
	}

	// Step B: Nearest matched CLI ancestor's command-line arguments (-m / --model).
	if matchedProc != nil && matchedIsCLI {
		if model, src, ok := extractModelFromArgs(harnessBase, matchedProc.Args, matchedArgIndex); ok {
			if harnessBase == "omp" || harnessBase == "pi" {
				if ver := resolveOmpOrPiVersion(harnessBase, homeDir, lookupEnv); ver != "" {
					res.Harness = attachHarnessVersion(res.Harness, ver)
				}
			}
			res.Model = model
			res.ModelSource = src
			return res
		}
	}

	// Step C: Exact SESSION_ID / THREAD_ID reverse-window session log lookup.
	if sessionRes, ok := resolveSessionModel(harnessBase, homeDir, opts.RepoRoot, lookupEnv); ok {
		if sessionRes.version != "" {
			res.Harness = attachHarnessVersion(res.Harness, sessionRes.version)
		}
		if sessionRes.model != "" {
			res.Model = sessionRes.model
			res.ModelSource = sessionRes.source
			return res
		}
	}

	// Step D: Public static config fallback (64 KiB cap, untrusted input sanitized).
	var cliSubcommand string
	if matchedProc != nil && matchedIsCLI {
		cliSubcommand = extractCLISubcommand(matchedProc.Args, matchedArgIndex)
	}
	if model, src, ok := resolveStaticConfigModel(harnessBase, homeDir, opts.RepoRoot, cliSubcommand, lookupEnv); ok {
		if (harnessBase == "omp" || harnessBase == "pi") && !strings.Contains(res.Harness, "@") {
			if ver := resolveOmpOrPiVersion(harnessBase, homeDir, lookupEnv); ver != "" {
				res.Harness = attachHarnessVersion(res.Harness, ver)
			}
		}
		res.Model = model
		res.ModelSource = src
		return res
	}

	// Step E: Harness-only fallback (empty Model and ModelSource).
	return res
}

func sanitizeHarnessModel(harnessBase, raw string) (string, bool) {
	return sanitizeHarnessModelWithProvider(harnessBase, "", raw)
}

func sanitizeHarnessModelWithProvider(harnessBase, provider, raw string) (string, bool) {
	if containsControlOrLineBreak(raw) {
		return "", false
	}
	trimmed := strings.Trim(raw, " \t")
	if harnessBase == "omp" || harnessBase == "pi" {
		trimmed = stripThinkingLevelSuffix(trimmed)
	}
	if isGenericModelPlaceholder(trimmed) {
		return "", false
	}
	if harnessBase == "claude-code" {
		trimmed = mapClaudeModelAlias(trimmed)
	}
	if provider != "" {
		return sanitizeModelWithProvider(provider, trimmed)
	}
	return sanitizeModel(trimmed)
}

func stripThinkingLevelSuffix(s string) string {
	idx := strings.LastIndexByte(s, ':')
	if idx <= 0 {
		return s
	}
	switch strings.ToLower(s[idx+1:]) {
	case "off", "minimal", "low", "medium", "high", "xhigh", "max":
		return s[:idx]
	default:
		return s
	}
}

func resolveOmpOrPiEnvProvider(modelKey string, lookupEnv func(string) (string, bool)) string {
	keys := []string{"PI_PROVIDER", "OMP_PROVIDER"}
	if modelKey == "OMP_MODEL" {
		keys = []string{"OMP_PROVIDER", "PI_PROVIDER"}
	}
	for _, k := range keys {
		if val, ok := lookupEnv(k); ok && strings.TrimSpace(val) != "" {
			return val
		}
	}
	return ""
}

func piSessionLooksLikeOmp(lookupEnv func(string) (string, bool)) bool {
	if lookupEnv == nil {
		return false
	}
	if sf, ok := lookupEnv("PI_SESSION_FILE"); ok {
		return strings.Contains(strings.ToLower(strings.TrimSpace(sf)), ".omp")
	}
	return false
}

func antigravityEnvLooksLikeCLI(lookupEnv func(string) (string, bool)) bool {
	if lookupEnv == nil {
		return false
	}
	appDir, ok := lookupEnv("ANTIGRAVITY_APP_DATA_DIR")
	if !ok || containsControlOrLineBreak(appDir) {
		return false
	}
	norm := strings.TrimRight(normalizeSlashPathLower(appDir), "/")
	if norm == "" {
		return false
	}
	return pathBaseCrossPlatform(norm) == "antigravity-cli" || strings.Contains(norm, "/antigravity-cli/")
}

func mapClaudeModelAlias(raw string) string {
	switch strings.ToLower(strings.Trim(raw, " \t")) {
	case "opus":
		return "anthropic/claude-opus"
	case "sonnet":
		return "anthropic/claude-sonnet"
	case "haiku":
		return "anthropic/claude-haiku"
	default:
		return raw
	}
}

func matchEnvRules(rules []envRule, lookupEnv func(string) (string, bool)) (harness, source string, ok bool) {
	for _, r := range rules {
		val, exists := lookupEnv(r.key)
		if !exists {
			continue
		}
		trimmed := strings.TrimSpace(val)
		if trimmed == "" {
			continue
		}
		if r.isBoolFlag && isFalseyEnvFlag(trimmed) {
			continue
		}
		harness = r.harness
		if harness == "pi" && piSessionLooksLikeOmp(lookupEnv) {
			harness = "omp"
		}
		return harness, "env:" + r.key, true
	}
	return "", "", false
}

func isFalseyEnvFlag(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "0", "false", "no", "off":
		return true
	default:
		return false
	}
}

// shouldSuppressGUIEnv implements multiplexer de-tainting: if the process chain
// passes through a detached multiplexer daemon (tmux, screen, zellij) and no
// IDE exists in the chain, GUI IDE env vars are ignored as potentially stale.
func shouldSuppressGUIEnv(chain []ProcessInfo) bool {
	if len(chain) == 0 {
		return false
	}
	for i := range chain {
		if m, ok := matchProcess(chain[i]); ok && m.isIDE {
			return false
		}
	}
	for i, p := range chain {
		if !isMultiplexerDaemon(p) {
			continue
		}
		// Detached if PPID <= 1, no parent exists in chain, or parent is init/systemd/launchd.
		if p.PPID <= 1 || i == len(chain)-1 || isInitProcess(chain[i+1]) {
			return true
		}
	}
	return false
}

func isMultiplexerDaemon(p ProcessInfo) bool {
	for _, candidate := range processBaseNames(p) {
		if candidate == "tmux" || strings.HasPrefix(candidate, "tmux:") || candidate == "screen" || candidate == "zellij" {
			return true
		}
	}
	return false
}

func isInitProcess(p ProcessInfo) bool {
	if p.PID == 1 {
		return true
	}
	for _, candidate := range processBaseNames(p) {
		switch candidate {
		case "init", "systemd", "launchd":
			return true
		}
	}
	return false
}

func matchProcess(p ProcessInfo) (procMatch, bool) {
	// 1. Direct CLI agent binary match (check Name and Exe basename).
	for _, candidate := range processBaseNames(p) {
		if harness, ok := cliBinaryToHarness[candidate]; ok {
			return procMatch{
				harness:        harness,
				source:         "process:" + safeProcessLabel(p, candidate),
				isCLI:          true,
				scriptArgIndex: 0,
			}, true
		}
	}

	// 2. Runtime interpreter executing a known CLI agent script/module.
	if interp, ok := runtimeInterpreterKind(p); ok {
		if harness, label, argIdx, ok := matchInterpreterScript(interp, p.Args); ok {
			return procMatch{
				harness:        harness,
				source:         "process:" + label,
				isCLI:          true,
				scriptArgIndex: argIdx,
			}, true
		}
	}

	// 2.5. Antigravity CLI helper/daemon binaries living under antigravity-cli/
	// must map to CLI harness "agy" before generic "antigravity" substring checks.
	if exeNorm := normalizeSlashPathLower(p.Exe); strings.Contains(exeNorm, "/antigravity-cli/") {
		return procMatch{
			harness: "agy",
			source:  "process:" + safeProcessLabel(p, "agy"),
			isCLI:   true,
		}, true
	}

	// 3. AI-native IDE match (binary name, helper, server, or .app bundle).
	if harness, label, ok := matchAINativeIDE(p); ok {
		return procMatch{
			harness: harness,
			source:  "process:" + label,
			isIDE:   true,
		}, true
	}

	// 4. Generic IDE / extension host match ONLY when specific AI extension IDs are present.
	if isGenericIDEOrExtHost(p) {
		if harness, ok := matchIDEExtension(p); ok {
			return procMatch{
				harness: harness,
				source:  "process:" + harness,
				isIDE:   true,
			}, true
		}
	}

	return procMatch{}, false
}

func matchAINativeIDE(p ProcessInfo) (harness, label string, ok bool) {
	for _, base := range processBaseNames(p) {
		switch {
		case base == "antigravity" || base == "antigravity-server" || strings.HasPrefix(base, "antigravity helper"):
			return "antigravity", safeProcessLabel(p, "Antigravity"), true
		case base == "cursor" || base == "cursor-server" || base == "cursor-agent" || strings.HasPrefix(base, "cursor helper"):
			return "cursor", safeProcessLabel(p, "Cursor"), true
		case base == "windsurf" || base == "windsurf-server" || strings.HasPrefix(base, "windsurf helper"):
			return "windsurf", safeProcessLabel(p, "Windsurf"), true
		case base == "trae" || base == "trae-server" || strings.HasPrefix(base, "trae helper"):
			return "trae", safeProcessLabel(p, "Trae"), true
		case base == "kiro" || base == "kiro-cli" || base == "kiro-server" || strings.HasPrefix(base, "kiro helper"):
			return "kiro", safeProcessLabel(p, "Kiro"), true
		}
	}

	exeNorm := normalizeSlashPathLower(p.Exe)
	if exeNorm == "" {
		return "", "", false
	}

	// Match unmistakable application bundle or remote-server install directories.
	switch {
	case strings.Contains(exeNorm, "/antigravity.app/") ||
		strings.Contains(exeNorm, "/.antigravity/") ||
		strings.Contains(exeNorm, "/.antigravity-server/") ||
		strings.Contains(exeNorm, "/antigravity-server/") ||
		(strings.Contains(exeNorm, "language_server") && strings.Contains(exeNorm, "antigravity")):
		return "antigravity", safeProcessLabel(p, "Antigravity"), true
	case strings.Contains(exeNorm, "/cursor.app/") ||
		strings.Contains(exeNorm, "/.cursor-server/") ||
		strings.Contains(exeNorm, "/cursor-server/"):
		return "cursor", safeProcessLabel(p, "Cursor"), true
	case strings.Contains(exeNorm, "/windsurf.app/") ||
		strings.Contains(exeNorm, "/.windsurf-server/") ||
		strings.Contains(exeNorm, "/windsurf-server/"):
		return "windsurf", safeProcessLabel(p, "Windsurf"), true
	case strings.Contains(exeNorm, "/trae.app/") ||
		strings.Contains(exeNorm, "/.trae-server/") ||
		strings.Contains(exeNorm, "/trae-server/"):
		return "trae", safeProcessLabel(p, "Trae"), true
	case strings.Contains(exeNorm, "/kiro.app/") ||
		strings.Contains(exeNorm, "/.kiro-server/") ||
		strings.Contains(exeNorm, "/kiro-server/"):
		return "kiro", safeProcessLabel(p, "Kiro"), true
	}

	return "", "", false
}

func isGenericIDEOrExtHost(p ProcessInfo) bool {
	for _, base := range processBaseNames(p) {
		switch base {
		case "code", "code-insiders", "code-oss", "codium", "vscodium", "code-server",
			"idea", "idea64", "goland", "goland64", "pycharm", "pycharm64",
			"webstorm", "webstorm64", "clion", "clion64", "rider", "rider64",
			"phpstorm", "phpstorm64", "rubymine", "rubymine64", "datagrip", "datagrip64",
			"studio", "studio64", "fleet", "electron", "node", "java", "javaw":
			return true
		}
		if strings.HasPrefix(base, "code helper") || strings.HasPrefix(base, "visual studio code") {
			return true
		}
	}
	exeNorm := normalizeSlashPathLower(p.Exe)
	return strings.Contains(exeNorm, "/extensions/") ||
		strings.Contains(exeNorm, "/plugins/") ||
		strings.Contains(exeNorm, "/visual studio code.app/")
}

func matchIDEExtension(p ProcessInfo) (string, bool) {
	candidates := make([]string, 0, 1+len(p.Args))
	if p.Exe != "" {
		candidates = append(candidates, p.Exe)
	}
	candidates = append(candidates, p.Args...)

	for _, raw := range candidates {
		norm := normalizeSlashPathLower(raw)
		if norm == "" {
			continue
		}
		for _, rule := range ideExtensionRules {
			if containsExtensionID(norm, rule.id) {
				return rule.harness, true
			}
		}
	}
	return "", false
}

func containsExtensionID(norm, id string) bool {
	idx := strings.Index(norm, id)
	if idx < 0 {
		return false
	}
	// Require a clean token/path boundary before the extension ID to prevent
	// accidental substring matches inside unrelated words.
	if idx > 0 {
		prev := norm[idx-1]
		if (prev >= 'a' && prev <= 'z') || (prev >= '0' && prev <= '9') {
			return false
		}
	}
	return true
}

func runtimeInterpreterKind(p ProcessInfo) (string, bool) {
	for _, base := range processBaseNames(p) {
		switch base {
		case "node", "nodejs", "bun", "deno", "npx", "pnpm", "yarn", "tsx", "ts-node",
			"python", "python3", "pythonw", "py", "uv", "uvx", "pipx", "ruby":
			return base, true
		}
		if strings.HasPrefix(base, "python3.") || strings.HasPrefix(base, "python2.") {
			return "python", true
		}
	}
	return "", false
}

func matchInterpreterScript(interp string, args []string) (harness, label string, argIdx int, ok bool) {
	if len(args) < 2 {
		return "", "", 0, false
	}
	isPackageRunner := interp == "npx" || interp == "pnpm" || interp == "yarn" || interp == "uv" || interp == "uvx" || interp == "pipx"
	checkedPositional := 0
	for i := 1; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		if arg == "" {
			continue
		}
		if arg == "--" {
			break
		}
		// Inline code flags never run an agent script; stop inspecting.
		if arg == "-e" || arg == "--eval" || arg == "-c" || arg == "--print" || (!isPackageRunner && arg == "-p") {
			return "", "", 0, false
		}
		// Python -m <module>
		if arg == "-m" && i+1 < len(args) {
			mod := strings.ToLower(strings.TrimSpace(args[i+1]))
			if dot := strings.IndexByte(mod, '.'); dot > 0 {
				mod = mod[:dot]
			}
			if h, matched := cliBinaryToHarness[mod]; matched {
				return h, mod, i + 1, true
			}
			return "", "", 0, false
		}
		if strings.HasPrefix(arg, "-") {
			// Skip interpreter flags that take a separate argument value.
			if interpreterFlagTakesValue(arg, isPackageRunner) && i+1 < len(args) {
				i++
			}
			continue
		}

		// Package-runner subcommands (e.g. `uv run aider`, `pnpm exec claude`).
		lower := strings.ToLower(arg)
		if checkedPositional == 0 && (lower == "run" || lower == "exec" || lower == "dlx" || lower == "tool") {
			continue
		}

		checkedPositional++
		if h, lbl, matched := matchScriptPathToken(arg); matched {
			return h, lbl, i, true
		}
		// Only inspect the first 2 positional launcher tokens so downstream
		// script arguments (like commit messages or filenames) are never misread.
		if checkedPositional >= 2 {
			break
		}
	}
	return "", "", 0, false
}

func interpreterFlagTakesValue(flag string, isPackageRunner bool) bool {
	if isPackageRunner && flag == "-p" {
		return true
	}
	switch flag {
	case "-r", "--require", "--import", "--loader", "--conditions", "-C", "--cwd",
		"--prefix", "--package", "--python", "--with", "--from":
		return true
	default:
		return false
	}
}

func matchScriptPathToken(tok string) (harness, label string, ok bool) {
	norm := normalizeSlashPathLower(tok)
	if norm == "" {
		return "", "", false
	}

	// Exact scoped npm package names like "@google/gemini-cli" or "@anthropic-ai/claude-code".
	trimmed := strings.TrimPrefix(norm, "/")
	for _, pat := range cliScriptPathPatterns {
		if strings.Contains("/"+trimmed+"/", pat.substr) || strings.Contains(norm, pat.substr) {
			return pat.harness, pat.label, true
		}
	}

	base := stripScriptExt(pathBaseCrossPlatform(norm))
	if h, matched := cliBinaryToHarness[base]; matched {
		return h, base, true
	}
	return "", "", false
}

func extractModelFromArgs(harnessBase string, args []string, startIdx int) (model, source string, ok bool) {
	if len(args) <= 1 {
		return "", "", false
	}
	begin := startIdx + 1
	if begin < 1 {
		begin = 1
	}
	if begin >= len(args) {
		return "", "", false
	}

	var foundModel, foundSource string
	for i := begin; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		switch {
		case arg == "--model" || arg == "-m":
			if i+1 < len(args) {
				next := args[i+1]
				if !strings.HasPrefix(next, "-") {
					if m, valid := sanitizeHarnessModel(harnessBase, next); valid {
						foundModel = m
						foundSource = "arg:" + arg
					}
					i++
				}
			}
		case strings.HasPrefix(arg, "--model="):
			rawVal := strings.TrimPrefix(arg, "--model=")
			if m, valid := sanitizeHarnessModel(harnessBase, rawVal); valid {
				foundModel = m
				foundSource = "arg:--model"
			}
		case strings.HasPrefix(arg, "-m="):
			rawVal := strings.TrimPrefix(arg, "-m=")
			if m, valid := sanitizeHarnessModel(harnessBase, rawVal); valid {
				foundModel = m
				foundSource = "arg:-m"
			}
		}
	}
	if foundModel != "" {
		return foundModel, foundSource, true
	}
	return "", "", false
}

// extractCLISubcommand returns the first non-flag positional token in args
// after startIdx (e.g. `omp --cwd /repo commit` -> "commit"), skipping common
// global flags and their separate option values.
func extractCLISubcommand(args []string, startIdx int) string {
	if len(args) <= 1 {
		return ""
	}
	begin := startIdx + 1
	if begin < 1 {
		begin = 1
	}
	for i := begin; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		if arg == "" {
			continue
		}
		if arg == "--" {
			return ""
		}
		if strings.HasPrefix(arg, "-") {
			if !strings.Contains(arg, "=") && cliGlobalFlagTakesValue(arg) && i+1 < len(args) {
				i++
			}
			continue
		}
		return arg
	}
	return ""
}

func cliGlobalFlagTakesValue(flag string) bool {
	switch flag {
	case "-C", "--cwd", "--dir", "--chdir",
		"-m", "--model", "--provider",
		"--config", "--session", "--session-dir",
		"--thinking", "--profile", "--mode", "--tools",
		"--append-system-prompt", "--system-prompt", "--output-format":
		return true
	default:
		return false
	}
}

func processBaseNames(p ProcessInfo) []string {
	var out []string
	add := func(raw string) {
		b := stripExecExt(strings.ToLower(pathBaseCrossPlatform(raw)))
		if b == "" {
			return
		}
		for _, cur := range out {
			if cur == b {
				return
			}
		}
		out = append(out, b)
	}
	if p.Name != "" {
		add(p.Name)
	}
	if p.Exe != "" {
		add(p.Exe)
	}
	return out
}

func safeProcessLabel(p ProcessInfo, fallback string) string {
	raw := strings.TrimSpace(p.Name)
	if raw == "" && p.Exe != "" {
		raw = pathBaseCrossPlatform(p.Exe)
	}
	raw = stripExecExtPreserveCase(pathBaseCrossPlatform(raw))
	if raw == "" || len(raw) > 64 || containsControlOrLineBreak(raw) || strings.ContainsAny(raw, " \t<>") {
		return fallback
	}
	return raw
}

func stripExecExtPreserveCase(base string) string {
	lower := strings.ToLower(base)
	for _, ext := range []string{".exe", ".cmd", ".bat", ".com", ".sh"} {
		if strings.HasSuffix(lower, ext) {
			return base[:len(base)-len(ext)]
		}
	}
	return base
}

func normalizeSlashPathLower(p string) string {
	s := strings.TrimSpace(p)
	if s == "" {
		return ""
	}
	return strings.ToLower(strings.ReplaceAll(s, "\\", "/"))
}

func pathBaseCrossPlatform(p string) string {
	s := strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
	s = strings.TrimRight(s, "/")
	if s == "" {
		return ""
	}
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 {
		return s[idx+1:]
	}
	return s
}

func stripExecExt(baseLower string) string {
	for _, ext := range []string{".exe", ".cmd", ".bat", ".com", ".sh"} {
		if strings.HasSuffix(baseLower, ext) {
			return strings.TrimSuffix(baseLower, ext)
		}
	}
	return baseLower
}

func stripScriptExt(baseLower string) string {
	for _, ext := range []string{".js", ".mjs", ".cjs", ".ts", ".mts", ".py", ".exe", ".cmd", ".bat", ".ps1", ".sh"} {
		if strings.HasSuffix(baseLower, ext) {
			return strings.TrimSuffix(baseLower, ext)
		}
	}
	return baseLower
}
