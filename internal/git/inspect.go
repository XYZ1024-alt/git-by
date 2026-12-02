package git

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// HookManagerKind identifies the active Git hook management strategy.
type HookManagerKind string

const (
	HookManagerNone     HookManagerKind = "none"
	HookManagerDefault  HookManagerKind = "git-default"
	HookManagerHusky    HookManagerKind = "husky"
	HookManagerLefthook HookManagerKind = "lefthook"
	HookManagerCustom   HookManagerKind = "custom"
)

// HookSlotStatus describes the diagnostic state of a single hook slot
// (e.g., prepare-commit-msg or post-commit).
type HookSlotStatus struct {
	Name         string
	Path         string
	Exists       bool
	Runnable     bool
	Managed      bool
	OrigPath     string
	OrigExists   bool
	OrigRunnable bool
	Chained      bool
	Warning      string
}

// HookHealth summarizes read-only Git hook installation and chaining health.
type HookHealth struct {
	Global               bool
	BinInPath            bool
	BinPath              string
	ConfiguredPath       string
	HooksDir             string
	HooksDirExists       bool
	Manager              HookManagerKind
	HuskyDetected        bool
	LefthookDetected     bool
	Hooks                []HookSlotStatus
	AllManaged           bool
	AnyManaged           bool
	HasUnchainedConflict bool
}

// InspectHooks performs a read-only inspection of `$PATH` (`git-by`), local or
// global `core.hooksPath`, Husky/Lefthook presence, and `git-by` hook slots.
// When global is true, Repo.WorkDir may be empty.
func (r *Repo) InspectHooks(global bool) (HookHealth, error) {
	if r == nil {
		return HookHealth{}, errors.New("git: nil or uninitialized Repo")
	}
	if !global && r.WorkDir == "" {
		return HookHealth{}, errors.New("git: nil or uninitialized Repo")
	}

	binPath, binInPath := lookPathWithEnv("git-by", r.lookupEnv, runtime.GOOS)

	health := HookHealth{
		Global:    global,
		BinInPath: binInPath,
		BinPath:   binPath,
	}

	var configuredPath, hooksDir string
	var err error
	if global {
		configuredPath, err = r.ConfigGet(true, "core.hooksPath")
		if err != nil {
			return HookHealth{}, err
		}
		home, homeErr := resolveHomeDir(r.lookupEnv)
		if homeErr != nil {
			return HookHealth{}, homeErr
		}
		if strings.TrimSpace(configuredPath) != "" {
			expanded, expErr := expandHomeWithBase(configuredPath, home)
			if expErr != nil {
				return HookHealth{}, expErr
			}
			if filepath.IsAbs(expanded) {
				hooksDir = filepath.Clean(expanded)
			} else {
				hooksDir = filepath.Clean(filepath.Join(home, expanded))
			}
		} else {
			hooksDir = filepath.Join(home, ".config", "git", "hooks")
		}
	} else {
		configuredPath, err = r.ConfigGet(false, "core.hooksPath")
		if err != nil {
			return HookHealth{}, err
		}
		hooksDir, err = r.EffectiveHooksDir()
		if err != nil {
			return HookHealth{}, err
		}
	}

	health.ConfiguredPath = configuredPath
	health.HooksDir = hooksDir
	if info, statErr := os.Stat(hooksDir); statErr == nil && info.IsDir() {
		health.HooksDirExists = true
	}

	if !global {
		topDir := r.TopLevel
		if topDir == "" {
			topDir = r.WorkDir
		}
		health.HuskyDetected = detectHusky(topDir, configuredPath)
		health.LefthookDetected = detectLefthook(topDir, configuredPath)
	}

	slots := make([]HookSlotStatus, 0, len(managedHookNames))
	allManaged := len(managedHookNames) > 0
	anyManaged := false
	hasConflict := false

	for _, hookName := range managedHookNames {
		hookPath := filepath.Join(hooksDir, hookName)
		origPath := hookPath + ".git-by-orig"
		slot := HookSlotStatus{
			Name:     hookName,
			Path:     hookPath,
			OrigPath: origPath,
		}

		if info, statErr := os.Stat(hookPath); statErr == nil && !info.IsDir() {
			slot.Exists = true
			slot.Runnable = isHookRunnable(runtime.GOOS, hookPath, info)
			if data, readErr := os.ReadFile(hookPath); readErr == nil {
				text := string(data)
				slot.Managed = strings.Contains(text, managedHookMarker)
				lower := strings.ToLower(text)
				if !global && strings.Contains(lower, "husky") {
					health.HuskyDetected = true
				}
				if !global && strings.Contains(lower, "lefthook") {
					health.LefthookDetected = true
				}
			}
		}

		if origInfo, origErr := os.Stat(origPath); origErr == nil && !origInfo.IsDir() {
			slot.OrigExists = true
			slot.OrigRunnable = isOrigHookRunnable(runtime.GOOS, origPath, origInfo)
			if data, readErr := os.ReadFile(origPath); readErr == nil {
				lower := strings.ToLower(string(data))
				if !global && strings.Contains(lower, "husky") {
					health.HuskyDetected = true
				}
				if !global && strings.Contains(lower, "lefthook") {
					health.LefthookDetected = true
				}
			}
		}

		slot.Chained = slot.Managed && slot.OrigExists

		switch {
		case slot.Exists && !slot.Runnable:
			slot.Warning = "hook exists but is not executable/runnable"
		case slot.Exists && !slot.Managed:
			slot.Warning = "existing hook is not managed by git-by"
		case slot.OrigExists && !slot.OrigRunnable:
			slot.Warning = "backup .git-by-orig hook is not runnable"
		case slot.Managed && !health.BinInPath:
			slot.Warning = "git-by binary not found in PATH"
		}

		if slot.Managed {
			anyManaged = true
		}
		if !(slot.Exists && slot.Runnable && slot.Managed) {
			allManaged = false
		}
		if slot.Exists && !slot.Managed {
			hasConflict = true
		}

		slots = append(slots, slot)
	}

	health.Hooks = slots
	health.AnyManaged = anyManaged
	health.AllManaged = allManaged
	if !global && (health.HuskyDetected || health.LefthookDetected) && !allManaged {
		hasConflict = true
	}
	health.HasUnchainedConflict = hasConflict

	switch {
	case health.LefthookDetected:
		health.Manager = HookManagerLefthook
	case health.HuskyDetected:
		health.Manager = HookManagerHusky
	case strings.TrimSpace(configuredPath) != "":
		health.Manager = HookManagerCustom
	case health.HooksDirExists:
		health.Manager = HookManagerDefault
	default:
		health.Manager = HookManagerNone
	}

	return health, nil
}

func isOrigHookRunnable(goos string, path string, info os.FileInfo) bool {
	if info == nil || info.IsDir() {
		return false
	}
	if goos != "windows" {
		return isExecutable(info.Mode())
	}
	return info.Mode().IsRegular() && info.Size() > 0
}

func detectHusky(topDir, configuredPath string) bool {
	lowerCfg := strings.ToLower(filepath.ToSlash(strings.TrimSpace(configuredPath)))
	if strings.Contains(lowerCfg, "/.husky") || strings.HasPrefix(lowerCfg, ".husky") {
		return true
	}
	if topDir != "" {
		if info, err := os.Stat(filepath.Join(topDir, ".husky")); err == nil && info.IsDir() {
			return true
		}
	}
	return false
}

func detectLefthook(topDir, configuredPath string) bool {
	lowerCfg := strings.ToLower(filepath.ToSlash(strings.TrimSpace(configuredPath)))
	if strings.Contains(lowerCfg, "lefthook") {
		return true
	}
	if topDir != "" {
		candidates := []string{
			"lefthook.yml",
			"lefthook.yaml",
			"lefthook.toml",
			"lefthook.json",
			".lefthook.yml",
			".lefthook.yaml",
			".lefthook.toml",
			".lefthook.json",
			"lefthook-local.yml",
			".lefthook",
		}
		for _, name := range candidates {
			if _, err := os.Stat(filepath.Join(topDir, name)); err == nil {
				return true
			}
		}
	}
	return false
}

func lookPathWithEnv(name string, lookup func(string) (string, bool), goos string) (string, bool) {
	if strings.TrimSpace(name) == "" {
		return "", false
	}
	if lookup == nil {
		lookup = os.LookupEnv
	}

	pathVal, ok := lookup("PATH")
	if (!ok || strings.TrimSpace(pathVal) == "") && goos == "windows" {
		pathVal, ok = lookup("Path")
	}
	if !ok || strings.TrimSpace(pathVal) == "" {
		return "", false
	}

	var exts []string
	if goos == "windows" {
		if filepath.Ext(name) != "" {
			exts = []string{""}
		} else {
			pathExt, extOK := lookup("PATHEXT")
			if !extOK || strings.TrimSpace(pathExt) == "" {
				pathExt = ".COM;.EXE;.BAT;.CMD"
			}
			for _, rawExt := range strings.Split(pathExt, ";") {
				e := strings.TrimSpace(rawExt)
				if e == "" {
					continue
				}
				if !strings.HasPrefix(e, ".") {
					e = "." + e
				}
				exts = append(exts, e)
			}
			if len(exts) == 0 {
				exts = []string{".EXE", ".BAT", ".CMD", ".COM"}
			}
		}
	}

	for _, dir := range filepath.SplitList(pathVal) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		if goos == "windows" {
			for _, ext := range exts {
				cand := filepath.Join(dir, name+ext)
				if info, err := os.Stat(cand); err == nil && !info.IsDir() {
					return cand, true
				}
			}
			continue
		}
		cand := filepath.Join(dir, name)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() && isExecutable(info.Mode()) {
			return cand, true
		}
	}
	return "", false
}
