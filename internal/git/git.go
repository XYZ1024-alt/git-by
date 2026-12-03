package git

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/XYZ1024-alt/git-by/internal/provenance"
)

const (
	sessionFileName  = "by-session.json"
	maxHookCopyDepth = 32
)

var managedTrailerKeys = []string{
	"Assisted-by",
	"X-Agent-Orchestrator",
	"X-Agent-Planner",
	"X-Agent-Implementer",
	"X-Agent-Reviewer",
	"X-Agent-Committer",
	"X-Agent-Harness",
}

// standardGitHookNames covers Git's standard hook filenames (per githooks(5))
// so Windows NTFS extensionless hooks (including Husky v9 hooks without a #! shebang)
// are recognized.
var standardGitHookNames = map[string]struct{}{
	"applypatch-msg": {}, "pre-applypatch": {}, "post-applypatch": {},
	"pre-commit": {}, "pre-merge-commit": {}, "prepare-commit-msg": {},
	"commit-msg": {}, "post-commit": {}, "pre-rebase": {},
	"post-checkout": {}, "post-merge": {}, "pre-push": {},
	"pre-receive": {}, "update": {}, "proc-receive": {},
	"post-receive": {}, "post-update": {}, "reference-transaction": {},
	"push-to-checkout": {}, "pre-auto-gc": {}, "post-rewrite": {},
	"sendemail-validate": {}, "fsmonitor-watchman": {},
	"p4-changelist": {}, "p4-prepare-changelist": {}, "p4-post-changelist": {},
	"p4-pre-submit": {}, "post-index-change": {},
}

// Identity represents a Git user's name and email address.
type Identity struct {
	Name  string
	Email string
}

// Repo holds resolved directory paths for a Git repository or linked worktree.
type Repo struct {
	WorkDir               string
	TopLevel              string
	GitDir                string
	GitCommonDir          string
	GitBin                string                              // optional path to real git binary; empty defaults to "git"
	ManagedGlobalHooksDir string                              // optional git-by managed global hooks dir (~/.git-by/hooks) to unwrap
	LookupEnv             func(string) (string, bool)         // optional; nil falls back to os.LookupEnv
	invokeDir             string                              // original cwd passed to DiscoverTarget
	gitDirArg             string                              // explicit --git-dir resolved by DiscoverTarget
	workTreeArg           string                              // explicit --work-tree resolved by DiscoverTarget
	symlinkFn             func(oldname, newname string) error // unexported test seam; nil falls back to os.Symlink
}

// CommitRequest describes a `git commit` invocation managed by git-by.
type CommitRequest struct {
	PrefixArgs           []string // optional Git top-level args (e.g. -C, -c, --git-dir) placed before -c core.hooksPath=... commit
	AuthorName           string
	AuthorEmail          string
	Trailers             []string // ordered "Key: Value" lines
	ClearManagedTrailers bool     // strip managed AI trailers even when Trailers is empty
	Args                 []string // raw passthrough args to `git commit`
	Stdin                io.Reader
	Stdout               io.Writer
	Stderr               io.Writer
}

func normalizeGitBin(gitBin string) string {
	if b := strings.TrimSpace(gitBin); b != "" {
		return b
	}
	return "git"
}

func (r *Repo) gitBin() string {
	if r == nil {
		return "git"
	}
	return normalizeGitBin(r.GitBin)
}

func (r *Repo) repoPrefixArgs() []string {
	if r == nil {
		return nil
	}
	var args []string
	if r.gitDirArg != "" {
		args = append(args, "--git-dir="+r.gitDirArg)
	}
	if r.workTreeArg != "" {
		args = append(args, "--work-tree="+r.workTreeArg)
	}
	return args
}

func (r *Repo) runGitQuery(args ...string) (string, error) {
	return runGitWithEnv(r.gitBin(), r.WorkDir, r.LookupEnv, appendPrefix(r.repoPrefixArgs(), args...)...)
}

func appendPrefix(prefix []string, args ...string) []string {
	if len(prefix) == 0 {
		return args
	}
	out := make([]string, 0, len(prefix)+len(args))
	out = append(out, prefix...)
	out = append(out, args...)
	return out
}

// Discover resolves Git repository and worktree paths starting at dir.
func Discover(dir string) (*Repo, error) {
	return DiscoverWithGitBin(dir, "")
}

// DiscoverWithGitBin resolves Git repository and worktree paths starting at dir using gitBin.
func DiscoverWithGitBin(dir, gitBin string) (*Repo, error) {
	return DiscoverTarget(dir, gitBin, nil, "", "", nil)
}

// DiscoverTarget resolves a Git repository/worktree from cwd, applying repeatable -C
// directories in order, optional --git-dir / --work-tree flags, or GIT_DIR / GIT_WORK_TREE
// environment variables via lookup.
func DiscoverTarget(cwd, gitBin string, cdDirs []string, gitDirFlag, workTreeFlag string, lookup func(string) (string, bool)) (*Repo, error) {
	if cwd == "" {
		cwd = "."
	}
	originCwd, err := filepath.Abs(cwd)
	if err != nil {
		return nil, fmt.Errorf("resolve workdir %q: %w", cwd, err)
	}

	effectiveDir := originCwd
	for _, cd := range cdDirs {
		if cd == "" {
			continue
		}
		if filepath.IsAbs(cd) {
			effectiveDir = filepath.Clean(cd)
		} else {
			effectiveDir = filepath.Clean(filepath.Join(effectiveDir, cd))
		}
	}

	info, err := os.Stat(effectiveDir)
	if err != nil {
		return nil, fmt.Errorf("stat workdir %q: %w", effectiveDir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("workdir %q is not a directory", effectiveDir)
	}

	var prefixArgs []string
	var resolvedGitDirArg, resolvedWorkTreeArg string
	if gd := strings.TrimSpace(gitDirFlag); gd != "" {
		resolvedGitDirArg = resolveFlagPath(effectiveDir, originCwd, gd)
		prefixArgs = append(prefixArgs, "--git-dir="+resolvedGitDirArg)
	}
	if wt := strings.TrimSpace(workTreeFlag); wt != "" {
		resolvedWorkTreeArg = resolveFlagPath(effectiveDir, originCwd, wt)
		prefixArgs = append(prefixArgs, "--work-tree="+resolvedWorkTreeArg)
	}

	bin := normalizeGitBin(gitBin)
	gitDirOut, err := runGitWithEnv(bin, effectiveDir, lookup, appendPrefix(prefixArgs, "rev-parse", "--git-dir")...)
	if err != nil {
		return nil, err
	}
	commonDirOut, err := runGitWithEnv(bin, effectiveDir, lookup, appendPrefix(prefixArgs, "rev-parse", "--git-common-dir")...)
	if err != nil {
		return nil, err
	}

	var topLevel string
	if topOut, topErr := runGitWithEnv(bin, effectiveDir, lookup, appendPrefix(prefixArgs, "rev-parse", "--show-toplevel")...); topErr == nil && topOut != "" {
		topLevel = resolveFromDir(effectiveDir, topOut)
	}

	return &Repo{
		WorkDir:      effectiveDir,
		TopLevel:     topLevel,
		GitDir:       resolveFromDir(effectiveDir, gitDirOut),
		GitCommonDir: resolveFromDir(effectiveDir, commonDirOut),
		GitBin:       strings.TrimSpace(gitBin),
		LookupEnv:    lookup,
		invokeDir:    originCwd,
		gitDirArg:    resolvedGitDirArg,
		workTreeArg:  resolvedWorkTreeArg,
	}, nil
}

func resolveFlagPath(effectiveDir, originCwd, raw string) string {
	if filepath.IsAbs(raw) {
		return filepath.Clean(raw)
	}
	cand := filepath.Clean(filepath.Join(effectiveDir, raw))
	if effectiveDir != originCwd {
		if _, err := os.Stat(cand); err != nil {
			fallback := filepath.Clean(filepath.Join(originCwd, raw))
			if _, fbErr := os.Stat(fallback); fbErr == nil {
				return fallback
			}
		}
	}
	return cand
}

// GitPath resolves rel inside the repository's or worktree's Git directory via `git rev-parse --git-path`.
func (r *Repo) GitPath(rel string) (string, error) {
	if r == nil || r.WorkDir == "" {
		return "", errors.New("git: nil or uninitialized Repo")
	}
	if strings.TrimSpace(rel) == "" {
		return "", errors.New("git: empty relative git path")
	}
	out, err := r.runGitQuery("rev-parse", "--git-path", rel)
	if err != nil {
		return "", err
	}
	return resolveFromDir(r.WorkDir, out), nil
}

// HasMergeHead reports whether MERGE_HEAD exists in this repository or worktree.
func (r *Repo) HasMergeHead() bool {
	p, err := r.GitPath("MERGE_HEAD")
	if err != nil || p == "" {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// SessionPath returns the worktree-local path to `by-session.json`.
func (r *Repo) SessionPath() (string, error) {
	return r.GitPath(sessionFileName)
}

func (r *Repo) lookupEnv(key string) (string, bool) {
	if r != nil && r.LookupEnv != nil {
		return r.LookupEnv(key)
	}
	return os.LookupEnv(key)
}

// UserIdentity resolves the user's author name and email following native Git priority:
// GIT_AUTHOR_NAME (with any existing git-by attribution suffix stripped) and GIT_AUTHOR_EMAIL
// take precedence over `git config user.name` and `git config user.email`.
func (r *Repo) UserIdentity() (Identity, error) {
	if r == nil || r.WorkDir == "" {
		return Identity{}, errors.New("git: nil or uninitialized Repo")
	}

	var name string
	if v, ok := r.lookupEnv("GIT_AUTHOR_NAME"); ok && strings.TrimSpace(v) != "" {
		name = provenance.StripAuthorAttribution(v)
	}
	if name == "" {
		cfgName, err := r.ConfigGet(false, "user.name")
		if err != nil {
			return Identity{}, err
		}
		name = cfgName
	}

	var email string
	if v, ok := r.lookupEnv("GIT_AUTHOR_EMAIL"); ok && strings.TrimSpace(v) != "" {
		email = strings.TrimSpace(v)
	}
	if email == "" {
		cfgEmail, err := r.ConfigGet(false, "user.email")
		if err != nil {
			return Identity{}, err
		}
		email = cfgEmail
	}

	return Identity{
		Name:  name,
		Email: email,
	}, nil
}

// HeadAuthorIdentity returns the author name and email recorded on HEAD, or
// (Identity{}, false) on an unborn/empty repository or git log failure.
func (r *Repo) HeadAuthorIdentity() (Identity, bool) {
	if r == nil || r.WorkDir == "" {
		return Identity{}, false
	}
	out, err := r.runGitQuery("log", "-1", "--format=%an%x00%ae", "HEAD")
	if err != nil {
		return Identity{}, false
	}
	sep := strings.IndexByte(out, '\x00')
	if sep < 0 {
		return Identity{}, false
	}
	ident := Identity{
		Name:  out[:sep],
		Email: out[sep+1:],
	}
	if ident.Name == "" && ident.Email == "" {
		return Identity{}, false
	}
	return ident, true
}

// HeadAttribution returns the parsed provenance attribution and author identity recorded
// on HEAD, or (zero, zero, false) on an unborn/empty repository or git log failure.
func (r *Repo) HeadAttribution() (provenance.CommitAttribution, Identity, bool) {
	if r == nil || r.WorkDir == "" {
		return provenance.CommitAttribution{}, Identity{}, false
	}
	out, err := r.runGitQuery("log", "-1", "--format=%an%x00%ae%x00%b", "HEAD")
	if err != nil {
		return provenance.CommitAttribution{}, Identity{}, false
	}
	parts := strings.SplitN(out, "\x00", 3)
	if len(parts) < 3 {
		return provenance.CommitAttribution{}, Identity{}, false
	}
	ident := Identity{
		Name:  parts[0],
		Email: parts[1],
	}
	if ident.Name == "" && ident.Email == "" {
		return provenance.CommitAttribution{}, Identity{}, false
	}
	attr := provenance.ParseCommitAttribution(ident.Name, parts[2])
	return attr, ident, true
}

// EffectiveHooksDir returns the active hooks directory for this repository/worktree,
// respecting core.hooksPath (including leading ~/ and relative paths) and unwrapping
// git-by's managed global hooks directory when ManagedGlobalHooksDir is configured.
func (r *Repo) EffectiveHooksDir() (string, error) {
	if r == nil || r.WorkDir == "" {
		return "", errors.New("git: nil or uninitialized Repo")
	}
	return r.UserHooksDir(r.ManagedGlobalHooksDir)
}

// UserHooksDir returns the user's real hooks directory for this repository/worktree.
// If core.hooksPath resolves to managedGlobalHooksDir (~/.git-by/hooks), it unwraps
// to by.previousHooksPath (when configured and distinct) or falls back to
// <GitCommonDir>/hooks so repo-local hooks and pre-existing global hooks continue
// executing transparently without recursing into git-by's managed hooks directory.
func (r *Repo) UserHooksDir(managedGlobalHooksDir string) (string, error) {
	if r == nil || r.WorkDir == "" {
		return "", errors.New("git: nil or uninitialized Repo")
	}

	hooksPath, err := r.ConfigGet(false, "core.hooksPath")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(hooksPath) == "" {
		return filepath.Join(r.GitCommonDir, "hooks"), nil
	}

	resolved, err := r.resolveHooksPath(hooksPath)
	if err != nil {
		return "", err
	}

	if managed := strings.TrimSpace(managedGlobalHooksDir); managed != "" {
		managedResolved, mErr := r.resolveHooksPath(managed)
		if mErr != nil {
			managedResolved = filepath.Clean(managed)
		}
		if sameHooksPath(resolved, managedResolved) {
			if prev, prevErr := r.ConfigGet(false, "by.previousHooksPath"); prevErr == nil && strings.TrimSpace(prev) != "" {
				if prevResolved, pErr := r.resolveHooksPath(prev); pErr == nil && !sameHooksPath(prevResolved, managedResolved) {
					return prevResolved, nil
				}
			}
			return filepath.Join(r.GitCommonDir, "hooks"), nil
		}
	}

	return resolved, nil
}

func sameHooksPath(a, b string) bool {
	if strings.TrimSpace(a) == "" || strings.TrimSpace(b) == "" {
		return false
	}
	norm := func(p string) string {
		cleaned := filepath.Clean(p)
		if abs, err := filepath.Abs(cleaned); err == nil {
			cleaned = filepath.Clean(abs)
		}
		return filepath.ToSlash(cleaned)
	}
	na, nb := norm(a), norm(b)
	if runtime.GOOS == "windows" {
		if strings.EqualFold(na, nb) {
			return true
		}
	} else if na == nb {
		return true
	}
	if infoA, errA := os.Stat(a); errA == nil {
		if infoB, errB := os.Stat(b); errB == nil && os.SameFile(infoA, infoB) {
			return true
		}
	}
	return false
}

func (r *Repo) resolveHooksPath(hooksPath string) (string, error) {
	expanded, err := expandHomeWithLookup(hooksPath, r.LookupEnv)
	if err != nil {
		return "", err
	}
	if filepath.IsAbs(expanded) {
		return filepath.Clean(expanded), nil
	}

	baseDir := r.TopLevel
	if baseDir == "" {
		baseDir = r.GitCommonDir
	}
	return filepath.Clean(filepath.Join(baseDir, expanded)), nil
}

// ApplyTrailersToFile strips stale managed AI trailers and injects ordered
// trailers into msgFile in place using two-pass `git interpret-trailers`.
// When trailers contains no non-empty entries, it is a no-op.
func ApplyTrailersToFile(workDir string, msgFile string, trailers []string) error {
	return ApplyTrailersToFileWithGitBin("", workDir, msgFile, trailers)
}

// ApplyTrailersToFileWithGitBin strips stale managed AI trailers and injects
// ordered trailers into msgFile in place using the specified real git binary.
func ApplyTrailersToFileWithGitBin(gitBin, workDir, msgFile string, trailers []string) error {
	return ApplyTrailersToFileWithEnv(gitBin, workDir, msgFile, trailers, nil)
}

// ApplyTrailersToFileWithEnv behaves like ApplyTrailersToFileWithGitBin while
// forwarding isolated environment variables from lookup and pinning GIT_BY_DISABLE=1.
func ApplyTrailersToFileWithEnv(gitBin, workDir, msgFile string, trailers []string, lookup func(string) (string, bool)) error {
	cleanTrailers := cleanTrailerLines(trailers)
	if len(cleanTrailers) == 0 {
		return nil
	}
	if strings.TrimSpace(msgFile) == "" {
		return errors.New("git: empty commit message file path")
	}

	resolvedMsgFile, err := resolveMsgFilePath(workDir, msgFile)
	if err != nil {
		return err
	}

	// Pass 1: strip all stale managed AI trailer keys while preserving human trailers and comments.
	stripArgs := append(stripManagedTrailerArgs(), resolvedMsgFile)
	if err := runInterpretTrailers(gitBin, workDir, stripArgs, lookup); err != nil {
		return err
	}

	// Pass 2: inject the new trailers in canonical order.
	applyArgs := make([]string, 0, 4+2*len(cleanTrailers)+1)
	applyArgs = append(applyArgs, "interpret-trailers", "--in-place", "--if-exists", "replace")
	for _, t := range cleanTrailers {
		applyArgs = append(applyArgs, "--trailer", t)
	}
	applyArgs = append(applyArgs, resolvedMsgFile)
	return runInterpretTrailers(gitBin, workDir, applyArgs, lookup)
}

// Commit runs `git commit` with ephemeral hook mirroring, trailer injection via prepare-commit-msg,
// preserved user locale/TTY env, and author identity overrides while leaving committer identity untouched.
func (r *Repo) Commit(req CommitRequest) (exitCode int, err error) {
	if r == nil || r.WorkDir == "" {
		return 0, errors.New("git: nil or uninitialized Repo")
	}

	var origHooksDir string
	if overridePath, hasOverride := extractHooksPathOverride(req.PrefixArgs, r.lookupEnv); hasOverride {
		if strings.TrimSpace(overridePath) != "" {
			origHooksDir, err = r.resolveHooksPath(overridePath)
			if err != nil {
				return 0, err
			}
		}
	} else {
		origHooksDir, err = r.EffectiveHooksDir()
		if err != nil {
			return 0, err
		}
	}

	tempHookDir, err := os.MkdirTemp("", "git-by-hooks-*")
	if err != nil {
		return 0, fmt.Errorf("create temp hooks dir: %w", err)
	}
	defer os.RemoveAll(tempHookDir)

	var origPrepareCommitMsg string
	if origHooksDir != "" {
		if entries, readErr := os.ReadDir(origHooksDir); readErr == nil {
			for _, entry := range entries {
				name := entry.Name()
				if strings.HasSuffix(name, ".sample") {
					continue
				}

				srcPath := filepath.Join(origHooksDir, name)
				absSrcPath, absErr := filepath.Abs(srcPath)
				if absErr != nil {
					return 0, fmt.Errorf("resolve hook path %q: %w", srcPath, absErr)
				}

				if name == "prepare-commit-msg" {
					if info, statErr := os.Stat(absSrcPath); statErr == nil && isHookRunnable(runtime.GOOS, absSrcPath, info) {
						origPrepareCommitMsg = absSrcPath
					}
					continue
				}

				dstPath := filepath.Join(tempHookDir, name)
				info, statErr := os.Stat(absSrcPath)
				if statErr != nil || !isHookRunnable(runtime.GOOS, absSrcPath, info) {
					if mirrorErr := mirrorHookEntry(absSrcPath, dstPath, r.symlinkFn); mirrorErr != nil {
						return 0, fmt.Errorf("mirror hook helper %q: %w", absSrcPath, mirrorErr)
					}
					continue
				}

				forwardScript := renderForwardHookScript(runtime.GOOS, absSrcPath)
				if writeErr := writeExecutableScript(dstPath, forwardScript); writeErr != nil {
					return 0, fmt.Errorf("write forwarding hook %q: %w", name, writeErr)
				}
			}
		} else if !errors.Is(readErr, os.ErrNotExist) {
			return 0, fmt.Errorf("read hooks dir %q: %w", origHooksDir, readErr)
		}
	}

	cleanTrailers := cleanTrailerLines(req.Trailers)

	if len(cleanTrailers) > 0 || req.ClearManagedTrailers || origPrepareCommitMsg != "" {
		pcmScript := renderTempPrepareCommitMsg(runtime.GOOS, r.gitBin(), origPrepareCommitMsg, cleanTrailers, req.ClearManagedTrailers)
		pcmPath := filepath.Join(tempHookDir, "prepare-commit-msg")
		if writeErr := writeExecutableScript(pcmPath, pcmScript); writeErr != nil {
			return 0, fmt.Errorf("write temp prepare-commit-msg hook: %w", writeErr)
		}
	}

	hasAmend, hasExplicitAuthor, hasResetAuthor := InspectCommitArgs(req.Args)

	effectivePrefix := req.PrefixArgs
	cmdDir := r.WorkDir
	if r.invokeDir != "" && prefixArgsChangeTarget(req.PrefixArgs) {
		cmdDir = r.invokeDir
	} else if !prefixArgsHaveRepoTarget(req.PrefixArgs) {
		if repoPrefix := r.repoPrefixArgs(); len(repoPrefix) > 0 {
			effectivePrefix = appendPrefix(repoPrefix, req.PrefixArgs...)
		}
	}

	gitArgs := make([]string, 0, len(effectivePrefix)+4+len(req.Args))
	gitArgs = append(gitArgs, effectivePrefix...)
	gitArgs = append(gitArgs, "-c", "core.hooksPath="+tempHookDir, "commit")
	if hasAmend && !hasExplicitAuthor && !hasResetAuthor &&
		(len(cleanTrailers) > 0 || req.ClearManagedTrailers) &&
		req.AuthorName != "" && req.AuthorEmail != "" {
		gitArgs = append(gitArgs, "--author="+req.AuthorName+" <"+req.AuthorEmail+">")
	}
	gitArgs = append(gitArgs, req.Args...)

	cmd := exec.Command(r.gitBin(), gitArgs...)
	cmd.Dir = cmdDir
	cmd.Stdin = req.Stdin
	cmd.Stdout = req.Stdout
	cmd.Stderr = req.Stderr

	env := gitCommitEnv(r.LookupEnv)
	env = upsertEnv(env, "GIT_BY_ACTIVE", "1")
	if req.AuthorName != "" {
		env = upsertEnv(env, "GIT_AUTHOR_NAME", req.AuthorName)
	}
	if req.AuthorEmail != "" {
		env = upsertEnv(env, "GIT_AUTHOR_EMAIL", req.AuthorEmail)
	}
	cmd.Env = env

	runErr := runCommitCommand(cmd)
	if runErr == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		return exitErr.ExitCode(), nil
	}
	return 0, fmt.Errorf("run git commit: %w", runErr)
}

func extractHooksPathOverride(prefixArgs []string, lookup func(string) (string, bool)) (val string, ok bool) {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	for i := 0; i < len(prefixArgs); i++ {
		tok := prefixArgs[i]
		switch {
		case tok == "-c":
			if i+1 < len(prefixArgs) {
				i++
				if k, v, hasEq := splitKeyVal(prefixArgs[i]); hasEq && strings.EqualFold(k, "core.hooksPath") {
					val, ok = v, true
				}
			}
		case strings.HasPrefix(tok, "-c") && len(tok) > 2:
			if k, v, hasEq := splitKeyVal(tok[2:]); hasEq && strings.EqualFold(k, "core.hooksPath") {
				val, ok = v, true
			}
		case tok == "--config-env":
			if i+1 < len(prefixArgs) {
				i++
				if k, envName, hasEq := splitKeyVal(prefixArgs[i]); hasEq && strings.EqualFold(k, "core.hooksPath") && envName != "" {
					if envVal, found := lookup(envName); found {
						val, ok = envVal, true
					}
				}
			}
		case strings.HasPrefix(tok, "--config-env="):
			if k, envName, hasEq := splitKeyVal(tok[len("--config-env="):]); hasEq && strings.EqualFold(k, "core.hooksPath") && envName != "" {
				if envVal, found := lookup(envName); found {
					val, ok = envVal, true
				}
			}
		case prefixFlagConsumesNextArg(tok):
			if i+1 < len(prefixArgs) {
				i++
			}
		}
	}
	return val, ok
}

func splitKeyVal(spec string) (key, val string, ok bool) {
	eq := strings.IndexByte(spec, '=')
	if eq <= 0 {
		return "", "", false
	}
	return strings.TrimSpace(spec[:eq]), spec[eq+1:], true
}

func prefixFlagConsumesNextArg(tok string) bool {
	switch tok {
	case "-C", "--git-dir", "--work-tree", "--namespace", "--super-prefix", "--list-cmds":
		return true
	default:
		return false
	}
}

func prefixArgsChangeTarget(prefixArgs []string) bool {
	for i := 0; i < len(prefixArgs); i++ {
		tok := prefixArgs[i]
		switch {
		case tok == "-C", strings.HasPrefix(tok, "-C") && len(tok) > 2:
			return true
		case tok == "--git-dir", strings.HasPrefix(tok, "--git-dir="),
			tok == "--work-tree", strings.HasPrefix(tok, "--work-tree="):
			return true
		case tok == "-c", tok == "--config-env", prefixFlagConsumesNextArg(tok):
			if i+1 < len(prefixArgs) {
				i++
			}
		}
	}
	return false
}

func prefixArgsHaveRepoTarget(prefixArgs []string) bool {
	for i := 0; i < len(prefixArgs); i++ {
		tok := prefixArgs[i]
		switch {
		case tok == "--git-dir", strings.HasPrefix(tok, "--git-dir="),
			tok == "--work-tree", strings.HasPrefix(tok, "--work-tree="):
			return true
		case tok == "-c", tok == "--config-env", prefixFlagConsumesNextArg(tok):
			if i+1 < len(prefixArgs) {
				i++
			}
		}
	}
	return false
}

func runGitWithEnv(gitBin, dir string, lookup func(string) (string, bool), args ...string) (string, error) {
	cmd := exec.Command(normalizeGitBin(gitBin), args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = gitQueryEnv(lookup)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg != "" {
			return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, errMsg)
		}
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimRight(stdout.String(), "\r\n"), nil
}

func gitConfigGetWithEnv(gitBin, dir string, prefixArgs []string, global bool, key string, lookup func(string) (string, bool)) (string, error) {
	val, _, err := gitConfigGetWithEnvRaw(gitBin, dir, prefixArgs, global, key, lookup)
	return val, err
}

func gitConfigGetWithEnvRaw(gitBin, dir string, prefixArgs []string, global bool, key string, lookup func(string) (string, bool)) (val string, isSet bool, err error) {
	args := make([]string, 0, len(prefixArgs)+4)
	if !global {
		args = append(args, prefixArgs...)
	}
	args = append(args, "config")
	if global {
		args = append(args, "--global")
	}
	args = append(args, "--get", key)
	return runGitConfigGet(gitBin, dir, args, lookup)
}

func gitConfigGetBoolWithEnvRaw(gitBin, dir string, prefixArgs []string, global bool, key string, lookup func(string) (string, bool)) (val string, isSet bool, err error) {
	args := make([]string, 0, len(prefixArgs)+5)
	if !global {
		args = append(args, prefixArgs...)
	}
	args = append(args, "config")
	if global {
		args = append(args, "--global")
	}
	args = append(args, "--bool", "--get", key)
	return runGitConfigGet(gitBin, dir, args, lookup)
}

func runGitConfigGet(gitBin, dir string, args []string, lookup func(string) (string, bool)) (val string, isSet bool, err error) {
	cmd := exec.Command(normalizeGitBin(gitBin), args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = gitQueryEnv(lookup)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	if runErr == nil {
		return strings.TrimRight(stdout.String(), "\r\n"), true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) && exitErr.ExitCode() == 1 {
		return "", false, nil
	}
	errMsg := strings.TrimSpace(stderr.String())
	if errMsg != "" {
		return "", false, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), runErr, errMsg)
	}
	return "", false, fmt.Errorf("git %s: %w", strings.Join(args, " "), runErr)
}

func resolveFromDir(baseDir, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Clean(filepath.Join(baseDir, p))
}

func resolveMsgFilePath(workDir, msgFile string) (string, error) {
	if filepath.IsAbs(msgFile) {
		return filepath.Clean(msgFile), nil
	}
	if workDir != "" {
		candidate := filepath.Clean(filepath.Join(workDir, msgFile))
		if _, err := os.Stat(candidate); err == nil {
			return candidate, nil
		}
		if absCwd, err := filepath.Abs(msgFile); err == nil {
			if _, statErr := os.Stat(absCwd); statErr == nil {
				return absCwd, nil
			}
		}
		return candidate, nil
	}
	return filepath.Abs(msgFile)
}

func resolveHomeDir(lookup func(string) (string, bool)) (string, error) {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	if home, ok := lookup("HOME"); ok && strings.TrimSpace(home) != "" {
		return strings.TrimSpace(home), nil
	}
	if runtime.GOOS == "windows" {
		if home, ok := lookup("USERPROFILE"); ok && strings.TrimSpace(home) != "" {
			return strings.TrimSpace(home), nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("determine user home directory: %w", err)
	}
	return home, nil
}

func expandHomeWithLookup(p string, lookup func(string) (string, bool)) (string, error) {
	if p != "~" && !strings.HasPrefix(p, "~/") && !strings.HasPrefix(p, `~\`) {
		return p, nil
	}
	home, err := resolveHomeDir(lookup)
	if err != nil {
		return "", err
	}
	return expandHomeWithBase(p, home)
}

func expandHomeWithBase(p, home string) (string, error) {
	if p == "~" {
		return home, nil
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		return filepath.Join(home, p[2:]), nil
	}
	return p, nil
}

func isExecutable(mode os.FileMode) bool {
	return mode.Perm()&0o111 != 0
}

func isStandardGitHookName(name string) bool {
	_, ok := standardGitHookNames[name]
	return ok
}

func isWindowsExecutableExt(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".exe", ".bat", ".cmd", ".com":
		return true
	default:
		return false
	}
}

func hasShebang(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var hdr [2]byte
	n, err := io.ReadFull(f, hdr[:])
	if err != nil || n < 2 {
		return false
	}
	return hdr[0] == '#' && hdr[1] == '!'
}

// IsHookRunnable reports whether path (described by info) is a runnable Git
// hook on goos, supporting executable permissions on Unix as well as Windows
// extensionless shebang and standard hook scripts (including Husky v9).
func IsHookRunnable(goos string, path string, info os.FileInfo) bool {
	return isHookRunnable(goos, path, info)
}

func isHookRunnable(goos string, path string, info os.FileInfo) bool {
	if info == nil || info.IsDir() {
		return false
	}
	if goos != "windows" {
		return isExecutable(info.Mode())
	}
	if !info.Mode().IsRegular() {
		return false
	}
	base := filepath.Base(path)
	if strings.HasSuffix(strings.ToLower(base), ".git-by-orig") {
		return false
	}
	if isExecutable(info.Mode()) || isWindowsExecutableExt(base) {
		return true
	}
	if isStandardGitHookName(base) && info.Size() > 0 {
		return true
	}
	return hasShebang(path)
}

func hookExecPath(goos, absPath string) string {
	if goos == "windows" {
		return strings.ReplaceAll(filepath.ToSlash(absPath), `\`, "/")
	}
	return absPath
}

func renderForwardHookScript(goos, absSrcPath string) string {
	execPath := shellQuote(hookExecPath(goos, absSrcPath))
	if goos == "windows" {
		return "#!/bin/sh\n" +
			"if [ -x " + execPath + " ]; then\n" +
			"\texec " + execPath + " \"$@\"\n" +
			"fi\n" +
			"exec sh " + execPath + " \"$@\"\n"
	}
	return "#!/bin/sh\nexec " + execPath + " \"$@\"\n"
}

func cleanTrailerLines(trailers []string) []string {
	if len(trailers) == 0 {
		return nil
	}
	clean := make([]string, 0, len(trailers))
	for _, t := range trailers {
		t = strings.TrimRight(t, "\r\n")
		if strings.TrimSpace(t) != "" {
			clean = append(clean, t)
		}
	}
	return clean
}

func stripManagedTrailerArgs() []string {
	args := make([]string, 0, 5+2*len(managedTrailerKeys))
	args = append(args, "interpret-trailers", "--in-place", "--trim-empty", "--if-exists", "replace")
	for _, key := range managedTrailerKeys {
		args = append(args, "--trailer", key+":")
	}
	return args
}

func runInterpretTrailers(gitBin, workDir string, args []string, lookup func(string) (string, bool)) error {
	cmd := exec.Command(normalizeGitBin(gitBin), args...)
	if workDir != "" {
		cmd.Dir = workDir
	}
	cmd.Env = gitQueryEnv(lookup)
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("git interpret-trailers: %w: %s", err, msg)
		}
		return fmt.Errorf("git interpret-trailers: %w", err)
	}
	return nil
}

func gitCmdForHook(goos, gitBin string) string {
	b := strings.TrimSpace(gitBin)
	if b == "" || b == "git" {
		return "git"
	}
	if filepath.IsAbs(b) || strings.ContainsAny(b, `/\`) {
		return shellQuote(hookExecPath(goos, b))
	}
	return shellQuote(b)
}

func renderTempPrepareCommitMsg(goos, gitBin, origPrepareCommitMsg string, cleanTrailers []string, clearManaged bool) string {
	var sb strings.Builder
	sb.WriteString("#!/bin/sh\n")
	if origPrepareCommitMsg != "" {
		origExec := shellQuote(hookExecPath(goos, origPrepareCommitMsg))
		if goos == "windows" {
			sb.WriteString("if [ -x " + origExec + " ]; then\n")
			sb.WriteString("\t" + origExec + " \"$@\" || exit $?\n")
			sb.WriteString("else\n")
			sb.WriteString("\tsh " + origExec + " \"$@\" || exit $?\n")
			sb.WriteString("fi\n")
		} else {
			sb.WriteString(origExec + " \"$@\" || exit $?\n")
		}
	}
	if len(cleanTrailers) > 0 || clearManaged {
		gitCmd := gitCmdForHook(goos, gitBin)
		var stripCmd strings.Builder
		stripCmd.WriteString(gitCmd)
		for _, arg := range stripManagedTrailerArgs() {
			stripCmd.WriteByte(' ')
			if strings.HasSuffix(arg, ":") {
				stripCmd.WriteString(shellQuote(arg))
			} else {
				stripCmd.WriteString(arg)
			}
		}
		if len(cleanTrailers) == 0 {
			sb.WriteString("exec " + stripCmd.String() + " \"$1\"\n")
		} else {
			sb.WriteString(stripCmd.String() + " \"$1\" || exit $?\n")
			sb.WriteString("exec " + gitCmd + " interpret-trailers --in-place --if-exists replace")
			for _, t := range cleanTrailers {
				sb.WriteString(" --trailer ")
				sb.WriteString(shellQuote(t))
			}
			sb.WriteString(" \"$1\"\n")
		}
	}
	return sb.String()
}

// InspectCommitArgs scans raw `git commit` arguments prior to "--" to detect
// --amend, explicit --author, and --reset-author while ignoring option values
// (such as `-m "--amend"`).
func InspectCommitArgs(args []string) (hasAmend, hasExplicitAuthor, hasResetAuthor bool) {
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "--" {
			break
		}
		switch {
		case tok == "--amend":
			hasAmend = true
			continue
		case tok == "--no-amend":
			hasAmend = false
			continue
		case tok == "--reset-author":
			hasResetAuthor = true
			continue
		case tok == "--no-reset-author":
			hasResetAuthor = false
			continue
		case tok == "--author":
			hasExplicitAuthor = true
			if i+1 < len(args) {
				i++
			}
			continue
		case strings.HasPrefix(tok, "--author="):
			hasExplicitAuthor = true
			continue
		}
		if commitFlagConsumesNextArg(tok) && i+1 < len(args) {
			i++
		}
	}
	return hasAmend, hasExplicitAuthor, hasResetAuthor
}

func commitFlagConsumesNextArg(tok string) bool {
	switch tok {
	case "-m", "--message",
		"-F", "--file",
		"-c", "--reedit-message",
		"-C", "--reuse-message",
		"-t", "--template",
		"--author",
		"--date",
		"--cleanup",
		"--fixup",
		"--squash",
		"--trailer",
		"--pathspec-from-file":
		return true
	}
	if len(tok) >= 3 && tok[0] == '-' && tok[1] != '-' {
		cluster := tok[1:]
		last := cluster[len(cluster)-1]
		if last == 'm' || last == 'F' || last == 'c' || last == 'C' || last == 't' {
			for i := 0; i < len(cluster)-1; i++ {
				switch cluster[i] {
				case 'a', 'p', 'i', 'o', 'n', 'v', 'q', 's', 'e', 'z':
				default:
					return false
				}
			}
			return true
		}
	}
	return false
}

func mirrorHookEntry(srcPath, dstPath string, symlinkFn func(oldname, newname string) error) error {
	if symlinkFn == nil {
		symlinkFn = os.Symlink
	}
	if err := symlinkFn(srcPath, dstPath); err == nil {
		return nil
	}
	if _, statErr := os.Stat(srcPath); errors.Is(statErr, os.ErrNotExist) {
		if linfo, lstatErr := os.Lstat(srcPath); lstatErr == nil && linfo.Mode()&os.ModeSymlink != 0 {
			return nil
		}
	}
	return copyFileOrDir(srcPath, dstPath)
}

func copyFileOrDir(srcPath, dstPath string) error {
	return copyFileOrDirDepth(srcPath, dstPath, 0)
}

func copyFileOrDirDepth(srcPath, dstPath string, depth int) error {
	if depth > maxHookCopyDepth {
		return fmt.Errorf("copy hook entry %q: exceeded maximum directory depth %d", srcPath, maxHookCopyDepth)
	}

	info, err := os.Stat(srcPath)
	if err != nil {
		return fmt.Errorf("stat hook entry %q: %w", srcPath, err)
	}

	if info.IsDir() {
		dirPerm := info.Mode().Perm() | 0o700
		if err := os.MkdirAll(dstPath, dirPerm); err != nil {
			return fmt.Errorf("create hook dir %q: %w", dstPath, err)
		}
		entries, err := os.ReadDir(srcPath)
		if err != nil {
			return fmt.Errorf("read hook dir %q: %w", srcPath, err)
		}
		for _, entry := range entries {
			childSrc := filepath.Join(srcPath, entry.Name())
			childDst := filepath.Join(dstPath, entry.Name())
			if _, childStatErr := os.Stat(childSrc); errors.Is(childStatErr, os.ErrNotExist) {
				if linfo, lstatErr := os.Lstat(childSrc); lstatErr == nil && linfo.Mode()&os.ModeSymlink != 0 {
					continue
				}
			}
			if err := copyFileOrDirDepth(childSrc, childDst, depth+1); err != nil {
				return err
			}
		}
		return nil
	}

	if !info.Mode().IsRegular() {
		return nil
	}

	in, err := os.Open(srcPath)
	if err != nil {
		return fmt.Errorf("open hook file %q: %w", srcPath, err)
	}
	defer in.Close()

	filePerm := info.Mode().Perm() | 0o600
	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, filePerm)
	if err != nil {
		return fmt.Errorf("create hook file %q: %w", dstPath, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return fmt.Errorf("copy hook file %q to %q: %w", srcPath, dstPath, err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("close hook file %q: %w", dstPath, err)
	}
	return nil
}

func writeExecutableScript(path string, content string) error {
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		return err
	}
	return os.Chmod(path, 0o755)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

var lookupForwardedEnvKeys = []string{
	"HOME",
	"USERPROFILE",
	"XDG_CONFIG_HOME",
	"GIT_DIR",
	"GIT_WORK_TREE",
	"GIT_CONFIG_GLOBAL",
	"GIT_CONFIG_SYSTEM",
	"GIT_CONFIG_NOSYSTEM",
	"GIT_CONFIG",
	"GIT_CONFIG_PARAMETERS",
	"GIT_CONFIG_COUNT",
	"PATH",
	"PATHEXT",
	"GIT_AUTHOR_NAME",
	"GIT_AUTHOR_EMAIL",
	"GIT_COMMITTER_NAME",
	"GIT_COMMITTER_EMAIL",
}

// gitQueryEnv constructs the environment for internal read-only Git plumbing
// commands (rev-parse, log, config, blame, interpret-trailers), pinning
// LC_ALL=C, GIT_TERMINAL_PROMPT=0, and GIT_BY_DISABLE=1.
func gitQueryEnv(lookup func(string) (string, bool)) []string {
	env := append([]string(nil), os.Environ()...)
	env = upsertEnv(env, "GIT_TERMINAL_PROMPT", "0")
	env = upsertEnv(env, "LC_ALL", "C")
	env = upsertEnv(env, "GIT_BY_DISABLE", "1")
	if lookup == nil {
		return env
	}
	for _, key := range lookupForwardedEnvKeys {
		if val, ok := lookup(key); ok {
			env = upsertEnv(env, key, val)
		}
	}
	return env
}

// gitCommitEnv constructs the environment for user-facing Repo.Commit execution,
// preserving the caller's original LC_ALL, LANG, and GIT_TERMINAL_PROMPT so
// interactive editors (e.g. Vim UTF-8) and pre-commit hooks remain unaffected.
func gitCommitEnv(lookup func(string) (string, bool)) []string {
	env := append([]string(nil), os.Environ()...)
	if lookup == nil {
		return env
	}
	for _, key := range lookupForwardedEnvKeys {
		if val, ok := lookup(key); ok {
			env = upsertEnv(env, key, val)
		}
	}
	for _, key := range []string{"LC_ALL", "LANG", "GIT_TERMINAL_PROMPT"} {
		if val, ok := lookup(key); ok {
			env = upsertEnv(env, key, val)
		}
	}
	return env
}

func upsertEnv(env []string, key, val string) []string {
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, entry := range env {
		eq := strings.IndexByte(entry, '=')
		if eq > 0 {
			entryKey := entry[:eq]
			match := entryKey == key
			if runtime.GOOS == "windows" {
				match = strings.EqualFold(entryKey, key)
			}
			if match {
				if !replaced {
					out = append(out, key+"="+val)
					replaced = true
				}
				continue
			}
		}
		out = append(out, entry)
	}
	if !replaced {
		out = append(out, key+"="+val)
	}
	return out
}
