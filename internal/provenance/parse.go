package provenance

import (
	"strconv"
	"strings"
)

// AssistedByEntry represents a single parsed Assisted-by trailer line.
type AssistedByEntry struct {
	Raw     string   `json:"raw"`
	Harness string   `json:"harness,omitempty"`
	Model   string   `json:"model,omitempty"`
	Tools   []string `json:"tools,omitempty"`
}

// CommitAttribution holds parsed AI and human provenance extracted from a
// commit's author display name and commit message body.
type CommitAttribution struct {
	Trailers        []Trailer         `json:"trailers,omitempty"`
	Metadata        Metadata          `json:"metadata"`
	AuthorBaseName  string            `json:"author_base_name"`
	AuthorModel     string            `json:"author_model,omitempty"`
	AuthorMultiMore int               `json:"author_multi_more,omitempty"`
	IsAI            bool              `json:"is_ai"`
	PrimaryModel    string            `json:"primary_model,omitempty"`
	AssistedBy      []AssistedByEntry `json:"assisted_by,omitempty"`
	CoAuthoredBy    []string          `json:"co_authored_by,omitempty"`
	SignedOffBy     []string          `json:"signed_off_by,omitempty"`
}

// ParseTrailers extracts the trailing Git trailer block from body in top-to-bottom order.
// Line 0 is inspected so trailers-only commit bodies (such as `git log --format=%b`)
// are parsed accurately.
func ParseTrailers(body string) []Trailer {
	normalized := strings.ReplaceAll(body, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	normalized = strings.TrimRight(normalized, "\n \t")
	if normalized == "" {
		return nil
	}

	lines := strings.Split(normalized, "\n")
	var rev []Trailer
	var cont []string

	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimRight(lines[i], " \t")
		if strings.TrimSpace(line) == "" {
			if len(cont) > 0 {
				return nil
			}
			cont = nil
			break
		}
		if strings.HasPrefix(line, "(cherry picked from commit ") && strings.HasSuffix(line, ")") {
			if len(cont) > 0 {
				return nil
			}
			continue
		}
		if line[0] == ' ' || line[0] == '\t' {
			cont = append([]string{strings.TrimSpace(line)}, cont...)
			continue
		}

		key, val, ok := parseTrailerLine(line)
		if !ok {
			return nil
		}
		if len(cont) > 0 {
			joined := strings.Join(cont, " ")
			if val != "" {
				val = val + " " + joined
			} else {
				val = joined
			}
			cont = nil
		}
		rev = append(rev, Trailer{
			Key:   key,
			Value: val,
		})
	}

	if len(cont) > 0 || len(rev) == 0 {
		return nil
	}
	for l, r := 0, len(rev)-1; l < r; l, r = l+1, r-1 {
		rev[l], rev[r] = rev[r], rev[l]
	}
	return rev
}

// ParseCommitAttribution extracts AI and human provenance from authorName and commit body (%b).
func ParseCommitAttribution(authorName, body string) CommitAttribution {
	trailers := ParseTrailers(body)
	attr := CommitAttribution{
		Trailers:       trailers,
		AuthorBaseName: StripAuthorAttribution(authorName),
	}

	hasExplicitImpl := false
	for _, tr := range trailers {
		keyLower := strings.ToLower(tr.Key)
		val := strings.TrimSpace(tr.Value)

		switch {
		case keyLower == "assisted-by":
			attr.IsAI = true
			entry := parseAssistedByValue(tr.Value)
			attr.AssistedBy = append(attr.AssistedBy, entry)
			if len(entry.Tools) > 0 {
				attr.Metadata.Tools = appendUniqueStrings(attr.Metadata.Tools, entry.Tools...)
			}
		case keyLower == "x-agent-orchestrator":
			attr.IsAI = true
			if val != "" && attr.Metadata.Orchestrator == "" {
				attr.Metadata.Orchestrator = val
			}
		case keyLower == "x-agent-planner":
			attr.IsAI = true
			if val != "" && attr.Metadata.Planner == "" {
				attr.Metadata.Planner = val
			}
		case keyLower == "x-agent-implementer":
			attr.IsAI = true
			models := splitCommaModels(val)
			if len(models) > 0 {
				hasExplicitImpl = true
				attr.Metadata.Implementers = appendUniqueStrings(attr.Metadata.Implementers, models...)
			}
		case keyLower == "x-agent-reviewer":
			attr.IsAI = true
			if val != "" && attr.Metadata.Reviewer == "" {
				attr.Metadata.Reviewer = val
			}
		case keyLower == "x-agent-committer":
			attr.IsAI = true
			if val != "" && attr.Metadata.Committer == "" {
				attr.Metadata.Committer = val
			}
		case keyLower == "x-agent-harness":
			attr.IsAI = true
			if val != "" && attr.Metadata.Harness == "" {
				attr.Metadata.Harness = val
			}
		case strings.HasPrefix(keyLower, "x-agent-"):
			attr.IsAI = true
		case keyLower == "co-authored-by":
			if val != "" {
				attr.CoAuthoredBy = append(attr.CoAuthoredBy, val)
			} else {
				attr.CoAuthoredBy = append(attr.CoAuthoredBy, tr.Value)
			}
		case keyLower == "signed-off-by":
			if val != "" {
				attr.SignedOffBy = append(attr.SignedOffBy, val)
			} else {
				attr.SignedOffBy = append(attr.SignedOffBy, tr.Value)
			}
		}
	}

	if attr.Metadata.Harness == "" && len(attr.AssistedBy) > 0 {
		declaredModels := collectXAgentRoleModels(attr.Metadata)
		if len(declaredModels) > 0 {
			for i := range attr.AssistedBy {
				entry := &attr.AssistedBy[i]
				if entry.Harness == "" || entry.Model == "" {
					continue
				}
				rawTok := entry.Harness + ":" + entry.Model
				for _, m := range declaredModels {
					if m == rawTok || ShortModelID(m) == rawTok {
						entry.Model = rawTok
						entry.Harness = ""
						break
					}
				}
			}
		}
	} else if attr.Metadata.Harness != "" && len(attr.AssistedBy) > 0 {
		hb := harnessBase(attr.Metadata.Harness)
		nh := NormalizeHarness(attr.Metadata.Harness)
		for i := range attr.AssistedBy {
			entry := &attr.AssistedBy[i]
			if entry.Harness != "" || entry.Model == "" {
				continue
			}
			if colonIdx := strings.IndexByte(entry.Model, ':'); colonIdx > 0 {
				prefix := strings.TrimSpace(entry.Model[:colonIdx])
				rest := strings.TrimSpace(entry.Model[colonIdx+1:])
				if prefix != "" && rest != "" {
					if (hb != "" && strings.EqualFold(prefix, hb)) || (nh != "" && NormalizeHarness(prefix) == nh) {
						entry.Harness = prefix
						entry.Model = rest
					}
				}
			}
		}
	}

	if len(attr.AssistedBy) > 0 {
		declaredModels := collectXAgentRoleModels(attr.Metadata)
		metaHarnessNorm := NormalizeHarness(attr.Metadata.Harness)
		for i := range attr.AssistedBy {
			entry := &attr.AssistedBy[i]
			if entry.Harness != "" || entry.Model == "" || strings.ContainsAny(entry.Model, " \t") {
				continue
			}
			isHarnessOnly := false
			if attr.Metadata.Harness != "" && metaHarnessNorm != "" &&
				NormalizeHarness(entry.Model) == metaHarnessNorm &&
				!matchesAnyDeclaredModel(entry.Model, declaredModels) {
				isHarnessOnly = true
			} else if attr.Metadata.Harness == "" && len(declaredModels) == 0 && isKnownHarness(entry.Model) {
				isHarnessOnly = true
			}
			if isHarnessOnly {
				entry.Harness = entry.Model
				entry.Model = ""
			}
		}
	}

	if !hasExplicitImpl && len(attr.AssistedBy) > 0 {
		for _, entry := range attr.AssistedBy {
			if entry.Model == "" {
				continue
			}
			if matchesOtherRoleModel(entry.Model, attr.Metadata) {
				continue
			}
			attr.Metadata.Implementers = appendUniqueStrings(attr.Metadata.Implementers, entry.Model)
		}
	}

	authorModel, multiMore := parseAuthorAttribution(authorName)
	if authorModel != "" {
		attr.AuthorModel = authorModel
		attr.AuthorMultiMore = multiMore
		attr.IsAI = true
	}

	commitHarness := commitHarnessNorm(attr)
	if full, _ := attr.Metadata.PrimaryModel(); full != "" {
		attr.PrimaryModel = full
	} else if attr.AuthorModel != "" && (commitHarness == "" || NormalizeHarness(attr.AuthorModel) != commitHarness) {
		attr.PrimaryModel = attr.AuthorModel
	}

	return attr
}

func matchesAnyDeclaredModel(candidate string, declaredModels []string) bool {
	for _, dm := range declaredModels {
		if modelsEquivalent(candidate, dm) {
			return true
		}
	}
	return false
}

func commitHarnessNorm(attr CommitAttribution) string {
	if h := NormalizeHarness(attr.Metadata.Harness); h != "" {
		return h
	}
	for _, entry := range attr.AssistedBy {
		if h := NormalizeHarness(entry.Harness); h != "" {
			return h
		}
	}
	return ""
}

func parseTrailerLine(line string) (key string, value string, ok bool) {
	if line == "" || line[0] == ' ' || line[0] == '\t' {
		return "", "", false
	}
	colonIdx := strings.IndexByte(line, ':')
	if colonIdx <= 0 {
		return "", "", false
	}
	k := line[:colonIdx]
	for i := 0; i < len(k); i++ {
		c := k[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '-' {
			return "", "", false
		}
	}
	afterColon := line[colonIdx+1:]
	if strings.HasPrefix(afterColon, "//") {
		return "", "", false
	}
	return k, strings.TrimSpace(afterColon), true
}

func parseAssistedByValue(raw string) AssistedByEntry {
	entry := AssistedByEntry{
		Raw: raw,
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return entry
	}

	tools, withoutTools := extractBracketTools(s)
	entry.Tools = tools

	cleaned := strings.TrimSpace(stripAngleBrackets(withoutTools))
	if cleaned == "" {
		return entry
	}

	fields := strings.Fields(cleaned)
	if len(fields) == 0 {
		return entry
	}

	tok := fields[0]
	var harness, model string
	if strings.HasPrefix(tok, "@") {
		slashIdx := strings.IndexByte(tok, '/')
		if slashIdx > 0 {
			if relColon := strings.IndexByte(tok[slashIdx+1:], ':'); relColon >= 0 {
				colonIdx := slashIdx + 1 + relColon
				harness = strings.TrimSpace(tok[:colonIdx])
				model = strings.TrimSpace(tok[colonIdx+1:])
			} else {
				model = tok
			}
		} else if colonIdx := strings.IndexByte(tok, ':'); colonIdx > 0 {
			harness = strings.TrimSpace(tok[:colonIdx])
			model = strings.TrimSpace(tok[colonIdx+1:])
		} else {
			model = tok
		}
	} else {
		colonIdx := strings.IndexByte(tok, ':')
		slashIdx := strings.IndexByte(tok, '/')
		if colonIdx > 0 && (slashIdx == -1 || colonIdx < slashIdx) {
			prefix := strings.TrimSpace(tok[:colonIdx])
			rest := strings.TrimSpace(tok[colonIdx+1:])
			if slashIdx == -1 && !isKnownHarness(prefix) && looksLikeModelTag(rest) {
				if len(fields) == 1 {
					model = tok
				} else {
					model = strings.Join(fields, " ")
				}
			} else {
				harness = prefix
				model = rest
			}
		} else if len(fields) == 1 {
			model = tok
		} else {
			model = strings.Join(fields, " ")
		}
	}

	if harness != "" && len(fields) > 1 {
		tail := strings.Join(fields[1:], " ")
		if model != "" {
			model = model + " " + tail
		} else {
			model = tail
		}
	}

	entry.Harness = harness
	entry.Model = strings.TrimSpace(model)
	return entry
}

func looksLikeModelTag(tag string) bool {
	lower := strings.ToLower(strings.TrimSpace(tag))
	if lower == "" {
		return false
	}
	if lower[0] >= '0' && lower[0] <= '9' {
		return true
	}
	switch lower {
	case "free", "latest", "beta", "alpha", "preview", "instruct", "chat":
		return true
	default:
		return false
	}
}

func extractBracketTools(s string) (tools []string, stripped string) {
	var b strings.Builder
	b.Grow(len(s))

	for i := 0; i < len(s); {
		if s[i] == '[' {
			depth := 1
			j := i + 1
			for j < len(s) && depth > 0 {
				switch s[j] {
				case '[':
					depth++
				case ']':
					depth--
				}
				j++
			}
			if depth == 0 {
				inner := s[i+1 : j-1]
				for _, part := range splitTopLevelCommas(inner) {
					trimmed := strings.TrimSpace(part)
					if trimmed != "" {
						tools = appendUniqueStrings(tools, trimmed)
					}
				}
				i = j
				continue
			}
			// Unclosed '[': strip trailing unclosed suffix without adding to tools.
			break
		}
		b.WriteByte(s[i])
		i++
	}
	return tools, b.String()
}

func splitTopLevelCommas(s string) []string {
	var parts []string
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '[':
			depth++
		case ']':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}
	parts = append(parts, s[start:])
	return parts
}

func stripAngleBrackets(s string) string {
	var b strings.Builder
	b.Grow(len(s))

	for i := 0; i < len(s); {
		if s[i] == '<' {
			if relEnd := strings.IndexByte(s[i+1:], '>'); relEnd >= 0 {
				i = i + 1 + relEnd + 1
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func parseAuthorAttribution(authorName string) (model string, multiMore int) {
	s := strings.TrimSpace(authorName)
	if s == "" {
		return "", 0
	}

	var modelPart string
	if idx := strings.LastIndex(s, " by "); idx > 0 {
		base := strings.TrimSpace(s[:idx])
		if base == "" {
			return "", 0
		}
		modelPart = strings.TrimSpace(s[idx+4:])
	} else if strings.HasPrefix(s, "by ") {
		modelPart = strings.TrimSpace(s[3:])
	} else {
		return "", 0
	}

	candidate, more := stripMultiModelSuffixWithCount(modelPart)
	if !isValidProvenanceModelToken(candidate) {
		return "", 0
	}
	if more == 0 {
		candidate, more = stripLegacyPlusMore(candidate)
	}
	return candidate, more
}

func stripMultiModelSuffixWithCount(s string) (string, int) {
	const tail = " more"
	if !strings.HasSuffix(s, tail) {
		return s, 0
	}
	withoutMore := s[:len(s)-len(tail)]
	ampIdx := strings.LastIndex(withoutMore, " & ")
	if ampIdx <= 0 {
		return s, 0
	}
	numStr := withoutMore[ampIdx+3:]
	if !isPositiveDecimalInt(numStr) {
		return s, 0
	}
	n, err := strconv.Atoi(numStr)
	if err != nil || n <= 0 {
		return s, 0
	}
	return withoutMore[:ampIdx], n
}

func stripLegacyPlusMore(tok string) (string, int) {
	plusIdx := strings.LastIndexByte(tok, '+')
	if plusIdx <= 0 {
		return tok, 0
	}
	prefix := tok[:plusIdx]
	numStr := tok[plusIdx+1:]
	if !isPositiveDecimalInt(numStr) || !isValidProvenanceModelToken(prefix) {
		return tok, 0
	}
	n, err := strconv.Atoi(numStr)
	if err != nil || n <= 0 {
		return tok, 0
	}
	return prefix, n
}

func matchesOtherRoleModel(candidate string, meta Metadata) bool {
	others := []string{
		meta.Planner,
		meta.Orchestrator,
		meta.Reviewer,
		meta.Committer,
	}
	for _, other := range others {
		o := strings.TrimSpace(other)
		if o == "" {
			continue
		}
		if o == candidate || ShortModelID(o) == candidate {
			return true
		}
	}
	return false
}

func splitCommaModels(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	var out []string
	for _, p := range parts {
		m := strings.TrimSpace(p)
		if m != "" {
			out = appendUniqueStrings(out, m)
		}
	}
	return out
}

func appendUniqueStrings(dst []string, items ...string) []string {
	for _, item := range items {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		exists := false
		for _, cur := range dst {
			if cur == trimmed {
				exists = true
				break
			}
		}
		if !exists {
			dst = append(dst, trimmed)
		}
	}
	return dst
}
