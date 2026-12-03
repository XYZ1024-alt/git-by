package git

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/XYZ1024-alt/git-by/internal/provenance"
)

// ErrStop may be returned by a StreamLog callback to terminate iteration cleanly.
var ErrStop = errors.New("git: stop iteration")

const (
	logStartMarker = "\x00GITBY_COMMIT_START\x00"
	logBodyEnd     = "\x00GITBY_BODY_END\x00"
	logFormat      = "%x00GITBY_COMMIT_START%x00%H%x00%an%x00%ae%x00%aI%x00%cn%x00%ce%x00%s%x00%b%x00GITBY_BODY_END%x00"

	streamBufSize      = 64 * 1024
	maxRetainedBodyCap = 256 * 1024
)

var (
	logStartMarkerBytes = []byte(logStartMarker)
	logBodyEndBytes     = []byte(logBodyEnd)
)

// BlameOptions configures a porcelain blame query on a tracked file.
type BlameOptions struct {
	File       string   // required path (relative to Repo.WorkDir or absolute)
	Rev        string   // optional revision or range (e.g., "HEAD~1", "v0.1.0..HEAD")
	LineRanges []string // optional -L <start>,<end> or :<funcname> specs
	ExtraArgs  []string // optional additional flags (e.g., "-w", "-M", "-C")
}

// BlameLine represents a single blamed line enriched with resolved commit attribution.
type BlameLine struct {
	SHA         string
	Uncommitted bool
	OrigLine    int
	FinalLine   int
	Filename    string
	Content     string // trailing \r\n normalized away
	AuthorName  string
	AuthorEmail string
	AuthorTime  time.Time
	Summary     string
	Body        string // commit body without subject (%b) for committed lines
	Attribution provenance.CommitAttribution
}

// LogQueryOptions configures a streaming git log query.
type LogQueryOptions struct {
	RevRange       string   // optional revision or range (e.g., "origin/main..HEAD")
	Since          string   // optional --since filter
	Until          string   // optional --until filter
	Author         string   // optional --author filter
	NoMerges       bool     // pass --no-merges when true
	IncludeNumstat bool     // pass --numstat and populate Additions/Deletions
	Paths          []string // optional pathspecs appended after "--"
	Args           []string // optional native git log filter args (may contain "--" + paths)
}

// CommitLogEntry represents a streamed commit with parsed provenance attribution.
type CommitLogEntry struct {
	SHA            string
	ShortSHA       string
	AuthorName     string
	AuthorEmail    string
	AuthorDate     time.Time
	CommitterName  string
	CommitterEmail string
	Subject        string
	Body           string // commit body without subject (%b)
	Additions      int
	Deletions      int
	Attribution    provenance.CommitAttribution
}

// ConfigGet reads a local or global Git config value. Unset keys return ("", nil).
// When global is true, Repo.WorkDir may be empty.
func (r *Repo) ConfigGet(global bool, key string) (string, error) {
	if r == nil {
		return "", errors.New("git: nil or uninitialized Repo")
	}
	if !global && r.WorkDir == "" {
		return "", errors.New("git: nil or uninitialized Repo")
	}
	trimmedKey := strings.TrimSpace(key)
	if trimmedKey == "" {
		return "", errors.New("git: config key cannot be empty")
	}
	return gitConfigGetWithEnv(r.gitBin(), r.WorkDir, r.repoPrefixArgs(), global, trimmedKey, r.LookupEnv)
}

// ConfigBool reads a local repository Git config boolean (true/yes/on/1 or false/no/off/0).
// If the key is unset, it returns (false, false, nil).
func (r *Repo) ConfigBool(key string) (val bool, isSet bool, err error) {
	if r == nil || r.WorkDir == "" {
		return false, false, errors.New("git: nil or uninitialized Repo")
	}
	trimmedKey := strings.TrimSpace(key)
	if trimmedKey == "" {
		return false, false, errors.New("git: config key cannot be empty")
	}

	prefixArgs := r.repoPrefixArgs()
	raw, set, err := gitConfigGetWithEnvRaw(r.gitBin(), r.WorkDir, prefixArgs, false, trimmedKey, r.LookupEnv)
	if err != nil {
		return false, false, err
	}
	if !set {
		return false, false, nil
	}

	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "yes", "on", "1":
		return true, true, nil
	case "false", "no", "off", "0":
		return false, true, nil
	case "":
		if raw == "" {
			boolVal, boolSet, boolErr := gitConfigGetBoolWithEnvRaw(r.gitBin(), r.WorkDir, prefixArgs, false, trimmedKey, r.LookupEnv)
			if boolErr == nil && boolSet && strings.EqualFold(strings.TrimSpace(boolVal), "true") {
				return true, true, nil
			}
		}
		return false, true, fmt.Errorf("git: invalid boolean value %q for config key %q", raw, trimmedKey)
	default:
		return false, true, fmt.Errorf("git: invalid boolean value %q for config key %q", raw, trimmedKey)
	}
}

// StreamLog streams git log commits matching opts to fn in constant memory.
// If fn returns ErrStop, iteration stops cleanly and StreamLog returns nil.
func (r *Repo) StreamLog(opts LogQueryOptions, fn func(CommitLogEntry) error) error {
	if r == nil || r.WorkDir == "" {
		return errors.New("git: nil or uninitialized Repo")
	}
	if fn == nil {
		return errors.New("git: nil StreamLog callback")
	}

	preDashArgs, postDashPaths := splitArgsAtDash(opts.Args)
	var allPaths []string
	allPaths = append(allPaths, postDashPaths...)
	allPaths = append(allPaths, opts.Paths...)

	prefixArgs := r.repoPrefixArgs()
	args := make([]string, 0, len(prefixArgs)+12+len(preDashArgs)+len(allPaths))
	args = append(args, prefixArgs...)
	args = append(args, "--no-pager", "log", "--no-ext-diff")
	if opts.NoMerges {
		args = append(args, "--no-merges")
	}
	if opts.IncludeNumstat {
		args = append(args, "--numstat")
	}
	if s := strings.TrimSpace(opts.Since); s != "" {
		args = append(args, "--since="+s)
	}
	if u := strings.TrimSpace(opts.Until); u != "" {
		args = append(args, "--until="+u)
	}
	if a := strings.TrimSpace(opts.Author); a != "" {
		args = append(args, "--author="+a)
	}
	args = append(args, preDashArgs...)
	args = append(args, "--format="+logFormat)
	if rev := strings.TrimSpace(opts.RevRange); rev != "" {
		if strings.HasPrefix(rev, "-") {
			return fmt.Errorf("git: invalid revision range %q: cannot start with '-'", rev)
		}
		args = append(args, rev)
	}
	if len(allPaths) > 0 {
		args = append(args, "--")
		args = append(args, allPaths...)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cmd := exec.CommandContext(ctx, r.gitBin(), args...)
	cmd.Dir = r.WorkDir
	cmd.Env = gitQueryEnv(r.LookupEnv)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("git log stdout pipe: %w", err)
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start git log: %w", err)
	}

	streamErr := streamLogRecords(stdout, func(entry CommitLogEntry) error {
		return fn(entry)
	})
	if streamErr != nil {
		cancel()
		_, _ = io.Copy(io.Discard, stdout)
		_ = stdout.Close()
		_ = cmd.Wait()
		if errors.Is(streamErr, ErrStop) {
			return nil
		}
		return streamErr
	}

	waitErr := cmd.Wait()
	if waitErr != nil {
		revTrim := strings.TrimSpace(opts.RevRange)
		if (revTrim == "" || revTrim == "HEAD") && isEmptyRepoStderr(stderrBuf.String()) {
			return nil
		}
		errMsg := strings.TrimSpace(stderrBuf.String())
		if errMsg != "" {
			return fmt.Errorf("git log: %w: %s", waitErr, errMsg)
		}
		return fmt.Errorf("git log: %w", waitErr)
	}
	return nil
}

// BlameFile runs `git blame --porcelain` on opts.File and enriches each line with
// batch-resolved commit body and provenance attribution (computed once per unique SHA).
func (r *Repo) BlameFile(opts BlameOptions) ([]BlameLine, error) {
	if r == nil || r.WorkDir == "" {
		return nil, errors.New("git: nil or uninitialized Repo")
	}
	filePath := strings.TrimSpace(opts.File)
	if filePath == "" {
		return nil, errors.New("git: blame file path cannot be empty")
	}

	prefixArgs := r.repoPrefixArgs()
	args := make([]string, 0, len(prefixArgs)+8+len(opts.ExtraArgs)+len(opts.LineRanges)*2)
	args = append(args, prefixArgs...)
	args = append(args, "--no-pager", "blame", "--porcelain")
	args = append(args, opts.ExtraArgs...)
	for _, lr := range opts.LineRanges {
		if strings.TrimSpace(lr) != "" {
			args = append(args, "-L", lr)
		}
	}
	if rev := strings.TrimSpace(opts.Rev); rev != "" {
		if strings.HasPrefix(rev, "-") {
			return nil, fmt.Errorf("git: invalid blame revision %q: cannot start with '-'", rev)
		}
		args = append(args, rev)
	}
	args = append(args, "--", filePath)

	cmd := exec.Command(r.gitBin(), args...)
	cmd.Dir = r.WorkDir
	cmd.Env = gitQueryEnv(r.LookupEnv)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("git blame stdout pipe: %w", err)
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start git blame: %w", err)
	}

	lines, parseErr := parsePorcelainBlame(stdout)
	waitErr := cmd.Wait()
	if waitErr != nil {
		errMsg := strings.TrimSpace(stderrBuf.String())
		if errMsg != "" {
			return nil, fmt.Errorf("git blame: %w: %s", waitErr, errMsg)
		}
		return nil, fmt.Errorf("git blame: %w", waitErr)
	}
	if parseErr != nil {
		return nil, parseErr
	}
	if len(lines) == 0 {
		return nil, nil
	}

	// Collect unique non-zero SHAs for a single batch log lookup.
	var uniqueSHAs []string
	seenSHA := make(map[string]struct{})
	for i := range lines {
		sha := lines[i].SHA
		if lines[i].Uncommitted || isZeroSHA(sha) {
			lines[i].Uncommitted = true
			lines[i].Attribution = provenance.CommitAttribution{
				AuthorBaseName: lines[i].AuthorName,
				IsAI:           false,
			}
			continue
		}
		if _, ok := seenSHA[sha]; !ok {
			seenSHA[sha] = struct{}{}
			uniqueSHAs = append(uniqueSHAs, sha)
		}
	}

	if len(uniqueSHAs) > 0 {
		resolved, err := r.batchResolveCommitAttribution(uniqueSHAs)
		if err != nil {
			return nil, err
		}
		for i := range lines {
			if lines[i].Uncommitted {
				continue
			}
			if res, ok := resolved[lines[i].SHA]; ok {
				lines[i].Body = res.body
				lines[i].Attribution = res.attr
			}
		}
	}

	return lines, nil
}

type resolvedCommitAttr struct {
	body string
	attr provenance.CommitAttribution
}

func (r *Repo) batchResolveCommitAttribution(shas []string) (map[string]resolvedCommitAttr, error) {
	if len(shas) == 0 {
		return nil, nil
	}

	args := appendPrefix(r.repoPrefixArgs(), "--no-pager", "log", "--no-walk=unsorted", "--stdin", "--format="+logFormat)
	cmd := exec.Command(r.gitBin(), args...)
	cmd.Dir = r.WorkDir
	cmd.Env = gitQueryEnv(r.LookupEnv)
	cmd.Stdin = strings.NewReader(strings.Join(shas, "\n") + "\n")

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("git log --stdin stdout pipe: %w", err)
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start git log --stdin: %w", err)
	}

	resolved := make(map[string]resolvedCommitAttr, len(shas))
	streamErr := streamLogRecords(stdout, func(entry CommitLogEntry) error {
		resolved[entry.SHA] = resolvedCommitAttr{
			body: entry.Body,
			attr: entry.Attribution,
		}
		return nil
	})
	waitErr := cmd.Wait()
	if waitErr != nil {
		errMsg := strings.TrimSpace(stderrBuf.String())
		if errMsg != "" {
			return nil, fmt.Errorf("git log --stdin: %w: %s", waitErr, errMsg)
		}
		return nil, fmt.Errorf("git log --stdin: %w", waitErr)
	}
	if streamErr != nil {
		return nil, streamErr
	}
	return resolved, nil
}

type blameCommitMeta struct {
	authorName  string
	authorEmail string
	authorTime  int64
	authorTZ    string
	summary     string
	filename    string
}

func parsePorcelainBlame(r io.Reader) ([]BlameLine, error) {
	br := bufio.NewReaderSize(r, streamBufSize)
	commitCache := make(map[string]*blameCommitMeta)
	var out []BlameLine

	var curSHA string
	var curOrig, curFinal int
	var curFilename string
	var curMeta *blameCommitMeta

	for {
		rawLine, err := br.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("read porcelain blame output: %w", err)
		}
		if errors.Is(err, io.EOF) && rawLine == "" {
			break
		}

		line := strings.TrimRight(rawLine, "\r\n")

		if curSHA == "" {
			if line == "" {
				if errors.Is(err, io.EOF) {
					break
				}
				continue
			}
			sha, orig, final, ok := parseBlameHeaderLine(line)
			if !ok {
				return nil, fmt.Errorf("unexpected porcelain blame header line: %q", line)
			}
			curSHA = sha
			curOrig = orig
			curFinal = final
			meta, cached := commitCache[sha]
			if !cached {
				meta = &blameCommitMeta{}
				commitCache[sha] = meta
			}
			curMeta = meta
			curFilename = meta.filename
			if errors.Is(err, io.EOF) {
				break
			}
			continue
		}

		// Content line starts with a single tab.
		if strings.HasPrefix(rawLine, "\t") {
			content := strings.TrimRight(rawLine[1:], "\r\n")
			filename := curFilename
			if filename == "" && curMeta != nil {
				filename = curMeta.filename
			}
			var authorName, authorEmail, summary string
			var authorTime time.Time
			if curMeta != nil {
				authorName = curMeta.authorName
				authorEmail = curMeta.authorEmail
				summary = curMeta.summary
				if curMeta.authorTime != 0 {
					authorTime = unixWithTZ(curMeta.authorTime, curMeta.authorTZ)
				}
			}
			out = append(out, BlameLine{
				SHA:         curSHA,
				Uncommitted: isZeroSHA(curSHA),
				OrigLine:    curOrig,
				FinalLine:   curFinal,
				Filename:    filename,
				Content:     content,
				AuthorName:  authorName,
				AuthorEmail: authorEmail,
				AuthorTime:  authorTime,
				Summary:     summary,
			})
			curSHA = ""
			curMeta = nil
			curFilename = ""
			if errors.Is(err, io.EOF) {
				break
			}
			continue
		}

		// Metadata line for current blame entry.
		key, val := splitFirstSpace(line)
		switch key {
		case "author":
			curMeta.authorName = val
		case "author-mail":
			curMeta.authorEmail = strings.TrimSuffix(strings.TrimPrefix(val, "<"), ">")
		case "author-time":
			if sec, convErr := strconv.ParseInt(val, 10, 64); convErr == nil {
				curMeta.authorTime = sec
			}
		case "author-tz":
			curMeta.authorTZ = val
		case "summary":
			curMeta.summary = val
		case "filename":
			unquoted := unquoteGitPath(val)
			curFilename = unquoted
			if curMeta.filename == "" {
				curMeta.filename = unquoted
			}
		}

		if errors.Is(err, io.EOF) {
			break
		}
	}

	return out, nil
}

func parseBlameHeaderLine(line string) (sha string, origLine int, finalLine int, ok bool) {
	fields := strings.Fields(line)
	if len(fields) < 3 {
		return "", 0, 0, false
	}
	if !isHexSHA(fields[0]) {
		return "", 0, 0, false
	}
	orig, err1 := strconv.Atoi(fields[1])
	final, err2 := strconv.Atoi(fields[2])
	if err1 != nil || err2 != nil {
		return "", 0, 0, false
	}
	return fields[0], orig, final, true
}

func isHexSHA(s string) bool {
	if len(s) < 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

func isZeroSHA(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] != '0' {
			return false
		}
	}
	return true
}

func splitFirstSpace(s string) (string, string) {
	idx := strings.IndexByte(s, ' ')
	if idx < 0 {
		return s, ""
	}
	return s[:idx], s[idx+1:]
}

func unquoteGitPath(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		if unq, err := strconv.Unquote(s); err == nil {
			return unq
		}
	}
	return s
}

func unixWithTZ(sec int64, tz string) time.Time {
	t := time.Unix(sec, 0).UTC()
	if len(tz) == 5 && (tz[0] == '+' || tz[0] == '-') {
		hh, errH := strconv.Atoi(tz[1:3])
		mm, errM := strconv.Atoi(tz[3:5])
		if errH == nil && errM == nil && hh <= 23 && mm <= 59 {
			offset := (hh*60 + mm) * 60
			if tz[0] == '-' {
				offset = -offset
			}
			return t.In(time.FixedZone("", offset))
		}
	}
	return t
}

func splitArgsAtDash(args []string) (preDash []string, postDash []string) {
	for i, arg := range args {
		if arg == "--" {
			return args[:i], args[i+1:]
		}
	}
	return args, nil
}

func streamLogRecords(r io.Reader, onEntry func(CommitLogEntry) error) error {
	br := bufio.NewReaderSize(r, streamBufSize)

	found, err := readUntilMarker(br, logStartMarkerBytes, nil)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}

	var headerBodyBuf bytes.Buffer
	var lineBuf bytes.Buffer

	for {
		headerBodyBuf.Reset()
		found, err := readUntilMarker(br, logBodyEndBytes, &headerBodyBuf)
		if err != nil {
			return err
		}
		if !found {
			return nil
		}

		raw := append([]byte(nil), headerBodyBuf.Bytes()...)
		if headerBodyBuf.Cap() > maxRetainedBodyCap {
			headerBodyBuf = bytes.Buffer{}
		}

		additions, deletions, hasNext, err := streamNumstatUntilNextCommit(br, &lineBuf)
		if lineBuf.Cap() > maxRetainedBodyCap {
			lineBuf = bytes.Buffer{}
		}
		if err != nil {
			return err
		}

		parts := bytes.SplitN(raw, []byte{0}, 8)
		if len(parts) == 8 {
			sha := string(parts[0])
			shortSHA := sha
			if len(shortSHA) > 7 {
				shortSHA = shortSHA[:7]
			}
			authorName := string(parts[1])
			authorEmail := string(parts[2])
			authorDate := parseGitISO8601(string(parts[3]))
			committerName := string(parts[4])
			committerEmail := string(parts[5])
			subject := string(parts[6])
			body := string(parts[7])

			entry := CommitLogEntry{
				SHA:            sha,
				ShortSHA:       shortSHA,
				AuthorName:     authorName,
				AuthorEmail:    authorEmail,
				AuthorDate:     authorDate,
				CommitterName:  committerName,
				CommitterEmail: committerEmail,
				Subject:        subject,
				Body:           body,
				Additions:      additions,
				Deletions:      deletions,
				Attribution:    provenance.ParseCommitAttribution(authorName, body),
			}
			if onEntry != nil {
				if cbErr := onEntry(entry); cbErr != nil {
					return cbErr
				}
			}
		}

		if !hasNext {
			return nil
		}
	}
}

func parseGitISO8601(s string) time.Time {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return t
	}
	if t, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return t
	}
	return time.Time{}
}

func readUntilMarker(br *bufio.Reader, marker []byte, dst *bytes.Buffer) (found bool, err error) {
	if len(marker) == 0 {
		return true, nil
	}
	first := marker[0]
	rest := marker[1:]

	for {
		chunk, err := br.ReadSlice(first)
		if errors.Is(err, bufio.ErrBufferFull) {
			if dst != nil {
				dst.Write(chunk)
			}
			continue
		}
		if err == nil {
			if dst != nil && len(chunk) > 1 {
				dst.Write(chunk[:len(chunk)-1])
			}
			if len(rest) == 0 {
				return true, nil
			}
			peeked, peekErr := br.Peek(len(rest))
			if len(peeked) == len(rest) && bytes.Equal(peeked, rest) {
				if _, discErr := br.Discard(len(rest)); discErr != nil {
					return false, discErr
				}
				return true, nil
			}
			if dst != nil {
				dst.WriteByte(first)
			}
			if peekErr != nil && !errors.Is(peekErr, io.EOF) {
				return false, peekErr
			}
			continue
		}
		if errors.Is(err, io.EOF) {
			if dst != nil && len(chunk) > 0 {
				dst.Write(chunk)
			}
			return false, nil
		}
		return false, err
	}
}

func streamNumstatUntilNextCommit(br *bufio.Reader, lineBuf *bytes.Buffer) (additions int, deletions int, hasNext bool, err error) {
	lineBuf.Reset()

	for {
		if br.Buffered() == 0 {
			if _, peekErr := br.Peek(1); peekErr != nil {
				if errors.Is(peekErr, io.EOF) {
					if lineBuf.Len() > 0 {
						a, d := parseNumstatLine(lineBuf.Bytes())
						additions += a
						deletions += d
						lineBuf.Reset()
					}
					return additions, deletions, false, nil
				}
				return additions, deletions, false, peekErr
			}
		}

		avail, _ := br.Peek(br.Buffered())
		nlIdx := bytes.IndexByte(avail, '\n')
		nulIdx := bytes.IndexByte(avail, '\x00')

		if nulIdx >= 0 && (nlIdx < 0 || nulIdx < nlIdx) {
			if nulIdx > 0 {
				lineBuf.Write(avail[:nulIdx])
				if _, discErr := br.Discard(nulIdx); discErr != nil {
					return additions, deletions, false, discErr
				}
			}
			peeked, mErr := br.Peek(len(logStartMarkerBytes))
			if len(peeked) == len(logStartMarkerBytes) && bytes.Equal(peeked, logStartMarkerBytes) {
				if lineBuf.Len() > 0 {
					a, d := parseNumstatLine(lineBuf.Bytes())
					additions += a
					deletions += d
					lineBuf.Reset()
				}
				if _, discErr := br.Discard(len(logStartMarkerBytes)); discErr != nil {
					return additions, deletions, false, discErr
				}
				return additions, deletions, true, nil
			}
			if mErr != nil && !errors.Is(mErr, io.EOF) {
				return additions, deletions, false, mErr
			}
			lineBuf.WriteByte('\x00')
			if _, discErr := br.Discard(1); discErr != nil {
				return additions, deletions, false, discErr
			}
			continue
		}

		if nlIdx >= 0 {
			if lineBuf.Len() == 0 {
				a, d := parseNumstatLine(avail[:nlIdx])
				additions += a
				deletions += d
			} else {
				lineBuf.Write(avail[:nlIdx])
				a, d := parseNumstatLine(lineBuf.Bytes())
				additions += a
				deletions += d
				lineBuf.Reset()
			}
			if _, discErr := br.Discard(nlIdx + 1); discErr != nil {
				return additions, deletions, false, discErr
			}
			continue
		}

		lineBuf.Write(avail)
		if _, discErr := br.Discard(len(avail)); discErr != nil {
			return additions, deletions, false, discErr
		}
	}
}

func parseNumstatLine(line []byte) (additions int, deletions int) {
	line = bytes.TrimRight(line, "\r")
	if len(bytes.TrimSpace(line)) == 0 {
		return 0, 0
	}
	firstTab := bytes.IndexByte(line, '\t')
	if firstTab < 0 {
		return 0, 0
	}
	rest := line[firstTab+1:]
	secondTab := bytes.IndexByte(rest, '\t')
	if secondTab < 0 {
		return 0, 0
	}
	addStr := string(line[:firstTab])
	delStr := string(rest[:secondTab])
	if addStr == "-" || delStr == "-" {
		return 0, 0
	}
	a, errA := strconv.Atoi(addStr)
	d, errD := strconv.Atoi(delStr)
	if errA != nil || errD != nil || a < 0 || d < 0 {
		return 0, 0
	}
	return a, d
}

func isEmptyRepoStderr(stderr string) bool {
	lower := strings.ToLower(stderr)
	return strings.Contains(lower, "does not have any commits yet") ||
		strings.Contains(lower, "bad default revision 'head'") ||
		strings.Contains(lower, "ambiguous argument 'head'")
}
