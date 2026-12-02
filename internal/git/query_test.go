package git

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigGetAndConfigBool(t *testing.T) {
	env := setupTestRepo(t)
	repo, err := Discover(env.repoDir)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}

	var nilRepo *Repo
	if _, err := nilRepo.ConfigGet(false, "user.name"); err == nil {
		t.Fatal("expected error for nil Repo ConfigGet")
	}
	if _, _, err := nilRepo.ConfigBool("by.author"); err == nil {
		t.Fatal("expected error for nil Repo ConfigBool")
	}
	if _, err := (&Repo{}).ConfigGet(false, "user.name"); err == nil {
		t.Fatal("expected error for empty WorkDir on local ConfigGet")
	}
	if _, err := repo.ConfigGet(false, "   "); err == nil {
		t.Fatal("expected error for empty ConfigGet key")
	}
	if _, _, err := repo.ConfigBool("  "); err == nil {
		t.Fatal("expected error for empty ConfigBool key")
	}

	// Unset key returns ("", nil) and (false, false, nil).
	val, err := repo.ConfigGet(false, "by.missing")
	if err != nil || val != "" {
		t.Fatalf("ConfigGet unset = (%q, %v), want (\"\", nil)", val, err)
	}
	bVal, isSet, err := repo.ConfigBool("by.author")
	if err != nil || isSet || bVal {
		t.Fatalf("ConfigBool unset = (%v, %v, %v), want (false, false, nil)", bVal, isSet, err)
	}

	// Valid boolean forms.
	boolCases := []struct {
		raw  string
		want bool
	}{
		{"true", true},
		{"YES", true},
		{"on", true},
		{"1", true},
		{"false", false},
		{"No", false},
		{"OFF", false},
		{"0", false},
	}
	for _, tc := range boolCases {
		mustGit(t, env.repoDir, "config", "by.author", tc.raw)
		got, set, err := repo.ConfigBool("by.author")
		if err != nil || !set || got != tc.want {
			t.Errorf("ConfigBool(%q) = (%v, %v, %v), want (%v, true, nil)", tc.raw, got, set, err, tc.want)
		}
	}

	// Invalid and empty boolean values report isSet=true, err!=nil.
	for _, invalid := range []string{"maybe", ""} {
		mustGit(t, env.repoDir, "config", "by.author", invalid)
		_, set, err := repo.ConfigBool("by.author")
		if err == nil || !set {
			t.Errorf("ConfigBool(%q) expected (false, true, err), got set=%v err=%v", invalid, set, err)
		}
	}

	// Git's valid valueless boolean config syntax ("[by]\n\tenabled\n") evaluates to true.
	cfgPath := filepath.Join(env.repoDir, ".git", "config")
	cfgBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read .git/config: %v", err)
	}
	updatedCfg := string(cfgBytes) + "\n[by]\n\tenabled\n\temptyval =\n"
	if err := os.WriteFile(cfgPath, []byte(updatedCfg), 0o644); err != nil {
		t.Fatalf("write .git/config: %v", err)
	}
	gotEnabled, setEnabled, errEnabled := repo.ConfigBool("by.enabled")
	if errEnabled != nil || !setEnabled || !gotEnabled {
		t.Errorf("ConfigBool(valueless by.enabled) = (%v, %v, %v), want (true, true, nil)", gotEnabled, setEnabled, errEnabled)
	}
	if _, setEmptyVal, errEmptyVal := repo.ConfigBool("by.emptyval"); errEmptyVal == nil || !setEmptyVal {
		t.Errorf("ConfigBool(emptyval =) expected (false, true, err), got set=%v err=%v", setEmptyVal, errEmptyVal)
	}

	// LookupEnv isolation for global gitconfig even with empty WorkDir.
	customGlobalCfg := filepath.Join(env.root, "isolated-global.gitconfig")
	writeFile(t, customGlobalCfg, "[core]\n\thooksPath = ~/isolated-hooks\n", 0o644)
	globalRepo := &Repo{
		LookupEnv: func(k string) (string, bool) {
			if k == "GIT_CONFIG_GLOBAL" {
				return customGlobalCfg, true
			}
			return "", false
		},
	}
	gotHooks, err := globalRepo.ConfigGet(true, "core.hooksPath")
	if err != nil || gotHooks != "~/isolated-hooks" {
		t.Fatalf("global ConfigGet with LookupEnv = (%q, %v), want (\"~/isolated-hooks\", nil)", gotHooks, err)
	}
}

func TestBlameFile(t *testing.T) {
	env := setupTestRepo(t)
	repo, err := Discover(env.repoDir)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}

	filePath := filepath.Join(env.repoDir, "app.go")

	// Commit 1: Human commit (lines 1-2).
	writeFile(t, filePath, "package main\nfunc human() {}\n", 0o644)
	mustGit(t, env.repoDir, "add", "app.go")
	mustGit(t, env.repoDir, "commit", "-m", "chore: initial human scaffold")

	// Commit 2: AI commit (lines 3-4) with trailers and tools.
	writeFile(t, filePath, "package main\nfunc human() {}\nfunc aiOne() {}\nfunc aiTwo() {}\n", 0o644)
	mustGit(t, env.repoDir, "add", "app.go")
	mustGit(t, env.repoDir,
		"-c", "user.name=Ada Lovelace by claude-sonnet-4",
		"commit",
		"-m", "feat: add ai functions",
		"-m", "Assisted-by: pi:claude-sonnet-4 [go-test] [golangci-lint]\nX-Agent-Implementer: anthropic/claude-sonnet-4\nX-Agent-Harness: pi@1.0.0",
	)

	// Commit 3: Reviewer-only commit adding line 5, and splitting human/AI hunks.
	writeFile(t, filePath, "package main\n// reviewed\nfunc human() {}\nfunc aiOne() {}\nfunc aiTwo() {}\n", 0o644)
	mustGit(t, env.repoDir, "add", "app.go")
	mustGit(t, env.repoDir, "commit", "-m", "docs: reviewed", "-m", "X-Agent-Reviewer: openai/o3")

	// Uncommitted working-tree line (line 6).
	writeFile(t, filePath, "package main\n// reviewed\nfunc human() {}\nfunc aiOne() {}\nfunc aiTwo() {}\n// dirty\n", 0o644)

	lines, err := repo.BlameFile(BlameOptions{File: "app.go"})
	if err != nil {
		t.Fatalf("BlameFile: %v", err)
	}
	if len(lines) != 6 {
		t.Fatalf("len(lines) = %d, want 6", len(lines))
	}

	// Line 1: human.
	if lines[0].Uncommitted || lines[0].Attribution.IsAI || lines[0].AuthorName != "Ada Lovelace" {
		t.Errorf("line 1 unexpected: %+v", lines[0])
	}
	// Line 2: reviewer-only AI.
	if !lines[1].Attribution.IsAI || lines[1].Attribution.Metadata.Reviewer != "openai/o3" {
		t.Errorf("line 2 reviewer unexpected: %+v", lines[1].Attribution)
	}
	// Line 3: still human commit 1.
	if lines[2].Attribution.IsAI || lines[2].Content != "func human() {}" {
		t.Errorf("line 3 unexpected: %+v", lines[2])
	}
	// Lines 4 & 5: repeated AI SHA cached with full Body & Tools.
	for _, idx := range []int{3, 4} {
		if !lines[idx].Attribution.IsAI || lines[idx].Attribution.PrimaryModel != "anthropic/claude-sonnet-4" {
			t.Errorf("line %d AI attribution unexpected: %+v", idx+1, lines[idx].Attribution)
		}
		if len(lines[idx].Attribution.Metadata.Tools) != 2 {
			t.Errorf("line %d tools = %v, want 2 tools", idx+1, lines[idx].Attribution.Metadata.Tools)
		}
		if lines[idx].Attribution.AuthorBaseName != "Ada Lovelace" {
			t.Errorf("line %d AuthorBaseName = %q, want Ada Lovelace", idx+1, lines[idx].Attribution.AuthorBaseName)
		}
	}
	// Line 6: uncommitted working-tree line.
	if !lines[5].Uncommitted || lines[5].Attribution.IsAI || lines[5].Content != "// dirty" {
		t.Errorf("line 6 uncommitted unexpected: %+v", lines[5])
	}

	// -L range + Rev query.
	ranged, err := repo.BlameFile(BlameOptions{
		File:       "app.go",
		Rev:        "HEAD~1",
		LineRanges: []string{"3,4"},
	})
	if err != nil {
		t.Fatalf("BlameFile -L HEAD~1: %v", err)
	}
	if len(ranged) != 2 || ranged[0].FinalLine != 3 || ranged[1].FinalLine != 4 {
		t.Fatalf("ranged blame unexpected: %+v", ranged)
	}

	// Empty tracked file.
	emptyFile := filepath.Join(env.repoDir, "empty.txt")
	writeFile(t, emptyFile, "", 0o644)
	mustGit(t, env.repoDir, "add", "empty.txt")
	mustGit(t, env.repoDir, "commit", "-m", "chore: add empty file")
	emptyLines, err := repo.BlameFile(BlameOptions{File: "empty.txt"})
	if err != nil || len(emptyLines) != 0 {
		t.Fatalf("empty file blame = (%d, %v), want (0, nil)", len(emptyLines), err)
	}

	// Missing file returns error.
	if _, err := repo.BlameFile(BlameOptions{File: "does-not-exist.go"}); err == nil {
		t.Fatal("expected error for missing file")
	}
}

func TestStreamLog(t *testing.T) {
	env := setupTestRepo(t)
	repo, err := Discover(env.repoDir)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}

	// Unborn empty repo returns nil with 0 entries.
	var emptyCount int
	if err := repo.StreamLog(LogQueryOptions{}, func(CommitLogEntry) error {
		emptyCount++
		return nil
	}); err != nil || emptyCount != 0 {
		t.Fatalf("empty repo StreamLog = (%d, %v), want (0, nil)", emptyCount, err)
	}

	// Commit 1: Subject-only ("fix: foo" must NOT be treated as a trailer).
	writeFile(t, filepath.Join(env.repoDir, "a.txt"), "one\n", 0o644)
	mustGit(t, env.repoDir, "add", "a.txt")
	mustGit(t, env.repoDir, "commit", "-m", "fix: foo")

	// Commit 2: Large body (> 128KB) with trailers.
	largePara := strings.Repeat("A", 130*1024)
	writeFile(t, filepath.Join(env.repoDir, "b.txt"), "two\nline2\n", 0o644)
	mustGit(t, env.repoDir, "add", "b.txt")
	msgFile := filepath.Join(env.root, "large_msg.txt")
	if err := os.WriteFile(msgFile, []byte("feat: large commit\n\n"+largePara+"\n\nAssisted-by: pi:gpt-6-astra [go-test]\nX-Agent-Implementer: openai/gpt-6-astra\nX-Agent-Harness: pi@1.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, env.repoDir, "commit", "-F", msgFile)

	// Commit 3: Another commit on a.txt.
	writeFile(t, filepath.Join(env.repoDir, "a.txt"), "one\nupdated\n", 0o644)
	mustGit(t, env.repoDir, "add", "a.txt")
	mustGit(t, env.repoDir, "commit", "-m", "chore: update a")

	var all []CommitLogEntry
	if err := repo.StreamLog(LogQueryOptions{IncludeNumstat: true}, func(e CommitLogEntry) error {
		all = append(all, e)
		return nil
	}); err != nil {
		t.Fatalf("StreamLog all: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("len(all) = %d, want 3", len(all))
	}

	// Subject-only commit (#1, last in reverse-chronological list).
	c1 := all[2]
	if c1.Subject != "fix: foo" || c1.Body != "" || c1.Attribution.IsAI {
		t.Errorf("subject-only commit unexpected: subject=%q body=%q isAI=%v", c1.Subject, c1.Body, c1.Attribution.IsAI)
	}
	if c1.Additions != 1 || c1.Deletions != 0 {
		t.Errorf("c1 numstat = +%d/-%d, want +1/-0", c1.Additions, c1.Deletions)
	}

	// Large commit (#2).
	c2 := all[1]
	if len(c2.Body) < 130*1024 || !c2.Attribution.IsAI || c2.Attribution.PrimaryModel != "openai/gpt-6-astra" {
		t.Errorf("large commit unexpected: bodyLen=%d attr=%+v", len(c2.Body), c2.Attribution)
	}
	if c2.Additions != 2 || c2.Deletions != 0 {
		t.Errorf("c2 numstat = +%d/-%d, want +2/-0", c2.Additions, c2.Deletions)
	}

	// Path filtering via Args containing "--".
	var aOnly []CommitLogEntry
	if err := repo.StreamLog(LogQueryOptions{
		Args: []string{"--no-merges", "--", "a.txt"},
	}, func(e CommitLogEntry) error {
		aOnly = append(aOnly, e)
		return nil
	}); err != nil {
		t.Fatalf("StreamLog with -- path: %v", err)
	}
	if len(aOnly) != 2 {
		t.Fatalf("aOnly len = %d, want 2", len(aOnly))
	}

	// ErrStop early termination returns nil.
	var stoppedCount int
	if err := repo.StreamLog(LogQueryOptions{}, func(CommitLogEntry) error {
		stoppedCount++
		return ErrStop
	}); err != nil || stoppedCount != 1 {
		t.Fatalf("ErrStop = (%d, %v), want (1, nil)", stoppedCount, err)
	}

	// Callback error propagation.
	sentinel := errors.New("boom")
	if err := repo.StreamLog(LogQueryOptions{}, func(CommitLogEntry) error {
		return sentinel
	}); !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel error, got %v", err)
	}

	// Invalid rev range returns error.
	if err := repo.StreamLog(LogQueryOptions{RevRange: "no-such-ref..HEAD"}, func(CommitLogEntry) error {
		return nil
	}); err == nil {
		t.Fatal("expected error for invalid RevRange")
	}
}
