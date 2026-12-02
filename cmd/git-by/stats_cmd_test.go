package main

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/XYZ1024-alt/git-by/internal/stats"
)

func assertStrictXMLFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read XML file %s: %v", path, err)
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = true
	for {
		_, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("XML %s is not strict valid XML: %v\n%s", path, err, string(data))
		}
	}
	return string(data)
}

func TestStats_M4FlagsValidationAndHelp(t *testing.T) {
	env := newTestRepo(t)
	repo := env.repoDir

	env.writeFile(repo, "init.txt", "hello\n")
	env.mustGit(repo, nil, "add", "init.txt")
	env.mustGit(repo, nil, "commit", "-m", "chore: init")

	helpOut := env.mustRunApp(repo, nil, "stats", "--help")
	for _, flag := range []string{
		"--since", "--until", "--path", "--author",
		"--trend", "--repo", "--repos", "--normalize",
		"--format", "--json", "--badge", "--badge-style",
		"--shields", "--theme", "--top", "--no-color",
	} {
		if !strings.Contains(helpOut, flag) {
			t.Errorf("stats --help missing flag %q:\n%s", flag, helpOut)
		}
	}

	invalidCases := [][]string{
		{"stats", "--until"},
		{"stats", "--until="},
		{"stats", "--path"},
		{"stats", "--path="},
		{"stats", "--author"},
		{"stats", "--author="},
		{"stats", "--trend"},
		{"stats", "--trend=day"},
		{"stats", "--repo"},
		{"stats", "--repos="},
		{"stats", "--repos", "a,,b"},
		{"stats", "--format", "xml"},
		{"stats", "--json", "--format", "md"},
		{"stats", "--format", "md", "--json"},
		{"stats", "--badge-style", "neon"},
		{"stats", "--badge-style", "shields"},
		{"stats", "--shields"},
		{"stats", "--shields="},
		{"stats", "--unknown-flag"},
		{"stats", "HEAD~1..HEAD", "extra-pos"},
		{"stats", "--", "HEAD~1..HEAD", "extra-pos"},
	}
	for _, tc := range invalidCases {
		code, _, errOut := env.runApp(repo, nil, tc...)
		if code == 0 {
			t.Errorf("expected non-zero exit for %v, got 0", tc)
		}
		if strings.TrimSpace(errOut) == "" {
			t.Errorf("expected error message on stderr for %v", tc)
		}
	}
}

func TestStats_M4EndToEndCLI(t *testing.T) {
	env := newTestRepo(t)
	repo1 := env.repoDir
	repo2 := filepath.Join(env.rootDir, "repo2")
	if err := os.MkdirAll(repo2, 0o755); err != nil {
		t.Fatal(err)
	}
	env.mustGit(repo2, nil, "init", "-b", "main")
	env.mustGit(repo2, nil, "config", "user.name", "Alice Lovelace")
	env.mustGit(repo2, nil, "config", "user.email", "alice@example.com")

	commitDated := func(dir, rel, content, msg, author, date string, extra ...string) {
		env.writeFile(dir, rel, content)
		env.mustGit(dir, nil, "add", "--", filepath.FromSlash(rel))
		fullMsg := msg
		if len(extra) > 0 {
			fullMsg += "\n\n" + strings.Join(extra, "\n")
		}
		e := map[string]string{
			"GIT_AUTHOR_DATE":    date,
			"GIT_COMMITTER_DATE": date,
			"GIT_AUTHOR_NAME":    author,
			"GIT_COMMITTER_NAME": author,
		}
		env.mustGit(dir, e, "commit", "-m", fullMsg)
	}

	// Repo1 commits
	commitDated(repo1, "packages/api/base.go", "package api\n", "chore: pre-tag", "Alice", "2026-01-05T10:00:00Z")
	env.mustGit(repo1, nil, "tag", "v0.1.0")
	commitDated(repo1, "packages/api/svc.go", "package api\nfunc A() {}\n", "feat: svc", "Alice", "2026-01-19T10:00:00Z",
		"Assisted-by: pi:claude-sonnet-5.5 [go-test]",
		"X-Agent-Implementer: claude-sonnet-5.5",
		"X-Agent-Harness: pi@1.0.0")
	commitDated(repo1, "packages/web/ui.ts", "export const x = 1;\nexport const y = 2;\n", "feat: ui", "Bob", "2026-02-09T10:00:00Z",
		"Assisted-by: cursor:gpt-6-astra [vitest]",
		"X-Agent-Implementer: openai/gpt-6-astra",
		"X-Agent-Harness: cursor@1.0.0")

	// Repo2 commit
	commitDated(repo2, "lib.go", "package lib\nvar L = 1\n", "feat: lib", "Alice", "2026-02-15T10:00:00Z",
		"Assisted-by: pi:claude-sonnet-5.5 [golangci-lint]",
		"X-Agent-Implementer: anthropic/claude-sonnet-5.5",
		"X-Agent-Harness: PI@2.0.0")

	// 1) Invalid rev-range fails cleanly
	if code, _, _ := env.runApp(repo1, nil, "stats", "v9.9.9..HEAD"); code == 0 {
		t.Fatal("expected exit 1 for v9.9.9..HEAD")
	}

	// 2) Subdir cwd + --path relative + positional rev-range + --normalize
	subDir := filepath.Join(repo1, "packages")
	pathArg := "api"
	jsonOut := env.mustRunApp(subDir, nil, "stats", "--json", "--path", pathArg, "--normalize", "v0.1.0..HEAD")
	var rep stats.Report
	if err := json.Unmarshal([]byte(jsonOut), &rep); err != nil {
		t.Fatalf("decode JSON failed: %v\n%s", err, jsonOut)
	}
	if rep.TotalCommits != 1 || rep.TotalLines != 2 || !rep.Normalized {
		t.Errorf("subdir --path + revRange unexpected report: %+v", rep)
	}
	if len(rep.Implementers) != 1 || rep.Implementers[0].Model != "anthropic/claude-sonnet-5.5" || rep.Implementers[0].Lines != 2 {
		t.Errorf("expected normalized implementer with 2 lines, got %+v", rep.Implementers)
	}
	if len(rep.Tools) != 1 || rep.Tools[0].Model != "go-test" {
		t.Errorf("expected go-test tool, got %+v", rep.Tools)
	}

	// 3) --author + --until + --trend week + --format md + --badge + --shields
	cardRel := filepath.Join("out", "card.svg")
	shieldsRel := filepath.Join("out", "shields.svg")
	mdOut := env.mustRunApp(repo1, nil, "stats",
		"--author", "Alice",
		"--until", "2026-02-01T00:00:00Z",
		"--trend", "week",
		"--format", "md",
		"--badge", cardRel,
		"--shields", shieldsRel,
	)
	if strings.Contains(mdOut, "\x1b[") {
		t.Errorf("--format md emitted ANSI:\n%q", mdOut)
	}
	if !strings.Contains(mdOut, "# AI Provenance Report") || !strings.Contains(mdOut, "go-test") {
		t.Errorf("--format md missing expected content:\n%s", mdOut)
	}
	cardXML := assertStrictXMLFile(t, filepath.Join(repo1, cardRel))
	if !strings.Contains(cardXML, "AI RATIO TREND") {
		t.Errorf("card SVG missing trend section:\n%s", cardXML)
	}
	shieldsXML := assertStrictXMLFile(t, filepath.Join(repo1, shieldsRel))
	if !strings.Contains(shieldsXML, `height="20"`) || !strings.Contains(shieldsXML, "AI") {
		t.Errorf("shields SVG unexpected:\n%s", shieldsXML)
	}

	// 4) --badge <out> --badge-style shields
	shieldsStyleRel := filepath.Join("out", "style-shields.svg")
	_ = env.mustRunApp(repo1, map[string]string{"NO_COLOR": "1"}, "stats", "--badge", shieldsStyleRel, "--badge-style", "shields")
	styledXML := assertStrictXMLFile(t, filepath.Join(repo1, shieldsStyleRel))
	if !strings.Contains(styledXML, `height="20"`) {
		t.Errorf("--badge-style shields did not produce 20px Shields SVG:\n%s", styledXML)
	}

	// 5) Multi-repo from NON-GIT parent dir (--repos CSV and repeatable --repo), plus --trend month
	nonGitWork := filepath.Join(env.rootDir, "non-git-root")
	if err := os.MkdirAll(nonGitWork, 0o755); err != nil {
		t.Fatal(err)
	}
	multiJSON := env.mustRunApp(nonGitWork, nil, "stats", "--repos", repo1+","+repo2, "--normalize", "--trend", "month", "--json")
	var multiRep stats.Report
	if err := json.Unmarshal([]byte(multiJSON), &multiRep); err != nil {
		t.Fatalf("decode multi JSON failed: %v\n%s", err, multiJSON)
	}
	if multiRep.TotalCommits != 4 || multiRep.AI.Commits != 3 || len(multiRep.Repos) != 2 || len(multiRep.Trends) != 2 {
		t.Errorf("multi-repo report unexpected: %+v", multiRep)
	}
	if len(multiRep.Harnesses) == 0 || multiRep.Harnesses[0].Model != "pi" || multiRep.Harnesses[0].Commits != 2 {
		t.Errorf("expected normalized harness pi (2 commits) across repos, got %+v", multiRep.Harnesses)
	}

	// Repeatable --repo + terminal sparkline
	termOut := env.mustRunApp(nonGitWork, map[string]string{"NO_COLOR": "1"}, "stats", "--repo", repo1, "--repo", repo2, "--trend", "week")
	if !strings.Contains(termOut, "AI Ratio Trend") || !strings.Contains(termOut, "Repository Breakdown") {
		t.Errorf("multi-repo terminal missing trend or repo breakdown:\n%s", termOut)
	}

	// Non-git dir inside --repos fails cleanly mentioning invalid path
	badRepo := filepath.Join(nonGitWork, "not-a-repo")
	if err := os.MkdirAll(badRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := env.runApp(nonGitWork, nil, "stats", "--repos", repo1+","+badRepo)
	if code == 0 || !strings.Contains(errOut, "not-a-repo") {
		t.Errorf("expected exit 1 mentioning 'not-a-repo', got code=%d stderr=%s", code, errOut)
	}

	// Windows backslash --path smoke check
	if runtime.GOOS == "windows" {
		winJSON := env.mustRunApp(repo1, nil, "stats", "--json", "--path", `packages\api`)
		var winRep stats.Report
		if err := json.Unmarshal([]byte(winJSON), &winRep); err != nil {
			t.Fatal(err)
		}
		if winRep.TotalCommits != 2 {
			t.Errorf("Windows backslash --path expected 2 commits, got %d", winRep.TotalCommits)
		}
	}
}

func TestStats_M4Regression_MultiRepoDedupAndEmptyMarkdown(t *testing.T) {
	env := newTestRepo(t)
	r1 := env.repoDir
	r2 := filepath.Join(env.rootDir, "r2")
	emptyRepo := filepath.Join(env.rootDir, "empty-repo")
	binRepo := filepath.Join(env.rootDir, "bin-repo")
	for _, d := range []string{r2, emptyRepo, binRepo} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		env.mustGit(d, nil, "init", "-b", "main")
		env.mustGit(d, nil, "config", "user.name", "Alice")
		env.mustGit(d, nil, "config", "user.email", "alice@example.com")
	}

	env.writeFile(r1, "main.go", "package main\nfunc main() {}\n")
	env.mustGit(r1, nil, "add", "main.go")
	env.mustGit(r1, nil, "commit", "-m", "chore: root")

	r1Sub := filepath.Join(r1, "sub")
	env.writeFile(r1, "sub/a.go", "package sub\nfunc A() {}\n")
	env.mustGit(r1, nil, "add", "sub/a.go")
	env.mustGit(r1, nil, "commit", "-m", "feat: sub\n\nAssisted-by: pi:claude-sonnet-5.5 [go-test]\nX-Agent-Implementer: anthropic/claude-sonnet-5.5")

	env.writeFile(r2, "b.go", "package r2\nvar B = 1\n")
	env.mustGit(r2, nil, "add", "b.go")
	env.mustGit(r2, nil, "commit", "-m", "feat: r2\n\nAssisted-by: cursor:gpt-6-astra [vitest]\nX-Agent-Implementer: openai/gpt-6-astra")

	// 1) Duplicate --repo r1 --repo r1 must not double-count
	outDup := env.mustRunApp(env.rootDir, nil, "stats", "--repo", r1, "--repo", r1, "--json")
	var repDup stats.Report
	if err := json.Unmarshal([]byte(outDup), &repDup); err != nil {
		t.Fatalf("decode JSON failed: %v\n%s", err, outDup)
	}
	if repDup.TotalCommits != 2 || len(repDup.Repos) != 1 {
		t.Errorf("--repo r1 --repo r1 double-counted: %+v", repDup)
	}

	// 2) Overlapping --repo r1/sub --repo r1 must deduplicate and label RepoDir as r1 root
	outSub := env.mustRunApp(env.rootDir, nil, "stats", "--repo", r1Sub, "--repo", r1, "--repo", r2, "--json")
	var repSub stats.Report
	if err := json.Unmarshal([]byte(outSub), &repSub); err != nil {
		t.Fatalf("decode JSON failed: %v\n%s", err, outSub)
	}
	if repSub.TotalCommits != 3 || len(repSub.Repos) != 2 {
		t.Errorf("--repo r1/sub --repo r1 --repo r2 unexpected counts: %+v", repSub)
	}
	if !strings.EqualFold(filepath.Clean(repSub.Repos[0].RepoDir), filepath.Clean(r1)) {
		t.Errorf("Repos[0].RepoDir = %q, want %q", repSub.Repos[0].RepoDir, filepath.Clean(r1))
	}

	// 3) Empty repo --format md must show 0.0% in Total row
	emptyMD := env.mustRunApp(emptyRepo, nil, "stats", "--format", "md")
	wantEmptyTotal := "| **Total** | **0** | **0.0%** | **+0** | **-0** | **0.0%** |"
	if !strings.Contains(emptyMD, wantEmptyTotal) || strings.Contains(emptyMD, "100.0%") {
		t.Errorf("empty repo --format md unexpected Total row:\n%s", emptyMD)
	}

	// 4) Binary-only commit repo --format md must show 100.0% Commit % and 0.0% LOC %
	if err := os.WriteFile(filepath.Join(binRepo, "blob.bin"), []byte{0x00, 0xff, 0x01, 0x02}, 0o644); err != nil {
		t.Fatal(err)
	}
	env.mustGit(binRepo, nil, "add", "blob.bin")
	env.mustGit(binRepo, nil, "commit", "-m", "chore: bin")
	binMD := env.mustRunApp(binRepo, nil, "stats", "--format", "md")
	wantBinTotal := "| **Total** | **1** | **100.0%** | **+0** | **-0** | **0.0%** |"
	if !strings.Contains(binMD, wantBinTotal) {
		t.Errorf("binary-only repo --format md unexpected Total row:\n%s", binMD)
	}
}

func TestStats_M4Regression_SingleRepoPathEdgeCases(t *testing.T) {
	env := newTestRepo(t)
	r1 := env.repoDir
	repoBase := filepath.Base(r1)

	// Commit 1 (human): root files including space path and leading-dash filename
	env.writeFile(r1, "-dashfile.txt", "dash\n")
	env.writeFile(r1, filepath.Join("dir with spaces", "my file.go"), "package sp\nvar S = 1\n")
	env.mustGit(r1, nil, "add", "--", "-dashfile.txt", "dir with spaces/my file.go")
	env.mustGit(r1, nil, "commit", "-m", "chore: root special paths")

	// Commit 2 (AI): pkgA/nested (2 lines)
	env.writeFile(r1, filepath.Join("pkgA", "nested", "a.txt"), "line1\nline2\n")
	env.mustGit(r1, nil, "add", "--", "pkgA/nested/a.txt")
	env.mustGit(r1, nil, "commit", "-m", "feat: pkgA nested\n\nAssisted-by: pi:claude-sonnet-5.5 [go-test]\nX-Agent-Implementer: anthropic/claude-sonnet-5.5")

	// Commit 3 (AI): pkgB (4 lines)
	env.writeFile(r1, filepath.Join("pkgB", "b.txt"), "b1\nb2\nb3\nb4\n")
	env.mustGit(r1, nil, "add", "--", "pkgB/b.txt")
	env.mustGit(r1, nil, "commit", "-m", "feat: pkgB\n\nAssisted-by: cursor:gpt-6-astra [vitest]\nX-Agent-Implementer: openai/gpt-6-astra")

	// Commit 4 (human): pkgA direct file (1 line)
	env.writeFile(r1, filepath.Join("pkgA", "top.txt"), "top\n")
	env.mustGit(r1, nil, "add", "--", "pkgA/top.txt")
	env.mustGit(r1, nil, "commit", "-m", "docs: pkgA top")

	// Outside directory for boundary escape checks
	outsideDir := filepath.Join(env.rootDir, "outside")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}

	decodeReport := func(workDir string, args ...string) stats.Report {
		t.Helper()
		out := env.mustRunApp(workDir, nil, args...)
		var rep stats.Report
		if err := json.Unmarshal([]byte(out), &rep); err != nil {
			t.Fatalf("decode JSON from %q (%v): %v\n%s", workDir, args, err, out)
		}
		return rep
	}

	nestedDir := filepath.Join(r1, "pkgA", "nested")

	// 1) Normal root & subdir --path variants
	if rep := decodeReport(r1, "stats", "--path", ".", "--json"); rep.TotalCommits != 4 || rep.TotalLines != 10 {
		t.Errorf("root --path . = (%d,%d), want (4,10)", rep.TotalCommits, rep.TotalLines)
	}
	if rep := decodeReport(r1, "stats", "--path", "dir with spaces/my file.go", "--json"); rep.TotalCommits != 1 || rep.TotalLines != 2 {
		t.Errorf("root --path space file = (%d,%d), want (1,2)", rep.TotalCommits, rep.TotalLines)
	}
	if rep := decodeReport(r1, "stats", "--path", "-dashfile.txt", "--json"); rep.TotalCommits != 1 || rep.TotalLines != 1 {
		t.Errorf("root --path -dashfile.txt = (%d,%d), want (1,1)", rep.TotalCommits, rep.TotalLines)
	}
	if rep := decodeReport(r1, "stats", "--path", "does-not-exist", "--json"); rep.TotalCommits != 0 || rep.TotalLines != 0 {
		t.Errorf("root --path does-not-exist = (%d,%d), want (0,0)", rep.TotalCommits, rep.TotalLines)
	}
	if code, _, _ := env.runApp(r1, nil, "stats", "--path", "../outside", "--json"); code == 0 {
		t.Error("expected non-zero exit for root --path ../outside")
	}
	if runtime.GOOS == "windows" {
		if rep := decodeReport(r1, "stats", "--path", `pkgA\nested`, "--json"); rep.TotalCommits != 1 || rep.TotalLines != 2 {
			t.Errorf("Windows backslash --path = (%d,%d), want (1,2)", rep.TotalCommits, rep.TotalLines)
		}
	}

	// Subdir (pkgA/nested) variants
	if rep := decodeReport(nestedDir, "stats", "--json"); rep.TotalCommits != 4 || rep.RepoName != repoBase {
		t.Errorf("subdir no --path = (commits=%d, name=%q), want (4, %q)", rep.TotalCommits, rep.RepoName, repoBase)
	}
	if rep := decodeReport(nestedDir, "stats", "--path", ".", "--json"); rep.TotalCommits != 1 || rep.TotalLines != 2 || rep.RepoName != repoBase {
		t.Errorf("subdir --path . = (%d,%d,%q), want (1,2,%q)", rep.TotalCommits, rep.TotalLines, rep.RepoName, repoBase)
	}
	if rep := decodeReport(nestedDir, "stats", "--path", "..", "--json"); rep.TotalCommits != 2 || rep.TotalLines != 3 {
		t.Errorf("subdir --path .. = (%d,%d), want (2,3)", rep.TotalCommits, rep.TotalLines)
	}
	if rep := decodeReport(nestedDir, "stats", "--path", "../../pkgB", "--json"); rep.TotalCommits != 1 || rep.TotalLines != 4 {
		t.Errorf("subdir --path ../../pkgB = (%d,%d), want (1,4)", rep.TotalCommits, rep.TotalLines)
	}
	if rep := decodeReport(nestedDir, "stats", "--path", "../../dir with spaces/my file.go", "--json"); rep.TotalCommits != 1 || rep.TotalLines != 2 {
		t.Errorf("subdir --path space file = (%d,%d), want (1,2)", rep.TotalCommits, rep.TotalLines)
	}
	if rep := decodeReport(nestedDir, "stats", "--path", "../../-dashfile.txt", "--json"); rep.TotalCommits != 1 || rep.TotalLines != 1 {
		t.Errorf("subdir --path -dashfile.txt = (%d,%d), want (1,1)", rep.TotalCommits, rep.TotalLines)
	}
	if rep := decodeReport(nestedDir, "stats", "--path", filepath.Join(r1, "pkgB"), "--json"); rep.TotalCommits != 1 || rep.TotalLines != 4 {
		t.Errorf("subdir abs --path pkgB = (%d,%d), want (1,4)", rep.TotalCommits, rep.TotalLines)
	}
	if rep := decodeReport(nestedDir, "stats", "--path", ":/pkgB", "--json"); rep.TotalCommits != 1 || rep.TotalLines != 4 {
		t.Errorf("subdir :/pkgB = (%d,%d), want (1,4)", rep.TotalCommits, rep.TotalLines)
	}
	if rep := decodeReport(nestedDir, "stats", "--path", ":(top)pkgB", "--json"); rep.TotalCommits != 1 || rep.TotalLines != 4 {
		t.Errorf("subdir :(top)pkgB = (%d,%d), want (1,4)", rep.TotalCommits, rep.TotalLines)
	}
	if code, _, _ := env.runApp(nestedDir, nil, "stats", "--path", "../../../outside", "--json"); code == 0 {
		t.Error("expected non-zero exit for subdir --path ../../../outside")
	}

	// 2) Symlinked repo & outside-subdir symlink (skip only symlink subtest if unprivileged Windows denies os.Symlink)
	t.Run("symlink", func(t *testing.T) {
		symRepo := filepath.Join(env.rootDir, "alpha-symlink")
		if err := os.Symlink(r1, symRepo); err != nil {
			t.Skipf("os.Symlink unavailable (unprivileged Windows): %v", err)
		}
		symNested := filepath.Join(symRepo, "pkgA", "nested")
		if rep := decodeReport(symNested, "stats", "--path", ".", "--json"); rep.TotalCommits != 1 || rep.TotalLines != 2 || rep.RepoName != repoBase {
			t.Errorf("symlink subdir --path . = (%d,%d,%q), want (1,2,%q)", rep.TotalCommits, rep.TotalLines, rep.RepoName, repoBase)
		}
		if rep := decodeReport(symNested, "stats", "--path", "../../pkgB", "--json"); rep.TotalCommits != 1 || rep.TotalLines != 4 {
			t.Errorf("symlink subdir --path ../../pkgB = (%d,%d), want (1,4)", rep.TotalCommits, rep.TotalLines)
		}
		if rep := decodeReport(symNested, "stats", "--path", filepath.Join(symRepo, "pkgB"), "--json"); rep.TotalCommits != 1 || rep.TotalLines != 4 {
			t.Errorf("symlink subdir abs link/pkgB = (%d,%d), want (1,4)", rep.TotalCommits, rep.TotalLines)
		}
		if rep := decodeReport(symNested, "stats", "--path", filepath.Join(r1, "pkgB"), "--json"); rep.TotalCommits != 1 || rep.TotalLines != 4 {
			t.Errorf("symlink subdir abs r1/pkgB = (%d,%d), want (1,4)", rep.TotalCommits, rep.TotalLines)
		}
		if code, _, _ := env.runApp(symNested, nil, "stats", "--path", "../../../outside", "--json"); code == 0 {
			t.Error("expected non-zero exit for symlink --path ../../../outside")
		}

		outSubSym := filepath.Join(env.rootDir, "outside-sub-sym")
		if err := os.Symlink(filepath.Join(r1, "pkgA"), outSubSym); err != nil {
			t.Fatalf("os.Symlink(outside-sub-sym) failed unexpectedly: %v", err)
		}
		if rep := decodeReport(filepath.Join(outSubSym, "nested"), "stats", "--path", ".", "--json"); rep.TotalCommits != 1 || rep.TotalLines != 2 || rep.RepoName != repoBase {
			t.Errorf("outside-sub-sym/nested --path . = (%d,%d,%q), want (1,2,%q)", rep.TotalCommits, rep.TotalLines, rep.RepoName, repoBase)
		}
	})

	// 3) Windows NTFS directory junctions (deterministic, NO t.Skip)
	if runtime.GOOS == "windows" {
		mkJunction := func(link, target string) {
			t.Helper()
			out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
			if err != nil {
				t.Fatalf("mklink /J %q %q failed: %v\noutput: %s", link, target, err, string(out))
			}
		}

		juncRepo := filepath.Join(env.rootDir, "alpha-junction")
		mkJunction(juncRepo, r1)
		juncNested := filepath.Join(juncRepo, "pkgA", "nested")

		if rep := decodeReport(juncNested, "stats", "--path", ".", "--json"); rep.TotalCommits != 1 || rep.TotalLines != 2 || rep.RepoName != repoBase {
			t.Errorf("junction subdir --path . = (%d,%d,%q), want (1,2,%q)", rep.TotalCommits, rep.TotalLines, rep.RepoName, repoBase)
		}
		if rep := decodeReport(juncNested, "stats", "--path", "../../pkgB", "--json"); rep.TotalCommits != 1 || rep.TotalLines != 4 {
			t.Errorf("junction subdir --path ../../pkgB = (%d,%d), want (1,4)", rep.TotalCommits, rep.TotalLines)
		}
		if code, _, _ := env.runApp(juncNested, nil, "stats", "--path", "../../../outside", "--json"); code == 0 {
			t.Error("expected non-zero exit for junction --path ../../../outside")
		}

		outSubJunc := filepath.Join(env.rootDir, "outside-sub-junc")
		mkJunction(outSubJunc, filepath.Join(r1, "pkgA"))
		if rep := decodeReport(filepath.Join(outSubJunc, "nested"), "stats", "--path", ".", "--json"); rep.TotalCommits != 1 || rep.TotalLines != 2 || rep.RepoName != repoBase {
			t.Errorf("outside-sub-junc/nested --path . = (%d,%d,%q), want (1,2,%q)", rep.TotalCommits, rep.TotalLines, rep.RepoName, repoBase)
		}
	}

	// 4) Linked worktree subdir
	wt1 := filepath.Join(env.rootDir, "wt1")
	env.mustGit(r1, nil, "worktree", "add", "-b", "wt-branch", wt1)
	if rep := decodeReport(filepath.Join(wt1, "pkgA", "nested"), "stats", "--path", ".", "--json"); rep.TotalCommits != 1 || rep.TotalLines != 2 || rep.RepoName != "wt1" {
		t.Errorf("worktree subdir --path . = (%d,%d,%q), want (1,2,\"wt1\")", rep.TotalCommits, rep.TotalLines, rep.RepoName)
	}

	// 5) Bare repository
	bareDir := filepath.Join(env.rootDir, "bare.git")
	env.mustGit(env.rootDir, nil, "clone", "--bare", r1, bareDir)
	if rep := decodeReport(bareDir, "stats", "--json"); rep.TotalCommits != 4 || rep.RepoName != "bare.git" {
		t.Errorf("bare repo no --path = (commits=%d, name=%q), want (4, \"bare.git\")", rep.TotalCommits, rep.RepoName)
	}
	if rep := decodeReport(bareDir, "stats", "--path", "pkgB", "--json"); rep.TotalCommits != 1 || rep.TotalLines != 4 || rep.RepoName != "bare.git" {
		t.Errorf("bare repo --path pkgB = (%d,%d,%q), want (1,4,\"bare.git\")", rep.TotalCommits, rep.TotalLines, rep.RepoName)
	}
}
