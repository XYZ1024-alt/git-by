//go:build windows

package shim

import (
	"io"
	"os"
	"os/exec"
	"os/signal"
)

func execRealGitPlatform(
	realGit string,
	args []string,
	env []string,
	stdin io.Reader,
	stdout io.Writer,
	stderr io.Writer,
	_ bool,
) (int, error) {
	cmd := exec.Command(realGit, args...)
	cmd.Env = env
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	// Suppress the Go runtime's default immediate exit on Console Ctrl+C while
	// waiting for the child git.exe (and any interactive editor it spawns), so
	// the child process group handles SIGINT cleanly and exits without orphans.
	sigCh := make(chan os.Signal, 4)
	signal.Notify(sigCh, os.Interrupt)
	defer signal.Stop(sigCh)

	if err := cmd.Start(); err != nil {
		return 1, err
	}
	return extractExitCode(cmd.Wait())
}
