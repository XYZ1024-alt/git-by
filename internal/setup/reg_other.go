//go:build !windows

package setup

import "errors"

func updateSystemMachinePath(_ string, _ bool, _ bool) (TargetResult, error) {
	return TargetResult{}, errors.New("--system Machine PATH management is only supported on Windows")
}
