//go:build !windows

package git

import "os/exec"

func runCommitCommand(cmd *exec.Cmd) error {
	return cmd.Run()
}
