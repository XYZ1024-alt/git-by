//go:build windows

package git

import (
	"os"
	"os/exec"
	"os/signal"
)

var (
	notifyInterruptFn = func(c chan<- os.Signal) { signal.Notify(c, os.Interrupt) }
	stopInterruptFn   = func(c chan<- os.Signal) { signal.Stop(c) }
)

// runCommitCommand runs `git commit` while shielding the Go wrapper from default
// os.Interrupt termination so the shared Windows console process group delivers
// Ctrl+C to git.exe / its editor cleanly without leaving orphaned editor processes.
func runCommitCommand(cmd *exec.Cmd) error {
	sigCh := make(chan os.Signal, 1)
	notifyInterruptFn(sigCh)
	defer stopInterruptFn(sigCh)

	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Wait()
}
