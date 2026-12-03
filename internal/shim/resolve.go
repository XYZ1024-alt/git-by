package shim

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const (
	// EnvShimDepth tracks nested shim invocations to guarantee loop-free
	// passthrough even under misconfigured PATH environments.
	EnvShimDepth = "__GIT_BY_SHIM_DEPTH"

	// MaxShimDepth is the threshold at which ExecRealGit refuses to spawn
	// another child process to prevent infinite recursion.
	MaxShimDepth = 2
)

var (
	// ErrRealGitNotFound indicates no non-shim git binary could be located on PATH.
	ErrRealGitNotFound = errors.New("real git binary not found in PATH")
	// ErrMaxShimDepth indicates the shim recursion guard tripped.
	ErrMaxShimDepth = errors.New("maximum git-by shim recursion depth exceeded")
)

// ShimDepth parses EnvShimDepth from lookup, returning 0 when unset or invalid.
func ShimDepth(lookup func(string) (string, bool)) int {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	raw, ok := lookup(EnvShimDepth)
	if !ok {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// ResolveRealGit locates the first downstream git executable on PATH while
// skipping shimDir and any candidate resolving to the same underlying file as
// selfExe.
func ResolveRealGit(lookup func(string) (string, bool), selfExe string, shimDir string, goos string) (string, error) {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	if goos == "" {
		goos = runtime.GOOS
	}

	rawPath := lookupPathEnv(lookup, goos)
	if rawPath == "" {
		return "", fmt.Errorf("%w: PATH is empty", ErrRealGitNotFound)
	}

	var selfInfo os.FileInfo
	var selfClean string
	if strings.TrimSpace(selfExe) != "" {
		selfClean = cleanAbsPath(selfExe)
		if info, err := os.Stat(selfExe); err == nil {
			selfInfo = info
		}
	}

	var shimClean string
	var shimInfo os.FileInfo
	if strings.TrimSpace(shimDir) != "" {
		shimClean = cleanAbsPath(shimDir)
		if info, err := os.Stat(shimDir); err == nil {
			shimInfo = info
		}
	}

	isWindows := goos == "windows"
	sep := ":"
	if isWindows {
		sep = ";"
	}

	var candidates []string
	if isWindows {
		exts := windowsPathExts(lookup)
		candidates = make([]string, 0, len(exts))
		for _, ext := range exts {
			candidates = append(candidates, "git"+ext)
		}
	} else {
		candidates = []string{"git"}
	}

	for _, rawDir := range strings.Split(rawPath, sep) {
		dir := strings.TrimSpace(rawDir)
		if isWindows {
			dir = strings.Trim(dir, `"`)
			dir = strings.TrimSpace(dir)
		}
		if dir == "" {
			continue
		}
		if isSameDir(dir, shimClean, shimInfo, isWindows) {
			continue
		}

		for _, name := range candidates {
			cand := filepath.Join(dir, name)
			info, err := os.Stat(cand)
			if err != nil || info.IsDir() {
				continue
			}
			if !isWindows && runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
				continue
			}
			if selfInfo != nil && os.SameFile(info, selfInfo) {
				continue
			}
			if selfClean != "" && samePathString(cleanAbsPath(cand), selfClean, isWindows) {
				continue
			}
			return cand, nil
		}
	}

	return "", fmt.Errorf("%w (skipped shim dir %q)", ErrRealGitNotFound, shimDir)
}

func lookupPathEnv(lookup func(string) (string, bool), goos string) string {
	if v, ok := lookup("PATH"); ok && v != "" {
		return v
	}
	if goos == "windows" {
		if v, ok := lookup("Path"); ok && v != "" {
			return v
		}
	}
	return ""
}

// windowsPathExts returns normalized lowercase extensions from PATHEXT with
// native executables (.exe, .com) prioritized ahead of batch scripts (.cmd, .bat)
// and any remaining extensions.
func windowsPathExts(lookup func(string) (string, bool)) []string {
	raw, ok := lookup("PATHEXT")
	if !ok || strings.TrimSpace(raw) == "" {
		raw, _ = lookup("pathext")
	}

	var parsed []string
	if strings.TrimSpace(raw) == "" {
		parsed = []string{".exe", ".com", ".cmd", ".bat"}
	} else {
		seen := make(map[string]struct{})
		for _, part := range strings.Split(raw, ";") {
			ext := strings.ToLower(strings.TrimSpace(part))
			if ext == "" {
				continue
			}
			if !strings.HasPrefix(ext, ".") {
				ext = "." + ext
			}
			if _, dup := seen[ext]; dup {
				continue
			}
			seen[ext] = struct{}{}
			parsed = append(parsed, ext)
		}
		if len(parsed) == 0 {
			parsed = []string{".exe", ".com", ".cmd", ".bat"}
		}
	}

	var primary []string
	var secondary []string
	var rest []string
	hasExe := false
	hasCom := false
	for _, ext := range parsed {
		switch ext {
		case ".exe":
			hasExe = true
		case ".com":
			hasCom = true
		case ".cmd", ".bat":
			secondary = append(secondary, ext)
		default:
			rest = append(rest, ext)
		}
	}
	if hasExe {
		primary = append(primary, ".exe")
	}
	if hasCom {
		primary = append(primary, ".com")
	}

	out := make([]string, 0, len(primary)+len(secondary)+len(rest))
	out = append(out, primary...)
	out = append(out, secondary...)
	out = append(out, rest...)
	return out
}

func cleanAbsPath(p string) string {
	cleaned := filepath.Clean(p)
	if abs, err := filepath.Abs(cleaned); err == nil {
		return filepath.Clean(abs)
	}
	return cleaned
}

func isSameDir(dir string, targetClean string, targetInfo os.FileInfo, isWindows bool) bool {
	if targetClean == "" && targetInfo == nil {
		return false
	}
	if targetClean != "" && samePathString(cleanAbsPath(dir), targetClean, isWindows) {
		return true
	}
	if targetInfo != nil {
		if info, err := os.Stat(dir); err == nil && os.SameFile(info, targetInfo) {
			return true
		}
	}
	return false
}

func samePathString(a, b string, caseInsensitive bool) bool {
	if caseInsensitive {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}
