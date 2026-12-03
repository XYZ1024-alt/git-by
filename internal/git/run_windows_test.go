//go:build windows

package git

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRunCommitCommand_WindowsInterruptShielding(t *testing.T) {
	env := setupTestRepo(t)
	repo, err := Discover(env.repoDir)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}

	origNotify := notifyInterruptFn
	origStop := stopInterruptFn
	t.Cleanup(func() {
		notifyInterruptFn = origNotify
		stopInterruptFn = origStop
	})

	var events []string
	var notifiedCh, stoppedCh chan<- os.Signal
	notifyInterruptFn = func(c chan<- os.Signal) {
		events = append(events, "notify")
		notifiedCh = c
		origNotify(c)
	}
	stopInterruptFn = func(c chan<- os.Signal) {
		events = append(events, "stop")
		stoppedCh = c
		origStop(c)
	}

	// 1. Successful Repo.Commit registers interrupt shield before child runs and stops it on exit.
	writeFile(t, filepath.Join(env.repoDir, "shield.txt"), "ok\n", 0o644)
	mustGit(t, env.repoDir, "add", "shield.txt")
	code, err := repo.Commit(CommitRequest{
		AuthorName:  "Ada Lovelace by cursor",
		AuthorEmail: "ada@analytical.engine",
		Trailers:    []string{"Assisted-by: cursor", "X-Agent-Harness: cursor"},
		Args:        []string{"-m", "feat: verify windows interrupt shield"},
	})
	if err != nil || code != 0 {
		t.Fatalf("Commit failed: code=%d err=%v", code, err)
	}
	if len(events) != 2 || events[0] != "notify" || events[1] != "stop" {
		t.Fatalf("interrupt shield events = %v, want [notify stop]", events)
	}
	if notifiedCh == nil || notifiedCh != stoppedCh {
		t.Fatalf("expected stopInterruptFn to be called with the same channel as notifyInterruptFn")
	}

	// 2. Failed cmd.Start() inside runCommitCommand still cleans up via defer stopInterruptFn.
	events = nil
	notifiedCh, stoppedCh = nil, nil
	badRepo := &Repo{
		WorkDir:      env.repoDir,
		TopLevel:     env.repoDir,
		GitDir:       filepath.Join(env.repoDir, ".git"),
		GitCommonDir: filepath.Join(env.repoDir, ".git"),
		GitBin:       filepath.Join(env.root, "missing-git.exe"),
	}
	if _, err := badRepo.Commit(CommitRequest{
		PrefixArgs: []string{"-c", "core.hooksPath="},
		Args:       []string{"--allow-empty", "-m", "fail"},
	}); err == nil {
		t.Fatal("expected Commit error with missing GitBin")
	}
	if len(events) != 2 || events[0] != "notify" || events[1] != "stop" || notifiedCh == nil || notifiedCh != stoppedCh {
		t.Fatalf("failed Start shield events = %v (sameCh=%v), want [notify stop] with matching channel", events, notifiedCh == stoppedCh)
	}
}
