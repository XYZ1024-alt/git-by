package provenance

import (
	"fmt"
	"strings"
)

// ViolationRule identifies a specific provenance compliance check rule.
type ViolationRule string

const (
	RuleAICoAuthoredBy      ViolationRule = "ai-co-authored-by"
	RuleAISignedOffBy       ViolationRule = "ai-signed-off-by"
	RuleInvalidModelID      ViolationRule = "invalid-model-id"
	RuleEmptyTrailer        ViolationRule = "empty-trailer"
	RuleDuplicateTrailer    ViolationRule = "duplicate-trailer"
	RuleAssistedByMismatch  ViolationRule = "assisted-by-mismatch"
	RuleHarnessMismatch     ViolationRule = "harness-mismatch"
	RuleAuthorModelMismatch ViolationRule = "author-model-mismatch"
	RuleMissingProvenance   ViolationRule = "missing-provenance"
	RuleMissingTrailersOnAI ViolationRule = "missing-trailers-on-ai"
	RuleMissingHarness      ViolationRule = "missing-harness"
	RuleMissingReviewer     ViolationRule = "missing-reviewer"
	RuleDisallowedProvider  ViolationRule = "disallowed-provider"
	RuleDisallowedModel     ViolationRule = "disallowed-model"
	RuleDisallowedHarness   ViolationRule = "disallowed-harness"
	RuleMissingRequiredTool ViolationRule = "missing-required-tool"
)

// CommitCheckInput provides commit metadata for compliance verification.
type CommitCheckInput struct {
	Hash        string
	Subject     string
	AuthorName  string
	AuthorEmail string
	Body        string
}

// CheckPolicy configures optional team-level provenance rules (`by.check.*`).
type CheckPolicy struct {
	RequireProvenance   bool
	RequireTrailersOnAI bool
	RequireHarness      bool
	RequireReviewer     bool
	AllowedProviders    []string
	AllowedModels       []string
	AllowedHarnesses    []string
	RequiredTools       []string
}

// Violation describes a single provenance compliance failure on a commit.
type Violation struct {
	CommitHash string
	Rule       ViolationRule
	Trailer    string
	Message    string
}

// CheckCommitCompliance validates a commit against core provenance invariants
// and optional CheckPolicy team rules.
func CheckCommitCompliance(input CommitCheckInput, policy CheckPolicy) []Violation {
	attr := ParseCommitAttribution(input.AuthorName, input.Body)
	var violations []Violation

	add := func(rule ViolationRule, trailer string, msg string) {
		violations = append(violations, Violation{
			CommitHash: input.Hash,
			Rule:       rule,
			Trailer:    trailer,
			Message:    msg,
		})
	}

	// 1. Forbidden AI Co-authored-by / Signed-off-by trailers.
	for _, val := range attr.CoAuthoredBy {
		if isAICoAuthorIdentity(val, attr) {
			add(RuleAICoAuthoredBy, "Co-authored-by", fmt.Sprintf("AI identity not allowed in Co-authored-by: %q", val))
		}
	}
	for _, val := range attr.SignedOffBy {
		if isAICoAuthorIdentity(val, attr) {
			add(RuleAISignedOffBy, "Signed-off-by", fmt.Sprintf("AI identity not allowed in Signed-off-by: %q", val))
		}
	}

	// 2. Empty trailers, duplicate scalar X-Agent-* trailers, and model ID validity.
	scalarSeen := make(map[string]int)
	hasAnyXAgent := false
	for _, tr := range attr.Trailers {
		keyLower := strings.ToLower(tr.Key)
		val := strings.TrimSpace(tr.Value)
		isManaged := keyLower == "assisted-by" || strings.HasPrefix(keyLower, "x-agent-")
		if !isManaged {
			continue
		}
		if strings.HasPrefix(keyLower, "x-agent-") {
			hasAnyXAgent = true
		}
		if val == "" {
			add(RuleEmptyTrailer, tr.Key, fmt.Sprintf("trailer %s must not be empty", tr.Key))
			continue
		}

		switch keyLower {
		case "x-agent-orchestrator", "x-agent-planner", "x-agent-reviewer", "x-agent-committer", "x-agent-harness":
			scalarSeen[keyLower]++
			if scalarSeen[keyLower] > 1 {
				add(RuleDuplicateTrailer, tr.Key, fmt.Sprintf("duplicate %s trailer", tr.Key))
			}
		}

		switch keyLower {
		case "x-agent-orchestrator", "x-agent-planner", "x-agent-reviewer", "x-agent-committer":
			if err := ValidateModelID(val); err != nil {
				add(RuleInvalidModelID, tr.Key, fmt.Sprintf("invalid model ID in %s: %v", tr.Key, err))
			}
		case "x-agent-implementer":
			parts := strings.Split(val, ",")
			for _, p := range parts {
				m := strings.TrimSpace(p)
				if m == "" {
					add(RuleInvalidModelID, tr.Key, fmt.Sprintf("empty model ID entry in %s", tr.Key))
					continue
				}
				if err := ValidateModelID(m); err != nil {
					add(RuleInvalidModelID, tr.Key, fmt.Sprintf("invalid model ID in %s: %v", tr.Key, err))
				}
			}
		}
	}

	primaryFull, _ := attr.Metadata.PrimaryModel()
	for _, entry := range attr.AssistedBy {
		if strings.TrimSpace(entry.Raw) == "" {
			continue // already reported as RuleEmptyTrailer
		}
		if entry.Model == "" {
			if primaryFull == "" && isValidHarnessOnlyAssistedBy(entry) {
				continue
			}
			add(RuleInvalidModelID, "Assisted-by", fmt.Sprintf("Assisted-by missing model ID: %q", entry.Raw))
			continue
		}
		if strings.Contains(entry.Model, "/") {
			if err := ValidateModelID(entry.Model); err != nil {
				add(RuleInvalidModelID, "Assisted-by", fmt.Sprintf("invalid model ID in Assisted-by: %v", err))
			}
		} else if !isValidProvenanceModelToken(entry.Model) {
			add(RuleInvalidModelID, "Assisted-by", fmt.Sprintf("invalid model token %q in Assisted-by", entry.Model))
		}
	}

	// 3. X-Agent-* vs Assisted-by consistency.
	if primaryFull != "" && len(attr.AssistedBy) == 0 {
		add(RuleAssistedByMismatch, "Assisted-by", fmt.Sprintf("missing Assisted-by trailer for primary model %q", primaryFull))
	} else if primaryFull != "" && len(attr.AssistedBy) > 0 {
		declaredModels := collectXAgentRoleModels(attr.Metadata)
		matchedPrimary := false
		for _, entry := range attr.AssistedBy {
			if entry.Model == "" {
				continue
			}
			if modelsEquivalent(entry.Model, primaryFull) {
				matchedPrimary = true
			}
			matchedAnyRole := false
			for _, dm := range declaredModels {
				if modelsEquivalent(entry.Model, dm) {
					matchedAnyRole = true
					break
				}
			}
			if !matchedAnyRole {
				add(RuleAssistedByMismatch, "Assisted-by", fmt.Sprintf("Assisted-by model %q does not match any X-Agent-* role model", entry.Model))
			}
		}
		if !matchedPrimary {
			add(RuleAssistedByMismatch, "Assisted-by", fmt.Sprintf("no Assisted-by trailer matches primary model %q", primaryFull))
		}
	}

	// Harness consistency between X-Agent-Harness and Assisted-by.
	if attr.Metadata.Harness != "" && len(attr.AssistedBy) > 0 {
		wantHarness := NormalizeHarness(attr.Metadata.Harness)
		for _, entry := range attr.AssistedBy {
			if entry.Harness == "" {
				add(RuleHarnessMismatch, "X-Agent-Harness", fmt.Sprintf("X-Agent-Harness is %q but Assisted-by %q has no harness prefix", attr.Metadata.Harness, entry.Raw))
				continue
			}
			if NormalizeHarness(entry.Harness) != wantHarness {
				add(RuleHarnessMismatch, "X-Agent-Harness", fmt.Sprintf("Assisted-by harness %q conflicts with X-Agent-Harness %q", entry.Harness, attr.Metadata.Harness))
			}
		}
	} else if attr.Metadata.Harness == "" && hasAnyXAgent {
		for _, entry := range attr.AssistedBy {
			if entry.Harness != "" {
				add(RuleHarnessMismatch, "X-Agent-Harness", fmt.Sprintf("Assisted-by specifies harness %q but X-Agent-Harness is missing", entry.Harness))
				break
			}
		}
	}

	// 4. Author attribution model/harness vs trailer consistency.
	if attr.AuthorModel != "" {
		if primaryFull != "" {
			if !modelsEquivalent(attr.AuthorModel, primaryFull) {
				add(RuleAuthorModelMismatch, "Author", fmt.Sprintf("author attribution model %q does not match trailer primary model %q", attr.AuthorModel, primaryFull))
			}
		} else if ch := commitHarnessNorm(attr); ch != "" && NormalizeHarness(attr.AuthorModel) != ch {
			add(RuleAuthorModelMismatch, "Author", fmt.Sprintf("author attribution %q does not match commit harness %q", attr.AuthorModel, ch))
		}
	}

	// 5. Policy checks (by.check.*).
	if policy.RequireProvenance && !attr.IsAI {
		add(RuleMissingProvenance, "", "commit lacks AI provenance attribution")
	}

	if policy.RequireTrailersOnAI && attr.IsAI && len(attr.AssistedBy) == 0 && !hasAnyXAgent {
		add(RuleMissingTrailersOnAI, "Assisted-by", "AI-attributed commit is missing provenance trailers")
	}

	if policy.RequireHarness && attr.IsAI {
		hasHarness := strings.TrimSpace(attr.Metadata.Harness) != ""
		if !hasHarness {
			for _, entry := range attr.AssistedBy {
				if entry.Harness != "" {
					hasHarness = true
					break
				}
			}
		}
		if !hasHarness {
			add(RuleMissingHarness, "X-Agent-Harness", "AI commit requires harness attribution")
		}
	}

	if policy.RequireReviewer && attr.IsAI && strings.TrimSpace(attr.Metadata.Reviewer) == "" {
		add(RuleMissingReviewer, "X-Agent-Reviewer", "AI commit requires X-Agent-Reviewer trailer")
	}

	if len(policy.AllowedProviders) > 0 && attr.IsAI {
		allowedProv := make(map[string]struct{}, len(policy.AllowedProviders))
		for _, p := range policy.AllowedProviders {
			cp := canonicalProviderAlias(p)
			if cp != "" {
				allowedProv[cp] = struct{}{}
			}
		}
		for _, m := range effectivePolicyModels(attr) {
			norm := NormalizeModel(m)
			prov := ""
			if idx := strings.IndexByte(norm, '/'); idx > 0 {
				prov = norm[:idx]
			}
			if prov == "" {
				add(RuleDisallowedProvider, "", fmt.Sprintf("model %q has no identifiable provider", m))
				continue
			}
			if _, ok := allowedProv[prov]; !ok {
				add(RuleDisallowedProvider, "", fmt.Sprintf("provider %q (from model %q) is not in allowed providers", prov, m))
			}
		}
	}

	if len(policy.AllowedModels) > 0 && attr.IsAI {
		allowedRaw := make(map[string]struct{}, len(policy.AllowedModels))
		allowedNorm := make(map[string]struct{}, len(policy.AllowedModels))
		for _, am := range policy.AllowedModels {
			t := strings.ToLower(strings.TrimSpace(am))
			if t != "" {
				allowedRaw[t] = struct{}{}
				allowedNorm[NormalizeModel(t)] = struct{}{}
			}
		}
		for _, m := range effectivePolicyModels(attr) {
			lower := strings.ToLower(strings.TrimSpace(m))
			norm := NormalizeModel(m)
			_, okRaw := allowedRaw[lower]
			_, okNorm := allowedNorm[norm]
			if !okRaw && !okNorm {
				add(RuleDisallowedModel, "", fmt.Sprintf("model %q is not in allowed models", m))
			}
		}
	}

	if len(policy.AllowedHarnesses) > 0 && attr.IsAI {
		allowedHar := make(map[string]struct{}, len(policy.AllowedHarnesses))
		for _, ah := range policy.AllowedHarnesses {
			nh := NormalizeHarness(ah)
			if nh != "" {
				allowedHar[nh] = struct{}{}
			}
		}
		for _, h := range effectivePolicyHarnesses(attr) {
			nh := NormalizeHarness(h)
			if _, ok := allowedHar[nh]; !ok {
				add(RuleDisallowedHarness, "X-Agent-Harness", fmt.Sprintf("harness %q is not in allowed harnesses", h))
			}
		}
	}

	if len(policy.RequiredTools) > 0 && attr.IsAI {
		presentTools := make(map[string]struct{}, len(attr.Metadata.Tools))
		for _, tool := range attr.Metadata.Tools {
			lt := strings.ToLower(strings.TrimSpace(tool))
			if lt != "" {
				presentTools[lt] = struct{}{}
			}
		}
		for _, reqTool := range policy.RequiredTools {
			rt := strings.ToLower(strings.TrimSpace(reqTool))
			if rt == "" {
				continue
			}
			if _, ok := presentTools[rt]; !ok {
				add(RuleMissingRequiredTool, "Assisted-by", fmt.Sprintf("missing required verification tool [%s]", reqTool))
			}
		}
	}

	return violations
}

func collectXAgentRoleModels(meta Metadata) []string {
	var models []string
	if meta.Orchestrator != "" {
		models = appendUniqueStrings(models, meta.Orchestrator)
	}
	if meta.Planner != "" {
		models = appendUniqueStrings(models, meta.Planner)
	}
	models = appendUniqueStrings(models, meta.Implementers...)
	if meta.Reviewer != "" {
		models = appendUniqueStrings(models, meta.Reviewer)
	}
	if meta.Committer != "" {
		models = appendUniqueStrings(models, meta.Committer)
	}
	return models
}

func isValidHarnessOnlyAssistedBy(entry AssistedByEntry) bool {
	if entry.Harness == "" || entry.Model != "" {
		return false
	}
	if strings.ContainsAny(entry.Harness, " \t") {
		return false
	}
	if !isValidProvenanceModelToken(entry.Harness) && !isKnownHarness(entry.Harness) {
		return false
	}
	_, withoutTools := extractBracketTools(strings.TrimSpace(entry.Raw))
	cleaned := strings.TrimSpace(stripAngleBrackets(withoutTools))
	if cleaned == "" || strings.HasSuffix(cleaned, ":") {
		return false
	}
	return true
}

func effectivePolicyModels(attr CommitAttribution) []string {
	models := collectXAgentRoleModels(attr.Metadata)
	if len(models) > 0 {
		return models
	}
	for _, entry := range attr.AssistedBy {
		if entry.Model != "" {
			models = appendUniqueStrings(models, entry.Model)
		}
	}
	if len(models) > 0 {
		return models
	}
	if attr.AuthorModel != "" {
		if ch := commitHarnessNorm(attr); ch != "" && NormalizeHarness(attr.AuthorModel) == ch {
			return nil
		}
		return []string{attr.AuthorModel}
	}
	return nil
}

func effectivePolicyHarnesses(attr CommitAttribution) []string {
	if strings.TrimSpace(attr.Metadata.Harness) != "" {
		return []string{strings.TrimSpace(attr.Metadata.Harness)}
	}
	var harnesses []string
	for _, entry := range attr.AssistedBy {
		if entry.Harness != "" {
			harnesses = appendUniqueStrings(harnesses, entry.Harness)
		}
	}
	return harnesses
}

func modelsEquivalent(a, b string) bool {
	ta := strings.TrimSpace(a)
	tb := strings.TrimSpace(b)
	if ta == "" || tb == "" {
		return false
	}
	if ta == tb {
		return true
	}
	if NormalizeModel(ta) == NormalizeModel(tb) {
		return true
	}
	// When either value is an unprefixed short model ID (as in Assisted-by or Author),
	// match by case-insensitive ShortModelID.
	if !strings.Contains(ta, "/") || !strings.Contains(tb, "/") {
		return strings.EqualFold(ShortModelID(ta), ShortModelID(tb))
	}
	return false
}

func isAICoAuthorIdentity(raw string, attr CommitAttribution) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}

	namePart := s
	emailPart := ""
	if lt := strings.IndexByte(s, '<'); lt >= 0 {
		if gt := strings.IndexByte(s[lt+1:], '>'); gt >= 0 {
			emailPart = strings.ToLower(strings.TrimSpace(s[lt+1 : lt+1+gt]))
			namePart = strings.TrimSpace(s[:lt])
		}
	} else if strings.Contains(s, "@") && !strings.ContainsAny(s, " \t") {
		emailPart = strings.ToLower(s)
		namePart = ""
	}
	nameLower := trimQuotesAndSpace(strings.ToLower(namePart))

	// 1. Check email signatures.
	if emailPart != "" {
		local := emailPart
		domain := ""
		if at := strings.LastIndexByte(emailPart, '@'); at >= 0 {
			local = emailPart[:at]
			domain = emailPart[at+1:]
		}
		if strings.Contains(local, "[bot]") {
			return true
		}
		switch domain {
		case "anthropic.com":
			if local == "noreply" || strings.HasPrefix(local, "claude") {
				return true
			}
		case "openai.com":
			if local == "noreply" || strings.Contains(local, "codex") || strings.Contains(local, "gpt") || strings.Contains(local, "openai") {
				return true
			}
		case "cursor.com", "cursor.sh":
			if local == "noreply" || strings.Contains(local, "cursor") || strings.Contains(local, "bot") {
				return true
			}
		case "aider.chat", "devin.ai", "cognition.ai":
			return true
		case "users.noreply.github.com", "github.com":
			if strings.Contains(local, "copilot") {
				return true
			}
		case "google.com":
			if strings.HasPrefix(local, "gemini") {
				return true
			}
		case "codeium.com", "windsurf.ai", "deepseek.com", "x.ai":
			if local == "noreply" || strings.Contains(local, "bot") {
				return true
			}
		}
	}

	// 2. Check display name signatures without false positives on human names like "Jean-Claude".
	if strings.Contains(nameLower, "[bot]") {
		return true
	}
	if nameLower == "claude" || nameLower == "claude code" || strings.Contains(nameLower, "claude code") ||
		nameLower == "devin" || nameLower == "cursor" || nameLower == "gemini" || nameLower == "aider" ||
		nameLower == "gpt" || nameLower == "chatgpt" ||
		nameLower == "cursor agent" || strings.Contains(nameLower, "cursor agent") ||
		nameLower == "cursor bot" || strings.Contains(nameLower, "cursor bot") ||
		nameLower == "gemini cli" || strings.Contains(nameLower, "gemini cli") ||
		nameLower == "google gemini" || strings.Contains(nameLower, "google gemini") {
		return true
	}

	tokens := splitIdentityTokens(nameLower)
	expandedTokens := expandSlashIdentityTokens(tokens)
	if hasAIBrandAndRolePair(expandedTokens) {
		return true
	}
	for _, tok := range tokens {
		if strings.Contains(tok, "/") && ValidateModelID(tok) == nil {
			parts := strings.Split(tok, "/")
			first := canonicalProviderAlias(parts[0])
			if _, ok := knownModelProviders[first]; ok {
				return true
			}
			if _, isGW := gatewayPrefixes[parts[0]]; isGW {
				return true
			}
			for _, seg := range parts {
				switch seg {
				case "claude", "devin", "cursor", "gemini", "aider":
					return true
				}
			}
		}
	}
	for _, tok := range expandedTokens {
		if isKnownAIToken(tok) {
			return true
		}
	}

	// 3. Check against models/harnesses declared in the commit's own trailers.
	for _, m := range collectXAgentRoleModels(attr.Metadata) {
		short := strings.ToLower(ShortModelID(m))
		full := strings.ToLower(m)
		for _, tok := range expandedTokens {
			if tok == short || tok == full {
				return true
			}
		}
	}
	if h := strings.ToLower(strings.TrimSpace(attr.Metadata.Harness)); h != "" {
		hb := strings.ToLower(harnessBase(h))
		nh := NormalizeHarness(h)
		if len(tokens) == 1 || hasAITokenHint(expandedTokens) {
			for _, tok := range expandedTokens {
				if tok == h || tok == hb || tok == nh {
					return true
				}
			}
		}
	}

	return false
}

func trimQuotesAndSpace(s string) string {
	for {
		trimmed := strings.TrimSpace(s)
		trimmed = strings.Trim(trimmed, "\"'")
		trimmed = strings.TrimSpace(trimmed)
		if trimmed == s {
			return trimmed
		}
		s = trimmed
	}
}

func expandSlashIdentityTokens(tokens []string) []string {
	out := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		out = append(out, tok)
		if strings.Contains(tok, "/") {
			for _, part := range strings.Split(tok, "/") {
				if part != "" {
					out = append(out, part)
				}
			}
		}
	}
	return out
}

func isKnownAIToken(tok string) bool {
	switch {
	case tok == "copilot", tok == "codex", tok == "openai", tok == "chatgpt",
		tok == "anthropic", tok == "windsurf",
		tok == "opencode", tok == "kilocode", tok == "roo-code",
		tok == "o3", tok == "o4-mini":
		return true
	case len(tok) > 3 && strings.HasPrefix(tok, "gpt") && tok[3] >= '0' && tok[3] <= '9':
		return true
	case strings.HasPrefix(tok, "claude-"),
		strings.HasPrefix(tok, "gpt-"),
		strings.HasPrefix(tok, "o1-"),
		strings.HasPrefix(tok, "o3-"),
		strings.HasPrefix(tok, "o4-"),
		strings.HasPrefix(tok, "gemini-"),
		strings.HasPrefix(tok, "devin-"),
		strings.HasPrefix(tok, "cursor-"),
		strings.HasPrefix(tok, "aider-"),
		strings.HasPrefix(tok, "deepseek"),
		strings.HasPrefix(tok, "grok-"):
		return true
	default:
		return false
	}
}

func hasAIBrandAndRolePair(tokens []string) bool {
	hasBrand := false
	hasClaude := false
	hasGemini := false
	hasGPT := false
	for _, tok := range tokens {
		switch tok {
		case "claude":
			hasBrand = true
			hasClaude = true
		case "gemini":
			hasBrand = true
			hasGemini = true
		case "gpt":
			hasBrand = true
			hasGPT = true
		case "devin", "cursor", "aider":
			hasBrand = true
		}
	}
	if !hasBrand {
		return false
	}
	if hasAITokenHint(tokens) {
		return true
	}
	if hasClaude {
		for _, tok := range tokens {
			switch tok {
			case "code", "sonnet", "opus", "haiku":
				return true
			}
		}
	}
	if hasGemini {
		for _, tok := range tokens {
			switch tok {
			case "pro", "flash", "ultra", "nano", "cli", "code", "exp":
				return true
			}
			if startsWithDigit(tok) {
				return true
			}
		}
	}
	if hasGPT {
		for _, tok := range tokens {
			switch tok {
			case "pro", "mini", "nano", "turbo", "omni", "astra", "codex":
				return true
			}
			if startsWithDigit(tok) {
				return true
			}
		}
	}
	return false
}

func startsWithDigit(s string) bool {
	return len(s) > 0 && s[0] >= '0' && s[0] <= '9'
}

func hasAITokenHint(tokens []string) bool {
	for _, tok := range tokens {
		switch tok {
		case "bot", "agent", "ai", "cli", "assistant", "copilot", "model":
			return true
		}
	}
	return false
}

func splitIdentityTokens(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		switch r {
		case ' ', '\t', '(', ')', '[', ']', '<', '>', ',', ';', '"', '\'':
			return true
		default:
			return false
		}
	})
}
