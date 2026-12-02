package git

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestInspectHooks(t *testing.T) {
	t.Run("nil and uninitialized validation", func(t *testing.T) {
		var nilRepo *Repo
		if _, err := nilRepo.InspectHooks(false); err == nil {
			t.Fatal("expected error for nil Repo")
		}
		if _, err := (&Repo{}).InspectHooks(false); err == nil {
			t.Fatal("expected error for empty WorkDir when global=false")
		}
	})

	t.Run("local install, orig backup chaining, PATH lookup, and conflict", func(t *testing.T) {
		env := setupTestRepo(t)
		binDir := filepath.Join(env.root, "bin")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		binName := "git-by"
		if runtime.GOOS == "windows" {
			binName = "git-by.exe"
		}
		writeFile(t, filepath.Join(binDir, binName), "binary", 0o755)

		lookup := func(k string) (string, bool) {
			switch k {
			case "PATH":
				return binDir, true
			case "PATHEXT":
				return ".EXE;.BAT", true
			case "HOME":
				return env.home, true
			case "USERPROFILE":
				return env.home, true
			case "GIT_CONFIG_GLOBAL":
				return filepath.Join(env.home, ".gitconfig"), true
			default:
				return "", false
			}
		}

		repo, err := Discover(env.repoDir)
		if err != nil {
			t.Fatalf("Discover: %v", err)
		}
		repo.LookupEnv = lookup

		// 1. Before installation: default hooks dir exists, no managed hooks.
		h0, err := repo.InspectHooks(false)
		if err != nil {
			t.Fatalf("InspectHooks initial: %v", err)
		}
		wantBinPath := filepath.Join(binDir, binName)
		if !h0.BinInPath || (runtime.GOOS == "windows" && !strings.EqualFold(h0.BinPath, wantBinPath)) || (runtime.GOOS != "windows" && h0.BinPath != wantBinPath) {
			t.Errorf("BinInPath=%v BinPath=%q, want %q", h0.BinInPath, h0.BinPath, wantBinPath)
		}
		if h0.Manager != HookManagerDefault || h0.AllManaged || h0.AnyManaged {
			t.Errorf("initial health unexpected: %+v", h0)
		}

		// 2. Pre-existing user hook -> InstallHooks preserves it as .git-by-orig.
		hooksDir, err := repo.EffectiveHooksDir()
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(hooksDir, "prepare-commit-msg"), "#!/bin/sh\necho user-hook\n", 0o755)

		// Before InstallHooks: HasUnchainedConflict should be true.
		hConflict, err := repo.InspectHooks(false)
		if err != nil {
			t.Fatal(err)
		}
		if !hConflict.HasUnchainedConflict {
			t.Errorf("expected HasUnchainedConflict=true for unmanaged prepare-commit-msg: %+v", hConflict)
		}

		if _, err := InstallHooks(env.repoDir, HookScope{LookupEnv: lookup}); err != nil {
			t.Fatalf("InstallHooks: %v", err)
		}

		h1, err := repo.InspectHooks(false)
		if err != nil {
			t.Fatalf("InspectHooks after install: %v", err)
		}
		if !h1.AllManaged || !h1.AnyManaged || h1.HasUnchainedConflict {
			t.Errorf("after install health unexpected: %+v", h1)
		}
		if len(h1.Hooks) != 2 {
			t.Fatalf("len(Hooks) = %d, want 2", len(h1.Hooks))
		}
		pcm := h1.Hooks[0]
		if pcm.Name != "prepare-commit-msg" || !pcm.Managed || !pcm.OrigExists || !pcm.OrigRunnable || !pcm.Chained {
			t.Errorf("prepare-commit-msg slot unexpected: %+v", pcm)
		}

		// Non-runnable orig hook warning (0 bytes on Windows or 0644 on Unix).
		if runtime.GOOS == "windows" {
			writeFile(t, pcm.OrigPath, "", 0o644)
		} else {
			if err := os.Chmod(pcm.OrigPath, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		hWarn, err := repo.InspectHooks(false)
		if err != nil {
			t.Fatal(err)
		}
		if hWarn.Hooks[0].OrigRunnable || hWarn.Hooks[0].Warning == "" {
			t.Errorf("expected OrigRunnable=false and warning, got %+v", hWarn.Hooks[0])
		}
	})

	t.Run("Husky and Lefthook detection", func(t *testing.T) {
		env := setupTestRepo(t)
		repo, err := Discover(env.repoDir)
		if err != nil {
			t.Fatal(err)
		}
		huskyDir := filepath.Join(env.repoDir, ".husky", "_")
		if err := os.MkdirAll(huskyDir, 0o755); err != nil {
			t.Fatal(err)
		}
		mustGit(t, env.repoDir, "config", "core.hooksPath", ".husky/_")
		hHusky, err := repo.InspectHooks(false)
		if err != nil {
			t.Fatal(err)
		}
		if !hHusky.HuskyDetected || hHusky.Manager != HookManagerHusky || !hHusky.HasUnchainedConflict {
			t.Errorf("Husky health unexpected: %+v", hHusky)
		}

		env2 := setupTestRepo(t)
		repo2, err := Discover(env2.repoDir)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(env2.repoDir, "lefthook.yml"), "pre-commit:\n  commands: {}\n", 0o644)
		hLH, err := repo2.InspectHooks(false)
		if err != nil {
			t.Fatal(err)
		}
		if !hLH.LefthookDetected || hLH.Manager != HookManagerLefthook || !hLH.HasUnchainedConflict {
			t.Errorf("Lefthook health unexpected: %+v", hLH)
		}
	})

	t.Run("global InspectHooks is read-only outside repo", func(t *testing.T) {
		root := t.TempDir()
		home := filepath.Join(root, "virtual-home")
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatal(err)
		}
		globalCfg := filepath.Join(home, ".gitconfig")
		writeFile(t, globalCfg, "", 0o644)

		r := &Repo{
			LookupEnv: func(k string) (string, bool) {
				switch k {
				case "HOME":
					return home, true
				case "USERPROFILE":
					return home, true
				case "GIT_CONFIG_GLOBAL":
					return globalCfg, true
				case "GIT_CONFIG_NOSYSTEM":
					return "1", true
				default:
					return "", false
				}
			},
		}

		h, err := r.InspectHooks(true)
		if err != nil {
			t.Fatalf("InspectHooks(true): %v", err)
		}
		wantHooksDir := filepath.Join(home, ".config", "git", "hooks")
		if !h.Global || h.HooksDir != wantHooksDir || h.HooksDirExists || h.Manager != HookManagerNone {
			t.Errorf("global health unexpected: %+v", h)
		}
		// Ensure InspectHooks did NOT create ~/.config/git/hooks on disk.
		if _, statErr := os.Stat(wantHooksDir); !os.IsNotExist(statErr) {
			t.Errorf("InspectHooks(true) should be read-only, but %s exists", wantHooksDir)
		}
	})
}
