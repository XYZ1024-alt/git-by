package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/XYZ1024-alt/git-by/internal/git"
	"github.com/XYZ1024-alt/git-by/internal/probe"
	"github.com/XYZ1024-alt/git-by/internal/provenance"
	"github.com/XYZ1024-alt/git-by/internal/session"
	"github.com/XYZ1024-alt/git-by/internal/shim"
)

// RunAsGit executes git-by in passive PATH git shim mode.
// Passive shim mode is strictly fail-open: any internal panic, unreadable
// session/config, or hook setup failure emits a sanitized single-line warning
// to stderr and falls back to executing the downstream real git binary.
func (a *App) RunAsGit(args []string, exePath string, allowSyscallExec bool) (exitCode int) {
	lookup := a.envLookup()
	envList := a.envList()

	if strings.TrimSpace(exePath) == "" {
		exePath = a.currentExePath()
	}
	homeDir, _ := a.resolveHomeDir()
	shimDir := a.resolveShimDir(homeDir)
	hooksDir := a.resolveHooksDir(homeDir)
	realGit, resolveErr := shim.ResolveRealGit(lookup, exePath, shimDir, runtime.GOOS)

	execRealWithEnv := func(passthroughArgs []string, childEnv []string) int {
		if resolveErr != nil || strings.TrimSpace(realGit) == "" {
			fmt.Fprintf(a.stderr, "git-by: failed to locate real git: %s\n", sanitizeLogError(resolveErr))
			return 127
		}
		code, err := shim.ExecRealGit(realGit, passthroughArgs, childEnv, a.stdin, a.stdout, a.stderr, allowSyscallExec)
		if err != nil {
			fmt.Fprintf(a.stderr, "git-by: failed to execute real git: %s\n", sanitizeLogError(err))
			return 1
		}
		return code
	}
	execReal := func(passthroughArgs []string) int {
		return execRealWithEnv(passthroughArgs, envList)
	}
	execRealDisabled := func(passthroughArgs []string) int {
		return execRealWithEnv(passthroughArgs, upsertEnvList(envList, "GIT_BY_DISABLE", "1"))
	}

	// Top-level fail-open panic guard: passive shim must never break plain git.
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(a.stderr, "git-by: warning: internal error in git shim (%T); falling back to real git\n", r)
			exitCode = execRealDisabled(args)
		}
	}()

	// Immediate zero-parse short-circuit for explicit opt-out or nested recursion.
	if envFlagEnabled(lookup, "GIT_BY_DISABLE") ||
		envFlagEnabled(lookup, "GIT_BY_ACTIVE") ||
		shim.ShimDepth(lookup) >= 1 {
		return execReal(args)
	}

	// Zero-IO top-level argument scan.
	inv := shim.ParseGitArgs(args)
	if inv.TopLevelPassthrough || inv.Subcommand == "" || inv.IsBuiltinNonCommit {
		return execReal(args)
	}

	// Direct in-process routing for `git by ...` so `git by setup` never locks
	// shims/git.exe as its own parent process on Windows.
	if inv.Subcommand == "by" {
		subApp := *a
		subApp.workDir = resolveEffectiveWorkDir(a.workDir, inv.CDDirs)
		return subApp.Run(inv.SubArgs)
	}

	var (
		repo       *git.Repo
		commitArgs []string
	)

	if inv.Subcommand == "commit" {
		commitArgs = inv.SubArgs
	} else {
		// Unknown subcommand: check whether it is a non-shell Git alias whose first
		// expanded word is "commit" (e.g. `git config alias.ci commit`).
		discovered, err := git.DiscoverTarget(a.workDir, realGit, inv.CDDirs, inv.GitDir, inv.WorkTree, lookup)
		if err != nil {
			return execReal(args)
		}
		aliasKey := "alias." + strings.ToLower(inv.Subcommand)
		aliasVal, hasOverride := inv.ConfigOverrides[aliasKey]
		if !hasOverride {
			var cfgErr error
			aliasVal, cfgErr = discovered.ConfigGet(false, "alias."+inv.Subcommand)
			if cfgErr != nil {
				return execReal(args)
			}
		}
		trimmedAlias := strings.TrimSpace(aliasVal)
		if trimmedAlias == "" || strings.HasPrefix(trimmedAlias, "!") {
			return execReal(args)
		}
		words, ok := splitGitAliasWords(trimmedAlias)
		if !ok || len(words) == 0 || words[0] != "commit" {
			return execReal(args)
		}
		repo = discovered
		repo.ManagedGlobalHooksDir = hooksDir
		commitArgs = make([]string, 0, len(words)-1+len(inv.SubArgs))
		commitArgs = append(commitArgs, words[1:]...)
		commitArgs = append(commitArgs, inv.SubArgs...)
	}

	// Passive commit gate (strictly fail-open on internal errors).
	insp := shim.InspectCommitSubArgs(commitArgs)
	if insp.IsReadOnlyPreview {
		if insp.StrippedNoBy {
			return execRealDisabled(rebuildCommitArgs(inv.PrefixArgs, insp.CleanArgs))
		}
		return execReal(args)
	}
	if insp.StrippedNoBy {
		return execRealDisabled(rebuildCommitArgs(inv.PrefixArgs, insp.CleanArgs))
	}
	if insp.HasReuseMessage {
		return execRealDisabled(args)
	}

	if repo == nil {
		var err error
		repo, err = git.DiscoverTarget(a.workDir, realGit, inv.CDDirs, inv.GitDir, inv.WorkTree, lookup)
		if err != nil {
			// Let real git report native errors such as "not a git repository".
			return execReal(args)
		}
		repo.ManagedGlobalHooksDir = hooksDir
	}

	// Check by.enabled (prefix -c override takes precedence over repo config).
	if rawEnabled, ok := inv.ConfigOverrides["by.enabled"]; ok {
		if val, valid := parseGitConfigBool(rawEnabled); valid && !val {
			return execRealDisabled(args)
		}
	} else {
		enabledVal, enabledSet, err := repo.ConfigBool("by.enabled")
		if err != nil {
			fmt.Fprintln(a.stderr, "git-by: warning: invalid by.enabled config; continuing with default (true)")
		} else if enabledSet && !enabledVal {
			return execRealDisabled(args)
		}
	}

	// Skip merge conflict resolution commits.
	if repo.HasMergeHead() {
		return execRealDisabled(args)
	}

	passive, resolveMetaErr := a.resolvePassiveMetadata(repo, inv.ConfigOverrides, lookup)
	if resolveMetaErr != nil {
		fmt.Fprintf(a.stderr, "git-by: warning: %s; falling back to real git\n", sanitizeLogError(resolveMetaErr))
		return execRealDisabled(args)
	}
	fileMeta := passive.fileMeta
	envMeta := passive.envMeta
	probeRes := passive.probeRes
	sessionPath := passive.sessionPath
	shouldClearSession := passive.shouldClearSession
	meta := passive.meta
	if meta.IsEmpty() {
		return execRealDisabled(args)
	}

	// Check by.author setting (default true).
	authorEnabled := true
	if rawAuthor, ok := inv.ConfigOverrides["by.author"]; ok {
		if val, valid := parseGitConfigBool(rawAuthor); valid {
			authorEnabled = val
		}
	} else {
		byAuthorVal, byAuthorSet, cfgErr := repo.ConfigBool("by.author")
		if cfgErr != nil {
			fmt.Fprintln(a.stderr, "git-by: warning: invalid by.author config; continuing with default (true)")
		} else if byAuthorSet {
			authorEnabled = byAuthorVal
		}
	}

	userIdent, err := repo.UserIdentity()
	if err != nil {
		fmt.Fprintf(a.stderr, "git-by: warning: failed to resolve git user identity (%s); falling back to real git\n", sanitizeLogError(err))
		return execReal(args)
	}
	userIdent = applyPrefixIdentityOverrides(userIdent, inv.ConfigOverrides, lookup)

	hasAmend, hasExplicitAuthor, hasResetAuthor := git.InspectCommitArgs(insp.CleanArgs)
	ident := userIdent
	foreignAmend := false

	if hasAmend {
		if headAttr, headIdent, hasHead := repo.HeadAttribution(); hasHead {
			if !hasExplicitAuthor && !hasResetAuthor {
				ident = headIdent
				if ident.Name == "" {
					ident.Name = userIdent.Name
				}
				if ident.Email == "" {
					ident.Email = userIdent.Email
				}
				if headIdent.Email != "" && userIdent.Email != "" && !strings.EqualFold(headIdent.Email, userIdent.Email) {
					foreignAmend = true
				}
			}

			// Anti-downgrade: when amending a commit that already has concrete role
			// model(s) from a passive harness-only context, preserve HEAD's role
			// models so `by claude-sonnet-5.5` is not downgraded to `by cursor`.
			if !hasExplicitAuthor &&
				fileMeta.IsEmpty() && envMeta.IsEmpty() && probeRes.Model == "" &&
				!headAttr.Metadata.IsEmpty() && hasRoleModel(headAttr.Metadata) {
				preserved := headAttr.Metadata
				if strings.TrimSpace(preserved.Harness) == "" {
					preserved.Harness = meta.Harness
				}
				meta = preserved
			}
		}
	}

	var authorName, authorEmail string
	if foreignAmend {
		// Foreign author protection: never append "by <model/harness>" to someone else's commit.
		authorName = ident.Name
		authorEmail = ident.Email
	} else {
		if authorEnabled {
			authorName = meta.FormatAuthorName(ident.Name)
		} else {
			authorName = provenance.StripAuthorAttribution(ident.Name)
			if authorName == "" && userIdent.Name != "" {
				authorName = provenance.StripAuthorAttribution(userIdent.Name)
			}
		}
		authorEmail = ident.Email
		if authorEmail == "" {
			authorEmail = userIdent.Email
		}
	}

	trailers := formatTrailerStrings(meta.Trailers())
	if len(trailers) == 0 && authorName == ident.Name {
		return execRealDisabled(args)
	}

	code, commitErr := repo.Commit(git.CommitRequest{
		PrefixArgs:  inv.PrefixArgs,
		AuthorName:  authorName,
		AuthorEmail: authorEmail,
		Trailers:    trailers,
		Args:        insp.CleanArgs,
		Stdin:       a.stdin,
		Stdout:      a.stdout,
		Stderr:      a.stderr,
	})
	if commitErr != nil {
		fmt.Fprintf(a.stderr, "git-by: warning: shim commit failed (%s); falling back to real git\n", sanitizeLogError(commitErr))
		return execReal(args)
	}
	if code == 0 && shouldClearSession {
		if clearErr := session.Clear(sessionPath); clearErr != nil {
			fmt.Fprintf(a.stderr, "git-by: warning: failed to clear session (%s)\n", sanitizeLogError(clearErr))
		}
	}
	return code
}

type passiveResolution struct {
	meta               provenance.Metadata
	fileMeta           provenance.Metadata
	envMeta            provenance.Metadata
	probeRes           probe.Result
	sessionPath        string
	shouldClearSession bool
}

// resolvePassiveMetadata resolves provenance metadata for passive attribution
// paths (both the $PATH Git shim and the global commit-msg hook fallback) using
// identical precedence: GIT_BY_* env > non-expired by-session.json > passive probe.
func (a *App) resolvePassiveMetadata(repo *git.Repo, configOverrides map[string]string, lookup func(string) (string, bool)) (passiveResolution, error) {
	ttl, _, ttlErr := resolveSessionTTL(repo, configOverrides)
	if ttlErr != nil {
		fmt.Fprintln(a.stderr, "git-by: warning: invalid by.sessionTTL config; using default 12h")
		ttl = session.DefaultTTL
	}

	sessionPath, err := repo.SessionPath()
	if err != nil {
		return passiveResolution{}, fmt.Errorf("failed to resolve session path (%w)", err)
	}

	rawFileMeta, state, loadErr := session.LoadWithTTL(sessionPath, ttl, a.nowTime())
	if loadErr != nil {
		return passiveResolution{}, fmt.Errorf("unreadable session file")
	}

	var (
		fileMeta           provenance.Metadata
		shouldClearSession bool
	)
	if state.Expired {
		fmt.Fprintln(a.stderr, "git-by: note: ignoring expired staged session (run 'git by clear' or 'git by commit')")
	} else if state.Exists {
		fileMeta = sanitizeMetadata(rawFileMeta, sessionFieldLabels, func(field string) {
			fmt.Fprintf(a.stderr, "git-by: warning: ignoring invalid %s value in staged session\n", field)
		})
		shouldClearSession = true
	}

	// Sanitize GIT_BY_* environment overrides (never echo raw env values).
	envMeta := sanitizeMetadata(session.FromEnv(lookup), envFieldLabels, func(envName string) {
		fmt.Fprintf(a.stderr, "git-by: warning: ignoring invalid %s value\n", envName)
	})

	repoRoot := strings.TrimSpace(repo.TopLevel)
	if repoRoot == "" {
		repoRoot = repo.WorkDir
	}
	probeRes := a.runProbe(repoRoot)

	meta := mergeWithProbe(session.Merge(fileMeta, envMeta), probeRes)
	return passiveResolution{
		meta:               meta,
		fileMeta:           fileMeta,
		envMeta:            envMeta,
		probeRes:           probeRes,
		sessionPath:        sessionPath,
		shouldClearSession: shouldClearSession,
	}, nil
}

func upsertEnvList(env []string, key, val string) []string {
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

type metadataFieldLabels struct {
	orchestrator string
	planner      string
	implementer  string
	reviewer     string
	committer    string
	harness      string
	tools        string
}

var envFieldLabels = metadataFieldLabels{
	orchestrator: session.EnvOrchestrator,
	planner:      session.EnvPlanner,
	implementer:  session.EnvImplementer,
	reviewer:     session.EnvReviewer,
	committer:    session.EnvCommitter,
	harness:      session.EnvHarness,
	tools:        session.EnvTools,
}

var sessionFieldLabels = metadataFieldLabels{
	orchestrator: "orchestrator",
	planner:      "planner",
	implementer:  "implementers",
	reviewer:     "reviewer",
	committer:    "committer",
	harness:      "harness",
	tools:        "tools",
}

// sanitizeMetadata validates every token in raw using provenance sanitizers,
// dropping invalid entries and invoking onInvalid with the field/env label
// only (never the raw untrusted value).
func sanitizeMetadata(raw provenance.Metadata, labels metadataFieldLabels, onInvalid func(label string)) provenance.Metadata {
	var out provenance.Metadata
	notify := func(label string) {
		if onInvalid != nil {
			onInvalid(label)
		}
	}

	if v := strings.TrimSpace(raw.Orchestrator); v != "" {
		if clean, ok := provenance.SanitizeModel(v); ok {
			out.Orchestrator = clean
		} else {
			notify(labels.orchestrator)
		}
	}
	if v := strings.TrimSpace(raw.Planner); v != "" {
		if clean, ok := provenance.SanitizeModel(v); ok {
			out.Planner = clean
		} else {
			notify(labels.planner)
		}
	}
	for _, item := range raw.Implementers {
		v := strings.TrimSpace(item)
		if v == "" {
			continue
		}
		if clean, ok := provenance.SanitizeModel(v); ok {
			if !containsString(out.Implementers, clean) {
				out.Implementers = append(out.Implementers, clean)
			}
		} else {
			notify(labels.implementer)
		}
	}
	if v := strings.TrimSpace(raw.Reviewer); v != "" {
		if clean, ok := provenance.SanitizeModel(v); ok {
			out.Reviewer = clean
		} else {
			notify(labels.reviewer)
		}
	}
	if v := strings.TrimSpace(raw.Committer); v != "" {
		if clean, ok := provenance.SanitizeModel(v); ok {
			out.Committer = clean
		} else {
			notify(labels.committer)
		}
	}
	if v := strings.TrimSpace(raw.Harness); v != "" {
		if clean, ok := provenance.SanitizeHarness(v); ok {
			out.Harness = clean
		} else {
			notify(labels.harness)
		}
	}
	for _, item := range raw.Tools {
		v := strings.TrimSpace(item)
		if v == "" {
			continue
		}
		if clean, ok := provenance.SanitizeToken(v); ok {
			if !containsString(out.Tools, clean) {
				out.Tools = append(out.Tools, clean)
			}
		} else {
			notify(labels.tools)
		}
	}
	return out
}

func hasRoleModel(m provenance.Metadata) bool {
	if strings.TrimSpace(m.Orchestrator) != "" ||
		strings.TrimSpace(m.Planner) != "" ||
		strings.TrimSpace(m.Reviewer) != "" ||
		strings.TrimSpace(m.Committer) != "" {
		return true
	}
	for _, impl := range m.Implementers {
		if strings.TrimSpace(impl) != "" {
			return true
		}
	}
	return false
}

// mergeWithProbe fills missing Harness and (when no role model is present)
// missing Implementers from a passive probe.Result.
func mergeWithProbe(base provenance.Metadata, probeRes probe.Result) provenance.Metadata {
	if !probeRes.Detected && strings.TrimSpace(probeRes.Harness) == "" && strings.TrimSpace(probeRes.Model) == "" {
		return base
	}
	out := base
	if strings.TrimSpace(out.Harness) == "" && strings.TrimSpace(probeRes.Harness) != "" {
		if clean, ok := provenance.SanitizeHarness(probeRes.Harness); ok {
			out.Harness = clean
		}
	}
	if !hasRoleModel(out) && strings.TrimSpace(probeRes.Model) != "" {
		if clean, ok := provenance.SanitizeModel(probeRes.Model); ok {
			out.Implementers = []string{clean}
		}
	}
	return out
}

func resolveSessionTTL(repo *git.Repo, overrides map[string]string) (ttl time.Duration, raw string, err error) {
	if overrides != nil {
		if v, ok := overrides["by.sessionttl"]; ok {
			raw = v
			ttl, err = session.ParseTTL(raw)
			return ttl, raw, err
		}
	}
	if repo == nil {
		return session.DefaultTTL, "", nil
	}
	raw, err = repo.ConfigGet(false, "by.sessionTTL")
	if err != nil {
		return session.DefaultTTL, "", err
	}
	ttl, err = session.ParseTTL(raw)
	return ttl, raw, err
}

func applyPrefixIdentityOverrides(base git.Identity, overrides map[string]string, lookup func(string) (string, bool)) git.Identity {
	if len(overrides) == 0 {
		return base
	}
	out := base
	envHasName := false
	envHasEmail := false
	if lookup != nil {
		if v, ok := lookup("GIT_AUTHOR_NAME"); ok && strings.TrimSpace(v) != "" {
			envHasName = true
		}
		if v, ok := lookup("GIT_AUTHOR_EMAIL"); ok && strings.TrimSpace(v) != "" {
			envHasEmail = true
		}
	}
	if !envHasName {
		if v := strings.TrimSpace(overrides["author.name"]); v != "" {
			out.Name = provenance.StripAuthorAttribution(v)
		} else if v := strings.TrimSpace(overrides["user.name"]); v != "" {
			out.Name = provenance.StripAuthorAttribution(v)
		}
	}
	if !envHasEmail {
		if v := strings.TrimSpace(overrides["author.email"]); v != "" {
			out.Email = v
		} else if v := strings.TrimSpace(overrides["user.email"]); v != "" {
			out.Email = v
		}
	}
	return out
}

func formatTrailerStrings(raw []provenance.Trailer) []string {
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, t := range raw {
		out = append(out, t.String())
	}
	return out
}

func rebuildCommitArgs(prefixArgs, cleanCommitArgs []string) []string {
	out := make([]string, 0, len(prefixArgs)+1+len(cleanCommitArgs))
	out = append(out, prefixArgs...)
	out = append(out, "commit")
	out = append(out, cleanCommitArgs...)
	return out
}

func resolveEffectiveWorkDir(base string, cdDirs []string) string {
	dir := base
	if dir == "" {
		if wd, err := os.Getwd(); err == nil {
			dir = wd
		}
	}
	for _, cd := range cdDirs {
		if cd == "" {
			continue
		}
		if filepath.IsAbs(cd) {
			dir = filepath.Clean(cd)
		} else {
			dir = filepath.Clean(filepath.Join(dir, cd))
		}
	}
	return dir
}

func parseGitConfigBool(raw string) (val bool, valid bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "true", "yes", "on", "1":
		return true, true
	case "false", "no", "off", "0":
		return false, true
	default:
		return false, false
	}
}

// splitGitAliasWords parses a non-shell Git alias definition following Git's
// split_cmdline quoting rules (single quotes, double quotes with \"/\\ escapes,
// and unquoted backslash escapes). Returns ok=false on unclosed quotes.
func splitGitAliasWords(raw string) ([]string, bool) {
	var (
		words     []string
		cur       strings.Builder
		inWord    bool
		inSingle  bool
		inDouble  bool
		backslash bool
	)

	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if backslash {
			cur.WriteByte(c)
			inWord = true
			backslash = false
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		if inDouble {
			switch c {
			case '"':
				inDouble = false
			case '\\':
				if i+1 < len(raw) && (raw[i+1] == '"' || raw[i+1] == '\\') {
					backslash = true
				} else {
					cur.WriteByte(c)
				}
			default:
				cur.WriteByte(c)
			}
			continue
		}

		switch c {
		case ' ', '\t', '\r', '\n':
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		case '\'':
			inSingle = true
			inWord = true
		case '"':
			inDouble = true
			inWord = true
		case '\\':
			backslash = true
			inWord = true
		default:
			cur.WriteByte(c)
			inWord = true
		}
	}

	if inSingle || inDouble || backslash {
		return nil, false
	}
	if inWord {
		words = append(words, cur.String())
	}
	return words, true
}

func sanitizeLogError(err error) string {
	if err == nil {
		return "unknown error"
	}
	s := strings.ReplaceAll(err.Error(), "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.TrimSpace(s)
	if len(s) > 240 {
		s = s[:240] + "..."
	}
	return s
}
