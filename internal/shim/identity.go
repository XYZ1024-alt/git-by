package shim

import (
	"runtime"
	"strings"
)

// IsGitInvocation reports whether the current process was invoked as the git
// shim rather than as the standalone git-by CLI.
//
// On Unix, os.Executable() resolves symlinks back to git-by (notably on Linux
// via /proc/self/exe), so osArgs[0] is authoritative.
// On Windows, exePath is checked first to defend against callers passing an
// arbitrary argv[0] to CreateProcess, falling back to osArgs[0] only when
// exePath is empty.
func IsGitInvocation(osArgs []string, exePath string, goos string) bool {
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos == "windows" {
		if trimmed := strings.TrimSpace(exePath); trimmed != "" {
			return strings.EqualFold(platformBaseName(trimmed, true), "git.exe")
		}
		if len(osArgs) == 0 {
			return false
		}
		base := platformBaseName(strings.TrimSpace(osArgs[0]), true)
		return strings.EqualFold(base, "git") || strings.EqualFold(base, "git.exe")
	}

	if len(osArgs) == 0 {
		return false
	}
	return platformBaseName(osArgs[0], false) == "git"
}

// platformBaseName returns the last path element using path separators
// appropriate for the target OS so cross-OS unit tests behave identically on
// Windows and Unix hosts.
func platformBaseName(p string, isWindows bool) string {
	if p == "" {
		return ""
	}
	if isWindows {
		p = strings.TrimRight(p, `/\`)
		if p == "" {
			return ""
		}
		idx := strings.LastIndexAny(p, `/\`)
		if idx >= 0 {
			return p[idx+1:]
		}
		return p
	}
	p = strings.TrimRight(p, "/")
	if p == "" {
		return ""
	}
	if idx := strings.LastIndexByte(p, '/'); idx >= 0 {
		return p[idx+1:]
	}
	return p
}
