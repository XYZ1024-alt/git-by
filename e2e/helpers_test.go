//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/XYZ1024-alt/git-by/internal/setup"
	"github.com/XYZ1024-alt/git-by/internal/shim"
)

const cmdTimeout = 30 * time.Second

var (
	builtBinPath string
	builtBinDir  string
	repoRoot     string
	gitDirPath   string
	realGitPath  string
	hostShimDir  string
	ansiRe       = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)
)

func TestMain(m *testing.M) {
	root, err := resolveRepoRoot()
	if err != nil {
		fmt.Fprintf(os.Stderr, "e2e TestMain: resolve repo root: %v\n", err)
		os.Exit(1)
	}
	repoRoot = root

	if h, hErr := os.UserHomeDir(); hErr == nil && h != "" {
		hostShimDir = filepath.Clean(setup.ShimDir(h, os.LookupEnv))
	}

	gitExe, err := shim.ResolveRealGit(os.LookupEnv, "", hostShimDir, runtime.GOOS)
	if err != nil {
		gitExe, err = exec.LookPath("git")
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "e2e TestMain: real git not found on PATH: %v\n", err)
		os.Exit(1)
	}
	realGitPath = gitExe
	gitDirPath = filepath.Dir(gitExe)

	binDir, err := os.MkdirTemp("", "git-by-e2e-bin-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "e2e TestMain: create temp bin dir: %v\n", err)
		os.Exit(1)
	}
	builtBinDir = binDir

	binName := "git-by"
	if runtime.GOOS == "windows" {
		binName = "git-by.exe"
	}
	builtBinPath = filepath.Join(builtBinDir, binName)

	buildCmd := exec.Command("go", "build", "-o", builtBinPath, "./cmd/git-by")
	buildCmd.Dir = repoRoot
	if out, err := buildCmd.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "e2e TestMain: go build ./cmd/git-by failed: %v\n%s\n", err, string(out))
		_ = os.RemoveAll(builtBinDir)
		os.Exit(1)
	}

	code := m.Run()
	_ = os.RemoveAll(builtBinDir)
	os.Exit(code)
}

func resolveRepoRoot() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	dir := wd
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("could not locate go.mod walking up from %s", wd)
		}
		dir = parent
	}
}

// RepoRoot returns the absolute path to the git-by repository root.
func RepoRoot() string { return repoRoot }

// BuiltBinPath returns the absolute path to the compiled git-by test binary.
func BuiltBinPath() string { return builtBinPath }

// BuiltBinDir returns the directory containing the compiled git-by test binary.
func BuiltBinDir() string { return builtBinDir }

// CmdResult captures the output and exit status of an external process invocation.
type CmdResult struct {
	ExitCode int
	Stdout   string
	Stderr   string
	Err      error
}

// Combined returns stdout and stderr concatenated with a newline separator when both are non-empty.
func (r CmdResult) Combined() string {
	switch {
	case r.Stdout != "" && r.Stderr != "":
		return r.Stdout + "\n" + r.Stderr
	case r.Stdout != "":
		return r.Stdout
	default:
		return r.Stderr
	}
}

// RequireSuccess fails the test immediately if the command exited non-zero.
func (r CmdResult) RequireSuccess(t *testing.T, contextDesc string) {
	t.Helper()
	if r.ExitCode != 0 {
		t.Fatalf("%s: expected exit 0, got %d (err=%v)\nstdout:\n%s\nstderr:\n%s",
			contextDesc, r.ExitCode, r.Err, r.Stdout, r.Stderr)
	}
}

// RequireFailure fails the test immediately if the command exited zero.
func (r CmdResult) RequireFailure(t *testing.T, contextDesc string) {
	t.Helper()
	if r.ExitCode == 0 {
		t.Fatalf("%s: expected non-zero exit code, got 0\nstdout:\n%s\nstderr:\n%s",
			contextDesc, r.Stdout, r.Stderr)
	}
}

// TestEnv encapsulates an isolated filesystem and environment for running git and git-by.
type TestEnv struct {
	t               *testing.T
	Root            string
	Home            string
	XDGConfigHome   string
	GlobalGitConfig string
	WorkRoot        string
	pathOverride    *string
}

// NewTestEnv creates an isolated environment rooted in t.TempDir() so host HOME,
// USERPROFILE, XDG_CONFIG_HOME, git configs, and GIT_BY_* variables never leak.
func NewTestEnv(t *testing.T) *TestEnv {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	xdg := filepath.Join(home, ".config")
	globalCfg := filepath.Join(root, ".gitconfig")
	workRoot := filepath.Join(root, "work")

	for _, dir := range []string{home, xdg, workRoot} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("create isolated dir %s: %v", dir, err)
		}
	}
	if err := os.WriteFile(globalCfg, []byte(""), 0o644); err != nil {
		t.Fatalf("create isolated global gitconfig %s: %v", globalCfg, err)
	}

	return &TestEnv{
		t:               t,
		Root:            root,
		Home:            home,
		XDGConfigHome:   xdg,
		GlobalGitConfig: globalCfg,
		WorkRoot:        workRoot,
	}
}

// WithMinimalPath returns a shallow copy of TestEnv whose PATH contains only git's directory
// (if onlyGit is true) or builtBinDir + git's directory (if onlyGit is false).
func (e *TestEnv) WithMinimalPath(onlyGit bool) *TestEnv {
	cp := *e
	var p string
	if onlyGit {
		p = gitDirPath
	} else {
		p = builtBinDir + string(os.PathListSeparator) + gitDirPath
	}
	cp.pathOverride = &p
	return &cp
}

// InstallShim runs `git-by setup --no-path --no-color` in the isolated HOME
// and returns the shim directory and full path to the shim git executable.
func (e *TestEnv) InstallShim(t *testing.T) (shimDir, shimPath string) {
	t.Helper()
	res := e.RunBinary(e.WorkRoot, nil, "", "setup", "--no-path", "--no-color")
	res.RequireSuccess(t, "git-by setup --no-path")
	shimDir = filepath.Join(e.Home, ".git-by", "shims")
	name := "git"
	if runtime.GOOS == "windows" {
		name = "git.exe"
	}
	shimPath = filepath.Join(shimDir, name)
	if _, err := os.Stat(shimPath); err != nil {
		t.Fatalf("expected shim binary at %s: %v", shimPath, err)
	}
	return shimDir, shimPath
}

func stripHostShimFromPath(raw string) string {
	if raw == "" || hostShimDir == "" {
		return raw
	}
	var kept []string
	for _, entry := range filepath.SplitList(raw) {
		if strings.TrimSpace(entry) == "" {
			continue
		}
		clean := filepath.Clean(strings.Trim(entry, `"`))
		if (runtime.GOOS == "windows" && strings.EqualFold(clean, hostShimDir)) || clean == hostShimDir {
			continue
		}
		kept = append(kept, entry)
	}
	return strings.Join(kept, string(os.PathListSeparator))
}

// WithShimFirstPATH returns a shallow copy of TestEnv whose PATH prepends
// shimDir ahead of builtBinDir and the host PATH (with any host ~/.git-by/shims
// stripped) so invoking `git` goes through the compiled test shim binary.
func (e *TestEnv) WithShimFirstPATH(shimDir string) *TestEnv {
	cp := *e
	parts := []string{shimDir, builtBinDir}
	if orig := stripHostShimFromPath(os.Getenv("PATH")); orig != "" {
		parts = append(parts, orig)
	}
	p := strings.Join(parts, string(os.PathListSeparator))
	cp.pathOverride = &p
	return &cp
}

// WithoutGitByOnPATH returns a shallow copy of TestEnv whose PATH excludes builtBinDir
// and any host directory containing a pre-installed git-by binary or host shim.
func (e *TestEnv) WithoutGitByOnPATH() *TestEnv {
	cp := *e
	origPath := stripHostShimFromPath(os.Getenv("PATH"))
	var kept []string
	for _, entry := range filepath.SplitList(origPath) {
		if entry == "" {
			continue
		}
		clean := filepath.Clean(entry)
		if strings.EqualFold(clean, filepath.Clean(builtBinDir)) {
			continue
		}
		if hasBinaryInDir(clean, "git-by") {
			continue
		}
		kept = append(kept, entry)
	}
	p := strings.Join(kept, string(os.PathListSeparator))
	cp.pathOverride = &p
	return &cp
}

func lookupEnvSlice(env []string, key string) string {
	for _, entry := range env {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if runtime.GOOS == "windows" {
			if strings.EqualFold(k, key) {
				return v
			}
		} else if k == key {
			return v
		}
	}
	return ""
}

func findExeInPathList(name, pathList string) (string, bool) {
	candidates := []string{name}
	if runtime.GOOS == "windows" && filepath.Ext(name) == "" {
		candidates = []string{name + ".exe", name + ".com", name + ".cmd", name + ".bat", name}
	}
	for _, dir := range filepath.SplitList(pathList) {
		dir = strings.TrimSpace(strings.Trim(dir, `"`))
		if dir == "" {
			continue
		}
		for _, c := range candidates {
			full := filepath.Join(dir, c)
			info, err := os.Stat(full)
			if err != nil || info.IsDir() {
				continue
			}
			if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
				continue
			}
			return full, true
		}
	}
	return "", false
}

func hasBinaryInDir(dir, base string) bool {
	candidates := []string{base}
	if runtime.GOOS == "windows" {
		candidates = []string{base + ".exe", base + ".cmd", base + ".bat", base}
	}
	for _, name := range candidates {
		info, err := os.Stat(filepath.Join(dir, name))
		if err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

func (e *TestEnv) buildEnv(extraEnv map[string]string) []string {
	envMap := make(map[string]string)

	// Preserve essential OS runtime variables only.
	for _, key := range []string{
		"SYSTEMROOT",
		"WINDIR",
		"COMSPEC",
		"TEMP",
		"TMP",
		"PATHEXT",
		"OS",
		"SYSTEMDRIVE",
		"LANG",
		"LC_ALL",
	} {
		if val, ok := os.LookupEnv(key); ok {
			envMap[key] = val
		}
	}

	if e.pathOverride != nil {
		envMap["PATH"] = *e.pathOverride
	} else {
		origPath := stripHostShimFromPath(os.Getenv("PATH"))
		if origPath != "" {
			envMap["PATH"] = builtBinDir + string(os.PathListSeparator) + origPath
		} else {
			envMap["PATH"] = builtBinDir
		}
	}

	envMap["HOME"] = e.Home
	envMap["USERPROFILE"] = e.Home
	envMap["XDG_CONFIG_HOME"] = e.XDGConfigHome
	envMap["GIT_CONFIG_NOSYSTEM"] = "1"
	envMap["GIT_CONFIG_GLOBAL"] = e.GlobalGitConfig
	envMap["GIT_CEILING_DIRECTORIES"] = e.Root
	// Isolate child processes from any AI IDE/agent hosting `go test` by default.
	// Tests that explicitly exercise live process-tree detection can pass
	// `"GIT_BY_NO_PROCESS_PROBE": ""` in extraEnv.
	envMap["GIT_BY_NO_PROCESS_PROBE"] = "1"

	// Apply caller overrides (explicit empty string deletes or sets empty).
	for k, v := range extraEnv {
		if v == "" {
			delete(envMap, k)
			continue
		}
		envMap[k] = v
	}

	out := make([]string, 0, len(envMap))
	for k, v := range envMap {
		out = append(out, k+"="+v)
	}
	return out
}

func (e *TestEnv) runExec(exe, dir string, extraEnv map[string]string, stdin string, args ...string) CmdResult {
	if dir == "" {
		dir = e.WorkRoot
	}
	ctx, cancel := context.WithTimeout(context.Background(), cmdTimeout)
	defer cancel()

	env := e.buildEnv(extraEnv)
	resolvedExe := exe
	if !filepath.IsAbs(exe) && !strings.ContainsAny(exe, `/\`) {
		if pathVal := lookupEnvSlice(env, "PATH"); pathVal != "" {
			if found, ok := findExeInPathList(exe, pathVal); ok {
				resolvedExe = found
			}
		}
	}

	cmd := exec.CommandContext(ctx, resolvedExe, args...)
	cmd.Dir = dir
	cmd.Env = env
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	} else {
		cmd.Stdin = strings.NewReader("")
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	exitCode := 0
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			exitCode = -1
		} else {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				exitCode = exitErr.ExitCode()
			} else {
				exitCode = -1
			}
		}
	}

	return CmdResult{
		ExitCode: exitCode,
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
		Err:      err,
	}
}

// RunBinary invokes the compiled git-by binary directly.
func (e *TestEnv) RunBinary(dir string, extraEnv map[string]string, stdin string, args ...string) CmdResult {
	return e.runExec(builtBinPath, dir, extraEnv, stdin, args...)
}

// RunGit invokes the git CLI inside dir with the isolated environment.
func (e *TestEnv) RunGit(dir string, extraEnv map[string]string, stdin string, args ...string) CmdResult {
	return e.runExec("git", dir, extraEnv, stdin, args...)
}

// RunGitBy invokes `git by <args...>` inside dir with the isolated environment.
func (e *TestEnv) RunGitBy(dir string, extraEnv map[string]string, stdin string, args ...string) CmdResult {
	fullArgs := append([]string{"by"}, args...)
	return e.RunGit(dir, extraEnv, stdin, fullArgs...)
}

// DiscoverFlag inspects `git-by <subcmd> --help` and returns the first candidate flag
// found as a distinct flag token. Calls t.Fatalf if none of the candidates exist.
func (e *TestEnv) DiscoverFlag(t *testing.T, subcmd string, candidates ...string) string {
	t.Helper()
	res := e.RunBinary(e.WorkRoot, nil, "", subcmd, "--help")
	if res.ExitCode != 0 {
		t.Fatalf("DiscoverFlag(%q): --help exited %d\nstdout:\n%s\nstderr:\n%s",
			subcmd, res.ExitCode, res.Stdout, res.Stderr)
	}
	helpText := res.Combined()
	for _, cand := range candidates {
		re := regexp.MustCompile(`(^|[\s,\[|(/])` + regexp.QuoteMeta(cand) + `([\s=,\]|)/:]|$)`)
		if re.MatchString(helpText) {
			return cand
		}
	}
	t.Fatalf("DiscoverFlag(%q): none of %v found in help output:\n%s", subcmd, candidates, helpText)
	return ""
}

// WriteHomeFile creates a file relative to the isolated HOME directory.
func (e *TestEnv) WriteHomeFile(t *testing.T, relPath, content string) string {
	t.Helper()
	full := filepath.Join(e.Home, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(full), err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
	return full
}

// ReadHomeFile reads a file relative to the isolated HOME directory.
func (e *TestEnv) ReadHomeFile(t *testing.T, relPath string) string {
	t.Helper()
	full := filepath.Join(e.Home, filepath.FromSlash(relPath))
	b, err := os.ReadFile(full)
	if err != nil {
		t.Fatalf("read %s: %v", full, err)
	}
	return string(b)
}

// HomeFileExists reports whether a file exists relative to the isolated HOME directory.
func (e *TestEnv) HomeFileExists(relPath string) bool {
	info, err := os.Stat(filepath.Join(e.Home, filepath.FromSlash(relPath)))
	return err == nil && !info.IsDir()
}

// MakeDirInHome creates a directory relative to the isolated HOME directory.
func (e *TestEnv) MakeDirInHome(t *testing.T, relPath string) string {
	t.Helper()
	full := filepath.Join(e.Home, filepath.FromSlash(relPath))
	if err := os.MkdirAll(full, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	return full
}

// InitRepo initializes a new Git repository under WorkRoot/<name> on branch main
// with user.name="Alice Lovelace" and user.email="alice@example.com".
func (e *TestEnv) InitRepo(name string) *TestRepo {
	e.t.Helper()
	if strings.TrimSpace(name) == "" {
		name = "repo"
	}
	dir := filepath.Join(e.WorkRoot, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		e.t.Fatalf("create repo dir %s: %v", dir, err)
	}

	repo := &TestRepo{Dir: dir, Env: e}
	repo.MustGit(e.t, "init", "-b", "main")
	repo.MustGit(e.t, "config", "user.name", "Alice Lovelace")
	repo.MustGit(e.t, "config", "user.email", "alice@example.com")
	return repo
}

// TestRepo represents an isolated temporary Git repository or worktree.
type TestRepo struct {
	Dir string
	Env *TestEnv
}

// WriteFile writes content to relPath inside the repository, creating parent dirs.
func (r *TestRepo) WriteFile(t *testing.T, relPath, content string) {
	t.Helper()
	full := filepath.Join(r.Dir, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(full), err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
}

// ReadFile reads relPath inside the repository.
func (r *TestRepo) ReadFile(t *testing.T, relPath string) string {
	t.Helper()
	full := filepath.Join(r.Dir, filepath.FromSlash(relPath))
	b, err := os.ReadFile(full)
	if err != nil {
		t.Fatalf("read %s: %v", full, err)
	}
	return string(b)
}

// Git runs `git <args...>` inside the repository.
func (r *TestRepo) Git(args ...string) CmdResult {
	return r.Env.RunGit(r.Dir, nil, "", args...)
}

// MustGit runs `git <args...>` and fails the test if exit code != 0.
func (r *TestRepo) MustGit(t *testing.T, args ...string) string {
	t.Helper()
	res := r.Git(args...)
	res.RequireSuccess(t, fmt.Sprintf("git %s", strings.Join(args, " ")))
	return res.Stdout
}

// GitBy runs `git by <args...>` inside the repository.
func (r *TestRepo) GitBy(args ...string) CmdResult {
	return r.Env.RunGitBy(r.Dir, nil, "", args...)
}

// MustGitBy runs `git by <args...>` and fails the test if exit code != 0.
func (r *TestRepo) MustGitBy(t *testing.T, args ...string) string {
	t.Helper()
	res := r.GitBy(args...)
	res.RequireSuccess(t, fmt.Sprintf("git by %s", strings.Join(args, " ")))
	return res.Stdout
}

// GitByEnv runs `git by <args...>` with custom env overrides and stdin.
func (r *TestRepo) GitByEnv(extraEnv map[string]string, stdin string, args ...string) CmdResult {
	return r.Env.RunGitBy(r.Dir, extraEnv, stdin, args...)
}

// CommitHuman writes relPath, stages it, commits as the configured human user, and returns the SHA.
func (r *TestRepo) CommitHuman(t *testing.T, relPath, content, msg string) string {
	t.Helper()
	r.WriteFile(t, relPath, content)
	r.MustGit(t, "add", "--", filepath.FromSlash(relPath))
	r.MustGit(t, "commit", "-m", msg)
	return r.HeadSHA(t)
}

// CommitDated writes relPath, stages it, and creates a commit at isoDate with optional
// author overrides and trailer lines, returning the full commit SHA.
func (r *TestRepo) CommitDated(t *testing.T, relPath, content, msg, authorName, authorEmail, isoDate string, trailers ...string) string {
	t.Helper()
	r.WriteFile(t, relPath, content)
	r.MustGit(t, "add", "--", filepath.FromSlash(relPath))

	fullMsg := msg
	if len(trailers) > 0 {
		fullMsg = msg + "\n\n" + strings.Join(trailers, "\n")
	}

	extraEnv := make(map[string]string)
	if isoDate != "" {
		extraEnv["GIT_AUTHOR_DATE"] = isoDate
		extraEnv["GIT_COMMITTER_DATE"] = isoDate
	}
	if authorName != "" {
		extraEnv["GIT_AUTHOR_NAME"] = authorName
		extraEnv["GIT_COMMITTER_NAME"] = authorName
	}
	if authorEmail != "" {
		extraEnv["GIT_AUTHOR_EMAIL"] = authorEmail
		extraEnv["GIT_COMMITTER_EMAIL"] = authorEmail
	}

	res := r.Env.RunGit(r.Dir, extraEnv, "", "commit", "-m", fullMsg)
	res.RequireSuccess(t, fmt.Sprintf("CommitDated(%s)", msg))
	return r.HeadSHA(t)
}

// HeadSHA returns the full 40-character HEAD commit SHA.
func (r *TestRepo) HeadSHA(t *testing.T) string {
	t.Helper()
	return strings.TrimSpace(r.MustGit(t, "rev-parse", "HEAD"))
}

// CommitShow returns `git show --format=fuller --no-patch <rev>`.
func (r *TestRepo) CommitShow(t *testing.T, rev string) string {
	t.Helper()
	return r.MustGit(t, "show", "--format=fuller", "--no-patch", rev)
}

// AddWorktree creates a linked worktree under WorkRoot/<name> on a new branch.
func (r *TestRepo) AddWorktree(t *testing.T, name, branch string) *TestRepo {
	t.Helper()
	wtDir := filepath.Join(r.Env.WorkRoot, name)
	if branch != "" {
		r.MustGit(t, "worktree", "add", "-b", branch, wtDir)
	} else {
		r.MustGit(t, "worktree", "add", "--detach", wtDir)
	}
	return &TestRepo{Dir: wtDir, Env: r.Env}
}

// SessionPath returns the resolved path to this worktree's by-session.json.
func (r *TestRepo) SessionPath(t *testing.T) string {
	t.Helper()
	p := strings.TrimSpace(r.MustGit(t, "rev-parse", "--git-path", "by-session.json"))
	if !filepath.IsAbs(p) {
		p = filepath.Join(r.Dir, p)
	}
	return filepath.Clean(p)
}

// ReadSession reads and decodes by-session.json for this worktree, returning (nil, false) if absent.
func (r *TestRepo) ReadSession(t *testing.T) (map[string]any, bool) {
	t.Helper()
	p := r.SessionPath(t)
	b, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false
		}
		t.Fatalf("read session %s: %v", p, err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal session %s: %v\nraw:\n%s", p, err, string(b))
	}
	return m, true
}

// NormalizeNewlines converts CRLF to LF for cross-platform output comparison.
func NormalizeNewlines(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

// HasANSI reports whether s contains ANSI CSI escape sequences.
func HasANSI(s string) bool {
	return strings.Contains(s, "\x1b[")
}

// StripANSI removes ANSI CSI escape sequences from s.
func StripANSI(s string) string {
	return ansiRe.ReplaceAllString(s, "")
}

// AssertValidXML strictly parses data as well-formed XML with at least one element.
func AssertValidXML(t *testing.T, data []byte) {
	t.Helper()
	dec := xml.NewDecoder(bytes.NewReader(data))
	elements := 0
	for {
		tok, err := dec.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatalf("invalid XML: %v\npayload:\n%s", err, string(data))
		}
		if _, ok := tok.(xml.StartElement); ok {
			elements++
		}
	}
	if elements == 0 {
		t.Fatalf("invalid XML: no root element found\npayload:\n%s", string(data))
	}
}

// AssertValidJSON unmarshals data into dst (or into an any value if dst is nil).
func AssertValidJSON(t *testing.T, data []byte, dst any) {
	t.Helper()
	if dst == nil {
		var anyVal any
		dst = &anyVal
	}
	if err := json.Unmarshal(data, dst); err != nil {
		t.Fatalf("invalid JSON: %v\npayload:\n%s", err, string(data))
	}
}

// ContainsSparkline reports whether s contains at least one Unicode block sparkline glyph.
func ContainsSparkline(s string) bool {
	for _, r := range s {
		if r >= '▁' && r <= '█' {
			return true
		}
	}
	return false
}
