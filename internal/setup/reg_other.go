//go:build !windows

package setup

import "errors"

func updateWindowsUserPath(_, shimDir string, lookup func(string) (string, bool), uninstall bool, dryRun bool) (TargetResult, error) {
	if pathFile := resolveWindowsUserPathFile(lookup); pathFile != "" {
		return updateFileBackedWindowsUserPath(pathFile, shimDir, uninstall, dryRun)
	}
	return TargetResult{
		Kind:   "user-path",
		Name:   windowsUserPathName,
		Path:   windowsUserPathRegPath,
		Action: ActionSkipped,
		Reason: "requires Windows host",
	}, nil
}

func updateSystemMachinePath(_ string, _ func(string) (string, bool), _ bool, _ bool) (TargetResult, error) {
	return TargetResult{}, errors.New("--system Machine PATH management is only supported on Windows")
}
