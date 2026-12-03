//go:build windows

package probe

import (
	"os"
	"runtime"
	"testing"
)

func TestWindowsProcessDetailsSelf(t *testing.T) {
	startNano, exePath, args := queryWindowsProcessDetails(uint32(os.Getpid()))
	if startNano <= 0 {
		t.Errorf("self startNano = %d, want > 0", startNano)
	}
	if exePath == "" {
		t.Error("self exePath is empty, want non-empty path")
	}
	if (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64") && len(args) == 0 {
		t.Error("self PEB command line args is empty on 64-bit Windows")
	}
}
