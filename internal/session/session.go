package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/XYZ1024-alt/git-by/internal/provenance"
)

const (
	SessionFileName = "by-session.json"
	DefaultTTL      = 12 * time.Hour
)

const (
	EnvOrchestrator = "GIT_BY_ORCHESTRATOR"
	EnvPlanner      = "GIT_BY_PLANNER"
	EnvImplementer  = "GIT_BY_IMPLEMENTER"
	EnvReviewer     = "GIT_BY_REVIEWER"
	EnvCommitter    = "GIT_BY_COMMITTER"
	EnvHarness      = "GIT_BY_HARNESS"
	EnvTools        = "GIT_BY_TOOLS"
)

// LoadState reports existence, timestamp, and TTL expiration status for a loaded session file.
type LoadState struct {
	Exists    bool
	Expired   bool
	UpdatedAt time.Time
}

type sessionEnvelope struct {
	provenance.Metadata
	UpdatedAt string `json:"updated_at,omitempty"`
}

// Load reads provenance metadata from sessionFilePath without TTL expiration.
// If sessionFilePath does not exist, it returns an empty Metadata, exists=false, and err=nil.
func Load(sessionFilePath string) (meta provenance.Metadata, exists bool, err error) {
	meta, state, err := LoadWithTTL(sessionFilePath, 0, time.Time{})
	return meta, state.Exists, err
}

// LoadWithTTL reads provenance metadata from sessionFilePath and checks expiration against ttl and now.
// When ttl <= 0, expiration is disabled. When updated_at is present and now.Sub(updatedAt) > ttl,
// the parsed metadata is returned along with state.Expired = true.
func LoadWithTTL(sessionFilePath string, ttl time.Duration, now time.Time) (provenance.Metadata, LoadState, error) {
	var data []byte
	err := retryOnSharingViolation(func() error {
		var readErr error
		data, readErr = os.ReadFile(sessionFilePath)
		return readErr
	})
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return provenance.Metadata{}, LoadState{}, nil
		}
		return provenance.Metadata{}, LoadState{}, fmt.Errorf("read session file %s: %w", sessionFilePath, err)
	}

	var env sessionEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return provenance.Metadata{}, LoadState{Exists: true}, fmt.Errorf("parse session file %s: %w", sessionFilePath, err)
	}

	state := LoadState{Exists: true}
	if rawTS := strings.TrimSpace(env.UpdatedAt); rawTS != "" {
		if ts, parseErr := parseSessionTimestamp(rawTS); parseErr == nil {
			state.UpdatedAt = ts
			if ttl > 0 {
				refNow := now
				if refNow.IsZero() {
					refNow = time.Now().UTC()
				}
				if refNow.Sub(ts) > ttl {
					state.Expired = true
				}
			}
		}
	}
	return env.Metadata, state, nil
}

// ParseTTL parses a session TTL duration configuration string.
// Empty string returns DefaultTTL; "0", "off", "false", and "never" disable expiration (0).
// Supports standard Go durations (time.ParseDuration) as well as "<N>d" days shorthand.
func ParseTTL(raw string) (time.Duration, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "":
		return DefaultTTL, nil
	case "0", "off", "false", "never":
		return 0, nil
	}

	if strings.HasSuffix(s, "d") {
		numStr := s[:len(s)-1]
		if numStr == "" {
			return 0, fmt.Errorf("invalid session TTL %q", raw)
		}
		const dayDur = 24 * time.Hour
		const maxDays = math.MaxInt64 / int64(dayDur)
		if days, err := strconv.ParseInt(numStr, 10, 64); err == nil {
			if days < 0 {
				return 0, fmt.Errorf("invalid session TTL %q: duration must be non-negative", raw)
			}
			if days > maxDays {
				return 0, fmt.Errorf("invalid session TTL %q: duration overflow", raw)
			}
			return time.Duration(days) * dayDur, nil
		}
		if fDays, err := strconv.ParseFloat(numStr, 64); err == nil {
			if math.IsNaN(fDays) || math.IsInf(fDays, 0) || fDays < 0 {
				return 0, fmt.Errorf("invalid session TTL %q: duration must be non-negative", raw)
			}
			if fDays > float64(maxDays) {
				return 0, fmt.Errorf("invalid session TTL %q: duration overflow", raw)
			}
			d := time.Duration(fDays * float64(dayDur))
			if d < 0 {
				return 0, fmt.Errorf("invalid session TTL %q: duration overflow", raw)
			}
			return d, nil
		}
		return 0, fmt.Errorf("invalid session TTL %q", raw)
	}

	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("invalid session TTL %q: %w", raw, err)
	}
	if d < 0 {
		return 0, fmt.Errorf("invalid session TTL %q: duration must be non-negative", raw)
	}
	return d, nil
}

func parseSessionTimestamp(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, fmt.Errorf("invalid RFC3339 timestamp %q", raw)
}

// Save writes provenance metadata atomically to sessionFilePath via a temporary file in the same directory,
// persisting an updated_at UTC RFC3339 timestamp alongside the metadata fields.
func Save(sessionFilePath string, meta provenance.Metadata) error {
	dir := filepath.Dir(sessionFilePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create session dir %s: %w", dir, err)
	}

	env := sessionEnvelope{
		Metadata:  meta,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	}
	payload, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal session metadata: %w", err)
	}
	payload = append(payload, '\n')

	tmpFile, err := os.CreateTemp(dir, ".by-session-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp session file: %w", err)
	}
	tmpName := tmpFile.Name()
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmpFile.Write(payload); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("write temp session file: %w", err)
	}
	if err := tmpFile.Chmod(0o644); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("chmod temp session file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temp session file: %w", err)
	}
	if err := retryOnSharingViolation(func() error {
		return os.Rename(tmpName, sessionFilePath)
	}); err != nil {
		return fmt.Errorf("rename session file to %s: %w", sessionFilePath, err)
	}
	renamed = true
	return nil
}

// Clear removes sessionFilePath if present. Missing files are ignored.
func Clear(sessionFilePath string) error {
	err := retryOnSharingViolation(func() error {
		return os.Remove(sessionFilePath)
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove session file %s: %w", sessionFilePath, err)
	}
	return nil
}

func retryOnSharingViolation(fn func() error) error {
	const maxAttempts = 40
	backoff := 500 * time.Microsecond
	const maxBackoff = 10 * time.Millisecond

	var err error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		err = fn()
		if err == nil || !isTransientSharingErr(err) {
			return err
		}
		time.Sleep(backoff)
		if backoff < maxBackoff {
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
		}
	}
	return err
}

// ApplyRole updates meta with the specified role, model(s), optional harness, and optional tools.
func ApplyRole(meta *provenance.Metadata, role provenance.Role, modelArg string, harness string, tools []string, replace bool) error {
	if meta == nil {
		return errors.New("nil metadata pointer")
	}

	canonicalRole, err := provenance.ParseRole(string(role))
	if err != nil {
		return err
	}

	models := splitCommaUnique(modelArg)
	if len(models) == 0 {
		return errors.New("at least one non-empty model is required")
	}

	switch canonicalRole {
	case provenance.RoleOrchestrator:
		meta.Orchestrator = models[len(models)-1]
	case provenance.RolePlanner:
		meta.Planner = models[len(models)-1]
	case provenance.RoleImplementer:
		if replace {
			meta.Implementers = models
		} else {
			meta.Implementers = appendUnique(meta.Implementers, models...)
		}
	case provenance.RoleReviewer:
		meta.Reviewer = models[len(models)-1]
	case provenance.RoleCommitter:
		meta.Committer = models[len(models)-1]
	}

	if h := strings.TrimSpace(harness); h != "" {
		meta.Harness = h
	}

	parsedTools := splitSliceCommaUnique(tools)
	if replace && len(tools) > 0 {
		meta.Tools = parsedTools
	} else if len(parsedTools) > 0 {
		meta.Tools = appendUnique(meta.Tools, parsedTools...)
	}

	return nil
}

// FromEnv constructs provenance.Metadata from GIT_BY_* environment variables via lookup.
func FromEnv(lookup func(string) (string, bool)) provenance.Metadata {
	if lookup == nil {
		return provenance.Metadata{}
	}
	var meta provenance.Metadata
	if v, ok := lookup(EnvOrchestrator); ok {
		meta.Orchestrator = strings.TrimSpace(v)
	}
	if v, ok := lookup(EnvPlanner); ok {
		meta.Planner = strings.TrimSpace(v)
	}
	if v, ok := lookup(EnvImplementer); ok {
		meta.Implementers = splitCommaUnique(v)
	}
	if v, ok := lookup(EnvReviewer); ok {
		meta.Reviewer = strings.TrimSpace(v)
	}
	if v, ok := lookup(EnvCommitter); ok {
		meta.Committer = strings.TrimSpace(v)
	}
	if v, ok := lookup(EnvHarness); ok {
		meta.Harness = strings.TrimSpace(v)
	}
	if v, ok := lookup(EnvTools); ok {
		meta.Tools = splitCommaUnique(v)
	}
	return meta
}

// Merge combines base and override metadata.
// Non-empty scalar fields in override replace base; non-empty override.Implementers replaces base.Implementers
// (deduplicated); non-empty override.Tools appends deduplicated onto base.Tools.
func Merge(base, override provenance.Metadata) provenance.Metadata {
	out := provenance.Metadata{
		Orchestrator: strings.TrimSpace(base.Orchestrator),
		Planner:      strings.TrimSpace(base.Planner),
		Implementers: appendUnique(nil, base.Implementers...),
		Reviewer:     strings.TrimSpace(base.Reviewer),
		Committer:    strings.TrimSpace(base.Committer),
		Harness:      strings.TrimSpace(base.Harness),
		Tools:        appendUnique(nil, base.Tools...),
	}

	if v := strings.TrimSpace(override.Orchestrator); v != "" {
		out.Orchestrator = v
	}
	if v := strings.TrimSpace(override.Planner); v != "" {
		out.Planner = v
	}
	if impls := appendUnique(nil, override.Implementers...); len(impls) > 0 {
		out.Implementers = impls
	}
	if v := strings.TrimSpace(override.Reviewer); v != "" {
		out.Reviewer = v
	}
	if v := strings.TrimSpace(override.Committer); v != "" {
		out.Committer = v
	}
	if v := strings.TrimSpace(override.Harness); v != "" {
		out.Harness = v
	}
	if overrideTools := appendUnique(nil, override.Tools...); len(overrideTools) > 0 {
		out.Tools = appendUnique(out.Tools, overrideTools...)
	}

	return out
}

// UnsetRole removes a single provenance role, harness, all tools, or specific tool(s) from meta.
// It returns changed=true if meta was modified.
func UnsetRole(meta *provenance.Metadata, target string, tool string) (changed bool, err error) {
	if meta == nil {
		return false, errors.New("nil metadata pointer")
	}

	t := strings.ToLower(strings.TrimSpace(target))
	trimmedTool := strings.TrimSpace(tool)

	if trimmedTool != "" {
		if t != "" && t != "tool" && t != "tools" {
			return false, fmt.Errorf("cannot combine target %q with specific tool %q", target, tool)
		}
		toRemove := splitCommaUnique(tool)
		if len(toRemove) == 0 {
			return false, errors.New("tool name cannot be empty")
		}
		removeSet := make(map[string]struct{}, len(toRemove))
		for _, item := range toRemove {
			removeSet[item] = struct{}{}
		}
		var kept []string
		for _, existing := range meta.Tools {
			trimmed := strings.TrimSpace(existing)
			if trimmed == "" {
				continue
			}
			if _, drop := removeSet[trimmed]; drop {
				changed = true
				continue
			}
			kept = append(kept, trimmed)
		}
		if changed {
			if len(kept) == 0 {
				meta.Tools = nil
			} else {
				meta.Tools = kept
			}
		}
		return changed, nil
	}

	switch t {
	case "":
		return false, errors.New("unset target is required (role, harness, or tools)")
	case "harness":
		if strings.TrimSpace(meta.Harness) != "" {
			changed = true
		}
		meta.Harness = ""
		return changed, nil
	case "tools":
		if len(meta.Tools) > 0 {
			changed = true
		}
		meta.Tools = nil
		return changed, nil
	case "tool":
		return false, errors.New("tool name is required when unsetting \"tool\" (use \"tools\" to clear all tools)")
	default:
		role, err := provenance.ParseRole(t)
		if err != nil {
			return false, fmt.Errorf("unknown unset target %q (expected role, harness, or tools): %w", target, err)
		}
		switch role {
		case provenance.RoleOrchestrator:
			if strings.TrimSpace(meta.Orchestrator) != "" {
				changed = true
			}
			meta.Orchestrator = ""
		case provenance.RolePlanner:
			if strings.TrimSpace(meta.Planner) != "" {
				changed = true
			}
			meta.Planner = ""
		case provenance.RoleImplementer:
			if len(meta.Implementers) > 0 {
				changed = true
			}
			meta.Implementers = nil
		case provenance.RoleReviewer:
			if strings.TrimSpace(meta.Reviewer) != "" {
				changed = true
			}
			meta.Reviewer = ""
		case provenance.RoleCommitter:
			if strings.TrimSpace(meta.Committer) != "" {
				changed = true
			}
			meta.Committer = ""
		}
		return changed, nil
	}
}

func splitCommaUnique(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	return appendUnique(nil, parts...)
}

func splitSliceCommaUnique(items []string) []string {
	var parts []string
	for _, item := range items {
		parts = append(parts, strings.Split(item, ",")...)
	}
	return appendUnique(nil, parts...)
}

func appendUnique(existing []string, additions ...string) []string {
	var out []string
	seen := make(map[string]struct{}, len(existing)+len(additions))
	for _, item := range existing {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	for _, item := range additions {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}
