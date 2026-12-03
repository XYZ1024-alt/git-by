package shim

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

// ExecRealGit executes the downstream real git binary after enforcing and
// incrementing EnvShimDepth. When allowSyscallExec is true on Unix, the
// current process is replaced in place via syscall.Exec; otherwise a child
// process is executed with stdio wired and its exit code returned.
func ExecRealGit(
	realGit string,
	args []string,
	env []string,
	stdin io.Reader,
	stdout io.Writer,
	stderr io.Writer,
	allowSyscallExec bool,
) (int, error) {
	if strings.TrimSpace(realGit) == "" {
		return 1, fmt.Errorf("%w: empty real git path", ErrRealGitNotFound)
	}
	if env == nil {
		env = os.Environ()
	}

	childEnv, err := prepareChildEnv(env, runtime.GOOS == "windows")
	if err != nil {
		return 1, err
	}

	return execRealGitPlatform(realGit, args, childEnv, stdin, stdout, stderr, allowSyscallExec)
}

func prepareChildEnv(env []string, caseInsensitive bool) ([]string, error) {
	maxDepth := 0
	filtered := make([]string, 0, len(env)+1)

	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			filtered = append(filtered, kv)
			continue
		}
		matched := k == EnvShimDepth
		if caseInsensitive {
			matched = strings.EqualFold(k, EnvShimDepth)
		}
		if !matched {
			filtered = append(filtered, kv)
			continue
		}
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > maxDepth {
			maxDepth = n
		}
	}

	if maxDepth >= MaxShimDepth {
		return nil, fmt.Errorf("%w: %s=%d", ErrMaxShimDepth, EnvShimDepth, maxDepth)
	}

	filtered = append(filtered, EnvShimDepth+"="+strconv.Itoa(maxDepth+1))
	return filtered, nil
}

func extractExitCode(err error) (int, error) {
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), nil
	}
	return 1, err
}
