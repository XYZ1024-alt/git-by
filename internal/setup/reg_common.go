package setup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// UserPathFileEnv overrides Windows HKCU\Environment\Path with a UTF-8 file
	// so unit and end-to-end tests can exercise User PATH mutations deterministically
	// without touching the host registry.
	UserPathFileEnv = "GIT_BY_WINDOWS_USER_PATH_FILE"

	// SkipRegistryEnv disables live Windows registry reads and writes when set to
	// a truthy value ("1", "true", "yes", "on").
	SkipRegistryEnv = "GIT_BY_SKIP_REGISTRY"

	windowsUserPathName    = "Windows User PATH"
	windowsUserPathRegPath = `HKCU\Environment\Path`
)

func resolveWindowsUserPathFile(lookup func(string) (string, bool)) string {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	if v, ok := lookup(UserPathFileEnv); ok {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return filepath.Clean(trimmed)
		}
	}
	return ""
}

func isRegistrySkippedByEnv(lookup func(string) (string, bool)) bool {
	return lookupBoolEnv(lookup, SkipRegistryEnv) || lookupBoolEnv(os.LookupEnv, SkipRegistryEnv)
}

func lookupBoolEnv(lookup func(string) (string, bool), key string) bool {
	if lookup == nil {
		return false
	}
	v, ok := lookup(key)
	if !ok {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func applyWindowsPathMutation(rawPath, shimDir string, uninstall bool, scopeLabel string) (updated string, changed bool, action Action, reason string) {
	if uninstall {
		updated, changed = RemoveWindowsPath(rawPath, shimDir)
		if !changed {
			return rawPath, false, ActionSkipped, "not present in " + scopeLabel
		}
		return updated, true, ActionRemoved, ""
	}
	updated, changed = PrependWindowsPath(rawPath, shimDir)
	if !changed {
		return rawPath, false, ActionSkipped, "already first in " + scopeLabel
	}
	return updated, true, ActionUpdated, ""
}

func updateFileBackedWindowsUserPath(filePath, shimDir string, uninstall, dryRun bool) (TargetResult, error) {
	res := TargetResult{
		Kind: "user-path",
		Name: windowsUserPathName,
		Path: windowsUserPathRegPath,
	}

	rawBytes, err := os.ReadFile(filePath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return res, fmt.Errorf("read user PATH file %q: %w", filePath, err)
	}
	rawPath := strings.TrimRight(string(rawBytes), "\r\n")

	updated, changed, action, reason := applyWindowsPathMutation(rawPath, shimDir, uninstall, "User PATH")
	res.Action = action
	res.Reason = reason
	if !changed || dryRun {
		return res, nil
	}

	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		return res, fmt.Errorf("create user PATH file directory: %w", err)
	}
	if err := os.WriteFile(filePath, []byte(updated), 0o644); err != nil {
		return res, fmt.Errorf("write user PATH file %q: %w", filePath, err)
	}
	return res, nil
}
