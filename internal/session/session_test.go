package session_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/XYZ1024-alt/git-by/internal/provenance"
	"github.com/XYZ1024-alt/git-by/internal/session"
)

func TestLoadSaveClearLifecycle(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	sessionPath := filepath.Join(dir, "nested", session.SessionFileName)

	meta, exists, err := session.Load(sessionPath)
	if err != nil {
		t.Fatalf("Load nonexistent returned error: %v", err)
	}
	if exists {
		t.Fatal("Load nonexistent reported exists=true")
	}
	if !meta.IsEmpty() {
		t.Fatalf("Load nonexistent returned non-empty meta: %+v", meta)
	}

	if err := session.Clear(sessionPath); err != nil {
		t.Fatalf("Clear nonexistent returned error: %v", err)
	}

	want := provenance.Metadata{
		Orchestrator: "anthropic/claude-opus-4",
		Planner:      "openai/o3",
		Implementers: []string{"openai/gpt-6-astra", "anthropic/claude-sonnet-4"},
		Reviewer:     "google/gemini-2.5-pro",
		Committer:    "anthropic/claude-haiku-4",
		Harness:      "pi@1.0.0",
		Tools:        []string{"golangci-lint", "go-test"},
	}

	if err := session.Save(sessionPath, want); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	// Ensure no leftover temporary files remain in the session directory.
	entries, err := os.ReadDir(filepath.Dir(sessionPath))
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != session.SessionFileName {
		t.Fatalf("unexpected files in session dir: %v", entries)
	}

	got, exists, err := session.Load(sessionPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if !exists {
		t.Fatal("Load reported exists=false after Save")
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Load = %+v, want %+v", got, want)
	}

	if err := session.Clear(sessionPath); err != nil {
		t.Fatalf("Clear failed: %v", err)
	}
	_, exists, err = session.Load(sessionPath)
	if err != nil {
		t.Fatalf("Load after Clear returned error: %v", err)
	}
	if exists {
		t.Fatal("Load after Clear reported exists=true")
	}
}

func TestLoadCorruptJSON(t *testing.T) {
	t.Parallel()

	sessionPath := filepath.Join(t.TempDir(), session.SessionFileName)
	if err := os.WriteFile(sessionPath, []byte("{corrupt"), 0o644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	_, exists, err := session.Load(sessionPath)
	if err == nil {
		t.Fatal("expected error loading corrupt JSON")
	}
	if !exists {
		t.Fatal("expected exists=true when corrupt file exists")
	}
}

func TestConcurrentSaveAndLoad(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	sessionPath := filepath.Join(dir, session.SessionFileName)

	const writers = 24
	const iterations = 25

	var wg sync.WaitGroup
	errCh := make(chan error, writers*2)

	for w := 0; w < writers; w++ {
		wg.Add(2)
		go func(workerID int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				meta := provenance.Metadata{
					Planner:      "openai/o3",
					Implementers: []string{fmt.Sprintf("provider/model-%d-%d", workerID, i)},
					Harness:      "pi@1.0.0",
					Tools:        []string{"go-test"},
				}
				if err := session.Save(sessionPath, meta); err != nil {
					errCh <- fmt.Errorf("Save worker %d iter %d: %w", workerID, i, err)
					return
				}
			}
		}(w)

		go func(workerID int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				meta, exists, err := session.Load(sessionPath)
				if err != nil {
					errCh <- fmt.Errorf("Load reader %d iter %d: %w", workerID, i, err)
					return
				}
				if exists && (meta.Planner != "openai/o3" || len(meta.Implementers) != 1) {
					errCh <- fmt.Errorf("Load reader %d observed partial/invalid meta: %+v", workerID, meta)
					return
				}
			}
		}(w)
	}

	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatal(err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != session.SessionFileName {
		t.Fatalf("expected only %s remaining, got %d entries", session.SessionFileName, len(entries))
	}
}

func TestApplyRole(t *testing.T) {
	t.Parallel()

	var meta provenance.Metadata

	if err := session.ApplyRole(nil, provenance.RolePlanner, "openai/o3", "", nil, false); err == nil {
		t.Fatal("expected error for nil meta")
	}
	if err := session.ApplyRole(&meta, "invalid", "openai/o3", "", nil, false); err == nil {
		t.Fatal("expected error for invalid role")
	}
	if err := session.ApplyRole(&meta, provenance.RolePlanner, " ,  , ", "", nil, false); err == nil {
		t.Fatal("expected error for empty modelArg")
	}

	if err := session.ApplyRole(&meta, provenance.RoleOrchestrator, "anthropic/claude-opus-4", "pi@1.0.0", []string{"golangci-lint, go-test"}, false); err != nil {
		t.Fatalf("ApplyRole orchestrator: %v", err)
	}
	if err := session.ApplyRole(&meta, provenance.RolePlanner, "openai/o3", "", []string{"go-test", "go-vet"}, false); err != nil {
		t.Fatalf("ApplyRole planner: %v", err)
	}
	if err := session.ApplyRole(&meta, provenance.RoleImplementer, "openai/gpt-6-astra, anthropic/claude-sonnet-4", "", nil, false); err != nil {
		t.Fatalf("ApplyRole implementer 1: %v", err)
	}
	if err := session.ApplyRole(&meta, provenance.RoleImplementer, "anthropic/claude-sonnet-4, google/gemini-2.5-pro", "", nil, false); err != nil {
		t.Fatalf("ApplyRole implementer 2: %v", err)
	}
	if err := session.ApplyRole(&meta, provenance.RoleReviewer, "openai/o4-mini", "", nil, false); err != nil {
		t.Fatalf("ApplyRole reviewer: %v", err)
	}
	if err := session.ApplyRole(&meta, provenance.RoleCommitter, "anthropic/claude-haiku-4", "", nil, false); err != nil {
		t.Fatalf("ApplyRole committer: %v", err)
	}

	want := provenance.Metadata{
		Orchestrator: "anthropic/claude-opus-4",
		Planner:      "openai/o3",
		Implementers: []string{"openai/gpt-6-astra", "anthropic/claude-sonnet-4", "google/gemini-2.5-pro"},
		Reviewer:     "openai/o4-mini",
		Committer:    "anthropic/claude-haiku-4",
		Harness:      "pi@1.0.0",
		Tools:        []string{"golangci-lint", "go-test", "go-vet"},
	}
	if !reflect.DeepEqual(meta, want) {
		t.Fatalf("meta = %+v, want %+v", meta, want)
	}

	// Replace implementers without passing tools: Tools should stay intact.
	if err := session.ApplyRole(&meta, provenance.RoleImplementer, "xai/grok-4", "cursor@0.50.0", nil, true); err != nil {
		t.Fatalf("ApplyRole replace implementers: %v", err)
	}
	if !reflect.DeepEqual(meta.Implementers, []string{"xai/grok-4"}) {
		t.Fatalf("Implementers after replace = %v, want [xai/grok-4]", meta.Implementers)
	}
	if meta.Harness != "cursor@0.50.0" {
		t.Fatalf("Harness = %q, want cursor@0.50.0", meta.Harness)
	}
	if !reflect.DeepEqual(meta.Tools, []string{"golangci-lint", "go-test", "go-vet"}) {
		t.Fatalf("Tools unexpectedly modified: %v", meta.Tools)
	}

	// Replace with non-empty tools slice replaces Tools as well.
	if err := session.ApplyRole(&meta, provenance.RoleImplementer, "anthropic/claude-sonnet-4", "", []string{"govulncheck, go-test"}, true); err != nil {
		t.Fatalf("ApplyRole replace tools: %v", err)
	}
	if !reflect.DeepEqual(meta.Tools, []string{"govulncheck", "go-test"}) {
		t.Fatalf("Tools after replace = %v, want [govulncheck go-test]", meta.Tools)
	}
}

func TestFromEnvAndMerge(t *testing.T) {
	t.Parallel()

	if !(session.FromEnv(nil)).IsEmpty() {
		t.Fatal("FromEnv(nil) should be empty")
	}

	env := map[string]string{
		session.EnvOrchestrator: " anthropic/claude-opus-4 ",
		session.EnvPlanner:      " openai/o3 ",
		session.EnvImplementer:  "openai/gpt-6-astra, anthropic/claude-sonnet-4, openai/gpt-6-astra",
		session.EnvReviewer:     " google/gemini-2.5-pro ",
		session.EnvCommitter:    " anthropic/claude-haiku-4 ",
		session.EnvHarness:      " pi@1.0.0 ",
		session.EnvTools:        "golangci-lint, go-test, golangci-lint",
	}
	fromEnv := session.FromEnv(func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	})

	wantEnv := provenance.Metadata{
		Orchestrator: "anthropic/claude-opus-4",
		Planner:      "openai/o3",
		Implementers: []string{"openai/gpt-6-astra", "anthropic/claude-sonnet-4"},
		Reviewer:     "google/gemini-2.5-pro",
		Committer:    "anthropic/claude-haiku-4",
		Harness:      "pi@1.0.0",
		Tools:        []string{"golangci-lint", "go-test"},
	}
	if !reflect.DeepEqual(fromEnv, wantEnv) {
		t.Fatalf("FromEnv = %+v, want %+v", fromEnv, wantEnv)
	}

	base := provenance.Metadata{
		Orchestrator: "base/orch",
		Planner:      "base/plan",
		Implementers: []string{"base/impl-1", "base/impl-2"},
		Reviewer:     "base/rev",
		Harness:      "base-harness@0.1.0",
		Tools:        []string{"tool-a", "tool-b"},
	}
	override := provenance.Metadata{
		Planner:      "override/plan",
		Implementers: []string{"override/impl", "override/impl"},
		Committer:    "override/commit",
		Tools:        []string{"tool-b", "tool-c"},
	}

	merged := session.Merge(base, override)
	wantMerged := provenance.Metadata{
		Orchestrator: "base/orch",
		Planner:      "override/plan",
		Implementers: []string{"override/impl"},
		Reviewer:     "base/rev",
		Committer:    "override/commit",
		Harness:      "base-harness@0.1.0",
		Tools:        []string{"tool-a", "tool-b", "tool-c"},
	}
	if !reflect.DeepEqual(merged, wantMerged) {
		t.Fatalf("Merge = %+v, want %+v", merged, wantMerged)
	}

	// Empty override should preserve base.Implementers and base.Tools without aliasing.
	mergedEmpty := session.Merge(base, provenance.Metadata{})
	if !reflect.DeepEqual(mergedEmpty, base) {
		t.Fatalf("Merge with empty override = %+v, want %+v", mergedEmpty, base)
	}
	mergedEmpty.Implementers[0] = "mutated"
	mergedEmpty.Tools[0] = "mutated"
	if base.Implementers[0] == "mutated" || base.Tools[0] == "mutated" {
		t.Fatal("Merge aliased slices from base")
	}
}

func TestUnsetRole(t *testing.T) {
	t.Parallel()

	if _, err := session.UnsetRole(nil, "impl", ""); err == nil {
		t.Fatal("expected error for nil metadata")
	}

	fullMeta := func() provenance.Metadata {
		return provenance.Metadata{
			Orchestrator: "anthropic/claude-opus-4",
			Planner:      "openai/o3",
			Implementers: []string{"openai/gpt-6-astra", "anthropic/claude-sonnet-4"},
			Reviewer:     "google/gemini-2.5-pro",
			Committer:    "anthropic/claude-haiku-4",
			Harness:      "pi@1.0.0",
			Tools:        []string{"golangci-lint", "go-test", "go-vet"},
		}
	}

	t.Run("scalar role aliases and idempotency", func(t *testing.T) {
		cases := []struct {
			alias string
			check func(provenance.Metadata) string
		}{
			{"orchestrator", func(m provenance.Metadata) string { return m.Orchestrator }},
			{"orch", func(m provenance.Metadata) string { return m.Orchestrator }},
			{"planner", func(m provenance.Metadata) string { return m.Planner }},
			{"plan", func(m provenance.Metadata) string { return m.Planner }},
			{"reviewer", func(m provenance.Metadata) string { return m.Reviewer }},
			{"rev", func(m provenance.Metadata) string { return m.Reviewer }},
			{"committer", func(m provenance.Metadata) string { return m.Committer }},
			{"commit", func(m provenance.Metadata) string { return m.Committer }},
		}
		for _, tc := range cases {
			m := fullMeta()
			changed, err := session.UnsetRole(&m, tc.alias, "")
			if err != nil || !changed {
				t.Fatalf("UnsetRole(%q) = (%v, %v), want (true, nil)", tc.alias, changed, err)
			}
			if tc.check(m) != "" {
				t.Fatalf("UnsetRole(%q) did not clear field: %+v", tc.alias, m)
			}
			// Second call is a no-op with changed=false.
			changed, err = session.UnsetRole(&m, tc.alias, "")
			if err != nil || changed {
				t.Fatalf("second UnsetRole(%q) = (%v, %v), want (false, nil)", tc.alias, changed, err)
			}
		}
	})

	t.Run("implementer aliases clear slice to nil", func(t *testing.T) {
		for _, alias := range []string{"implementer", "impl", "code"} {
			m := fullMeta()
			changed, err := session.UnsetRole(&m, alias, "")
			if err != nil || !changed {
				t.Fatalf("UnsetRole(%q) = (%v, %v), want (true, nil)", alias, changed, err)
			}
			if m.Implementers != nil {
				t.Fatalf("Implementers after UnsetRole(%q) = %#v, want nil", alias, m.Implementers)
			}
			if m.Planner == "" || m.Harness == "" || len(m.Tools) == 0 {
				t.Fatalf("UnsetRole(%q) modified unrelated fields: %+v", alias, m)
			}
		}
	})

	t.Run("harness and all tools", func(t *testing.T) {
		m := fullMeta()
		changed, err := session.UnsetRole(&m, "harness", "")
		if err != nil || !changed || m.Harness != "" {
			t.Fatalf("UnsetRole(harness) = (%v, %v, %q)", changed, err, m.Harness)
		}
		changed, err = session.UnsetRole(&m, "harness", "")
		if err != nil || changed {
			t.Fatalf("idempotent UnsetRole(harness) = (%v, %v)", changed, err)
		}

		changed, err = session.UnsetRole(&m, "tools", "")
		if err != nil || !changed || m.Tools != nil {
			t.Fatalf("UnsetRole(tools) = (%v, %v, %#v)", changed, err, m.Tools)
		}
	})

	t.Run("specific tool removal preserves order and sets nil when empty", func(t *testing.T) {
		m := fullMeta()
		changed, err := session.UnsetRole(&m, "", "nonexistent")
		if err != nil || changed {
			t.Fatalf("UnsetRole missing tool = (%v, %v), want (false, nil)", changed, err)
		}

		changed, err = session.UnsetRole(&m, "", "go-test")
		if err != nil || !changed {
			t.Fatalf("UnsetRole(go-test) = (%v, %v), want (true, nil)", changed, err)
		}
		if !reflect.DeepEqual(m.Tools, []string{"golangci-lint", "go-vet"}) {
			t.Fatalf("Tools = %v, want [golangci-lint go-vet]", m.Tools)
		}

		changed, err = session.UnsetRole(&m, "tool", "golangci-lint, go-vet")
		if err != nil || !changed {
			t.Fatalf("UnsetRole(tool, comma) = (%v, %v), want (true, nil)", changed, err)
		}
		if m.Tools != nil {
			t.Fatalf("Tools = %#v, want nil", m.Tools)
		}
	})

	t.Run("error cases", func(t *testing.T) {
		m := fullMeta()
		badCases := []struct {
			target string
			tool   string
		}{
			{"", ""},
			{"author", ""},
			{"tool", ""},
			{"impl", "go-test"},
			{"tool", " , "},
		}
		for _, tc := range badCases {
			if _, err := session.UnsetRole(&m, tc.target, tc.tool); err == nil {
				t.Errorf("UnsetRole(%q, %q) expected error, got nil", tc.target, tc.tool)
			}
		}
	})

	t.Run("Save Load IsEmpty Clear round-trip", func(t *testing.T) {
		sessionPath := filepath.Join(t.TempDir(), session.SessionFileName)
		m := provenance.Metadata{
			Implementers: []string{"openai/gpt-6-astra"},
			Tools:        []string{"go-test"},
		}
		if err := session.Save(sessionPath, m); err != nil {
			t.Fatalf("Save: %v", err)
		}
		loaded, exists, err := session.Load(sessionPath)
		if err != nil || !exists {
			t.Fatalf("Load = (%v, %v)", exists, err)
		}
		if _, err := session.UnsetRole(&loaded, "impl", ""); err != nil {
			t.Fatalf("UnsetRole impl: %v", err)
		}
		if _, err := session.UnsetRole(&loaded, "", "go-test"); err != nil {
			t.Fatalf("UnsetRole go-test: %v", err)
		}
		if !loaded.IsEmpty() {
			t.Fatalf("expected IsEmpty() after unsetting all fields, got %+v", loaded)
		}
		if err := session.Clear(sessionPath); err != nil {
			t.Fatalf("Clear: %v", err)
		}
	})
}

func TestSavePersistsUpdatedAtAndLoadWithTTL(t *testing.T) {
	t.Parallel()

	t.Run("Save writes UTC RFC3339 updated_at and LoadWithTTL evaluates expiry", func(t *testing.T) {
		sessionPath := filepath.Join(t.TempDir(), session.SessionFileName)
		want := provenance.Metadata{
			Implementers: []string{"anthropic/claude-sonnet-4"},
			Harness:      "claude-code@1.0.0",
		}

		before := time.Now().UTC().Truncate(time.Second)
		if err := session.Save(sessionPath, want); err != nil {
			t.Fatalf("Save: %v", err)
		}
		after := time.Now().UTC().Add(time.Second)

		rawBytes, err := os.ReadFile(sessionPath)
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		var rawMap map[string]any
		if err := json.Unmarshal(rawBytes, &rawMap); err != nil {
			t.Fatalf("Unmarshal raw json: %v", err)
		}
		rawUpdatedAt, ok := rawMap["updated_at"].(string)
		if !ok || rawUpdatedAt == "" {
			t.Fatalf("expected non-empty updated_at in session JSON, got %s", string(rawBytes))
		}
		parsedTS, err := time.Parse(time.RFC3339, rawUpdatedAt)
		if err != nil {
			t.Fatalf("updated_at %q is not RFC3339: %v", rawUpdatedAt, err)
		}
		if parsedTS.Before(before) || parsedTS.After(after) {
			t.Errorf("updated_at %v outside [%v, %v]", parsedTS, before, after)
		}

		// Within TTL -> not expired.
		got, state, err := session.LoadWithTTL(sessionPath, session.DefaultTTL, parsedTS.Add(session.DefaultTTL))
		if err != nil {
			t.Fatalf("LoadWithTTL at boundary: %v", err)
		}
		if !state.Exists || state.Expired || !state.UpdatedAt.Equal(parsedTS) {
			t.Errorf("boundary state = %+v, want Exists=true Expired=false UpdatedAt=%v", state, parsedTS)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("got meta = %+v, want %+v", got, want)
		}

		// Past TTL -> expired=true, metadata still returned.
		gotExpired, expState, err := session.LoadWithTTL(sessionPath, session.DefaultTTL, parsedTS.Add(session.DefaultTTL+time.Second))
		if err != nil {
			t.Fatalf("LoadWithTTL expired: %v", err)
		}
		if !expState.Exists || !expState.Expired || !expState.UpdatedAt.Equal(parsedTS) {
			t.Errorf("expired state = %+v, want Exists=true Expired=true UpdatedAt=%v", expState, parsedTS)
		}
		if !reflect.DeepEqual(gotExpired, want) {
			t.Errorf("expired load should still return metadata: got %+v, want %+v", gotExpired, want)
		}

		// ttl <= 0 never expires even far in the future.
		_, noExpState, err := session.LoadWithTTL(sessionPath, 0, parsedTS.Add(1000*time.Hour))
		if err != nil || !noExpState.Exists || noExpState.Expired {
			t.Errorf("ttl=0 state = (%+v, %v), want Exists=true Expired=false", noExpState, err)
		}
		_, negTTLState, err := session.LoadWithTTL(sessionPath, -time.Hour, parsedTS.Add(1000*time.Hour))
		if err != nil || !negTTLState.Exists || negTTLState.Expired {
			t.Errorf("ttl<0 state = (%+v, %v), want Exists=true Expired=false", negTTLState, err)
		}
	})

	t.Run("legacy session file without updated_at loads cleanly without expiring", func(t *testing.T) {
		sessionPath := filepath.Join(t.TempDir(), session.SessionFileName)
		legacyJSON := `{"implementers":["openai/gpt-5"],"harness":"codex"}`
		if err := os.WriteFile(sessionPath, []byte(legacyJSON), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}

		got, state, err := session.LoadWithTTL(sessionPath, session.DefaultTTL, time.Now().UTC())
		if err != nil {
			t.Fatalf("LoadWithTTL legacy: %v", err)
		}
		if !state.Exists || state.Expired || !state.UpdatedAt.IsZero() {
			t.Errorf("legacy state = %+v, want Exists=true Expired=false UpdatedAt=zero", state)
		}
		if !reflect.DeepEqual(got.Implementers, []string{"openai/gpt-5"}) || got.Harness != "codex" {
			t.Errorf("legacy meta = %+v", got)
		}
	})

	t.Run("missing and corrupt files", func(t *testing.T) {
		missingPath := filepath.Join(t.TempDir(), "missing.json")
		meta, state, err := session.LoadWithTTL(missingPath, session.DefaultTTL, time.Now().UTC())
		if err != nil || state.Exists || state.Expired || !meta.IsEmpty() {
			t.Errorf("missing file = (%+v, %+v, %v)", meta, state, err)
		}

		corruptPath := filepath.Join(t.TempDir(), "corrupt.json")
		if err := os.WriteFile(corruptPath, []byte("{bad"), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		_, corruptState, err := session.LoadWithTTL(corruptPath, session.DefaultTTL, time.Now().UTC())
		if err == nil || !corruptState.Exists {
			t.Errorf("corrupt file = (%+v, %v), want Exists=true and error", corruptState, err)
		}
	})
}

func TestParseTTL(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw  string
		want time.Duration
		ok   bool
	}{
		{"", session.DefaultTTL, true},
		{"   ", session.DefaultTTL, true},
		{"0", 0, true},
		{"off", 0, true},
		{"OFF", 0, true},
		{"false", 0, true},
		{"False", 0, true},
		{"never", 0, true},
		{"NEVER", 0, true},
		{"0s", 0, true},
		{"0d", 0, true},
		{"30m", 30 * time.Minute, true},
		{"12h", 12 * time.Hour, true},
		{"1h30m", 90 * time.Minute, true},
		{"1d", 24 * time.Hour, true},
		{"7d", 7 * 24 * time.Hour, true},
		{"2D", 48 * time.Hour, true},
		{"1.5d", 36 * time.Hour, true},
		{"-1h", 0, false},
		{"-1d", 0, false},
		{"d", 0, false},
		{"abc", 0, false},
		{"12", 0, false},
		{"NaNd", 0, false},
		{"Infd", 0, false},
		{"999999999999d", 0, false},
	}

	for _, tc := range cases {
		got, err := session.ParseTTL(tc.raw)
		if tc.ok && err != nil {
			t.Errorf("ParseTTL(%q) unexpected error: %v", tc.raw, err)
		}
		if !tc.ok && err == nil {
			t.Errorf("ParseTTL(%q) expected error, got %v", tc.raw, got)
		}
		if tc.ok && got != tc.want {
			t.Errorf("ParseTTL(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}
