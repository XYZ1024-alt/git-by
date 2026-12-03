//go:build !windows

package shim

import (
	"fmt"
	"io"
	"os/exec"
	"syscall"
)

func execRealGitPlatform(
	realGit string,
	args []string,
	env []string,
	stdin io.Reader,
	stdout io.Writer,
	stderr io.Writer,
	allowSyscallExec bool,
) (int, error) {
	if allowSyscallExec {
		argv := make([]string, 0, len(args)+1)
		argv = append(argv, realGit)
		argv = append(argv, args...)
		if err := syscall.Exec(realGit, argv, env); err != nil {
			return 1, fmt.Errorf("exec real git %q: %w", realGit, err)
		}
		return 0, nil
	}

	cmd := exec.Command(realGit, args...)
	cmd.Env = env
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return extractExitCode(cmd.Run())
}
